package task

import (
	"testing"
	"time"
)

// An events poll: from now it gives no digests and a
// position; a new notice comes as a digest; the same position again sends
// the same digest again; a position at or past it delivers it (its notice
// acknowledged); Max cuts with HasMore; a request from now stops before an
// open digest, so the next poll sends it; a position the ledger never gave
// is a gap; a digest older than Floor is withdrawn, not sent.
func TestPollEvents(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	one := func([]Notice) int { return 1 }
	var epoch string
	poll := func(opt PollOptions) Poll {
		t.Helper()
		if opt.Max == 0 {
			opt.Max = 4
		}
		if opt.Epoch == "" {
			opt.Epoch = epoch
		}
		opt.Fit = one
		p, err := f.s.PollEvents(f.ctx, "orig", opt)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	phase := func(id string) string {
		t.Helper()
		d, err := f.s.DigestByID(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return d.Phase
	}

	start := poll(PollOptions{FromNow: true})
	epoch = start.Epoch
	if len(start.Digests) != 0 || start.Truncated || start.HasMore || epoch == "" {
		t.Fatalf("from now: %+v", start)
	}
	f.finished("k1")
	first := poll(PollOptions{After: start.Cursor})
	if len(first.Digests) != 1 || first.Cursor != first.Digests[0].Sequence || phase(first.Digests[0].ID) != DigestSending {
		t.Fatalf("first: %+v", first)
	}
	again := poll(PollOptions{After: start.Cursor})
	if len(again.Digests) != 1 || again.Digests[0].ID != first.Digests[0].ID || again.Cursor != first.Cursor {
		t.Fatalf("not taken, so sent again: %+v", again)
	}
	taken := poll(PollOptions{After: first.Cursor})
	if len(taken.Digests) != 0 || taken.Cursor != first.Cursor || phase(first.Digests[0].ID) != DigestDelivered {
		t.Fatalf("the cursor past it is its receipt: %+v %s", taken, phase(first.Digests[0].ID))
	}
	if n := f.notices(); len(n) != 0 {
		t.Fatalf("a delivered event's notice is still pending: %+v", n)
	}

	f.finished("k2")
	f.finished("k3")
	cut := poll(PollOptions{After: taken.Cursor, Max: 1})
	if len(cut.Digests) != 1 || !cut.HasMore {
		t.Fatalf("max 1: %+v", cut)
	}
	rest := poll(PollOptions{After: cut.Cursor, Max: 1})
	if len(rest.Digests) != 1 || rest.HasMore || rest.Digests[0].ID == cut.Digests[0].ID || phase(cut.Digests[0].ID) != DigestDelivered {
		t.Fatalf("the rest: %+v", rest)
	}

	// A client that lost its cursor starts from now: before the open
	// digest, which the next poll sends.
	restart := poll(PollOptions{FromNow: true})
	if len(restart.Digests) != 0 || restart.Cursor != rest.Cursor-1 {
		t.Fatalf("from now with an open digest: %+v, open %d", restart, rest.Cursor)
	}
	resent := poll(PollOptions{After: restart.Cursor})
	if len(resent.Digests) != 1 || resent.Digests[0].ID != rest.Digests[0].ID {
		t.Fatalf("the open digest after a restart: %+v", resent)
	}

	ahead := poll(PollOptions{After: resent.Cursor + 1000})
	if !ahead.Truncated || len(ahead.Digests) != 0 || ahead.Cursor >= resent.Cursor {
		t.Fatalf("a position never given: %+v", ahead)
	}
	old := poll(PollOptions{After: ahead.Cursor, Floor: Stamp(time.Now().Add(time.Minute))})
	if !old.Truncated || len(old.Digests) != 0 || phase(rest.Digests[0].ID) != DigestClosed {
		t.Fatalf("older than the floor: %+v %s", old, phase(rest.Digests[0].ID))
	}
	if n := f.notices(); len(n) != 1 {
		t.Fatalf("a withdrawn digest's notice stays for pull: %+v", n)
	}
	if p := poll(PollOptions{After: old.Cursor}); len(p.Digests) != 0 {
		t.Fatalf("a withdrawn digest's notice went into another: %+v", p)
	}
}

// pollOf polls orig with opt, Fit one notice per digest.
func (f *fixture) pollOf(opt PollOptions) Poll {
	f.t.Helper()
	if opt.Max == 0 {
		opt.Max = 4
	}
	opt.Fit = func([]Notice) int { return 1 }
	p, err := f.s.PollEvents(f.ctx, "orig", opt)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

// A position of another ledger history is a gap before any receipt: the
// open digest at that position stays open.
func TestPollOtherHistory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	start := f.pollOf(PollOptions{FromNow: true})
	f.finished("k1")
	got := f.pollOf(PollOptions{After: start.Cursor, Epoch: start.Epoch})
	if len(got.Digests) != 1 {
		t.Fatalf("%+v", got)
	}
	other := f.pollOf(PollOptions{After: got.Cursor, Epoch: "hep_another_history"})
	d, err := f.s.DigestByID(f.ctx, got.Digests[0].ID)
	if err != nil || !other.Truncated || len(other.Digests) != 0 || d.Phase != DigestSending {
		t.Fatalf("another history: %+v, digest %s %v", other, d.Phase, err)
	}
}

// A gap is learnt again by a retry after a lost answer: a digest older
// than the floor is withdrawn, and the same request again still says
// truncated and passes it, never an event it may still send.
func TestPollGapSurvivesRetry(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	start := f.pollOf(PollOptions{FromNow: true})
	for _, k := range []string{"a", "b", "c", "d", "e"} {
		f.finished(k)
	}
	page := f.pollOf(PollOptions{After: start.Cursor, Epoch: start.Epoch})
	if len(page.Digests) != 4 || !page.HasMore {
		t.Fatalf("the first page: %+v", page)
	}
	rest := f.pollOf(PollOptions{After: page.Cursor, Epoch: start.Epoch})
	if len(rest.Digests) != 1 || rest.HasMore {
		t.Fatalf("the second page: %+v", rest)
	}
	old := PollOptions{After: page.Cursor, Epoch: start.Epoch, Floor: Stamp(time.Now().Add(time.Minute))}
	first := f.pollOf(old)
	retry := f.pollOf(old)
	for _, p := range []Poll{first, retry} {
		if !p.Truncated || len(p.Digests) != 0 || p.Cursor != rest.Cursor {
			t.Fatalf("gap %+v (skipped %d)", p, rest.Cursor)
		}
	}
	f.finished("f")
	next := f.pollOf(PollOptions{After: page.Cursor, Epoch: start.Epoch})
	if !next.Truncated || len(next.Digests) != 1 || next.Cursor <= rest.Cursor {
		t.Fatalf("a new event after the gap: %+v", next)
	}
}

// A failed read of the pending notices fails the poll and its
// transaction.
func TestPollSelectionError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	start := f.pollOf(PollOptions{FromNow: true})
	f.finished("a")
	if _, err := f.s.exec(f.ctx, "ALTER TABLE peer_messages RENAME TO unavailable_messages"); err != nil {
		t.Fatal(err)
	}
	if p, err := f.s.PollEvents(f.ctx, "orig", PollOptions{After: start.Cursor, Epoch: start.Epoch, Max: 4}); err == nil {
		t.Fatalf("the poll hid a failed read: %+v", p)
	}
}

// hasMore says only that another event waits: a digest settled meanwhile
// is none.
func TestPollHasMoreNeedsAnEvent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	start := f.pollOf(PollOptions{FromNow: true})
	f.finished("a")
	f.finished("b")
	both := f.pollOf(PollOptions{After: start.Cursor, Epoch: start.Epoch})
	if len(both.Digests) != 2 {
		t.Fatalf("%+v", both)
	}
	n := both.Digests[1].Notices[0]
	if err := f.s.Ack(f.ctx, "orig", []NoticeRef{{ID: n.ID, RouteVersion: n.RouteVersion}}); err != nil {
		t.Fatal(err)
	}
	one := f.pollOf(PollOptions{After: start.Cursor, Epoch: start.Epoch, Max: 1})
	if len(one.Digests) != 1 || one.HasMore {
		t.Fatalf("hasMore without another event: %+v", one)
	}
	f.finished("c")
	again := f.pollOf(PollOptions{After: start.Cursor, Epoch: start.Epoch, Max: 1})
	if len(again.Digests) != 1 || !again.HasMore {
		t.Fatalf("a new notice waits: %+v", again)
	}
}

// A later pass of an open push stream (Hold) is no receipt: the digests at
// or before its position, which the stream wrote, stay open; it sends only
// what is after them, and a request's cursor later delivers them.
func TestPollHold(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	one := func([]Notice) int { return 1 }
	start, err := f.s.PollEvents(f.ctx, "orig", PollOptions{FromNow: true, Max: 4, Fit: one})
	if err != nil {
		t.Fatal(err)
	}
	f.finished("k1")
	first, err := f.s.PollEvents(f.ctx, "orig", PollOptions{After: start.Cursor, Epoch: start.Epoch, Hold: true, Max: 4, Fit: one})
	if err != nil || len(first.Digests) != 1 {
		t.Fatalf("first: %+v %v", first, err)
	}
	f.finished("k2")
	held, err := f.s.PollEvents(f.ctx, "orig", PollOptions{After: first.Cursor, Epoch: start.Epoch, Hold: true, Max: 4, Fit: one})
	if err != nil || len(held.Digests) != 1 || held.Digests[0].ID == first.Digests[0].ID {
		t.Fatalf("held: %+v %v", held, err)
	}
	if d, err := f.s.DigestByID(f.ctx, first.Digests[0].ID); err != nil || d.Phase != DigestSending {
		t.Fatalf("a written event was delivered by the stream's own pass: %+v %v", d, err)
	}
	if _, err := f.s.PollEvents(f.ctx, "orig", PollOptions{After: held.Cursor, Epoch: start.Epoch, Max: 4, Fit: one}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.Digests[0].ID, held.Digests[0].ID} {
		if d, err := f.s.DigestByID(f.ctx, id); err != nil || d.Phase != DigestDelivered {
			t.Fatalf("a request's cursor past it: %+v %v", d, err)
		}
	}
}
