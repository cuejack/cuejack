package testenv

import (
	"testing"
	"time"
)

// Eventually polls ok on a short tick until it holds, and fails the test
// when timeout, scaled for -race (Scale), passes first.
func Eventually(t testing.TB, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(Scale(timeout)); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
