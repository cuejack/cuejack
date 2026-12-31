package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// linkSend is a message from session h'@mini through grant to handle to,
// keyed key, with the ids it minted.
func linkSend(grant, epoch, key, to, id, thread, replyTo, digest string) SendIn {
	return SendIn{Sender: LinkOriginator(grant), To: to, Recipient: to, Key: key, Body: "hi " + key, ReplyTo: replyTo, Delivery: DeliverySteer,
		Unresolved: true, Receipt: &ReceiptIn{Grant: grant, Key: key, Digest: digest, Epoch: epoch},
		Remote: &RemoteParty{Dir: RemoteFrom, Machine: "mini", Handle: "claude-cli-a1@mini", Name: "lead", ID: id, Thread: thread}}
}

func hexID(prefix string, c byte) string { return prefix + strings.Repeat(string(c), 32) }

func numID(prefix string, n int) string { return fmt.Sprintf("%s%032x", prefix, n) }

func TestLinkSendGate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	b := f.peer("sb")
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/w"}, View: true})
	in := linkSend(grant, epoch, "fwd_1", b, hexID("msg_", '1'), hexID("thr_", '1'), "", strings.Repeat("d", 64))
	m, dedup, err := f.s.Send(f.ctx, in)
	if err != nil || dedup || m.ID != hexID("msg_", '1') || m.Thread != hexID("thr_", '1') || m.From != "claude-cli-a1@mini" || m.FromName.Name != "lead" ||
		m.Remote != RemoteFrom || m.Machine != "mini" || m.Control != ControlResolving || m.Delivery != DeliverySteer || m.Hop != 1 {
		t.Fatalf("send: %+v %v %v", m, dedup, err)
	}
	again, dedup, err := f.s.Send(f.ctx, in)
	if err != nil || !dedup || again.ID != m.ID {
		t.Fatalf("repeat: %+v %v %v", again, dedup, err)
	}
	if f.hops(m.Thread) != 1 {
		t.Fatal("a repeat counted a hop")
	}
	changed := in
	changed.Receipt = &ReceiptIn{Grant: grant, Key: "fwd_1", Digest: strings.Repeat("e", 64), Epoch: epoch}
	if _, _, err := f.s.Send(f.ctx, changed); !errors.Is(err, ErrKeyUsed) {
		t.Fatalf("changed digest: %v", err)
	}
	if _, err := f.s.Settle(f.ctx, grant, "fwd_2", epoch); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.Send(f.ctx, linkSend(grant, epoch, "fwd_2", b, hexID("msg_", '2'), hexID("thr_", '2'), "", strings.Repeat("d", 64))); !errors.Is(err, ErrSettled) {
		t.Fatalf("settled: %v", err)
	}
	other := linkSend(grant, "hep_"+strings.Repeat("0", 32), "fwd_3", b, hexID("msg_", '3'), hexID("thr_", '3'), "", strings.Repeat("d", 64))
	if _, _, err := f.s.Send(f.ctx, other); !errors.Is(err, ErrEpoch) {
		t.Fatalf("another epoch: %v", err)
	}
	r, _, err := f.s.ReceiptOf(f.ctx, grant, "fwd_1")
	if err != nil || r.Kind != ReceiptSend || r.MessageID != m.ID || r.TaskID != "" {
		t.Fatalf("receipt: %+v %v", r, err)
	}
	if n, _ := f.s.Notices(f.ctx, "claude:sb", nil); len(n) != 1 || n[0].Message.ID != m.ID || n[0].Machine != "mini" {
		t.Fatalf("the recipient's notice: %+v", n)
	}
}

func TestLinkSendIDs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.peer("sa"), f.peer("sb")
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/w"}, View: true})
	d := strings.Repeat("d", 64)
	local, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "l1", Body: "local"})
	first, _, err := f.s.Send(f.ctx, linkSend(grant, epoch, "fwd_1", b, hexID("msg_", '1'), hexID("thr_", '1'), "", d))
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]SendIn{
		"a held message id":             linkSend(grant, epoch, "fwd_2", b, local.ID, hexID("thr_", '2'), "", d),
		"a held thread":                 linkSend(grant, epoch, "fwd_3", b, hexID("msg_", '3'), local.Thread, "", d),
		"a replyTo of another thread":   linkSend(grant, epoch, "fwd_4", b, hexID("msg_", '4'), hexID("thr_", '4'), first.ID, d),
		"a replyTo the sender saw not":  linkSend(grant, epoch, "fwd_5", b, hexID("msg_", '5'), local.Thread, local.ID, d),
		"an executor or unknown handle": linkSend(grant, epoch, "fwd_6", "nobody", hexID("msg_", '6'), hexID("thr_", '6'), "", d),
	} {
		_, _, err := f.s.Send(f.ctx, in)
		switch name {
		case "a replyTo the sender saw not":
			if !errors.Is(err, ErrUnknownReply) {
				t.Fatalf("%s: %v", name, err)
			}
		case "an executor or unknown handle":
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("%s: %v", name, err)
			}
		default:
			if !errors.Is(err, ErrIDUsed) {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
	// A reply in the thread of the sender's own message joins it.
	reply, _, err := f.s.Send(f.ctx, linkSend(grant, epoch, "fwd_7", b, hexID("msg_", '7'), first.Thread, first.ID, d))
	if err != nil || reply.Thread != first.Thread || reply.ReplyTo != first.ID || reply.Hop != 2 {
		t.Fatalf("reply: %+v %v", reply, err)
	}
	// A parent this machine never held continues its sender's thread
	// here (an external reference); a later message of that thread with
	// another such parent joins it; a thread held for a local
	// conversation is refused.
	ext, _, err := f.s.Send(f.ctx, linkSend(grant, epoch, "fwd_9", b, hexID("msg_", '9'), hexID("thr_", '9'), hexID("msg_", 'a'), d))
	if err != nil || ext.ReplyTo != hexID("msg_", 'a') || ext.Thread != hexID("thr_", '9') || ext.Hop != 1 {
		t.Fatalf("external parent: %+v %v", ext, err)
	}
	more, _, err := f.s.Send(f.ctx, linkSend(grant, epoch, "fwd_10", b, hexID("msg_", 'b'), ext.Thread, hexID("msg_", 'c'), d))
	if err != nil || more.Thread != ext.Thread || more.Hop != 2 {
		t.Fatalf("the same thread again: %+v %v", more, err)
	}
	if _, _, err := f.s.Send(f.ctx, linkSend(grant, epoch, "fwd_11", b, hexID("msg_", 'd'), local.Thread, hexID("msg_", 'e'), d)); !errors.Is(err, ErrIDUsed) {
		t.Fatalf("a forged thread: %v", err)
	}
	if _, _, err := f.s.Send(f.ctx, linkSend(grant, epoch, "fwd_12", b, hexID("msg_", 'f'), hexID("thr_", 'f'), "msg_short", d)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a malformed parent: %v", err)
	}
	if _, _, err := f.s.Send(f.ctx, SendIn{Sender: LinkOriginator(grant), To: b, Recipient: b, Key: "fwd_8", Body: "x",
		Remote:  &RemoteParty{Dir: RemoteFrom, Machine: "mini", Handle: "h@mini", ID: "msg_bad", Thread: hexID("thr_", '8')},
		Receipt: &ReceiptIn{Grant: grant, Key: "fwd_8", Digest: d, Epoch: epoch}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a malformed id: %v", err)
	}
}

func TestLinkMessageStateItems(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	b := f.peer("sb")
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/w"}, View: true})
	m, _, err := f.s.Send(f.ctx, linkSend(grant, epoch, "fwd_1", b, hexID("msg_", '1'), hexID("thr_", '1'), "", strings.Repeat("d", 64)))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.s.ResolveSend(f.ctx, m.ID, DeliveryInterrupt, "turn1", ""); err != nil || ok {
		t.Fatalf("a mode other than the one asked: %v %v", ok, err)
	}
	if ok, err := f.s.ResolveSend(f.ctx, m.ID, DeliverySteer, "turn1", ""); err != nil || !ok {
		t.Fatalf("resolve: %v %v", ok, err)
	}
	got, _ := f.s.Notices(f.ctx, "claude:sb", nil)
	if _, err := f.s.Notices(f.ctx, "claude:sb", Refs([]string{got[0].ID})); err != nil {
		t.Fatal(err)
	}
	page, err := f.s.LinkExports(f.ctx, grant, epoch, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var states []MessageState
	for _, e := range page.Exports {
		var st MessageState
		if e.Kind != NoticeState || e.MessageID != m.ID || e.TaskID != "" || json.Unmarshal([]byte(e.Detail), &st) != nil {
			t.Fatalf("export: %+v", e)
		}
		states = append(states, st)
	}
	want := []MessageState{{State: MessageQueued, Mode: DeliverySteer}, {State: MessageAcked, Mode: DeliverySteer}}
	if len(states) != len(want) || states[0] != want[0] || states[1] != want[1] {
		t.Fatalf("states: %+v", states)
	}
}

// remoteCopy commits a copy of a message from session sa to h@b through
// the import fixture's pairing.
func (i *importFixture) remoteCopy(sender, key, delivery, replyTo string) (PeerMessage, Forward) {
	i.t.Helper()
	m, f, existed, err := i.s.SendRemote(i.ctx, i.copyIn(sender, key, delivery, replyTo), "pai_one1", "claude:sa", strings.Repeat("d", 64), true, Origin{})
	if err != nil || existed {
		i.t.Fatalf("copy: %v %v", existed, err)
	}
	return m, sendingNow(i.t, i.s, f)
}

// sendingNow makes a queued forward sending, as a send in flight is,
// whatever waits before it.
func sendingNow(t *testing.T, s *Store, f Forward) Forward {
	t.Helper()
	if _, err := s.write(`UPDATE forwards SET state='sending' WHERE id=? AND state='queued'`, f.ID); err != nil {
		t.Fatal(err)
	}
	g, err := s.ForwardByID(context.Background(), f.ID)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (i *importFixture) copyIn(sender, key, delivery, replyTo string) SendIn {
	return SendIn{Sender: sender, To: "h@b", Recipient: "h@b", Key: key, Body: "x " + key, ReplyTo: replyTo, Delivery: delivery,
		Unresolved: delivery != DeliveryQueue, Note: "Machine b binds it to its running turn, else queues it.",
		Remote: &RemoteParty{Dir: RemoteTo, Machine: "b", Handle: "h@b", Name: "helper"}}
}

func stateItem(seq int64, id, messageID string, st MessageState) Imported {
	b, _ := json.Marshal(st)
	return Imported{Sequence: seq, NoticeID: id, Kind: NoticeState, MessageID: messageID, Detail: string(b), CreatedAt: "2026-10-14T00:00:00Z"}
}

func TestSendRemoteCopy(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	sa := i.peer("sa")
	m, f := i.remoteCopy(sa, "k1", DeliverySteer, "")
	if m.Remote != RemoteTo || m.To != "h@b" || m.ToName.Name != "helper" || m.Machine != "b" || m.Control != ControlResolving || m.Hop != 1 ||
		f.Kind != ReceiptSend || f.MessageID != m.ID || f.State != ForwardSending || f.Key != "" || f.Epoch != i.epoch {
		t.Fatalf("copy %+v forward %+v", m, f)
	}
	if list, err := i.s.UnresolvedSends(i.ctx); err != nil || len(list) != 0 {
		t.Fatalf("this machine resolves a copy: %+v %v", list, err)
	}
	if n, _ := i.s.Notices(i.ctx, "claude:sa", nil); len(n) != 0 {
		t.Fatal("a copy goes to a notice stream here")
	}
	if _, err := i.s.CommitSent(i.ctx, f.ID, i.epoch, "msg_other"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a receipt of another message: %v", err)
	}
	if _, err := i.s.CommitSent(i.ctx, f.ID, "hep_"+strings.Repeat("0", 32), m.ID); !errors.Is(err, ErrEpoch) {
		t.Fatalf("a receipt of another epoch: %v", err)
	}
	// A forward of an earlier history takes no receipt of the one A
	// accepts now.
	if _, err := i.s.write(`UPDATE forwards SET epoch=? WHERE id=?`, "hep_"+strings.Repeat("0", 32), f.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := i.s.CommitSent(i.ctx, f.ID, i.epoch, m.ID); !errors.Is(err, ErrEpoch) {
		t.Fatalf("a forward of another epoch: %v", err)
	}
	if _, err := i.s.write(`UPDATE forwards SET epoch=? WHERE id=?`, i.epoch, f.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := i.s.CommitSent(i.ctx, f.ID, i.epoch, m.ID); err != nil || got.State != ForwardCommitted {
		t.Fatalf("commit: %+v %v", got, err)
	}
	// A reply in the copy's thread, then refused: its hop is given back.
	r, rf := i.remoteCopy(sa, "k2", DeliveryQueue, m.ID)
	if r.Thread != m.Thread || r.Hop != 2 || i.hops(m.Thread) != 2 {
		t.Fatalf("reply: %+v", r)
	}
	if got, err := i.s.ForwardRefused(i.ctx, rf.ID, "no", ""); err != nil || got.State != ForwardRefused {
		t.Fatal(got, err)
	}
	if got, _ := i.s.PeerMessageByID(i.ctx, r.ID); got.State != MessageRefused || i.hops(m.Thread) != 1 {
		t.Fatalf("refused: %+v, %d hops", got, i.hops(m.Thread))
	}
	if _, err := i.s.ForwardRefused(i.ctx, rf.ID, "again", ""); err != nil || i.hops(m.Thread) != 1 {
		t.Fatal("a second refusal gave a hop back again")
	}
	keyless := i.copyIn(sa, "k3", DeliveryQueue, m.ID)
	keyless.Body, keyless.Recent = "x k2", time.Minute
	if _, err := i.s.FindSent(i.ctx, keyless); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a keyless repeat found the refused copy: %v", err)
	}
	// An open forward is found at any age by a keyless repeat.
	open, _ := i.remoteCopy(sa, "k4", DeliveryQueue, "")
	if _, err := i.s.write(`UPDATE peer_messages SET created_at='2000-01-01T00:00:00Z' WHERE id=?`, open.ID); err != nil {
		t.Fatal(err)
	}
	keyless.Key, keyless.Body, keyless.ReplyTo = "k5", "x k4", ""
	if got, err := i.s.FindSent(i.ctx, keyless); err != nil || got.ID != open.ID {
		t.Fatalf("an old open copy: %+v %v", got, err)
	}
	// Quarantine, or a pairing that is not that machine's, sends nothing.
	if _, _, _, err := i.s.SendRemote(i.ctx, i.copyIn(sa, "k6", DeliveryQueue, ""), "pai_none", "claude:sa", strings.Repeat("d", 64), false, Origin{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no pairing: %v", err)
	}
	other := i.copyIn(sa, "k6", DeliveryQueue, "")
	other.Remote.Machine = "c"
	if _, _, _, err := i.s.SendRemote(i.ctx, other, "pai_one1", "claude:sa", strings.Repeat("d", 64), false, Origin{}); !errors.Is(err, ErrNotActive) {
		t.Fatalf("another machine's name: %v", err)
	}
	if _, err := i.s.write(`UPDATE federation SET restored_at=? WHERE id=1`, now()); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := i.s.SendRemote(i.ctx, i.copyIn(sa, "k6", DeliveryQueue, ""), "pai_one1", "claude:sa", strings.Repeat("d", 64), false, Origin{}); !errors.Is(err, ErrQuarantine) {
		t.Fatalf("quarantine: %v", err)
	}
}

func TestImportMessageStates(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	sa := i.peer("sa")
	m, _ := i.remoteCopy(sa, "k1", DeliveryInterrupt, "")
	items := []Imported{
		stateItem(1, "ntc_1", m.ID, MessageState{State: MessageQueued, Mode: DeliveryInterrupt, Control: ControlPending}),
		stateItem(2, "ntc_2", m.ID, MessageState{State: MessageDelivered, Mode: DeliveryInterrupt, Control: ControlEnded}),
		stateItem(3, "ntc_3", m.ID, MessageState{State: MessageQueued, Mode: DeliveryQueue, Control: ControlStale, Note: "why"}),
		stateItem(4, "ntc_4", "msg_unknown", MessageState{State: MessageAcked, Mode: DeliveryQueue}),
		{Sequence: 5, NoticeID: "ntc_5", Kind: NoticeState, MessageID: m.ID, Detail: `{"state":"lost"}`, CreatedAt: "2026-10-14T00:00:00Z"},
	}
	if got, err := i.importing(items...); err != nil || got != 5 {
		t.Fatalf("import: %d %v", got, err)
	}
	got, _ := i.s.PeerMessageByID(i.ctx, m.ID)
	if got.State != MessageDelivered || got.Mode != DeliveryQueue || got.Control != ControlStale || got.DeliveryNote != "why" {
		t.Fatalf("copy: %+v", got)
	}
	if in, _ := i.s.Imports(i.ctx, "pai_one1", i.epoch); in.Outcomes[ImportApplied] != 3 || in.Outcomes[ImportUnmatched] != 2 {
		t.Fatalf("outcomes: %+v", in.Outcomes)
	}
	if _, err := i.importing(items[1]); err != nil {
		t.Fatalf("a duplicate: %v", err)
	}
	changed := items[1]
	changed.Detail = `{"state":"acked","mode":"queue","control":"","note":""}`
	if _, err := i.importing(changed); !errors.Is(err, ErrChangedDuplicate) {
		t.Fatalf("a changed duplicate: %v", err)
	}
	undeliverable := stateItem(6, "ntc_6", m.ID, MessageState{State: MessageUndeliverable, Mode: DeliveryQueue})
	again := stateItem(7, "ntc_7", m.ID, MessageState{State: MessageUndeliverable, Mode: DeliveryQueue})
	if _, err := i.importing(undeliverable, again); err != nil {
		t.Fatal(err)
	}
	told, _ := i.s.Notices(i.ctx, "claude:sa", nil)
	if len(told) != 1 || told[0].Kind != NoticeUndeliverable || told[0].Message.ID != m.ID || told[0].Machine != "b" || told[0].Message.To != "h@b" {
		t.Fatalf("the sender's notice: %+v", told)
	}
	// A copy sent under an earlier history is frozen: not applied.
	old, of := i.remoteCopy(sa, "k2", DeliveryQueue, "")
	if _, err := i.s.write(`UPDATE forwards SET epoch=? WHERE id=?`, "hep_"+strings.Repeat("0", 32), of.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := i.importing(stateItem(8, "ntc_8", old.ID, MessageState{State: MessageAcked, Mode: DeliveryQueue})); err != nil {
		t.Fatal(err)
	}
	if got, _ := i.s.PeerMessageByID(i.ctx, old.ID); got.State != MessageQueued {
		t.Fatalf("a copy of another history changed: %+v", got)
	}
	if in, _ := i.s.Imports(i.ctx, "pai_one1", i.epoch); in.Outcomes[ImportFrozen] != 1 {
		t.Fatalf("outcomes: %+v", in.Outcomes)
	}
	if f, _ := i.s.ForwardByID(i.ctx, of.ID); f.State != ForwardSending {
		t.Fatalf("a frozen copy's forward settled: %+v", f)
	}
}

func TestImportStateSettlesUnknownSend(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	sa := i.peer("sa")
	m, f := i.remoteCopy(sa, "k1", DeliveryQueue, "")
	if _, err := i.s.ForwardUnknown(i.ctx, f.ID, "reply lost"); err != nil {
		t.Fatal(err)
	}
	r, rf := i.remoteCopy(sa, "k2", DeliveryQueue, "")
	if _, err := i.s.ForwardRefused(i.ctx, rf.ID, "no", ""); err != nil {
		t.Fatal(err)
	}
	items := []Imported{
		stateItem(1, "ntc_1", m.ID, MessageState{State: MessageAcked, Mode: DeliveryQueue}),
		stateItem(2, "ntc_2", r.ID, MessageState{State: MessageAcked, Mode: DeliveryQueue}),
	}
	if _, err := i.importing(items...); err != nil {
		t.Fatal(err)
	}
	if got, _ := i.s.ForwardByID(i.ctx, f.ID); got.State != ForwardCommitted || got.Reason != "" {
		t.Fatalf("the unknown forward: %+v", got)
	}
	if got, _ := i.s.PeerMessageByID(i.ctx, m.ID); got.State != MessageAcked {
		t.Fatalf("the copy: %+v", got)
	}
	if got, _ := i.s.ForwardByID(i.ctx, rf.ID); got.State != ForwardRefused {
		t.Fatalf("the refused forward: %+v", got)
	}
	if got, _ := i.s.PeerMessageByID(i.ctx, r.ID); got.State != MessageRefused {
		t.Fatalf("the refused copy: %+v", got)
	}
	// The receipt that arrives late finds the forward committed.
	if got, err := i.s.CommitSent(i.ctx, f.ID, i.epoch, m.ID); err != nil || got.State != ForwardCommitted {
		t.Fatalf("a late receipt: %+v %v", got, err)
	}
}

// linkFrom pairs machine machineID with the fixture's ledger both ways:
// a grant to it (its link) and this machine's pairing to it, named name.
// It returns the grant id.
func (f *fixture) linkFrom(machineID, name, secret, pairingID string, key byte) string {
	f.t.Helper()
	t0 := time.Now()
	if _, err := f.s.CreateInvitation(f.ctx, name, TokenHash(secret), Scopes{Projects: []string{"/w"}, View: true}, t0, t0.Add(time.Minute)); err != nil {
		f.t.Fatal(err)
	}
	g, _, err := f.s.Pair(f.ctx, PairRequest{SecretHash: TokenHash(secret), PairingID: "pai_their" + secret, MachineID: machineID,
		Fingerprint: strings.Repeat(string(key), 64)}, t0)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, _, err := f.s.AddMachine(f.ctx, Machine{PairingID: pairingID, Name: name, MachineID: machineID, Address: "127.0.0.1:1", Pin: strings.Repeat("1", 64),
		Fingerprint: strings.Repeat(string(key+1), 64)}, TokenHash("code"+secret)); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.s.MachinePaired(f.ctx, pairingID, "grant_their"+secret, "hep_"+strings.Repeat("e", 32), Scopes{View: true}); err != nil {
		f.t.Fatal(err)
	}
	return g.ID
}

// copyTo commits this machine's copy of a message from sender to h@mini
// through pairingID, its forward then settled by settle (nil: left
// sending).
func (f *fixture) copyTo(sender, key, replyTo, pairingID string, settle func(Forward)) PeerMessage {
	f.t.Helper()
	m, fw, _, err := f.s.SendRemote(f.ctx, SendIn{Sender: sender, To: "h@mini", Recipient: "h@mini", Key: key, Body: "x " + key, ReplyTo: replyTo,
		Delivery: DeliveryQueue, Remote: &RemoteParty{Dir: RemoteTo, Machine: "mini", Handle: "h@mini"}}, pairingID, "claude:sb", strings.Repeat("d", 64), true, Origin{})
	if err != nil {
		f.t.Fatal(err)
	}
	fw = sendingNow(f.t, f.s, fw)
	if settle != nil {
		settle(fw)
	}
	return m
}

// fromLink is a message from h@<name> through grant to recipient, with a
// parent and thread.
func fromLink(grant, name, recipient, key, id, thread, replyTo string) SendIn {
	return SendIn{Sender: LinkOriginator(grant), To: recipient, Recipient: recipient, Key: key, Body: "hi " + key, ReplyTo: replyTo, Delivery: DeliveryQueue,
		Receipt: &ReceiptIn{Grant: grant, Key: key, Digest: strings.Repeat("d", 64), Epoch: ""},
		Remote:  &RemoteParty{Dir: RemoteFrom, Machine: name, Handle: "h@" + name, ID: id, Thread: thread}}
}

// Machine D is removed and machine C is paired under the same name; D is
// paired again under a new grant and a new name.
func TestLinkSendMachineIdentity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	b, c := f.peer("sb"), f.peer("sc")
	id, err := f.s.Identity(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	send := func(in SendIn) (PeerMessage, error) {
		in.Receipt.Epoch = id.Epoch
		m, _, err := f.s.Send(f.ctx, in)
		return m, err
	}
	machineD, machineC := "mch_"+strings.Repeat("d", 32), "mch_"+strings.Repeat("c", 32)
	gD := f.linkFrom(machineD, "mini", "sD", "pai_to_dddd", '2')
	commit := func(fw Forward) {
		if _, err := f.s.CommitSent(f.ctx, fw.ID, fw.Epoch, fw.MessageID); err != nil {
			t.Fatal(err)
		}
	}
	toD := f.copyTo(b, "c1", "", "pai_to_dddd", commit)
	fromD, err := send(fromLink(gD, "mini", b, "fwd_d0", hexID("msg_", '0'), hexID("thr_", '0'), ""))
	if err != nil {
		t.Fatal(err)
	}
	// D itself may claim its parent and continue its thread.
	if _, err := send(fromLink(gD, "mini", b, "fwd_d1", hexID("msg_", '1'), toD.Thread, toD.ID)); err != nil {
		t.Fatalf("D's own parent: %v", err)
	}
	if _, err := send(fromLink(gD, "mini", b, "fwd_d2", hexID("msg_", '2'), toD.Thread, hexID("msg_", '9'))); err != nil {
		t.Fatalf("D's own thread: %v", err)
	}
	if _, err := f.s.RemoveMachine(f.ctx, "pai_to_dddd"); err != nil {
		t.Fatal(err)
	}
	gC := f.linkFrom(machineC, "mini", "sC", "pai_to_cccc", '4')
	if _, err := send(fromLink(gC, "mini", b, "fwd_c1", hexID("msg_", '3'), toD.Thread, hexID("msg_", '8'))); !errors.Is(err, ErrIDUsed) {
		t.Fatalf("C took D's thread: %v", err)
	}
	if _, err := send(fromLink(gC, "mini", b, "fwd_c2", hexID("msg_", '4'), toD.Thread, toD.ID)); !errors.Is(err, ErrUnknownReply) {
		t.Fatalf("C claimed D's parent: %v", err)
	}
	if _, err := send(fromLink(gC, "mini", b, "fwd_c3", hexID("msg_", 'a'), fromD.Thread, fromD.ID)); !errors.Is(err, ErrUnknownReply) {
		t.Fatalf("C claimed D's message through D's link: %v", err)
	}
	if _, err := send(fromLink(gC, "mini", b, "fwd_c4", hexID("msg_", 'b'), fromD.Thread, hexID("msg_", '8'))); !errors.Is(err, ErrIDUsed) {
		t.Fatalf("C took D's incoming thread: %v", err)
	}
	// Copies to C: sent ones share their thread and are parents; a
	// refused one committed nothing there.
	for i, tc := range []struct {
		name   string
		settle func(Forward)
		shared bool
	}{
		{"refused", func(fw Forward) { f.s.ForwardRefused(f.ctx, fw.ID, "never delivered", "") }, false},
		{"unknown", func(fw Forward) { f.s.ForwardUnknown(f.ctx, fw.ID, "reply lost") }, true},
		{"sending", nil, true},
		{"committed", commit, true},
	} {
		local, _ := f.send(SendIn{Sender: c, Recipient: b, Key: "l-" + tc.name, Body: "local " + tc.name})
		cp := f.copyTo(b, "c-"+tc.name, local.ID, "pai_to_cccc", tc.settle)
		_, err := send(fromLink(gC, "mini", b, "fwd_t-"+tc.name, numID("msg_", 100+i), local.Thread, numID("msg_", 200+i)))
		if tc.shared != (err == nil) || (!tc.shared && !errors.Is(err, ErrIDUsed)) {
			t.Fatalf("%s copy, thread: %v", tc.name, err)
		}
		_, err = send(fromLink(gC, "mini", b, "fwd_p-"+tc.name, numID("msg_", 300+i), local.Thread, cp.ID))
		if tc.shared != (err == nil) || (!tc.shared && !errors.Is(err, ErrUnknownReply)) {
			t.Fatalf("%s copy, parent: %v", tc.name, err)
		}
		if tc.settle == nil {
			// The reply settles nothing: the keyed settle path does.
			if fw, _ := f.s.MessageForward(f.ctx, cp.ID); fw.State != ForwardSending {
				t.Fatalf("a reply settled the forward: %+v", fw)
			}
		}
	}
	// D paired again: a new grant, and a new name, since C has "mini".
	gD2 := f.linkFrom(machineD, "dee", "sD2", "pai_to_dee2", '6')
	for name, in := range map[string]SendIn{
		"its old message":       fromLink(gD2, "dee", b, "fwd_e1", numID("msg_", 400), fromD.Thread, fromD.ID),
		"its old thread":        fromLink(gD2, "dee", b, "fwd_e2", numID("msg_", 401), fromD.Thread, numID("msg_", 500)),
		"its old copy":          fromLink(gD2, "dee", b, "fwd_e3", numID("msg_", 402), toD.Thread, toD.ID),
		"its old copy's thread": fromLink(gD2, "dee", b, "fwd_e4", numID("msg_", 403), toD.Thread, numID("msg_", 501)),
	} {
		if _, err := send(in); err != nil {
			t.Fatalf("D again, %s: %v", name, err)
		}
	}
	// Another session of D claims none of h's messages.
	other := fromLink(gD2, "dee", b, "fwd_e5", numID("msg_", 404), fromD.Thread, fromD.ID)
	other.Remote.Handle = "h2@dee"
	if _, err := send(other); !errors.Is(err, ErrUnknownReply) {
		t.Fatalf("another session of D: %v", err)
	}
}
