package local

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// msgRun is a two-way paired run (A calls B "b", B calls A "mini") with
// one Claude Code session on each machine: sa on A, sb on B. ha and hb
// are their handles, each qualified as the other machine names it.
type msgRun struct {
	*fedRun
	ha, hb string
}

func newMsgRun(t *testing.T) *msgRun {
	t.Helper()
	a, b := newFedDaemon(t), newFedDaemon(t)
	for _, d := range []*fedDaemon{a, b} {
		d.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
	}
	r := &msgRun{fedRun: runOf(t, a, b)}
	twoWay(t, a, b)
	r.ha = a.session(t, "claude:sa", r.root) + "@mini"
	r.hb = b.session(t, "claude:sb", r.proj) + "@b"
	r.sees(t, a, r.hb)
	r.sees(t, b, r.ha)
	return r
}

// session registers a Claude Code session on d and returns its handle.
func (d *fedDaemon) session(t *testing.T, originator, cwd string) string {
	t.Helper()
	ctx := context.Background()
	// A first load that ran a turn, then the load the test
	// reports under: its report numbers start at 1.
	if _, err := d.agent().RegisterWaiter(ctx, service.WaiterRequest{Originator: originator, Waiter: "w0", Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.agent().ObserveAgent(ctx, service.ObserveRequest{Originator: originator, Waiter: "w0", Seq: 1, Activity: json.RawMessage(`{"state":"idle","turnId":"t0"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.agent().RegisterWaiter(ctx, service.WaiterRequest{Originator: originator, Waiter: "w1", Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	l, err := d.owner().Agents(ctx, service.AgentsRequest{Scope: service.ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range l.Agents {
		if a.Cwd == cwd {
			return a.Handle
		}
	}
	t.Fatalf("no session in %s: %+v", cwd, l)
	return ""
}

// sees waits until d's agents list the remote session handle.
func (r *msgRun) sees(t *testing.T, d *fedDaemon, handle string) {
	t.Helper()
	eventually(t, handle+" listed", func() bool {
		l, err := d.agent().Agents(context.Background(), service.AgentsRequest{Originator: "me", Scope: service.ScopeAll})
		if err != nil {
			return false
		}
		for _, a := range l.Agents {
			if a.Handle == handle && a.Machine != "" {
				return true
			}
		}
		return false
	})
}

// send sends text from A's session to B's.
func (r *msgRun) send(key, text, delivery string) (service.SendReceipt, error) {
	return r.a.svc.Load().Send(context.Background(), service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: text, Key: key, Delivery: delivery})
}

// waitStatus waits until a repeat of the send keyed key on A shows state
// and the delivery asked when it was sent.
func (r *msgRun) waitStatus(t *testing.T, key, text, delivery, state string) service.SendReceipt {
	t.Helper()
	var got service.SendReceipt
	eventually(t, "message "+key+" "+state+" on A", func() bool {
		var err error
		got, err = r.send(key, text, delivery)
		return err == nil && got.Status == state
	})
	return got
}

// messageNotices is d's pending message notices of originator.
func (d *fedDaemon) messageNotices(originator string) []service.Notice {
	var out []service.Notice
	for _, n := range d.pending(originator) {
		if n.Message != nil {
			out = append(out, n)
		}
	}
	return out
}

// A send from A's session to B's session and B's reply, end to end.
func TestFederationSendEndToEnd(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	// The receipt is A's copy when the call reads it: A imports none of
	// B's decision before that (setBlind), as it may under load.
	r.a.faults.setBlind("", "")
	got, err := r.send("k1", "hello from a", "")
	if err != nil {
		t.Fatal(err)
	}
	r.a.faults.set("")
	if got.Status != task.MessageQueued || got.To != r.hb || got.Hop != 1 || got.Delivery != task.DeliverySteer ||
		got.DeliveryNote != "Machine b binds it to its running turn, else queues it." || got.Deduplicated || !strings.HasPrefix(got.MessageID, "msg_") {
		t.Fatalf("receipt: %+v", got)
	}
	// B's resolver sees no turn running: queue, and why, reach A.
	eventually(t, "B's decision on A", func() bool {
		again, err := r.send("k1", "hello from a", "")
		return err == nil && again.Deduplicated && again.Delivery == task.DeliveryQueue && strings.Contains(again.DeliveryNote, "saw no turn running")
	})
	var n service.Notice
	eventually(t, "the message on B", func() bool {
		ns := r.b.messageNotices("claude:sb")
		if len(ns) == 1 {
			n = ns[0]
		}
		return len(ns) == 1
	})
	md := n.Message.Metadata
	if n.Kind != task.NoticeMessage || n.Message.MessageID != got.MessageID || n.Message.ContextID != got.Thread || md.From != r.ha ||
		md.FromTask != "" || md.Hop != 1 || n.Machine != "mini" || n.Message.Parts[0].Text != "hello from a" {
		t.Fatalf("on B: %+v %+v", n, md)
	}
	r.waitStatus(t, "k1", "hello from a", "", task.MessageDelivered)
	// B's session replies to the qualified sender.
	reply, err := r.b.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sb", To: md.From, Text: "hello back", ReplyTo: got.MessageID, Delivery: "queue"})
	if err != nil || reply.Thread != got.Thread || reply.Hop != 2 || reply.To != r.ha {
		t.Fatalf("reply: %+v %v", reply, err)
	}
	var back service.Notice
	eventually(t, "the reply on A", func() bool {
		ns := r.a.messageNotices("claude:sa")
		if len(ns) == 1 {
			back = ns[0]
		}
		return len(ns) == 1
	})
	if bm := back.Message.Metadata; bm.From != r.hb || bm.ReplyTo != got.MessageID || back.Message.ContextID != got.Thread || bm.Hop != 2 ||
		back.Machine != "b" || back.Message.Parts[0].Text != "hello back" {
		t.Fatalf("reply on A: %+v %+v", back, bm)
	}
	if _, err := r.b.agent().Ack(ctx, service.AckRequest{Originator: "claude:sb", IDs: []string{n.ID}}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(t, "k1", "hello from a", "", task.MessageAcked)
	// The reply's states reach B too: A's session read it.
	eventually(t, "the reply delivered on B", func() bool {
		again, err := r.b.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sb", To: md.From, Text: "hello back", ReplyTo: got.MessageID, Delivery: "queue"})
		return err == nil && again.Deduplicated && again.Status == task.MessageDelivered
	})
}

// heldSend is the request the fault transport saw last on the send route.
func (f *faults) heldSend(t *testing.T) federation.Send {
	t.Helper()
	var in federation.Send
	if err := json.Unmarshal(f.body(), &in); err != nil || !strings.HasPrefix(in.Key, "fwd_") {
		t.Fatalf("no send seen: %s %v", f.body(), err)
	}
	return in
}

// sendAndStop starts a send that the fault transport holds (mode), then
// stops A while it is in flight, and starts A again.
func (r *msgRun) sendAndStop(t *testing.T, mode, key string) {
	t.Helper()
	r.sees(t, r.a, r.hb)
	r.a.faults.setOn(mode, federation.SendPath)
	held := r.a.faults.held
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "work " + key, Key: key, Delivery: "queue"})
	}()
	select {
	case <-held:
	case <-time.After(testenv.Scale(10 * time.Second)):
		t.Fatal("the send never reached the transport")
	}
	cancel()
	testenv.Await(t, "the canceled send", 30*time.Second, done, "cuejack/internal/")
	r.a.halt()
	r.a.faults.set("")
	r.a.start()
}

// linkClient is a federation client with A's credential, and B's health.
func (r *msgRun) linkClient(t *testing.T) (*federation.Client, federation.Health) {
	t.Helper()
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return c, h
}

// wantSending is the answer of a send whose reply was lost: a receipt
// with status sending, which its drain confirms.
func wantSending(t *testing.T, got service.SendReceipt, err error) {
	t.Helper()
	if err != nil || got.Status != task.ForwardSending || !strings.Contains(got.Note, "Cuejack confirms it with machine b. Do not send it again.") {
		t.Fatalf("got %+v %v, want status sending", got, err)
	}
}

// eventuallyCode waits until call fails with code and text.
func eventuallyCode(t *testing.T, what string, call func() error, code service.Code, text string) {
	t.Helper()
	var err error
	eventually(t, what, func() bool {
		err = call()
		return service.CodeOf(err) == code && strings.Contains(fmt.Sprint(err), text)
	})
}

// A lost reply or a stop while sending leaves the send unknown; its drain
// settles it by its key and nothing is sent again.
func TestFederationSendLostReply(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	onB := func() int { return len(r.b.messageNotices("claude:sb")) }
	// The reply is lost after B committed. A is blind to outcomes
	// (setBlind) until the test lifts it: the drain's settle or the import
	// of B's stream would confirm it before the call reads it.
	r.a.faults.setBlind("drop-reply", federation.SendPath)
	got, err := r.send("k1", "one", "queue")
	wantSending(t, got, err)
	if onB() != 1 || r.a.faults.count() != 1 {
		t.Fatalf("after a lost reply: %d on b, %d sent", onB(), r.a.faults.count())
	}
	r.a.faults.setOn("", federation.SendPath)
	// (B's read above may already have made it delivered.)
	eventually(t, "the drain to settle k1", func() bool {
		got, err = r.send("k1", "one", "queue")
		return err == nil && got.Deduplicated && got.To == r.hb && got.Status != task.ForwardSending
	})
	if r.a.faults.count() != 0 || onB() != 1 {
		t.Fatalf("the repeat sent again: %d", r.a.faults.count())
	}
	// Keyless: the repeat finds the open send at any age.
	r.a.faults.setBlind("drop-reply", federation.SendPath)
	got, err = r.send("", "keyless", "queue")
	wantSending(t, got, err)
	if got, err := r.send("", "keyless", "queue"); err != nil || !got.Deduplicated || onB() != 2 || r.a.faults.count() != 1 {
		t.Fatalf("keyless repeat: %+v %v %d", got, err, r.a.faults.count())
	}
	// Only the line's head is sent: the next send waits until the drain
	// settled this one.
	r.a.faults.setOn("", federation.SendPath)
	eventually(t, "the drain to settle the keyless send", func() bool {
		got, err := r.send("", "keyless", "queue")
		return err == nil && got.Deduplicated && got.Status != task.ForwardSending
	})
	if r.a.faults.count() != 0 || onB() != 2 {
		t.Fatalf("the keyless repeat sent again: %d", r.a.faults.count())
	}
	// Lost before B committed: settle refuses, the copy is refused and
	// its hop given back, and the delayed original cannot pass.
	r.a.faults.setBlind("refuse", federation.SendPath)
	got, err = r.send("k2", "two", "queue")
	wantSending(t, got, err)
	held := r.a.faults.heldSend(t)
	r.a.faults.set("")
	eventuallyCode(t, "the drain to settle k2", func() error { _, err := r.send("k2", "two", "queue"); return err },
		service.Conflict, "Machine b refused message "+held.MessageID)
	c, h := r.linkClient(t)
	if _, err := c.Send(ctx, h.RuntimeID, h.Epoch, held); status(err) != http.StatusConflict {
		t.Fatalf("delayed original: %v", err)
	}
	if onB() != 2 {
		t.Fatalf("%d messages on b", onB())
	}
	// A refused copy is no earlier try: the same keyless text is new.
	if got, err := r.send("", "two", "queue"); err != nil || got.Deduplicated || got.Hop != 1 || onB() != 3 {
		t.Fatalf("after a refusal: %+v %v", got, err)
	}
	// A stops while it sends, after B committed: the start settles it.
	r.sendAndStop(t, "hold-after", "k3")
	eventually(t, "the start to settle k3", func() bool {
		got, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "work k3", Key: "k3", Delivery: "queue"})
		return err == nil && got.Deduplicated && got.Status != task.ForwardSending
	})
	if onB() != 4 {
		t.Fatalf("%d messages on b", onB())
	}
	// A stops before anything reached B: refused, nothing delivered.
	r.sendAndStop(t, "hold-before", "k4")
	eventuallyCode(t, "the start to settle k4", func() error {
		_, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "work k4", Key: "k4", Delivery: "queue"})
		return err
	}, service.Conflict, "Machine b refused message")
	if onB() != 4 {
		t.Fatalf("%d messages on b", onB())
	}
}

// A send while B is offline is held and goes once when B is back; B in
// quarantine, A in quarantine or a removed pairing sends nothing.
func TestFederationSendOffline(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	onB := func() int { return len(r.b.messageNotices("claude:sb")) }
	r.b.halt()
	got, err := r.send("k1", "one", "queue")
	if err != nil || got.Status != task.ForwardQueued || !strings.Contains(got.Note, "Machine b is away. Cuejack sends it when b is back") {
		t.Fatalf("held: %+v %v", got, err)
	}
	_, err = r.send("ki", "stop", "interrupt")
	wantCode(t, err, service.Unavailable, "Machine b is not reachable. Nothing was sent.")
	r.b.start()
	eventually(t, "the held message on b", func() bool { return onB() == 1 })
	// B commits before A has its receipt: committed on A, the receipt is
	// the copy's, with no hold note.
	eventually(t, "the held message committed on A", func() bool {
		got, err = r.send("k1", "one", "queue")
		return err == nil && got.Status != task.ForwardSending
	})
	if !got.Deduplicated || got.Hop != 1 || got.Note != "" {
		t.Fatalf("after b returned: %+v", got)
	}
	// B in quarantine takes nothing until its owner releases it.
	r.b.halt()
	if _, err := DeclareRestore(ctx, r.b.dir); err != nil {
		t.Fatal(err)
	}
	before := r.a.list().Paired[0].AcceptedEpoch
	r.b.start()
	// A restore gives b a new history: a message held under the old one
	// would be refused when A adopts it.
	eventually(t, "A to adopt b's new history", func() bool { return r.a.list().Paired[0].AcceptedEpoch != before })
	if got, err := r.send("k2", "two", "queue"); err != nil || got.Status != task.ForwardQueued {
		t.Fatalf("b in quarantine: %+v %v", got, err)
	}
	if onB() != 1 {
		t.Fatalf("%d messages on b in quarantine", onB())
	}
	if _, err := r.b.owner().ReleaseRestore(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the message held for b's quarantine", func() bool { return onB() == 2 })
	// A in quarantine sends nothing.
	r.a.halt()
	if _, err := DeclareRestore(ctx, r.a.dir); err != nil {
		t.Fatal(err)
	}
	r.a.start()
	_, err = r.send("k3", "three", "queue")
	wantCode(t, err, service.Unavailable, "quarantine")
	if _, err := r.a.owner().ReleaseRestore(ctx); err != nil {
		t.Fatal(err)
	}
	// The pairing removed: the machine is no longer named.
	if _, err := r.a.owner().RemoveMachine(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	_, err = r.send("k4", "four", "queue")
	wantCode(t, err, service.NotFound, "No paired machine has the name")
	if n := onB(); n != 2 {
		t.Fatalf("%d messages on b", n)
	}
}

// A send to a recipient on B that ended, before the send or before its
// acknowledgment.
func TestFederationSendGoneRecipient(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	got, err := r.send("k1", "before the end", "queue")
	if err != nil {
		t.Fatal(err)
	}
	// A's view stops, so A still names the session after it ends: a new
	// session on B ends the view's read in flight, and the next is refused.
	r.a.faults.setOn("refuse", federation.StatusPath)
	r.b.session(t, "claude:sx", r.b.dir)
	eventually(t, "A's view of b to stop", func() bool {
		st, err := r.a.owner().Status(ctx, service.StatusRequest{})
		return err == nil && len(st.Machines) == 1 && !st.Machines[0].Reachable
	})
	if _, err := r.b.agent().ReleaseWaiter(ctx, service.WaiterRequest{Originator: "claude:sb", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	var told service.Notice
	eventually(t, "the undeliverable notice on A", func() bool {
		ns := r.a.messageNotices("claude:sa")
		if len(ns) == 1 {
			told = ns[0]
		}
		return len(ns) == 1
	})
	if told.Kind != task.NoticeUndeliverable || told.Message.MessageID != got.MessageID || told.Machine != "b" || told.Message.Metadata.To != r.hb {
		t.Fatalf("undeliverable: %+v", told)
	}
	if again, err := r.send("k1", "before the end", "queue"); err != nil || again.Status != task.MessageUndeliverable {
		t.Fatalf("the sender's view: %+v %v", again, err)
	}
	_, err = r.send("k2", "after the end", "queue")
	// The refusal names the agent with its shown name.
	hb := strings.TrimSuffix(r.hb, "@b")
	wantCode(t, err, service.Conflict, "Machine b refused the message: Agent "+hb+" ("+task.Nickname(hb)+") ended.")
}

// Delivery modes over the link work as locally.
func TestFederationSendModes(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	ring := json.RawMessage(`{"state":"working","turnId":"t1","running":true,"prompt":"go","steps":[],"at":"2026-10-14T04:00:00Z"}`)
	if _, err := r.b.agent().ObserveAgent(ctx, service.ObserveRequest{Originator: "claude:sb", Waiter: "w1", Seq: 1, Activity: ring}); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{task.DeliverySteer, task.DeliveryInterrupt} {
		if _, err := r.send("k-"+mode, mode, mode); err != nil {
			t.Fatal(err)
		}
		eventually(t, mode+" bound on A", func() bool {
			got, err := r.send("k-"+mode, mode, mode)
			return err == nil && got.Delivery == mode && strings.HasPrefix(got.DeliveryNote, "Bound to the turn that runs now")
		})
	}
	// The turn ended: no turn to bind, so queue.
	idle := json.RawMessage(`{"state":"idle","turnId":"t1","running":false,"at":"2026-10-14T04:00:05Z"}`)
	if _, err := r.b.agent().ObserveAgent(ctx, service.ObserveRequest{Originator: "claude:sb", Waiter: "w1", Seq: 2, Activity: idle}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.send("k-late", "late", task.DeliveryInterrupt); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the fallback on A", func() bool {
		got, err := r.send("k-late", "late", task.DeliveryInterrupt)
		return err == nil && got.Delivery == task.DeliveryQueue && strings.Contains(got.DeliveryNote, "saw no turn running")
	})
}

// A history change on B leaves an unknown send unknown, never refused.
func TestFederationSendEpochChange(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	// No settle or import may confirm k1 before B's history changes.
	r.a.faults.setBlind("drop-reply", federation.SendPath)
	got, err := r.send("k1", "one", "queue")
	wantSending(t, got, err)
	r.b.halt()
	if _, err := DeclareRestore(ctx, r.b.dir); err != nil {
		t.Fatal(err)
	}
	r.b.start()
	if _, err := r.b.owner().ReleaseRestore(ctx); err != nil {
		t.Fatal(err)
	}
	// Every read of B now starts with its health: the new history.
	r.a.faults.set("")
	eventuallyCode(t, "the new history adopted", func() error { _, err := r.send("k1", "one", "queue"); return err },
		service.Unavailable, "Its ledger history changed, so Cuejack cannot confirm it.")
	// A new message goes under B's new history.
	if got, err := r.send("k2", "two", "queue"); err != nil || got.Deduplicated {
		t.Fatalf("after the history change: %+v %v", got, err)
	}
}

func TestFederationSendRepeat(t *testing.T) {
	pairParallel(t)
	r := newMsgRun(t)
	r.a.faults.setOn("", federation.SendPath)
	first, err := r.send("k1", "one", "queue")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got, err := r.send("k1", "one", "queue"); err != nil || !got.Deduplicated || got.MessageID != first.MessageID {
			t.Fatalf("repeat: %+v %v", got, err)
		}
	}
	_, err = r.send("k1", "other", "queue")
	wantCode(t, err, service.Conflict, "The key was used for a different message")
	keyless, err := r.send("", "free", "queue")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.send("", "free", "queue"); err != nil || !got.Deduplicated || got.MessageID != keyless.MessageID {
		t.Fatalf("keyless repeat: %+v %v", got, err)
	}
	if n := r.a.faults.count(); n != 2 {
		t.Fatalf("%d sends reached b", n)
	}
	// B's session reads and acknowledges both: each state change imports
	// once, and the stream settles.
	ns := r.b.messageNotices("claude:sb")
	if len(ns) != 2 {
		t.Fatalf("%d on b", len(ns))
	}
	if _, err := r.b.agent().Ack(context.Background(), service.AckRequest{Originator: "claude:sb", IDs: []string{ns[0].ID, ns[1].ID}}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(t, "k1", "one", "queue", task.MessageAcked)
	eventually(t, "the stream to settle", func() bool {
		g, p := r.b.list().Granted, r.a.list().Paired
		return len(g) == 1 && len(p) == 1 && g[0].NoticesExported == 4 && g[0].NoticesAcked == 4 && p[0].NoticesImported == 4
	})
}

// The text bounds hold on both machines, at the worst escaping too.
func TestFederationSendBounds(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	r.a.faults.setOn("", federation.SendPath)
	_, err := r.send("k1", strings.Repeat("x", task.MaxMessageBody+1), "queue")
	wantCode(t, err, service.InvalidArgument, "The limit is 16384 bytes")
	if r.a.faults.count() != 0 {
		t.Fatal("an oversized text was sent")
	}
	c, h := r.linkClient(t)
	over := federation.Send{Key: "fwd_" + strings.Repeat("0", 32), MessageID: "msg_" + strings.Repeat("0", 32), Thread: "thr_" + strings.Repeat("0", 32),
		To: strings.TrimSuffix(r.hb, "@b"), From: "claude-cli-x", Text: strings.Repeat("x", task.MaxMessageBody+1), Delivery: "queue"}
	if _, err := c.Send(ctx, h.RuntimeID, h.Epoch, over); status(err) != http.StatusBadRequest || !strings.Contains(err.Error(), "The limit is 16384 bytes") {
		t.Fatalf("B took an oversized text: %v", err)
	}
	worst := strings.Repeat("<", task.MaxMessageBody)
	got, err := r.send("k2", worst, "queue")
	if err != nil || got.Status != task.MessageQueued {
		t.Fatalf("largest valid: %+v %v", got, err)
	}
	ns := r.b.messageNotices("claude:sb")
	if len(ns) != 1 || ns[0].Message.Parts[0].Text != worst {
		t.Fatal("B does not keep the text whole")
	}
}

// Hops count on each machine.
func TestFederationThreadHops(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	reply := ""
	for i := 1; i <= 60; i++ {
		got, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "hop", ReplyTo: reply, Delivery: "queue"})
		// The note ends with the hop's note; a send that waits (unknown
		// at the 8 s bound under load, or queued behind it) says so first.
		hop := delivery.HopNote(int64(i))
		if err != nil || got.Hop != int64(i) || !strings.HasSuffix(got.Note, hop) || hop == "" && strings.Contains(got.Note, "this thread has") {
			t.Fatalf("hop %d: %+v %v", i, got, err)
		}
		reply = got.MessageID
		if i%20 == 0 {
			// B's session reads them, so its queue never fills.
			var ids []string
			for _, n := range r.b.messageNotices("claude:sb") {
				ids = append(ids, n.ID)
				if n.Message.Metadata.Hop >= task.HopNote && n.Message.Metadata.Note == "" {
					t.Fatalf("no note on b at hop %d", n.Message.Metadata.Hop)
				}
				if n.Message.Metadata.Hop > int64(i) {
					t.Fatalf("b counted hop %d after %d sends", n.Message.Metadata.Hop, i)
				}
			}
			if len(ids) == 0 {
				t.Fatalf("b has no messages at hop %d", i)
			}
			if _, err := r.b.agent().Ack(ctx, service.AckRequest{Originator: "claude:sb", IDs: ids}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A thread continues onto a machine that never held it, as locally.
func TestFederationSendReplyParent(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	hc := r.a.session(t, "claude:sc", r.a.dir)
	parent, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sc", To: strings.TrimSuffix(r.ha, "@mini"), Text: "local", Delivery: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "onward", ReplyTo: parent.MessageID, Delivery: "queue"})
	if err != nil || got.Thread != parent.Thread || got.Hop != 2 {
		t.Fatalf("onward: %+v %v", got, err)
	}
	ns := r.b.messageNotices("claude:sb")
	if len(ns) != 1 || ns[0].Message.ContextID != parent.Thread || ns[0].Message.Metadata.ReplyTo != parent.MessageID || ns[0].Message.Metadata.Hop != 1 {
		t.Fatalf("on b: %+v", ns)
	}
	// Another A-only parent in the same thread.
	second, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sc", To: strings.TrimSuffix(r.ha, "@mini"), Text: "more", ReplyTo: parent.MessageID, Delivery: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "again", ReplyTo: second.MessageID, Delivery: "queue"}); err != nil || got.Thread != parent.Thread {
		t.Fatalf("again: %+v %v", got, err)
	}
	if ns := r.b.messageNotices("claude:sb"); len(ns) != 2 || ns[1].Message.ContextID != parent.Thread || ns[1].Message.Metadata.Hop != 2 {
		t.Fatalf("on b again: %+v", ns)
	}
	// A thread B opened with A's session continues through a parent only
	// A holds.
	fromB, err := r.b.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sb", To: r.ha, Text: "from b", Delivery: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "b's message on a", func() bool {
		for _, n := range r.a.messageNotices("claude:sa") {
			if n.Message.MessageID == fromB.MessageID {
				return true
			}
		}
		return false
	})
	aside, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: hc, Text: "aside", ReplyTo: fromB.MessageID, Delivery: "queue"})
	if err != nil || aside.Thread != fromB.Thread {
		t.Fatalf("aside: %+v %v", aside, err)
	}
	if got, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sc", To: r.hb, Text: "back", ReplyTo: aside.MessageID, Delivery: "queue"}); err != nil || got.Thread != fromB.Thread {
		t.Fatalf("back to b: %+v %v", got, err)
	}
	// A forged thread: one B holds for its own sessions' conversation.
	r.b.session(t, "claude:sx", r.b.dir)
	own, err := r.b.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sx", To: strings.TrimSuffix(r.hb, "@b"), Text: "b only", Delivery: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	c, h := r.linkClient(t)
	forged := federation.Send{Key: "fwd_" + strings.Repeat("1", 32), MessageID: "msg_" + strings.Repeat("1", 32), Thread: own.Thread,
		ReplyTo: "msg_" + strings.Repeat("2", 32), To: strings.TrimSuffix(r.hb, "@b"), From: hc, Text: "forged", Delivery: "queue"}
	if _, err := c.Send(ctx, h.RuntimeID, h.Epoch, forged); status(err) != http.StatusConflict {
		t.Fatalf("a forged thread: %v", err)
	}
}

// A lost reply, then the message's state from B's stream, settles the
// send.
func TestFederationSendStateSettles(t *testing.T) {
	pairParallel(t)
	r := newMsgRun(t)
	r.a.faults.setBlind("drop-reply", federation.SendPath)
	got, err := r.send("k1", "one", "queue")
	wantSending(t, got, err)
	held := r.a.faults.heldSend(t)
	// From here B's stream is read again and every settle of the send is
	// refused, so only the import can settle it.
	r.a.faults.setOn("refuse", federation.SettlePath(held.Key))
	// B's session reads it: delivered, a state change in B's stream.
	if ns := r.b.messageNotices("claude:sb"); len(ns) != 1 {
		t.Fatalf("on b: %+v", ns)
	}
	eventually(t, "the state imported on A", func() bool {
		p := r.a.list().Paired
		return len(p) == 1 && p[0].NoticesImported >= 1
	})
	eventually(t, "the import to settle k1", func() bool {
		got, err = r.send("k1", "one", "queue")
		return err == nil && got.Status != task.ForwardSending
	})
	if !got.Deduplicated || got.Status != task.MessageDelivered || got.MessageID != held.MessageID {
		t.Fatalf("repeat: %+v", got)
	}
	// Committed: a repeat answers from A's ledger and asks B nothing.
	// Only the requests the repeat itself starts are counted (asking), so
	// a drain's settle that started meanwhile is not.
	got, err = r.a.svc.Load().Send(asking(context.Background()), service.Agent,
		service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "one", Key: "k1", Delivery: "queue"})
	if err != nil || !got.Deduplicated || got.Status != task.MessageDelivered {
		t.Fatalf("repeat: %+v %v", got, err)
	}
	if n := r.a.faults.askedCount(); n != 0 {
		t.Fatalf("the repeat asked b: %d requests", n)
	}
}

// replyOnB waits until B holds message id, reading B's ledger, not its
// session's notices (a read would change the message's state, which A
// imports), and replies to it from B's session, keyed key.
func (r *msgRun) replyOnB(t *testing.T, id, key string) (service.SendReceipt, error) {
	t.Helper()
	onB := r.onB(t)
	eventually(t, "message "+id+" on b", func() bool {
		_, err := onB.PeerMessageByID(context.Background(), id)
		return err == nil
	})
	return r.b.svc.Load().Send(context.Background(), service.Agent, service.SendRequest{Originator: "claude:sb", To: r.ha, Text: "reply " + key, ReplyTo: id,
		Key: key, Delivery: "queue"})
}

// A reply to a message whose send A has no outcome for yet is a normal
// reply; it settles nothing.
func TestFederationReplyToUnknownSend(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	// A learns no outcome: no import, no settle.
	r.a.faults.setBlind("drop-reply", federation.SendPath)
	got, err := r.send("k1", "one", "queue")
	wantSending(t, got, err)
	held := r.a.faults.heldSend(t)
	r.a.faults.set("refuse")
	got, err = r.replyOnB(t, held.MessageID, "rk")
	if err != nil || got.Thread != held.Thread {
		t.Fatalf("reply: %+v %v", got, err)
	}
	if again, err := r.b.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sb", To: r.ha, Text: "reply rk", ReplyTo: held.MessageID,
		Key: "rk", Delivery: "queue"}); err != nil || !again.Deduplicated || again.MessageID != got.MessageID {
		t.Fatalf("the same key again: %+v %v", again, err)
	}
	got, err = r.send("k1", "one", "queue")
	wantSending(t, got, err)
	r.a.faults.set("")
	eventually(t, "the drain to settle k1", func() bool {
		again, err := r.send("k1", "one", "queue")
		return err == nil && again.Deduplicated && again.Status != task.ForwardSending
	})
}

// A reply to a message whose send is still in flight on A is taken too.
func TestFederationReplyToSendInFlight(t *testing.T) {
	pairParallel(t)
	r := newMsgRun(t)
	r.a.faults.setOn("hold-after", federation.SendPath)
	held := r.a.faults.held
	done := make(chan error, 1)
	go func() {
		_, err := r.send("k1", "one", "queue")
		done <- err
	}()
	<-held
	sent := r.a.faults.heldSend(t)
	got, err := r.replyOnB(t, sent.MessageID, "rk")
	if err != nil || got.Thread != sent.Thread {
		t.Fatalf("reply: %+v %v", got, err)
	}
	r.a.faults.release()
	// The held send ends unknown, or committed when B's state of the
	// message was imported first.
	if err := <-done; err != nil && service.CodeOf(err) != service.Unavailable {
		t.Fatalf("the held send: %v", err)
	}
}

// A burst of 80 sends, about 260 frames on A's player socket, is more than
// the relay's player budget: the relay never closes the socket, and B gets
// every send once.
func TestFederationSendBurst(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	dials := relayOf(t).accepts.Load()
	const n = 80
	seen := map[string]bool{}
	take := func() {
		var ids []string
		for _, m := range r.b.messageNotices("claude:sb") {
			ids = append(ids, m.ID)
			for _, p := range m.Message.Parts {
				if seen[p.Text] {
					t.Fatalf("b got %q twice", p.Text)
				}
				seen[p.Text] = true
			}
		}
		if len(ids) > 0 {
			if _, err := r.b.agent().Ack(ctx, service.AckRequest{Originator: "claude:sb", IDs: ids}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range n {
		if _, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: fmt.Sprintf("burst %d", i), Delivery: "queue"}); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		if i%50 == 49 {
			take() // B's session reads them, so its queue never fills.
		}
	}
	take()
	if len(seen) != n {
		t.Fatalf("b got %d of %d sends", len(seen), n)
	}
	if got := relayOf(t).accepts.Load(); got != dials {
		t.Fatalf("%d new connections to the relay during the burst", got-dials)
	}
}

// The daemon's log keeps why a send ended unknown and why a channel ended.
func TestFederationLogsUnknownCause(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	ended := "federation: the channel to machine b ended: "
	r.a.faults.setBlind("drop-reply", federation.SendPath)
	got, err := r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "lost reply", Delivery: "queue"})
	wantSending(t, got, err)
	if strings.Contains(got.Note, "fault transport") {
		t.Fatalf("send: %+v", got)
	}
	r.a.faults.set("")
	// Typed fields only: the error's text stays out.
	if log := r.a.log.String(); !strings.Contains(log, "to machine b: outcome unknown: other class=*errors.errorString") || strings.Contains(log, "fault transport") {
		t.Fatalf("a's log:\n%s", log)
	}
	if log := r.a.log.String(); strings.Contains(log, ended) {
		t.Fatalf("an end that a did not see:\n%s", log)
	}
	dropRelay(t)
	eventually(t, "the channel's end in a's log", func() bool { return strings.Contains(r.a.log.String(), ended) })
}

// A 500 whose message reflects the sent text logs no text.
func TestFederationLogKeepsNoBody(t *testing.T) {
	pairParallel(t)
	for _, mode := range []string{"safe500", "reflect500"} {
		t.Run(mode, func(t *testing.T) {
			r := newMsgRun(t)
			const canary = "SYNTHETIC_BODY_CANARY"
			r.a.faults.setBlind(mode, federation.SendPath)
			got, err := r.send("canary-key", canary, "queue")
			wantSending(t, got, err)
			if strings.Contains(got.Note, canary) {
				t.Fatal("the agent's text holds the body")
			}
			log := r.a.log.String()
			if !strings.Contains(log, "outcome unknown: status code=500 class=unavailable") || strings.Contains(log, canary) {
				t.Fatalf("a's log:\n%s", log)
			}
		})
	}
}

func TestFederationLogUnknownOnce(t *testing.T) {
	pairParallel(t)
	for _, mode := range []string{"drop-reply", "stale-receipt"} {
		t.Run(mode, func(t *testing.T) {
			r := newFedRun(t)
			r.a.faults.setOn(mode, federation.DelegatePath)
			_, err := r.a.agent().Delegate(context.Background(), r.request("once-key", "a brief"))
			wantCode(t, err, service.Unavailable, "may have reached machine b")
			if n := strings.Count(r.a.log.String(), "outcome unknown: "); n != 1 {
				t.Fatalf("%d unknown lines:\n%s", n, r.a.log.String())
			}
			if mode == "stale-receipt" && !strings.Contains(r.a.log.String(), "outcome unknown: answer not accepted") {
				t.Fatalf("a's log:\n%s", r.a.log.String())
			}
			var in struct{ Key string }
			if err := json.Unmarshal(r.a.faults.body(), &in); err != nil {
				t.Fatal(err)
			}
			r.a.faults.setOn("refuse", federation.SettlePath(in.Key))
			for range 3 {
				if _, err := r.a.svc.Load().SettleForwards(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if n := strings.Count(r.a.log.String(), "outcome unknown: "); n != 1 {
				t.Fatalf("settles added lines: %d\n%s", n, r.a.log.String())
			}
		})
	}
}

// After a restart, the settle that finds the forward still unknown logs a
// count, not the stored reason. (A delegate: the start settles it; a
// send's drain logs nothing of it.)
func TestFederationRestartLogKeepsNoBody(t *testing.T) {
	pairParallel(t)
	for _, mode := range []string{"safe500", "reflect500"} {
		t.Run(mode, func(t *testing.T) {
			r := newFedRun(t)
			const canary = "SYNTHETIC_RESTART_BODY_CANARY"
			r.a.faults.setOn(mode, federation.DelegatePath)
			_, err := r.a.agent().Delegate(context.Background(), r.request("restart-canary", canary))
			wantCode(t, err, service.Unavailable, "may have reached machine b")
			r.a.halt()
			var in struct{ Key string }
			if err := json.Unmarshal(r.a.faults.body(), &in); err != nil {
				t.Fatal(err)
			}
			store, err := task.Open(filepath.Join(r.a.dir, "tasks.db"))
			if err != nil {
				t.Fatal(err)
			}
			f, err := store.ForwardByID(context.Background(), in.Key)
			store.Close()
			if err != nil || f.State != task.ForwardUnknown || f.Reason != "outcome unknown: status code=500 class=unavailable" {
				t.Fatalf("forward: %+v %v", f, err)
			}
			r.a.faults.set("refuse") // the settle cannot reach B: the reason stays
			r.a.start()
			eventually(t, "the settle's line", func() bool { return strings.Contains(r.a.log.String(), "cuejack settle: ") })
			if log := r.a.log.String(); strings.Contains(log, canary) || !strings.Contains(log, "cuejack settle: 1 forwards stay unknown") {
				t.Fatalf("a's log:\n%s", log)
			}
		})
	}
}

// When B's notice commits a send's forward before its held reply fails,
// the send succeeds and no unknown line is logged.
func TestFederationNoticeBeforeSendErrorLogsNothing(t *testing.T) {
	pairParallel(t)
	r := newMsgRun(t)
	ctx := context.Background()
	r.a.faults.setOn("hold-after", federation.SendPath)
	held := r.a.faults.held
	var once sync.Once
	defer once.Do(r.a.faults.release)
	done := make(chan error, 1)
	go func() { _, err := r.send("known-first", "a message", "queue"); done <- err }()
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("the reply was not held")
	}
	var in federation.Send
	if err := json.Unmarshal(r.a.faults.body(), &in); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range r.b.messageNotices("claude:sb") {
		ids = append(ids, n.ID)
	}
	if len(ids) == 0 {
		t.Fatal("b has no message")
	}
	if _, err := r.b.agent().Ack(ctx, service.AckRequest{Originator: "claude:sb", IDs: ids}); err != nil {
		t.Fatal(err)
	}
	store, err := task.Open(filepath.Join(r.a.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	eventually(t, "the notice committed the forward", func() bool {
		f, err := store.ForwardByID(ctx, in.Key)
		return err == nil && f.State == task.ForwardCommitted
	})
	once.Do(r.a.faults.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("send: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the send did not end")
	}
	if f, err := store.ForwardByID(ctx, in.Key); err != nil || f.State != task.ForwardCommitted {
		t.Fatalf("forward: %+v %v", f, err)
	}
	if n := strings.Count(r.a.log.String(), "outcome unknown:"); n != 0 {
		t.Fatalf("%d unknown lines", n)
	}
}
