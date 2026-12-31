package local

import (
	"context"
	"io"
	"os"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// A stopped daemon has released its state directory even while a copy of
// its lock's descriptor lives. A child forked by any goroutine of the
// process holds such a copy until it execs; a dup is that copy here, made
// at once and held for the whole test.
func TestStoppedDaemonReleasesItsLock(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-lock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	freshLedger(t, dir)
	lock, err := LockState(dir)
	if err != nil {
		t.Fatal(err)
	}
	child, err := syscall.Dup(int(lock.file.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(child) })
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return ServeWithOptions(ctx, dir, ready, Options{Lock: lock})
	})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	again, err := LockState(dir)
	if err != nil {
		t.Fatalf("the stopped daemon still holds its lock: %v", err)
	}
	again.Close()
	// A held lock still refuses a second one.
	held, err := LockState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if _, err := LockState(dir); err == nil {
		t.Fatal("a second lock was taken beside a held one")
	}
}
