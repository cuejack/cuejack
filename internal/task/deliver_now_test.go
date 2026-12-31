package task

import (
	"fmt"
	"testing"
)

func TestEveryMessageIsDeliveredNow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sender, recipient := f.peer("sender"), f.peer("receiver")
	m, _ := f.send(SendIn{Sender: sender, Recipient: recipient, Key: "info", Body: "information"})
	ids, err := f.s.PushCandidates(f.ctx, []string{"claude:"})
	if err != nil || fmt.Sprint(ids) != "[claude:receiver]" {
		t.Fatal(ids, err)
	}
	if newest, err := f.s.NewestUnsent(f.ctx, "claude:receiver"); err != nil || newest == 0 {
		t.Fatal(newest, err)
	}
	d, err := f.s.BeginDigest(f.ctx, "claude:receiver", "claude", DigestOptions{})
	if err != nil || d == nil || len(d.Notices) != 1 || d.Notices[0].Message.ID != m.ID {
		t.Fatalf("a lone message goes at once: %+v %v", d, err)
	}
	tk := f.finished("result", func(d *Delegate) { d.Originator = "claude:receiver" })
	second, _ := f.send(SendIn{Sender: sender, Recipient: recipient, Key: "later", Body: "later"})
	next, err := f.s.BeginDigest(f.ctx, "claude:receiver", "claude", DigestOptions{})
	if err != nil || next == nil || len(next.Notices) != 2 || next.Notices[0].TaskID != tk.ID || next.Notices[1].Message.ID != second.ID {
		t.Fatalf("sequence order, no class: %+v %v", next, err)
	}
}

func TestNotificationClaimDuringUnknownDigest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sender, recipient := f.peer("sender"), f.peer("receiver")
	f.send(SendIn{Sender: sender, Recipient: recipient, Key: "info", Body: "information"})
	tk := f.finished("result", func(d *Delegate) { d.Originator = "claude:receiver" })
	d, err := f.s.BeginDigest(f.ctx, "claude:receiver", "claude", DigestOptions{})
	if err != nil || d == nil || len(d.Notices) != 2 {
		t.Fatal(d, err)
	}
	if _, err := f.s.Claim(f.ctx, "new-holder", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	next, err := f.s.BeginDigest(f.ctx, "new-holder", "claude", DigestOptions{})
	if err != nil || next == nil || len(next.Notices) != 1 || next.Notices[0].TaskID != tk.ID {
		t.Fatal(next, err)
	}
	acked, stale, err := f.s.DeliverDigest(f.ctx, "claude:receiver", d.ID, "")
	if err != nil || acked != 1 || stale != 1 {
		t.Fatal(acked, stale, err)
	}
	pending, err := f.s.Notices(f.ctx, "new-holder", nil)
	if err != nil || len(pending) != 1 {
		t.Fatal("stale receipt acked new route", pending, err)
	}
}

func TestNotificationNewestBeyondPage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for i := 0; i < 101; i++ {
		f.finished(fmt.Sprint(i), func(d *Delegate) { d.Originator = "orig" })
	}
	list, err := f.s.Notices(f.ctx, "orig", nil)
	if err != nil || len(list) != 100 {
		t.Fatal(err)
	}
	newest, err := f.s.NewestUnsent(f.ctx, "orig")
	if err != nil || newest <= list[99].Sequence {
		t.Fatal("newest hidden after page", newest, err)
	}
}
