package task

import (
	"errors"
	"testing"
)

func TestADeliveredDigestIsReadBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	f.finished("k2")
	found := func(originator, id string, want int) {
		t.Helper()
		d, got, err := f.s.DigestEntries(f.ctx, id)
		if want == 0 && errors.Is(err, ErrNotFound) {
			return
		}
		if err != nil || d.Originator != originator || len(got) != want {
			t.Fatalf("%s %s = %d of %s %v, want %d", originator, id, len(got), d.Originator, err, want)
		}
	}
	// Notices without a recorded digest are not guessed into one.
	pending := f.notices()
	if len(pending) != 2 {
		t.Fatalf("pending = %+v", pending)
	}
	found("orig", DigestID("orig", pending), 0)
	found("orig", DigestID("orig", pending[1:]), 0)
	// A pull poll records its membership; the record outlives the ack.
	polled := handedRead(t, f.s, "orig")
	both := DigestID("orig", polled)
	found("orig", both, 2)
	found("orig", "dgt_00000000000000000000000000000000", 0)
	if err := f.s.Ack(f.ctx, "orig", Refs([]string{polled[0].ID, polled[1].ID})); err != nil {
		t.Fatal(err)
	}
	found("orig", both, 2)
	f.finished("k3")
	pushed, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || pushed == nil {
		t.Fatal(pushed, err)
	}
	found("orig", pushed.ID, 1)
}
