package task

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTableQueueCapIsSeparate(t *testing.T) {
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
	in := func(i int) TableInbound {
		return TableInbound{Table: tb.ID, Sender: "table:x:" + key + ":claude-cli-aaaaaa", WireID: fmt.Sprintf("msg_%032x", i), Thread: fmt.Sprintf("thr_%032x", i),
			Recipient: r.Handle, Body: "hi", Delivery: DeliveryQueue, Party: TableParty{Handle: "claude-cli-aaaaaa#00000000", Name: "a", Person: "Alice"}}
	}
	if _, _, err := f.s.ReceiveTableMessage(f.ctx, in(0), clock); !errors.Is(err, ErrNotSeated) {
		t.Fatalf("an unseated recipient: %v", err)
	}
	if err := f.s.SeatAgent(f.ctx, tb.ID, r.Handle, clock); err != nil {
		t.Fatal(err)
	}
	for i := range MaxTableQueued {
		if _, _, err := f.s.ReceiveTableMessage(f.ctx, in(i), clock); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, dedup, err := f.s.ReceiveTableMessage(f.ctx, in(0), clock); err != nil || !dedup {
		t.Fatalf("a repeat: %v %v", dedup, err)
	}
	if _, _, err := f.s.ReceiveTableMessage(f.ctx, in(MaxTableQueued), clock); !errors.Is(err, ErrTableQueueFull) {
		t.Fatalf("over the table cap: %v", err)
	}
	if _, _, err := f.s.Send(f.ctx, SendIn{Sender: local.Handle, To: r.Handle, Recipient: r.Handle, Key: "k", Body: "from my own agent"}); err != nil {
		t.Fatalf("a local send is blocked by table messages: %v", err)
	}
	// A thread this Cuejack holds for other messages is not a table's.
	m, _, err := f.s.Send(f.ctx, SendIn{Sender: local.Handle, To: r.Handle, Recipient: r.Handle, Key: "k2", Body: "local thread"})
	if err != nil {
		t.Fatal(err)
	}
	x := in(1000)
	x.Thread = m.Thread
	f.s.exec(f.ctx, `UPDATE peer_messages SET state='acked' WHERE table_id=?`, tb.ID)
	if _, _, err := f.s.ReceiveTableMessage(f.ctx, x, clock); !errors.Is(err, ErrIDUsed) {
		t.Fatalf("a table message into a local thread: %v", err)
	}
	// The break-up deletes the table's messages and keeps the others.
	if err := f.s.DeleteTable(f.ctx, tb.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	f.s.db.QueryRowContext(f.ctx, `SELECT count(*) FROM peer_messages`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d messages after the break-up, want the 2 local ones", n)
	}
}

// A heartbeat to a session holding 50 unread table messages and 50 of its own.
func TestHeartbeatIgnoresTableMessages(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	h, other := f.peer("s1"), f.peer("s2")
	key := strings.Repeat("a", 64)
	tb, err := f.s.CreateTable(f.ctx, Table{Name: "t", HostKey: key, HostName: "Robin", SelfName: "Robin"})
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return time.Now() }
	if err := f.s.SeatAgent(f.ctx, tb.ID, h, clock); err != nil {
		t.Fatal(err)
	}
	for i := range MaxTableQueued {
		if _, _, err := f.s.ReceiveTableMessage(f.ctx, TableInbound{Table: tb.ID, Sender: "table:x", WireID: fmt.Sprintf("msg_%032x", i),
			Thread: fmt.Sprintf("thr_%032x", i), Recipient: h, Body: "hi", Delivery: DeliveryQueue,
			Party: TableParty{Handle: "claude-cli-aaaaaa#00000000", Person: "Alice"}}, clock); err != nil {
			t.Fatal(err)
		}
	}
	for i := range MaxQueued / 2 {
		f.send(SendIn{Sender: other, Recipient: h, Key: fmt.Sprint("k", i), Body: "hi"})
	}
	sc := f.heartbeat(h, "")
	if o := f.fire(sc, t0.Add(time.Hour)).Decided[0]; o.Outcome != Admitted {
		t.Fatalf("heartbeat %+v", o)
	}
}
