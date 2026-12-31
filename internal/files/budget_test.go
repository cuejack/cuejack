package files

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestHelperAdmit is the other process of TestBudgetAcrossProcesses: it is
// admitted, says so, and holds its turn until it is killed.
func TestHelperAdmit(t *testing.T) {
	state := os.Getenv("CUEJACK_TEST_ADMIT_STATE")
	if state == "" {
		t.Skip("helper process only")
	}
	err := Admit(context.Background(), state, Quota, 4, func() error {
		os.Stdout.WriteString("held\n")
		time.Sleep(time.Minute)
		return nil
	})
	if err != nil {
		os.Stdout.WriteString("err " + err.Error() + "\n")
		os.Exit(1)
	}
}

// Writers of one Mac share one budget: while another process writes under
// it, this one waits its turn (bounded, then busy); when that process
// dies, the kernel releases its lock and the turn comes.
func TestBudgetAcrossProcesses(t *testing.T) {
	state := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperAdmit$")
	cmd.Env = append(os.Environ(), "CUEJACK_TEST_ADMIT_STATE="+state)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || line != "held\n" {
		t.Fatalf("helper: %q %v", line, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := Admit(ctx, state, Quota, 4, func() error { return nil }); !errors.Is(err, ErrBusy) {
		t.Fatalf("a write while another process writes: %v", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	if err := Admit(context.Background(), state, Quota, 4, func() error { return nil }); err != nil {
		t.Fatalf("after the other process died: %v", err)
	}
}

// The spool files of every host count, and bytes linked twice (a spool
// file and its object) count once; a write over the quota is refused and
// does not run.
func TestBudgetCountsSpoolsOnce(t *testing.T) {
	state := t.TempDir()
	ctx := context.Background()
	spool := filepath.Join(state, "hosts", "s1", SpoolDir)
	if err := os.MkdirAll(spool, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spool, "sp_a"), []byte("12345"), 0o400); err != nil {
		t.Fatal(err)
	}
	objects := filepath.Join(state, Dir, "objects")
	os.MkdirAll(objects, 0o700)
	if err := os.Link(filepath.Join(spool, "sp_a"), filepath.Join(objects, "x")); err != nil {
		t.Fatal(err)
	}
	if used, err := measure(ctx, state); err != nil || used != 5 {
		t.Fatalf("usage %d %v, want the linked 5 once", used, err)
	}
	ran := false
	if err := Admit(ctx, state, 6, 2, func() error { ran = true; return nil }); !errors.Is(err, ErrQuota) || ran {
		t.Fatalf("over the quota: %v, ran %v", err, ran)
	}
	if err := Admit(ctx, state, 6, 1, func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("within it: %v, ran %v", err, ran)
	}
}

// The cap is soft by one write at most: while a measure runs, no other
// write is admitted and no imported spool file moves (both wait for the
// lock), so the measure misses nothing in flight; the write it admits is
// the one write in flight, at most MaxFileBytes.
func TestBudgetSoftCapBound(t *testing.T) {
	state := t.TempDir()
	session := filepath.Join(state, "hosts", "s1")
	sp, err := WriteSpool(context.Background(), state, Quota, session, "a.txt", []byte("abcd"))
	if err != nil {
		t.Fatal(err)
	}
	var during []error
	defer func() { scanHook = nil }()
	scanHook = func(dir string) {
		if filepath.Base(dir) != SpoolDir {
			return // between the objects and the spools
		}
		scanHook = nil
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		during = append(during, RemoveImported(ctx, state, session, sp.ID),
			Admit(ctx, state, Quota, 1, func() error { return nil }))
	}
	if err := Admit(context.Background(), state, 5, 1, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(during) != 2 || !errors.Is(during[0], ErrBusy) || !errors.Is(during[1], ErrBusy) {
		t.Fatalf("a move and a write during a measure: %v", during)
	}
	if _, err := os.Stat(SpoolPath(session, sp.ID)); err != nil {
		t.Fatalf("the spool file moved during the measure: %v", err)
	}
}

// A state path with glob characters is read literally; a hosts folder that
// cannot be read refuses (ErrUsage), never counts zero.
func TestBudgetScanIsLiteralAndRefusesUnreadable(t *testing.T) {
	ctx := context.Background()
	state := filepath.Join(t.TempDir(), "state[1]")
	spool := filepath.Join(state, "hosts", "s1", SpoolDir)
	if err := os.MkdirAll(spool, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spool, "sp_a"), []byte("abc"), 0o400); err != nil {
		t.Fatal(err)
	}
	if used, err := measure(ctx, state); err != nil || used != 3 {
		t.Fatalf("usage %d %v", used, err)
	}
	hosts := filepath.Join(state, "hosts")
	if err := os.Chmod(hosts, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(hosts, 0o700)
	if _, err := measure(ctx, state); !errors.Is(err, ErrUsage) {
		t.Fatalf("an unreadable hosts folder: %v", err)
	}
	if err := Admit(ctx, state, Quota, 1, func() error { return nil }); !errors.Is(err, ErrUsage) {
		t.Fatalf("a write with an unreadable hosts folder: %v", err)
	}
}

// A writer that holds the budget's lock delays another only up to the
// other's deadline: it is refused busy then, not held.
func TestBudgetWaitIsBounded(t *testing.T) {
	state := t.TempDir()
	if err := Admit(context.Background(), state, 10, 0, func() error { return nil }); err != nil {
		t.Fatal(err) // makes the folder and the lock file
	}
	lock, err := os.OpenFile(filepath.Join(state, Dir, lockName), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := Admit(ctx, state, 10, 1, func() error { return nil }); !errors.Is(err, ErrBusy) {
		t.Fatalf("a write while the lock is held: %v", err)
	}
	if d := time.Since(start); d > LockWait/2 {
		t.Fatalf("the refusal took %v", d)
	}
}
