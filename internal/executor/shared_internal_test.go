package executor

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

func TestSharedImportBoundsAndFailures(t *testing.T) {
	ctx := context.Background()
	s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l := &usageLedger{t: t, ctx: ctx, s: s}
	type sess struct {
		id, attempt string
		failed      int
	}
	ss := make([]*sess, 4)
	for i := range ss {
		ses, _, attempt, _ := l.turn(nil)
		ss[i] = &sess{id: ses.ID, attempt: attempt}
	}
	var reported []error
	b := newSharedImport(s, time.Hour, func(_ string, err error) { reported = append(reported, err) })
	add := func(x *sess, from, next int64, records int) bool {
		obs := []task.Observation{{Kind: task.ObsActivity, AttemptID: x.attempt, Line: "line"}}
		return b.add(x.id, from, next, obs, records, 100*records, func() { x.failed++ })
	}
	cursor := func(x *sess) int64 {
		got, err := s.Session(ctx, x.id)
		if err != nil {
			t.Fatal(err)
		}
		return got.JournalCursor
	}
	// Pages that follow each other join; one that does not, or that makes
	// more than a transaction holds, is refused and changes nothing.
	if !add(ss[0], 0, 2, 200) || !add(ss[0], 2, 5, 300) || add(ss[0], 5, 6, 1) || add(ss[0], 9, 10, 1) || add(ss[1], 0, 501, 501) {
		t.Fatal("the bounds of one session's wait")
	}
	// A stale cursor (session 1) and two more sessions of 300 records.
	if !add(ss[1], 7, 8, 1) || !add(ss[2], 0, 3, 300) || !add(ss[3], 0, 3, 300) {
		t.Fatal("add")
	}
	select {
	case <-b.kick:
	default:
		t.Fatal("the first page did not arm the tick")
	}
	// Session 3 steps before the tick: its page goes back.
	b.remove(ss[3].id)
	// Transactions of at most 500 records, in order: session 0 alone
	// (500), then 1 and 2.
	if !b.flush(ctx) || cursor(ss[0]) != 5 || cursor(ss[2]) != 0 {
		t.Fatalf("the first transaction: cursors %d, %d", cursor(ss[0]), cursor(ss[2]))
	}
	if !b.flush(ctx) || cursor(ss[1]) != 0 || cursor(ss[2]) != 3 || b.flush(ctx) {
		t.Fatalf("the second transaction: cursors %d, %d", cursor(ss[1]), cursor(ss[2]))
	}
	if ss[0].failed != 0 || ss[1].failed != 1 || ss[2].failed != 0 || ss[3].failed != 0 || cursor(ss[3]) != 0 {
		t.Fatalf("failed = %d, %d, %d, %d", ss[0].failed, ss[1].failed, ss[2].failed, ss[3].failed)
	}
	for _, err := range reported {
		if err != nil {
			t.Fatalf("a session's failure was reported as the transaction's: %v", err)
		}
	}
	select {
	case <-b.kick:
		t.Fatal("a tick was armed with nothing waiting")
	default:
	}
	// A transaction that fails as a whole tells every session of it.
	if !add(ss[3], 0, 3, 1) {
		t.Fatal("add")
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if b.flush(gone) || cursor(ss[3]) != 0 {
		t.Fatal("a transaction of an ended context imported")
	}
	b.remove(ss[3].id) // no transaction holds it: returns
}
