package task

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// BenchmarkStepReads is the ledger reads of one driver step of a session
// whose task completed: wanted, the session, its controls, the pending and
// the next attempt. cpu-ns/op is the process's CPU time per step, which a
// loaded machine does not inflate as it does wall time.
func BenchmarkStepReads(b *testing.B) {
	path := filepath.Join(b.TempDir(), "tasks.db")
	fresh.Copy(b, path)
	s, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	f := &fixture{t: &testing.T{}, s: s, ctx: context.Background(), seq: map[string]int64{}}
	ses := f.session(f.delegate("k1", "work"))
	f.report(ses, f.start(ses), "succeeded", false)
	var before, after syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &before)
	n := 0
	for b.Loop() {
		n++
		if _, err := s.SessionWanted(f.ctx, ses); err != nil {
			b.Fatal(err)
		}
		if _, err := s.Session(f.ctx, ses); err != nil {
			b.Fatal(err)
		}
		if _, err := s.Controls(f.ctx, ses); err != nil {
			b.Fatal(err)
		}
		if _, err := s.PendingAttempt(f.ctx, ses); err != nil {
			b.Fatal(err)
		}
		if a, err := s.NextAttempt(f.ctx, ses, compose); err != nil || a != nil {
			b.Fatal(a, err)
		}
	}
	syscall.Getrusage(syscall.RUSAGE_SELF, &after)
	used := time.Duration(after.Utime.Nano() + after.Stime.Nano() - before.Utime.Nano() - before.Stime.Nano())
	b.ReportMetric(float64(used.Nanoseconds())/float64(n), "cpu-ns/op")
}
