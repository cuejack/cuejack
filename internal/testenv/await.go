package testenv

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// Await waits for a value on ch, at most timeout scaled for -race (Scale),
// for a test environment that waits for a Run, a Serve or a call it ended.
// Past the bound the test fails, below the package timeout, with what it
// waited for and the stacks of the goroutines that run code of the named
// packages (Stacks), so a hang says where.
func Await[T any](t testing.TB, what string, timeout time.Duration, ch <-chan T, pkgs ...string) T {
	t.Helper()
	timer := time.NewTimer(Scale(timeout))
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		var zero T
		t.Fatalf("%s did not end within %v; goroutines:\n%s", what, Scale(timeout), Stacks(pkgs...))
		return zero
	}
}

// Stacks is the stacks of the goroutines whose stack names any of marks
// (such as "cuejack/internal/executor.(*driver)"), all goroutines when
// none is given, within 8 MB.
func Stacks(marks ...string) string {
	buf := make([]byte, 8<<20)
	buf = buf[:runtime.Stack(buf, true)]
	if len(marks) == 0 {
		return string(buf)
	}
	var keep []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		for _, m := range marks {
			if strings.Contains(g, m) {
				keep = append(keep, g)
				break
			}
		}
	}
	return strings.Join(keep, "\n\n")
}
