package task

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/cuejack/cuejack/internal/plan"
)

// importPlan is called only after session/turn mapping, in Import's transaction.
// Source ordering advances even for identical or invalid observations.
func importPlan(ctx context.Context, tx *sql.Tx, a Attempt, o Observation) error {
	if a.HostTurn < 1 || o.Turn != a.HostTurn || o.Seq < 1 {
		return nil
	}
	var raw string
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(latest_plan,''),plan_revision FROM tasks WHERE id=? AND current_attempt=? AND NOT EXISTS(SELECT 1 FROM contexts c WHERE c.id=tasks.context_id AND c.closed=1 AND c.activity_deleted_at IS NOT NULL)`, a.TaskID, a.ID).Scan(&raw, &revision); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	var old plan.Snapshot
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &old); err != nil {
			return err
		}
		if o.Seq <= old.SourceSeq {
			return nil
		}
	}
	p := *o.Plan
	if plan.Validate(p) != nil {
		p = plan.Invalid()
	}
	if p.Unavailable && raw != "" {
		p = old
		p.Unavailable = true
		p.Diagnostic = "Plan update is invalid."
	}
	p.AttemptID, p.SessionID, p.HostTurn, p.SourceSeq, p.ObservedAt = a.ID, a.SessionID, o.Turn, o.Seq, o.At
	if raw == "" || !plan.Same(old, p) {
		revision++
	}
	p.Revision = revision
	plan.Fit(&p, plan.MaxBytes)
	if err := plan.Validate(p); err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE tasks SET latest_plan=?,plan_revision=? WHERE id=? AND current_attempt=?`, string(b), revision, a.TaskID, a.ID)
	return err
}
