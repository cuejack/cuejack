package host_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
)

// claude makes a session's provider Claude, whose plugin announces every
// self-started cycle as a wake: only such sessions sleep.
func claudeSpec(s *host.Spec) { s.Profile.Provider = "claude" }

func (e *env) sleep(quietMillis int64) (host.SleepResult, error) {
	var r host.SleepResult
	err := e.call(host.MethodSleep, host.SleepParams{Incarnation: "inc_test", QuietMillis: quietMillis}, &r)
	return r, err
}

// mustSleep asks until the host stops its adapter: the journal must first
// be still for the window (the turn's last records come after its end).
func (e *env) mustSleep() {
	e.t.Helper()
	e.eventually("the adapter asleep", func() bool {
		r, err := e.sleep(1)
		if err != nil {
			e.t.Fatalf("sleep: %v\n%s", err, e.dump())
		}
		return r.Asleep
	})
}

// fakeSession is the fake agent's stored session: its history and config.
func (e *env) fakeSession() (history []string, config map[string]string) {
	e.t.Helper()
	h, err := e.hello()
	if err != nil {
		e.t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(e.agent, h.ACPSessionID+".json"))
	if err != nil {
		e.t.Fatal(err)
	}
	var s struct {
		History []struct{ Role, Text string }
		Config  map[string]string
	}
	if err := json.Unmarshal(b, &s); err != nil {
		e.t.Fatal(err)
	}
	for _, m := range s.History {
		if m.Role == "user" {
			history = append(history, m.Text)
		}
	}
	return history, s.Config
}

// An idle adapter sleeps: the host journals it, closes the session, and the
// adapter exits; hello says asleep. The next prompt starts a new adapter
// that resumes the same session (no replay) with its settings applied
// again, and the turn runs as on an awake adapter.
func TestSleepAndWakeWithResume(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Profile.Effort = "claude", "high" })
	e.start("FAKE_ACP_RESUME=1", "FAKE_ACP_LOAD_DEFAULTS=1")
	if _, err := promptWith(e, "att-1", "nonce-sleep-1", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-b"}}); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	e.mustSleep()
	h, _ := e.hello()
	if h.Adapter != host.AdapterAsleep || e.count(host.RecAdapterSleep) != 1 || e.count(host.RecAdapterExited) != 1 {
		t.Fatalf("hello adapter %q\n%s", h.Adapter, e.dump())
	}
	if b, _ := os.ReadFile(filepath.Join(e.agent, "closes.log")); strings.TrimSpace(string(b)) != h.ACPSessionID {
		t.Fatalf("closes.log %q, session %s", b, h.ACPSessionID)
	}
	if r, err := e.sleep(1); err != nil || r.Asleep || r.Refused != "no adapter runs" {
		t.Fatalf("a second sleep: %+v %v", r, err)
	}
	e.mustPrompt("task-1", "att-2", "nonce-sleep-2", "again")
	v := e.phase(host.PhaseEnded)
	if v.Settings["model"] != "fake-b" || v.Settings["thought_level"] != "high" {
		t.Fatalf("settings after the wake: %v", v.Settings)
	}
	if h, _ := e.hello(); h.Adapter != host.AdapterRunning {
		t.Fatalf("hello adapter %q after the wake", h.Adapter)
	}
	if m := e.last(host.RecSessionLoaded); m["method"] != "session/resume" || m["purpose"] != "resume" {
		t.Fatalf("the wake did not resume: %v", m)
	}
	history, config := e.fakeSession()
	if len(history) != 2 || !strings.Contains(history[1], "again") || config["model"] != "fake-b" || config["effort"] != "high" {
		t.Fatalf("the session after the wake: %q %v", history, config)
	}
	if e.promptsSent("nonce-sleep-1") != 1 || e.promptsSent("nonce-sleep-2") != 1 {
		t.Fatal("a prompt was sent twice")
	}
}

// A session that sleeps over a Homebrew upgrade, which deletes the version
// that made its spec, reports after its wake.
func TestWakeAfterAKegIsGone(t *testing.T) {
	t.Parallel()
	prefix := t.TempDir()
	opt := filepath.Join(prefix, "opt", "cuejack")
	install := func(version string) string {
		keg := filepath.Join(prefix, "Cellar", "cuejack", version)
		bin := filepath.Join(keg, "bin", "cuejack")
		data, err := os.ReadFile(os.Args[0])
		os.Remove(opt)
		if err = errors.Join(err, os.MkdirAll(filepath.Dir(bin), 0o755), os.MkdirAll(filepath.Dir(opt), 0o755),
			os.WriteFile(bin, data, 0o755), os.Symlink(keg, opt)); err != nil {
			t.Fatal(err)
		}
		return keg
	}
	old := install("1")
	cmd := exec.Command(filepath.Join(old, "bin", "cuejack"))
	cmd.Env = append(os.Environ(), roleEnv+"=bridge-path")
	bridge, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(s *host.Spec) { claudeSpec(s); s.Bridge.Command = string(bridge) })
	e.start("FAKE_ACP_RESUME=1")
	e.mustPrompt("task-1", "att-1", "nonce-keg-1", "hello")
	e.phase(host.PhaseEnded)
	e.mustSleep()
	install("2")
	if err := os.RemoveAll(old); err != nil {
		t.Fatal(err)
	}
	e.mustPrompt("task-1", "att-2", "nonce-keg-2", "again fake:report")
	e.phase(host.PhaseEnded)
	if e.count(host.RecReport) != 1 {
		t.Fatalf("no report after the wake\n%s", e.dump())
	}
}

// Without the resume capability the wake loads the session as before; a
// resume that fails falls back to a load, and the record says why.
func TestWakeLoadsWithoutResume(t *testing.T) {
	t.Parallel()
	for _, resume := range []string{"", "error"} {
		t.Run("resume="+resume, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, claudeSpec)
			e.start("FAKE_ACP_RESUME=" + resume)
			e.mustPrompt("task-1", "att-1", "nonce-load-1", "hello")
			e.phase(host.PhaseEnded)
			e.mustSleep()
			e.mustPrompt("task-1", "att-2", "nonce-load-2", "again")
			e.phase(host.PhaseEnded)
			m := e.last(host.RecSessionLoaded)
			if m["method"] != nil || (resume == "error") != (m["resumeError"] != nil) {
				t.Fatalf("session_loaded %v", m)
			}
			if history, _ := e.fakeSession(); len(history) != 2 {
				t.Fatalf("history %q", history)
			}
		})
	}
}

// Nothing stops while work is owed: a running turn, a waiting permission
// request, the session's own background work, or a journal that changed
// within the window. The adapter keeps running.
func TestSleepRefusedWhileOwed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	e.start()
	refused := func(quiet int64, want string) {
		t.Helper()
		r, err := e.sleep(quiet)
		if err != nil || r.Asleep || !strings.Contains(r.Refused, want) {
			t.Fatalf("sleep = %+v %v, want refused %q\n%s", r, err, want, e.dump())
		}
		if h, _ := e.hello(); h.Adapter != host.AdapterRunning || e.count(host.RecAdapterSleep) != 0 {
			t.Fatalf("the adapter stopped: %q", h.Adapter)
		}
	}
	e.mustPrompt("task-1", "att-1", "nonce-owed-1", "fake:permit")
	e.eventually("a held approval", func() bool { h, _ := e.hello(); return len(h.Approvals) == 1 })
	refused(1, "turn 1 is running")
	h, _ := e.hello()
	if err := e.call(host.MethodDecide, host.DecideParams{Control: ctl("task-1", "att-1"), ApprovalID: h.Approvals[0].ApprovalID, OptionID: "allow"}, &host.ApprovalView{}); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	e.mustPrompt("task-1", "att-2", "nonce-owed-2", "fake:wake-task=shell:600000")
	e.phase(host.PhaseEnded)
	e.eventually("one wake", func() bool { h, err := e.hello(); return err == nil && kinds(h.Wakes) == "shell" })
	refused(1, "its background work will wake it")
	refused(3_600_000, "") // whatever comes first, it stays
	// A wake holds it, a typed reason.
	if r, _ := e.sleep(1); r.Awake == nil || *r.Awake != (host.AwakeReason{Kind: host.AwakeWake, Count: 1}) {
		t.Fatalf("awake = %+v, want one wake", r.Awake)
	}
}

func TestSleepRefusalNamesWhatHoldsIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	e.start()
	if r, err := e.sleep(1); err != nil || r.Awake != nil || r.Refused != "no adapter runs" {
		t.Fatalf("no adapter: %+v %v", r, err)
	}
	e.mustPrompt("task-1", "att-1", "nonce-held-1", "fake:background")
	e.phase(host.PhaseEnded)
	pid := e.waitPID("background.pid")
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if r, err := e.sleep(3_600_000); err != nil || r.Awake != nil || !strings.Contains(r.Refused, "journal changed") {
		t.Fatalf("inside the window: %+v %v", r, err)
	}
	var r host.SleepResult
	e.eventually("the background refusal", func() bool {
		var err error
		r, err = e.sleep(1)
		return err == nil && r.Awake != nil
	})
	if r.Asleep || *r.Awake != (host.AwakeReason{Kind: host.AwakeBackground, Count: 1}) || r.Awake.String() != "1 background process" {
		t.Fatalf("sleep = %+v %+v\n%s", r, r.Awake, e.dump())
	}
	if h, _ := e.hello(); h.Adapter != host.AdapterRunning || e.count(host.RecAdapterSleep) != 0 {
		t.Fatalf("the adapter stopped: %q", h.Adapter)
	}
}

// Claude Code's own file watcher runs in a group of its own for the rest of
// the session. It is no work of the agent: no idle record lists it, the
// adapter sleeps, and the sleep ends it.
func TestTheCLIsFileWatcherKeepsNoSessionAwake(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	e.start("FAKE_ACP_RESUME=1")
	e.mustPrompt("task-1", "att-1", "nonce-watcher-1", "fake:cli-watcher")
	e.phase(host.PhaseEnded)
	pid := e.waitPID("watcher.pid")
	e.waitPID("git.pid") // the whole watcher runs
	e.eventually("idle", func() bool { return e.count(host.RecIdle) == 1 })
	if idle := e.last(host.RecIdle); idle["background"] != nil || idle["backgroundUnknown"] != nil {
		t.Fatalf("idle = %v", idle)
	}
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("the watcher ended before the sleep")
	}
	e.mustSleep()
	if syscall.Kill(-pid, 0) == nil {
		t.Fatal("the sleep left the watcher")
	}
	e.mustPrompt("task-2", "att-2", "nonce-watcher-2", "hello")
	e.phase(host.PhaseEnded)
}

// A watcher that starts right before the listing which decides the sleep is
// ended too: one listing both leaves it out of the work and records it. The
// stand-in ps starts it, so no earlier look of the host can have seen it.
func TestSleepEndsAWatcherAsNewAsItsListing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	psDir := t.TempDir()
	in := func(name string) string { return "'" + filepath.Join(e.agent, name) + "'" }
	// Every listing after the mark waits for the whole watcher, so another
	// look of the host cannot let the sleep's listing run ahead.
	script := "#!/bin/sh\ncase \"$*\" in *-A*) if [ -e '" + filepath.Join(psDir, "armed") + "' ]; then\n: > " + in("watch") +
		"\nwhile [ ! -s " + in("git.pid") + " ] || [ ! -s " + in("watcher.pid") + " ]; do sleep 0.01; done\nfi ;; esac\nexec /bin/ps \"$@\"\n"
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	e.start("PATH=" + psDir + ":/usr/bin:/bin")
	e.mustPrompt("task-1", "att-1", "nonce-new-watcher", "fake:held-watcher")
	e.phase(host.PhaseEnded)
	e.eventually("idle", func() bool { return e.count(host.RecIdle) == 1 })
	touch(t, psDir, "armed")
	e.mustSleep()
	if pid := e.waitPID("watcher.pid"); syscall.Kill(-pid, 0) == nil {
		t.Fatalf("the sleep left the watcher\n%s", e.dump())
	}
}

// The same command under a tool command's shell is the agent's work.
func TestAnAgentsFileWatcherKeepsItAwake(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-watcher-1", "fake:own-watcher")
	e.phase(host.PhaseEnded)
	e.waitPID("watcher.pid")
	var r host.SleepResult
	e.eventually("the background refusal", func() bool {
		var err error
		r, err = e.sleep(1)
		return err == nil && r.Awake != nil
	})
	if r.Asleep || r.Awake.Kind != host.AwakeBackground || r.Awake.Count != 4 {
		t.Fatalf("sleep = %+v %+v\n%s", r, r.Awake, e.dump())
	}
}

func TestAwakeReasonWords(t *testing.T) {
	for r, want := range map[host.AwakeReason]string{
		{Kind: host.AwakeBackground, Count: 1}: "1 background process",
		{Kind: host.AwakeBackground, Count: 3}: "3 background processes",
		{Kind: host.AwakeUnchecked}:            "processes not checked",
		{Kind: host.AwakeWake, Count: 2}:       "2 scheduled wakes",
		{Kind: host.AwakeCycle}:                "a cycle it started runs",
		{Kind: host.AwakeApproval, Count: 1}:   "1 approval waits",
		{Kind: host.AwakeQuestion, Count: 2}:   "2 questions wait",
		{Kind: host.AwakeHarness}:              "", // no text: every row of such a harness would repeat it
		{Kind: host.AwakeOwed}:                 "work is owed",
	} {
		if got := r.String(); got != want {
			t.Errorf("%+v = %q, want %q", r, got, want)
		}
	}
}

// A prompt and a sleep that come together never lose the turn: either the
// prompt is admitted first and the sleep is refused, or the adapter sleeps
// first and the prompt wakes it. The prompt is sent once.
func TestPromptRacesSleep(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	e.start("FAKE_ACP_RESUME=1")
	e.mustPrompt("task-1", "att-0", "nonce-race-0", "hello")
	e.phase(host.PhaseEnded)
	for i := 1; i <= 4; i++ {
		nonce := "nonce-race-" + string(rune('0'+i))
		var wg sync.WaitGroup
		var r host.SleepResult
		var serr, perr error
		wg.Add(2)
		go func() { defer wg.Done(); r, serr = e.sleep(1) }()
		go func() {
			defer wg.Done()
			_, perr = e.prompt("task-1", "att-"+nonce, nonce, "race")
		}()
		wg.Wait()
		if serr != nil || perr != nil {
			t.Fatalf("round %d: sleep %v, prompt %v\n%s", i, serr, perr, e.dump())
		}
		e.phase(host.PhaseEnded)
		if e.promptsSent(nonce) != 1 {
			t.Fatalf("round %d: prompt sent %d times (asleep %v)", i, e.promptsSent(nonce), r.Asleep)
		}
	}
}

// sleepDuringClose starts a sleep whose session/close the fake holds
// (FAKE_ACP_CLOSE=hold), runs during while it is held, then releases it and
// returns the sleep's answer.
func (e *env) sleepDuringClose(during func()) host.SleepResult {
	e.t.Helper()
	type answer struct {
		r   host.SleepResult
		err error
	}
	done := make(chan answer, 1)
	go func() {
		for {
			r, err := e.sleep(1)
			if err != nil || r.Asleep || r.Interrupted != "" {
				done <- answer{r, err}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	e.eventually("session/close held", func() bool { _, err := os.Stat(filepath.Join(e.agent, "close.wait")); return err == nil })
	during()
	if err := os.WriteFile(filepath.Join(e.agent, "close.release"), nil, 0o600); err != nil {
		e.t.Fatal(err)
	}
	a := <-done
	if a.err != nil {
		e.t.Fatalf("sleep: %v\n%s", a.err, e.dump())
	}
	return a.r
}

// startCycle makes the fake start the cycle its prompt armed.
func (e *env) startCycle() {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.agent, "cycle"), nil, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// waitFile waits for a barrier's file in dir.
func (e *env) waitFile(dir, name string) {
	e.t.Helper()
	e.eventually(name, func() bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil })
}

func touch(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFrameDuringTheCheckRefusesTheSleep(t *testing.T) {
	t.Parallel()
	barrier := t.TempDir()
	touch(t, barrier, "permission.go")
	touch(t, barrier, "sleep-write.go")
	e := newEnv(t, claudeSpec)
	e.start("CUEJACK_TEST_BARRIER=" + barrier)
	e.mustPrompt("task-1", "att-1", "nonce-chk-1", "fake:cycle")
	e.phase(host.PhaseEnded)
	e.eventually("the turn's idle edge", func() bool { h, _ := e.hello(); return h.Wakes != nil && h.Wakes.Cycle == "idle" })
	type answer struct {
		r   host.SleepResult
		err error
	}
	done := make(chan answer, 1)
	go func() {
		for {
			r, err := e.sleep(1)
			if err != nil || r.Asleep || r.Refused != "" && !strings.Contains(r.Refused, "journal changed") {
				done <- answer{r, err}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	e.waitFile(barrier, "sleep-check.wait")
	e.startCycle()
	e.eventually("the cycle's frames", func() bool { return strings.Count(e.text(), `"cycle":"idle"`) == 2 })
	touch(t, barrier, "sleep-check.go")
	a := <-done
	if a.err != nil || a.r.Asleep || a.r.Refused != "the adapter sent a frame during the check" {
		t.Fatalf("sleep = %+v %v", a.r, a.err)
	}
	if h, _ := e.hello(); h.Adapter != host.AdapterRunning || e.count(host.RecAdapterSleep) != 0 || e.count(host.RecAdapterExited) != 0 {
		t.Fatalf("hello adapter %q\n%s", h.Adapter, e.dump())
	}
}

func TestFrameBeforeTheFirstWriteAbortsTheSleep(t *testing.T) {
	t.Parallel()
	barrier := t.TempDir()
	touch(t, barrier, "permission.go")
	touch(t, barrier, "sleep-check.go")
	e := newEnv(t, claudeSpec)
	e.start("CUEJACK_TEST_BARRIER="+barrier, "FAKE_ACP_RESUME=1")
	e.mustPrompt("task-1", "att-1", "nonce-fw-1", "fake:cycle")
	e.phase(host.PhaseEnded)
	e.eventually("the turn's idle edge", func() bool { h, _ := e.hello(); return h.Wakes != nil && h.Wakes.Cycle == "idle" })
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
	e.startCycle()
	e.eventually("the cycle's frames", func() bool { return strings.Count(e.text(), `"cycle":"running"`) == 2 })
	touch(t, barrier, "sleep-write.go")
	r := <-done
	if r.Asleep || r.Refused != "the adapter sent a frame before the sleep began" || e.count(host.RecSleepAborted) != 1 || e.count(host.RecAdapterExited) != 0 {
		t.Fatalf("sleep = %+v\n%s", r, e.dump())
	}
	if _, err := os.Stat(filepath.Join(e.agent, "closes.log")); err == nil {
		t.Fatal("session/close reached the adapter")
	}
	if h, _ := e.hello(); h.Adapter != host.AdapterRunning {
		t.Fatalf("hello adapter %q", h.Adapter)
	}
	// It goes on: the cycle ends and the next prompt uses the same adapter.
	e.eventually("the cycle's end", func() bool { return strings.Count(e.text(), `"cycle":"idle"`) == 2 })
	e.mustPrompt("task-1", "att-2", "nonce-fw-2", "again")
	e.phase(host.PhaseEnded)
	if e.count(host.RecAdapterStarted) != 1 {
		t.Fatal("a new adapter started")
	}
}

// The adapter starts a cycle during session/close.
func TestWorkAfterTheCloseIsStoppedAndTold(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, prompt string
		stopped      bool
	}{
		{"running at the exit", "fake:cycle fake:cycle-hang", true},
		{"ended before the exit", "fake:cycle", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, claudeSpec)
			e.start("FAKE_ACP_CLOSE=hold")
			e.mustPrompt("task-1", "att-1", "nonce-late-1", c.prompt)
			e.phase(host.PhaseEnded)
			e.eventually("the turn's idle edge", func() bool { h, _ := e.hello(); return h.Wakes != nil && h.Wakes.Cycle == "idle" })
			r := e.sleepDuringClose(func() {
				e.startCycle()
				e.eventually("the running edge", func() bool { return strings.Count(e.text(), `"cycle":"running"`) == 2 })
				if !c.stopped {
					e.eventually("the cycle's end", func() bool { return strings.Count(e.text(), `"cycle":"idle"`) == 2 })
				}
			})
			ws := e.wakesRecords()
			h, _ := e.hello()
			if !c.stopped {
				if !r.Asleep || e.count(host.RecSleepStoppedWork) != 0 || h.Adapter != host.AdapterAsleep {
					t.Fatalf("sleep = %+v\n%s", r, e.dump())
				}
				return
			}
			if r.Asleep || r.Interrupted == "" || e.count(host.RecSleepStoppedWork) != 1 || ws[len(ws)-1].Reason != host.SleptReason || h.Adapter == host.AdapterAsleep {
				t.Fatalf("sleep = %+v hello %q\n%s", r, h.Adapter, e.dump())
			}
			// The next prompt runs as after any adapter exit.
			e.mustPrompt("task-1", "att-2", "nonce-late-2", "again")
			e.phase(host.PhaseEnded)
		})
	}
}

// A permission request during the stop is lost with its adapter, journaled
// as at any adapter exit, never answered; the safety net tells it.
func TestPermissionDuringSleepIsLost(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	e.start("FAKE_ACP_CLOSE=hold")
	e.mustPrompt("task-1", "att-1", "nonce-perm-1", "fake:cycle fake:cycle-permit")
	e.phase(host.PhaseEnded)
	e.eventually("the turn's idle edge", func() bool { h, _ := e.hello(); return h.Wakes != nil && h.Wakes.Cycle == "idle" })
	r := e.sleepDuringClose(func() {
		e.startCycle()
		e.eventually("the permission request", func() bool { return e.count(host.RecApprovalRequested) == 1 })
	})
	if r.Asleep || r.Interrupted == "" || e.count(host.RecApprovalLost) != 1 || e.count(host.RecApprovalDecided) != 0 || e.count(host.RecSleepStoppedWork) != 1 {
		t.Fatalf("sleep = %+v\n%s", r, e.dump())
	}
	if h, _ := e.hello(); h.Adapter == host.AdapterAsleep || len(h.Approvals) != 0 {
		t.Fatalf("hello %+v", h)
	}
}

// The sink is held until the process is reaped.
func TestRequestReadBeforeTheExitIsLostWithIt(t *testing.T) {
	t.Parallel()
	barrier := t.TempDir()
	touch(t, barrier, "sleep-check.go")
	touch(t, barrier, "sleep-write.go")
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	e.start("FAKE_ACP_CLOSE=hold", "CUEJACK_TEST_BARRIER="+barrier)
	e.mustPrompt("task-1", "att-1", "nonce-drain-1", "fake:cycle fake:cycle-permit")
	e.phase(host.PhaseEnded)
	e.eventually("the turn's idle edge", func() bool { h, _ := e.hello(); return h.Wakes != nil && h.Wakes.Cycle == "idle" })
	var pid int
	for _, r := range e.records() {
		if r.Type == host.RecAdapterStarted {
			var v struct{ PID int }
			_ = json.Unmarshal(r.Data, &v)
			pid = v.PID
		}
	}
	r := e.sleepDuringClose(func() {
		e.startCycle()
		e.waitFile(barrier, "permission.wait") // read, not yet journaled
		touch(t, e.agent, "close.release")
		// The adapter exits at stdin EOF; it is reaped before the sink goes on.
		e.eventually("the adapter reaped", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
		touch(t, barrier, "permission.go")
	})
	seq := map[string]int64{}
	for _, rec := range e.records() {
		if _, ok := seq[rec.Type]; !ok {
			seq[rec.Type] = rec.Seq
		}
	}
	if r.Asleep || seq[host.RecApprovalRequested] == 0 || seq[host.RecApprovalRequested] > seq[host.RecAdapterExited] ||
		e.count(host.RecApprovalLost) != 1 || e.count(host.RecApprovalDecided) != 0 {
		t.Fatalf("sleep = %+v\n%s", r, e.dump())
	}
	if h, _ := e.hello(); len(h.Approvals) != 0 {
		t.Fatalf("a request of the gone adapter is pending: %+v", h.Approvals)
	}
}

// Codex starts a goal continuation unannounced, and a generic ACP agent says
// nothing of its own work.
func TestOnlyAnnouncingHarnessesSleep(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"codex", ""} {
		e := newEnv(t, func(s *host.Spec) {
			if s.Profile.Provider = provider; provider == "codex" {
				s.Profile.Path = "/bin/echo"
			}
		})
		e.start()
		e.mustPrompt("task-1", "att-1", "nonce-only-1", "hello")
		e.phase(host.PhaseEnded)
		time.Sleep(50 * time.Millisecond)
		if r, err := e.sleep(1); err != nil || r.Asleep || r.Refused != "its harness does not announce the work it starts by itself" ||
			r.Awake == nil || r.Awake.Kind != host.AwakeHarness {
			t.Fatalf("provider %q: sleep = %+v %v", provider, r, err)
		}
	}
}

// A session/close that fails still ends in a clean sleep: the adapter is
// stopped by stdin EOF and the stop, and the next prompt wakes it.
func TestSleepWhenCloseFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	e.start("FAKE_ACP_CLOSE=error")
	e.mustPrompt("task-1", "att-1", "nonce-cf-1", "hello")
	e.phase(host.PhaseEnded)
	e.mustSleep()
	if h, _ := e.hello(); h.Adapter != host.AdapterAsleep {
		t.Fatalf("hello adapter %q", h.Adapter)
	}
	e.mustPrompt("task-1", "att-2", "nonce-cf-2", "again")
	e.phase(host.PhaseEnded)
}

func TestWakeAfterResumeHangs(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	e.start("FAKE_ACP_RESUME=hang", "CUEJACK_TEST_SETUP_TIMEOUT=1s")
	e.mustPrompt("task-1", "att-1", "nonce-hang-1", "hello")
	e.phase(host.PhaseEnded)
	e.mustSleep()
	e.mustPrompt("task-1", "att-2", "nonce-hang-2", "again")
	e.phase(host.PhaseEnded)
	m := e.last(host.RecSessionLoaded)
	if m["method"] != nil || !strings.Contains(fmt.Sprint(m["resumeError"]), "session/resume") || e.count(host.RecAdapterStarted) != 3 {
		t.Fatalf("session_loaded %v\n%s", m, e.dump())
	}
	if history, _ := e.fakeSession(); len(history) != 2 {
		t.Fatalf("history %q", history)
	}
}

func TestReaderHeldPastTheStopBound(t *testing.T) {
	t.Parallel()
	barrier := t.TempDir()
	touch(t, barrier, "sleep-check.go")
	touch(t, barrier, "sleep-write.go")
	e := newEnv(t, claudeSpec)
	e.start("FAKE_ACP_CLOSE=hold", "CUEJACK_TEST_BARRIER="+barrier, "CUEJACK_TEST_READER_WAIT=300ms")
	e.mustPrompt("task-1", "att-1", "nonce-held-1", "fake:cycle fake:cycle-permit")
	e.phase(host.PhaseEnded)
	e.eventually("the turn's idle edge", func() bool { h, _ := e.hello(); return h.Wakes != nil && h.Wakes.Cycle == "idle" })
	r := e.sleepDuringClose(func() {
		e.startCycle()
		e.waitFile(barrier, "permission.wait") // read, held before the journal
	})
	if r.Asleep || !strings.Contains(r.Interrupted, "did not finish") {
		t.Fatalf("sleep = %+v\n%s", r, e.dump())
	}
	if h, _ := e.hello(); h.Adapter == host.AdapterAsleep {
		t.Fatal("an incomplete stop says asleep")
	}
	if _, err := e.prompt("task-1", "att-2", "nonce-held-2", "again"); rpcCode(err) != host.CodeBusy {
		t.Fatalf("a replacement during the held reader: %v\n%s", err, e.dump())
	}
	touch(t, barrier, "permission.go")
	e.eventually("the old request lost", func() bool { return e.count(host.RecApprovalLost) == 1 })
	e.mustPrompt("task-1", "att-2", "nonce-held-2", "again")
	e.phase(host.PhaseEnded)
	var lost, started int64
	for _, rec := range e.records() {
		switch rec.Type {
		case host.RecApprovalLost:
			lost = rec.Seq
		case host.RecAdapterStarted:
			started = rec.Seq
		}
	}
	if lost == 0 || lost > started || e.count(host.RecApprovalDecided) != 0 {
		t.Fatalf("the old request was not settled before the new adapter\n%s", e.dump())
	}
}

// Only a recovery's load searches them for the nonce
// (TestRestartRecoveryFindsNonce).
func TestLoadReplayIsNotActivity(t *testing.T) {
	for _, resume := range []string{"", "error", "1"} {
		t.Run("resume="+resume, func(t *testing.T) {
			e := newEnv(t, claudeSpec)
			e.start("FAKE_ACP_RESUME=" + resume)
			e.mustPrompt("task-1", "att-1", "nonce-load-1", "history")
			e.phase(host.PhaseEnded)
			e.mustSleep()
			before := e.count(host.RecActivity)
			if r, err := e.wake(host.PrewakeRead); err != nil || !r.Awake {
				t.Fatalf("wake = %+v %v", r, err)
			}
			e.mustSleep() // the sleep flushes the compactor: every activity is durable
			if after := e.count(host.RecActivity); after != before {
				t.Fatalf("the replay was journaled as activity: %d records before, %d after", before, after)
			}
		})
	}
}
