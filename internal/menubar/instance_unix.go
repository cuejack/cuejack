//go:build darwin || linux

package menubar

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

var ErrInstanceRunning = errors.New("a menu bar already owns this state directory")

// Instance is runtime admission only, not UI or daemon state. Lock files are
// never unlinked: another process may already have their inode open.
type Instance struct {
	mu            sync.Mutex
	dir           string
	lock, handoff *os.File
	closed        bool
	handoffToken  string
}

func instanceLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("menu bar lock is not a regular file")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrInstanceRunning
		}
		return nil, err
	}
	return f, nil
}
func AcquireInstance(ctx context.Context, dir string, waitForHandoff bool) (*Instance, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	waitingFor := ""
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lock, err := instanceLock(filepath.Join(dir, "menubar.lock"))
		if err == nil {
			if waitingFor != "" {
				token, outcome := readHandoff(lock)
				if token != waitingFor || outcome != "committed" {
					lock.Close()
					return nil, ErrInstanceRunning
				}
			}
			// Consume the outcome under admission: it cannot authorize another
			// waiter after this successor later quits.
			if err := lock.Truncate(0); err != nil {
				lock.Close()
				return nil, err
			}
			return &Instance{dir: dir, lock: lock}, nil
		}
		if !errors.Is(err, ErrInstanceRunning) || !waitForHandoff {
			return nil, err
		}
		// Only an explicit installation authorizes a launchd successor to wait.
		// An ordinary duplicate exits successfully and cannot undo Quit later.
		marker, err := instanceLock(filepath.Join(dir, "menubar-handoff.lock"))
		if err == nil {
			marker.Close()
			return nil, ErrInstanceRunning
		}
		if !errors.Is(err, ErrInstanceRunning) {
			return nil, err
		}
		if waitingFor == "" {
			// Capture this installation's identity while its handoff is active.
			// A released admission lock alone never authorizes its successor.
			f, err := os.OpenFile(filepath.Join(dir, "menubar.lock"), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return nil, err
			}
			token, outcome := readHandoff(f)
			f.Close()
			if token == "" || (outcome != "pending" && outcome != "committed") {
				return nil, ErrInstanceRunning
			}
			waitingFor = token
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
func (i *Instance) BeginHandoff() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		return errors.New("the menu bar is exiting")
	}
	if i.handoff != nil {
		return nil
	}
	var err error
	i.handoff, err = instanceLock(filepath.Join(i.dir, "menubar-handoff.lock"))
	if err != nil {
		return err
	}
	i.handoffToken = rand.Text()
	if err := i.writeHandoff("pending"); err != nil {
		i.handoff.Close()
		i.handoff = nil
		return err
	}
	return nil
}

// The record lives in the admission lock inode and is read under that lock
// before a waiting successor is admitted. Pending/crashed installs cannot pass.
func readHandoff(f *os.File) (string, string) {
	var buf [128]byte
	n, err := f.ReadAt(buf[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", ""
	}
	fields := strings.Fields(strings.TrimRight(string(buf[:n]), "\x00"))
	if len(fields) != 2 {
		return "", ""
	}
	return fields[0], fields[1]
}
func (i *Instance) writeHandoff(outcome string) error {
	var buf [128]byte
	copy(buf[:], i.handoffToken+" "+outcome+"\n")
	n, err := i.lock.WriteAt(buf[:], 0)
	if err == nil && n != len(buf) {
		return io.ErrShortWrite
	}
	return err
}
func (i *Instance) CommitHandoff(ctx context.Context) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if i.closed || i.handoff == nil {
		return errors.New("the installation handoff is no longer active")
	}
	return i.writeHandoff("committed")
}
func (i *Instance) CancelHandoff() {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.handoff != nil {
		// Even if writing fails, a pending or unreadable record denies admission.
		_ = i.writeHandoff("canceled")
		i.handoff.Close()
		i.handoff = nil
	}
}
func (i *Instance) Close() {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		return
	}
	i.closed = true
	i.lock.Close()
	if i.handoff != nil {
		i.handoff.Close()
		i.handoff = nil
	}
}
