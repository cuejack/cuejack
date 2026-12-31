//go:build darwin

package appkit

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
)

// These effects are recorded without loading AppKit or requesting permission.
type quitRecordingUI struct{ permissions, reviews int }

func (*quitRecordingUI) IsOpen() bool            { return true }
func (u *quitRecordingUI) Show(menubar.Sheet)    { u.reviews++ }
func (*quitRecordingUI) OpenURL(string) bool     { return true }
func (u *quitRecordingUI) Guide(string)          {}
func (u *quitRecordingUI) RequestNotifications() { u.permissions++ }
func (*quitRecordingUI) Quit()                   {}
func (*quitRecordingUI) Handoff()                {}

// Pause the caller just as its request is ready to enter the event queue.
type pendingUIContext struct {
	context.Context
	once            sync.Once
	pending, resume chan struct{}
}

func (c *pendingUIContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.pending); <-c.resume })
	return c.Context.Done()
}

// A request that waits for the event loop ends with Quit, before any time
// passes, and has no effect.
func TestQuitDropsPendingPermissionAndReview(t *testing.T) {
	for _, permission := range []bool{false, true} {
		t.Run(map[bool]string{false: "service-review", true: "enable"}[permission], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { quitDropsPending(t, permission) })
		})
	}
}

func quitDropsPending(t *testing.T, permission bool) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceledHandoff := false
	n := &native{ctx: ctx, cancel: cancel, cancelHandoff: func() { canceledHandoff = true }}
	n.open.Store(true)
	pending := &pendingUIContext{Context: ctx, pending: make(chan struct{}), resume: make(chan struct{})}
	q := menubar.NewUIQueue(pending, n.open.Load)
	done := make(chan struct{})
	go func() {
		if permission {
			q.RequestNotifications()
		} else {
			q.Ask(menubar.Sheet{Title: "Install the background service?"})
		}
		close(done)
	}()
	<-pending.pending
	// The event loop receives Quit before it next drains the UI queue.
	n.Quit()
	began := time.Now()
	close(pending.resume)
	recorder := &quitRecordingUI{}
	q.RunNext(recorder) // even an accidentally continued iteration is inert
	<-done
	if d := time.Since(began); d != 0 {
		t.Errorf("Quit left pending UI work blocked for %v", d)
	}
	q.RunNext(recorder)
	if recorder.permissions != 0 || recorder.reviews != 0 {
		t.Error("native effect after Quit", recorder)
	}
	if n.IsOpen() || ctx.Err() == nil || !n.quit || !canceledHandoff {
		t.Error("Quit did not invalidate owner actions and installation")
	}
}

func TestCommittedHandoffExitDoesNotCancelInstallation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := false
	n := &native{ctx: ctx, cancel: cancel, cancelHandoff: func() { canceled = true }}
	n.open.Store(true)
	n.Handoff()
	if canceled || !n.quit || n.IsOpen() || ctx.Err() == nil {
		t.Fatal("successful handoff used ordinary Quit")
	}
}

// The menu bar gives way to another build only while its popover is closed.
func TestGivesWayWithTheClosedPopover(t *testing.T) {
	n, is := &native{plugins: plugins}, false
	replaced := func() bool { return is }
	if n.givesWay(nil) || n.givesWay(replaced) {
		t.Fatal("it left without another build")
	}
	is = true
	if n.open.Store(true); n.givesWay(replaced) {
		t.Fatal("it left with its popover open")
	}
	if n.open.Store(false); !n.givesWay(replaced) {
		t.Fatal("it stayed")
	}
}
