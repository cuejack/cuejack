package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
)

// wakesRecords are the journal's wakes records, in order.
func (e *env) wakesRecords() []host.SessionWakes {
	var out []host.SessionWakes
	for _, r := range e.records() {
		if r.Type == host.RecWakes {
			var w host.SessionWakes
			if err := json.Unmarshal(r.Data, &w); err != nil {
				e.t.Fatal(err)
			}
			out = append(out, w)
		}
	}
	return out
}

func kinds(w *host.SessionWakes) string {
	if w == nil {
		return ""
	}
	var s []string
	for _, k := range w.Wakes.Wakes {
		if k.Ended {
			s = append(s, k.Kind+"(ended)")
		} else {
			s = append(s, k.Kind)
		}
	}
	return strings.Join(s, " ")
}

// TestWakesJournaledFromTheAdapter: the Claude adapter is asked for raw
// SDK messages at session/new (the fake sends them only then); the host
// journals each change of the wakes and hello shows the last. A cycle the
// session starts by itself ends them in the probe's order.
func TestWakesJournaledFromTheAdapter(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-wake-1", "fake:wake-task=monitor:120000 fake:wake-task=shell:600000 fake:wakeup=1 fake:cycle fake:cycle-stop")
	e.phase(host.PhaseEnded)
	var h host.Hello
	e.eventually("wakes after the turn", func() bool {
		var err error
		h, err = e.hello()
		return err == nil && h.Wakes != nil && h.Wakes.Cycle == harness.CycleIdle && len(h.Wakes.Wakes.Wakes) == 3
	})
	if got := kinds(h.Wakes); got != "monitor shell wakeup" {
		t.Fatalf("wakes %q: %+v", got, h.Wakes)
	}
	for _, w := range h.Wakes.Wakes.Wakes {
		want := map[string]time.Duration{"monitor": 2 * time.Minute, "shell": 10 * time.Minute}[w.Kind]
		if w.Kind == harness.WakeWakeup {
			if w.Label != "fake wakeup" || w.Due.IsZero() {
				t.Fatalf("wakeup %+v", w)
			}
			continue
		}
		if d := w.Due.Sub(w.Since); d != want || !strings.HasPrefix(w.Label, "fake "+w.Kind) {
			t.Fatalf("%s: label %q, due after %v, want %v", w.Kind, w.Label, d, want)
		}
	}
	if err := os.WriteFile(filepath.Join(e.agent, "cycle"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.eventually("the cycle ends with no wakes", func() bool {
		h, err := e.hello()
		return err == nil && h.Wakes != nil && h.Wakes.Cycle == harness.CycleIdle && len(h.Wakes.Wakes.Wakes) == 0
	})
	// In the cycle: the first task's end, then running (with the wakeup
	// fired); the second ends after running; one idle ends both owed.
	var seq []string
	for _, w := range e.wakesRecords() {
		seq = append(seq, w.Cycle+":"+kinds(&w))
	}
	got := strings.Join(seq, " | ")
	for _, want := range []string{
		"idle:monitor(ended) shell wakeup | running:monitor(ended) shell | running:monitor(ended) shell(ended) | idle:",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("wakes records\n %s\nwant a run of\n %s", got, want)
		}
	}
}

// TestWakesClearedWithTheirProcess: wakes belong to one adapter process.
// Its exit, or a host restart, journals the empty set with the reason; a
// loaded session's new adapter is asked for raw messages again.
func TestWakesClearedWithTheirProcess(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-clear-1", "fake:wake-task=shell:600000")
	e.phase(host.PhaseEnded)
	e.eventually("one wake", func() bool { h, err := e.hello(); return err == nil && kinds(h.Wakes) == "shell" })
	e.killHost()
	e.start()
	h, err := e.hello()
	if err != nil || h.Wakes != nil {
		t.Fatalf("hello after restart: %v %+v", err, h.Wakes)
	}
	ws := e.wakesRecords()
	if last := ws[len(ws)-1]; !last.Zero() || last.Reason != "the host restarted" {
		t.Fatalf("last wakes record %+v", last)
	}
	// The next adapter loads the session and asks for raw messages again.
	e.mustPrompt("task-2", "att-2", "nonce-clear-2", "fake:wake-task=agent:0")
	e.phase(host.PhaseEnded)
	e.eventually("an agent wake", func() bool { h, err := e.hello(); return err == nil && kinds(h.Wakes) == "agent" })
	if h, _ := e.hello(); !h.Wakes.Wakes.Wakes[0].Due.IsZero() {
		t.Fatalf("an agent declares no end: %+v", h.Wakes)
	}
	if e.count(host.RecSessionLoaded) == 0 {
		t.Fatalf("the second adapter did not load the session\n%s", e.dump())
	}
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

// TestCodexStatusIsCycleEdgesOnly: codex-acp's thread status gives
// running and idle edges and never a wake.
func TestCodexStatusIsCycleEdgesOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Profile.Path = "codex", "/bin/echo" })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-codex-1", "fake:codex-status fake:wake-task=shell:1000")
	e.phase(host.PhaseEnded)
	if err := os.WriteFile(filepath.Join(e.agent, "cycle"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.eventually("two edges", func() bool { return len(e.wakesRecords()) == 2 })
	ws := e.wakesRecords()
	if ws[0].Cycle != harness.CycleRunning || ws[1].Cycle != harness.CycleIdle || len(ws[0].Wakes.Wakes)+len(ws[1].Wakes.Wakes) != 0 {
		t.Fatalf("records %+v", ws)
	}
	if !ws[1].CycleAt.After(ws[0].CycleAt) && !ws[1].CycleAt.Equal(ws[0].CycleAt) {
		t.Fatalf("edge times %v %v", ws[0].CycleAt, ws[1].CycleAt)
	}
}

func TestReportListsTheTurnsProcesses(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.AutoAllow = []string{"fake__cuejack__task_done"} })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-bgr-1", "fake:background-report")
	e.phase(host.PhaseEnded)
	pid := e.waitPID("background.pid")
	e.eventually("the report's processes", func() bool { return e.count(host.RecReportProcesses) == 1 })
	rec := e.last(host.RecReportProcesses)
	procs, _ := rec["background"].([]any)
	if rec["attemptId"] != "att-1" || len(procs) != 1 || procs[0].(map[string]any)["pid"] != float64(pid) {
		t.Fatalf("report processes = %v, want pid %d\n%s", rec, pid, e.dump())
	}
	if before, after := seqOf(e, host.RecReport), seqOf(e, host.RecReportProcesses); before >= after {
		t.Fatalf("report seq %d is not before its processes %d", before, after)
	}
	e.mustPrompt("task-2", "att-2", "nonce-plain-2", "fake:report")
	e.phase(host.PhaseEnded)
	e.eventually("turn 2's processes", func() bool { return e.count(host.RecReportProcesses) == 2 })
	if b, _ := e.last(host.RecReportProcesses)["background"].([]any); len(b) != 0 {
		t.Fatalf("the job of turn 1 is not turn 2's: %v", b)
	}
	if _, err := e.call2(host.MethodClose, ctl("task-2", "att-2")); err != nil {
		t.Fatal(err)
	}
	e.waitStopped()
	e.eventually("the job stopped", func() bool { return syscall.Kill(pid, 0) != nil })
}

func seqOf(e *env, typ string) int64 {
	var seq int64
	for _, r := range e.records() {
		if r.Type == typ && seq == 0 {
			seq = r.Seq
		}
	}
	return seq
}
