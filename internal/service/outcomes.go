package service

import (
	"context"
	"fmt"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// The calls whose forwards forwardOutcome answers.
const (
	callSend     = "send"
	callDelegate = "delegate"
	callPeer     = "peer"
	callMessage  = "message"
	callCancel   = "cancel"
	callAccept   = "accept"
)

// forwardOutcome is the one outcome boundary of a forward, for every call kind.
// It reads the forward as the ledger has it now, after all of the call's I/O
// and settles, so what changed it meanwhile (a settle, a link's 401 that ended
// the pairing, the end itself) is what the caller is told. refusal, when the
// call itself got the 4xx, keeps its code and text.
func (s *Service) forwardOutcome(ctx context.Context, id, call string, refusal *federation.StatusError) (task.Forward, error) {
	f, err := s.store.ForwardByID(ctx, id)
	if err != nil {
		return f, translate(err, messages{})
	}
	name := s.machineName(ctx, f.PairingID)
	tool, subject := call, "Forward "+f.ID
	switch call {
	case callSend:
		subject = "Message " + f.MessageID
	case callMessage:
		tool = callSend
	case callPeer:
		tool, subject = callDelegate, "The task"
	}
	// An unknown forward of an earlier history of that machine never settles:
	// its line is the current history's.
	frozen := false
	if m, err := s.store.MachineByRef(ctx, f.PairingID); err == nil && f.State == task.ForwardUnknown && !f.Ended {
		frozen = f.Epoch != m.AcceptedEpoch
	}
	outbox := call == callSend || call == callMessage
	waits := f.State == task.ForwardQueued || f.State == task.ForwardSending || (f.State == task.ForwardUnknown && !f.Ended && !frozen)
	switch {
	case f.State == task.ForwardCommitted, waits && outbox:
		return f, nil
	case frozen && outbox:
		return f, fail(Unavailable, fmt.Sprintf("%s may have reached machine %s. Its ledger history changed, so Cuejack cannot confirm it. "+
			"Its owner can check that machine.", subject, name))
	}
	switch f.State {
	case task.ForwardRefused:
		if refusal != nil {
			code := Code(refusal.Code)
			if _, ok := statusCodes[code]; !ok {
				code = Conflict
			}
			what := map[string]string{callSend: "the message", callPeer: "the task"}[call]
			if what == "" {
				what = "the request"
			}
			text := "Machine " + name + " refused " + what + ": " + refusal.Message
			if call == callMessage || call == callCancel || call == callAccept {
				text += " Read the task with task, then decide again."
			}
			return f, fail(code, text)
		}
		switch call {
		case callSend:
			return f, fail(Conflict, fmt.Sprintf("Machine %s refused message %s: %s Nothing was delivered. To send it, use a new key.", name, f.MessageID, f.Reason))
		case callDelegate, callPeer:
			return f, fail(Conflict, fmt.Sprintf("Forward %s was not committed on machine %s: %s Nothing runs. Delegate again with a new key.", f.ID, name, f.Reason))
		}
		return f, fail(Conflict, fmt.Sprintf("Forward %s was not applied on machine %s: %s Nothing changed there.", f.ID, name, f.Reason))
	case task.ForwardSending:
		return f, fail(Unavailable, fmt.Sprintf("%s to machine %s is still being sent. Call %s again with the same arguments.", subject, name, tool))
	}
	if f.Ended {
		// Nothing settles it now; no call again helps.
		return f, fail(Unavailable, fmt.Sprintf("%s may have reached machine %s. %s", subject, name, f.Reason))
	}
	switch call {
	case callPeer:
		return f, fail(Unavailable, "The task may have reached machine "+name+". Call delegate again with the same arguments.")
	case callDelegate:
		return f, fail(Unavailable, fmt.Sprintf("The request may have reached machine %s. Forward %s settles when %s answers. "+
			"Do not delegate it again with a new key: call delegate again with the same arguments to read the outcome.", name, f.ID, name))
	}
	return f, fail(Unavailable, fmt.Sprintf("The request may have reached machine %s. Forward %s settles when %s answers. "+
		"Do not send it again with a new key: call %s again with the same arguments to read the outcome.", name, f.ID, name, tool))
}
