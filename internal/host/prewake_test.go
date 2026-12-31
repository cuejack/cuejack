package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/host"
)

func (e *env) wake(signal string) (host.WakeResult, error) {
	var r host.WakeResult
	err := e.call(host.MethodWake, host.WakeParams{Incarnation: "inc_test", Signal: signal}, &r)
	return r, err
}

func TestPrewakeStartsTheAdapterWithoutAPrompt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Profile.Effort = "claude", "high" })
	e.start("FAKE_ACP_RESUME=1")
	e.mustPrompt("task-1", "att-1", "nonce-pre-1", "hello")
	e.phase(host.PhaseEnded)
	e.mustSleep()
	settings := e.count(host.RecSettingsApplied)
	if _, err := e.wake(""); err == nil || !strings.Contains(err.Error(), "signal") {
		t.Fatalf("a wake without a signal: %v", err)
	}
	if err := e.call(host.MethodWake, host.WakeParams{Incarnation: "inc_other", Signal: host.PrewakeRead}, &host.WakeResult{}); rpcCode(err) != host.CodeStale {
		t.Fatalf("a wake of another incarnation: %v", err)
	}
	if r, err := e.wake(host.PrewakeRead); err != nil || !r.Awake {
		t.Fatalf("wake: %+v %v\n%s", r, err, e.dump())
	}
	h, _ := e.hello()
	if h.Adapter != host.AdapterRunning || h.PrewokeAt.IsZero() || h.Prewakes[host.PrewakeRead] != (host.PrewakeCount{Count: 1}) {
		t.Fatalf("hello after the pre-wake: %q %v %v", h.Adapter, h.PrewokeAt, h.Prewakes)
	}
	if e.count(host.RecAdapterStarted) != 2 || e.count(host.RecAdapterPrewake) != 1 || e.count(host.RecPromptIntent) != 1 ||
		e.count(host.RecSettingsApplied) != settings+1 {
		t.Fatalf("the pre-wake's records:\n%s", e.dump())
	}
	if m := e.last(host.RecSessionLoaded); m["method"] != "session/resume" {
		t.Fatalf("the pre-wake did not resume: %v", m)
	}
	if history, config := e.fakeSession(); len(history) != 1 || config["effort"] != "high" {
		t.Fatalf("the session after the pre-wake: %q %v", history, config)
	}
	if r, err := e.wake(host.PrewakeRoutine); err != nil || r.Awake || r.Refused != "the adapter is not asleep" {
		t.Fatalf("a pre-wake of an awake adapter: %+v %v", r, err)
	}
	e.mustPrompt("task-1", "att-2", "nonce-pre-2", "again")
	e.phase(host.PhaseEnded)
	h, _ = e.hello()
	if e.count(host.RecAdapterStarted) != 2 || !h.PrewokeAt.IsZero() || h.Prewakes[host.PrewakeRead] != (host.PrewakeCount{Count: 1, Used: 1}) ||
		len(h.Prewakes) != 1 {
		t.Fatalf("after the prompt: %v %v\n%s", h.PrewokeAt, h.Prewakes, e.dump())
	}
}

func TestPromptDuringPrewakeUsesItsAdapter(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	e.start("FAKE_ACP_RESUME=hold")
	e.mustPrompt("task-1", "att-1", "nonce-hold-1", "hello")
	e.phase(host.PhaseEnded)
	e.mustSleep()
	woke := make(chan error, 1)
	go func() {
		r, err := e.wake(host.PrewakeRoutine)
		if err == nil && !r.Awake {
			err = &acp.RPCError{Message: r.Refused}
		}
		woke <- err
	}()
	e.waitFile(e.agent, "resume.wait")
	prompted := make(chan error, 1)
	go func() { _, err := e.prompt("task-1", "att-2", "nonce-hold-2", "during"); prompted <- err }()
	time.Sleep(100 * time.Millisecond)
	if e.count(host.RecPromptIntent) != 1 {
		t.Fatal("the prompt did not wait for the pre-wake")
	}
	touch(t, e.agent, "resume.release")
	if err := <-woke; err != nil {
		t.Fatalf("wake: %v\n%s", err, e.dump())
	}
	if err := <-prompted; err != nil {
		t.Fatalf("prompt: %v\n%s", err, e.dump())
	}
	e.phase(host.PhaseEnded)
	h, _ := e.hello()
	if e.count(host.RecAdapterStarted) != 2 || e.promptsSent("nonce-hold-2") != 1 || h.Prewakes[host.PrewakeRoutine] != (host.PrewakeCount{Count: 1, Used: 1}) {
		t.Fatalf("adapters %d, prewakes %v\n%s", e.count(host.RecAdapterStarted), h.Prewakes, e.dump())
	}
}

func TestPrewakeCountsFromTheJournal(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 10, 29, 9, 0, 0, 0, time.UTC)
	seq := int64(0)
	rec := func(typ string, at time.Duration, turn int, data any) host.Record {
		seq++
		b, _ := json.Marshal(data)
		return host.Record{Seq: seq, At: t0.Add(at).Format(time.RFC3339Nano), Type: typ, Turn: turn, Data: b}
	}
	prompt := func(n int) map[string]string {
		return map[string]string{"taskId": "t", "attemptId": "a" + string(rune('0'+n)), "nonce": "n" + string(rune('0'+n)), "text": "x"}
	}
	var s host.State
	for _, r := range []host.Record{
		rec(host.RecAdapterPrewake, 0, 0, map[string]string{"signal": "read"}),
		rec(host.RecPromptIntent, 4*time.Minute, 1, prompt(1)), // used
		rec(host.RecAdapterPrewake, 10*time.Minute, 0, map[string]string{"signal": "read"}),
		rec(host.RecPromptIntent, 16*time.Minute, 2, prompt(2)), // too late
		rec(host.RecAdapterPrewake, 20*time.Minute, 0, map[string]string{"signal": "routine"}),
		rec(host.RecAdapterSleep, 25*time.Minute, 0, map[string]any{"pid": 1}),
		rec(host.RecPromptIntent, 26*time.Minute, 3, prompt(3)), // after a sleep
		rec(host.RecAdapterPrewake, 30*time.Minute, 0, map[string]string{"signal": "routine"}),
		// An aborted sleep leaves the same adapter running: its pre-wake
		// stands, and a prompt within the window uses it.
		rec(host.RecAdapterSleep, 31*time.Minute, 0, map[string]any{"pid": 1}),
		rec(host.RecSleepAborted, 31*time.Minute, 0, map[string]string{"reason": "a frame came before the first write"}),
		rec(host.RecPromptIntent, 33*time.Minute, 4, prompt(4)), // used
		rec(host.RecAdapterPrewake, 40*time.Minute, 0, map[string]string{"signal": "routine"}),
	} {
		if err := s.Apply(r); err != nil {
			t.Fatal(err)
		}
	}
	if s.Prewakes["read"] != (host.PrewakeCount{Count: 2, Used: 1}) || s.Prewakes["routine"] != (host.PrewakeCount{Count: 3, Used: 1}) ||
		!s.Prewoke.At.Equal(t0.Add(40*time.Minute)) {
		t.Fatalf("%v %+v", s.Prewakes, s.Prewoke)
	}
}

func TestAbortedSleepKeepsThePrewake(t *testing.T) {
	t.Parallel()
	barrier := t.TempDir()
	touch(t, barrier, "permission.go")
	touch(t, barrier, "sleep-check.go")
	touch(t, barrier, "sleep-write.go") // the first sleep goes through
	e := newEnv(t, claudeSpec)
	e.start("CUEJACK_TEST_BARRIER="+barrier, "FAKE_ACP_RESUME=1", "FAKE_ACP_RESUME_CYCLE=1")
	e.mustPrompt("task-1", "att-1", "nonce-ab-1", "hello")
	e.phase(host.PhaseEnded)
	e.mustSleep()
	if r, err := e.wake(host.PrewakeRead); err != nil || !r.Awake {
		t.Fatalf("wake: %+v %v", r, err)
	}
	before, _ := e.hello()
	for _, name := range []string{"sleep-write.wait", "sleep-write.go"} {
		if err := os.Remove(filepath.Join(barrier, name)); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan host.SleepResult, 1)
	go func() {
		for {
			r, err := e.sleep(1)
			if err != nil {
				t.Error(err)
			}
			if err != nil || r.Asleep || r.Refused != "" && !strings.Contains(r.Refused, "journal changed") {
				done <- r
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	e.waitFile(barrier, "sleep-write.wait")
	runs := strings.Count(e.text(), `"cycle":"running"`)
	e.startCycle()
	e.eventually("the cycle's frames", func() bool { return strings.Count(e.text(), `"cycle":"running"`) > runs })
	touch(t, barrier, "sleep-write.go")
	r := <-done
	after, _ := e.hello()
	if r.Refused != "the adapter sent a frame before the sleep began" || after.Adapter != host.AdapterRunning || e.count(host.RecAdapterStarted) != 2 {
		t.Fatalf("sleep = %+v, adapter %q\n%s", r, after.Adapter, e.dump())
	}
	if before.PrewokeAt.IsZero() || !after.PrewokeAt.Equal(before.PrewokeAt) {
		t.Fatalf("prewokeAt %v before the aborted sleep, %v after", before.PrewokeAt, after.PrewokeAt)
	}
}
