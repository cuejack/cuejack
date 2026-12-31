package executor_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/testenv"
)

// startGroup starts a shell script that leads its own process group, as
// the host starts an adapter; exited is closed once it is reaped.
func startGroup(t *testing.T, script string, args ...string) (cmd *exec.Cmd, exited <-chan struct{}) {
	t.Helper()
	cmd = exec.Command("/bin/sh", append([]string{"-c", script}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // the group this test started
		<-done
	})
	return cmd, done
}

func identify(t *testing.T, pid int) host.Proc {
	t.Helper()
	ids, err := host.Identify(pid)
	if err != nil || len(ids) != 1 {
		t.Fatalf("identify %d: %v %v", pid, ids, err)
	}
	return ids[0]
}

func writeOwned(t *testing.T, path string, o testenv.Owned) {
	t.Helper()
	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The journal's adapter record (boot id and start ticks on Linux) is not
// read.
func TestStallQuitsRecordedProcesses(t *testing.T) {
	cmd, exited := startGroup(t, "sleep 30")
	owned := filepath.Join(t.TempDir(), "owned")
	writeOwned(t, owned, testenv.Owned{Role: "agent", Proc: identify(t, cmd.Process.Pid)})
	quitOwned(owned, time.Now().Add(stackWait))
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("the recorded agent did not get SIGQUIT")
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGQUIT {
		t.Fatalf("the agent ended with %v, not SIGQUIT", cmd.ProcessState)
	}
}

// A record's pid now has another identity, and a signalled process runs on.
func TestStallCollectionEndsAtItsDeadline(t *testing.T) {
	cmd, exited := startGroup(t, "sleep 30")
	stale := identify(t, cmd.Process.Pid)
	stale.Start = "2000-01-01T00:00:00Z" // an earlier process that had the pid
	owned := filepath.Join(t.TempDir(), "owned")
	writeOwned(t, owned, testenv.Owned{Role: "agent", Proc: stale})
	start := time.Now()
	quitOwned(owned, start.Add(stackWait))
	if took := time.Since(start); took >= stackWait {
		t.Fatalf("the collection waited %v for a process it did not signal", took)
	}
	select {
	case <-exited:
		t.Fatal("the process with another identity was signalled")
	default:
	}
	// A recorded host that ignores SIGQUIT outlives the collection, which
	// still ends at its deadline, well before stackWait.
	ready := filepath.Join(t.TempDir(), "ready")
	deaf, _ := startGroup(t, `trap "" QUIT; : > "$0"; exec sleep 30`, ready)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	live := filepath.Join(t.TempDir(), "owned")
	writeOwned(t, live, testenv.Owned{Role: "host", Proc: identify(t, deaf.Process.Pid)})
	start = time.Now()
	quitOwned(live, start.Add(time.Second))
	if took := time.Since(start); took < time.Second || took >= stackWait {
		t.Fatalf("the collection took %v, not its deadline of 1 s", took)
	}
}
