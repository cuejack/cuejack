package executor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// A host that holds its session's lock without serving its link (it
// starts or exits) logs nothing until the wait lasts UnreachableAfter;
// then the driver logs it once.
func TestHeldHostLockQuietUntilBound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := ctRoot(t)
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sid, dir := ctSession(t, s, root)
	// The test holds the lock as a starting host does.
	held, err := os.OpenFile(filepath.Join(dir, "host.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	const bound = time.Hour
	d := &driver{store: s, errs: map[string]string{}, down: map[string]time.Time{},
		opt: Options{Root: root, Plugins: plugins, Binary: "/synthetic/never-run", Log: &log, UnreachableAfter: bound}}
	pass := func() (outcome, error) {
		t.Helper()
		v, err := s.Session(ctx, sid)
		if err != nil {
			t.Fatal(err)
		}
		out, err := d.step(ctx, v)
		d.report(sid, err)
		return out, err
	}
	for range 3 {
		if out, err := pass(); err != nil || !out.starting {
			t.Fatalf("within the bound: starting %v, error %v", out.starting, err)
		}
	}
	if log.Len() != 0 {
		t.Fatalf("logged within the bound:\n%s", log.String())
	}
	// The wait outlasts the bound.
	d.mu.Lock()
	d.down[sid] = time.Now().Add(-bound)
	d.mu.Unlock()
	for range 3 {
		if out, err := pass(); err == nil || !out.starting || !strings.Contains(err.Error(), "while its lock is held") {
			t.Fatalf("past the bound: starting %v, error %v", out.starting, err)
		}
	}
	if n := strings.Count(log.String(), "while its lock is held"); n != 1 {
		t.Fatalf("logged %d times past the bound:\n%s", n, log.String())
	}
}
