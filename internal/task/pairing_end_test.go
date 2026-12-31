package task

import (
	"testing"
)

func TestPairingEndSettlesWaits(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	sa := i.peer("sa")
	queued, qf := i.remoteCopy(sa, "k1", DeliveryQueue, "")
	if _, err := i.s.CommitSent(i.ctx, qf.ID, i.epoch, queued.ID); err != nil {
		t.Fatal(err)
	}
	// The other machine said that its agent read it; no acknowledgement came.
	if _, err := i.importing(stateItem(1, "ntc_0", queued.ID, MessageState{State: MessageDelivered, Mode: DeliveryQueue})); err != nil {
		t.Fatal(err)
	}
	if got, err := i.s.PeerMessageByID(i.ctx, queued.ID); err != nil || got.State != MessageDelivered {
		t.Fatalf("delivered: %+v %v", got, err)
	}
	sending, sf := i.remoteCopy(sa, "k2", DeliveryQueue, "")
	acked, af := i.remoteCopy(sa, "k3", DeliveryQueue, "")
	if _, err := i.importing(stateItem(2, "ntc_1", acked.ID, MessageState{State: MessageAcked, Mode: DeliveryQueue})); err != nil {
		t.Fatal(err)
	}
	refused, rf := i.remoteCopy(sa, "k4", DeliveryQueue, "")
	if _, err := i.s.ForwardRefused(i.ctx, rf.ID, "no", ""); err != nil {
		t.Fatal(err)
	}
	unknown := i.forward("k5")
	if _, err := i.s.ForwardUnknown(i.ctx, unknown.ID, "lost reply"); err != nil {
		t.Fatal(err)
	}
	if _, err := i.s.RemoveMachine(i.ctx, "pai_one1"); err != nil {
		t.Fatal(err)
	}
	if _, err := i.s.RemoveMachine(i.ctx, "pai_one1"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{queued.ID: MessageUndeliverable, sending.ID: MessageUndeliverable, acked.ID: MessageAcked, refused.ID: MessageRefused} {
		got, err := i.s.PeerMessageByID(i.ctx, id)
		if err != nil || got.State != want || got.PairingEnded() != (want == MessageUndeliverable) {
			t.Errorf("copy %s: %+v %v, want %s", id, got, err, want)
		}
		if want == MessageUndeliverable && got.DeliveryNote != PairingEndedNote("b") {
			t.Errorf("note %q", got.DeliveryNote)
		}
	}
	reason := "The pairing with machine b ended. This forward stays unknown; its owner can check that machine."
	for id, want := range map[string]string{qf.ID: ForwardCommitted, sf.ID: ForwardSending, af.ID: ForwardCommitted, rf.ID: ForwardRefused, unknown.ID: ForwardUnknown} {
		got, err := i.s.ForwardByID(i.ctx, id)
		if err != nil || got.State != want || (want == ForwardUnknown) != (got.Reason == reason) {
			t.Errorf("forward %s: %+v %v, want %s", id, got, err, want)
		}
	}
	told, err := i.s.Notices(i.ctx, "claude:sa", nil)
	if err != nil || len(told) != 2 {
		t.Fatalf("the sender's notices: %+v %v", told, err)
	}
	for _, n := range told {
		if n.Kind != NoticeUndeliverable || (n.Message.ID != queued.ID && n.Message.ID != sending.ID) || !n.Message.PairingEnded() || n.MessageEnd() != MessageNotAcknowledged {
			t.Errorf("notice %+v", n)
		}
	}
}

// The other machine ended the pairing: it refused this machine's key.
func TestRevokedPairingSettlesWaits(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	m, _ := i.remoteCopy(i.peer("sa"), "k1", DeliveryQueue, "")
	if _, err := i.s.MachineRevoked(i.ctx, "pai_one1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := i.s.PeerMessageByID(i.ctx, m.ID); !got.PairingEnded() {
		t.Fatalf("copy %+v", got)
	}
}

// A refusal, an unknown with another reason and a restart while it was
// sending.
func TestEndedPairingFencesForwardOutcomes(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	sa := i.peer("sa")
	refused, rf := i.remoteCopy(sa, "k1", DeliveryQueue, "")
	_, uf := i.remoteCopy(sa, "k2", DeliveryQueue, "")
	_, sf := i.remoteCopy(sa, "k3", DeliveryQueue, "")
	if _, err := i.s.RemoveMachine(i.ctx, "pai_one1"); err != nil {
		t.Fatal(err)
	}
	if _, err := i.s.ForwardRefused(i.ctx, rf.ID, "no", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := i.s.ForwardUnknown(i.ctx, uf.ID, "link cut"); err != nil {
		t.Fatal(err)
	}
	if err := i.s.StopSending(i.ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{rf.ID, uf.ID, sf.ID} {
		if got, err := i.s.ForwardByID(i.ctx, id); err != nil || got.State != ForwardUnknown || got.Reason != EndedReason("b") || !got.Ended {
			t.Errorf("forward %s: %+v %v", id, got, err)
		}
	}
	if got, _ := i.s.PeerMessageByID(i.ctx, refused.ID); !got.PairingEnded() {
		t.Fatalf("a late refusal changed the copy: %+v", got)
	}
}
