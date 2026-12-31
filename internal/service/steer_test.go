package service

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// An executor's send to its originator is stored unresolved at import; the
// service decides it as it decides a session's send.
func TestExecutorSendToOriginatorSteers(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, modesFake{pullFake{names: names}})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"exec": "", "busy": "", "idle": ""})
	report(t, svc, "busy", 1, `{"turnId":"turn-7","running":true}`)
	send := func(to, key string) task.PeerMessage {
		t.Helper()
		m, _, err := store.Send(ctx, task.SendIn{Sender: h["exec"], To: to, Recipient: to, Key: key, Body: "from the executor",
			Delivery: task.DeliverySteer, Unresolved: true})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	busy, idle := send(h["busy"], "k1"), send(h["idle"], "k2")
	if busy.Control != task.ControlResolving || busy.Mode != task.DeliveryQueue {
		t.Fatalf("unresolved send = %+v", busy)
	}
	if err := svc.ResolveSends(ctx); err != nil {
		t.Fatal(err)
	}
	if m, _ := store.PeerMessageByID(ctx, busy.ID); m.Mode != task.DeliverySteer || m.TurnID != "turn-7" || m.Control != "" {
		t.Fatalf("busy originator = %+v", m)
	}
	if m, _ := store.PeerMessageByID(ctx, idle.ID); m.Mode != task.DeliveryQueue || m.Control != "" || !strings.Contains(m.DeliveryNote, "no turn running") {
		t.Fatalf("idle originator = %+v", m)
	}
	if list, _ := store.UnresolvedSends(ctx); len(list) != 0 {
		t.Fatal(list)
	}
}

// While the peer runs attempt A's turn, a followUp makes attempt B current, not
// delivered yet; a steer then must not go into A's turn framed with B's id. It
// is a new attempt after B, saying why, and B's input comes first.
func TestSteerToAWorkingPeerTask(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, modesFake{pullFake{names: names}})
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"lead": "lead", "p1": "worker"})
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: "worker", Brief: "review it"})
	if err != nil {
		t.Fatal(err)
	}
	poll := func() Poll {
		t.Helper()
		p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:p1", Waiter: "wp1"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ack := func(p Poll, turn string) {
		t.Helper()
		var refs []NoticeRef
		for _, n := range p.Notices {
			refs = append(refs, NoticeRef{ID: n.ID, TurnID: turn})
		}
		if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: "pull:p1", Refs: refs}); err != nil {
			t.Fatal(err)
		}
	}
	ack(poll(), "turn-a")
	// No turn reported running: a new attempt, saying why.
	m, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "first"})
	if err != nil || m.Delivery != task.DeliveryQueue || !strings.Contains(m.DeliveryNote, "no turn running") ||
		!strings.Contains(m.DeliveryNote, "new attempt") {
		t.Fatal(m, err)
	}
	ack(poll(), "turn-a")
	report(t, svc, "p1", 1, `{"turnId":"turn-a","running":true}`)
	// The reviewer's case: attempt B is current and not delivered.
	b, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "input of b", Delivery: task.DeliveryQueue})
	if err != nil {
		t.Fatal(err)
	}
	m, err = svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "steer after b"})
	if err != nil || m.Delivery != task.DeliveryQueue || m.AttemptID == b.AttemptID ||
		!strings.Contains(m.DeliveryNote, "has not received attempt "+b.AttemptID) {
		t.Fatal(m, err)
	}
	p := poll()
	if p.Control != nil || len(p.Notices) != 2 || !strings.Contains(p.Notices[0].Text+p.Text, "input of b") ||
		strings.Index(p.Text, "input of b") > strings.Index(p.Text, "steer after b") || strings.Contains(p.Text, "Message for task") {
		t.Fatalf("%+v", p)
	}
	// Both delivered in turn-b: the current attempt is bound to it, and a
	// steer goes into that turn under it.
	ack(p, "turn-b")
	report(t, svc, "p1", 2, `{"turnId":"turn-b","running":true}`)
	cur, _ := store.Get(ctx, tk.ID)
	m, err = svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "into the turn"})
	if err != nil || m.Delivery != task.DeliverySteer || m.State != "sent" || m.AttemptID != cur.AttemptID ||
		!strings.Contains(m.DeliveryNote, "Bound to the turn the peer runs now") {
		t.Fatal(m, err)
	}
	if again, _ := store.Get(ctx, tk.ID); again.AttemptID != cur.AttemptID || again.State != task.Working {
		t.Fatal("the steer made a new attempt", again)
	}
	// The peer's driver gets it alone, bound to its running turn, naming
	// the task and the attempt.
	p = poll()
	if p.Control == nil || p.Control.Mode != task.DeliverySteer || p.Control.TurnID != "turn-b" ||
		!strings.Contains(p.Text, "Message for task "+tk.ID+" (attempt "+cur.AttemptID+")") || !strings.Contains(p.Text, "into the turn") {
		t.Fatalf("%+v", p)
	}
}
