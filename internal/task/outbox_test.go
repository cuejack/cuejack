package task

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestStartKeepsQueued(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	sa := i.peer("sa")
	_, held, _, err := i.s.SendRemote(i.ctx, i.copyIn(sa, "k1", DeliveryQueue, ""), "pai_one1", "claude:sa", strings.Repeat("d", 64), true, Origin{})
	if err != nil {
		t.Fatal(err)
	}
	_, f2, _, err := i.s.SendRemote(i.ctx, i.copyIn(sa, "k2", DeliveryQueue, ""), "pai_one1", "claude:sa", strings.Repeat("d", 64), true, Origin{})
	if err != nil {
		t.Fatal(err)
	}
	sending := sendingNow(t, i.s, f2)
	if err := i.s.StopSending(i.ctx); err != nil {
		t.Fatal(err)
	}
	if f, _ := i.s.ForwardByID(i.ctx, held.ID); f.State != ForwardQueued {
		t.Fatalf("queued: %+v", f)
	}
	if f, _ := i.s.ForwardByID(i.ctx, sending.ID); f.State != ForwardUnknown {
		t.Fatalf("sending: %+v", f)
	}
}

func TestRepeatFindsQueued(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	sa := i.peer("sa")
	in := i.copyIn(sa, NewKey(), DeliveryQueue, "")
	in.Recent = time.Nanosecond
	m, _, _, err := i.s.SendRemote(i.ctx, in, "pai_one1", "claude:sa", strings.Repeat("d", 64), true, Origin{})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	in.Key = NewKey()
	again, f, existed, err := i.s.SendRemote(i.ctx, in, "pai_one1", "claude:sa", strings.Repeat("d", 64), true, Origin{})
	if err != nil || !existed || again.ID != m.ID || f.State != ForwardQueued {
		t.Fatalf("repeat: %+v %+v %v %v", again, f, existed, err)
	}
	c, _, err := i.s.CreateControl(i.ctx, ForwardIn{PairingID: "pai_one1", Originator: "o", Kind: ReceiptMessage, Digest: strings.Repeat("9", 64),
		TaskID: "task_b1", Epoch: i.epoch, Request: `{"text":"more"}`}, time.Nanosecond)
	if err != nil || c.State != ForwardQueued {
		t.Fatalf("message: %+v %v", c, err)
	}
	time.Sleep(time.Millisecond)
	if g, err := i.s.FindForward(i.ctx, "o", "", strings.Repeat("9", 64), time.Nanosecond); err != nil || g.ID != c.ID {
		t.Fatalf("keyless repeat: %+v %v", g, err)
	}
}

func TestHoldExpires(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	sa := i.peer("sa")
	m, f, _, err := i.s.SendRemote(i.ctx, i.copyIn(sa, "k1", DeliveryQueue, ""), "pai_one1", "claude:sa", strings.Repeat("d", 64), true, Origin{})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := i.s.CreateControl(i.ctx, ForwardIn{PairingID: "pai_one1", Originator: "o", Kind: ReceiptMessage, Key: "km", Digest: strings.Repeat("9", 64),
		TaskID: "task_b1", Epoch: i.epoch, Request: `{"text":"more"}`}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := i.s.ExpireForwards(i.ctx, time.Now().Add(Hold-time.Minute)); err != nil || n != 0 {
		t.Fatal("before the end", n, err)
	}
	if n, err := i.s.ExpireForwards(i.ctx, time.Now().Add(Hold+time.Minute)); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if g, _ := i.s.ForwardByID(i.ctx, f.ID); g.State != ForwardRefused || g.Reason != HeldExpired("b") {
		t.Fatalf("send: %+v", g)
	}
	if g, _ := i.s.ForwardByID(i.ctx, c.ID); g.State != ForwardRefused || g.Request != "" {
		t.Fatalf("message: %+v", g)
	}
	if got, _ := i.s.PeerMessageByID(i.ctx, m.ID); got.State != MessageRefused || got.DeliveryNote != HeldExpired("b") || i.hops(m.Thread) != 0 {
		t.Fatalf("copy: %+v hops %d", got, i.hops(m.Thread))
	}
	ns, err := i.s.Notices(i.ctx, "claude:sa", nil)
	if err != nil || len(ns) != 1 || ns[0].Kind != NoticeUndeliverable || ns[0].Message.ID != m.ID {
		t.Fatalf("sender: %+v %v", ns, err)
	}
	ns, err = i.s.Notices(i.ctx, "o", nil)
	var dropped []Notice
	for _, n := range ns {
		if n.Kind == NoticeDropped {
			dropped = append(dropped, n)
		}
	}
	if err != nil || len(dropped) != 1 || !strings.Contains(dropped[0].Detail, "task task_b1 on machine b was not sent: "+HeldExpired("b")) ||
		!strings.Contains(dropped[0].Detail, "Its text: more") {
		t.Fatalf("originator: %+v %v", dropped, err)
	}
}

func TestLinkSendKeepsQueuedAt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	b := f.peer("sb")
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/w"}, View: true})
	in := linkSend(grant, epoch, "fwd_1", b, hexID("msg_", '1'), hexID("thr_", '1'), "", strings.Repeat("d", 64))
	in.Remote.QueuedAt = "2026-11-09T09:12:00.000000000Z"
	m, _, err := f.s.Send(f.ctx, in)
	if err != nil || m.QueuedAt != in.Remote.QueuedAt {
		t.Fatalf("%+v %v", m, err)
	}
	if got, _ := f.s.PeerMessageByID(context.Background(), m.ID); got.QueuedAt != in.Remote.QueuedAt {
		t.Fatalf("read: %+v", got)
	}
}
