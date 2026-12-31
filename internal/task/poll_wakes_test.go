package task

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ledgerdb"
)

func TestOriginatorWakeFollowsPollChanges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.peer("sa"), f.peer("sb")
	wa, stopA := f.s.Wake(OriginatorWake("claude:sa"))
	defer stopA()
	wb, stopB := f.s.Wake(OriginatorWake("claude:sb"))
	defer stopB()
	check := func(what string, wantA, wantB bool) {
		t.Helper()
		if gotA, gotB := woken(wa), woken(wb); gotA != wantA || gotB != wantB {
			t.Fatalf("%s: woke a=%v b=%v, want a=%v b=%v", what, gotA, gotB, wantA, wantB)
		}
	}
	check("no change", false, false)

	// What an empty poll does: touch, check, read.
	if err := f.s.TouchWaiter(f.ctx, "claude:sa", "wtr_sa"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.CheckWaiter(f.ctx, "claude:sa", "wtr_sa"); err != nil {
		t.Fatal(err)
	}
	if list, err := f.s.ReadNotices(f.ctx, "claude:sa", nil, ReadOptions{QueueOnly: true}); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if n, err := f.s.NextControl(f.ctx, "claude:sa"); err != nil || n != nil {
		t.Fatal(n, err)
	}
	check("an empty poll", false, false)

	m, _ := f.send(SendIn{Sender: b, Recipient: a, Key: "k1", Body: "hello"})
	check("a peer message (notice)", true, false)
	// A poll that hands the notice over marks it handed: no wake.
	list, err := f.s.ReadNotices(f.ctx, "claude:sa", nil, ReadOptions{QueueOnly: true})
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	check("a poll handing a notice", false, false)
	if d, err := f.s.BeginDigest(f.ctx, "claude:sa", "claude", DigestOptions{}); err != nil || d == nil {
		t.Fatal(d, err)
	}
	check("a digest", true, false)
	if _, err := f.s.exec(f.ctx, `UPDATE peer_messages SET control='resolving' WHERE id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	check("a peer message's control", true, false)
	if err := f.s.Ack(f.ctx, "claude:sa", []NoticeRef{{ID: list[0].ID}}); err != nil {
		t.Fatal(err)
	}
	check("an ack", true, false)

	if _, _, err := f.s.RecordInput(f.ctx, OwnerInput{Key: "i1", To: a, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	check("an owner input", true, false)
	if _, _, err := f.s.RecordStop(f.ctx, OwnerStop{Key: "s1", To: b, TurnID: "t1"}); err != nil {
		t.Fatal(err)
	}
	check("an owner stop", false, true)
	err = f.s.inTx(f.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(f.ctx, `UPDATE agents SET state='gone' WHERE handle=?`, b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	check("a session's roster state", false, true)
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:sa", "wtr_new", &AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "sa", Cwd: "/w", Repository: "/w"}); err != nil {
		t.Fatal(err)
	}
	check("a new waiter", true, false)
	if _, err := f.s.ReleaseWaiter(f.ctx, "claude:sb", "wtr_sb"); err != nil {
		t.Fatal(err)
	}
	check("a released waiter", false, true)
	rev := f.settingsRevision()
	if _, err := f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &rev, Orbit: new(false)}); err != nil {
		t.Fatal(err)
	}
	check("the settings", true, true)
	err = f.s.inTx(f.ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(f.ctx, `UPDATE owner_inputs SET state='refused'`); err != nil {
			return err
		}
		return errors.New("roll back")
	})
	if err == nil {
		t.Fatal("the transaction committed")
	}
	check("a rolled back write", false, false)
}

func TestReadNoticesWithNothingPendingWritesNothing(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	f.peer("sa")
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(f.ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), `ROLLBACK`)
	ctx, cancel := context.WithTimeout(f.ctx, time.Second)
	defer cancel()
	start := time.Now()
	if _, err := f.s.Settings(ctx); err != nil {
		t.Fatal("the settings read waited for the lock", err, time.Since(start))
	}
	// The read still checks a joined handle's fence, as inTx does.
	if _, err := f.s.ReadNotices(WithFence(ctx, Fence{Handle: "nobody", Connection: "c"}), "claude:sa", nil, ReadOptions{}); err == nil {
		t.Fatal("an empty read passed a fence of no handle")
	}
	for _, queueOnly := range []bool{true, false} {
		if list, err := f.s.ReadNotices(ctx, "claude:sa", nil, ReadOptions{QueueOnly: queueOnly}); err != nil || len(list) != 0 {
			t.Fatal(list, err, time.Since(start))
		}
	}
}
