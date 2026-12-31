package task

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// setState changes a task's state and waiting reason together.
func setState(ctx context.Context, tx *sql.Tx, taskID, state, reason string) error {
	var r any
	if reason != "" {
		r = reason
	}
	return stateChanged(tx.ExecContext(ctx, `UPDATE tasks SET state=?,reason=?,updated_at=? WHERE id=? AND `+notEnded, state, r, now(), taskID))
}

// notEnded is the condition of every write of a task's state. A later report,
// an acceptance or an approval is a fact on the task, not a state change.
const notEnded = `state NOT IN ('` + Completed + `','` + Failed + `','` + Canceled + `','` + Rejected + `')`

// stateChanged checks the result of a write of one task's state under
// notEnded: no row changed is errTerminal, and its transaction rolls back.
func stateChanged(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(errTerminal, err)
	}
	return nil
}

// errTerminal is a state change asked for a terminal (or missing) task: a
// fault in the caller, which checks the task first.
var errTerminal = errors.New("task: the state of an ended task does not change")

// finish makes a task terminal and drops its queued messages: a terminal task
// accepts no further input. Each sender is told in the same transaction: the
// originator with a dropped notice on the task, a sibling executor's
// originator with a sibling notice on the sending executor's newest task.
func finish(ctx context.Context, tx *sql.Tx, taskID, state string) error {
	if err := setState(ctx, tx, taskID, state, ""); err != nil {
		return err
	}
	// A steer in flight stays until its host answers (steered): it may
	// already be in the executor's turn.
	rows, err := tx.QueryContext(ctx, `SELECT `+messageColumns+` FROM messages WHERE task_id=? AND state='queued'
AND COALESCE(steer,'')<>'pending' ORDER BY sequence`, taskID)
	if err != nil {
		return err
	}
	var dropped []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			rows.Close()
			return err
		}
		dropped = append(dropped, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range dropped {
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET state='dropped' WHERE id=?`, m.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, taskID, "", "message.dropped", m.ID); err != nil {
			return err
		}
		if err := tellDropped(ctx, tx, state, m); err != nil {
			return err
		}
	}
	// No schedule fires at a task that ended.
	if err := endTaskSchedules(ctx, tx, taskID); err != nil {
		return err
	}
	return event(ctx, tx, taskID, "", "task."+state, "")
}

// tellDropped tells the sender of a message that the end of its task dropped.
// A sibling's message is reported like a refused send, on its executor's
// newest task; a sender with no task left in the ledger is told nothing more
// than the events show. A refusal from Cuejack its executor did not read
// goes to the task's originator as a sibling notice.
func tellDropped(ctx context.Context, tx *sql.Tx, state string, m Message) error {
	taskID, messageID, text, sender := m.TaskID, m.ID, m.Text, m.Sender
	why := fmt.Sprintf("the task %s ended (%s) before its executor took the message", taskID, state)
	if m.FromCuejack {
		detail := fmt.Sprintf("The executor of task %s did not read a refusal before the task ended (%s): %s", taskID, state, text)
		return notifyDetail(ctx, tx, taskID, "", NoticeSibling, "dropped:"+messageID, detail)
	}
	if sender == "" {
		// The sender continues with one call; Cuejack starts no work it
		// did not ask for.
		var contextID string
		if err := tx.QueryRowContext(ctx, `SELECT context_id FROM tasks WHERE id=?`, taskID).Scan(&contextID); err != nil {
			return err
		}
		detail := fmt.Sprintf("Your message %s was not delivered: %s. To continue, call delegate with contextId %s and the message as the brief. Its text: %s",
			messageID, why, contextID, clipText(text, 2048))
		return notifyDetail(ctx, tx, taskID, "", NoticeDropped, "dropped:"+messageID, detail)
	}
	var from string
	err := tx.QueryRowContext(ctx, senderTaskSelect, sender).Scan(&from)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	detail := fmt.Sprintf("Executor %s sent message %s to the task %s. Cuejack did not deliver it: %s. Its text: %s",
		sender, messageID, taskID, why, clipText(text, 2048))
	return notifyDetail(ctx, tx, from, "", NoticeSibling, "dropped:"+messageID, detail)
}

// notify adds a notice for the task's notice route (its originator unless a
// claim moved it), at the route's version. fact names the fact it
// reports; a repeated fact adds nothing, so imports may repeat.
func notify(ctx context.Context, tx *sql.Tx, taskID, attemptID, approvalID, kind, fact string) error {
	id, err := identifier("ntc_")
	if err != nil {
		return err
	}
	var attempt, approval any
	if attemptID != "" {
		attempt = attemptID
	}
	if approvalID != "" {
		approval = approvalID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,route_version,kind,fact,task_id,attempt_id,approval_id,created_at)
SELECT ?,COALESCE(route,originator),route_version,?,?,id,?,?,? FROM tasks WHERE id=? AND `+notMember+` ON CONFLICT(fact) DO NOTHING`, id, kind, fact, attempt, approval, now(), taskID)
	return err
}

// CloseOutcome is what a cancel with close did to its context when the
// cancel completed after the request returned: closed, or kept and why.
type CloseOutcome string

const (
	CloseDone CloseOutcome = "closed"
	// CloseOtherRoute: a task in the context is held by another session.
	CloseOtherRoute CloseOutcome = "other-route"
	// CloseWaits: a task in the context waits (taskWaits) or has a report
	// not accepted, as close checks (settledClose).
	CloseWaits CloseOutcome = "waits"
	// CloseNotLast: a later task was delegated in the context.
	CloseNotLast CloseOutcome = "not-last"
)

// Next is a kept close's text for the agent: why the context stayed open
// and what can close it. "" for a closed one.
func (o CloseOutcome) Next() string {
	switch o {
	case CloseOtherRoute:
		return "The task is canceled. Its context was not closed: another session holds a task in it, so only the owner can close it now."
	case CloseWaits:
		return "The task is canceled. Its context was not closed: another task in it is open, waits for an answer, or has a report not accepted. Settle that task, then accept or cancel it with close."
	case CloseNotLast:
		return "The task is canceled. Its context was not closed: a later task was delegated in it. Close the context through that task: accept or cancel it with close."
	}
	return ""
}

// Was is a recorded close's reason as history, for a replay of the cancel
// with close: what was so when the cancel completed, with no claim about
// now and no next step. "" for a closed one.
func (o CloseOutcome) Was() string {
	switch o {
	case CloseOtherRoute:
		return "When the task was canceled, its context was not closed: another session held a task in it."
	case CloseWaits:
		return "When the task was canceled, its context was not closed: another task in it was open, waited for an answer, or had a report not accepted."
	case CloseNotLast:
		return "When the task was canceled, its context was not closed: a later task had been delegated in it."
	}
	return ""
}

// closeUnexplained is the cancel_close of a cancel that gave no reason: the
// column also says that close was asked, so it is never empty.
const closeUnexplained = "no reason given"

// closeReason is the cancel_close of a first request: its reason when the
// originator asked for close, else NULL.
func closeReason(in CancelRequest) any {
	if !in.Close || in.Originator == "" {
		return nil
	}
	return cmp.Or(in.Reason, closeUnexplained)
}

// requestCloseAfter adds the requester's close to a cancel it already
// asked for that has not completed: its cancel with close, repeated.
func requestCloseAfter(ctx context.Context, tx *sql.Tx, t Task, in CancelRequest) error {
	if !in.Close || in.Originator == "" || !t.CancelRequested {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE tasks SET cancel_close=? WHERE id=? AND cancel_by=? AND cancel_close IS NULL`, closeReason(in), t.ID, in.Originator)
	return err
}

// Close outcomes of a cancel with close that completed later, as events
// on the task.
const (
	eventCancelClosed = "task.cancel.closed" // the context was closed with the cancel
	eventCancelKept   = "task.cancel.kept"   // the context stayed open; the detail names why
)

// notifyCanceled completes a cancel that ended its task canceled after the
// request returned (stop evidence, the end of the session's own work, a
// peer's confirming decline), in that transaction. When the task's route
// itself asked for the cancel (cancel_by), what it asked for is done: with
// close asked (cancel_close), the context is closed by closeAfterCancel,
// which records its outcome (cancel_closed, an event); the canceled notice
// is then recorded as handed to that route at its routing version
// (read_route), so no push or automatic route takes it and no turn starts
// for it; the session's own notices read and the task read still return
// it. A close that could not run is not what was asked: the notice says
// why (CloseOutcome.Next) and pushes. A claim raises the routing version,
// so a route that did not ask gets it as usual. An owner cancel, and a
// cancel that went another way (a report first, uncertain, owner
// resolution), notify as before.
func notifyCanceled(ctx context.Context, tx *sql.Tx, taskID, attemptID string) error {
	t, err := load(ctx, tx, taskID)
	if err != nil {
		return err
	}
	own := t.CancelBy != "" && t.CancelBy == t.Originator
	detail := ""
	if own && t.CancelClose != "" {
		outcome, err := closeAfterCancel(ctx, tx, t)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET cancel_closed=? WHERE id=?`, string(outcome), taskID); err != nil {
			return err
		}
		kind, text := eventCancelClosed, "the context "+t.ContextID+" was closed with the cancel"
		if outcome != CloseDone {
			kind, text, detail = eventCancelKept, "the context "+t.ContextID+" stayed open: "+string(outcome), outcome.Next()
		}
		if err := event(ctx, tx, taskID, attemptID, kind, text); err != nil {
			return err
		}
	}
	if err := notifyDetail(ctx, tx, taskID, attemptID, NoticeCanceled, "canceled:"+taskID, detail); err != nil {
		return err
	}
	if !own || detail != "" {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE notices SET read_route=route_version WHERE fact=? AND originator=? AND read_route IS NULL AND acked_at IS NULL`,
		"canceled:"+taskID, t.CancelBy)
	return err
}

// closeAfterCancel closes the context of t for its route's cancel with
// close, by the checks of close (settledClose: no task of another route,
// none that waits or has a report not accepted) and only when t is the
// context's last task; otherwise it says why the context stays open.
func closeAfterCancel(ctx context.Context, tx *sql.Tx, t Task) (CloseOutcome, error) {
	c, err := contextByID(ctx, tx, t.ContextID)
	if err != nil || c.Closed {
		return CloseDone, err
	}
	foreign, open, err := settledClose(ctx, tx, c)
	switch {
	case err != nil:
		return "", err
	case foreign:
		return CloseOtherRoute, nil
	case len(open) > 0:
		return CloseWaits, nil
	}
	var last string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE context_id=? ORDER BY sequence DESC LIMIT 1`, c.ID).Scan(&last); err != nil {
		return "", err
	}
	if last != t.ID {
		return CloseNotLast, nil
	}
	if _, err := closeContext(ctx, tx, c, false); err != nil {
		return "", err
	}
	return CloseDone, nil
}

// supersede retires a task's unacknowledged notices of the given kinds, which
// a newer fact replaces. Acknowledged notices stay as they were.
func supersede(ctx context.Context, tx *sql.Tx, taskID string, kinds ...string) error {
	_, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE task_id=? AND acked_at IS NULL AND superseded_at IS NULL
AND kind IN (SELECT value FROM json_each(?))`, now(), taskID, jsonList(kinds))
	return err
}

func jsonList(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// owned loads a task the originator may act on. An empty originator is the
// owner, who may act on any task.
func owned(ctx context.Context, tx *sql.Tx, originator, taskID string) (Task, error) {
	t, err := load(ctx, tx, taskID)
	if err == nil && originator != "" && t.Originator != originator {
		err = ErrNotFound
	}
	return t, err
}

func validReason(reason string) bool { return strings.TrimSpace(reason) != "" && maxReason(reason) }

// maxReason bounds a reason that may be absent ("": none was given).
func maxReason(reason string) bool { return len(reason) <= 4096 }

// SameReason reports whether a request that gives reason given repeats the
// one recorded with reason recorded: a repeat may leave its reason out.
func SameReason(recorded, given string) bool { return given == "" || given == recorded }

// CancelRequest asks to cancel a task. Originator is "" for the owner.
// Generation, when set, fences the cancel: the task must still be at AttemptID
// ("" before its first attempt) and Generation. DeviceID names the owner web
// listener's device that asks.
//
// Receipt makes it a link's control: checked first in its transaction,
// committed with its effect, and it needs the fence. CloseLast, with Receipt,
// then closes the task's context when the task is its last and no task in it
// is open (closeLast).
type CancelRequest struct {
	Originator, TaskID, Reason string
	AttemptID                  string
	Generation                 *int64
	DeviceID                   string
	Receipt                    *ReceiptIn
	CloseLast                  bool
	// Close, from the originator, asks to close the task's context when
	// this cancel completes after the request returned (cancel_close;
	// notifyCanceled).
	Close bool
}

// Cancel requests cancellation. A task with no running turn becomes canceled
// at once; a running turn needs stop evidence from its host first, and an
// uncertain one needs owner resolution. A repeat is idempotent. A fenced
// cancel whose task moved on to another attempt or generation is
// ErrMovedOn and changes nothing.
func (s *Store) Cancel(ctx context.Context, in CancelRequest) (Task, error) {
	if !maxReason(in.Reason) || (in.Receipt != nil && (!in.Receipt.valid() || in.Generation == nil)) || (in.CloseLast && in.Receipt == nil) {
		return Task{}, ErrInvalid
	}
	var out Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		r, found, err := linked(ctx, tx, in.Receipt, ReceiptCancel, func() (string, error) {
			var err error
			if out, err = cancelTask(ctx, tx, in); err != nil {
				return "", err
			}
			if in.CloseLast {
				_, err = closeLast(ctx, tx, out)
			}
			return out.ID, err
		})
		if found {
			out, err = load(ctx, tx, r.TaskID)
		}
		return err
	})
	return out, err
}

func cancelTask(ctx context.Context, tx *sql.Tx, in CancelRequest) (Task, error) {
	reason := in.Reason
	t, err := owned(ctx, tx, in.Originator, in.TaskID)
	if err != nil {
		return Task{}, err
	}
	// Before the terminal check: a repeat of a cancel that landed still
	// matches, and a stale one is refused even on an ended task.
	if err := fenced(t, in.AttemptID, in.Generation); err != nil {
		return Task{}, err
	}
	if Terminal(t.State) {
		if t.State != Canceled {
			return Task{}, ErrConflict
		}
		return t, nil
	}
	if t.Assignee != "" {
		if err := requestCloseAfter(ctx, tx, t, in); err != nil {
			return Task{}, err
		}
		if err := peerCancel(ctx, tx, t, reason, in.Originator, closeReason(in), in.DeviceID); err != nil {
			return Task{}, err
		}
		return load(ctx, tx, t.ID)
	}
	if err := requestCloseAfter(ctx, tx, t, in); err != nil {
		return Task{}, err
	}
	if !t.CancelRequested {
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET cancel_requested=1,cancel_by=?,cancel_close=?,updated_at=? WHERE id=?`,
			nullable(in.Originator), closeReason(in), now(), t.ID); err != nil {
			return Task{}, err
		}
		if err := eventBy(ctx, tx, t.ID, t.AttemptID, "task.cancel.requested", reason, in.DeviceID); err != nil {
			return Task{}, err
		}
	}
	if t.Swarm != nil {
		// A parent's cancel cancels its members; it ends on their stop
		// evidence (settleSwarm).
		if err := settleSwarm(ctx, tx, t.ID); err != nil {
			return Task{}, err
		}
		return load(ctx, tx, t.ID)
	}
	// The cancel answers the task's questions, which may settle it: what
	// follows reads the task as it is now.
	if err := cancelQuestions(ctx, tx, t.ID); err != nil {
		return Task{}, err
	}
	if t, err = load(ctx, tx, t.ID); err != nil || Terminal(t.State) {
		return t, err
	}
	idle := t.State == Submitted
	if t.AttemptID != "" {
		a, err := attemptByID(ctx, tx, t.AttemptID)
		if err != nil {
			return Task{}, err
		}
		switch {
		case t.Reason == ReasonNoReport:
			idle = a.Settled()
		case a.Idle && a.Settled():
			// A task its session's own work holds: with a cycle running or an
			// input of it waiting, the host stops that work (Controls) and its
			// end settles the cancel; else no turn runs.
			held, err := holderIn(ctx, tx, t.ContextID)
			if err != nil {
				return Task{}, err
			}
			idle = held.taskID != t.ID || !held.live
		}
	}
	if idle {
		if err := finish(ctx, tx, t.ID, Canceled); err != nil {
			return Task{}, err
		}
	}
	return load(ctx, tx, t.ID)
}

// Resolve records the owner's request to resolve a task's uncertain attempt
// with the given evidence. It changes no task state: the daemon relays it to
// the host, which first checks that the turn's execution processes are gone.
// Only the host's confirmation (imported as a resolved record) moves the task
// on (see resolved); a refusal is recorded on the attempt and the owner may
// resolve again. A repeat with the same evidence returns the task.
//
// asserted is the owner's assertion that the work stopped. The host accepts it
// only for processes it could not observe, and records the resolution as owner
// evidence; processes it sees running are refused regardless.
func (s *Store) Resolve(ctx context.Context, taskID string, generation int64, reason string, asserted bool) (Task, error) {
	if !validReason(reason) || generation < 0 {
		return Task{}, ErrInvalid
	}
	var out Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		t, err := load(ctx, tx, taskID)
		if err != nil {
			return err
		}
		a, err := scanAttempt(tx.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE task_id=? AND generation=?
AND (phase='uncertain' OR resolution IS NOT NULL) ORDER BY sequence DESC LIMIT 1`, taskID, generation))
		if errors.Is(err, ErrNotFound) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		pending := a.Resolution != "" && a.ResolutionError == ""
		switch {
		case a.Phase == PhaseResolved && a.Resolution == reason, pending && a.Resolution == reason && a.ResolutionAsserted == asserted:
			out = t
			return nil
		case a.Phase != PhaseUncertain || pending || t.Generation != generation:
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE attempts SET resolution=?,resolution_asserted=?,resolution_error=NULL WHERE id=?`, reason, asserted, a.ID); err != nil {
			return err
		}
		kind := "attempt.resolution.requested"
		if asserted {
			kind = "attempt.resolution.asserted"
		}
		if err := event(ctx, tx, t.ID, a.ID, kind, reason); err != nil {
			return err
		}
		out, err = load(ctx, tx, t.ID)
		return err
	})
	return out, err
}

// ResolutionOutcome reports how the host answered a resolution request for a
// task's attempt in a generation: done, refused with the host's reason, or
// still pending.
func (s *Store) ResolutionOutcome(ctx context.Context, taskID string, generation int64) (done bool, refused string, err error) {
	a, err := scanAttempt(s.db.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE task_id=? AND generation=?
AND resolution IS NOT NULL ORDER BY sequence DESC LIMIT 1`, taskID, generation))
	if err != nil {
		return false, "", err
	}
	return a.Phase == PhaseResolved, a.ResolutionError, nil
}

// Accept records the originator's acceptance of a task's result. It is a
// judgment about the report, not proof of the work, and it does not change the
// outcome. A repeat is idempotent and reports that the result was accepted
// already.
func (s *Store) Accept(ctx context.Context, originator, taskID string) (_ Task, already bool, _ error) {
	return s.AcceptTask(ctx, AcceptIn{Originator: originator, TaskID: taskID})
}

// AcceptIn is an acceptance. Receipt makes it a link's control, fenced by
// AttemptID and Generation; CloseLast, with Receipt, then closes the task's
// context when the task is its last and no task in it is open (closeLast).
type AcceptIn struct {
	Originator, TaskID string
	AttemptID          string
	Generation         *int64
	Receipt            *ReceiptIn
	CloseLast          bool
}

// AcceptTask is Accept with a fence, a receipt and the close of the last
// task's context, all in the transaction of the acceptance.
func (s *Store) AcceptTask(ctx context.Context, in AcceptIn) (_ Task, already bool, _ error) {
	if (in.Receipt != nil && (!in.Receipt.valid() || in.Generation == nil)) || (in.CloseLast && in.Receipt == nil) {
		return Task{}, false, ErrInvalid
	}
	var out Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		r, found, err := linked(ctx, tx, in.Receipt, ReceiptAccept, func() (string, error) {
			t, err := owned(ctx, tx, in.Originator, in.TaskID)
			if err != nil {
				return "", err
			}
			if err := fenced(t, in.AttemptID, in.Generation); err != nil {
				return "", err
			}
			if t.Result == nil || !Terminal(t.State) {
				return "", ErrConflict
			}
			already = t.Result.AcceptedAt != ""
			switch {
			case already:
			case t.Swarm != nil:
				if err := acceptPublication(ctx, tx, t.ID, ""); err != nil {
					return "", err
				}
			default:
				if err := acceptResult(ctx, tx, t.ID, t.AttemptID, ""); err != nil {
					return "", err
				}
			}
			if out, err = load(ctx, tx, t.ID); err != nil {
				return "", err
			}
			if in.CloseLast {
				_, err = closeLast(ctx, tx, out)
			}
			return out.ID, err
		})
		if found {
			out, err = load(ctx, tx, r.TaskID)
			already = true
		}
		return err
	})
	return out, already, err
}

// acceptResult records the acceptance of the report of a task's attempt
// in tx: the result's acceptance time and its result.accepted event, whose
// detail says why ("" for an explicit accept). The caller checked that the
// report exists and is not accepted yet.
func acceptResult(ctx context.Context, tx *sql.Tx, taskID, attemptID, detail string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE results SET accepted_at=? WHERE attempt_id=?`, now(), attemptID); err != nil {
		return err
	}
	return event(ctx, tx, taskID, attemptID, "result.accepted", detail)
}

// acceptFollowedUp accepts, in the transaction that creates task id, the
// reports its delegation consumes, and returns the ids it accepted, in order.
func acceptFollowedUp(ctx context.Context, tx *sql.Tx, originator, contextID, id string) ([]string, error) {
	// A swarm parent's report is its publication (acceptPublication).
	rows, err := tx.QueryContext(ctx, `SELECT t.id,COALESCE(t.current_attempt,''),`+unacceptedPublication+` FROM tasks t
WHERE COALESCE(t.route,t.originator)=? AND t.state='completed' AND NOT `+ownerWaits+` AND NOT `+questionWaits+` AND t.id<>?
AND (t.id IN (SELECT reference_id FROM task_references WHERE task_id=?) OR (?<>'' AND t.context_id=?))
AND (EXISTS(SELECT 1 FROM results r WHERE `+currentReport+` AND r.accepted_at IS NULL) OR `+unacceptedPublication+`)
ORDER BY t.sequence`, originator, id, id, contextID, contextID)
	if err != nil {
		return nil, err
	}
	type found struct {
		id, attempt string
		parent      bool
	}
	var all []found
	for rows.Next() {
		var r found
		if err := rows.Scan(&r.id, &r.attempt, &r.parent); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	accepted := make([]string, 0, len(all))
	for _, r := range all {
		detail := "follow-up task " + id
		if r.parent {
			err = acceptPublication(ctx, tx, r.id, detail)
		} else {
			err = acceptResult(ctx, tx, r.id, r.attempt, detail)
		}
		if err != nil {
			return nil, err
		}
		accepted = append(accepted, r.id)
	}
	return accepted, nil
}

// CloseContext closes a context and asks the daemon to close its executor
// session. It is refused while any task in the context is not terminal, which
// includes uncertain work.
func (s *Store) CloseContext(ctx context.Context, originator, contextID string) (Context, error) {
	var out Context
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		c, err := contextByID(ctx, tx, contextID)
		if err != nil {
			return err
		}
		if originator != "" && c.Originator != originator {
			return ErrNotFound
		}
		if c.Kind != ContextPeer {
			var active int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE context_id=? AND state NOT IN ('completed','failed','canceled','rejected')`, c.ID).Scan(&active); err != nil {
				return err
			}
			if active > 0 {
				return ErrConflict
			}
		}
		out, err = closeContext(ctx, tx, c, originator == "")
		return err
	})
	return out, err
}

// CloseIfSettled closes a context as CloseContext does, but only when no task
// in it waits (taskWaits: not ended, a question or approval that waits, an
// owner wait) or has a report not accepted. Otherwise it
// changes nothing and returns the open tasks' ids (at most 10), in order. A
// closed context is returned as it is. A task in it that another originator
// holds (a partial claim) is ErrConflict. The checks and the close are one
// transaction.
func (s *Store) CloseIfSettled(ctx context.Context, originator, contextID string) (Context, []string, error) {
	var out Context
	var open []string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		c, err := contextByID(ctx, tx, contextID)
		if err != nil {
			return err
		}
		if originator != "" && c.Originator != originator {
			return ErrNotFound
		}
		if c.Closed {
			out = c
			return nil
		}
		foreign, waiting, err := settledClose(ctx, tx, c)
		if err != nil {
			return err
		}
		if foreign {
			return ErrConflict
		}
		open = waiting
		if len(open) > 0 {
			out = c
			return nil
		}
		out, err = closeContext(ctx, tx, c, originator == "")
		return err
	})
	return out, open, err
}

// CloseIfUnchanged closes a workspace's open contexts together, in one
// transaction, when they are exactly seen (as OpenContexts gives them), holder
// holds each with every task in it and none has open work (settledClose). Else
// it closes nothing and says false.
func (s *Store) CloseIfUnchanged(ctx context.Context, holder, workspaceID string, seen []string) (closed bool, _ error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		ids, _, err := openContexts(ctx, tx, workspaceID, len(seen)+1)
		if err != nil || !slices.Equal(ids, seen) {
			return err
		}
		list := make([]Context, len(ids))
		for i, id := range ids {
			if list[i], err = contextByID(ctx, tx, id); err != nil {
				return err
			}
			foreign, open, err := settledClose(ctx, tx, list[i])
			if err != nil || foreign || len(open) > 0 || list[i].Originator != holder {
				return err
			}
		}
		for _, c := range list {
			if _, err := closeContext(ctx, tx, c, false); err != nil {
				return err
			}
		}
		closed = true
		return nil
	})
	return closed && err == nil, err
}

// settledClose is the check of close for context c: whether a task in it
// is held by another route than the context's (foreign), and the ids of
// the tasks that keep it open (at most 10, in order): one that waits
// (taskWaits: not ended, a question or approval that waits, an owner
// wait) or has a report not accepted.
func settledClose(ctx context.Context, tx *sql.Tx, c Context) (foreign bool, open []string, _ error) {
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE context_id=? AND COALESCE(route,originator)<>?)`,
		c.ID, c.Originator).Scan(&foreign); err != nil || foreign {
		return foreign, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT t.id FROM tasks t WHERE t.context_id=? AND (`+taskWaits+` OR `+unacceptedReport+`)
ORDER BY t.sequence LIMIT 10`, c.ID)
	if err != nil {
		return false, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return false, nil, err
		}
		open = append(open, id)
	}
	return false, open, rows.Err()
}

// closeContext closes c, whose open work the caller has checked: a peer
// context's remaining tasks are canceled administratively (closePeer).
func closeContext(ctx context.Context, tx *sql.Tx, c Context, byOwner bool) (Context, error) {
	if c.Closed {
		return c, nil
	}
	if c.Kind == ContextPeer {
		// Closing a peer context is the administrative cancel of its tasks.
		if err := closePeer(ctx, tx, c, byOwner); err != nil {
			return Context{}, err
		}
		return contextByID(ctx, tx, c.ID)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE contexts SET closed=1,closed_at=? WHERE id=?`, now(), c.ID); err != nil {
		return Context{}, err
	}
	if c.Kind == ContextSwarm {
		// Its parent has ended (the close checked): the members' contexts
		// close with it.
		var parent string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE context_id=?`, c.ID).Scan(&parent); err != nil {
			return Context{}, err
		}
		if err := closeMembers(ctx, tx, parent); err != nil {
			return Context{}, err
		}
		return contextByID(ctx, tx, c.ID)
	}
	if _, err := tx.ExecContext(ctx, executorGoneUpdate, now(), c.ID); err != nil {
		return Context{}, err
	}
	// A session whose host never started has nothing to close, and no harness
	// session to delete or keep.
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET state=CASE WHEN incarnation IS NULL THEN 'closed' ELSE 'closing' END,
closed_at=CASE WHEN incarnation IS NULL THEN ?1 END,
cleanup=CASE WHEN incarnation IS NULL AND cleanup='' THEN 'kept' ELSE cleanup END,
cleanup_detail=CASE WHEN incarnation IS NULL AND cleanup='' THEN ?2 ELSE cleanup_detail END
WHERE context_id=?3 AND state='open'`, now(), NoHarnessSession, c.ID); err != nil {
		return Context{}, err
	}
	if c.SessionID != "" {
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM sessions WHERE id=?`, c.SessionID).Scan(&state); err != nil {
			return Context{}, err
		}
		if state == "closed" {
			if err := endHostCondition(ctx, tx, c.SessionID, closedEnd); err != nil {
				return Context{}, err
			}
		}
	}
	return contextByID(ctx, tx, c.ID)
}

// Adjust records a next-turn adjustment for a context. The caller validates it
// against the context's profile. Values merge into the context's standing
// override and the revision advances, so the driver applies it before the
// next turn (see AdjustAnswered).
func (s *Store) Adjust(ctx context.Context, originator, contextID string, a Adjustment) (Context, error) {
	var out Context
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		c, err := contextByID(ctx, tx, contextID)
		if err != nil {
			return err
		}
		if originator != "" && c.Originator != originator {
			return ErrNotFound
		}
		if c.Closed {
			return ErrConflict
		}
		out, err = adjust(ctx, tx, c, a, AdjustByRequest)
		return err
	})
	return out, err
}

// continued records as c's adjustment the options a continuation names. The
// baseline is what a new revision builds on: the targets with the override,
// or, after a failed revision, with the override last applied.
func continued(ctx context.Context, tx *sql.Tx, c Context, targets *Adjustment, named Options, taskID string) error {
	base := c.Adjust
	if c.AdjustBlocked() {
		var good string
		if err := tx.QueryRowContext(ctx, `SELECT adjust_good FROM contexts WHERE id=?`, c.ID).Scan(&good); err != nil {
			return err
		}
		base = Adjustment{}
		if err := json.Unmarshal([]byte(good), &base); err != nil {
			return err
		}
	}
	if targets != nil {
		base = targets.Merge(base)
	}
	a := Adjustment{Mode: named.Mode, Model: named.Model, Effort: named.Effort, Speed: named.Speed}
	if !c.AdjustBlocked() {
		for _, f := range []struct {
			dst *string
			now string
		}{{&a.Mode, base.Mode}, {&a.Model, base.Model}, {&a.Effort, base.Effort}, {&a.Speed, base.Speed}} {
			if *f.dst == f.now {
				*f.dst = ""
			}
		}
	}
	if a == (Adjustment{}) {
		return nil
	}
	_, err := adjust(ctx, tx, c, a, taskID)
	return err
}

// adjust merges a into the open context c's override inside tx and advances
// its revision; by is the request that named a's values (AdjustByRequest or
// the task whose call named them).
func adjust(ctx context.Context, tx *sql.Tx, c Context, a Adjustment, by string) (Context, error) {
	a = a.madeBy(by)
	// A failed revision is replaced, not built on: the new values start
	// from the override last applied. Pending holds the values requested
	// since then, which the next turn applies; the rest the session
	// already holds.
	base, pending := c.Adjust, c.AdjustPending
	if c.AdjustBlocked() {
		var good string
		if err := tx.QueryRowContext(ctx, `SELECT adjust_good FROM contexts WHERE id=?`, c.ID).Scan(&good); err != nil {
			return Context{}, err
		}
		base, pending = Adjustment{}, Adjustment{}
		if err := json.Unmarshal([]byte(good), &base); err != nil {
			return Context{}, err
		}
	}
	b, err := json.Marshal(base.Merge(a))
	if err != nil {
		return Context{}, err
	}
	pb, err := json.Marshal(pending.Merge(a))
	if err != nil {
		return Context{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE contexts SET adjust=?,adjust_pending=?,adjust_revision=adjust_revision+1,adjust_error='' WHERE id=?`,
		string(b), string(pb), c.ID); err != nil {
		return Context{}, err
	}
	// Each revision's override stays, so a turn records the one it ran with,
	// whatever revision came after.
	if _, err := tx.ExecContext(ctx, `INSERT INTO adjust_revisions(context_id,revision,adjust) SELECT id,adjust_revision,adjust FROM contexts WHERE id=?`, c.ID); err != nil {
		return Context{}, err
	}
	return contextByID(ctx, tx, c.ID)
}

// senderTaskSelect is the newest task of an executor sender, by its handle.
const senderTaskSelect = `SELECT t.id FROM agents g JOIN tasks t ON t.context_id=g.native_key WHERE g.handle=? AND g.kind='executor'
ORDER BY t.sequence DESC LIMIT 1`

// executorGoneUpdate ends a closed context's executor entry.
const executorGoneUpdate = `UPDATE agents SET state='gone',updated_at=? WHERE kind='executor' AND native_key=?`
