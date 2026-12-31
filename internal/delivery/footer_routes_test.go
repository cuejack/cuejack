package delivery

import (
	"context"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// footerBacked requires the text a route really gave to name, in its
// footer, the delivery's own id, and the ledger to have that digest's
// record with its members.
func footerBacked(t *testing.T, store *task.Store, route, id, text string) {
	t.Helper()
	if got := DigestIn(text); got == "" || got != id {
		t.Fatalf("%s: footer %q, delivery %q:\n%s", route, got, id, text)
	}
	d, entries, err := store.DigestEntries(context.Background(), id)
	if err != nil || d.ID != id || len(entries) == 0 {
		t.Fatalf("%s: the read by the footer id: %+v %d %v", route, d, len(entries), err)
	}
}

func TestPushRoutesFooterIsRecorded(t *testing.T) {
	t.Parallel()
	t.Run("push", func(t *testing.T) {
		t.Parallel()
		e := start(t, true)
		_, s, a := e.run("k1")
		e.report(s, a)
		e.until("a send", func() bool { return len(e.p.sends()) == 1 })
		d := e.p.sends()[0]
		footerBacked(t, e.store, "push", d.ID, d.Text)
	})
	t.Run("solo control", func(t *testing.T) {
		t.Parallel()
		e := start(t, true)
		e.p.set(func(p *fakePlugin) { p.busy, p.turn = true, "t1" })
		me, from := e.peers()
		e.send(from, me, "s", "steer body", task.DeliverySteer, "t1")
		e.until("the steer", func() bool { return len(e.p.steers()) == 1 })
		d := e.p.steers()[0]
		footerBacked(t, e.store, "solo control", d.ID, d.Text)
	})
	t.Run("channel resume", func(t *testing.T) {
		t.Parallel()
		e := startChannel(t)
		c, s := outboxOf(t, e, PushOptions{})
		d := e.begin("open")
		// This outbox never pushed it: Received pushes the open digest
		// again from its record.
		if got, err := s.Received(context.Background(), d.ID); got || err == nil {
			t.Fatal(got, err)
		}
		c.pushes.Wait()
		p := e.ch.seen()
		if len(p) != 1 {
			t.Fatal(len(p))
		}
		footerBacked(t, e.store, "channel resume", p[0].DigestID, p[0].Text)
	})
}
