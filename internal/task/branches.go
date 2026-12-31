package task

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
)

// ContextReports are one context's typed reports in a branch: how many
// carry a verdict, how many any typed field, and its latest report with a
// verdict (by recording order; nil for none).
type ContextReports struct {
	ContextID string
	Closed    bool
	Verdicts  int
	Typed     int
	Latest    *outputs.Typed
}

// BranchReports reads the typed reports of the tasks holder holds in one
// workspace, or in one context when workspaceID is "": up to limit contexts
// with a typed report, most recently reported first (more when there are
// others), and rounds, every report with a verdict. Only a task's public
// report (publicReportOn: a swarm parent's published one) counts: a result its task never took (after a cancel, a
// decline or a newer attempt) is history and decides no verdict.
func (s *Store) BranchReports(ctx context.Context, holder, workspaceID, contextID string, limit int) (_ []ContextReports, rounds int, more bool, _ error) {
	const scope = `FROM tasks t JOIN results r ON ` + publicReportOn + ` JOIN contexts c ON c.id=t.context_id
WHERE COALESCE(t.route,t.originator)=?1 AND (CASE WHEN ?2<>'' THEN c.workspace_id=?2 ELSE c.id=?3 END)`
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) `+scope+` AND json_extract(r.outputs,'$.verdict') IS NOT NULL`,
		holder, workspaceID, contextID).Scan(&rounds); err != nil {
		return nil, 0, false, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,c.closed,SUM(json_extract(r.outputs,'$.verdict') IS NOT NULL),count(*),
COALESCE((SELECT r.outputs FROM tasks t JOIN results r ON `+publicReportOn+` WHERE t.context_id=c.id AND COALESCE(t.route,t.originator)=?1
  AND json_extract(r.outputs,'$.verdict') IS NOT NULL ORDER BY r.rowid DESC LIMIT 1),'')
`+scope+` AND r.outputs<>'{}' GROUP BY c.id ORDER BY MAX(r.rowid) DESC LIMIT ?4`, holder, workspaceID, contextID, limit+1)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	var out []ContextReports
	for rows.Next() {
		var c ContextReports
		var latest string
		if err := rows.Scan(&c.ContextID, &c.Closed, &c.Verdicts, &c.Typed, &latest); err != nil {
			return nil, 0, false, err
		}
		if latest != "" {
			c.Latest = &outputs.Typed{}
			if err := json.Unmarshal([]byte(latest), c.Latest); err != nil {
				return nil, 0, false, err
			}
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	if len(out) > limit {
		out, more = out[:limit], true
	}
	return out, rounds, more, nil
}

// IdleWorkspace is a workspace where holder has an open context and no
// open context has an open task of holder (openTask); ContextID is the
// newest such context of holder.
type IdleWorkspace struct {
	WorkspaceID, ContextID string
}

// The idle reads share one predicate (IdleWorkspace). idleHeld groups the open
// contexts by workspace and holder first, so that idleGroups tests each group
// once, however many contexts it has: id is the group's newest context. The
// tasks are read by context: by holder, each workspace would read the holder's
// whole history.
const (
	idleHeld = `WITH h AS MATERIALIZED (SELECT c.workspace_id ws,COALESCE(c.route,c.originator) holder,max(c.sequence) seq,c.id id
FROM contexts c WHERE c.closed=0 AND c.workspace_id IS NOT NULL`
	idleGroups = ` GROUP BY 1,2), i AS (SELECT * FROM h WHERE NOT EXISTS(SELECT 1 FROM contexts o CROSS JOIN tasks t INDEXED BY tasks_context ON t.context_id=o.id
  WHERE o.workspace_id=h.ws AND o.closed=0 AND COALESCE(t.route,t.originator)=h.holder AND ` + openTask + `))
`
	idleOfHolder = idleHeld + ` AND COALESCE(c.route,c.originator)=?1` + idleGroups

	idleHoldersSelect = idleHeld + idleGroups + `SELECT ws,holder,max(seq) FROM i GROUP BY ws`
	countIdleSelect   = idleOfHolder + `SELECT count(*) FROM i`
	idleSelect        = idleOfHolder + `SELECT ws,id FROM i ORDER BY seq DESC LIMIT ?2`
)

// IdleHolders reads every idle workspace (IdleWorkspace) with the holder of the
// newest context for whom it is idle, in one query.
func (s *Store) IdleHolders(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, idleHoldersSelect)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, holder string
		var seq int64
		if err := rows.Scan(&id, &holder, &seq); err != nil {
			return nil, err
		}
		out[id] = holder
	}
	return out, rows.Err()
}

// CountIdleWorkspaces counts holder's idle workspaces (IdleWorkspace).
func (s *Store) CountIdleWorkspaces(ctx context.Context, holder string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, countIdleSelect, holder).Scan(&n)
	return n, err
}

// IdleWorkspaces reads holder's idle workspaces, decided over the whole
// ledger, newest first by their newest context of holder: the newest limit,
// in context order, more when older ones are left out.
func (s *Store) IdleWorkspaces(ctx context.Context, holder string, limit int) (_ []IdleWorkspace, more bool, _ error) {
	rows, err := s.db.QueryContext(ctx, idleSelect, holder, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []IdleWorkspace
	for rows.Next() {
		var w IdleWorkspace
		if err := rows.Scan(&w.WorkspaceID, &w.ContextID); err != nil {
			return nil, false, err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more = len(out) > limit
	if more {
		out = out[:limit]
	}
	slices.Reverse(out)
	return out, more, nil
}

// WorkspaceRest is since when a workspace is at rest: the newest recorded
// time of its contexts, closed ones too, their tasks, turns and accepted reports. turn
// says that a turn in it has not ended, so it is not at rest.
func (s *Store) WorkspaceRest(ctx context.Context, id string) (since time.Time, turn bool, _ error) {
	open, _, err := openTurn(ctx, s.db, id)
	if err != nil {
		return time.Time{}, false, err
	}
	var at string
	if err := s.db.QueryRowContext(ctx, `WITH c AS (SELECT id,created_at FROM contexts WHERE workspace_id=?),
t AS (SELECT id,updated_at,context_id FROM tasks WHERE context_id IN (SELECT id FROM c))
SELECT COALESCE(max(at),'') FROM (SELECT created_at AS at FROM c UNION ALL SELECT updated_at FROM t
  UNION ALL SELECT max(a.created_at,COALESCE(a.ended_at,''),COALESCE(a.after_idle_at,'')) FROM attempts a JOIN t ON a.task_id=t.id
  UNION ALL SELECT COALESCE(r.accepted_at,'') FROM results r JOIN attempts a ON a.id=r.attempt_id JOIN t ON a.task_id=t.id
  UNION ALL SELECT COALESCE(p.accepted_at,'') FROM swarm_publications p JOIN t ON p.parent_task=t.id)`, id).Scan(&at); err != nil {
		return time.Time{}, false, err
	}
	since, err = time.Parse(time.RFC3339Nano, at)
	return since, open != "", err
}
