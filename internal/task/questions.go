package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/redact"
)

// Question is an executor's question (an ACP elicitation) as the ledger
// keeps it. Content is an answer with secret values replaced; the removed
// values are only in Controls until the host holds the answer.
type Question struct {
	Sequence         int64
	ID               string
	SessionID        string
	HostID           string
	TaskID           string
	AttemptID        string
	Originator       string
	Mode             string // form or url; empty for a refused one that named neither
	Message          string
	URL              string
	Request          []byte // empty in a list
	RequestBytes     int
	SecretFields     []string
	OutsideTurn      bool
	State            string // pending, answered, withdrawn, completed, lost, refused
	Refusal          string
	Escalated        bool
	EscalationReason string
	Action           string // the answer: accept or decline
	Content          []byte
	AnsweredBy       string
	DeviceID         string // the owner web listener's device that answered
	Reason           string
	Relayed          bool
	Outcome          string // what the host did: accept, decline or cancel, or why it ended
	OutcomeBy        string // link, cancel, adapter, turn-end
	WaitedMillis     int64
	CreatedAt        string
	AnsweredAt       string
	// Secret holds the removed secret values, in Controls only.
	Secret []byte
	// Parent is the swarm parent a member's question shows on, else "".
	Parent string
}

// Answer is an answer to a pending question: Action accept (with
// Content, Secret holding the secret values Content no longer carries) or
// decline, or Escalate to the owner.
type Answer struct {
	ID         string
	Originator string // the agent's identity; empty for the owner
	Owner      bool
	Action     string
	Content    json.RawMessage
	Secret     json.RawMessage
	Escalate   bool
	Reason     string
	// DeviceID names the owner web listener's device that answers.
	DeviceID string
}

// ObservedQuestion is a question record from a host journal.
type ObservedQuestion struct {
	HostID  string
	Mode    string
	Message string
	// Summary is the notice's summary when it says more than Message.
	Summary     string
	URL         string
	Request     json.RawMessage
	Secret      []string
	OutsideTurn bool
	Refusal     string
	Action      string // answered: accept, decline or cancel
	By          string
	Reason      string
	AfterMillis int64
}

// Question observation kinds.
const (
	ObsQuestion          = "question"
	ObsQuestionRefused   = "question_refused"
	ObsQuestionAnswered  = "question_answered"
	ObsQuestionWithdrawn = "question_withdrawn"
	ObsQuestionCompleted = "question_completed"
	ObsQuestionLost      = "question_lost"
)

// NoticeQuestion: an executor asks a question, or a question ended
// without an answer (the notice's detail says how).
const NoticeQuestion = "question"

const questionColumns = `q.sequence,q.id,q.session_id,q.host_id,q.task_id,q.attempt_id,COALESCE(t.route,t.originator),q.mode,q.message,q.url,q.request,
length(CAST(q.request AS BLOB)),q.secret_fields,q.outside_turn,q.state,q.refusal,q.escalated,COALESCE(q.escalation_reason,''),COALESCE(q.action,''),
COALESCE(q.content,''),COALESCE(q.answered_by,''),COALESCE(q.device_id,''),COALESCE(q.reason,''),q.relayed,COALESCE(q.outcome,''),COALESCE(q.outcome_by,''),
COALESCE(q.waited_ms,0),q.created_at,COALESCE(q.answered_at,''),COALESCE(q.secret,''),COALESCE(sm.parent_task,'')`

// questionListColumns reads no request body and no secret.
var questionListColumns = strings.Replace(strings.Replace(questionColumns, "q.request,\n", "'',\n", 1), "COALESCE(q.secret,'')", "''", 1)

// questionViewColumns reads the request but never the secret.
var questionViewColumns = strings.Replace(questionColumns, "COALESCE(q.secret,'')", "''", 1)

func scanQuestion(row scanner) (Question, error) {
	var q Question
	var request, secretFields, content, secret string
	err := row.Scan(&q.Sequence, &q.ID, &q.SessionID, &q.HostID, &q.TaskID, &q.AttemptID, &q.Originator, &q.Mode, &q.Message, &q.URL, &request,
		&q.RequestBytes, &secretFields, &q.OutsideTurn, &q.State, &q.Refusal, &q.Escalated, &q.EscalationReason, &q.Action, &content, &q.AnsweredBy,
		&q.DeviceID, &q.Reason, &q.Relayed, &q.Outcome, &q.OutcomeBy, &q.WaitedMillis, &q.CreatedAt, &q.AnsweredAt, &secret, &q.Parent)
	if err != nil {
		return q, notFound(err)
	}
	q.Request, q.Content, q.Secret = []byte(request), []byte(content), []byte(secret)
	_ = json.Unmarshal([]byte(secretFields), &q.SecretFields)
	return q, nil
}

func questionByID(ctx context.Context, q querier, columns, id string) (Question, error) {
	return scanQuestion(q.QueryRowContext(ctx, `SELECT `+columns+` FROM `+questionFrom+` WHERE q.id=?`, id))
}

// Questions lists questions in order, at most 100 after the cursor,
// without their request bodies. An empty originator lists everyone's
// (owner). Without all, only questions still waiting for an answer.
func (s *Store) Questions(ctx context.Context, originator string, after int64, all bool) (_ []Question, more bool, _ error) {
	if after < 0 {
		return nil, false, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+questionListColumns+` FROM `+questionFrom+`
WHERE q.sequence>? AND (?='' OR COALESCE(t.route,t.originator)=?) AND (? OR (q.state='pending' AND q.action IS NULL))
ORDER BY q.sequence LIMIT ?`, after, originator, originator, all, pageSize+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []Question{}
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, q)
	}
	if more = len(out) > pageSize; more {
		out = out[:pageSize]
	}
	return out, more, rows.Err()
}

// Question reads one question with its request verbatim.
func (s *Store) Question(ctx context.Context, originator, id string) (Question, error) {
	q, err := questionByID(ctx, s.db, questionViewColumns, id)
	if err == nil && originator != "" && q.Originator != originator {
		err = ErrNotFound
	}
	return q, err
}

// WaitingQuestions returns, for each of the given tasks of the
// originator, its first question that still waits for an answer and is not
// escalated, with its creation time. A task without one is absent.
func (s *Store) WaitingQuestions(ctx context.Context, originator string, taskIDs []string) (map[string]Waiting, error) {
	out := map[string]Waiting{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	if len(taskIDs) > pageSize {
		return nil, ErrInvalid
	}
	args := []any{originator, originator}
	for _, id := range taskIDs {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,q.id,q.created_at FROM `+questionFrom+`
WHERE (?='' OR COALESCE(t.route,t.originator)=?) AND q.state='pending' AND q.action IS NULL AND q.escalated=0
AND t.id IN (?`+strings.Repeat(",?", len(taskIDs)-1)+`) ORDER BY q.sequence`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var taskID, id, at string
		if err := rows.Scan(&taskID, &id, &at); err != nil {
			return nil, err
		}
		if _, seen := out[taskID]; !seen {
			out[taskID] = Waiting{IDs: []string{id}, At: at}
		}
	}
	return out, rows.Err()
}

// ErrSessionClosed: the question's session is closing or closed, so its
// host holds no question to answer.
var ErrSessionClosed = fmt.Errorf("the question's session is closed: %w", ErrConflict)

// ErrOwnerOnlyURL: an agent accepted a URL question, which only the owner
// may do (the owner opens the link).
var ErrOwnerOnlyURL = fmt.Errorf("owner-only URL accept: %w", ErrDenied)

// AnswerQuestion records an answer to a pending question, or an
// escalation to the owner. An agent answers only its own tasks' questions,
// not after escalation, and never accepts a URL question; the owner
// answers any. Answers are immutable: an identical repeat returns the
// question, anything else conflicts. The caller has checked Content
// against the form. The daemon relays the answer to the host.
func (s *Store) AnswerQuestion(ctx context.Context, in Answer) (Question, error) {
	if !maxReason(in.Reason) || (in.Escalate == (in.Action != "")) || (in.Escalate && in.Owner) || (!in.Owner && !short(in.Originator)) ||
		(in.Action != "" && in.Action != "accept" && in.Action != "decline") {
		return Question{}, ErrInvalid
	}
	var out Question
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		q, err := questionByID(ctx, tx, questionViewColumns, in.ID)
		if err != nil {
			return err
		}
		if !in.Owner && q.Originator != in.Originator {
			return ErrNotFound
		}
		var session string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM sessions WHERE id=?`, q.SessionID).Scan(&session); err != nil {
			return notFound(err)
		}
		// Its host holds no question any more; only an exact repeat of a
		// recorded answer still returns it.
		closed := session == "closing" || session == "closed"
		if in.Escalate {
			if closed {
				return ErrSessionClosed
			}
			switch {
			case q.Escalated && SameReason(q.EscalationReason, in.Reason):
				out = q
				return nil
			case q.Escalated || q.Action != "" || q.State != "pending":
				return ErrConflict
			}
			if _, err := tx.ExecContext(ctx, `UPDATE questions SET escalated=1,escalation_reason=? WHERE id=?`, nullable(in.Reason), q.ID); err != nil {
				return err
			}
			if err := event(ctx, tx, q.TaskID, q.AttemptID, "question.escalated", q.ID); err != nil {
				return err
			}
			out, err = questionByID(ctx, tx, questionViewColumns, q.ID)
			return err
		}
		by := "agent"
		if in.Owner {
			by = "owner"
		}
		whole := redact.Restore(in.Content, in.Secret)
		if q.Action != "" {
			// A repeat is the whole answer again, secret values included,
			// told apart by its digest without keeping them.
			var digest string
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(answer_digest,'') FROM questions WHERE id=?`, q.ID).Scan(&digest); err != nil {
				return err
			}
			if q.Action == in.Action && q.AnsweredBy == by && SameReason(q.Reason, in.Reason) && redact.Same(digest, whole) {
				out = q
				return nil
			}
			return ErrConflict
		}
		if closed {
			return ErrSessionClosed
		}
		if q.Escalated && !in.Owner {
			return ErrDenied
		}
		if q.State != "pending" {
			return ErrConflict
		}
		if q.Mode == "url" && in.Action == "accept" && !in.Owner {
			return ErrOwnerOnlyURL
		}
		var content, secret any
		if len(in.Content) > 0 {
			content = string(in.Content)
		}
		if len(in.Secret) > 0 {
			secret = string(in.Secret)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE questions SET action=?,content=?,secret=?,answer_digest=?,answered_by=?,device_id=?,reason=?,answered_at=? WHERE id=?`,
			in.Action, content, secret, redact.Digest(whole), by, nullable(in.DeviceID), nullable(in.Reason), now(), q.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, q.TaskID, q.AttemptID, "question.answered", q.ID+" "+in.Action); err != nil {
			return err
		}
		if err := supersedeQuestion(ctx, tx, q.ID); err != nil {
			return err
		}
		if err := recomputeWait(ctx, tx, q.TaskID); err != nil {
			return err
		}
		out, err = questionByID(ctx, tx, questionViewColumns, q.ID)
		return err
	})
	return out, err
}

func supersedeQuestion(ctx context.Context, tx *sql.Tx, questionID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE question_id=? AND acked_at IS NULL AND superseded_at IS NULL`, now(), questionID)
	return err
}

func notifyQuestion(ctx context.Context, tx *sql.Tx, q Question, fact, detail string) error {
	id, err := identifier("ntc_")
	if err != nil {
		return err
	}
	// A member's question shows on its parent (swarm.md).
	on, attempt, err := publicNotice(ctx, tx, q.TaskID, q.AttemptID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,route_version,kind,fact,task_id,attempt_id,question_id,detail,created_at)
SELECT ?,COALESCE(route,originator),route_version,?,?,id,?,?,?,? FROM tasks WHERE id=? AND `+notMember+` ON CONFLICT(fact) DO NOTHING`,
		id, NoticeQuestion, fact, nullable(attempt), q.ID, clipText(detail, 4000), now(), on)
	return err
}

// question imports a host's question record. A held question notifies
// the task's originator and may make the task wait; a refused one notifies
// with the reason and never waits. A question that ends without an
// answer (withdrawn or lost) notifies again with how it ended, so nothing
// disappears silently. Secret values are cleared once the question leaves
// pending.
func question(ctx context.Context, tx *sql.Tx, a Attempt, kind string, o ObservedQuestion) error {
	if kind == ObsQuestion || kind == ObsQuestionRefused {
		id, err := identifier("ques_")
		if err != nil {
			return err
		}
		state, mode := "pending", o.Mode
		if kind == ObsQuestionRefused {
			state = "refused"
		}
		if mode != "form" && mode != "url" {
			mode = "" // a refused mode is named in its refusal; it never stops the import
		}
		secretFields, _ := json.Marshal(nonNil(o.Secret))
		res, err := tx.ExecContext(ctx, `INSERT INTO questions(id,session_id,host_id,task_id,attempt_id,mode,message,url,request,secret_fields,outside_turn,
state,refusal,created_at,summary) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(session_id,host_id) DO NOTHING`, id, a.SessionID, o.HostID, a.TaskID, a.ID,
			mode, o.Message, o.URL, string(rawOr(o.Request, "{}")), string(secretFields), o.OutsideTurn, state, clipText(o.Refusal, 4000), now(), nullable(clipText(o.Summary, 1000)))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if err := event(ctx, tx, a.TaskID, a.ID, "question."+map[bool]string{true: "refused", false: "requested"}[state == "refused"], id); err != nil {
			return err
		}
		q := Question{ID: id, TaskID: a.TaskID, AttemptID: a.ID}
		if state == "refused" {
			return notifyQuestion(ctx, tx, q, "question:"+id, "Cuejack refused this question: "+o.Refusal+
				". The executor got a protocol error, not an answer; send to the task if it needs one.")
		}
		var cancelled bool
		if err := tx.QueryRowContext(ctx, `SELECT cancel_requested=1 OR state='canceled' FROM tasks WHERE id=?`, a.TaskID).Scan(&cancelled); err != nil {
			return err
		}
		if cancelled {
			// It came after its task's cancel: that cancel answers it.
			return cancelQuestions(ctx, tx, a.TaskID)
		}
		detail := ""
		if o.Mode == "url" {
			detail = "It asks the owner to open a link. Decline it, or escalate it to the owner."
		}
		if err := notifyQuestion(ctx, tx, q, "question:"+id, detail); err != nil {
			return err
		}
		return recomputeWait(ctx, tx, a.TaskID)
	}
	var qid string
	err := tx.QueryRowContext(ctx, `SELECT id FROM questions WHERE session_id=? AND host_id=?`, a.SessionID, o.HostID).Scan(&qid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	q, err := questionByID(ctx, tx, questionViewColumns, qid)
	if err != nil {
		return err
	}
	state, outcome := strings.TrimPrefix(kind, "question_"), o.Reason
	if kind == ObsQuestionAnswered {
		outcome = o.Action
	}
	from := "'pending'"
	if kind == ObsQuestionCompleted {
		from = "'pending','answered'"
	}
	res, err := tx.ExecContext(ctx, `UPDATE questions SET state=?,outcome=NULLIF(?,''),outcome_by=NULLIF(?,''),waited_ms=NULLIF(?,0),secret=NULL,
relayed=CASE WHEN ? AND action IS NOT NULL THEN 1 ELSE relayed END WHERE id=? AND state IN (`+from+`)`, state, outcome, o.By, o.AfterMillis,
		kind == ObsQuestionAnswered, q.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if err := event(ctx, tx, a.TaskID, a.ID, "question."+state, strings.TrimSpace(q.ID+" "+o.By)); err != nil {
		return err
	}
	return settleQuestion(ctx, tx, q, kind, o)
}

// settleQuestion is what every end of a question shares: its notices are
// superseded, one that ended with no answer is noticed with how it ended,
// and the task's wait is recomputed.
func settleQuestion(ctx context.Context, tx *sql.Tx, q Question, kind string, o ObservedQuestion) error {
	if err := supersedeQuestion(ctx, tx, q.ID); err != nil {
		return err
	}
	told, err := sleepTold(ctx, tx, q.AttemptID)
	if err != nil {
		return err
	}
	if detail := endDetail(q, kind, o); detail != "" && !told {
		if err := notifyQuestion(ctx, tx, q, "question-end:"+q.ID, detail); err != nil {
			return err
		}
	}
	return recomputeWait(ctx, tx, q.TaskID)
}

// endDetail says how a question ended, or "" when the end needs no notice
// (the host's own answer record; a cancel the task's cancel made). For a
// recorded answer it says only what the evidence shows: relayed is the
// host's acknowledgement that it held the answer, never inferred. A loss
// or withdrawal the host reports before an answer record means the host
// never answered the question, so the answer was not delivered; at a
// session's close an unacknowledged answer may have been held with its
// acknowledgement lost.
func endDetail(q Question, kind string, o ObservedQuestion) string {
	switch {
	case kind == ObsQuestionAnswered || q.Action == "cancel":
		return ""
	case q.Action == "":
		return questionEnd(kind, o)
	case o.By == "close" && q.Relayed:
		return "The executor's session closed after its host acknowledged your answer; its delivery to the executor is not confirmed."
	case o.By == "close":
		return "The executor's session closed before its host acknowledged your answer; whether the executor got it is not known."
	case q.Relayed:
		return ""
	case kind == ObsQuestionWithdrawn:
		return fmt.Sprintf("Your answer was not delivered: the executor's adapter withdrew the question after %s, before its host took the answer.",
			millis(o.AfterMillis))
	case kind == ObsQuestionCompleted:
		return "Your answer was not delivered: the executor says the link flow finished before its host took the answer."
	}
	return "Your answer was not delivered: the question was lost with the executor's adapter before its host took the answer. " +
		"Send to the task if it still needs one."
}

// cancelQuestions answers cancel, for the task's cancel, every question of
// the task that waits for an answer; the daemon relays it like an answer.
func cancelQuestions(ctx context.Context, tx *sql.Tx, taskID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM questions WHERE task_id=? AND state='pending' AND action IS NULL`, taskID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE questions SET action='cancel',answered_by='cancel',reason='the task was canceled',answer_digest=?,
answered_at=? WHERE id=?`, redact.Digest(nil), now(), id); err != nil {
			return err
		}
		if err := supersedeQuestion(ctx, tx, id); err != nil {
			return err
		}
	}
	return recomputeWait(ctx, tx, taskID)
}

// closeQuestions settles the questions a closed session leaves: its host
// is gone, so each still pending (answered and not relayed too) is lost,
// with its secret values cleared and a notice when it had no answer.
func closeQuestions(ctx context.Context, tx *sql.Tx, sessionID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+questionViewColumns+` FROM `+questionFrom+`
WHERE q.session_id=? AND q.state='pending'`, sessionID)
	if err != nil {
		return err
	}
	var list []Question
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			rows.Close()
			return err
		}
		list = append(list, q)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, q := range list {
		if _, err := tx.ExecContext(ctx, `UPDATE questions SET state='lost',outcome='the session closed',outcome_by='close',secret=NULL WHERE id=?`, q.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, q.TaskID, q.AttemptID, "question.lost", q.ID+" close"); err != nil {
			return err
		}
		if err := settleQuestion(ctx, tx, q, ObsQuestionLost, ObservedQuestion{By: "close"}); err != nil {
			return err
		}
	}
	return nil
}

// questionEnd says how a question ended without an answer.
func questionEnd(kind string, o ObservedQuestion) string {
	switch {
	case kind == ObsQuestionWithdrawn && o.By == "adapter":
		return fmt.Sprintf("The executor's adapter withdrew this question after %s, before any answer: its harness stopped waiting "+
			"(a timeout or its own cancel). The executor got no answer from you; send to the task if it still needs one.", millis(o.AfterMillis))
	case kind == ObsQuestionWithdrawn:
		return "The executor withdrew this question before any answer. Send to the task if it still needs one."
	case kind == ObsQuestionCompleted:
		return "The executor says the link flow of this question finished before an answer; nothing waits for you."
	case kind == ObsQuestionLost && o.By == "close":
		return "The executor's session closed before an answer; the question is gone."
	case kind == ObsQuestionAnswered:
		return ""
	}
	return "The question was lost with the executor's adapter; it got no answer. Send to the task if it still needs one."
}

func millis(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	return fmt.Sprintf("%.1f s", float64(ms)/1000)
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// answers lists a session's answers the host does not hold yet, with
// their secret values.
func (s *Store) answers(ctx context.Context, sessionID string) ([]Question, error) {
	rows, err := s.query(ctx, `SELECT `+questionColumns+` FROM `+questionFrom+`
WHERE q.session_id=? AND q.state='pending' AND q.action IS NOT NULL AND q.relayed=0 ORDER BY q.sequence`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Question
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// MarkAnswerRelayed records that the host holds an answer, and clears its
// secret values.
func (s *Store) MarkAnswerRelayed(ctx context.Context, questionID string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE questions SET relayed=1,secret=NULL WHERE id=?`, questionID)
		return err
	})
}

// ClearAnswerSecret clears the secret values of an answer the host will
// never hold.
func (s *Store) ClearAnswerSecret(ctx context.Context, questionID string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE questions SET secret=NULL WHERE id=?`, questionID)
		return err
	})
}

// recomputeWait sets a working task to input-required while its current
// attempt has a request waiting for a decision (reason approval) or a
// question waiting for an answer (reason question), approval first, and
// back to working when neither is left.
func recomputeWait(ctx context.Context, tx *sql.Tx, taskID string) error {
	t, err := load(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if t.State != Working && t.Reason != ReasonApproval && t.Reason != ReasonQuestion {
		return nil
	}
	var approvals, questions int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM approvals WHERE attempt_id=?1 AND state='pending' AND decision IS NULL),
(SELECT count(*) FROM questions WHERE attempt_id=?1 AND state='pending' AND action IS NULL)`, t.AttemptID).Scan(&approvals, &questions); err != nil {
		return err
	}
	want := ""
	switch {
	case approvals > 0:
		want = ReasonApproval
	case questions > 0:
		want = ReasonQuestion
	}
	switch {
	case want != "" && (t.State == Working || t.Reason != want):
		return setState(ctx, tx, t.ID, InputRequired, want)
	case want == "" && t.State == InputRequired:
		if err := setState(ctx, tx, t.ID, Working, ""); err != nil {
			return err
		}
		// A wait for the executor's own work may have ended meanwhile
		// (task-background.md).
		return rewait(ctx, tx, t)
	}
	return nil
}
