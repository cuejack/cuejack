package host

import (
	"encoding/json"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// The session's own background work as its harness reports it
// (harness.Waker; host-wakes.md). The host journals each change whole and
// never interprets it: the executor driver decides what it means for the
// task.

// Bounds of a wakes record: the wakes it lists (the newest are kept, the
// rest counted) and the bytes of each label.
const (
	maxWakes       = 64
	wakeLabelLimit = 200
)

// SessionWakes is a wakes record: the reader's harness.Wakes, bounded, or
// the empty set the host writes itself with the Reason it cleared them.
type SessionWakes struct {
	harness.Wakes
	Reason string `json:"reason,omitempty"`
}

// Zero reports whether the record holds no wake and no cycle edge.
func (w SessionWakes) Zero() bool { return w.Wakes.Zero() }

// waker is the provider's wake capability, or nil.
func waker(plugins *harness.Registry, provider string) harness.Waker {
	h, ok := plugins.Hosted(provider)
	if !ok {
		return nil
	}
	w, _ := h.(harness.Waker)
	return w
}

// wakeReader is the reader of one adapter process: the plugin's when it is a
// Waker; else, for a plugin that declares it comes back after its background
// work (harness.ComesBack yes), the tool calls a turn leaves open; else none.
// A Waker's own reader is its evidence, so open tool calls never count its
// work twice; a "no" changes nothing.
func wakeReader(plugins *harness.Registry, provider string) harness.WakeReader {
	if w := waker(plugins, provider); w != nil {
		return w.WakeReader()
	}
	h, ok := plugins.Hosted(provider)
	if !ok {
		return nil
	}
	if c, ok := h.(harness.ComesBack); ok {
		if yes, _ := c.ComesBackAfterBackground(); yes {
			return &openCallsReader{calls: acp.NewOpenCalls(maxWakes)}
		}
	}
	return nil
}

// turnEnder is a reader that also reads the prompt response.
type turnEnder interface {
	harness.WakeReader
	TurnEnded() bool
}

// openCallsReader gives the session's ACP background items as wakes: an item
// of kind execute is a shell wake, any other a task wake; its title is the
// label. No item declares an end, so each holds with its age; no cycle edge
// is read. The calls cut at the bound, the journal's own, are Omitted.
type openCallsReader struct {
	calls *acp.OpenCalls
	last  harness.Wakes
}

func (r *openCallsReader) Wakes() harness.Wakes { return r.last }

func (r *openCallsReader) Notify(method string, params json.RawMessage, now time.Time) bool {
	return r.calls.Notify(method, params, now) && r.derive()
}

func (r *openCallsReader) TurnEnded() bool { return r.calls.TurnEnded() && r.derive() }

func (r *openCallsReader) derive() bool {
	w := harness.Wakes{Omitted: r.calls.Cut()}
	for _, it := range r.calls.Background() {
		kind := harness.WakeTask
		if it.Kind == "execute" {
			kind = harness.WakeShell
		}
		w.Wakes = append(w.Wakes, harness.Wake{Kind: kind, Label: it.Title, Since: it.Since, Ended: it.Ended})
	}
	r.last = w
	return true
}

// sessionMeta is the `_meta` of session/new, session/resume and
// session/load for launch l and the session's bridge be.
func sessionMeta(plugins *harness.Registry, provider string, l harness.Launch, be *harness.BridgeEnv) json.RawMessage {
	if w := waker(plugins, provider); w != nil {
		return w.SessionMeta(l, be)
	}
	return nil
}

// wakesLocked feeds one notification of the current adapter to its reader
// and journals the wakes when they changed.
func (h *Host) wakesLocked(p *adapterProc, method string, params json.RawMessage) error {
	if p.wakes == nil || p != h.ad {
		return nil
	}
	if !p.wakes.Notify(method, params, time.Now().UTC().Round(0)) {
		return nil
	}
	return h.journalWakesLocked(p)
}

// turnWakesLocked gives the response to turn n's prompt, as adapter p's
// reader thread sees it, to a reader that reads it, and journals the wakes
// when they changed. It runs in the reader's order, so the set is the one at
// the response, and its record comes before the turn's end. Fenced: only the
// current adapter, and only while turn n is the last turn and not ended.
func (h *Host) turnWakesLocked(p *adapterProc, n int) error {
	te, ok := p.wakes.(turnEnder)
	if !ok || p != h.ad || h.fatal != nil {
		return nil
	}
	if t := h.st.Last(); t == nil || t.N != n || t.Ended {
		return nil
	}
	if !te.TurnEnded() {
		return nil
	}
	return h.journalWakesLocked(p)
}

func (h *Host) journalWakesLocked(p *adapterProc) error {
	if err := h.appendLocked(RecWakes, 0, bounded(p.wakes.Wakes())); err != nil {
		return err
	}
	h.wakesOwner = p
	return nil
}

// clearWakesLocked journals the empty set when the process that held the
// wakes is gone: a new CLI starts with none (its background set is per
// process), and nothing of the old one can wake the session.
func (h *Host) clearWakesLocked(reason string) error {
	if h.st.Wakes.Zero() {
		return nil
	}
	return h.commitLocked(RecWakes, 0, SessionWakes{Reason: reason})
}

// SleptReason is why the host cleared the wakes of work a sleep stopped.
const SleptReason = "the executor went to sleep and stopped work it had started on its own"

func bounded(w harness.Wakes) SessionWakes {
	out := SessionWakes{Wakes: w}
	if n := len(w.Wakes); n > maxWakes {
		out.Omitted += n - maxWakes
		w.Wakes = w.Wakes[n-maxWakes:]
	}
	// Times are kept in UTC, whatever zone a reader gave.
	out.CycleAt = out.CycleAt.UTC()
	out.Wakes.Wakes = make([]harness.Wake, len(w.Wakes))
	for i, k := range w.Wakes {
		k.Since, k.Due = k.Since.UTC(), k.Due.UTC()
		k.Kind = OneLine(k.Kind, 32)
		k.Label = OneLine(k.Label, wakeLabelLimit)
		out.Wakes.Wakes[i] = k
	}
	if len(out.Wakes.Wakes) == 0 {
		out.Wakes.Wakes = nil
	}
	return out
}
