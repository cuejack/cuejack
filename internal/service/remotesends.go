package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// Peer messages across machines: the sending machine (A) commits and sends
// (here and outbox.go); the other machine (B) commits it from the link through
// the one receipt gate as a peer message to its session.

// remoteNote is the receipt's note of a steer or interrupt to another
// machine's session: that machine decides the mode.
func remoteNote(machine string) string {
	return "Machine " + machine + " binds it to its running turn, else queues it."
}

// sendRemote sends a peer message to session r of another machine: the copy and
// its forward commit together (refused as a local send is where the sender can
// know it: replyTo), and the call makes one try (push).
func (s *Service) sendRemote(ctx context.Context, sender task.Agent, req task.SendIn, r remoteSession) (SendReceipt, error) {
	m, err := s.mayRead(ctx, r, "")
	if err != nil {
		return SendReceipt{}, err
	}
	// The call's scope, kept by reference with the forward: the drain resolves
	// it again when the message goes.
	o, err := s.callerOrigin(ctx, Agent, sender.Originator)
	if err != nil {
		return SendReceipt{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait)
	defer cancel()
	held := req.Delivery != task.DeliveryInterrupt
	var client *federation.Client
	var h federation.Health
	if !held {
		if client, h, err = s.link(ctx, m); err != nil {
			return SendReceipt{}, unreachable(m)
		}
		if h.Restored {
			return SendReceipt{}, fail(Unavailable, "Machine "+m.Name+"'s ledger was restored. It takes no requests until its owner releases it. Nothing was sent.")
		}
	}
	req.Recipient = r.view.Handle
	req.Remote = &task.RemoteParty{Dir: task.RemoteTo, Machine: m.Name, Handle: r.view.Handle, Name: clipBytes(r.name.Name, 512)}
	if req.Delivery != task.DeliveryQueue {
		req.Unresolved, req.Note = true, remoteNote(m.Name)
	}
	digest := digestOf(struct {
		Machine, To, Text, ReplyTo, Delivery string
		Files                                []task.FileKey `json:",omitempty"`
	}{m.MachineID, req.To, req.Body, req.ReplyTo, req.Delivery, task.Keys(req.Files)})
	if !held {
		// An interrupt's files go first: it is sent now or not at all (a
		// repeat was found before this, as sent).
		if err := s.pushWithin(ctx, client, h, fileRefs(req.Files)); err != nil {
			return SendReceipt{}, pushNote(m.Name, err)
		}
	}
	msg, f, existed, err := s.store.SendRemote(ctx, req, m.PairingID, sender.Originator, digest, held, recorded(o))
	switch {
	case errors.Is(err, task.ErrQuarantine):
		return SendReceipt{}, sendsNothing
	case errors.Is(err, task.ErrNotActive):
		return SendReceipt{}, fail(Unavailable, "Machine "+m.Name+" is not paired now. Nothing was sent.")
	case errors.Is(err, task.ErrHeldFull):
		return SendReceipt{}, heldFull(m)
	case errors.Is(err, task.ErrLineWaits):
		return SendReceipt{}, lineWaits(m)
	case err != nil:
		return SendReceipt{}, sendError(err, task.Agent{Handle: r.view.Handle, Name: r.name})
	case existed:
		return s.sentAgain(ctx, msg, f)
	}
	var refusal *federation.StatusError
	if held {
		f, refusal, err = s.callTry(ctx, f)
	} else {
		var rc federation.Receipt
		rc, err = client.Send(ctx, h.RuntimeID, f.Epoch, federation.Send{Key: f.ID, MessageID: msg.ID, Thread: msg.Thread, To: r.handle,
			ReplyTo: msg.ReplyTo, Text: req.Body, Delivery: req.Delivery, From: sender.Handle, FromName: clipBytes(sender.Name.Name, 512),
			Files: fileRefs(req.Files)})
		// The outcome is recorded whatever ended the send.
		out, done := outcomeContext(ctx)
		defer done()
		refusal, err = s.recordOutcome(out, m, f, rc, err, false)
	}
	// Forwards that queued behind this one meanwhile, or this one, go now
	// or when the machine is back.
	s.wakeOutbox(m.PairingID)
	if err != nil {
		return SendReceipt{}, err
	}
	return s.sendOutcome(context.WithoutCancel(ctx), f.ID, false, refusal)
}

func heldFull(m task.Machine) error {
	return fail(Unavailable, fmt.Sprintf("Machine %s is away and %d messages wait for it. Nothing was sent.", m.Name, task.HeldMax))
}

func lineWaits(m task.Machine) error {
	return fail(Unavailable, "Messages to machine "+m.Name+" wait to be sent, so an interrupt cannot go now. Nothing was sent.")
}

// sentAgain answers a repeat of a send to another machine's session: its
// forward as it is now.
func (s *Service) sentAgain(ctx context.Context, m task.PeerMessage, f task.Forward) (SendReceipt, error) {
	if f.ID == "" {
		var err error
		if f, err = s.store.MessageForward(ctx, m.ID); err != nil {
			return SendReceipt{}, translate(err, messages{})
		}
	}
	s.wakeOutbox(f.PairingID)
	return s.sendOutcome(ctx, f.ID, true, nil)
}

// sendOutcome is what the sender of a message to another machine's
// session gets (forwardOutcome): the receipt of a committed one, as this
// machine's copy shows it now, a held or unconfirmed one's receipt with
// what Cuejack does with it, else why there is none.
func (s *Service) sendOutcome(ctx context.Context, id string, repeat bool, refusal *federation.StatusError) (SendReceipt, error) {
	f, err := s.forwardOutcome(ctx, id, callSend, refusal)
	if err != nil {
		return SendReceipt{}, err
	}
	now, err := s.store.PeerMessageByID(ctx, f.MessageID)
	if err != nil {
		return SendReceipt{}, translate(err, messages{})
	}
	out := sendReceipt(now, repeat)
	refs, _ := s.forwardFiles(ctx, f)
	if note := waitNote(s.machineName(ctx, f.PairingID), f, len(refs) > 0); note != "" {
		out.Status = f.State
		if f.State == task.ForwardUnknown {
			out.Status = task.ForwardSending
		}
		out.Note = strings.TrimSpace(note + " " + out.Note)
	}
	return out, nil
}

// waitNote is what the caller of a send or message whose forward waits is told:
// held, or sent and not confirmed; "" for a forward that has its outcome.
func waitNote(machine string, f task.Forward, files bool) string {
	switch f.State {
	case task.ForwardQueued:
		if files {
			return filesNote(machine, f)
		}
		return heldNote(machine, f)
	case task.ForwardSending, task.ForwardUnknown:
		return sendingNote(machine)
	}
	return ""
}

// sendReceipt is a message's receipt. A copy to another machine whose
// mode that machine has not decided yet says the mode asked and that
// machine's note. What was decided when the message came is recorded
// (DeliveryNote), and every repeat returns it until the message is delivered.
func sendReceipt(m task.PeerMessage, dedup bool) SendReceipt {
	mode := m.Mode
	if m.Remote == task.RemoteTo && m.Control == task.ControlResolving {
		mode = m.Delivery
	}
	why := m.DeliveryNote
	switch {
	case m.State == task.MessageDelivered:
		why = "The agent got the message. It did not acknowledge it yet."
	case m.State == task.MessageAcked:
		why = "The agent got the message and acknowledged it."
	case why == "":
		why = modeNote(m)
	}
	return SendReceipt{Delivery: mode, DeliveryNote: why, MessageID: m.ID, Thread: m.Thread, Status: m.State, To: m.To, ToName: shown(m.ToName, m.To),
		Key: m.Key, Hop: m.Hop, Deduplicated: dedup, Note: delivery.HopNote(m.Hop)}
}

// LinkSend is the send route: a peer message from a session of the paired
// machine to one of this machine's sessions. A steer or interrupt is stored
// unresolved: the resolver binds it to the turn it observes, else queues it, as
// for a local sender.
func (s *Service) LinkSend(ctx context.Context, g MachineGrant, epoch string, in federation.Send) (federation.Receipt, error) {
	switch {
	case !strings.HasPrefix(in.Key, "fwd_") || len(in.Key) > 64:
		return federation.Receipt{}, fail(InvalidArgument, "The request key must be a forward id.")
	case !remoteHandle(in.To) || !remoteHandle(in.From) || len(in.FromName) > 512 || len(in.ReplyTo) > 256:
		return federation.Receipt{}, fail(InvalidArgument, "Give to and from, one handle each, and a name of at most 512 bytes.")
	}
	if in.QueuedAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, in.QueuedAt); err != nil || len(in.QueuedAt) > 64 {
			return federation.Receipt{}, fail(InvalidArgument, "queuedAt must be a time in RFC 3339.")
		}
	}
	switch in.Delivery {
	case task.DeliveryQueue, task.DeliverySteer, task.DeliveryInterrupt:
	default:
		return federation.Receipt{}, fail(InvalidArgument, "Delivery must be queue, steer or interrupt.")
	}
	if err := checkText(in.Text); err != nil {
		return federation.Receipt{}, err
	}
	link := task.LinkOriginator(g.ID)
	return s.linkRequest(ctx, g, epoch, task.ReceiptSend, in.Key, in, func(rin *task.ReceiptIn) (string, error) {
		// What this machine decides now comes after the receipt gate: a
		// repeat of a committed send answers it whatever changed since.
		if !g.Scopes.View {
			return "", fail(PermissionDenied, "This machine did not grant view, so its sessions take no messages from yours.")
		}
		name, err := s.linkName(ctx, g)
		if err != nil {
			return "", err
		}
		fs, release, err := s.linkFiles(ctx, in.Files)
		if err != nil {
			return "", err
		}
		defer release()
		m, _, err := s.store.Send(ctx, task.SendIn{Sender: link, To: in.To, Recipient: in.To, Key: in.Key, Body: in.Text, ReplyTo: in.ReplyTo,
			Delivery: in.Delivery, Unresolved: in.Delivery != task.DeliveryQueue, Receipt: rin, Files: fs,
			Remote: &task.RemoteParty{Dir: task.RemoteFrom, Machine: name, Handle: in.From + "@" + name, Name: oneLine(clean(in.FromName, 512)),
				ID: in.MessageID, Thread: in.Thread, QueuedAt: in.QueuedAt}})
		if errors.Is(err, task.ErrInvalid) {
			return "", fail(InvalidArgument, "Give the message and thread ids the sender minted.")
		}
		if err != nil {
			return "", sendError(err, task.Agent{Handle: in.To})
		}
		return m.ID, nil
	})
}

// linkName is this machine's name for the machine of grant g: its
// pairing with that machine, else the grant's own name. A sender from it
// is qualified with that name, so a reply resolves to that pairing.
func (s *Service) linkName(ctx context.Context, g MachineGrant) (string, error) {
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return "", translate(err, machineMessages)
	}
	name := ""
	for _, m := range machines {
		if m.MachineID == g.MachineID && m.State != "removed" && (name == "" || m.State == "active") {
			name = m.Name
		}
	}
	if name == "" && task.MachineName.MatchString(g.Name) {
		name = g.Name
	}
	if name == "" {
		return "", fail(Unavailable, "This machine has no name for yours.")
	}
	return name, nil
}

// sentMessage is a send's receipt: the message without its text, with the
// recipient's recorded name, every field cut to federation.MaxSentField, so a
// receipt holds no payload of the request.
func sentMessage(m task.PeerMessage) *federation.Sent {
	cut := func(s string) string { return clipBytes(s, federation.MaxSentField) }
	return &federation.Sent{MessageID: cut(m.ID), Thread: cut(m.Thread), To: cut(m.To), ToName: cut(m.ToName.Name), Hop: m.Hop, State: cut(m.State),
		Delivery: cut(m.Delivery), Mode: cut(m.Mode)}
}
