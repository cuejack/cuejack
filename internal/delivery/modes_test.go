package delivery

import (
	"errors"
	"github.com/cuejack/cuejack/internal/harness"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// peers puts this test's push session (me) and a sender on the roster.
func (e *env) peers() (recipient, sender string) {
	e.t.Helper()
	reg := func(native string) string {
		a, err := e.store.RegisterAgent(e.ctx, task.AgentRegistration{Harness: "fake", Surface: "cli", NativeKey: native})
		if err != nil {
			e.t.Fatal(err)
		}
		return a.Handle
	}
	return reg("thread-1"), reg("thread-2")
}

func (e *env) send(sender, recipient, key, body, mode, turn string) task.PeerMessage {
	e.t.Helper()
	m, _, err := e.store.Send(e.ctx, task.SendIn{Sender: sender, To: recipient, Recipient: recipient, Key: key, Body: body,
		Delivery: mode, Mode: mode, TurnID: turn})
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *env) message(id string) task.PeerMessage {
	e.t.Helper()
	m, err := e.store.PeerMessageByID(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (p *fakePlugin) steers() []harness.Delivery {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]harness.Delivery(nil), p.steered...)
}

func (p *fakePlugin) interrupts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.interrupted...)
}

// A steer goes into its bound running turn alone and never carries the
// queue messages waiting beside it; they wait for idle. The accepted steer
// is its receipt.
func TestSteerGoesAloneIntoItsTurn(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.p.set(func(p *fakePlugin) { p.busy, p.turn = true, "t1" })
	me, from := e.peers()
	q := e.send(from, me, "q", "queued body", task.DeliveryQueue, "")
	s := e.send(from, me, "s", "steer body", task.DeliverySteer, "t1")
	e.until("the steer", func() bool { return len(e.p.steers()) == 1 })
	text := e.p.steers()[0].Text
	if !strings.Contains(text, "steer body") || strings.Contains(text, "queued body") || !strings.Contains(text, "agent "+from) ||
		!strings.Contains(text, "It came into your running turn.") {
		t.Fatal(text)
	}
	e.until("acked", func() bool { return e.message(s.ID).State == task.MessageAcked })
	time.Sleep(50 * time.Millisecond)
	if len(e.p.sends()) != 0 {
		t.Fatal("a queue message went into the running turn", e.p.sends())
	}
	e.p.set(func(p *fakePlugin) { p.busy, p.turn = false, "" })
	e.until("the queue message at idle", func() bool { return len(e.p.sends()) == 1 })
	if text := e.p.sends()[0].Text; !strings.Contains(text, "queued body") || strings.Contains(text, "steer body") {
		t.Fatal(text)
	}
	e.until("acked", func() bool { return e.message(q.ID).State == task.MessageAcked })
}

// Fallbacks: a steer whose turn already ended, an interrupt bound to a turn
// that is no longer the running one, and any mode on a session without turn
// controls are delivered as queue, at idle. A stale interrupt never reaches
// the newer turn.
func TestStaleControlsFallBackToQueue(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.p.set(func(p *fakePlugin) { p.busy, p.turn = true, "t-new" })
	me, from := e.peers()
	s := e.send(from, me, "s", "late steer", task.DeliverySteer, "t-old")
	i := e.send(from, me, "i", "late interrupt", task.DeliveryInterrupt, "t-old")
	e.until("both fall back", func() bool {
		return e.message(s.ID).Mode == task.DeliveryQueue && e.message(i.ID).Mode == task.DeliveryQueue
	})
	if m := e.message(i.ID); m.Control != task.ControlStale || len(e.p.interrupts()) != 0 || len(e.p.steers()) != 0 {
		t.Fatal(m, e.p.interrupts())
	}
	time.Sleep(50 * time.Millisecond)
	if len(e.p.sends()) != 0 {
		t.Fatal("delivered into the newer turn")
	}
	e.p.set(func(p *fakePlugin) { p.busy, p.turn = false, "" })
	e.until("one queue digest at idle", func() bool { return len(e.p.sends()) == 1 })
	if text := e.p.sends()[0].Text; !strings.Contains(text, "late steer") || !strings.Contains(text, "late interrupt") {
		t.Fatal(text)
	}

	// A session without turn controls: queue.
	f := start(t, true)
	f.p.set(func(p *fakePlugin) { p.busy, p.turn, p.noTurns = true, "t1", true })
	me, from = f.peers()
	m := f.send(from, me, "s", "no controls", task.DeliverySteer, "t1")
	f.until("falls back", func() bool { return f.message(m.ID).Mode == task.DeliveryQueue })
}

// An interrupt ends its bound turn, then the message goes alone at idle,
// saying that only the turn ended. When the interrupt's outcome is unknown,
// the next pass checks that same turn: interrupted means it ended; still in
// progress means it tries again; a turn that ended otherwise, with a newer
// one running, falls back to queue and the newer turn is never interrupted.
func TestInterruptRecoveryChecksTheSameTurn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		setup   func(p *fakePlugin)
		recover func(p *fakePlugin)
		ended   bool
	}{
		{"lands", func(p *fakePlugin) {}, func(p *fakePlugin) {}, true},
		{"unknown, still running", func(p *fakePlugin) { p.interruptErr = errors.New("connection lost") }, func(p *fakePlugin) {
			p.interruptErr = nil
		}, true},
		{"unknown, a newer turn", func(p *fakePlugin) { p.interruptErr = errors.New("connection lost") }, func(p *fakePlugin) {
			p.interruptErr = nil
			p.statuses = map[string]string{"t1": "completed"}
			p.turn = "t2"
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := start(t, true)
			e.p.set(func(p *fakePlugin) { p.busy, p.turn = true, "t1"; c.setup(p) })
			me, from := e.peers()
			q := e.send(from, me, "q", "waiting", task.DeliveryQueue, "")
			m := e.send(from, me, "i", "stop and read this", task.DeliveryInterrupt, "t1")
			if c.name != "lands" {
				// Sending holds here: the interrupt fails until recover.
				e.until("unknown outcome", func() bool { return e.message(m.ID).Control == task.ControlSending })
				e.p.set(c.recover)
			}
			if !c.ended {
				e.until("falls back", func() bool { return e.message(m.ID).Control == task.ControlStale })
				if got := e.p.interrupts(); len(got) != 0 {
					t.Fatal("a newer turn was interrupted", got)
				}
				return
			}
			e.until("the turn ended", func() bool { return e.message(m.ID).Control == task.ControlEnded })
			e.until("the message alone at idle", func() bool { return len(e.p.sends()) >= 1 })
			text := e.p.sends()[0].Text
			if !strings.Contains(text, "stop and read this") || strings.Contains(text, "waiting") ||
				!strings.Contains(text, "Only that turn ended: a command it started may still run.") {
				t.Fatal(text)
			}
			if got := e.p.interrupts(); len(got) != 1 || got[0] != "t1" {
				t.Fatal(got)
			}
			e.until("then the queue", func() bool { return len(e.p.sends()) == 2 })
			if !strings.Contains(e.p.sends()[1].Text, "waiting") {
				t.Fatal(e.p.sends()[1].Text)
			}
			e.until("acked", func() bool { return e.message(q.ID).State == task.MessageAcked })
		})
	}
}

// An interrupt whose outcome is unknown but which landed: the next pass
// checks that same turn, finds it interrupted and records the turn ended,
// never interrupting again. Sending lasts only until that next pass, so a
// test that polls for it with the dispatcher running can miss it (a 100 ms
// pause before the poll did, every time); the passes run by hand here.
func TestInterruptUnknownButLandedEndsTheTurn(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.stop()
	e.p.set(func(p *fakePlugin) {
		p.busy, p.turn = true, "t1"
		p.interruptErr, p.lands = errors.New("connection lost"), true
	})
	me, from := e.peers()
	m := e.send(from, me, "i", "stop and read this", task.DeliveryInterrupt, "t1")
	d := &dispatcher{store: e.store, opt: Options{Log: io.Discard}}
	pass := func() {
		t.Helper()
		n, err := e.store.NextControl(e.ctx, "fake:thread-1")
		if err != nil || n == nil {
			t.Fatal(n, err)
		}
		d.control(e.ctx, fakeSession{e.p}, "fake:thread-1", "fake", *n, false)
	}
	pass()
	if got := e.message(m.ID).Control; got != task.ControlSending {
		t.Fatal("after the unknown interrupt:", got)
	}
	pass()
	if got := e.message(m.ID).Control; got != task.ControlEnded {
		t.Fatal("after the recovery pass:", got)
	}
	if got := e.p.interrupts(); len(got) != 1 || got[0] != "t1" {
		t.Fatal(got)
	}
}

// An interrupt acts on the turn only when its pass moved the control from
// the state it read. When the recipient acknowledged the message (or
// anything else moved it) after the pass read it, the turn is left alone.
func TestInterruptActsOnlyAfterItsTransition(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.stop() // the test drives one pass by hand
	e.p.set(func(p *fakePlugin) { p.busy, p.turn = true, "t1" })
	me, from := e.peers()
	m := e.send(from, me, "i", "stop", task.DeliveryInterrupt, "t1")
	n, err := e.store.NextControl(e.ctx, "fake:thread-1")
	if err != nil || n == nil {
		t.Fatal(n, err)
	}
	// The recipient reads and acknowledges it before the pass acts.
	if err := e.store.Ack(e.ctx, "fake:thread-1", task.Refs([]string{n.ID})); err != nil {
		t.Fatal(err)
	}
	d := &dispatcher{store: e.store, opt: Options{Log: io.Discard}}
	if next, ok := d.control(e.ctx, fakeSession{e.p}, "fake:thread-1", "fake", *n, false); next || !ok {
		t.Fatal(next, ok)
	}
	if got := e.p.interrupts(); len(got) != 0 {
		t.Fatal("the turn was interrupted after the message was acknowledged", got)
	}
	if got := e.message(m.ID); got.Control != task.ControlPending || got.State != task.MessageAcked {
		t.Fatal(got)
	}
}
