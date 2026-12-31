package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// The delegating machine's controls of the tasks another machine runs for
// its originators (A).

// remoteRef is the caller's reference of task id when id is no local
// task: ok is false when there is none.
func (s *Service) remoteRef(ctx context.Context, who, id string) (_ task.RemoteTask, ok bool, _ error) {
	if who == "" {
		return task.RemoteTask{}, false, nil
	}
	if _, err := s.store.Get(ctx, id); !errors.Is(err, task.ErrNotFound) {
		return task.RemoteTask{}, false, nil
	}
	refs, err := s.store.RemoteTasks(ctx, who, id)
	switch {
	case err != nil:
		return task.RemoteTask{}, true, translate(err, taskMessages)
	case len(refs) == 0:
		return task.RemoteTask{}, false, nil
	case len(refs) > 1:
		var names []string
		for _, r := range refs {
			names = append(names, s.machineName(ctx, r.PairingID))
		}
		return task.RemoteTask{}, true, fail(InvalidArgument, "Task "+id+" is on machines "+strings.Join(names, ", ")+".")
	}
	return refs[0], true, nil
}

// controlAnswer is what a receipt answered besides the task, kept on its
// forward so that a repeat returns it: a control's message (without its
// text) and whether the task's context is closed, a delegate's note.
type controlAnswer struct {
	Message *Message `json:"message,omitempty"`
	Closed  bool     `json:"closed,omitempty"`
	// Note is a delegate's note of an effect not done.
	Note string `json:"note,omitempty"`
}

// receiptAnswer is what a control's receipt answered besides the task:
// the message without its text, which the caller sent and the task
// shows.
func receiptAnswer(r federation.Receipt) controlAnswer {
	a := controlAnswer{Closed: r.Closed, Note: r.Note}
	var m Message
	if len(r.Message) > 0 && json.Unmarshal(r.Message, &m) == nil {
		m.Text = ""
		a.Message = &m
	}
	return a
}

// control sends a control of a referenced task to its machine and returns
// its forward. Its answer is forwardOutcome's, read after all I/O: the
// committed forward and what its receipt answered, else why there is
// none. repeat reports a forward found, not sent now.
func (s *Service) control(ctx context.Context, who, key, call string, r task.RemoteTask, req federation.Control) (_ controlAnswer, _ task.Forward, _ task.Machine, repeat bool, _ error) {
	f, m, repeat, refusal, err := s.sendControl(ctx, who, key, r, req)
	if err != nil {
		return controlAnswer{}, f, m, repeat, err
	}
	if f, err = s.forwardOutcome(ctx, f.ID, call, refusal); err != nil {
		return controlAnswer{}, f, m, repeat, err
	}
	var a controlAnswer
	if f.Answer != "" {
		if err := json.Unmarshal([]byte(f.Answer), &a); err != nil {
			return a, f, m, repeat, translate(err, messages{})
		}
	}
	return a, f, m, repeat, nil
}

// sendControl finds a control's forward, or commits and sends a new one,
// and records its outcome; refusal is a 4xx the send got.
func (s *Service) sendControl(ctx context.Context, who, key string, r task.RemoteTask, req federation.Control) (_ task.Forward, _ task.Machine, repeat bool, refusal *federation.StatusError, _ error) {
	m, err := s.store.MachineByRef(ctx, r.PairingID)
	if err != nil {
		return task.Forward{}, m, false, nil, translate(err, machineMessages)
	}
	var d TaskDetail
	if err := json.Unmarshal(r.Detail, &d); err != nil {
		return task.Forward{}, m, false, nil, translate(err, messages{})
	}
	req.TaskID = r.TaskID
	digest := digestOf(struct {
		Machine string
		Request federation.Control
	}{m.MachineID, req})
	// The chain's scope now, resolved here at send time and not digested:
	// that machine applies it to this request (contextOrigin there).
	var scope task.Origin
	if who != "" {
		o, err := s.callerOrigin(ctx, Agent, who)
		if err != nil {
			return task.Forward{}, m, false, nil, err
		}
		scope = recorded(o)
		if o.Risky != "" {
			req.Origin = &federation.Origin{Risky: o.Risky, AllMacs: o.AllMacs, Revision: o.Revision}
		}
	}
	f, err := s.store.FindForward(ctx, who, key, digest, KeylessWindow)
	switch {
	case err == nil && outboxKind(f.Kind):
		// A message's drain sends or settles it.
		s.wakeOutbox(f.PairingID)
		return f, m, true, nil, nil
	case err == nil:
		if f.State == task.ForwardUnknown {
			f = s.settle(ctx, f)
		}
		return f, m, true, nil, nil
	case errors.Is(err, task.ErrConflict):
		return f, m, false, nil, fail(Conflict, "The key was used for another request. Give the same arguments to read it, or use a new key.")
	case !errors.Is(err, task.ErrNotFound):
		return f, m, false, nil, translate(err, messages{})
	}
	switch {
	case m.State != "active":
		return f, m, false, nil, fail(Unavailable, "Machine "+m.Name+" is "+m.State+", not paired. Nothing was sent.")
	case r.Epoch != m.AcceptedEpoch:
		return f, m, false, nil, frozen(r, m)
	}
	if id, err := s.store.Identity(ctx); err != nil || id.Restored() {
		if err != nil {
			return f, m, false, nil, translate(err, messages{})
		}
		return f, m, false, nil, sendsNothing
	}
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait)
	defer cancel()
	// A message but an interrupt is held: committed first, then one try;
	// its request waits with it.
	held := req.Kind == federation.ControlMessage && req.WhenBusy != task.Interrupt
	var client *federation.Client
	var h federation.Health
	in := task.ForwardIn{PairingID: m.PairingID, Originator: who, Key: key, Kind: req.Kind, Digest: digest, TaskID: r.TaskID, Epoch: r.Epoch, Scope: scope}
	if held {
		raw, err := json.Marshal(req)
		if err != nil {
			return f, m, false, nil, translate(err, messages{})
		}
		in.Request = string(raw)
	} else {
		if client, h, err = s.link(ctx, m); err != nil {
			return f, m, false, nil, unreachable(m)
		}
		switch {
		case h.Restored:
			return f, m, false, nil, fail(Unavailable, "Machine "+m.Name+"'s ledger was restored. It takes no requests until its owner releases it. Nothing was sent.")
		case h.Epoch != r.Epoch:
			return f, m, false, nil, frozen(r, m)
		}
		// An interrupt's files go first: it is sent now or not at all.
		if err := s.pushWithin(ctx, client, h, req.Files); err != nil {
			return f, m, false, nil, pushNote(m.Name, err)
		}
	}
	f, existed, err := s.store.CreateControl(ctx, in, KeylessWindow)
	switch {
	case errors.Is(err, task.ErrQuarantine):
		return f, m, false, nil, sendsNothing
	case errors.Is(err, task.ErrEpoch):
		return f, m, false, nil, frozen(r, m)
	case errors.Is(err, task.ErrHeldFull):
		return f, m, false, nil, heldFull(m)
	case errors.Is(err, task.ErrLineWaits):
		return f, m, false, nil, lineWaits(m)
	case err != nil:
		return f, m, false, nil, translate(err, messages{conflict: "Machine " + m.Name + " is not paired now. Nothing was sent."})
	case existed:
		return f, m, true, nil, nil
	}
	if held {
		f, refusal, err = s.callTry(ctx, f)
		return f, m, false, refusal, err
	}
	req.Key, req.AttemptID, req.Generation = f.ID, d.AttemptID, d.Generation
	rc, err := client.Control(ctx, h.RuntimeID, f.Epoch, req)
	// The outcome is recorded whatever ended the send.
	ctx, done := outcomeContext(ctx)
	defer done()
	refusal, err = s.recordOutcome(ctx, m, f, rc, err, false)
	if req.Kind == federation.ControlMessage {
		// An unknown interrupt blocks its line until the drain settles it.
		s.wakeOutbox(m.PairingID)
	}
	return f, m, false, refusal, err
}

func frozen(r task.RemoteTask, m task.Machine) error {
	return fail(Conflict, "Task "+r.TaskID+" is of an earlier history of machine "+m.Name+". Its owner can check it there. Nothing was sent.")
}

// remoteNow is a referenced task as the ledger has it now, as a task
// line.
func (s *Service) remoteNow(ctx context.Context, who string, r task.RemoteTask, m task.Machine) Task {
	if refs, err := s.store.RemoteTasks(ctx, who, r.TaskID); err == nil {
		for _, x := range refs {
			if x.MachineID == r.MachineID {
				r = x
			}
		}
	}
	return remoteDetail(r, m.Name, nil).Task
}

// messageRemote is message to a referenced task.
// The wire carries the ledger's mode (messageModes), as stored forwards
// and their digests do.
func (s *Service) messageRemote(ctx context.Context, in MessageRequest, whenBusy string, r task.RemoteTask) (Message, error) {
	// Held until its forward commits; then the forward's request keeps them
	// (task's LiveFiles) until it goes.
	fs, release, err := s.filesIn(in.Files)
	if err != nil {
		return Message{}, err
	}
	defer release()
	a, f, m, repeat, err := s.control(ctx, in.Originator, in.Key, callMessage, r, federation.Control{Kind: federation.ControlMessage, Text: in.Text,
		WhenBusy: whenBusy, Files: fileRefs(fs)})
	if err != nil {
		return Message{}, err
	}
	out := Message{TaskID: r.TaskID}
	if a.Message != nil {
		out = *a.Message
	}
	out.Key = in.Key
	if out.Key == "" {
		out.Key = f.ID
	}
	out.Deduplicated = repeat && in.Key == ""
	if note := waitNote(m.Name, f, len(fs) > 0); note != "" {
		// Held, or sent and not confirmed.
		out.State, out.DeliveryNote = f.State, note
		if f.State == task.ForwardUnknown {
			out.State = task.ForwardSending
		}
	}
	return out, nil
}

// cancelRemote is cancel of a referenced task; with close, the context
// on that machine closes when the task is its last and none is open.
func (s *Service) cancelRemote(ctx context.Context, who string, in CancelRequest, r task.RemoteTask) (Task, error) {
	a, _, m, _, err := s.control(ctx, who, "", callCancel, r, federation.Control{Kind: federation.ControlCancel, Reason: in.Reason, Close: in.Close})
	if err != nil {
		return Task{}, err
	}
	out := s.remoteNow(ctx, who, r, m)
	if in.Close {
		out.Closing = remoteClosing(r, m, a)
	}
	return out, nil
}

// remoteClosing is the close of a referenced task's context on its
// machine.
func remoteClosing(r task.RemoteTask, m task.Machine, a controlAnswer) *ContextClose {
	c := &ContextClose{Context: Context{ID: r.ContextID, Closed: a.Closed}}
	if !a.Closed {
		c.Error = fail(Conflict, "Machine "+m.Name+" kept the context open: a task in it is open, or this task is not its last.").(*Error)
	}
	return c
}

// acceptRemote is accept of a referenced task.
func (s *Service) acceptRemote(ctx context.Context, who string, close bool, r task.RemoteTask) (Acceptance, *ContextClose) {
	out := Acceptance{TaskID: r.TaskID, ContextID: r.ContextID, Machine: s.machineName(ctx, r.PairingID)}
	a, _, m, _, err := s.control(ctx, who, "", callAccept, r, federation.Control{Kind: federation.ControlAccept, Close: close})
	if err != nil {
		out.Error = asError(err)
		return out, nil
	}
	out.Outcome = Accepted
	if !close {
		return out, nil
	}
	return out, remoteClosing(r, m, a)
}

func asError(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return translate(err, messages{}).(*Error)
}

// remoteRequest refuses respond on a permission request or a question of
// a task another machine runs for the caller: nil when the id is no
// such request.
func (s *Service) remoteRequest(ctx context.Context, who, id string) error {
	if who == "" {
		return nil
	}
	pairing, err := s.store.RemoteRequest(ctx, who, id)
	if err != nil {
		return nil
	}
	name := s.machineName(ctx, pairing)
	return fail(PermissionDenied, "This request is from a task on machine "+name+". Answer it on machine "+name+".")
}
