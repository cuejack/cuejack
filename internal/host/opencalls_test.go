package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/host"
)

// newAgyEnv runs the fake adapter as Antigravity, a plugin that declares it
// comes back after its background work and is no Waker.
func newAgyEnv(t *testing.T) *env {
	gem := t.TempDir()
	return newEnv(t, func(s *host.Spec) {
		s.Profile.Provider = antigravity.Name
		s.Profile.Path = s.Profile.Adapter.Command[0]
		s.Profile.Config = map[string]any{antigravity.GeminiDirKey: gem}
		s.Profile.Adapter.Env["FAKE_ACP_UUID"] = "1"
	})
}

// wakesSeq is the journal's wakes records as "seq:kinds".
func (e *env) wakesSeq() []string {
	var out []string
	for _, r := range e.records() {
		if r.Type != host.RecWakes {
			continue
		}
		var w host.SessionWakes
		if err := json.Unmarshal(r.Data, &w); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, kinds(&w))
	}
	return out
}

func TestOpenToolCallsAreWakes(t *testing.T) {
	t.Parallel()
	e := newAgyEnv(t)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-open-1", "fake:open-call=2")
	e.phase(host.PhaseEnded)
	e.eventually("the idle", func() bool { return e.count(host.RecIdle) == 1 })
	if got := strings.Join(e.wakesSeq(), " | "); got != "shell shell" {
		t.Fatalf("wakes records %q\n%s", got, e.dump())
	}
	if w, end := seqOf(e, host.RecWakes), seqOf(e, host.RecTurnEnd); w == 0 || w >= end {
		t.Fatalf("wakes seq %d is not before the turn end %d", w, end)
	}
	h, err := e.hello()
	if err != nil || h.Wakes == nil || h.Wakes.Wakes.Wakes[0].Label != "fake command 0" || !h.Wakes.Wakes.Wakes[0].Due.IsZero() || h.Wakes.Cycle != "" {
		t.Fatalf("hello wakes %+v %v", h.Wakes, err)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "cycle"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.eventually("both ended", func() bool {
		ws := e.wakesSeq()
		return ws[len(ws)-1] == "shell(ended) shell(ended)"
	})
	e.mustPrompt("task-1", "att-2", "nonce-open-2", "hello")
	e.phase(host.PhaseEnded)
	e.eventually("cleared at the next turn end", func() bool {
		ws := e.wakesSeq()
		return ws[len(ws)-1] == ""
	})
	if got := strings.Join(e.wakesSeq(), " | "); got != "shell shell | shell(ended) shell | shell(ended) shell(ended) | " {
		t.Fatalf("wakes records %q", got)
	}
}

func TestStaleOpenToolCallClears(t *testing.T) {
	t.Parallel()
	e := newAgyEnv(t)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-stale-1", "fake:open-call=1 fake:open-stale")
	e.phase(host.PhaseEnded)
	e.eventually("one wake", func() bool { h, err := e.hello(); return err == nil && kinds(h.Wakes) == "shell" })
	e.killHost()
	e.start()
	if h, err := e.hello(); err != nil || h.Wakes != nil {
		t.Fatalf("hello after restart: %v %+v", err, h.Wakes)
	}
	ws := e.wakesRecords()
	if last := ws[len(ws)-1]; !last.Zero() || last.Reason != "the host restarted" {
		t.Fatalf("last wakes record %+v", last)
	}
	e.mustPrompt("task-2", "att-2", "nonce-stale-2", "fake:open-call=1 fake:open-stale")
	e.phase(host.PhaseEnded)
	e.eventually("one wake again", func() bool { h, err := e.hello(); return err == nil && kinds(h.Wakes) == "shell" })
	var pid float64
	for _, r := range e.records() {
		if r.Type == host.RecAdapterStarted {
			var v map[string]any
			_ = json.Unmarshal(r.Data, &v)
			pid = v["pid"].(float64)
		}
	}
	e.signal(int(pid), syscall.SIGKILL)
	e.eventually("cleared at the adapter's exit", func() bool {
		ws := e.wakesRecords()
		h, err := e.hello()
		return err == nil && h.Wakes == nil && ws[len(ws)-1].Reason == "the adapter exited"
	})
}

func TestWakerIgnoresOpenToolCalls(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-claude-open-1", "fake:open-call=1 fake:open-stale")
	e.phase(host.PhaseEnded)
	e.eventually("the idle", func() bool { return e.count(host.RecIdle) == 1 })
	for _, k := range e.wakesSeq() {
		if k != "" {
			t.Fatalf("wakes records %q\n%s", e.wakesSeq(), e.dump())
		}
	}
}

func TestOpenCallEndingAfterTheResponseIsOwed(t *testing.T) {
	t.Parallel()
	e := newAgyEnv(t)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-boundary-1", "fake:open-call=1 fake:open-end-after-response")
	e.phase(host.PhaseEnded)
	e.eventually("the idle", func() bool { return e.count(host.RecIdle) == 1 })
	if got := strings.Join(e.wakesSeq(), " | "); got != "shell | shell(ended)" {
		t.Fatalf("wakes records %q\n%s", got, e.dump())
	}
	var last int64
	for _, r := range e.records() {
		if r.Type == host.RecWakes {
			last = r.Seq
		}
	}
	if end := seqOf(e, host.RecTurnEnd); last >= end {
		t.Fatalf("the last wakes seq %d is not before the turn end %d", last, end)
	}
}

func TestCutOpenCallsStayOmitted(t *testing.T) {
	t.Parallel()
	e := newAgyEnv(t)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-cut-1", "fake:open-call=66")
	e.phase(host.PhaseEnded)
	e.eventually("the idle", func() bool { return e.count(host.RecIdle) == 1 })
	ws := e.wakesRecords()
	// 66 calls and the fake's early one were open at once: 3 cut.
	if last := ws[len(ws)-1]; len(last.Wakes.Wakes) != 63 || last.Omitted != 3 || last.Wakes.Wakes[0].Label != "fake command 3" {
		t.Fatalf("record: %d wakes, omitted %d", len(last.Wakes.Wakes), last.Omitted)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "cycle"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.eventually("every kept call ended", func() bool {
		ws := e.wakesRecords()
		w := ws[len(ws)-1].Wakes.Wakes
		return len(w) == 63 && w[62].Ended
	})
	e.mustPrompt("task-1", "att-2", "nonce-cut-2", "hello")
	e.phase(host.PhaseEnded)
	e.eventually("the second idle", func() bool { return e.count(host.RecIdle) == 2 })
	ws = e.wakesRecords()
	if last := ws[len(ws)-1]; len(last.Wakes.Wakes) != 0 || last.Omitted != 3 || last.Zero() {
		t.Fatalf("record after the ends: %+v", last)
	}
}
