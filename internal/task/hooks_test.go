package task

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestHandDigestHandsOnceAndNeverAPushedNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if d, err := f.s.HandDigest(f.ctx, "orig", "fake", "turn-0", DigestOptions{}); err != nil || d != nil {
		t.Fatalf("nothing pending: %+v, %v", d, err)
	}
	// Only an originator with a record gets the call recorded.
	if _, err := f.s.OriginatorByID(f.ctx, "orig"); err != ErrNotFound {
		t.Fatalf("a hook call made a record: %v", err)
	}
	if _, err := f.s.RegisterOriginator(f.ctx, "orig", []byte(`{"x":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.HandDigest(f.ctx, "orig", "fake", "turn-0", DigestOptions{}); err != nil {
		t.Fatal(err)
	}
	o, err := f.s.OriginatorByID(f.ctx, "orig")
	if err != nil || o.HookAt == "" {
		t.Fatalf("the call is not recorded: %+v, %v", o, err)
	}
	f.finished("k1")
	pushed, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || pushed == nil {
		t.Fatalf("push digest = %+v, %v", pushed, err)
	}
	if d, err := f.s.HandDigest(f.ctx, "orig", "fake", "turn-1", DigestOptions{}); err != nil || d != nil {
		t.Fatalf("a notice an open push digest carries was handed: %+v, %v", d, err)
	}
	f.finished("k2")
	d, err := f.s.HandDigest(f.ctx, "orig", "fake", "turn-2", DigestOptions{})
	if err != nil || d == nil || len(d.Notices) != 1 || d.Phase != DigestDelivered || d.ID != DigestID("orig", d.Notices) {
		t.Fatalf("hand = %+v, %v", d, err)
	}
	if again, err := f.s.HandDigest(f.ctx, "orig", "fake", "turn-2", DigestOptions{}); err != nil || again != nil {
		t.Fatalf("second hand: %+v, %v", again, err)
	}
	// Only the pushed notice is still pending, for its own receipt.
	if n := f.notices(); len(n) != 1 || n[0].ID != pushed.Notices[0].ID {
		t.Fatalf("pending = %+v", n)
	}
	got, err := f.s.DigestByID(f.ctx, d.ID)
	if err != nil || got.Phase != DigestDelivered {
		t.Fatalf("handed digest = %+v, %v", got, err)
	}
}

func TestHandDigestHeldBySettings(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	set := func(p SettingsPatch) {
		t.Helper()
		cur, err := f.s.Settings(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		p.Revision = &cur.Revision
		if _, err := f.s.UpdateSettings(f.ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	set(SettingsPatch{Originators: map[string]bool{"fake": false}})
	if d, err := f.s.HandDigest(f.ctx, "orig", "fake", "", DigestOptions{}); err != nil || d != nil {
		t.Fatalf("disabled hand = %+v, %v", d, err)
	}
	if d, err := f.s.HandDigest(f.ctx, "orig", "other", "", DigestOptions{}); err != nil || d == nil {
		t.Fatalf("another plugin's hand = %+v, %v", d, err)
	}
}

func TestHandDigestAfterTheDeadlineHandsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if d, err := f.s.HandDigest(ctx, "orig", "fake", "t", DigestOptions{}); err == nil || d != nil {
		t.Fatalf("a hand after the deadline: %+v, %v", d, err)
	}
	if n := f.notices(); len(n) != 1 {
		t.Fatalf("pending = %d", len(n))
	}
}

// Another connection checks that the read commits nothing (data_version).
func TestPendingForCountsAndWritesNothing(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	if _, err := f.s.RegisterOriginator(f.ctx, "orig", []byte(`{"x":1}`)); err != nil {
		t.Fatal(err)
	}
	if n, err := f.s.PendingFor(f.ctx, "orig", "fake"); err != nil || n != 0 {
		t.Fatalf("nothing pending: %d, %v", n, err)
	}
	accepted := f.finished("k1")
	f.finished("k2")
	f.finished("k3")
	if _, _, err := f.s.Accept(f.ctx, "orig", accepted.ID); err != nil {
		t.Fatal(err)
	}
	// Before any read settles it, an accepted result does not count for a pull session either.
	if n, err := f.s.PendingNotices(f.ctx, "orig"); err != nil || n != 2 {
		t.Fatalf("pending for a pull session: %d, %v", n, err)
	}
	other, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	conn, err := other.Conn(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	version := func() (v int64) {
		t.Helper()
		if err := conn.QueryRowContext(f.ctx, `PRAGMA data_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	unsettled := func() (n int) {
		t.Helper()
		if err := conn.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM notices WHERE task_id=? AND acked_at IS NULL`, accepted.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before, rows := version(), ledgerRows(t, f)
	if unsettled() != 1 {
		t.Fatal("the accepted result's notice is settled before the read")
	}
	if n, err := f.s.PendingFor(f.ctx, "orig", "fake"); err != nil || n != 2 {
		t.Fatalf("pending = %d, %v", n, err)
	}
	if version() != before || ledgerRows(t, f) != rows || unsettled() != 1 {
		t.Fatal("PendingFor wrote to the ledger")
	}
	cur, err := f.s.Settings(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &cur.Revision, Originators: map[string]bool{"fake": false}}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.s.PendingFor(f.ctx, "orig", "fake"); err != nil || n != 0 {
		t.Fatalf("held: %d, %v", n, err)
	}
}

func TestPullDeliversToTheSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.finished("k1")
	automatic := func(originator string) (hand *Digest, newest int64, count int, polled []Notice) {
		t.Helper()
		var err error
		if newest, err = f.s.NewestUnsent(f.ctx, originator); err != nil {
			t.Fatal(err)
		}
		if count, err = f.s.PendingFor(f.ctx, originator, "fake"); err != nil {
			t.Fatal(err)
		}
		if polled, err = f.s.ReadNotices(f.ctx, originator, nil, ReadOptions{QueueOnly: true, Automatic: true}); err != nil {
			t.Fatal(err)
		}
		if hand, err = f.s.HandDigest(f.ctx, originator, "fake", "turn-1", DigestOptions{}); err != nil {
			t.Fatal(err)
		}
		return
	}
	read, err := f.s.ReadNotices(f.ctx, "orig", nil, ReadOptions{Delivered: true})
	if err != nil || len(read) != 1 {
		t.Fatalf("pull = %+v, %v", read, err)
	}
	if hand, newest, count, polled := automatic("orig"); hand != nil || newest != 0 || count != 0 || len(polled) != 0 {
		t.Fatalf("an automatic route takes a pulled notice: hand %v, newest %d, count %d, polled %d", hand, newest, count, len(polled))
	}
	if pushed, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{}); err != nil || pushed != nil {
		t.Fatalf("push digest of a pulled notice = %+v, %v", pushed, err)
	}
	again, err := f.s.ReadNotices(f.ctx, "orig", nil, ReadOptions{Delivered: true})
	if err != nil || len(again) != 1 || again[0].ID != read[0].ID {
		t.Fatalf("the pull no longer lists an unacked notice: %+v, %v", again, err)
	}
	if _, err := f.s.Claim(f.ctx, "fork", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	if _, newest, count, _ := automatic("fork"); newest == 0 || count != 1 {
		t.Fatalf("a claimed notice is not pending for its new session: newest %d, count %d", newest, count)
	}
}

// The session's own read of a report delivers the notice that tells it: no
// automatic route takes it, a notice of another task or originator is
// untouched, and the pull lists it until its ack.
func TestReportReadDeliversItsNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, other := f.finished("k1"), f.finished("k2")
	polled := func() (ids []string) {
		t.Helper()
		list, err := f.s.ReadNotices(f.ctx, "orig", nil, ReadOptions{QueueOnly: true, Automatic: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range list {
			ids = append(ids, n.TaskID)
		}
		return ids
	}
	attempt := f.get(tk.ID).AttemptID
	for _, c := range [][2]string{{"fork", attempt}, {"orig", f.get(other.ID).AttemptID}} {
		if err := f.s.ReportRead(f.ctx, c[0], tk.ID, c[1]); err != nil || len(polled()) != 2 {
			t.Fatalf("%v: %v, polled %v", c, err, polled())
		}
	}
	if err := f.s.ReportRead(f.ctx, "orig", tk.ID, attempt); err != nil {
		t.Fatal(err)
	}
	if got := polled(); len(got) != 1 || got[0] != other.ID {
		t.Fatalf("polled = %v", got)
	}
	if list := f.notices(); len(list) != 2 {
		t.Fatalf("pending = %+v", list)
	}
}

// ledgerRows is every row of every table, as one text.
func ledgerRows(t *testing.T, f *fixture) string {
	t.Helper()
	rows, err := f.s.db.QueryContext(f.ctx, `SELECT name FROM sqlite_master WHERE type='table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	var b strings.Builder
	for _, table := range tables {
		r, err := f.s.db.QueryContext(f.ctx, `SELECT * FROM "`+table+`"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := r.Columns()
		for r.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "%s %v\n", table, vals)
		}
		r.Close()
	}
	return b.String()
}
