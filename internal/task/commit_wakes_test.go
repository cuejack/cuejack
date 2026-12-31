package task

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/ledgerdb"
)

// modelWait runs one Await on a Store's own wakes in the bubble's time. Commits
// come at the given ticks, each signal a quarter tick after its commit
// (never, with lose). A read takes `takes` and sees what was committed when it
// began. With first the wait is done when it sees a commit. It returns what the
// wait found, when, and how many reads it made.
func modelWait(t *testing.T, gap, takes time.Duration, commits []int, first, lose bool) (found int, at time.Duration, reads int) {
	var s Store
	ledger, start := atomic.Int32{}, time.Now()
	var writers sync.WaitGroup
	for _, c := range commits {
		writers.Go(func() {
			time.Sleep(time.Duration(c)*tick + tick/2)
			ledger.Add(1)
			time.Sleep(tick / 4)
			if !lose {
				s.Signal(WakeCommit)
			}
		})
	}
	n, err := Await(t.Context(), &s, Wait{Key: WakeCommit, Gap: gap, Until: start.Add(modelTicks * tick)}, func(*Look) (int32, bool, error) {
		reads++
		n := ledger.Load()
		time.Sleep(takes)
		return n, first && n > 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	at = time.Since(start)
	writers.Wait()
	return int(n), at, reads
}

const (
	tick       = time.Second
	modelTicks = 8
)

// Every set of commits on a grid that reaches past the wait's end, with no gap
// and one of three ticks, with reads at once and reads that a commit falls into:
// so every order of commit, signal, read, gap, wake and end.
func TestNoWaitMissesACommit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		late := 0
		for set := range 1 << (modelTicks + 1) {
			var commits []int
			for i := range modelTicks + 1 {
				if set&(1<<i) != 0 {
					commits = append(commits, i)
				}
			}
			before := len(slices.DeleteFunc(slices.Clone(commits), func(c int) bool { return c >= modelTicks }))
			for _, gap := range []time.Duration{0, 3 * tick} {
				for _, takes := range []time.Duration{0, tick} {
					what := fmt.Sprintf("commits %v, gap %s, a read takes %s", commits, gap, takes)
					found, at, reads := modelWait(t, gap, takes, commits, false, false)
					if found < before || at < modelTicks*tick {
						t.Fatalf("%s: the wait ended at %s with %d of %d commits", what, at, found, before)
					}
					// The first read, one after each full gap, the last one.
					if gap > 0 && reads > 2+int(modelTicks*tick/(gap+takes)) {
						t.Fatalf("%s: %d reads", what, reads)
					}
					if before == 0 {
						continue
					}
					// Seen within the read it fell into, the gap, and its own read.
					bound := time.Duration(commits[0])*tick + tick*3/4 + gap + 2*takes
					if found, at, _ = modelWait(t, gap, takes, commits, true, false); found == 0 || at > bound {
						t.Fatalf("%s: the first commit was seen at %s, want by %s", what, at, bound)
					}
					if _, at, _ = modelWait(t, gap, takes, commits, true, true); at > bound {
						late++
					}
				}
			}
		}
		if late == 0 {
			t.Error("the model does not see a lost signal")
		}
	})
}

func TestAwaitUrgentAgainAndEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var s Store
		ctx, cancel := context.WithCancel(t.Context())
		start, reads := time.Now(), []time.Duration{}
		time.AfterFunc(tick, func() { s.Signal(WakeDelivery) }) // inside the gap
		time.AfterFunc(20*tick, cancel)
		_, err := Await(ctx, &s, Wait{Key: WakeCommit, Urgent: WakeDelivery, Gap: 3 * tick}, func(l *Look) (_ struct{}, done bool, _ error) {
			reads = append(reads, time.Since(start))
			if len(reads) == 2 {
				l.Again = time.Now().Add(5 * tick)
			}
			return
		})
		if !errors.Is(err, context.Canceled) || !slices.Equal(reads, []time.Duration{0, tick, 6 * tick}) || time.Since(start) != 20*tick {
			t.Fatal(err, reads, time.Since(start))
		}
	})
}

// Every commit that changed a row moves the count but the two streams; they
// signal all the same.
func TestCommitsLeavesOutOnlyTheStreams(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("sa")
	if _, err := f.s.RegisterWaiter(f.ctx, "orig", "w", nil); err != nil {
		t.Fatal(err)
	}
	ses := f.session(f.delegate("k1", "work"))
	a := f.start(ses)
	wake, stop := f.s.Wake(WakeCommit)
	defer stop()
	seq := f.seq[ses]
	page := func(kinds ...Observation) func() error {
		return func() error {
			for i := range kinds {
				kinds[i].Seq, kinds[i].AttemptID = seq+int64(i)+1, a.ID
			}
			errs, err := f.s.ImportShared(f.ctx, []SessionPage{{SessionID: ses, From: seq, Next: seq + int64(len(kinds)), Obs: kinds}})
			seq += int64(len(kinds))
			return errors.Join(append(errs, err)...)
		}
	}
	line := Observation{Kind: ObsActivity, Line: "message: part"}
	for _, c := range []struct {
		name  string
		moves int64
		do    func() error
	}{
		{"a waiter's poll", 0, func() error { return f.s.TouchWaiter(f.ctx, "orig", "w") }},
		{"activity lines", 0, page(line, line)},
		{"a report among lines", 1, page(line, Observation{Kind: ObsReport, Report: &ObservedReport{Outcome: "failed", Summary: "no"}})},
		{"a released waiter", 1, func() error { _, err := f.s.ReleaseWaiter(f.ctx, "orig", "w"); return err }},
		{"a write of nothing", 0, func() error { return f.s.inTx(f.ctx, func(*sql.Tx) error { return nil }) }},
	} {
		woken(wake)
		before := f.s.Commits()
		if err := c.do(); err != nil {
			t.Fatal(c.name, err)
		}
		if n := f.s.Commits() - before; n != c.moves {
			t.Errorf("%s moved the count by %d, want %d", c.name, n, c.moves)
		}
		if woken(wake) != (c.name != "a write of nothing") {
			t.Errorf("%s: the signal", c.name)
		}
	}
}

func TestEveryChangedCommitSignals(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("sa")
	wake, stop := f.s.Wake(WakeCommit)
	defer stop()
	check := func(what string, want bool) {
		t.Helper()
		if woken(wake) != want {
			t.Fatalf("%s: signal %v, want %v", what, !want, want)
		}
	}
	write := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(f.ctx, `UPDATE originators SET status='x' WHERE id='claude:sa'`)
		return err
	}
	if err := f.s.inTx(f.ctx, write); err != nil {
		t.Fatal(err)
	}
	check("a transaction", true)
	if _, err := f.s.exec(f.ctx, `UPDATE originators SET status='y' WHERE id='claude:sa'`); err != nil {
		t.Fatal(err)
	}
	check("a statement", true)
	if _, err := f.s.exec(f.ctx, `UPDATE originators SET status='z' WHERE id='nobody'`); err != nil {
		t.Fatal(err)
	}
	check("a statement that matched no row", false)
	if err := f.s.inTx(f.ctx, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	check("a transaction that wrote nothing", false)
	fail := errors.New("roll back")
	if err := f.s.inTx(f.ctx, func(tx *sql.Tx) error { return errors.Join(write(tx), fail) }); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	check("a rolled back write", false)
	if err := f.s.inTx(f.ctx, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	check("a transaction after a rolled back write", false)
}

// The read handle has no Exec; a write in a query, a read transaction or a
// prepared statement is refused by SQLite, on every connection.
func TestNothingWritesBesideCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("sa")
	const hidden = `WITH x AS (SELECT 'w' AS v) UPDATE originators SET status=(SELECT v FROM x) RETURNING status`
	refused := func(when string) {
		t.Helper()
		var got string
		tx, err := f.s.db.begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		inTx := tx.QueryRowContext(f.ctx, hidden).Scan(&got)
		tx.Rollback()
		for how, err := range map[string]error{"a query": f.s.db.QueryRowContext(f.ctx, hidden).Scan(&got), "a read transaction": inTx,
			"a prepared query": f.s.queryRow(f.ctx, hidden).Scan(&got)} {
			if err == nil || !strings.Contains(err.Error(), "readonly") {
				t.Errorf("%s: %s wrote %q: %v", when, how, got, err)
			}
		}
	}
	refused("after Open")
	if _, err := f.s.exec(f.ctx, `UPDATE originators SET status='x'`); err != nil {
		t.Fatal(err)
	}
	refused("after a commit")
	ctx, cancel := context.WithCancel(f.ctx)
	if err := f.s.inTx(ctx, func(*sql.Tx) error { cancel(); return nil }); err == nil {
		t.Fatal("a canceled transaction committed")
	}
	refused("after a canceled commit")
	conn, err := f.s.writes.Conn(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	conn.Close()
	refused("on a new connection")
	if _, _, err := f.s.Compact(f.ctx); err != nil {
		t.Fatal(err)
	}
	refused("after Compact")
}

func TestCopyOfAnOpenLedger(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	f.peer("sa")
	to := path + ".copy"
	if err := Copy(path, to); err != nil {
		t.Fatal(err)
	}
	s, err := OpenExisting(to)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.OriginatorByID(f.ctx, "claude:sa"); err != nil {
		t.Fatal(err)
	}
}

func TestCloseSettledDigestWakes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	d, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	if err := f.s.Ack(f.ctx, "orig", []NoticeRef{{ID: d.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{WakeCommit, OriginatorWake("orig")} {
		wake, stop := f.s.Wake(key)
		defer stop()
		defer func() {
			if !woken(wake) {
				t.Errorf("no wake of %s", key)
			}
		}()
	}
	if closed, err := f.s.CloseSettledDigest(f.ctx, d.ID, "settled"); err != nil || !closed {
		t.Fatal(closed, err)
	}
}

// noLock fails each statement that takes the leave to write back.
type noLock struct{ ledgerConn }

func (c noLock) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if q == `PRAGMA query_only=ON` {
		return nil, errors.New("no memory")
	}
	return c.ledgerConn.ExecContext(ctx, q, args)
}

type noLockConnector struct{ recConnector }

func (c noLockConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.d.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return noLock{conn.(ledgerConn)}, nil
}

func TestAConnectionThatCouldStillWriteIsDropped(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	f.peer("sa")
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(noLockConnector{recConnector{dsn: dsn, d: f.s.writes.Driver()}})
	db.SetMaxOpenConns(1)
	s, err := newStore(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, status := range []string{"one", "two"} {
		if _, err := s.exec(f.ctx, `UPDATE originators SET status=?`, status); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := s.db.QueryRow(`UPDATE originators SET status='beside' RETURNING status`).Scan(&got); err == nil {
			t.Fatal("a query wrote after the failed reset")
		}
		if err := s.db.QueryRow(`SELECT status FROM originators WHERE id='claude:sa'`).Scan(&got); err != nil || got != status {
			t.Fatal(got, err)
		}
	}
}
