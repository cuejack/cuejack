package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// The Mac's budget: a soft cap
// of Quota, one admission check under one lock for every process of the
// Mac. A writer of new bytes (an upload's new object, a host's spool file)
// holds the lock from its check through its write and sync (Admit); the
// one move of bytes between two counted places, the removal of an
// imported spool file whose bytes are now its object, holds it too
// (WithLock). So a measure misses nothing in flight. The cap is soft by
// the one write in flight (at most MaxFileBytes). A file's names take no
// room: they are links of its one object, however many recipients it has.

// LockWait bounds the wait for the budget's lock when the caller's
// context has no deadline.
const LockWait = 10 * time.Second

// ErrBusy refuses a write whose turn at the budget did not come in time.
var ErrBusy = errors.New("Cuejack's files folder is busy. Nothing was sent. Try again")

const (
	lockName = "budget.lock"
	lockPoll = 5 * time.Millisecond
)

// Admit writes n new bytes under the Mac's budget of state: it takes the
// budget's lock (a bounded wait, else ErrBusy), measures what the files
// folder and the hosts' spools hold, refuses with ErrQuota over quota and
// ErrUsage when a part cannot be read, and else runs write (which writes
// and syncs the bytes) before it lets the lock go.
func Admit(ctx context.Context, state string, quota, n int64, write func() error) error {
	return WithLock(ctx, state, func() error {
		used, err := measure(ctx, state)
		if err != nil {
			return err
		}
		if used+n > quota {
			return ErrQuota
		}
		return write()
	})
}

// WithLock runs fn holding the budget's lock of state, waiting at most
// until ctx ends (LockWait without a deadline), else ErrBusy.
func WithLock(ctx context.Context, state string, fn func() error) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, LockWait)
		defer cancel()
	}
	root := filepath.Join(state, Dir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	lock, err := os.OpenFile(filepath.Join(root, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	defer lock.Close() // closing the descriptor releases its lock
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("%w: %v", ErrUsage, err)
		}
		select {
		case <-ctx.Done():
			return ErrBusy
		case <-time.After(lockPoll):
		}
	}
	return fn()
}

// scanHook, set only by tests, runs before each folder a measure walks.
var scanHook func(dir string)

// measure is the bytes the budget holds: the files folder's objects,
// their paths, uploads being written and parts and every host session's
// spool, each inode once, so a file counts once for all its names and
// recipients. Any part it cannot read is ErrUsage: it never undercounts. It
// stops when ctx ends (ErrBusy).
func measure(ctx context.Context, state string) (int64, error) {
	var n int64
	seen := map[[2]uint64]bool{}
	add := func(root string) error {
		if scanHook != nil {
			scanHook(root)
		}
		return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			} else if err != nil {
				return err
			}
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				k := [2]uint64{uint64(st.Dev), uint64(st.Ino)}
				if seen[k] {
					return nil
				}
				seen[k] = true
			}
			n += info.Size()
			return nil
		})
	}
	fail := func(err error) (int64, error) {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return 0, ErrBusy
		}
		return 0, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	root := filepath.Join(state, Dir)
	for _, d := range []string{"objects", "in", "tmp", "part"} {
		if err := add(filepath.Join(root, d)); err != nil {
			return fail(err)
		}
	}
	hosts, err := os.ReadDir(filepath.Join(state, "hosts"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(err)
	}
	for _, h := range hosts {
		if !h.IsDir() {
			continue
		}
		if err := add(filepath.Join(state, "hosts", h.Name(), SpoolDir)); err != nil {
			return fail(err)
		}
	}
	return n, nil
}
