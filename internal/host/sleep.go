package host

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/redact"
)

// MethodSleep asks the host to stop its idle adapter (host-sleep.md).
const MethodSleep = "_cuejack/sleep"

// Hello.Adapter values.
const (
	AdapterRunning = "running"
	AdapterAsleep  = "asleep"
)

// SleepParams names the session and how long its journal must have been
// still; the daemon gives its owner setting.
type SleepParams struct {
	Incarnation string `json:"incarnation"`
	QuietMillis int64  `json:"quietMillis"`
}

// SleepResult says whether the adapter is asleep now, or why it stays.
// Interrupted says the adapter stopped but work it began during the stop
// ended with it, so the session is not asleep. Awake is the typed reason of a
// refusal that holds the adapter awake; a refusal for a passing state (the
// journal changed, a frame came, no adapter runs, a steer is open) has none.
type SleepResult struct {
	Asleep      bool         `json:"asleep"`
	Refused     string       `json:"refused,omitempty"`
	Awake       *AwakeReason `json:"awake,omitempty"`
	Interrupted string       `json:"interrupted,omitempty"`
}

// AwakeReason says why an idle adapter past its sleep window stays awake: one
// kind of a closed set, and a count where the kind has one. It is
// presentation: nothing is stopped for it.
type AwakeReason struct {
	Kind  string `json:"kind"`
	Count int    `json:"count,omitempty"`
}

// AwakeReason kinds. The host gives the first six; the daemon gives owed work
// from the ledger.
const (
	AwakeBackground = "background" // processes run outside the adapter's group (Count)
	AwakeUnchecked  = "unchecked"  // the adapter's processes could not be listed
	AwakeWake       = "wake"       // wakes the harness scheduled (Count)
	AwakeCycle      = "cycle"      // a cycle the agent started by itself runs
	AwakeApproval   = "approval"   // permission requests wait (Count)
	AwakeQuestion   = "question"   // questions wait (Count)
	AwakeHarness    = "harness"    // the harness does not announce its self-started work
	AwakeOwed       = "owed"       // the ledger owes the session work
)

// String is the reason as the text views show it after "awake: ". The harness
// kind has no words: every row of a harness that does not sleep would repeat
// them; it stays in the typed reason.
func (r AwakeReason) String() string {
	n := max(r.Count, 1)
	switch r.Kind {
	case AwakeBackground:
		return plural(n, "background process", "background processes")
	case AwakeUnchecked:
		return "processes not checked"
	case AwakeWake:
		return plural(n, "scheduled wake", "scheduled wakes")
	case AwakeCycle:
		return "a cycle it started runs"
	case AwakeApproval:
		return plural(n, "approval waits", "approvals wait")
	case AwakeQuestion:
		return plural(n, "question waits", "questions wait")
	case AwakeHarness:
		return ""
	case AwakeOwed:
		return "work is owed"
	}
	return r.Kind
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Bounds of a sleep: the adapter's answer to session/close, then its exit
// after stdin EOF, before the host stops its processes. sleepCheckHook is a
// test hook between a sleep's two checks; sleepWriteHook one before its first
// write.
var sleepCheckHook, sleepWriteHook func()

var (
	sleepCloseWait = 10 * time.Second
	sleepExitGrace = 5 * time.Second
)

// sleep stops an idle adapter. It holds the gate that admits prompts, so a
// prompt admitted first makes it refuse, and one that comes later waits for
// it and then starts a new adapter. Any frame from the adapter after the
// first check, up to the first byte that ends the session, refuses the sleep:
// nothing is stopped and the adapter runs on.
func (h *Host) sleep(p SleepParams) (any, *acp.RPCError) {
	if p.QuietMillis <= 0 {
		return nil, rpcErr(acp.CodeInvalidParams, "sleep needs a positive quietMillis")
	}
	quiet := time.Duration(p.QuietMillis) * time.Millisecond
	h.admit.Lock()
	defer h.admit.Unlock()
	h.mu.Lock()
	if p.Incarnation != h.spec.Incarnation {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	ad := h.ad
	why, held := h.awakeLocked(ad, quiet)
	var frames int64
	if why == "" {
		frames = ad.frames.Load()
	}
	h.mu.Unlock()
	if why != "" {
		return SleepResult{Refused: why, Awake: held}, nil
	}
	// Work that runs outside the adapter's group would end with it: it
	// keeps the adapter awake. ps may take seconds, so it runs unlocked. The
	// same listing gives the descendants that the stop is to end: after the
	// adapter's exit no walk from it finds a helper of the CLI, which the
	// check leaves out. A new one changes the journal, which the second check
	// reads.
	rows, err := psTable()
	var procs []Proc
	kept := true
	if err == nil {
		kept = h.recordProcesses(ad, under(ad.pid, rows))
		procs, err = h.backgroundIn(ad, rows)
	}
	switch {
	case ad.dead():
		return SleepResult{Refused: "no adapter runs"}, nil
	case err != nil:
		return SleepResult{Refused: "its processes could not be listed: " + err.Error(), Awake: &AwakeReason{Kind: AwakeUnchecked}}, nil
	case len(procs) > 0:
		return SleepResult{Refused: fmt.Sprintf("%d processes run outside the adapter's group", len(procs)),
			Awake: &AwakeReason{Kind: AwakeBackground, Count: len(procs)}}, nil
	case !kept:
		return SleepResult{Refused: "too many processes to record for the stop", Awake: &AwakeReason{Kind: AwakeUnchecked}}, nil
	}
	if sleepCheckHook != nil {
		sleepCheckHook()
	}
	h.mu.Lock()
	if ad.frames.Load() != frames {
		h.mu.Unlock()
		return SleepResult{Refused: "the adapter sent a frame during the check"}, nil
	}
	if why, held := h.awakeLocked(ad, quiet); why != "" {
		h.mu.Unlock()
		return SleepResult{Refused: why, Awake: held}, nil
	}
	err = h.commitLocked(RecAdapterSleep, 0, adapterSleep{PID: ad.pid, QuietSince: h.quietSince.UTC().Format(time.RFC3339Nano)})
	// Not reused while it stops, and its exit is no lost turn; at its exit
	// unfinished work is checked (lateWorkLocked).
	ad.stopping.Store(true)
	ad.sleeping = true
	sessionID, closes := h.st.ACPSessionID, acp.CloseSupported(h.st.Capabilities)
	h.mu.Unlock()
	if err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err) // the failure stopped the host
	}
	if sleepWriteHook != nil {
		sleepWriteHook()
	}
	if !firstStopWrite(ad, frames, sessionID, closes) {
		// Nothing reached the adapter: it runs on, and the journal says
		// the sleep did not happen.
		h.mu.Lock()
		ad.stopping.Store(false)
		ad.sleeping = false
		err := h.commitLocked(RecSleepAborted, 0, map[string]string{"reason": "a frame came before the first write"})
		h.mu.Unlock()
		if err != nil {
			return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
		}
		return SleepResult{Refused: "the adapter sent a frame before the sleep began"}, nil
	}
	// A clean end: the harness frees the session and exits on EOF; a
	// signal can make a CLI rewrite its transcript.
	_ = ad.stdin.Close()
	select {
	case <-ad.exited:
	case <-time.After(sleepExitGrace):
	}
	// The stop's evidence covers what the exit left.
	h.stopAdapter(ad)
	select {
	case <-ad.finished:
	default:
		// Its reader still holds a frame: the stop is not complete, and no
		// adapter replaces it until it is.
		return SleepResult{Interrupted: "the stop did not finish: the adapter's last frames are not handled yet"}, nil
	}
	h.mu.Lock()
	late := ad.lateWork
	h.mu.Unlock()
	if late {
		return SleepResult{Interrupted: "work the adapter began on its own during the stop ended with it"}, nil
	}
	return SleepResult{Asleep: true}, nil
}

// firstStopWrite makes the first write that ends the session:
// session/close when the adapter offers it, else stdin EOF. It writes only
// while the adapter sent no frame since frames was read, checked in the
// write order after every queued write and again while the output takes
// no byte (a full pipe), up to the first byte; it reports whether a byte
// went out (or stdin was closed). The bound (sleepCloseWait) covers all of
// it: a write still at zero bytes then is abandoned, writes nothing and
// leaves stdin open; one that sent a byte is ended by closing stdin, then
// joined.
func firstStopWrite(ad *adapterProc, frames int64, sessionID string, closes bool) bool {
	var stop, entered, sent atomic.Bool
	ok := func() bool {
		entered.Store(true)
		return !stop.Load() && ad.frames.Load() == frames
	}
	ctx, cancel := context.WithTimeout(context.Background(), sleepCloseWait)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if closes {
			_ = ad.client.CloseSessionIf(ctx, sessionID, ok, func() { sent.Store(true) })
		} else if closed, _ := ad.client.CloseInputIf(ad.stdin, ok); closed {
			sent.Store(true)
		}
	}()
	select {
	case <-done:
		return sent.Load()
	case <-ctx.Done():
	}
	stop.Store(true)
	if !entered.Load() {
		// Still behind another write: when it gets the writer, ok fails.
		return false
	}
	// At zero bytes the write sees stop within a step and writes nothing;
	// once a byte is out, closing stdin ends it.
	for tick := time.NewTicker(5 * time.Millisecond); ; {
		select {
		case <-done:
			tick.Stop()
			return sent.Load()
		case <-tick.C:
			if sent.Load() {
				tick.Stop()
				_ = ad.stdin.Close()
				<-done
				return true
			}
		}
	}
}

// SleepStoppedLine is the activity line of work a sleep stopped.
const SleepStoppedLine = "The executor went to sleep and stopped work it had started on its own."

// lateWorkLocked records, at the exit of an adapter a sleep stopped, work it
// began on its own that was still unfinished: a held permission request or
// question, a wake or a running cycle. It ended with the adapter, never
// silently: the record gives the originator a notice and the task a line.
// Work that finished before the exit is not stopped work.
func (h *Host) lateWorkLocked(p *adapterProc) error {
	if p.lateWork {
		return nil
	}
	var began string
	switch w := h.st.Wakes; {
	case len(h.st.Pending(0)) > 0:
		began = "a permission request"
	case len(h.st.PendingQuestions(0)) > 0:
		began = "a question"
	case len(w.Wakes.Wakes) > 0 || w.Omitted > 0:
		began = "background work"
	case w.Cycle == harness.CycleRunning:
		began = "a cycle it started by itself"
	default:
		return nil
	}
	p.lateWork = true
	turn := 0
	if t := h.st.Last(); t != nil {
		turn = t.N
	}
	return h.commitLocked(RecSleepStoppedWork, turn, sleepStoppedWork{Began: began})
}

// awakeLocked says why the adapter must stay, or "" when it may sleep: it is
// ready, the last turn settled, nothing waits on it, its own background work
// cannot wake it and the journal was still for quiet. held is the typed
// reason of a state that holds the adapter awake; a passing state has none.
func (h *Host) awakeLocked(ad *adapterProc, quiet time.Duration) (why string, held *AwakeReason) {
	t := h.st.Last()
	switch w := h.st.Wakes; {
	case h.st.Closed || h.stopping:
		return "the session is closed or the host is stopping", nil
	case !announces(h.plugins, h.prof.Provider):
		// Its harness may start work with no wake first; a sleep would
		// interrupt it.
		return "its harness does not announce the work it starts by itself", &AwakeReason{Kind: AwakeHarness}
	case ad == nil || ad.dead() || ad.stopping.Load() || !ad.ready:
		return "no adapter runs", nil
	case t != nil && t.Blocking():
		return fmt.Sprintf("turn %d is %s", t.N, t.Phase()), nil
	case h.gate.steerOpen():
		return "a steer to the adapter is not answered yet", nil
	case len(h.st.Pending(0)) > 0:
		return "a permission request waits", &AwakeReason{Kind: AwakeApproval, Count: len(h.st.Pending(0))}
	case len(h.st.PendingQuestions(0)) > 0:
		return "a question waits", &AwakeReason{Kind: AwakeQuestion, Count: len(h.st.PendingQuestions(0))}
	case len(w.Wakes.Wakes) > 0 || w.Omitted > 0:
		return "its background work will wake it", &AwakeReason{Kind: AwakeWake, Count: len(w.Wakes.Wakes) + w.Omitted}
	case w.Cycle == harness.CycleRunning:
		return "it runs a cycle it started", &AwakeReason{Kind: AwakeCycle}
	case time.Since(h.quietSince) < quiet:
		return "its journal changed " + time.Since(h.quietSince).Round(time.Second).String() + " ago", nil
	}
	return "", nil
}

// announces reports whether the provider's plugin announces every
// self-started cycle as a wake (harness.Waker.AnnouncesSelfStarts).
func announces(plugins *harness.Registry, provider string) bool {
	w := waker(plugins, provider)
	return w != nil && w.AnnouncesSelfStarts()
}

// adapterLocked is Hello.Adapter.
func (h *Host) adapterLocked() string {
	switch p := h.ad; {
	case p != nil && !p.dead() && !p.stopping.Load():
		return AdapterRunning
	case p == nil && h.st.Asleep:
		// Asleep only once the stopped adapter's exit was handled.
		return AdapterAsleep
	}
	return ""
}

// MethodWake starts the adapter of a sleeping session without a prompt: a
// pre-wake.
const MethodWake = "_cuejack/wake"

// PrewakeWindow is how soon a prompt must follow a pre-wake for the pre-wake
// to count as used.
const PrewakeWindow = 5 * time.Minute

// Pre-wake signals: a routine's next run is near, or the originator read a
// task of the context.
const (
	PrewakeRoutine = "routine"
	PrewakeRead    = "read"
)

// WakeParams names the session and the signal that asks for the pre-wake.
type WakeParams struct {
	Incarnation string `json:"incarnation"`
	Signal      string `json:"signal"`
	// LeaveOut is the owner's leave-out list now, for the adapter this wake
	// starts; nil keeps the one before.
	LeaveOut *harness.LeaveOut `json:"leaveOut,omitempty"`
}

// WakeResult says whether the adapter runs now, or why the host did not
// start it.
type WakeResult struct {
	Awake   bool   `json:"awake"`
	Refused string `json:"refused,omitempty"`
}

// PrewakeCount is the number of pre-wakes of one signal and how many of them
// a prompt followed within PrewakeWindow.
type PrewakeCount struct {
	Count int `json:"count"`
	Used  int `json:"used"`
}

// prewoke is a pre-wake that no prompt and no sleep has followed yet.
type prewoke struct {
	Signal string
	At     time.Time
}

// wake is a pre-wake: it starts the adapter of a sleeping session as a prompt
// would (resume when offered, settings applied again), and sends no prompt.
// It holds the gate that admits prompts, so a prompt that comes meanwhile
// waits for it and then finds this adapter.
func (h *Host) wake(p WakeParams) (any, *acp.RPCError) {
	if p.Signal == "" {
		return nil, rpcErr(acp.CodeInvalidParams, "wake needs a signal")
	}
	if p.LeaveOut != nil && p.LeaveOut.Check() != nil {
		return nil, rpcErr(acp.CodeInvalidParams, "leaveOut: %v", p.LeaveOut.Check())
	}
	h.admit.Lock()
	defer h.admit.Unlock()
	h.mu.Lock()
	if p.Incarnation != h.spec.Incarnation {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	var why string
	switch {
	case h.st.Closed || h.stopping:
		why = "the session is closed or the host is stopping"
	case h.adapterLocked() != AdapterAsleep:
		why = "the adapter is not asleep"
	}
	if why != "" {
		h.mu.Unlock()
		return WakeResult{Refused: why}, nil
	}
	h.offerLeaveOutLocked(p.LeaveOut)
	err := h.commitLocked(RecAdapterPrewake, 0, adapterPrewake{Signal: p.Signal})
	h.mu.Unlock()
	if err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	if _, err := h.ensureAdapter(nil, nil); err != nil {
		// No agent waits on a pre-wake: its answer goes to the daemon's log,
		// so it names the stage and code only.
		return nil, rpcErr(CodeUnavailable, "adapter unavailable: %s", redact.Cause(err))
	}
	return WakeResult{Awake: true}, nil
}
