package awake_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/awake"

	"github.com/cuejack/cuejack/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

// fake is a caffeinate stand-in: each start appends its pid and arguments
// to a file, then sleeps until killed. Never the real caffeinate.
type fake struct {
	t       *testing.T
	command string
	starts  string
}

func newFake(t *testing.T) fake {
	dir := t.TempDir()
	f := fake{t: t, command: filepath.Join(dir, "caffeinate"), starts: filepath.Join(dir, "starts")}
	script := "#!/bin/sh\necho \"$$ $*\" >> " + f.starts + "\nexec sleep 600\n"
	if err := os.WriteFile(f.command, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// pids are the started children, in order.
func (f fake) pids() []int {
	b, _ := os.ReadFile(f.starts)
	var out []int
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if id, _, ok := strings.Cut(line, " "); ok {
			n, _ := strconv.Atoi(id)
			out = append(out, n)
		}
	}
	return out
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// running counts the started children still alive.
func (f fake) running() int {
	n := 0
	for _, pid := range f.pids() {
		if alive(pid) {
			n++
		}
	}
	return n
}

// setting is the owner's value; while fail is set, a read fails.
type setting struct {
	v    atomic.Value
	fail atomic.Bool
}

func (s *setting) read(context.Context) (bool, error) {
	if s.fail.Load() {
		return false, errors.New("disk I/O error")
	}
	v, _ := s.v.Load().(string)
	return v != awake.SettingOff, nil
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func start(t *testing.T, k *awake.Keeper) (log *syncBuffer, stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	log = &syncBuffer{}
	go func() { defer close(done); k.Run(ctx, log) }()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return log, sync.OnceFunc(stop)
}

// waitStarted waits until n children have started and one runs.
func (f fake) waitStarted(n int) {
	f.t.Helper()
	testenv.Eventually(f.t, strconv.Itoa(n)+" starts", 5*time.Second, func() bool { return len(f.pids()) == n && f.running() == 1 })
}

func yes() *bool { b := true; return &b }

func waitState(t *testing.T, k *awake.Keeper, want awake.View) {
	t.Helper()
	testenv.Eventually(t, "keep awake "+want.Setting+" "+want.State, 5*time.Second, func() bool { return k.View() == want })
}

// TestKeepAwakeHoldsOnPowerAndFollowsTheSetting: the default (no value)
// holds one child tied to this process; off stops it, onPower starts one
// again, without a restart; shutdown stops it.
func TestKeepAwakeHoldsOnPowerAndFollowsTheSetting(t *testing.T) {
	f := newFake(t)
	var s setting
	s.v.Store("")
	k := awake.New(s.read, awake.Options{Command: f.command, Supported: yes(), Poll: 20 * time.Millisecond})
	_, stop := start(t, k)
	waitState(t, k, awake.View{awake.OnPower, awake.Holding})
	f.waitStarted(1)
	b, _ := os.ReadFile(f.starts)
	if want := "-s -w " + strconv.Itoa(os.Getpid()); !strings.Contains(string(b), want) {
		t.Fatalf("arguments = %q, want %q", b, want)
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(f.pids()); n != 1 {
		t.Fatalf("children started while holding = %d, want 1", n)
	}

	s.v.Store(awake.SettingOff)
	waitState(t, k, awake.View{awake.SettingOff, awake.Off})
	testenv.Eventually(t, "the child stops", 5*time.Second, func() bool { return f.running() == 0 })

	s.v.Store(awake.OnPower)
	waitState(t, k, awake.View{awake.OnPower, awake.Holding})
	f.waitStarted(2)

	stop()
	if n := f.running(); n != 0 {
		t.Fatalf("children alive after shutdown = %d", n)
	}
}

// TestKeepAwakeRestartsAChildThatEnds: a child that ends unexpectedly
// shows as failed and is started again after the backoff, one at a time.
func TestKeepAwakeRestartsAChildThatEnds(t *testing.T) {
	f := newFake(t)
	var s setting
	s.v.Store(awake.OnPower)
	k := awake.New(s.read, awake.Options{Command: f.command, Supported: yes(), Poll: 20 * time.Millisecond, Backoff: 200 * time.Millisecond})
	log, _ := start(t, k)
	waitState(t, k, awake.View{awake.OnPower, awake.Holding})
	f.waitStarted(1)
	first := f.pids()[0]
	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "failed state", 5*time.Second, func() bool { return strings.HasPrefix(k.View().State, "failed: caffeinate ended") })
	if f.running() != 0 {
		t.Fatal("a child runs during the backoff")
	}
	waitState(t, k, awake.View{awake.OnPower, awake.Holding})
	f.waitStarted(2)
	if alive(first) {
		t.Fatal("the first child still runs")
	}
	if !strings.Contains(log.String(), "cuejack keep awake: caffeinate ended") {
		t.Fatalf("log = %q", log.String())
	}
}

// TestKeepAwakeReportsAChildThatCannotStart: a missing command is failed
// with its reason, and is tried again.
func TestKeepAwakeReportsAChildThatCannotStart(t *testing.T) {
	var s setting
	s.v.Store(awake.OnPower)
	k := awake.New(s.read, awake.Options{Command: filepath.Join(t.TempDir(), "missing"), Supported: yes(), Poll: 20 * time.Millisecond})
	start(t, k)
	testenv.Eventually(t, "failed state", 5*time.Second, func() bool { return strings.HasPrefix(k.View().State, "failed: ") })
}

// TestKeepAwakeNotSupported: elsewhere than macOS the setting is read and
// shown, and no child starts.
func TestKeepAwakeNotSupported(t *testing.T) {
	f := newFake(t)
	var s setting
	s.v.Store("")
	no := false
	k := awake.New(s.read, awake.Options{Command: f.command, Supported: &no, Poll: 20 * time.Millisecond})
	start(t, k)
	waitState(t, k, awake.View{awake.OnPower, awake.Unsupported})
	s.v.Store(awake.SettingOff)
	waitState(t, k, awake.View{awake.SettingOff, awake.Unsupported})
	if len(f.pids()) != 0 {
		t.Fatal("a child started on a system without support")
	}
}

// A failed read is no setting. Nothing starts before the
// first successful read, the status says the read failed, and a later
// failed read keeps the last value read.
func TestKeepAwakeStartsNothingBeforeAGoodRead(t *testing.T) {
	f := newFake(t)
	var s setting
	s.v.Store(awake.SettingOff)
	s.fail.Store(true)
	k := awake.New(s.read, awake.Options{Command: f.command, Supported: yes(), Poll: 10 * time.Millisecond})
	start(t, k)
	waitState(t, k, awake.View{State: "failed: cannot read the setting: disk I/O error"})
	time.Sleep(100 * time.Millisecond)
	if n := len(f.pids()); n != 0 || k.View().Setting != "" {
		t.Fatalf("%d children started, view %+v, before a good read", n, k.View())
	}
	s.fail.Store(false)
	waitState(t, k, awake.View{Setting: awake.SettingOff, State: awake.Off})
	s.v.Store(awake.OnPower)
	waitState(t, k, awake.View{Setting: awake.OnPower, State: awake.Holding})
	f.waitStarted(1)
	s.v.Store(awake.SettingOff)
	s.fail.Store(true)
	time.Sleep(100 * time.Millisecond)
	if v := k.View(); v != (awake.View{Setting: awake.OnPower, State: awake.Holding}) || len(f.pids()) != 1 || f.running() != 1 {
		t.Fatalf("after failed reads: %+v, %d started, %d running", v, len(f.pids()), f.running())
	}
}

// A child that keeps ending at once for the same reason is
// logged once, while the backoff goes on.
func TestKeepAwakeLogsARepeatedExitOnce(t *testing.T) {
	dir := t.TempDir()
	command, starts := filepath.Join(dir, "caffeinate"), filepath.Join(dir, "starts")
	if err := os.WriteFile(command, []byte("#!/bin/sh\necho $$ >> "+starts+"\nexit 17\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var s setting
	s.v.Store(awake.OnPower)
	k := awake.New(s.read, awake.Options{Command: command, Supported: yes(), Poll: 3 * time.Millisecond,
		Backoff: 10 * time.Millisecond, MaxBackoff: 2 * time.Second})
	log, stop := start(t, k)
	testenv.Eventually(t, "five starts", 5*time.Second, func() bool {
		b, _ := os.ReadFile(starts)
		return strings.Count(string(b), "\n") >= 5
	})
	stop()
	if n := strings.Count(log.String(), "cuejack keep awake: caffeinate ended: exit status 17"); n != 1 {
		t.Fatalf("logged %d times:\n%s", n, log.String())
	}
}

// With a last good read of off, a read that keeps failing
// is logged once.
func TestKeepAwakeLogsARepeatedReadFailureOnceWhileOff(t *testing.T) {
	f := newFake(t)
	var s setting
	s.v.Store(awake.SettingOff)
	k := awake.New(s.read, awake.Options{Command: f.command, Supported: yes(), Poll: 3 * time.Millisecond})
	log, stop := start(t, k)
	waitState(t, k, awake.View{Setting: awake.SettingOff, State: awake.Off})
	s.fail.Store(true)
	time.Sleep(100 * time.Millisecond)
	stop()
	if n := strings.Count(log.String(), "cuejack keep awake: cannot read the setting: disk I/O error"); n != 1 {
		t.Fatalf("logged %d times:\n%s", n, log.String())
	}
}
