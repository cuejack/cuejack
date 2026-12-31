package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

const approvalColumns = `a.sequence,a.id,a.session_id,a.host_id,a.task_id,a.attempt_id,COALESCE(t.route,t.originator),a.tool_call,a.options,a.request,
length(CAST(a.request AS BLOB)),a.state,
a.escalated,COALESCE(a.escalation_reason,''),COALESCE(a.decision,''),COALESCE(a.decided_by,''),COALESCE(a.decided_role,''),COALESCE(a.device_id,''),COALESCE(a.reason,''),a.relayed,
COALESCE(a.outcome,''),COALESCE(a.outcome_by,''),a.created_at,
EXISTS(SELECT 1 FROM approvals oa WHERE oa.id=a.id AND ` + noAgentDecides + `),COALESCE(sm.parent_task,'')`

// noAgentDecides matches an approval oa that no agent can decide, so only
// the owner can: it was escalated (also how an agent leaves a persistent
// choice to the owner), or it lacks a one-time allow or a one-time reject,
// so an agent cannot answer it either way. Approval.OwnerOnly and the
// task's owner wait (ownerWaits) read it.
const noAgentDecides = `(oa.escalated=1
  OR NOT EXISTS(SELECT 1 FROM json_each(oa.options) o WHERE json_extract(o.value,'$.kind')='allow_once')
  OR NOT EXISTS(SELECT 1 FROM json_each(oa.options) o WHERE json_extract(o.value,'$.kind')='reject_once'))`

// approvalListColumns reads no request body: a list carries each body's size,
// and Approval reads one body (up to 1 MiB).
var approvalListColumns = strings.Replace(approvalColumns, "a.request,\n", "'',\n", 1)

func scanApproval(row scanner) (Approval, error) {
	var a Approval
	var toolCall, options, request string
	err := row.Scan(&a.Sequence, &a.ID, &a.SessionID, &a.HostID, &a.TaskID, &a.AttemptID, &a.Originator, &toolCall, &options, &request,
		&a.RequestBytes, &a.State, &a.Escalated, &a.EscalationReason, &a.Decision, &a.DecidedBy, &a.DecidedRole, &a.DeviceID, &a.Reason, &a.Relayed, &a.Outcome, &a.OutcomeBy,
		&a.CreatedAt, &a.OwnerOnly, &a.Parent)
	a.ToolCall, a.Options, a.Request = []byte(toolCall), []byte(options), []byte(request)
	return a, notFound(err)
}

func approvalByID(ctx context.Context, q querier, id string) (Approval, error) {
	return scanApproval(q.QueryRowContext(ctx, `SELECT `+approvalColumns+` FROM `+approvalFrom+` WHERE a.id=?`, id))
}

// Approvals lists approvals in order, at most 100 after the cursor, without
// their request bodies (RequestBytes gives each size). An empty
// originator lists everyone's (owner). Without all, only requests still
// awaiting a decision are listed.
func (s *Store) Approvals(ctx context.Context, originator string, after int64, all bool) (_ []Approval, more bool, _ error) {
	return approvals(ctx, s.db, originator, after, all)
}

func approvals(ctx context.Context, q querier, originator string, after int64, all bool) (_ []Approval, more bool, _ error) {
	if after < 0 {
		return nil, false, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT `+approvalListColumns+` FROM `+approvalFrom+`
WHERE a.sequence>? AND (?='' OR COALESCE(t.route,t.originator)=?) AND (? OR (a.state='pending' AND a.decision IS NULL))
ORDER BY a.sequence LIMIT ?`, after, originator, originator, all, pageSize+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, a)
	}
	if more = len(out) > pageSize; more {
		out = out[:pageSize]
	}
	return out, more, rows.Err()
}

// WaitingApprovals returns, for each of the given tasks of the originator
// (an empty originator: anyone's), the requests that still wait for a
// decision and are not escalated, which an agent can still decide, oldest
// first: at most MaxWaiting ids, and a count of the rest. A task without
// one is absent. At most one page of task ids is read at once.
func (s *Store) WaitingApprovals(ctx context.Context, originator string, taskIDs []string) (map[string]Waiting, error) {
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
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,a.id,a.created_at FROM `+approvalFrom+`
WHERE (?='' OR COALESCE(t.route,t.originator)=?) AND a.state='pending' AND a.decision IS NULL AND a.escalated=0
AND t.id IN (?`+strings.Repeat(",?", len(taskIDs)-1)+`) ORDER BY a.sequence`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var taskID, id, at string
		if err := rows.Scan(&taskID, &id, &at); err != nil {
			return nil, err
		}
		w := out[taskID]
		if len(w.IDs) == 0 {
			w.At = at
		}
		if len(w.IDs) < MaxWaiting {
			w.IDs = append(w.IDs, id)
		} else {
			w.Omitted++
		}
		out[taskID] = w
	}
	return out, rows.Err()
}

// Waits says whether approval a still waits for an agent's decision, the
// condition WaitingApprovals selects by: pending, undecided, not escalated.
func (a Approval) Waits() bool {
	return a.State == "pending" && a.Decision == "" && !a.Escalated
}

// MaxWaiting bounds the waiting approval ids WaitingApprovals keeps per
// task.
const MaxWaiting = 16

// Waiting is a task's requests (approvals, or its first question) that
// wait for an agent's answer: IDs oldest first, and Omitted, how many more
// wait after them.
type Waiting struct {
	IDs     []string
	Omitted int
	// At is when the first of IDs was created.
	At string
}

// First is the oldest waiting request, or "".
func (w Waiting) First() string {
	if len(w.IDs) == 0 {
		return ""
	}
	return w.IDs[0]
}

// Approval reads one approval with its request payload verbatim.
func (s *Store) Approval(ctx context.Context, originator, id string) (Approval, error) {
	a, err := approvalByID(ctx, s.db, id)
	if err == nil && originator != "" && a.Originator != originator {
		err = ErrNotFound
	}
	return a, err
}

// Decide records a review of a pending approval: an offered option, or an
// escalation to the owner. An agent reviews only its own tasks' requests, not
// after escalation, and picks only one-time options (OneTime); the owner
// decides any. Decisions are immutable: an
// identical repeat returns the approval, anything else conflicts. The daemon
// relays the decision to the host; it is never applied to another request.
func (s *Store) Decide(ctx context.Context, d Decision) (Approval, error) {
	if !maxReason(d.Reason) || (d.Escalate == (d.Option != "")) || (d.Escalate && d.Owner) || (!d.Owner && !short(d.Originator)) {
		return Approval{}, ErrInvalid
	}
	var out Approval
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		a, err := approvalByID(ctx, tx, d.ID)
		if err != nil {
			return err
		}
		if !d.Owner && a.Originator != d.Originator {
			return ErrNotFound
		}
		if d.Escalate {
			switch {
			case a.Escalated && SameReason(a.EscalationReason, d.Reason):
				out = a
				return nil
			case a.Escalated || a.Decision != "" || a.State != "pending":
				return ErrConflict
			}
			if _, err := tx.ExecContext(ctx, `UPDATE approvals SET escalated=1,escalation_reason=? WHERE id=?`, nullable(d.Reason), a.ID); err != nil {
				return err
			}
			if err := event(ctx, tx, a.TaskID, a.AttemptID, "approval.escalated", a.ID); err != nil {
				return err
			}
			out, err = approvalByID(ctx, tx, a.ID)
			return err
		}
		by, role := "agent", d.Originator
		if d.Owner {
			by, role = "owner", ""
		}
		var options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		}
		if err := json.Unmarshal(a.Options, &options); err != nil {
			return err
		}
		offered, oneTime := false, false
		for _, o := range options {
			if o.OptionID == d.Option {
				offered, oneTime = true, OneTime(o.Kind)
			}
		}
		// A device never gets a persistent option, not even as the repeat of
		// a decision made on the Mac.
		if d.DeviceID != "" && offered && !oneTime {
			return ErrOwnerOnly
		}
		if a.Decision != "" {
			if a.Decision == d.Option && a.DecidedBy == by && SameReason(a.Reason, d.Reason) {
				out = a
				return nil
			}
			return ErrConflict
		}
		if a.Escalated && !d.Owner {
			return ErrDenied
		}
		if a.State != "pending" {
			return ErrConflict
		}
		if !offered {
			return ErrInvalid
		}
		// An agent answers only this request; a rule or grant that outlives
		// it is the owner's. A device of the owner web listener answers only
		// this request too: what outlives it is decided on the Mac.
		if (!d.Owner || d.DeviceID != "") && !oneTime {
			return ErrOwnerOnly
		}
		if _, err := tx.ExecContext(ctx, `UPDATE approvals SET decision=?,decided_by=?,decided_role=?,device_id=?,reason=?,decided_at=? WHERE id=?`,
			d.Option, by, nullable(role), nullable(d.DeviceID), nullable(d.Reason), now(), a.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, a.TaskID, a.AttemptID, "approval.decided", a.ID+" "+d.Option); err != nil {
			return err
		}
		if err := approvalEnded(ctx, tx, a.ID); err != nil {
			return err
		}
		if err := supersedeApproval(ctx, tx, a.ID); err != nil {
			return err
		}
		if err := recomputeWait(ctx, tx, a.TaskID); err != nil {
			return err
		}
		out, err = approvalByID(ctx, tx, a.ID)
		return err
	})
	return out, err
}

func supersedeApproval(ctx context.Context, tx *sql.Tx, approvalID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE approval_id=? AND acked_at IS NULL AND superseded_at IS NULL`, now(), approvalID)
	return err
}

// approvalEnded records the event just written as the end of an approval's
// wait, when that event is what stopped it: a decision (it is pending still),
// or its host's word on one that nobody had decided.
func approvalEnded(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE approvals SET ended=(SELECT max(sequence) FROM events) WHERE id=? AND ended IS NULL AND (state='pending' OR decision IS NULL)`, id)
	return err
}

// MaxEndedApprovals bounds the ended ones of StatusApprovals.
const MaxEndedApprovals = 64

// StatusApprovals reads the oldest approvals that wait (more: not all) and
// the ones that ended last in one ledger snapshot: none is in both lists, and
// none that ends in between is in neither.
func (s *Store) StatusApprovals(ctx context.Context) (waiting []Approval, more bool, ended []Approval, _ error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return nil, false, nil, err
	}
	defer tx.Rollback()
	if waiting, more, err = approvals(ctx, tx, "", 0, false); err == nil {
		ended, err = endedApprovals(ctx, tx)
	}
	return waiting, more, ended, err
}

// endedApprovals returns the approvals whose wait ended last, the newest end
// first by event sequence, without their request bodies. The bound goes by
// the index of ends before anything is joined, so it costs the same on every
// ledger.
func endedApprovals(ctx context.Context, q querier) ([]Approval, error) {
	rows, err := q.QueryContext(ctx, endedApprovalsQuery, MaxEndedApprovals)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

var endedApprovalsQuery = `SELECT ` + approvalListColumns + ` FROM (SELECT sequence AS s FROM approvals WHERE ended IS NOT NULL ORDER BY ended DESC LIMIT ?) e
CROSS JOIN ` + approvalFrom + ` WHERE a.sequence=e.s ORDER BY a.ended DESC`
