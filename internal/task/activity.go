package task

import (
	"context"
	"database/sql"
	"encoding/json"
)

// Scope selects the tasks a timeline read covers: one task, or every task in
// a context.
type Scope struct {
	TaskID    string
	ContextID string
}

// scopeAttempts selects the ids of the scope's attempts: those of one task
// (?1) or of every task of a context (?2). A scope's lines are reached
// through its attempts and the index activity_attempt; activity has no index
// by task.
const scopeAttempts = `(SELECT id FROM attempts WHERE ?1<>'' AND task_id=?1
UNION ALL SELECT sx.id FROM tasks st JOIN attempts sx ON sx.task_id=st.id WHERE ?2<>'' AND st.context_id=?2)`

// scopeWhere limits activity a to the scope's lines.
const scopeWhere = `a.attempt_id IN ` + scopeAttempts

// scopeSequences selects, from the index alone, the sequences of the
// scope's lines; a caller adds its range, order and limit. Reading the
// lines by these sequences keeps the sort off the lines' content.
const scopeSequences = `SELECT a.sequence FROM activity a INDEXED BY activity_attempt WHERE ` + scopeWhere

// Line is one timeline entry. Sequence orders all lines and is the cursor of
// a watch.
type Line struct {
	Sequence  int64
	TaskID    string
	AttemptID string
	At        string
	Text      string
	// Tool is set on a tool call's line (its entry's kind is tool).
	Tool *LineTool
	// Part is set on a line of streamed text (its entry's kind is message
	// or thought).
	Part *LinePart
}

// LinePart is a part of a streamed message or thought: its kind, its text
// as the entry holds it (at most the entry's limit; not made safe), whether
// the entry left text out (textCut), and whether it continues the previous
// part's message (the entry's cont).
type LinePart struct {
	Kind string
	Text string
	Cut  bool
	Cont bool
}

// LineTool is what a watch needs to fold and show a tool call's lines: the
// call's id, its title (else its kind, as the line names it), the status the
// update carried (empty: unchanged), and whether it carried input. It is
// read from the line's transcript entry; lines without one have none.
type LineTool struct {
	ID     string
	Title  string
	Status string
	Input  bool
}

// toolHasInput is whether a tool line's call has an input: every reader asks this
// and host.EntryTool.HasInput, which name the entry's same fields.
const toolHasInput = `COALESCE(json_extract(a.entry,'$.tool.input'),json_extract(a.entry,'$.tool.command'),'')<>''`

// lineColumns selects a line, its tool call fields and its part from
// activity a.
const lineColumns = `a.sequence,a.task_id,a.attempt_id,a.at,a.line,
CASE WHEN json_extract(a.entry,'$.kind')='tool' THEN json_extract(a.entry,'$.tool.id') END,
coalesce(nullif(json_extract(a.entry,'$.tool.title'),''),json_extract(a.entry,'$.tool.kind'),''),
coalesce(json_extract(a.entry,'$.tool.status'),''),` + toolHasInput + `,
CASE WHEN json_extract(a.entry,'$.kind') IN ('message','thought') THEN json_extract(a.entry,'$.kind') ELSE '' END,
CASE WHEN json_extract(a.entry,'$.kind') IN ('message','thought') THEN coalesce(json_extract(a.entry,'$.text'),'') ELSE '' END,
coalesce(json_extract(a.entry,'$.textCut'),0)>0,coalesce(json_extract(a.entry,'$.cont'),0)=1`

func (s *Store) lines(ctx context.Context, query string, args ...any) ([]Line, error) {
	return readLines(ctx, s.db, query, args...)
}

func readLines(ctx context.Context, q querier, query string, args ...any) ([]Line, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Line{}
	for rows.Next() {
		var l Line
		var tool LineTool
		var part LinePart
		var id sql.NullString
		if err := rows.Scan(&l.Sequence, &l.TaskID, &l.AttemptID, &l.At, &l.Text, &id, &tool.Title, &tool.Status, &tool.Input,
			&part.Kind, &part.Text, &part.Cut, &part.Cont); err != nil {
			return nil, err
		}
		if id.String != "" {
			tool.ID = id.String
			l.Tool = &tool
		}
		if part.Kind != "" {
			l.Part = &part
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ActivityHead returns the sequence of the scope's newest line, or 0.
func (s *Store) ActivityHead(ctx context.Context, sc Scope) (int64, error) {
	return readActivityHead(ctx, s.db, sc)
}

func readActivityHead(ctx context.Context, q querier, sc Scope) (int64, error) {
	var head sql.NullInt64
	// One seek for each attempt of the scope.
	err := q.QueryRowContext(ctx, `SELECT max((SELECT max(sequence) FROM activity WHERE attempt_id=s.id)) FROM `+scopeAttempts+` AS s`,
		sc.TaskID, sc.ContextID).Scan(&head)
	return head.Int64, err
}

// ActivityAfter returns up to limit of the scope's lines after a sequence,
// oldest first.
func (s *Store) ActivityAfter(ctx context.Context, sc Scope, after int64, limit int) ([]Line, error) {
	return s.lines(ctx, `SELECT `+lineColumns+` FROM activity a WHERE a.sequence IN (`+scopeSequences+`
AND a.sequence>?3 ORDER BY a.sequence LIMIT ?4) ORDER BY a.sequence`, sc.TaskID, sc.ContextID, after, limit)
}

// ActivityCount counts the scope's lines after a sequence.
func (s *Store) ActivityCount(ctx context.Context, sc Scope, after int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM activity a INDEXED BY activity_attempt WHERE `+scopeWhere+` AND a.sequence>?3`, sc.TaskID, sc.ContextID, after).Scan(&n)
	return n, err
}

// ActivityTail returns the scope's last n lines up to a sequence, oldest
// first.
func (s *Store) ActivityTail(ctx context.Context, sc Scope, upTo int64, n int) ([]Line, error) {
	return readActivityTail(ctx, s.db, sc, upTo, n)
}

func readActivityTail(ctx context.Context, q querier, sc Scope, upTo int64, n int) ([]Line, error) {
	return readLines(ctx, q, `SELECT `+lineColumns+` FROM activity a WHERE a.sequence IN (`+scopeSequences+`
AND a.sequence<=?3 ORDER BY a.sequence DESC LIMIT ?4) ORDER BY a.sequence`, sc.TaskID, sc.ContextID, upTo, n)
}

// StoredEntry is a timeline line's transcript entry: the host's JSON (empty
// for a line imported before entries were kept), and the approval the line
// concerns with who decided it (agent or owner), if anyone has.
type StoredEntry struct {
	Entry      string
	ApprovalID string
	DecidedBy  string
}

// ActivityEntries returns the transcript entries of the scope's lines in
// (after, upTo] while their running size stays within budget bytes, counted
// from the oldest line, or from the newest with newest set (a snapshot
// keeps the most recent). A line without an entry counts its text.
func (s *Store) ActivityEntries(ctx context.Context, sc Scope, after, upTo int64, budget int, newest bool) (map[int64]StoredEntry, error) {
	order := "ASC"
	if newest {
		order = "DESC"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sequence,entry,approval_id,decided_by FROM (
SELECT a.sequence,COALESCE(a.entry,'') AS entry,COALESCE(a.approval_id,'') AS approval_id,COALESCE(p.decided_by,'') AS decided_by,
  sum(length(CAST(COALESCE(a.entry,a.line) AS BLOB))) OVER (ORDER BY a.sequence `+order+`) AS total
FROM activity a INDEXED BY activity_attempt LEFT JOIN approvals p ON p.id=a.approval_id WHERE `+scopeWhere+` AND a.sequence>?3 AND a.sequence<=?4)
WHERE total<=?5`, sc.TaskID, sc.ContextID, after, upTo, budget)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]StoredEntry{}
	for rows.Next() {
		var seq int64
		var e StoredEntry
		if err := rows.Scan(&seq, &e.Entry, &e.ApprovalID, &e.DecidedBy); err != nil {
			return nil, err
		}
		out[seq] = e
	}
	return out, rows.Err()
}

// ContextClosed reports whether a context was closed.
func (s *Store) ContextClosed(ctx context.Context, id string) (bool, error) {
	var closed bool
	err := s.db.QueryRowContext(ctx, `SELECT closed FROM contexts WHERE id=?`, id).Scan(&closed)
	return closed, notFound(err)
}

// TaskStatus is the part of a task a watch shows.
type TaskStatus struct {
	ID              string
	State           string
	Reason          string
	CancelRequested bool
	Generation      int64
	AttemptID       string
	Outcome         string
	Summary         string // at most 1 KiB of the current report's summary
	// HostUnreachable is the session condition's reason, on a task that is
	// not terminal.
	HostUnreachable string
	// OptionFacts are the context's, with Call the task's own.
	OptionFacts
	// Turn is the TurnNote of its current attempt.
	Turn string
}

// ScopeStatuses reads the statuses of the scope's tasks a watch shows, oldest
// first: every task that is working or waiting for input, and the limit most
// recently updated others, so the running task is never left out and a task
// that just changed is in the window. more reports that tasks were left out.
func (s *Store) ScopeStatuses(ctx context.Context, sc Scope, limit int) (_ []TaskStatus, more bool, _ error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.state,COALESCE(t.reason,''),t.cancel_requested,t.generation,COALESCE(t.current_attempt,''),
COALESCE(r.outcome,''),substr(COALESCE(r.summary,''),1,1024),
COALESCE(CASE WHEN t.state IN ('submitted','working','input-required') THEN s.unreachable END,''),
t.options,c.options,COALESCE(c.config,''),COALESCE(c.launch,''),c.adjust,c.adjust_effective,c.adjust_unverified,
COALESCE((SELECT a.settings FROM attempts a WHERE a.task_id=t.id AND a.settings IS NOT NULL ORDER BY a.sequence DESC LIMIT 1),''),
COALESCE((SELECT a.phase FROM attempts a WHERE a.id=t.current_attempt),''),
COALESCE((SELECT f.id FROM tasks f WHERE f.context_id=t.context_id ORDER BY f.sequence LIMIT 1),''),
COALESCE((SELECT json_extract(x.config,'$.leftOut') FROM sessions x WHERE x.context_id=c.id AND json_valid(x.config)),'')
FROM tasks t LEFT JOIN results r ON `+currentReport+` LEFT JOIN sessions s ON s.context_id=t.context_id
JOIN contexts c ON c.id=t.context_id
WHERE ((?1<>'' AND t.id=?1) OR (?2<>'' AND t.context_id=?2))
  AND (t.state IN ('working','input-required') OR t.id IN (SELECT id FROM tasks
       WHERE (?1<>'' AND id=?1) OR (?2<>'' AND context_id=?2) ORDER BY julianday(updated_at) DESC, sequence DESC LIMIT ?3))
ORDER BY t.sequence`, sc.TaskID, sc.ContextID, limit)
	if err != nil {
		return nil, false, err
	}
	var out []TaskStatus
	for rows.Next() {
		var t TaskStatus
		var call, options, config, launch, adjust, effective, unverified, ran, phase, launchTask, leftOut string
		err := rows.Scan(&t.ID, &t.State, &t.Reason, &t.CancelRequested, &t.Generation, &t.AttemptID, &t.Outcome, &t.Summary, &t.HostUnreachable,
			&call, &options, &config, &launch, &adjust, &effective, &unverified, &ran, &phase, &launchTask, &leftOut)
		t.Turn = TurnNote(t.State, phase)
		var c Options
		if err == nil {
			err = json.Unmarshal([]byte(call), &c)
		}
		if err == nil {
			t.OptionFacts, err = optionFacts(t.ID, launchTask, c, options, config, launch, adjust, effective, unverified, ran)
			t.OptionFacts.LeftOut = rawOrNil(leftOut)
		}
		if err != nil {
			rows.Close()
			return nil, false, err
		}
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	var total int
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE (?1<>'' AND id=?1) OR (?2<>'' AND context_id=?2)`, sc.TaskID, sc.ContextID).Scan(&total)
	return out, total > len(out), err
}

// Holder returns who holds the originator role of the scope's task or
// context (its route, else its originator); ErrNotFound when it does not
// exist.
func (s *Store) Holder(ctx context.Context, sc Scope) (string, error) {
	var holder string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(route,originator) FROM tasks WHERE ?1<>'' AND id=?1
UNION ALL SELECT COALESCE(route,originator) FROM contexts WHERE ?1='' AND ?2<>'' AND id=?2`, sc.TaskID, sc.ContextID).Scan(&holder)
	return holder, notFound(err)
}

// ActivityRetention is how many timeline lines are kept per attempt.
const ActivityRetention = activityRetention

// ConversationAttempt is an attempt of a context with kept timeline lines:
// its first and last kept sequence and how many lines are kept.
type ConversationAttempt struct {
	ID        string
	ContextID string
	TaskID    string
	// Brief is the start of the task's brief when the attempt's turn is the
	// brief, "" when it carries messages only.
	Brief string
	First int64
	Last  int64
	Count int
}

// ConversationAttempts returns up to n attempts of a context whose kept
// lines start below before (0: any), newest first. Attempts of a context run
// one after another, so their kept lines do not interleave.
func (s *Store) ConversationAttempts(ctx context.Context, contextID string, before int64, n int) ([]ConversationAttempt, error) {
	return s.conversationAttempts(ctx, contextID, `AND (?2=0 OR first<?2) ORDER BY last DESC LIMIT ?3`, before, n)
}

// ConversationAttemptsAfter returns up to n attempts of a context with kept
// lines after a sequence, oldest first.
func (s *Store) ConversationAttemptsAfter(ctx context.Context, contextID string, after int64, n int) ([]ConversationAttempt, error) {
	return s.conversationAttempts(ctx, contextID, `AND last>?2 ORDER BY last LIMIT ?3`, after, n)
}

func (s *Store) conversationAttempts(ctx context.Context, contextID, tail string, from int64, n int) ([]ConversationAttempt, error) {
	// Each attempt's first and last line are one seek; its count reads its
	// index entries, at most the kept lines of an attempt.
	rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,brief,first,last,n FROM (SELECT x.id,x.task_id,
  CASE WHEN x.message_id IS NULL THEN substr(t.brief,1,1024) ELSE '' END AS brief,
  (SELECT min(sequence) FROM activity WHERE attempt_id=x.id) AS first,
  (SELECT max(sequence) FROM activity WHERE attempt_id=x.id) AS last,
  (SELECT count(*) FROM activity INDEXED BY activity_attempt WHERE attempt_id=x.id) AS n
FROM tasks t JOIN attempts x ON x.task_id=t.id WHERE t.context_id=?1) WHERE first IS NOT NULL `+tail, contextID, from, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConversationAttempt
	for rows.Next() {
		c := ConversationAttempt{ContextID: contextID}
		if err := rows.Scan(&c.ID, &c.TaskID, &c.Brief, &c.First, &c.Last, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ConversationLine is a kept timeline line for a conversation: its entry
// without a tool's input and output (Input and Output say whether it had
// them), and the approval it concerns with that approval's state and
// decision now.
type ConversationLine struct {
	Sequence      int64
	TaskID        string
	At            string
	Text          string
	Entry         string
	Input         bool
	Output        bool
	ApprovalID    string
	ApprovalState string
	Decision      string
	DecidedBy     string
}

// AttemptLines returns an attempt's kept lines up to a sequence (0: all),
// oldest first: at most 200, each entry without tool input, output and diffs, so a
// read stays bounded.
func (s *Store) AttemptLines(ctx context.Context, attemptID string, upTo int64) ([]ConversationLine, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.sequence,a.task_id,COALESCE(a.at,''),a.line,
CASE WHEN json_valid(a.entry) THEN json_remove(a.entry,'$.tool.input','$.tool.command','$.tool.output','$.tool.edit.diffs') ELSE '' END,
CASE WHEN json_valid(a.entry) THEN `+toolHasInput+` ELSE 0 END,
CASE WHEN json_valid(a.entry) THEN COALESCE(json_extract(a.entry,'$.tool.output'),'')<>'' ELSE 0 END,
COALESCE(a.approval_id,''),COALESCE(p.state,''),COALESCE(p.decision,''),COALESCE(p.decided_by,'')
FROM activity a LEFT JOIN approvals p ON p.id=a.approval_id WHERE a.attempt_id=?1 AND (?2=0 OR a.sequence<=?2) ORDER BY a.sequence`,
		attemptID, upTo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConversationLine
	for rows.Next() {
		var l ConversationLine
		if err := rows.Scan(&l.Sequence, &l.TaskID, &l.At, &l.Text, &l.Entry, &l.Input, &l.Output, &l.ApprovalID, &l.ApprovalState,
			&l.Decision, &l.DecidedBy); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ToolEntries returns the full entries of a tool item, oldest first: the
// kept tool line at a sequence in a context and its attempt's later lines
// for the same call. None when that line is not a kept tool line.
func (s *Store) ToolEntries(ctx context.Context, contextID string, sequence int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `WITH first AS (SELECT a.attempt_id,COALESCE(json_extract(a.entry,'$.tool.id'),'') AS call FROM activity a
WHERE a.sequence=?2 AND a.task_id IN (SELECT id FROM tasks WHERE context_id=?1) AND json_valid(a.entry) AND json_extract(a.entry,'$.kind')='tool')
SELECT a.entry FROM activity a JOIN first f ON a.attempt_id=f.attempt_id WHERE a.sequence>=?2 AND json_valid(a.entry)
AND json_extract(a.entry,'$.kind')='tool' AND (a.sequence=?2 OR (f.call<>'' AND json_extract(a.entry,'$.tool.id')=f.call)) ORDER BY a.sequence`,
		contextID, sequence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ActivityTimes maps each of taskIDs to the recorded time of its newest
// activity line, by sequence; a task without a line, or whose newest line has
// no time, is absent. It reaches the lines through the task's attempts
// (attempts_task) and activity_attempt, as StatusTasks does. At most one
// page of task ids is read at once.
func (s *Store) ActivityTimes(ctx context.Context, taskIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	if len(taskIDs) > pageSize {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT j.value,l.at FROM json_each(?1) j
JOIN activity l ON l.sequence=(SELECT max((SELECT max(sequence) FROM activity INDEXED BY activity_attempt WHERE attempt_id=x.id))
  FROM attempts x WHERE x.task_id=j.value)
WHERE l.at<>''`, jsonList(taskIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}
