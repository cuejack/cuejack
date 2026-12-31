package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/task"
)

// Code is a stable, transport-independent error class. Agents may branch on it;
// messages are for people and may be reworded.
type Code string

const (
	InvalidArgument  Code = "invalid_argument"
	NotFound         Code = "not_found"
	Conflict         Code = "conflict"
	PermissionDenied Code = "permission_denied"
	Unavailable      Code = "unavailable"
	Internal         Code = "internal"
)

// Error is the only error type the service returns.
type Error struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
	// Next is the call that works after a refusal because the task ended,
	// the agent ended or the state is unknown, from the task's own lineage.
	// Message says it in words too (delivery.Tools.Call), so a reader of
	// the text alone loses nothing; a presentation renders it in its own
	// form.
	Next *delivery.Action `json:"next,omitempty"`
	// Field is the form field that refused an answer. Message says it in
	// words too.
	Field *FieldRefusal `json:"field,omitempty"`
	// HandleRefused marks a refusal of the caller's joined handle or its
	// grant (task.HandleRefusal), for in-process callers that answer it in
	// their own terms (a channel plugin's Forbidden). Not on the wire: the
	// code and message say it there.
	HandleRefused bool `json:"-"`
	// Limit names a bound the request reached (Code Unavailable), for
	// in-process callers that answer it in their own terms (MCP Events'
	// ResourceExhausted). Not on the wire: the message says it there.
	Limit string `json:"-"`
}

// FieldRefusal is one field of a question's form and what it takes.
type FieldRefusal struct {
	Position int    `json:"position"`
	Name     string `json:"name,omitempty"` // left out when it does not fit
	Problem  string `json:"problem"`
}

// Fitted is e with a body that fits MaxErrorBody: a schema's own text can be
// longer. The words are cut; a field's position always stays.
func (e *Error) Fitted() *Error {
	if fits(e) {
		return e
	}
	out := *e
	for _, max := range valueBudgets {
		out.Message = cutTo(e.Message, max)
		if e.Field != nil {
			f := FieldRefusal{Position: e.Field.Position, Name: e.Field.Name, Problem: cutTo(e.Field.Problem, max)}
			if len(f.Name) > max {
				f.Name = ""
			}
			out.Field = &f
		}
		if fits(&out) {
			return &out
		}
	}
	out.Next = nil
	return &out
}

func cutTo(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") + "..."
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }

func fail(code Code, message string) error { return &Error{Code: code, Message: message} }

// refuse is a refusal whose message ends with the call that works next,
// in words.
func refuse(code Code, message string, next delivery.Action) error {
	return &Error{Code: code, Message: message + " " + delivery.Tools(nil).Call(next) + ".", Next: &next}
}

// CodeOf returns the code of a service error, or Internal for anything else.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return Internal
}

// messages gives one operation's actionable text for each ledger error class.
// Empty fields fall back to a generic message.
type messages struct {
	invalid, notFound, conflict, denied string
}

// ErrCancelled answers a request whose context ended: its client went away
// or the daemon stopped. A write it made may have committed before the end
// (a device enrollment that then lost its next read), so the answer says
// the outcome is unknown and never advises a plain retry.
var ErrCancelled = &Error{Code: Unavailable, Message: "The request ended before its answer: the client cancelled it or the daemon stopped. " +
	"Its outcome is unknown: a change it made can be saved. Read the state before you send it again."}

// translate maps ledger and context errors into service errors. Unknown
// errors become Internal without their text, which may name private paths or SQL.
func translate(err error, m messages) error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	pick := func(specific, generic string) string {
		if specific != "" {
			return specific
		}
		return generic
	}
	if errors.Is(err, files.ErrQuota) || errors.Is(err, files.ErrUsage) || errors.Is(err, files.ErrBusy) || errors.Is(err, files.ErrTooLarge) || errors.Is(err, files.ErrSizeDiffers) {
		return filesErr(err)
	}
	switch {
	// A joined handle's fence (WithJoined) holds whatever the operation.
	case errors.Is(err, task.ErrLeft):
		return fail(Conflict, "Your handle left, so it takes no more calls. Call join to get a new handle.")
	case errors.Is(err, task.ErrBoundElsewhere):
		return fail(Conflict, "Your handle is bound to another MCP connection now. To use it here, call join with only your handle.")
	case errors.Is(err, task.ErrNotJoined):
		return fail(InvalidArgument, "The handle did not join. Give the handle that join returned.")
	case errors.Is(err, task.ErrGrantRevoked):
		return fail(PermissionDenied, grantRevoked)
	case errors.Is(err, task.ErrOtherGrant):
		return fail(NotFound, pick(m.notFound, "Your handle does not belong to this caller. Call join to get a handle."))
	// A federation request's history, quarantine and settled key hold
	// whatever the operation.
	case errors.Is(err, task.ErrQuarantine):
		return quarantine
	case errors.Is(err, task.ErrEpoch):
		return fail(Conflict, "This machine's history changed.")
	case errors.Is(err, task.ErrSettled):
		return fail(Conflict, "The request was settled as refused. It never runs.")
	case errors.Is(err, task.ErrKeyUsed):
		return fail(Conflict, "The request key was used for another request.")
	case errors.Is(err, task.ErrSwarm):
		return fail(Conflict, "The task is a swarm. Its context takes no new task: delegate new work with referenceTaskIds instead.")
	case len(task.CausesOf(err)) > 0:
		return refused(task.CausesOf(err))
	case errors.Is(err, task.ErrInvalid):
		return fail(InvalidArgument, pick(m.invalid, "invalid request"))
	case errors.Is(err, task.ErrNotFound):
		return fail(NotFound, pick(m.notFound, "not found"))
	case errors.Is(err, task.ErrConflict):
		return fail(Conflict, pick(m.conflict, "request conflicts with current state; read it again before retrying"))
	case errors.Is(err, task.ErrBusy):
		return fail(Conflict, "the task's session is busy and delivery is reject; retry later or use delivery queue")
	case errors.Is(err, task.ErrDenied):
		return fail(PermissionDenied, pick(m.denied, "permission denied"))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return ErrCancelled
	}
	return fail(Internal, "internal service error")
}

// badTitle refuses a title task.CheckTitle refuses, with the length given,
// so the caller can shorten it in one step.
func badTitle(title string) error {
	n := utf8.RuneCountInString(title)
	return fail(InvalidArgument, fmt.Sprintf("The title has %d characters. A title is one line of at most %d characters, without control characters.",
		n, task.MaxTitle))
}
