package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/task"
)

var questionMessages = messages{invalid: "question id and cursor must be valid", notFound: "question not found for this originator"}

// Questions lists the caller's questions waiting for an answer, or all of
// them, a page at a time.
func (s *Service) Questions(ctx context.Context, role Role, who, cursor string, all bool) (QuestionPage, error) {
	if err := require(role, Agent, "reading questions"); err != nil {
		return QuestionPage{}, err
	}
	who, err := originator(role, who)
	if err != nil {
		return QuestionPage{}, err
	}
	after, err := decodeCursor(questionCursor, cursor)
	if err != nil {
		return QuestionPage{}, err
	}
	list, more, err := s.store.Questions(ctx, who, after, all)
	out := QuestionPage{Questions: make([]Question, 0, len(list))}
	for _, q := range list {
		out.Questions = append(out.Questions, wireQuestion(q, role, false))
	}
	if more {
		out.NextCursor = encodeCursor(questionCursor, list[len(list)-1].Sequence)
	}
	return out, translate(err, questionMessages)
}

// Question reads one question with its form, field by field, and the
// executor's request verbatim.
func (s *Service) Question(ctx context.Context, role Role, who, id string) (Question, error) {
	if err := require(role, Agent, "reading a question"); err != nil {
		return Question{}, err
	}
	who, err := originator(role, who)
	if err != nil {
		return Question{}, err
	}
	out, err := s.store.Question(ctx, who, id)
	return withAnswered(wireQuestion(out, role, true), out, role), translate(err, questionMessages)
}

// Answer records an answer: content that fits the question's form (accept;
// a URL question's accept has none), a decline, or an escalation to the
// owner. The owner role alone makes an answer the owner's. Only the owner
// accepts a URL question. Secret values are split off the content: views
// show them as redact.Mark, and the ledger keeps them only until the
// host holds the answer.
func (s *Service) Answer(ctx context.Context, role Role, id string, in AnswerRequest) (Question, error) {
	m := messages{
		invalid:  "answer needs exactly one of content, decline or escalate (agents only); " + longReason,
		notFound: "question not found for this originator",
		conflict: "the question already has a different answer or escalation, or it is no longer pending",
		denied:   "the question was escalated; only the owner socket can answer it",
	}
	if err := require(role, Agent, "answering a question"); err != nil {
		return Question{}, err
	}
	in.Reason = reasonOf(in.Reason)
	owner := role == Owner
	if !owner && in.Originator == "" {
		return Question{}, fail(InvalidArgument, "originator is required for an agent's answer; human answers use the owner socket")
	}
	if owner {
		in.Originator = ""
	}
	q, err := s.store.Question(ctx, in.Originator, id)
	if errors.Is(err, task.ErrNotFound) {
		if e := s.remoteRequest(ctx, in.Originator, id); e != nil {
			return Question{}, e
		}
	}
	if err != nil {
		return Question{}, translate(err, m)
	}
	content := bytes.TrimSpace(in.Content)
	if string(content) == "null" {
		content = nil
	}
	// A device of the owner web listener answers only form questions.
	if in.DeviceID != "" && q.Mode != "form" {
		return Question{}, fail(PermissionDenied, "Answer this question on the Mac.")
	}
	if in.Inputs != nil && (len(content) > 0 || in.Decline || in.Escalate || q.Mode != "form") {
		return Question{}, fail(InvalidArgument, "inputs answer a form, without content, decline or escalate")
	}
	a := task.Answer{ID: id, Originator: in.Originator, Owner: owner, Escalate: in.Escalate, Reason: in.Reason, DeviceID: in.DeviceID}
	switch {
	case in.Escalate && (in.Decline || len(content) > 0):
		return Question{}, fail(InvalidArgument, m.invalid)
	case in.Escalate:
	case in.Decline && len(content) > 0:
		return Question{}, fail(InvalidArgument, "a decline carries no content")
	case in.Decline:
		a.Action = "decline"
	case q.Mode == "url" && len(content) > 0:
		return Question{}, fail(InvalidArgument, "a URL question's accept carries no content: open the link, then accept")
	case q.Mode == "url":
		a.Action = "accept"
	case q.Mode == "form":
		if len(content) == 0 && in.Inputs == nil {
			return Question{}, fail(InvalidArgument, "give content with one value per form field, or decline, or escalate")
		}
		f, err := questionForm(q)
		if err != nil {
			return Question{}, fail(Conflict, "the question's form cannot be read: "+err.Error())
		}
		if in.Inputs != nil {
			content, err = f.Answer(in.Inputs)
		} else {
			err = f.Validate(content)
		}
		if err != nil {
			e := &Error{Code: InvalidArgument, Message: err.Error()}
			var field *acp.FieldError
			if errors.As(err, &field) {
				e.Field = &FieldRefusal{Position: f.Position(field.Field), Name: field.Field, Problem: field.Problem}
			}
			return Question{}, e
		}
		a.Action = "accept"
		a.Content, a.Secret = redact.Fields(content, q.SecretFields)
	default:
		return Question{}, fail(Conflict, "the question was refused; it cannot be answered")
	}
	out, err := s.store.AnswerQuestion(ctx, a)
	if errors.Is(err, task.ErrConflict) && !errors.Is(err, task.ErrSessionClosed) {
		// The ledger returned an exact repeat of a recorded answer or
		// escalation before this; a refusal of a question that ended says
		// how it ended, read after the refusal.
		if now, e := s.store.Question(ctx, in.Originator, id); e == nil {
			if e := endedUnanswered(now); e != nil {
				return Question{}, e
			}
		}
	}
	if errors.Is(err, task.ErrSessionClosed) {
		return Question{}, fail(Conflict, "the executor's session is closed; the question cannot be answered")
	}
	if errors.Is(err, task.ErrOwnerOnlyURL) {
		return Question{}, fail(PermissionDenied, "only the owner can accept a URL question: the owner opens the link. Decline it, or escalate it to the owner")
	}
	return withAnswered(wireQuestion(out, role, false), out, role), translate(err, m)
}

// withAnswered adds the recorded answer in words to the owner's view.
func withAnswered(out Question, q task.Question, role Role) Question {
	if role != Owner || q.Action != "accept" || len(q.Content) == 0 {
		return out
	}
	if f, err := questionForm(q); err == nil {
		out.Answered = f.Answered(q.Content)
	}
	return out
}

// endedUnanswered is the conflict for a question that ended with no answer
// recorded; nil for any other question.
func endedUnanswered(q task.Question) error {
	if q.Action != "" {
		return nil
	}
	var how string
	switch q.State {
	case "withdrawn":
		how = "the executor withdrew it"
	case "completed":
		how = "the executor completed it"
	case "lost":
		how = "its executor's session or host ended"
	case "answered":
		if q.Outcome != "cancel" {
			return nil
		}
		how = "its turn was canceled"
	default:
		return nil
	}
	return fail(Conflict, "the question ended without an answer ("+how+"); it cannot be answered")
}

// QuestionDelivering is how a reply shows a pending question whose answer is
// recorded and not yet taken by the host: "pending" read as "not taken".
const QuestionDelivering = "delivering"

// Shown is the question's state as a reply shows it: QuestionDelivering
// for a recorded answer the host has not acknowledged, else its state.
func (q Question) Shown() string {
	if q.State == "pending" && q.Action != "" {
		return QuestionDelivering
	}
	return q.State
}

// questionForm reads the form a question's request carries.
func questionForm(q task.Question) (acp.Form, error) {
	var req struct {
		RequestedSchema json.RawMessage `json:"requestedSchema"`
	}
	if err := json.Unmarshal(q.Request, &req); err != nil {
		return acp.Form{}, err
	}
	return acp.ParseForm(req.RequestedSchema)
}

func wireQuestion(q task.Question, role Role, full bool) Question {
	taskID, attemptID := publicRequest(role, q.TaskID, q.AttemptID, q.Parent)
	out := Question{ID: q.ID, TaskID: taskID, AttemptID: attemptID, Originator: ownerOnly(role, q.Originator), Mode: q.Mode, Message: q.Message,
		URL: q.URL, RequestBytes: q.RequestBytes, State: q.State, Refusal: q.Refusal, OutsideTurn: q.OutsideTurn, Escalated: q.Escalated,
		EscalationReason: q.EscalationReason, Action: q.Action, Content: body(q.Content), AnsweredBy: q.AnsweredBy, DeviceID: ownerOnly(role, q.DeviceID), Reason: q.Reason, Relayed: q.Relayed,
		Outcome: q.Outcome, OutcomeBy: q.OutcomeBy, WaitedMillis: q.WaitedMillis, CreatedAt: q.CreatedAt}
	if !full {
		return out
	}
	// The scope the executor gave it: Cuejack ties a question to the turn that
	// ran when it came, which says nothing more.
	var scope struct {
		SessionID string          `json:"sessionId"`
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(q.Request, &scope) == nil {
		switch {
		case len(scope.RequestID) > 0:
			out.Scope = "request " + string(scope.RequestID)
		case scope.SessionID != "":
			out.Scope = "session " + scope.SessionID
		}
	}
	if q.Mode != "form" {
		return out
	}
	out.Request = body(q.Request)
	f, err := questionForm(q)
	if err != nil {
		return out
	}
	required := map[string]bool{}
	for _, r := range f.Required {
		required[r] = true
	}
	for _, x := range f.Fields {
		out.Fields = append(out.Fields, QuestionField{Name: x.Name, Title: x.Title, Description: x.Description, Type: x.Type, Hint: x.Hint(),
			Required: required[x.Name], Secret: x.Secret, Choices: x.Choices})
	}
	if role == Owner {
		out.Controls, _ = f.Controls()
	}
	return out
}
