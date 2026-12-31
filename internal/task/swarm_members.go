package task

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// SwarmFrame is what a member's brief turn names of its swarm: the
// member's own name and role, the finalizer's name and the stored roster
// in order (each member's handle, provider, role and task with its
// state), never the open-sibling list.
type SwarmFrame struct {
	Name, Role string
	Finalizer  string
	Members    []Member
}

// memberParent is the parent task of a member context, "" for a context
// that is no member's.
func memberParent(ctx context.Context, q querier, contextID string) (string, error) {
	var parent string
	err := q.QueryRowContext(ctx, `SELECT parent_task FROM swarm_members WHERE context_id=?`, contextID).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return parent, err
}

// swarmFrame is the swarm framing of member context contextID of parent.
func swarmFrame(ctx context.Context, q querier, parent, contextID string) (*SwarmFrame, error) {
	f, err := swarmOf(ctx, q, parent)
	if err != nil || f == nil {
		return nil, err
	}
	out := &SwarmFrame{Members: f.Members}
	for _, m := range f.Members {
		if m.ContextID == contextID {
			out.Name, out.Role = m.Name, m.Role
		}
		if m.Finalizer {
			out.Finalizer = m.Name
		}
	}
	return out, nil
}

// swarmOpen reports whether a parent still takes member work: it has not
// ended, has no publication and no cancel request, and its finalizer's
// newest task has not ended (swarmStep ends the swarm then).
func swarmOpen(ctx context.Context, q querier, parent string) (bool, error) {
	var open bool
	err := q.QueryRowContext(ctx, `SELECT state NOT IN ('`+Completed+`','`+Failed+`','`+Canceled+`','`+Rejected+`') AND cancel_requested=0
AND NOT EXISTS(SELECT 1 FROM swarm_publications WHERE parent_task=tasks.id)
AND COALESCE((SELECT t.state FROM swarm_members m JOIN tasks t ON t.context_id=m.context_id WHERE m.parent_task=tasks.id AND m.finalizer=1
  ORDER BY t.sequence DESC LIMIT 1),'') IN ('submitted','working','input-required') FROM tasks WHERE id=?`, parent).Scan(&open)
	return open, notFound(err)
}

// memberTarget is a member a send goes to: its context and handle.
type memberTarget struct{ ContextID, Handle string }

// swarmTargetsSelect is a parent's other members (?2: the sender's
// context) that a send names (?3: all; ?4: a name or handle), with their
// executors' handles, in roster order.
const swarmTargetsSelect = `SELECT m.context_id,COALESCE(a.handle,'') FROM swarm_members m
LEFT JOIN agents a ON a.kind='executor' AND a.native_key=m.context_id
WHERE m.parent_task=?1 AND m.context_id<>?2 AND (?3 OR lower(m.name)=lower(?4) OR a.handle=?4) ORDER BY m.position`

// swarmTargets resolves a member's send target inside its swarm: a
// member's name (in any case) or handle, or MemberAll for every other
// member in roster order. No match is none.
func swarmTargets(ctx context.Context, q querier, parent, sender, to string) ([]memberTarget, error) {
	rows, err := q.QueryContext(ctx, swarmTargetsSelect, parent, sender, strings.EqualFold(to, MemberAll), to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []memberTarget
	for rows.Next() {
		var t memberTarget
		if err := rows.Scan(&t.ContextID, &t.Handle); err != nil {
			return nil, err
		}
		if t.Handle != "" {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

// HandInTo is the finalizer's name when contextID is a swarm member that
// is not the finalizer: it hands in by message, and its host refuses its
// task_done. "" for any other context.
func (s *Store) HandInTo(ctx context.Context, contextID string) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT f.name FROM swarm_members m JOIN swarm_members f ON f.parent_task=m.parent_task AND f.finalizer=1
WHERE m.context_id=? AND m.finalizer=0`, contextID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// requestFrom joins an executor request (approvals a, questions q: col is
// its task column) to its public task t: a member's parent, else its own
// task. The request's holder is t's, so the caller reads, decides and
// answers a member's requests on the parent; sm.parent_task names that
// parent.
func requestFrom(table, alias string) string {
	return table + ` ` + alias + ` JOIN tasks rt ON rt.id=` + alias + `.task_id LEFT JOIN swarm_members sm ON sm.context_id=rt.context_id
JOIN tasks t ON t.id=COALESCE(sm.parent_task,rt.id)`
}

var (
	approvalFrom = requestFrom("approvals", "a")
	questionFrom = requestFrom("questions", "q")
)

// publicNotice is the task and attempt a request's notice names: a
// member's parent and no attempt, else the task's own.
func publicNotice(ctx context.Context, q querier, taskID, attemptID string) (string, string, error) {
	var parent string
	err := q.QueryRowContext(ctx, `SELECT m.parent_task FROM tasks t JOIN swarm_members m ON m.context_id=t.context_id WHERE t.id=?`, taskID).Scan(&parent)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return taskID, attemptID, nil
	case err != nil:
		return "", "", err
	}
	return parent, "", nil
}
