package task

import (
	"context"
)

// MaxMemberRequests bounds the pending requests read for swarm members
// at once; a member whose request is past it has an unknown wait.
const MaxMemberRequests = 1024

// MemberRequests are the pending approvals and questions of given
// tasks, oldest first, read by their task ids, apart from any list page:
// at most MaxMemberRequests together. Unresolved are the tasks among them
// whose current turn has no known end.
type MemberRequests struct {
	Approvals  []Approval
	Questions  []Question
	Unresolved []UnresolvedTask
	// Cut: the read reached its limit, so any task can have a request that is
	// not here.
	Cut bool
}

// UnresolvedTask is a task that waits for the owner's resolution, and since
// when.
type UnresolvedTask struct{ TaskID, Since, Close string }

// RequestRows are requests read by their ids: approvals without the
// executor's request (RequestBytes has its size), questions without their
// request and secret. One that is not there could not be read.
type RequestRows struct {
	Approvals map[string]Approval
	Questions map[string]Question
}

// RequestRowsOf reads the given requests, one statement for each kind that has
// an id. After a failure it keeps the rows it has read.
func (s *Store) RequestRowsOf(ctx context.Context, approvals, questions []string) RequestRows {
	return RequestRows{
		Approvals: rowsByID(ctx, s.db, `SELECT `+approvalListColumns+` FROM `+approvalFrom+` WHERE a.id IN (SELECT value FROM json_each(?))`,
			approvals, scanApproval, func(a Approval) string { return a.ID }),
		Questions: rowsByID(ctx, s.db, `SELECT `+questionListColumns+` FROM `+questionFrom+` WHERE q.id IN (SELECT value FROM json_each(?))`,
			questions, scanQuestion, func(q Question) string { return q.ID }),
	}
}

func rowsByID[T any](ctx context.Context, q querier, query string, ids []string, scan func(scanner) (T, error), id func(T) string) map[string]T {
	out := map[string]T{}
	if len(ids) == 0 {
		return out
	}
	rows, err := q.QueryContext(ctx, query, jsonList(ids))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		if x, err := scan(rows); err == nil {
			out[id(x)] = x
		}
	}
	return out
}

// MemberRequestsOf reads the pending requests of the given member tasks.
func (s *Store) MemberRequestsOf(ctx context.Context, taskIDs []string) (MemberRequests, error) {
	out := MemberRequests{Approvals: []Approval{}, Questions: []Question{}}
	if len(taskIDs) == 0 {
		return out, nil
	}
	list := jsonList(taskIDs)
	rows, err := s.db.QueryContext(ctx, `SELECT `+approvalListColumns+` FROM `+approvalFrom+`
WHERE a.task_id IN (SELECT value FROM json_each(?)) AND a.state='pending' AND a.decision IS NULL ORDER BY a.sequence LIMIT ?`, list, MaxMemberRequests)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			rows.Close()
			return out, err
		}
		out.Approvals = append(out.Approvals, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT `+questionListColumns+` FROM `+questionFrom+`
WHERE q.task_id IN (SELECT value FROM json_each(?)) AND q.state='pending' AND q.action IS NULL ORDER BY q.sequence LIMIT ?`,
		list, MaxMemberRequests-len(out.Approvals))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		x, err := scanQuestion(rows)
		if err != nil {
			return out, err
		}
		out.Questions = append(out.Questions, x)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Cut = len(out.Approvals)+len(out.Questions) == MaxMemberRequests
	open, err := s.db.QueryContext(ctx, `SELECT t.id,t.updated_at,CASE WHEN c.assignee IS NULL THEN '' ELSE c.id END
FROM json_each(?) l CROSS JOIN tasks t ON t.id=l.value JOIN contexts c ON c.id=t.context_id WHERE `+endUnknown, list)
	if err != nil {
		return out, err
	}
	defer open.Close()
	for open.Next() {
		var u UnresolvedTask
		if err := open.Scan(&u.TaskID, &u.Since, &u.Close); err != nil {
			return out, err
		}
		out.Unresolved = append(out.Unresolved, u)
	}
	return out, open.Err()
}

// PublicNeeds is what decides whom the tasks an agent lists wait for, over
// every open request of a task and of its swarm's members, none left out.
// It holds one request for each way they can stand, the oldest: of the
// approvals an agent can decide the one whose window ends first. TaskID is the
// listed task; Unresolved has its longest wait for a resolution, its members'
// included. Counts is how many open requests each task has, those resolutions
// included. A request whose session closes
// or is closed is none of these, as nobody can answer it any more: Ending
// names the tasks that have one.
type PublicNeeds struct {
	MemberRequests
	Counts map[string]int
	Ending map[string]bool
}

// PublicNeedsOf reads the needs of the given tasks in one statement; an
// error means none of it is known. It goes from the tasks to their members and
// to their requests, each by its index, so other tasks' requests cost
// nothing (CROSS JOIN fixes that order). A context has one session, so a
// task's requests end together.
func (s *Store) PublicNeedsOf(ctx context.Context, taskIDs []string) (PublicNeeds, error) {
	out := PublicNeeds{Counts: map[string]int{}, Ending: map[string]bool{}}
	rows, err := s.db.QueryContext(ctx, `WITH listed AS MATERIALIZED (SELECT t.id,COALESCE(t.route,t.originator) AS who,t.context_id AS context FROM json_each(?) l CROSS JOIN tasks t ON t.id=l.value),
owned AS (SELECT id,who,id AS own,context FROM listed
  UNION ALL SELECT listed.id,who,rt.id,rt.context_id FROM listed CROSS JOIN swarm_members sm ON sm.parent_task=listed.id CROSS JOIN tasks rt ON rt.context_id=sm.context_id),
worked AS MATERIALIZED (SELECT id,who,own,EXISTS(SELECT 1 FROM sessions s WHERE s.context_id=context AND s.state IN ('closing','closed')) AS ending FROM owned)
SELECT 'approval',w.id,w.who,oa.id,MIN(oa.created_at),`+noAgentDecides+` AS fact,'',COUNT(*),w.ending
FROM worked w CROSS JOIN approvals oa ON oa.task_id=w.own WHERE oa.state='pending' AND oa.decision IS NULL GROUP BY w.id,fact,w.ending
UNION ALL SELECT 'question',w.id,'',q.id,MIN(q.created_at),q.escalated,q.mode,COUNT(*),w.ending
FROM worked w CROSS JOIN questions q ON q.task_id=w.own WHERE q.state='pending' AND q.action IS NULL GROUP BY w.id,q.escalated,q.mode,w.ending
UNION ALL SELECT 'unresolved',w.id,'','',MIN(t.updated_at),0,'',COUNT(*),0
FROM worked w CROSS JOIN tasks t ON t.id=w.own WHERE `+endUnknown+` GROUP BY w.id`, jsonList(taskIDs))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, id, originator, request, at, text string
		var fact, ending bool
		var count int
		if err := rows.Scan(&kind, &id, &originator, &request, &at, &fact, &text, &count, &ending); err != nil {
			return PublicNeeds{}, err
		}
		if ending {
			out.Ending[id] = true
			continue
		}
		switch kind {
		case "approval":
			out.Approvals = append(out.Approvals, Approval{TaskID: id, Originator: originator, ID: request, CreatedAt: at, OwnerOnly: fact})
		case "question":
			out.Questions = append(out.Questions, Question{TaskID: id, ID: request, CreatedAt: at, Mode: text, Escalated: fact})
		case "unresolved":
			out.Unresolved = append(out.Unresolved, UnresolvedTask{TaskID: id, Since: at})
		}
		out.Counts[id] += count
	}
	if err := rows.Err(); err != nil {
		return PublicNeeds{}, err
	}
	return out, nil
}
