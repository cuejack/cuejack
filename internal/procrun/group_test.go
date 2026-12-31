package procrun

import (
	"context"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The callers' tests check that the group is gone; this one checks the
// signals themselves.
func TestRunGroupKillsItsGroupOnEveryEnd(t *testing.T) {
	saved := signalGroup
	defer func() { signalGroup = saved }()
	var mu sync.Mutex
	var signalled []int
	signalGroup = func(pgid int, sig syscall.Signal) error {
		mu.Lock()
		signalled = append(signalled, pgid)
		mu.Unlock()
		return saved(pgid, sig)
	}
	run := func(script string, deadline time.Duration) (int, []int, error) {
		t.Helper()
		mu.Lock()
		signalled = nil
		mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), deadline)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
		err := RunGroup(ctx, cmd)
		mu.Lock()
		defer mu.Unlock()
		return cmd.Process.Pid, slices.Clone(signalled), err
	}

	// Exits at once, leaving a helper in its group: one kill, after the reap.
	pid, got, err := run("sleep 30 & exit 0", 5*time.Second)
	if err != nil || !slices.Equal(got, []int{pid}) {
		t.Fatalf("exits: %v, signals %v (pid %d)", err, got, pid)
	}
	// Never exits: the deadline kills the group, and the reap once more.
	pid, got, err = run("sleep 30 & sleep 30", 300*time.Millisecond)
	if err == nil || !slices.Equal(got, []int{pid, pid}) {
		t.Fatalf("hangs: %v, signals %v (pid %d)", err, got, pid)
	}
}
