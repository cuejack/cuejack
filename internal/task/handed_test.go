package task

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// handedRead is a pull poll's read: it records the digest it hands over.
func handedRead(t *testing.T, s *Store, originator string) []Notice {
	t.Helper()
	d, err := s.HandNotices(context.Background(), originator, ReadOptions{QueueOnly: true, Automatic: true})
	if err != nil || d == nil || len(d.Notices) == 0 || !d.Recorded() || d.ID != DigestID(originator, d.Notices) {
		t.Fatal(d, err)
	}
	return d.Notices
}

// digestRow is one digests row as the ledger has it.
type digestRow struct {
	phase, handedAt string
	seq             int64
	members         int
}

func readDigestRow(t *testing.T, s *Store, id string) digestRow {
	t.Helper()
	ctx := context.Background()
	var r digestRow
	if err := s.db.QueryRowContext(ctx, `SELECT phase,COALESCE(handed_at,''),sequence FROM digests WHERE id=?`, id).Scan(&r.phase, &r.handedAt, &r.seq); err != nil {
		t.Fatal(id, err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM digest_notices WHERE digest_id=?`, id).Scan(&r.members); err != nil {
		t.Fatal(err)
	}
	return r
}

// allocator is the AUTOINCREMENT value of digests.
func allocator(t *testing.T, s *Store) int64 {
	t.Helper()
	var seq int64
	if err := s.db.QueryRowContext(context.Background(), `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name='digests'),0)`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	return seq
}

func TestHandedRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	list := handedRead(t, f.s, "orig")
	id := DigestID("orig", list)
	first := readDigestRow(t, f.s, id)
	if first.phase != DigestHanded || first.handedAt == "" || first.members != len(list) {
		t.Fatal(first)
	}
	alloc := allocator(t, f.s)
	if again := handedRead(t, f.s, "orig"); DigestID("orig", again) != id {
		t.Fatal("a repeat read has another id")
	}
	if r := readDigestRow(t, f.s, id); r != first || allocator(t, f.s) != alloc {
		t.Fatal("a repeat read wrote", r, allocator(t, f.s), alloc)
	}
	if open, err := f.s.OpenDigests(f.ctx, []string{"orig"}); err != nil || len(open) != 0 {
		t.Fatal("a handed record is listed open", open, err)
	}
	if _, _, err := f.s.DeliverDigest(f.ctx, "orig", id, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("a handed record took a receipt", err)
	}
	if newest, err := f.s.NewestUnsent(f.ctx, "orig"); err != nil || newest == 0 {
		t.Fatal("the handed notice is no longer pending for a push", newest, err)
	}
	if _, notices, err := f.s.DigestEntries(f.ctx, id); err != nil || len(notices) != len(list) {
		t.Fatal(notices, err)
	}
	// A push record of the id: the first poll sets its handed_at, the
	// repeat writes nothing; the allocator never moves.
	g := newFixture(t)
	g.finished("k1")
	d, err := g.s.BeginDigest(g.ctx, "orig", "", DigestOptions{})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	alloc = allocator(t, g.s)
	handedRead(t, g.s, "orig")
	pushed := readDigestRow(t, g.s, d.ID)
	handedRead(t, g.s, "orig")
	if r := readDigestRow(t, g.s, d.ID); r != pushed || r.phase != DigestSending || r.handedAt == "" || r.seq != d.Sequence || allocator(t, g.s) != alloc {
		t.Fatal(r, pushed, allocator(t, g.s), alloc)
	}
}

func TestHandedAndPushOfOneDelivery(t *testing.T) {
	t.Parallel()
	for _, pollFirst := range []bool{true, false} {
		f := newFixture(t)
		f.finished("k1")
		var list []Notice
		if pollFirst {
			list = handedRead(t, f.s, "orig")
		}
		d, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
		if err != nil || d == nil {
			t.Fatal(d, err)
		}
		if !pollFirst {
			list = handedRead(t, f.s, "orig")
		}
		id := DigestID("orig", list)
		if d.ID != id {
			t.Fatal("the push did not take the same delivery")
		}
		if r := readDigestRow(t, f.s, id); r.phase != DigestSending || r.handedAt == "" || r.seq != d.Sequence || r.members != len(list) {
			t.Fatal(pollFirst, r)
		}
		if _, err := f.s.OwnerReleaseDigest(f.ctx, id, "never shown"); err != nil {
			t.Fatal(err)
		}
		released := readDigestRow(t, f.s, id)
		got, err := f.s.DigestByID(f.ctx, id)
		if released.phase != DigestHanded || released.handedAt == "" || released.members != len(list) || err != nil || len(got.Notices) != len(list) {
			t.Fatal(pollFirst, released, got, err)
		}
		again, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
		if err != nil || again == nil || again.ID != id || again.Sequence == d.Sequence || again.HandedAt != released.handedAt {
			t.Fatal(pollFirst, again, err)
		}
		if err := f.s.WithdrawDigest(f.ctx, id, again.Sequence, "refused"); err != nil {
			t.Fatal(err)
		}
		handedRead(t, f.s, "orig")
		if r := readDigestRow(t, f.s, id); r.phase != DigestClosed || r.seq != again.Sequence || r.handedAt != released.handedAt {
			t.Fatal(pollFirst, "after the withdrawal:", r)
		}
	}
}

func TestDigestCountsTableDeletion(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	key := strings.Repeat("a", 64)
	tb, err := f.s.CreateTable(f.ctx, Table{Name: "t", HostKey: key, HostName: "Robin", SelfName: "Robin"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "r"})
	if err != nil {
		t.Fatal(err)
	}
	local, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "l"})
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return time.Now() }
	if err := f.s.SeatAgent(f.ctx, tb.ID, r.Handle, clock); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.Send(f.ctx, SendIn{Sender: local.Handle, To: r.Handle, Recipient: r.Handle, Key: "k", Body: "from my own agent"}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if _, _, err := f.s.ReceiveTableMessage(f.ctx, TableInbound{Table: tb.ID, Sender: "table:x:" + key + ":claude-cli-aaaaaa", WireID: fmt.Sprintf("msg_%032x", i),
			Thread: fmt.Sprintf("thr_%032x", i), Recipient: r.Handle, Body: "hi", Delivery: DeliveryQueue,
			Party: TableParty{Handle: "claude-cli-aaaaaa#00000000", Name: "a", Person: "Alice"}}, clock); err != nil {
			t.Fatal(err)
		}
	}
	list := handedRead(t, f.s, r.Originator)
	id := DigestID(r.Originator, list)
	if len(list) != 3 {
		t.Fatal(len(list))
	}
	if err := f.s.DeleteTable(f.ctx, tb.ID); err != nil {
		t.Fatal(err)
	}
	d, entries, err := f.s.DigestEntries(f.ctx, id)
	if err != nil || d.Removed != 2 || len(entries) != 1 {
		t.Fatal(d.Removed, len(entries), err)
	}
	var left int
	if err := f.s.db.QueryRowContext(f.ctx, `SELECT count(*) FROM peer_messages WHERE table_id=?`, tb.ID).Scan(&left); err != nil || left != 0 {
		t.Fatal(left, err)
	}
}
