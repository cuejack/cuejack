package claude

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/procrun"
)

// A claude child runs in its own process group: at the deadline the group
// is killed, a descendant holding stdout is not waited for past the drain
// bound, and the call says it did not finish in time. The context ends
// only once the descendant's pid is recorded, and the bound is measured
// from there: a fixed deadline can kill the script before it writes the
// pid file under load; a context that ends is what a deadline does.
func TestClaudeChildIsBounded(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "descendant")
	fake := filepath.Join(dir, "claude")
	// Written whole by mv, so a read never sees a partial pid.
	script := "#!/bin/sh\n/bin/sleep 30 &\necho $! > " + pidFile + ".tmp\nmv " + pidFile + ".tmp " + pidFile + "\nexec /bin/sleep 30\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	run, err := runner(integration.Env{RunGroup: procrun.RunGroup}, fake, configRoot{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := run(ctx, "--version")
		done <- err
	}()
	var pid int
	for wait := time.Now().Add(10 * time.Second); pid == 0 && time.Now().Before(wait); pid = readPID(pidFile) {
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	cancel()
	err = <-done
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the call took %s after the deadline", took)
	}
	if pid == 0 {
		t.Fatal("the descendant's pid was not recorded")
	}
	if err == nil || !strings.Contains(err.Error(), "did not finish in time") {
		t.Fatalf("err %v", err)
	}
	gone(t, "bounded", pid)
}

// gone waits up to 3 s for pid to be gone, then kills it and fails.
func gone(t *testing.T, what string, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("%s: descendant %d outlived the call", what, pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// readPID reads a pid file; zero while it is absent or holds no pid.
func readPID(file string) int {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

// A claude whose leader exits normally while a descendant holds stdout answers
// once it is reaped: the descendant goes with its group, which ends the read (a
// drain bound must not cut it off); no identity lookup runs: a ps that never
// answers, first on PATH, is never called, also on the deadline path. The
// hanging one is stopped only once its helper's pid is recorded: a fixed
// deadline can kill the script before it writes the pid file under load (the
// cause TestVersionCheckCannotHang had); a context that ends is what a deadline
// does, so the path is the same. The one that exits is timed from its last
// step, not from its start.
//
// A timing test: the 2 s bound after the cancel is the product bound it
// measures, kept strict. It fails when the runner ignores the caller's cancel
// (context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)) or honors it
// late (the cancel propagated 4 s late).
func TestClaudeChildLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	psLog := filepath.Join(dir, "ps-called")
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte("#!/bin/sh\ntouch "+psLog+"\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	for _, c := range []struct {
		name, tail string
		hangs      bool
	}{{"exits", "echo '2.1.290 (Claude Code)'\necho > " + filepath.Join(dir, "exits.done") + "\n", false}, {"hangs", "exec sleep 30\n", true}} {
		pidFile := filepath.Join(dir, c.name+".pid")
		fake := filepath.Join(dir, c.name)
		// Written whole by mv, so a read never sees a partial pid.
		script := "#!/bin/sh\n/bin/sleep 30 &\necho $! > " + pidFile + ".tmp\nmv " + pidFile + ".tmp " + pidFile + "\n" + c.tail
		if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		run, err := runner(integration.Env{RunGroup: procrun.RunGroup}, fake, configRoot{})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		var out []byte
		go func() {
			var err error
			out, err = run(ctx, "--version")
			done <- err
		}()
		// The time is measured from the script's state, never from its
		// start: the one that exits from its last step (exits.done), the
		// one that hangs from the cancel once its helper's pid is recorded.
		marker := filepath.Join(dir, "exits.done")
		if c.hangs {
			marker = pidFile
		}
		var start time.Time
		for wait := time.Now().Add(30 * time.Second); start.IsZero(); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(marker); err == nil && (!c.hangs || readPID(pidFile) != 0) {
				start = time.Now()
			} else if len(done) > 0 {
				if c.hangs {
					t.Fatalf("%s: the call ended before the helper's pid was recorded", c.name)
				}
				start = time.Now() // ended before the marker was seen
			} else if time.Now().After(wait) {
				cancel()
				t.Fatalf("%s: the script did not write %s", c.name, marker)
			}
		}
		if c.hangs {
			cancel()
		}
		err = <-done
		took := time.Since(start)
		cancel()
		if (err == nil) == c.hangs || (!c.hangs && !strings.Contains(string(out), "2.1.290")) || took > 2*time.Second {
			t.Fatalf("%s: %q %v after %s", c.name, out, err, took)
		}
		// The canceled call ended at its deadline (the cancel), not with
		// the command's own failure.
		if c.hangs && !strings.Contains(err.Error(), "did not finish in time") {
			t.Fatalf("%s: %v", c.name, err)
		}
		pid := readPID(pidFile)
		if pid == 0 {
			t.Fatalf("%s: the helper's pid was not recorded", c.name)
		}
		gone(t, c.name, pid)
	}
	if _, err := os.Stat(psLog); !os.IsNotExist(err) {
		t.Fatal("ps ran on the cleanup path")
	}
}

func TestClaudeTokenStatus(t *testing.T) {
	st := integrationStatus{}
	if got := tokenStatus(st); !strings.HasPrefix(got, "no token data: the plugin is not installed") {
		t.Fatal(got)
	}
	st.Installed = true
	if got := tokenStatus(st); !strings.HasPrefix(got, "no token data: the loaded plugin has no usage hook command") {
		t.Fatal(got)
	}
	st.UsageHook = UsageHookArgv("/old/cuejack", "/state")
	if got := tokenStatus(st); !strings.Contains(got, "(no token data)") || !strings.Contains(got, "/old/cuejack") {
		t.Fatal(got)
	}
	st.LoadedCurrent = true
	if got := tokenStatus(st); strings.Contains(got, "no token data") || !strings.Contains(got, "usage spool") {
		t.Fatal(got)
	}
}
