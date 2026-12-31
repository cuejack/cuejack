package testenv

import (
	"context"
	"io"
	"sync"
	"testing"
)

// Serve runs a daemon in process, serve(ctx, ready), and returns once it is
// ready (Ready). stop cancels it and returns serve's result; it can be
// called more than once, and the test's cleanup calls it. A daemon that
// stops before it is ready fails the test.
func Serve(t testing.TB, serve func(ctx context.Context, ready io.Writer) error) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := NewReady()
	go func() { done <- serve(ctx, ready) }()
	var once sync.Once
	var err error
	stop = func() error {
		once.Do(func() { cancel(); err = <-done })
		return err
	}
	t.Cleanup(func() { _ = stop() })
	ready.Wait(t, done)
	return stop
}
