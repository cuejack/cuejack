package task

import (
	"errors"
	"strings"
	"testing"
)

// linkPeerTask is a peer task from session h'@mini through grant to
// handle to, keyed key.
func linkPeerTask(grant, epoch, key, to string) Delegate {
	return Delegate{Originator: LinkOriginator(grant), Key: key, To: to, Assignee: to, Brief: "review " + key,
		From: "claude-cli-a1@mini", FromName: "lead", Receipt: &ReceiptIn{Grant: grant, Key: key, Digest: strings.Repeat("d", 64), Epoch: epoch}}
}

func TestLinkPeerTaskFraming(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	b := f.peer("sb")
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/w"}, View: true})
	tk, _, err := f.s.Delegate(f.ctx, linkPeerTask(grant, epoch, "fwd_1", b))
	if err != nil || tk.Originator != LinkOriginator(grant) || tk.Assignee != b {
		t.Fatalf("delegate: %+v %v", tk, err)
	}
	n, err := f.s.Notices(f.ctx, "claude:sb", nil)
	if err != nil || len(n) != 1 || n[0].Kind != NoticeAssigned || n[0].From != "claude-cli-a1@mini" || n[0].FromName.Name != "lead" || n[0].Machine != "mini" {
		t.Fatalf("assigned: %+v %v", n, err)
	}
	// Only a link's peer task names its delegating session.
	local := Delegate{Originator: "claude:o", Key: "k1", To: b, Assignee: b, Brief: "x", From: "claude-cli-a1@mini"}
	if _, _, err := f.s.Delegate(f.ctx, local); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a local task with from: %v", err)
	}
	bare := linkPeerTask(grant, epoch, "fwd_2", b)
	bare.From = "claude-cli-a1"
	if _, _, err := f.s.Delegate(f.ctx, bare); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unqualified from: %v", err)
	}
	// The steer: the peer's attempt delivered in its running turn.
	if err := f.s.Ack(f.ctx, "claude:sb", []NoticeRef{{ID: n[0].ID, TurnID: "turn-1"}}); err != nil {
		t.Fatal(err)
	}
	cur, err := f.s.Get(f.ctx, tk.ID)
	if err != nil || cur.State != Working {
		t.Fatalf("delivered: %+v %v", cur, err)
	}
	m, _, err := f.s.Message(f.ctx, MessageIn{Originator: LinkOriginator(grant), TaskID: tk.ID, Key: "fwd_3", Text: "more", WhenBusy: Steer,
		Peer: &PeerDelivery{Mode: DeliverySteer, TurnID: "turn-1", AttemptID: cur.AttemptID}})
	if err != nil || m.Delivery != DeliverySteer || m.AttemptID != cur.AttemptID {
		t.Fatalf("steer: %+v %v", m, err)
	}
	pm, err := f.s.Notices(f.ctx, "claude:sb", nil)
	if err != nil || len(pm) != 1 || pm[0].Message == nil {
		t.Fatalf("the steer's notice: %+v %v", pm, err)
	}
	if got := pm[0].Message; got.From != "claude-cli-a1@mini" || got.FromName.Name != "lead" || got.Remote != RemoteFrom || got.Machine != "mini" ||
		got.Mode != DeliverySteer || got.TurnID != "turn-1" || !strings.HasPrefix(got.Body, "Message for task "+tk.ID) {
		t.Fatalf("steer message: %+v", got)
	}
}
