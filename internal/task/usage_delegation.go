package task

import (
	"context"
)

// The delegated work of a usage read: the tasks of this ledger and the
// times of their attempts, selected in the usage read's own snapshot. The
// service folds them; this file only selects them.

// DelegationSelection asks a usage read for the delegated work.
// The tasks are those of the read's record range (UsageSelection.Wider
// when it is set). Hours is the range of the attempts' times;
// both of its bounds are set. Task and Span get each row.
type DelegationSelection struct {
	Hours UsageSpan
	Task  func(DelegatedTask) error
	Span  func(AttemptSpan) error
}

// DelegatedTask is one task of the ledger: its creation time, its
// profile, whether its context is a delegation to a connected session
// (a peer context), its state, the outcome of its current attempt's
// result ("" when none).
type DelegatedTask struct {
	CreatedAt string
	Profile   string
	Session   bool
	State     string
	Outcome   string
}

// AttemptSpan is the time of one hosted attempt: created, ended ("" while
// it has no end), its phase and the executor session that runs it.
type AttemptSpan struct {
	CreatedAt string
	EndedAt   string
	Phase     string
	SessionID string
}

// readDelegation reads the delegated work in the read's snapshot: the time
// of the ledger's first task, then the tasks of the record range, then the
// attempts whose time meets the hours.
func readDelegation(ctx context.Context, q querier, sel UsageSelection, records UsageSelection) (string, error) {
	d := sel.Delegation
	var first string
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(min(created_at),'') FROM tasks`).Scan(&first); err != nil {
		return "", err
	}
	if err := delegatedTasks(ctx, q, records.Since, records.Until, d.Task); err != nil {
		return "", err
	}
	return first, attemptSpans(ctx, q, d.Hours, d.Span)
}

// delegatedTasks streams the tasks created in [since, until) with their
// context kind and the current attempt's outcome. A swarm is one
// delegation: its parent counts, its members' tasks do not. The range
// seeks tasks_created.
func delegatedTasks(ctx context.Context, q querier, since, until string, each func(DelegatedTask) error) error {
	during, bounds := usageRange(`t.created_at`, since, until)
	rows, err := q.QueryContext(ctx, `SELECT t.created_at,t.profile,c.kind='peer',t.state,COALESCE(r.outcome,'')
FROM tasks t JOIN contexts c ON c.id=t.context_id LEFT JOIN results r ON `+currentReport+`
WHERE `+during+` AND NOT EXISTS(SELECT 1 FROM swarm_members m WHERE m.context_id=t.context_id)`, bounds...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t DelegatedTask
		if err := rows.Scan(&t.CreatedAt, &t.Profile, &t.Session, &t.State, &t.Outcome); err != nil {
			return err
		}
		if err := each(t); err != nil {
			return err
		}
	}
	return rows.Err()
}

// attemptSpans streams the hosted attempts (with an executor session) whose
// time meets [since, until): created before until, and ended at or after
// since or with no end. An attempt delivered to a connected session has no
// executor session and is not read. The range seeks attempts_span, a
// partial index under the same predicate that covers every column read.
func attemptSpans(ctx context.Context, q querier, hours UsageSpan, each func(AttemptSpan) error) error {
	rows, err := q.QueryContext(ctx, `SELECT a.created_at,COALESCE(a.ended_at,''),a.phase,a.session_id
FROM attempts a WHERE a.session_id IS NOT NULL AND COALESCE(a.ended_at,'9999')>=? AND a.created_at<?`, hours.Since, hours.Until)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a AttemptSpan
		if err := rows.Scan(&a.CreatedAt, &a.EndedAt, &a.Phase, &a.SessionID); err != nil {
			return err
		}
		if err := each(a); err != nil {
			return err
		}
	}
	return rows.Err()
}
