package task

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/cuejack/cuejack/internal/plan"
)

// Reads for the owner's status snapshot (status.md). Each is one bounded
// query, so a snapshot costs the same with hundreds of ended tasks.

// Bounds of a status snapshot.
const (
	// StatusRecent is how many ended tasks per context a snapshot shows
	// besides its open and delivered ones.
	StatusRecent = 5
	// MaxStatusTasks bounds the tasks of one snapshot.
	MaxStatusTasks = 500
	// statusTitle bounds the brief bytes read for a task's title.
	statusTitle = 512
	// statusLine bounds the bytes of a task's latest activity line.
	statusLine = 512
)

// WaitingWork is what waits on a session. In doubt a task counts: only one
// known to have ended does not, by the ledger's own rule (taskWaits), and one
// of a closed context.
type WaitingWork struct {
	// Tasks it originated, holds or executes, here or on a paired machine.
	Tasks int
	// Messages: notices not acknowledged, and owner's inputs not given yet.
	Messages int
}

// StatusWaitingWork counts what waits on each attached session, also outside
// the snapshot's task window. A delegation to a paired machine is open until
// that machine shows that the task and its current attempt ended (endUnknown),
// or the pairing ended (Forward.Ended). A closed context's tasks wait for
// nobody: they have ended, and a record that the host sent after the close
// (uncertain, an approval, a question) stays on its task and counts no more,
// as in StatusAttention. So no task of a closed context is read.
func (s *Store) StatusWaitingWork(ctx context.Context, handles []string) (map[string]WaitingWork, error) {
	out := map[string]WaitingWork{}
	if len(handles) == 0 {
		return out, nil
	}
	if len(handles) > MaxRoster {
		return nil, ErrInvalid
	}
	// The open tasks are read once, by context through tasks_context (CROSS
	// JOIN keeps contexts first: the ledger has no statistics), and grouped by
	// participant; UNION counts a task once for a session with several parts.
	rows, err := s.db.QueryContext(ctx, `WITH open AS MATERIALIZED (
  SELECT t.id,t.originator,COALESCE(t.route,t.originator) AS holder,
    (SELECT g.originator FROM agents g WHERE g.handle=c.assignee) AS worker FROM contexts c CROSS JOIN tasks t
  ON t.context_id=c.id AND `+taskWaits+` WHERE c.closed=0),
part AS (SELECT id,originator AS who FROM open UNION SELECT id,holder FROM open UNION SELECT id,worker FROM open),
held AS MATERIALIZED (SELECT who,count(*) AS n FROM part GROUP BY who)
SELECT a.handle,COALESCE((SELECT n FROM held WHERE who=a.originator),0)
+(SELECT count(*) FROM forwards f LEFT JOIN remote_tasks r ON r.forward_id=f.id
  WHERE f.originator=a.originator AND f.kind='delegate' AND f.state<>'refused'
  AND NOT EXISTS (SELECT 1 FROM machines m WHERE m.pairing_id=f.pairing_id AND m.state IN ('removed','revoked'))
  AND (COALESCE(r.detail->>'$.state','') NOT IN ('completed','failed','canceled','rejected') OR r.detail->>'$.reason'='`+ReasonOwnerResolution+`'
    OR (r.detail->>'$.attemptId'<>'' AND NOT EXISTS (SELECT 1 FROM json_each(r.detail,'$.attempts') x
      WHERE x.value->>'$.attemptId'=r.detail->>'$.attemptId' AND x.value->>'$.phase'<>'`+PhaseUncertain+`')))),
(SELECT count(*) FROM notices n WHERE n.originator=a.originator AND n.acked_at IS NULL AND n.superseded_at IS NULL)
+(SELECT count(*) FROM owner_inputs i WHERE i.originator=a.originator AND i.state='recorded')
FROM agents a WHERE a.kind='session' AND a.originator<>'' AND a.handle IN (SELECT value FROM json_each(?))`, jsonList(handles))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var handle string
		var w WaitingWork
		if err := rows.Scan(&handle, &w.Tasks, &w.Messages); err != nil {
			return nil, err
		}
		out[handle] = w
	}
	return out, rows.Err()
}

// stepLines bounds the timeline lines read back for a current step.
const stepLines = 50

// StatusSteps reads each context's current step line; a context with none is
// absent. One query whatever the number of contexts.
func (s *Store) StatusSteps(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > MaxRoster {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.context_id,COALESCE((SELECT l FROM
  (SELECT entry AS e,line AS l FROM activity WHERE attempt_id=t.current_attempt ORDER BY sequence DESC LIMIT ?2)
  WHERE json_extract(e,'$.kind')='tool' AND COALESCE(json_extract(e,'$.tool.title'),'')<>'' LIMIT 1),'')
FROM tasks t WHERE t.state='working' AND t.current_attempt IS NOT NULL AND t.context_id IN (SELECT value FROM json_each(?1))
ORDER BY t.sequence`, jsonList(ids), stepLines)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		// The newest working task of a context decides.
		if title == "" {
			delete(out, id)
		} else {
			out[id] = title
		}
	}
	return out, rows.Err()
}

// ContextSummary is what a status snapshot shows of an executor's context:
// what runs it, the settings that name its model and mode, and its
// workspace.
type ContextSummary struct {
	ID string
	// Originator is the binding of the session that delegated the context.
	Originator  string
	Profile     string
	Provider    string
	Options     Options
	Config      json.RawMessage
	Launch      *Launch
	Effective   map[string]string
	Closed      bool
	WorkspaceID string
}

// StatusContexts reads the contexts with the given ids, at most
// MaxRoster (the executors of one roster read).
func (s *Store) StatusContexts(ctx context.Context, ids []string) (map[string]ContextSummary, error) {
	out := map[string]ContextSummary{}
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > MaxRoster {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,c.originator,c.profile,c.provider,c.options,COALESCE(c.config,''),COALESCE(c.launch,''),c.adjust_effective,
c.closed,COALESCE(c.workspace_id,'') FROM contexts c WHERE c.id IN (SELECT value FROM json_each(?))`, jsonList(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c ContextSummary
		var options, config, launch, effective string
		if err := rows.Scan(&c.ID, &c.Originator, &c.Profile, &c.Provider, &options, &config, &launch, &effective, &c.Closed, &c.WorkspaceID); err != nil {
			return nil, err
		}
		if c.Options, c.Config, c.Launch, err = contextOptions(options, config, launch); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(effective), &c.Effective); err != nil {
			return nil, err
		}
		out[c.ID] = c
	}
	return out, rows.Err()
}

// WorkspaceUse is a workspace with the open contexts that use it.
type WorkspaceUse struct {
	Workspace
	Contexts []string
	// Seq is the workspace's rowid: its place in creation order. Rows are
	// never deleted or rebuilt, so it never changes.
	Seq int64
	// FirstTitle and Brief are those of the workspace's first task.
	FirstTitle string
	Brief      string
}

// StatusWorkspaces lists the workspaces neither removed nor closed, and the others
// that the given contexts name, each with the open contexts that use it,
// oldest first, at most MaxRoster.
func (s *Store) StatusWorkspaces(ctx context.Context, ids []string) ([]WorkspaceUse, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workspaceColumns+`,
COALESCE((SELECT group_concat(id) FROM (SELECT id FROM contexts WHERE workspace_id=w.id AND closed=0 ORDER BY sequence)),''),w.rowid,
COALESCE((SELECT t.title FROM tasks t JOIN contexts c ON c.id=t.context_id WHERE c.workspace_id=w.id ORDER BY t.sequence LIMIT 1),''),
COALESCE((SELECT t.brief FROM tasks t JOIN contexts c ON c.id=t.context_id WHERE c.workspace_id=w.id ORDER BY t.sequence LIMIT 1),'')
FROM workspaces w WHERE w.state NOT IN ('removed','closed') OR w.id IN (SELECT value FROM json_each(?)) ORDER BY w.rowid LIMIT ?`, jsonList(ids), MaxRoster)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkspaceUse{}
	for rows.Next() {
		var w WorkspaceUse
		var users string
		var err error
		if w.Workspace, err = scanWorkspace(rows, &users, &w.Seq, &w.FirstTitle, &w.Brief); err != nil {
			return nil, err
		}
		if users != "" {
			w.Contexts = strings.Split(users, ",")
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// StatusTask is one task of a status snapshot.
type StatusTask struct {
	Plan      *plan.Summary
	ID        string
	ContextID string
	// Assignee is the peer handle of a task in a peer context.
	Assignee string
	State    string
	Reason   string
	Accepted bool
	// Title is the task's title, and Brief the brief's first statusTitle
	// bytes.
	Title     string
	Brief     string
	CreatedAt string
	UpdatedAt string
	// LineAt and Line are the task's latest activity line, if any.
	LineAt string
	Line   string
	// Waiting says why a submitted task waits for its workspace or a working
	// one for its own background work (Background).
	Waiting    string
	Background *Background
	// AskedAt is the time of the task's oldest open ask.
	AskedAt string
	// Turn is the TurnNote of its current attempt.
	Turn string
	// Sends counts the messages its executor sent that the import bound to it.
	Sends int
	// Verdict is its current attempt's report's verdict, if it gave one; Phase
	// is that attempt's phase; Queued counts the messages that wait for its
	// next turn; WaitKind and WaitOn say what holds a task that waits for its
	// workspace.
	Verdict          string
	Phase            string
	Queued           int
	WaitKind, WaitOn string
	// Unresolved: its current turn has no known end, also after its report.
	Unresolved bool
	// Live: open, or completed with a current report not accepted.
	Live bool
	// Swarm and Member, on a swarm member's task, are its parent task and
	// its member name; SwarmTitle and SwarmBrief the parent's title and its
	// brief's first statusTitle bytes. Parent marks a swarm's parent task:
	// it has no agent, its members' rows show it.
	Swarm, Member, SwarmTitle, SwarmBrief string
	Parent                                bool
}

// liveTask matches a task t (with its current report r) that is open, or
// completed with a report not accepted.
const liveTask = `(t.state IN ('submitted','working','input-required') OR (t.state='completed' AND r.attempt_id IS NOT NULL AND r.accepted_at IS NULL))`

// StatusStoppedHolders reads the stopped sessions (end evidence, not
// forgotten) assigned a live task in a context not closed (any context with
// closed), whatever the task window holds: the status keeps them past their
// 24 hours. At most MaxRoster, the most recently registered first, as the
// roster keeps them.
func (s *Store) StatusStoppedHolders(ctx context.Context, closed bool) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.handle FROM contexts c CROSS JOIN tasks t ON t.context_id=c.id
LEFT JOIN results r ON `+currentReport+`
JOIN agents a ON a.handle=c.assignee AND a.kind='session' AND a.state='gone' AND a.forgotten=0
JOIN originators o ON o.id=a.originator AND COALESCE(o.released_at,'')<>''
WHERE (?1 OR c.closed=0) AND c.assignee<>'' AND `+liveTask+`
GROUP BY a.handle ORDER BY a.rowid DESC LIMIT ?2`, closed, MaxRoster)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// StatusTasks reads the tasks a snapshot shows, in contexts not closed
// (all contexts with closed): every open task, every completed one whose
// result is not accepted, and the StatusRecent latest of the others
// (ended and, if completed, accepted) of each context; open and delivered first, then newest first, at most
// MaxStatusTasks. more counts the tasks left out by that bound. One query
// reads them with their latest activity line and their count of sends.
func (s *Store) StatusTasks(ctx context.Context, closed bool) (_ []StatusTask, more int, _ error) {
	rows, err := s.db.QueryContext(ctx, `WITH base AS (
  SELECT t.sequence,t.id,t.context_id,COALESCE(c.assignee,'') AS assignee,t.state,COALESCE(t.reason,'') AS reason,
    r.accepted_at IS NOT NULL AS accepted,
    `+liveTask+` AS live,
    t.created_at,t.updated_at
  FROM contexts c CROSS JOIN tasks t ON t.context_id=c.id LEFT JOIN results r ON `+currentReport+`
  WHERE ?1 OR c.closed=0),
others AS (SELECT *,row_number() OVER (PARTITION BY context_id ORDER BY sequence DESC) AS n FROM base WHERE NOT live),
shown AS (SELECT sequence,id,context_id,assignee,state,reason,accepted,live,created_at,updated_at FROM base WHERE live
  UNION ALL SELECT sequence,id,context_id,assignee,state,reason,accepted,live,created_at,updated_at FROM others WHERE n<=?2),
page AS (SELECT * FROM shown ORDER BY live DESC, sequence DESC LIMIT ?3)
SELECT p.id,p.context_id,p.assignee,p.state,p.reason,p.accepted,t.title,substr(t.brief,1,?4),p.created_at,p.updated_at,
  COALESCE(l.at,''),COALESCE(substr(l.line,1,?5),''),COALESCE((SELECT phase FROM attempts WHERE id=t.current_attempt),''),
  (SELECT count(*) FROM events WHERE task_id=p.id AND kind IN (?6,?7)),(SELECT count(*) FROM shown),COALESCE(t.latest_plan,''),
  COALESCE((SELECT json_extract(r.outputs,'$.verdict') FROM results r WHERE `+currentReport+`),''),
  (SELECT count(*) FROM messages m WHERE m.task_id=p.id AND m.state='queued'),`+endUnknown+`,p.live,
  COALESCE(sm.parent_task,''),COALESCE(sm.name,''),COALESCE(pt.title,''),COALESCE(substr(pt.brief,1,?4),''),
  EXISTS(SELECT 1 FROM swarm_members x WHERE x.parent_task=p.id)
FROM page p LEFT JOIN swarm_members sm ON sm.context_id=p.context_id LEFT JOIN tasks pt ON pt.id=sm.parent_task JOIN tasks t ON t.id=p.id
LEFT JOIN activity l ON l.sequence=(SELECT max((SELECT max(sequence) FROM activity WHERE attempt_id=lx.id)) FROM attempts lx WHERE lx.task_id=p.id)
ORDER BY p.live DESC, p.sequence DESC`, closed, StatusRecent, MaxStatusTasks, statusTitle, statusLine, EventOriginatorSent, EventSiblingSent)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []StatusTask{}
	total := 0
	for rows.Next() {
		var t StatusTask
		var phase, latest string
		if err := rows.Scan(&t.ID, &t.ContextID, &t.Assignee, &t.State, &t.Reason, &t.Accepted, &t.Title, &t.Brief, &t.CreatedAt, &t.UpdatedAt,
			&t.LineAt, &t.Line, &phase, &t.Sends, &total, &latest, &t.Verdict, &t.Queued, &t.Unresolved, &t.Live, &t.Swarm, &t.Member, &t.SwarmTitle, &t.SwarmBrief, &t.Parent); err != nil {
			return nil, 0, err
		}
		if latest != "" {
			var p plan.Snapshot
			if err := json.Unmarshal([]byte(latest), &p); err != nil {
				return nil, 0, err
			}
			t.Plan = p.Summary()
		}
		t.Turn, t.Phase = TurnNote(t.State, phase), phase
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var open, notEnded []string
	for i := range out {
		if out[i].State == Working || out[i].State == InputRequired {
			open = append(open, out[i].ID)
		}
		if !Terminal(out[i].State) {
			notEnded = append(notEnded, out[i].ID)
		}
		if out[i].State != Submitted {
			continue
		}
		t, err := load(ctx, s.db, out[i].ID)
		if err != nil {
			return nil, 0, err
		}
		w, err := waitFor(ctx, s.db, t)
		if err != nil {
			return nil, 0, err
		}
		out[i].Waiting, out[i].WaitKind, out[i].WaitOn = w.Text, w.Kind, w.On
	}
	// The holds, in one query that heldSQL decides.
	waits, err := backgrounds(ctx, s.db, open)
	if err != nil {
		return nil, 0, err
	}
	// A routine's wait between runs.
	routines, err := routineWaits(ctx, s.db, open)
	if err != nil {
		return nil, 0, err
	}
	asks, err := openAsks(ctx, s.db, notEnded)
	if err != nil {
		return nil, 0, err
	}
	for i := range out {
		out[i].AskedAt = asks[out[i].ID]
		if b := waits[out[i].ID]; b != nil {
			out[i].Waiting, out[i].Background = waitingText(*b), b
		} else if h, ok := routines[out[i].ID]; ok {
			out[i].Waiting = h.line()
		}
	}
	return out, max(0, total-len(out)), nil
}

// Attention counts what waits for the owner in contexts not closed:
// approvals awaiting a decision, questions awaiting an answer, tasks waiting with no report or for owner
// resolution, and completed tasks whose result is not accepted. A closed
// context needs no attention: its orchestrator closed it on purpose, and
// approvals and uncertain work cannot wait in one.
type Attention struct {
	Approvals, Questions, NoReport, Uncertain, Delivered int
}

// StatusAttention counts the attention group in one query.
func (s *Store) StatusAttention(ctx context.Context) (Attention, error) {
	var a Attention
	err := s.db.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM approvals p JOIN tasks t ON t.id=p.task_id JOIN contexts c ON c.id=t.context_id
   WHERE p.state='pending' AND p.decision IS NULL AND c.closed=0),
  (SELECT count(*) FROM questions q JOIN tasks t ON t.id=q.task_id JOIN contexts c ON c.id=t.context_id
   WHERE q.state='pending' AND q.action IS NULL AND c.closed=0),
  COALESCE(SUM(t.state='input-required' AND t.reason='no-report'),0),
  COALESCE(SUM(t.state='input-required' AND t.reason='owner-resolution'),0),
  COALESCE(SUM(t.state='completed' AND r.attempt_id IS NOT NULL AND r.accepted_at IS NULL),0)
FROM contexts c CROSS JOIN tasks t ON t.context_id=c.id LEFT JOIN results r ON `+currentReport+`
WHERE c.closed=0`).Scan(&a.Approvals, &a.Questions, &a.NoReport, &a.Uncertain, &a.Delivered)
	return a, err
}

// StatusMark is a cheap mark of the ledger facts a status snapshot is built
// from. It leaves out activity lines (a streaming executor must not wake a
// status read; a viewer follows a task's lines with watch) and what moves on
// every poll or read, so building a snapshot does not move it. It is a hint to
// build again, not the snapshot's revision.
//
// It is read after each commit by each waiting status read, so it reads no
// table of the ledger: the connection's triggers count each change it watches
// (statusMarks) in a temporary table. That count sees only this connection's
// commits: a commit by any other connection (another store, a sqlite3 process)
// moves PRAGMA data_version of this connection, which the mark carries with
// the connection's identity. Such a commit moves the mark even when the status
// does not change; it never leaves a change out.
func (s *Store) StatusMark(ctx context.Context) (string, error) {
	var mark string
	err := s.db.QueryRowContext(ctx, `SELECT hex(id)||':'||(SELECT data_version FROM pragma_data_version())||'/'||status FROM temp.connection`).Scan(&mark)
	return mark, err
}

// NowLine is one item of what a task's current attempt does now: an agent
// message's text, or a tool call's kind with no title or input.
type NowLine struct {
	Sequence int64
	At       string
	// Kind is message or tool.
	Kind, Text, Tool string
}

// nowMessages bounds the message lines StatusNow reads per task.
const nowMessages = 3

// StatusNow reads, for each task, the newest messages (at most
// nowMessages, each the first entry of its message, newest first) and the
// newest tool call among the retained timeline of its current attempt; a
// task with neither is absent. One query whatever the number of tasks.
func (s *Store) StatusNow(ctx context.Context, ids []string) (map[string][]NowLine, error) {
	out := map[string][]NowLine{}
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > MaxStatusTasks {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `WITH lines AS (
  SELECT t.id AS task,l.sequence,COALESCE(l.at,'') AS at,json_extract(l.entry,'$.kind') AS kind,
    substr(COALESCE(json_extract(l.entry,'$.text'),''),1,1024) AS text,COALESCE(json_extract(l.entry,'$.tool.kind'),'') AS tool
  FROM tasks t JOIN activity l ON l.attempt_id=t.current_attempt
  WHERE t.id IN (SELECT value FROM json_each(?1)) AND l.entry IS NOT NULL
  AND ((json_extract(l.entry,'$.kind')='message' AND COALESCE(json_extract(l.entry,'$.cont'),0)=0) OR json_extract(l.entry,'$.kind')='tool')),
ranked AS (SELECT *,row_number() OVER (PARTITION BY task,kind ORDER BY sequence DESC) AS n FROM lines)
SELECT task,at,kind,text,tool FROM ranked WHERE (kind='message' AND n<=?2) OR (kind='tool' AND n=1) ORDER BY task,sequence DESC`, jsonList(ids), nowMessages)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var l NowLine
		if err := rows.Scan(&id, &l.At, &l.Kind, &l.Text, &l.Tool); err != nil {
			return nil, err
		}
		out[id] = append(out[id], l)
	}
	return out, rows.Err()
}

// StatusReplies reads, for each context, the start of the last message its
// executor wrote in its newest task's current attempt, within the attempt's
// newest stepLines lines; a context with none is absent. One query whatever
// the number of contexts.
func (s *Store) StatusReplies(ctx context.Context, ids []string) (map[string]NowLine, error) {
	out := map[string]NowLine{}
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > MaxRoster {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `WITH ended AS (
  SELECT c.value AS context,(SELECT current_attempt FROM tasks WHERE context_id=c.value AND current_attempt IS NOT NULL ORDER BY sequence DESC LIMIT 1) AS attempt FROM json_each(?1) c)
SELECT e.context,l.sequence,COALESCE(l.at,''),substr(COALESCE(json_extract(l.entry,'$.text'),''),1,1024) FROM ended e JOIN activity l ON l.sequence=(
  SELECT sequence FROM (SELECT sequence,entry FROM activity WHERE attempt_id=e.attempt ORDER BY sequence DESC LIMIT ?2)
  WHERE json_extract(entry,'$.kind')='message' AND COALESCE(json_extract(entry,'$.cont'),0)=0 LIMIT 1)`, jsonList(ids), stepLines)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		l := NowLine{Kind: "message"}
		if err := rows.Scan(&id, &l.Sequence, &l.At, &l.Text); err != nil {
			return nil, err
		}
		out[id] = l
	}
	return out, rows.Err()
}

// WorkspaceTask is one task of a workspace's chain.
type WorkspaceTask struct {
	// Originator is the task's context's originator.
	ID, ContextID, Originator, Profile, Title, Brief string
	State, Reason                                    string
	Accepted, Reported                               bool
	Verdict                                          string
	CreatedAt, UpdatedAt                             string
}

// ChainLimit bounds the tasks of one workspace's chain.
const ChainLimit = 24

// Chains are each workspace's tasks in delegation order, the newest
// ChainLimit; More counts the older ones left out and Before the verdicts of
// their reports, so labels of the retained tasks keep their round; Rounds
// counts every report with a verdict of a task there. Open counts, over every
// task of the workspace, those not ended and, in open contexts, those with a
// report, a failed one too, that nobody accepted. Each task's report is its public
// one (publicReportOn), and a swarm parent's acceptance is its
// publication's own. A swarm counts once, by its parent: its members'
// contexts are in none of these, closed or not.
type Chains struct {
	Tasks                      map[string][]WorkspaceTask
	More, Before, Rounds, Open map[string]int
}

// StatusChains reads the chains of the workspaces with the given ids: one
// query for the tasks and one for the rounds, whatever their number.
func (s *Store) StatusChains(ctx context.Context, ids []string) (Chains, error) {
	out := Chains{Tasks: map[string][]WorkspaceTask{}, More: map[string]int{}, Before: map[string]int{}, Rounds: map[string]int{}, Open: map[string]int{}}
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > MaxRoster {
		return Chains{}, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `WITH w AS (
  SELECT c.workspace_id AS ws,t.sequence,t.id,t.context_id,c.originator,c.profile,t.title,substr(t.brief,1,?2) AS brief,t.state,COALESCE(t.reason,'') AS reason,
    (CASE WHEN p.parent_task IS NULL THEN r.accepted_at ELSE p.accepted_at END) IS NOT NULL AS accepted,r.attempt_id IS NOT NULL AS reported,COALESCE(json_extract(r.outputs,'$.verdict'),'') AS verdict,
    t.created_at,t.updated_at,row_number() OVER (PARTITION BY c.workspace_id ORDER BY t.sequence DESC) AS n,
    count(*) OVER (PARTITION BY c.workspace_id) AS total,
    sum(t.state NOT IN ('`+Completed+`','`+Failed+`','`+Canceled+`','`+Rejected+`') OR (c.closed=0 AND r.attempt_id IS NOT NULL AND (CASE WHEN p.parent_task IS NULL THEN r.accepted_at ELSE p.accepted_at END) IS NULL))
      OVER (PARTITION BY c.workspace_id) AS open
  FROM tasks t JOIN contexts c ON c.id=t.context_id LEFT JOIN results r ON `+publicReportOn+`
    LEFT JOIN swarm_publications p ON p.parent_task=t.id
  WHERE c.workspace_id IN (SELECT value FROM json_each(?1)) AND NOT EXISTS (SELECT 1 FROM swarm_members x WHERE x.context_id=c.id)
),
cut AS (SELECT ws,count(*) AS before FROM w WHERE n>?3 AND verdict<>'' GROUP BY ws)
SELECT w.ws,id,context_id,originator,profile,title,brief,state,reason,accepted,reported,verdict,created_at,updated_at,total,COALESCE(cut.before,0),open
FROM w LEFT JOIN cut ON cut.ws=w.ws WHERE n<=?3 ORDER BY w.ws,sequence`,
		jsonList(ids), statusTitle, ChainLimit)
	if err != nil {
		return Chains{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var ws string
		var t WorkspaceTask
		var total, before, open int
		if err := rows.Scan(&ws, &t.ID, &t.ContextID, &t.Originator, &t.Profile, &t.Title, &t.Brief, &t.State, &t.Reason, &t.Accepted, &t.Reported, &t.Verdict,
			&t.CreatedAt, &t.UpdatedAt, &total, &before, &open); err != nil {
			return Chains{}, err
		}
		out.Tasks[ws] = append(out.Tasks[ws], t)
		out.More[ws], out.Before[ws], out.Open[ws] = max(0, total-ChainLimit), before, open
	}
	if err := rows.Err(); err != nil {
		return Chains{}, err
	}
	// Rounds count the tasks' public reports only (publicReportOn).
	counts, err := s.db.QueryContext(ctx, `SELECT c.workspace_id,count(*) FROM tasks t JOIN results r ON `+publicReportOn+` JOIN contexts c ON c.id=t.context_id
WHERE c.workspace_id IN (SELECT value FROM json_each(?)) AND json_extract(r.outputs,'$.verdict') IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM swarm_members x WHERE x.context_id=c.id) GROUP BY c.workspace_id`, jsonList(ids))
	if err != nil {
		return Chains{}, err
	}
	defer counts.Close()
	for counts.Next() {
		var ws string
		var n int
		if err := counts.Scan(&ws, &n); err != nil {
			return Chains{}, err
		}
		out.Rounds[ws] = n
	}
	return out, counts.Err()
}
