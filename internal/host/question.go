package host

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/redact"
)

// Link methods for questions (elicitations).
const (
	MethodQuestion = "_cuejack/question/get"
	MethodAnswer   = "_cuejack/question/answer"
)

// ByAdapter: the adapter withdrew the question ($/cancel_request).
const ByAdapter = "adapter"

// AnswerParams answers a held question. The control names the task and
// attempt of the question's turn (any for a question that came before the
// session's first turn). Action is accept (with Content), decline, or
// cancel (the task was canceled).
type AnswerParams struct {
	Control
	QuestionID string          `json:"questionId"`
	Action     string          `json:"action"`
	Content    json.RawMessage `json:"content,omitempty"`
}

type QuestionParams struct {
	QuestionID string `json:"questionId"`
}

// QuestionView is one question (`_cuejack/question/get`): the request
// verbatim while pending, the answer with secret values replaced.
type QuestionView struct {
	QuestionID   string          `json:"questionId"`
	Turn         int             `json:"turn"`
	Mode         string          `json:"mode"`
	Message      string          `json:"message"`
	State        string          `json:"state"`
	Action       string          `json:"action,omitempty"`
	Content      json.RawMessage `json:"content,omitempty"`
	By           string          `json:"by,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	Request      json.RawMessage `json:"request,omitempty"`
	RequestBytes int             `json:"requestBytes"`
}

// QuestionSummary is a pending question as hello lists it.
type QuestionSummary struct {
	QuestionID   string `json:"questionId"`
	Turn         int    `json:"turn"`
	Mode         string `json:"mode"`
	Summary      string `json:"summary"`
	RequestBytes int    `json:"requestBytes"`
}

// refusal says why a question is outside the ACP elicitation rules or the
// size bound; "" accepts it. secret lists a form's secret fields.
func refusal(q acp.ElicitationRequest) (reason string, secret []string) {
	switch {
	case q.Invalid != "":
		return "the params do not decode: " + q.Invalid, nil
	case len(q.Raw) > maxRequestBytes:
		return fmt.Sprintf("the request has %d bytes; the bound is %d", len(q.Raw), maxRequestBytes), nil
	case q.Mode == acp.ModeForm:
		f, err := acp.ParseForm(q.RequestedSchema)
		if err != nil {
			return err.Error(), nil
		}
		return "", f.Secret()
	case q.Mode == acp.ModeURL:
		u, err := url.Parse(q.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return "a URL question needs an http or https url", nil
		}
		if q.ElicitationID == "" {
			return "a URL question needs an elicitationId", nil
		}
		return "", nil
	}
	return fmt.Sprintf("mode %q is not form or url", q.Mode), nil
}

// questionLocked holds a question with its request verbatim. It belongs to
// the turn that runs when it comes, else the session's last turn: nothing
// on the wire says more (its sessionId or requestId is kept in the
// request). It is answered later by the link (an answer, or the cancel of
// its task) or a cancel of its running turn; the end of a turn never
// answers it. A question outside the ACP rules is recorded and refused
// with invalid params, never held. A question that comes while its turn is
// cancelling is answered cancel at once, as an approval is.
func (h *Host) questionLocked(p *adapterProc, req acp.ElicitationRequest) (func(), error) {
	if err := h.flushActivityLocked(); err != nil {
		return nil, err
	}
	t := h.st.Last()
	turn := 0
	if t != nil {
		turn = t.N
	}
	inTurn := t != nil && !t.Ended && p == h.running
	id := fmt.Sprintf("que_%d", len(h.st.QuestionOrder)+1)
	if reason, _ := refusal(req); reason != "" {
		if err := h.commitLocked(RecQuestionRefused, turn, questionRefused{QuestionID: id, RPCID: req.ID, Mode: clip(req.Mode, 64),
			Message: clip(req.Message, 1024), Bytes: len(req.Raw), Reason: reason}); err != nil {
			return nil, err
		}
		rpcID := req.ID
		return func() {
			_ = p.client.RefuseQuestion(rpcID, acp.CodeInvalidParams, "Cuejack refused the question: "+reason)
		}, nil
	}
	_, secret := refusal(req)
	if err := h.commitLocked(RecQuestionRequested, turn, questionRequested{QuestionID: id, RPCID: req.ID, Mode: req.Mode, Message: req.Message,
		ToolCallID: req.ToolCallID, URL: req.URL, ElicitationID: req.ElicitationID, Secret: secret, OutsideTurn: !inTurn, Request: req.Raw}); err != nil {
		return nil, err
	}
	if inTurn && t.CancelRequested {
		return h.answerLocked(p, h.st.Questions[id], acp.ElicitationResponse{Action: acp.ActionCancel}, "cancel")
	}
	return nil, nil
}

// answerLocked makes an answer durable, with secret values replaced and
// the digest of the whole answer (redact.Digest), and returns the write
// that sends it whole; the caller runs it after unlocking.
func (h *Host) answerLocked(p *adapterProc, q *Question, r acp.ElicitationResponse, by string) (func(), error) {
	kept, _ := redact.Fields(r.Content, q.Secret)
	if err := h.commitLocked(RecQuestionAnswered, q.Turn, questionAnswered{QuestionID: q.ID, Action: r.Action, Content: kept, By: by,
		Digest: redact.Digest(r.Content)}); err != nil {
		return nil, err
	}
	rpcID := q.RPCID
	return func() {
		if p != nil {
			// A failed write means the adapter is gone; its exit is handled there.
			_ = p.client.AnswerQuestion(rpcID, r)
		}
	}, nil
}

// questionWithdrawnLocked ends a pending question the adapter withdrew
// ($/cancel_request), answering it with the error JSON-RPC asks for, which
// the Claude SDK waits for. ok is false when no question has the id.
func (h *Host) questionWithdrawnLocked(p *adapterProc, rpcID []byte) (after func(), ok bool, err error) {
	for _, q := range h.st.PendingQuestions(0) {
		if bytes.Equal(bytes.TrimSpace(q.RPCID), bytes.TrimSpace(rpcID)) {
			if err := h.commitLocked(RecQuestionWithdrawn, q.Turn, questionRef{QuestionID: q.ID, By: ByAdapter,
				Reason: "the executor's adapter withdrew the question before an answer", AfterMillis: waited(q.At)}); err != nil {
				return nil, true, err
			}
			id := q.RPCID
			return func() { _ = p.client.RefuseQuestion(id, acp.CodeRequestCancelled, "request cancelled") }, true, nil
		}
	}
	return nil, false, nil
}

// completedLocked records elicitation/complete for a URL question; an
// unknown id is ignored, as ACP says.
func (h *Host) completedLocked(elicitationID string) error {
	for i := len(h.st.QuestionOrder) - 1; i >= 0; i-- {
		q := h.st.Questions[h.st.QuestionOrder[i]]
		if q.Mode == acp.ModeURL && q.ElicitationID == elicitationID && (q.State == "pending" || q.State == "answered") {
			return h.commitLocked(RecQuestionCompleted, q.Turn, questionRef{QuestionID: q.ID})
		}
	}
	return nil
}

// loseQuestionsLocked marks pending questions lost (of one turn, 0: all):
// they died with their adapter connection and are never answered.
func (h *Host) loseQuestionsLocked(turn int, reason string) error {
	for _, q := range h.st.PendingQuestions(turn) {
		if err := h.commitLocked(RecQuestionLost, q.Turn, questionRef{QuestionID: q.ID, Reason: reason}); err != nil {
			return err
		}
	}
	return nil
}

func waited(at string) int64 {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return 0
	}
	return time.Since(t).Milliseconds()
}

// answer relays an agent's or the owner's answer. The question must belong
// to the turn the control names (a question from before the first turn
// belongs to none); a repeat of the recorded answer returns it.
func (h *Host) answer(p AnswerParams) (any, *acp.RPCError) {
	if p.Action != acp.ActionAccept && p.Action != acp.ActionDecline && p.Action != acp.ActionCancel {
		return nil, rpcErr(acp.CodeInvalidParams, "action must be accept, decline or cancel")
	}
	if p.Action != acp.ActionAccept && len(bytes.TrimSpace(p.Content)) > 0 && string(bytes.TrimSpace(p.Content)) != "null" {
		return nil, rpcErr(acp.CodeInvalidParams, "a decline or cancel carries no content")
	}
	by := "link"
	if p.Action == acp.ActionCancel {
		by = "cancel" // the cancel of the question's task
	}
	h.mu.Lock()
	if p.Incarnation != h.spec.Incarnation {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	if h.st.Closed {
		h.mu.Unlock()
		return nil, rpcErr(CodeClosed, "session is closed")
	}
	q := h.st.Questions[p.QuestionID]
	if q == nil {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "no question %q in this session", p.QuestionID)
	}
	if t := h.st.Turn(q.Turn); t != nil && (t.TaskID != p.TaskID || t.AttemptID != p.AttemptID) {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "question %q does not belong to task %q attempt %q", p.QuestionID, p.TaskID, p.AttemptID)
	}
	if q.Mode == acp.ModeURL && p.Action == acp.ActionAccept && len(bytes.TrimSpace(p.Content)) > 0 && string(bytes.TrimSpace(p.Content)) != "null" {
		h.mu.Unlock()
		return nil, rpcErr(acp.CodeInvalidParams, "a URL question's accept carries no content")
	}
	r := acp.ElicitationResponse{Action: p.Action}
	if p.Action == acp.ActionAccept && q.Mode == acp.ModeForm {
		r.Content = p.Content
	}
	if q.State != "pending" {
		defer h.mu.Unlock()
		// A repeat is the same action and the same whole answer, secret
		// values included (the digest), by the same kind of caller.
		if q.State == "answered" && q.By == by && q.Action == r.Action && redact.Same(q.Digest, r.Content) {
			return h.questionView(q), nil // a repeated answer returns the original
		}
		return nil, rpcErr(CodeConflict, "question %s is %s", q.ID, q.State)
	}
	send, err := h.answerLocked(h.ad, q, r, by)
	view := h.questionView(q)
	h.mu.Unlock()
	if err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	go send() // durable already; a stuck adapter must not hold the answerer
	return view, nil
}

// questionView carries the request verbatim while the question is pending.
func (h *Host) questionView(q *Question) QuestionView {
	v := QuestionView{QuestionID: q.ID, Turn: q.Turn, Mode: q.Mode, Message: q.Message, State: q.State, Action: q.Action, Content: q.Content,
		By: q.By, Reason: q.Reason, RequestBytes: len(q.Request)}
	if q.State == "pending" {
		v.Request = q.Request
	}
	return v
}
