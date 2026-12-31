package host

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/acp"
)

// FollowUpParams hands the host a followUp message that waits for the running
// turn of the attempt it names. Text is the message as the executor reads it;
// MessageID fences it: a message is held once.
type FollowUpParams struct {
	Control
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
}

// FollowUpView says whether the host holds the followUp for that turn
// (Held, Shown once a refused report showed it) or not, and why.
type FollowUpView struct {
	MessageID string `json:"messageId"`
	AttemptID string `json:"attemptId"`
	Held      bool   `json:"held"`
	Shown     bool   `json:"shown,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// followUp holds a followUp for the attempt's running turn: journaled before
// the answer, so a report after it finds it. A turn that reported, ended, is
// being stopped or is not this session's last holds nothing and journals
// nothing; the message stays the daemon's.
func (h *Host) followUp(p FollowUpParams) (any, *acp.RPCError) {
	if !identPattern.MatchString(p.TaskID) || !identPattern.MatchString(p.AttemptID) || !identPattern.MatchString(p.MessageID) ||
		strings.TrimSpace(p.Text) == "" || len(p.Text) > MaxFollowUpText {
		return nil, rpcErr(acp.CodeInvalidParams, "followUp needs taskId, attemptId, messageId and text (at most 1 MiB)")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.Incarnation != h.spec.Incarnation {
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	view := FollowUpView{MessageID: p.MessageID, AttemptID: p.AttemptID}
	if f := h.st.FollowUp(p.MessageID); f != nil {
		if f.TaskID != p.TaskID || f.AttemptID != p.AttemptID {
			return nil, rpcErr(CodeConflict, "message %s is held for another attempt", p.MessageID)
		}
		view.Held, view.Shown = true, f.Shown
		return view, nil
	}
	t := h.st.ByAttempt(p.AttemptID)
	switch {
	case h.st.Closed || h.stopping:
		view.Reason = "the session is closed"
	case t == nil || t.TaskID != p.TaskID:
		view.Reason = "the attempt did not run in this session"
	case t.ReportSeq != 0:
		view.Reason = "the turn reported first"
	case t != h.st.Last() || t.Ended || t.Verdict != "":
		view.Reason = "the turn ended first"
	case t.CancelRequested:
		view.Reason = "the turn is being stopped"
	}
	if view.Reason != "" {
		return view, nil
	}
	if err := h.flushActivityLocked(); err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	if err := h.commitLocked(RecFollowUpHeld, t.N, followUpHeld{TaskID: p.TaskID, AttemptID: p.AttemptID, MessageID: p.MessageID, Text: p.Text}); err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	view.Held = true
	return view, nil
}

// MaxFollowUpText bounds a held followUp's text: a 256 KiB message with
// its frame, so even escaped as JSON one fits a refusal far below
// acp.MaxFrame.
const MaxFollowUpText = 1 << 20

// maxRefusal bounds the JSON-encoded texts of one refusal; a single text over
// it still goes alone.
const maxRefusal = 1 << 20

// showFollowUpsLocked journals the next batch of followUps held for t's
// attempt that no refused report showed yet, and returns the refusal that
// shows them; nil when there are none, so the report is recorded. A batch
// is the oldest texts whose JSON encoding fits maxRefusal, at least one;
// the rest stay held for the next report.
func (h *Host) showFollowUpsLocked(t *Turn) *acp.RPCError {
	var ids, texts []string
	size, left := 0, 0
	for _, f := range h.st.FollowUps {
		if f.AttemptID != t.AttemptID || f.Shown {
			continue
		}
		b, _ := json.Marshal(f.Text)
		if len(ids) > 0 && (left > 0 || size+len(b) > maxRefusal) {
			left++
			continue
		}
		ids, texts, size = append(ids, f.MessageID), append(texts, f.Text), size+len(b)
	}
	if len(ids) == 0 {
		return nil
	}
	if err := h.commitLocked(RecFollowUpShown, t.N, followUpShown{TaskID: t.TaskID, AttemptID: t.AttemptID, MessageIDs: ids}); err != nil {
		return rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	head := "Not recorded: a message waits for this task. Read it, handle it, then call task_done again."
	if len(ids) > 1 {
		head = fmt.Sprintf("Not recorded: %d messages wait for this task. Read them, handle them, then call task_done again.", len(ids))
	}
	if left > 0 {
		head += fmt.Sprintf(" %d more wait: the next call shows them.", left)
	}
	return rpcErr(CodeFollowUp, "%s\n\n%s", head, strings.Join(texts, "\n\n"))
}
