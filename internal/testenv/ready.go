package testenv

import (
	"sync"
	"testing"
)

// Ready is the ready output a test gives a daemon it serves in process. The
// daemon writes its ready line once both sockets listen, so a test waits for
// that event rather than polling against a fixed deadline, which a fresh
// ledger's migration under -race on a loaded machine can exceed.
type Ready struct {
	once sync.Once
	c    chan struct{}
}

func NewReady() *Ready { return &Ready{c: make(chan struct{})} }

// Write marks the daemon ready at its first line.
func (r *Ready) Write(p []byte) (int, error) {
	r.once.Do(func() { close(r.c) })
	return len(p), nil
}

// Wait returns once the daemon is ready. If the daemon stops first, Wait
// puts its result back on done (a buffered channel the test's cleanup
// receives from) and fails the test with it. A daemon that neither gets
// ready nor stops is left to the package timeout, which dumps every
// goroutine.
func (r *Ready) Wait(t testing.TB, done chan error) {
	t.Helper()
	select {
	case <-r.c:
	case err := <-done:
		done <- err
		t.Fatalf("the daemon stopped before it was ready: %v", err)
	}
}
