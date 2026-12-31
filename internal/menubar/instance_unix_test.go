//go:build darwin || linux

package menubar

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestSingleInstanceAndExplicitInstallHandoff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	first, err := AcquireInstance(ctx, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	for _, wait := range []bool{false, true} {
		if duplicate, err := AcquireInstance(ctx, dir, wait); !errors.Is(err, ErrInstanceRunning) {
			if duplicate != nil {
				duplicate.Close()
			}
			t.Fatal("ordinary duplicate admitted", err)
		}
	}
	if err := first.BeginHandoff(); err != nil {
		t.Fatal(err)
	}
	type result struct {
		instance *Instance
		err      error
	}
	ready := make(chan result, 1)
	go func() { next, err := AcquireInstance(ctx, dir, true); ready <- result{next, err} }()
	select {
	case r := <-ready:
		if r.instance != nil {
			r.instance.Close()
		}
		t.Fatal("successor did not wait", r.err)
	case <-time.After(20 * time.Millisecond):
	}
	if err := first.CommitHandoff(ctx); err != nil {
		t.Fatal(err)
	}
	first.Close() // install succeeded: current item is removed before admission
	r := <-ready
	if r.err != nil {
		t.Fatal(r.err)
	}
	successor := r.instance
	defer successor.Close()
	// Ordinary duplicate processes have exited, so Quit has no waiting successor.
	if _, err := AcquireInstance(ctx, dir, true); !errors.Is(err, ErrInstanceRunning) {
		t.Fatal("ordinary duplicate waited after handoff", err)
	}
	successor.Close()
	reopened, err := AcquireInstance(ctx, dir, false)
	if err != nil {
		t.Fatal("explicit relaunch after Quit", err)
	}
	reopened.Close()
}

// Freeze the successor at its first retry, like a descheduled process, so
// cancellation and exit both happen before it next attempts admission.
type handoffWaitContext struct {
	context.Context
	once            sync.Once
	waiting, resume chan struct{}
}

func (c *handoffWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting); <-c.resume })
	return c.Context.Done()
}

func TestCanceledHandoffThenQuitRejectsWaitingSuccessor(t *testing.T) {
	for _, cancelHandoff := range []bool{true, false} {
		t.Run(map[bool]string{true: "canceled", false: "uncommitted"}[cancelHandoff], func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			first, err := AcquireInstance(ctx, t.TempDir(), false)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Close()
			if err := first.BeginHandoff(); err != nil {
				t.Fatal(err)
			}
			waitCtx := &handoffWaitContext{Context: ctx, waiting: make(chan struct{}), resume: make(chan struct{})}
			ready := make(chan error, 1)
			go func() {
				next, err := AcquireInstance(waitCtx, first.dir, true)
				if next != nil {
					next.Close()
				}
				ready <- err
			}()
			select {
			case <-waitCtx.waiting:
			case <-ctx.Done():
				close(waitCtx.resume)
				t.Fatal("successor did not wait")
			}
			if cancelHandoff {
				first.CancelHandoff()
			}
			first.Close()
			close(waitCtx.resume)
			if err := <-ready; !errors.Is(err, ErrInstanceRunning) {
				t.Fatal("canceled/uncommitted successor admitted after Quit", err)
			}
		})
	}
}
func TestFailedInstallCancelsWaitingSuccessor(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	first, err := AcquireInstance(ctx, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.BeginHandoff(); err != nil {
		t.Fatal(err)
	}
	ready := make(chan error, 1)
	go func() {
		next, err := AcquireInstance(ctx, dir, true)
		if next != nil {
			next.Close()
		}
		ready <- err
	}()
	first.CancelHandoff()
	if err := <-ready; !errors.Is(err, ErrInstanceRunning) {
		t.Fatal(err)
	}
}
