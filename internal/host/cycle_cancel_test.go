package host

import (
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// cycleHost is a host whose turn 1 ended idle while a cycle the session
// started runs; its adapter's writes report each session/cancel with the
// last turn at that moment.
func cycleHost(t *testing.T) (*Host, *Turn, chan int) {
	input, output := io.Pipe()
	t.Cleanup(func() { input.Close(); output.Close() })
	sent := make(chan int, 4)
	h := &Host{plugins: plugins, st: NewState(), done: make(chan struct{}), spec: Spec{Incarnation: "inc_cycle", CancelMillis: 60_000}}
	t.Cleanup(func() { close(h.done) })
	old := &Turn{N: 1, TaskID: "task-old", AttemptID: "att-old", Ended: true, Idle: true}
	h.st.Turns = []*Turn{old}
	h.st.ACPSessionID = "same-session"
	h.st.Wakes = SessionWakes{Wakes: harness.Wakes{Cycle: harness.CycleRunning, CycleAt: time.Now()}}
	ad := &adapterProc{exited: make(chan struct{})}
	h.ad = ad
	ad.client = acp.NewClient(input, writerFunc(func(p []byte) (int, error) {
		var msg struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(p, &msg)
		if msg.Method == acp.MethodSessionCancel {
			h.mu.Lock()
			n := h.st.Last().N
			h.mu.Unlock()
			sent <- n
		}
		return len(p), nil
	}), nil)
	return h, old, sent
}

// The admission holds the gate as a prompt does, so the dispatch cannot write
// before it however it is scheduled (a dispatch that writes while turn 1 is
// current is correct, see TestCycleCancelReachesItsCycle); the bubble's Wait
// returns once the dispatch has run its check and only blocked goroutines
// remain.
func TestCycleCancelDoesNotReachANewPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, old, sent := cycleHost(t)
		h.admit.Lock() // a prompt's admission is in progress
		if _, err := h.cancel(CancelParams{Control: Control{Incarnation: "inc_cycle", TaskID: old.TaskID, AttemptID: old.AttemptID}}); err != nil {
			h.admit.Unlock()
			t.Fatal(err)
		}
		h.mu.Lock()
		h.st.Wakes = SessionWakes{Wakes: harness.Wakes{Cycle: harness.CycleIdle, CycleAt: time.Now()}}
		if err := h.admissibleLocked("att-new", "nonce-new"); err != nil {
			h.mu.Unlock()
			h.admit.Unlock()
			t.Fatal(err)
		}
		h.st.Turns = append(h.st.Turns, &Turn{N: 2, TaskID: "task-new", AttemptID: "att-new"})
		h.mu.Unlock()
		h.admit.Unlock()
		synctest.Wait()
		select {
		case n := <-sent:
			t.Fatalf("the cancel of the cycle after turn 1 was sent while turn %d is current", n)
		default:
		}
	})
}

// The cycle that still runs gets its session/cancel, once per cycle.
func TestCycleCancelReachesItsCycle(t *testing.T) {
	h, old, sent := cycleHost(t)
	for range 2 {
		if _, err := h.cancel(CancelParams{Control: Control{Incarnation: "inc_cycle", TaskID: old.TaskID, AttemptID: old.AttemptID}}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case n := <-sent:
		if n != 1 {
			t.Fatalf("sent while turn %d is current", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no session/cancel for the running cycle")
	}
	select {
	case <-sent:
		t.Fatal("a repeated cancel sent session/cancel again")
	case <-time.After(300 * time.Millisecond):
	}
}

// wedgedAdapter makes h's adapter a real process (/bin/sleep in its own
// group, started and stopped by this test) whose session/cancel write
// blocks until a stop begins, as a write to an adapter that does not read
// its input ends when the stop closes the pipe; h journals to a temporary
// file, so the real stop runs.
func wedgedAdapter(t *testing.T, h *Host) chan struct{} {
	t.Helper()
	j, _, err := OpenJournal(filepath.Join(t.TempDir(), JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	h.j = j
	cmd := exec.Command("/bin/sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	ad := &adapterProc{cmd: cmd, pid: pid, stdin: stdin, exited: make(chan struct{}), seen: map[int]Proc{}}
	go func() { ad.waitErr = cmd.Wait(); close(ad.exited) }()
	t.Cleanup(func() {
		if !ad.dead() {
			_ = syscall.Kill(-pid, syscall.SIGKILL) // the group this test started
			<-ad.exited
		}
	})
	writing := make(chan struct{})
	var once sync.Once
	input, output := io.Pipe()
	t.Cleanup(func() { input.Close(); output.Close() })
	ad.client = acp.NewClient(input, writerFunc(func(p []byte) (int, error) {
		once.Do(func() { close(writing) })
		for !ad.stopping.Load() { // a stop closes stdin first, before the kill
			time.Sleep(time.Millisecond)
		}
		return 0, io.ErrClosedPipe
	}), nil)
	h.mu.Lock()
	h.ad = ad
	h.mu.Unlock()
	return writing
}

func TestEndedCycleDoesNotLeaveCancelGateHeld(t *testing.T) {
	h, _, _ := cycleHost(t)
	writing := wedgedAdapter(t, h)
	h.spec.CancelMillis = 50
	h.mu.Lock()
	ad := h.ad
	c := &cycleCancel{n: 1, ad: ad, sessionID: h.st.ACPSessionID, at: h.st.Wakes.CycleAt}
	h.mu.Unlock()
	go h.sendCycleCancel(c)
	<-writing
	h.mu.Lock()
	h.st.Wakes = SessionWakes{Wakes: harness.Wakes{Cycle: harness.CycleIdle, CycleAt: time.Now()}} // the cycle ended
	h.mu.Unlock()
	// The next prompt waits at the gate meanwhile, and records whether the
	// adapter is stopped when it gets in.
	stoppedAtEntry := make(chan bool, 1)
	go func() {
		h.admit.Lock()
		stoppedAtEntry <- ad.dead()
		h.admit.Unlock()
	}()
	done := make(chan struct{})
	go func() {
		h.cycleWatchdog(c)
		close(done)
	}()
	select {
	case dead := <-stoppedAtEntry:
		if !dead {
			t.Fatal("the gate opened before the wedged adapter was stopped")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the blocked cancel write still holds the gate")
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the watchdog did not return")
	}
}

// The watchdog's stop of a wedged adapter fails: its group kill is refused,
// here EPERM for the test's own adapter only.
func TestFailedStopDoesNotReuseAdapter(t *testing.T) {
	h, _, _ := cycleHost(t)
	writing := wedgedAdapter(t, h)
	ad := h.ad
	ad.ready = true
	h.st.AdapterPID, h.st.LastPGID = ad.pid, ad.pid
	h.spec.CancelMillis = 10
	saved := signalGroup
	signalGroup = func(pgid int, sig syscall.Signal) error {
		if pgid == ad.pid {
			return syscall.EPERM
		}
		return saved(pgid, sig)
	}
	defer func() { signalGroup = saved }()
	// The claim does not depend on the stop's 10 s exit wait.
	savedWait := exitWait
	exitWait = 500 * time.Millisecond
	defer func() { exitWait = savedWait }()
	c := &cycleCancel{n: 1, ad: ad, sessionID: h.st.ACPSessionID, at: h.st.Wakes.CycleAt}
	sent := make(chan struct{})
	go func() { h.sendCycleCancel(c); close(sent) }()
	<-writing
	h.mu.Lock()
	h.st.Wakes.Cycle = harness.CycleIdle
	h.mu.Unlock()
	h.cycleWatchdog(c)
	<-sent
	h.admit.Lock()
	got, err := h.ensureAdapter(nil, nil)
	h.admit.Unlock()
	if ad.dead() {
		t.Fatal("the fault did not keep the adapter alive")
	}
	if got != nil || err == nil {
		t.Fatalf("admission after a failed stop = %v %v, want no adapter and an error", got == ad, err)
	}
}
