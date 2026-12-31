package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// An executor waiting on its own background work is still working. The
// host journals what the harness reports as whole wakes records
// (host-wakes.md); the ledger keeps the session's last one and decides what
// it means for the task whose idle attempt is the session's last turn.

// ObsWakes is a host wakes record.
const ObsWakes = "wakes"

// Cycle edges, as the host journals them.
const (
	CycleRunning = "running"
	CycleIdle    = "idle"
)

// DefaultWaitGrace is how long after the latest declared end a wait holds
// before the task is no-report (rule 5): the runtime's minute steps and its
// expiry notification.
const DefaultWaitGrace = 2 * time.Minute

// Wake is one record that the session will be woken: its kind (shell,
// monitor, agent, workflow, task, wakeup), label, when the host first saw
// it, the end the agent declared ("" when none) and whether the work ended
// and its notification is still owed. Times are RFC 3339 in UTC.
type Wake struct {
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
	Since string `json:"since"`
	Due   string `json:"due,omitempty"`
	Ended bool   `json:"ended,omitempty"`
}

// ObservedWakes is a wakes record: the whole state, never a delta. Omitted
// counts the wakes the record left out; Reason says why the host cleared
// them itself.
type ObservedWakes struct {
	Wakes   []Wake `json:"wakes,omitempty"`
	Omitted int    `json:"omitted,omitempty"`
	Cycle   string `json:"cycle,omitempty"`
	CycleAt string `json:"cycleAt,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func (w ObservedWakes) zero() bool { return len(w.Wakes) == 0 && w.Omitted == 0 && w.Cycle == "" }

// Background is a working task's wait for its own background work: the
// session's wakes and, while it runs a cycle it started by itself, since
// when. Since is the oldest of them, for the wait's age.
type Background struct {
	Since        string
	RunningSince string
	Wakes        []Wake
	Omitted      int
}

func sessionWakes(ctx context.Context, q querier, sessionID string) (ObservedWakes, error) {
	var w ObservedWakes
	var raw sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT wakes FROM sessions WHERE id=?`, sessionID).Scan(&raw); err != nil {
		return w, notFound(err)
	}
	if !raw.Valid {
		return w, nil
	}
	return w, json.Unmarshal([]byte(raw.String), &w)
}

// lastTurn is the session's attempt that the host prompted last, or nil.
func lastTurn(ctx context.Context, tx *sql.Tx, sessionID string) (*Attempt, error) {
	a, err := scanAttempt(tx.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE session_id=? AND host_turn IS NOT NULL
ORDER BY host_turn DESC LIMIT 1`, sessionID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return &a, err
}

// heldSQL says, for a task t whose current attempt a ran in session s, that
// the session's own work holds t after a ended idle: t is working, or
// input-required for an approval or a question of a cycle, and a cycle the
// session started runs, an input of it waits, or the session holds a wake. It
// is the one definition of a background hold: the session (NextAttempt,
// sessionBusy), the workspace, the executor's status and the views use it.
const heldSQL = `a.idle=1 AND (t.state='working' OR (t.state='input-required' AND t.reason IN ('approval','question')))
AND (` + liveSQL + ` OR COALESCE(json_array_length(s.wakes,'$.wakes'),0)>0 OR COALESCE(json_extract(s.wakes,'$.omitted'),0)>0)`

// liveSQL says that a held task's session runs its own work now: a cycle
// it started, or an approval or question of it that waits.
const liveSQL = `(s.cycle_since IS NOT NULL OR t.state='input-required')`

// hold is the task that holds a session by its background work, and
// whether that work runs now (live).
type hold struct {
	taskID string
	live   bool
}

// holderIn is the context's task held by its session's background work.
func holderIn(ctx context.Context, q querier, contextID string) (hold, error) {
	var h hold
	err := q.QueryRowContext(ctx, `SELECT t.id,`+liveSQL+` FROM tasks t JOIN attempts a ON a.id=t.current_attempt JOIN sessions s ON s.id=a.session_id
WHERE t.context_id=? AND `+heldSQL+` LIMIT 1`, contextID).Scan(&h.taskID, &h.live)
	if errors.Is(err, sql.ErrNoRows) {
		return hold{}, nil
	}
	return h, err
}

// waiter is the task that a's turn end left waiting or no-report and that
// the session's own work can still change: a governs it and ended idle. It
// may wait for an approval or a question of a cycle meanwhile. nil
// otherwise.
func waiter(ctx context.Context, tx *sql.Tx, a *Attempt) (*Task, error) {
	if a == nil || !a.Idle {
		return nil, nil
	}
	t, err := current(ctx, tx, *a)
	if err != nil || t == nil {
		return nil, err
	}
	switch {
	case t.State == Working, t.Reason == ReasonNoReport, t.Reason == ReasonApproval, t.Reason == ReasonQuestion:
		return t, nil
	}
	return nil, nil
}

// importWakes stores the session's wakes record and applies what it
// changes for the task its last turn left (rules 2, 3, 4 and 7). Edges are
// told apart in the harness's own order: a running edge after the prompt's
// own idle edge, or after its idle record, is a cycle the session started
// by itself, even when it comes before that record; a running or idle edge
// inside the prompt is the prompt's.
func importWakes(ctx context.Context, tx *sql.Tx, sessionID string, o Observation) error {
	if o.Wakes == nil {
		return ErrInvalid
	}
	w := *o.Wakes
	prev, err := sessionWakes(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	var raw any
	if !w.zero() {
		b, err := json.Marshal(w)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET wakes=? WHERE id=?`, raw, sessionID); err != nil {
		return err
	}
	a, err := lastTurn(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	// The cycle is the session's, as its wakes are: a prompt admitted
	// while it runs does not end it (it emits no second running edge).
	var since, last sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT cycle_since,edge FROM sessions WHERE id=?`, sessionID).Scan(&since, &last); err != nil {
		return err
	}
	edge := w.Cycle != "" && (w.Cycle != prev.Cycle || w.CycleAt != prev.CycleAt)
	cleared := w.zero() && w.Reason != "" // the host cleared them: no cycle runs
	self := edge && w.Cycle == CycleRunning && a != nil && (a.Idle || last.String == CycleIdle)
	ran := since.Valid && ((edge && w.Cycle == CycleIdle) || cleared)
	switch {
	case self:
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET edge=?,cycle_since=? WHERE id=?`, w.Cycle, ledgerText(w.CycleAt), sessionID)
	case edge || cleared:
		next := since
		if !next.Valid || w.Cycle != CycleRunning {
			next = sql.NullString{}
		}
		var e any
		if w.Cycle != "" {
			e = w.Cycle
		}
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET edge=?,cycle_since=? WHERE id=?`, e, next, sessionID)
	}
	if err != nil || a == nil || !a.Idle {
		return err // the prompt's turn has not ended: its idle record decides (waits)
	}
	t, err := waiter(ctx, tx, a)
	if err != nil || t == nil {
		return err
	}
	if self {
		// No new attempt was made since the turn ended: the task works
		// again (rules 2 and 7).
		if t.Reason == ReasonNoReport {
			if err := setState(ctx, tx, t.ID, Working, ""); err != nil {
				return err
			}
			if err := supersede(ctx, tx, t.ID, NoticeIdle); err != nil {
				return err
			}
		}
		return event(ctx, tx, t.ID, a.ID, "attempt.cycle.running", "")
	}
	if since.Valid && !ran {
		return nil // the cycle still runs
	}
	if ran {
		if err := event(ctx, tx, t.ID, a.ID, eventCycleIdle, ""); err != nil {
			return err
		}
	}
	if t.CancelRequested && t.State == Working {
		// The cycle a cancel waited for ended.
		return canceled(ctx, tx, t.ID, a.ID)
	}
	if t.State != Working || len(w.Wakes) > 0 || w.Omitted > 0 {
		return nil // still waiting (rule 3), no-report already, or input-required
	}
	// Nothing can wake the session now.
	lead, err := waitLead(ctx, tx, a.ID)
	if err != nil {
		return err
	}
	detail := lead
	switch {
	case w.Reason != "":
		// The host cleared the wakes: their process is gone.
		detail += " Its background work cannot wake it: " + strings.TrimRight(w.Reason, ".") + "."
	case !ran:
		detail += " Its background work ended."
	}
	detail += " " + IdleMessage
	return waitEnded(ctx, tx, t.ID, a.ID, fmt.Sprintf("idle:%s:%d", a.ID, o.Seq), detail)
}

// eventCycleIdle marks the end of a cycle the session started on its own
// after the attempt's turn ended idle.
const eventCycleIdle = "attempt.cycle.idle"

// waitLead is how the end of the attempt's background wait starts: the
// outcome of the session's last turn that ended. Once a cycle the session
// started on its own has ended (eventCycleIdle) that is the cycle, which
// has no refusal of its own; before, it is the attempt's prompt turn, a
// refusal kept (idleLead). The refused fact is the prompt turn's, never
// the wait's.
func waitLead(ctx context.Context, tx *sql.Tx, attemptID string) (string, error) {
	var refused, cycled bool
	var harnessErr string
	err := tx.QueryRowContext(ctx, `SELECT refused,harness_error,EXISTS(SELECT 1 FROM events WHERE task_id=attempts.task_id AND attempt_id=attempts.id AND kind=?) FROM attempts WHERE id=?`,
		eventCycleIdle, attemptID).Scan(&refused, &harnessErr, &cycled)
	if err != nil {
		return "", err
	}
	if cycled {
		return "The turn it started on its own ended without a report.", nil
	}
	return idleLead(refused, harnessErr), nil
}

// canceled ends a task whose cancel waited for its session's own work.
func canceled(ctx context.Context, tx *sql.Tx, taskID, attemptID string) error {
	if err := finish(ctx, tx, taskID, Canceled); err != nil {
		return err
	}
	return notifyCanceled(ctx, tx, taskID, attemptID)
}

// waitEnded makes a waiting task no-report with an idle notice, once per
// fact.
func waitEnded(ctx context.Context, tx *sql.Tx, taskID, attemptID, fact, detail string) error {
	if err := endWait(ctx, tx, taskID, attemptID, detail); err != nil {
		return err
	}
	// A routine's run with a next run still waits for it.
	if h, err := routineCheck(ctx, tx, attemptID); err != nil || h != nil {
		return err
	}
	// A sleep that stopped this attempt's work told the originator once:
	// every later end of its wait changes the state only.
	if told, err := sleepTold(ctx, tx, attemptID); err != nil || told {
		return err
	}
	return notifyDetail(ctx, tx, taskID, attemptID, NoticeIdle, fact, detail)
}

// endWait makes a waiting task no-report, without a notice.
func endWait(ctx context.Context, tx *sql.Tx, taskID, attemptID, detail string) error {
	// A routine's run with a next run still waits for it: the background work
	// the executor armed itself ends, the routine does not.
	if h, err := routineCheck(ctx, tx, attemptID); err != nil || h != nil {
		return err
	}
	if err := setState(ctx, tx, taskID, InputRequired, ReasonNoReport); err != nil {
		return err
	}
	return event(ctx, tx, taskID, attemptID, "attempt.wait.ended", detail)
}

// eventSleepStopped marks an attempt whose work a sleep stopped.
const eventSleepStopped = "attempt.sleep.stopped"

// sleepTold reports whether a sleep stopped the attempt's work: its one
// notice (sleepStopped) then says all that settles with it, so the wakes
// clear, a lost question and the wait's end add none.
func sleepTold(ctx context.Context, tx *sql.Tx, attemptID string) (bool, error) {
	var told bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attempts a JOIN events e ON e.task_id=a.task_id AND e.attempt_id=a.id WHERE a.id=? AND e.kind=?)`, attemptID, eventSleepStopped).Scan(&told)
	return told, err
}

// executorOfSessionSelect is the handle of a session's executor.
const executorOfSessionSelect = `SELECT handle FROM agents WHERE kind='executor' AND native_key=(SELECT context_id FROM sessions WHERE id=?)`

// sleepStopped tells the originator, once, that a sleep stopped work the
// executor began on its own: a notice naming the executor, that an approval
// it waited for was lost, and to message it to continue. Nothing runs again
// by itself (boundary 5).
func sleepStopped(ctx context.Context, tx *sql.Tx, a Attempt, seq int64) error {
	var handle string
	err := tx.QueryRowContext(ctx, executorOfSessionSelect,
		a.SessionID).Scan(&handle)
	if errors.Is(err, sql.ErrNoRows) {
		handle = "of task " + a.TaskID
	} else if err != nil {
		return err
	}
	detail := "Executor " + handle + " went to sleep and stopped work it had started on its own. " +
		"Any approval or question it waited for was lost. Send to the task to continue."
	if err := event(ctx, tx, a.TaskID, a.ID, eventSleepStopped, detail); err != nil {
		return err
	}
	return notifyDetail(ctx, tx, a.TaskID, a.ID, NoticeInterrupted, fmt.Sprintf("sleep:%s:%d", a.ID, seq), detail)
}

// rewait applies the end of an approval or a question to a task held by its
// session's work, once it works again: with no cycle running, a requested
// cancel ends it, and with no wake left it is no-report. It never stays
// working without a bound.
func rewait(ctx context.Context, tx *sql.Tx, t Task) error {
	var idle bool
	var sessionID string
	var since sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT a.idle,s.id,s.cycle_since FROM attempts a JOIN sessions s ON s.id=a.session_id WHERE a.id=?`, t.AttemptID).
		Scan(&idle, &sessionID, &since)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!idle || since.Valid || sessionID == "")) {
		return nil // no executor turn ended idle, or its cycle still runs
	}
	if err != nil {
		return err
	}
	if t.CancelRequested {
		return canceled(ctx, tx, t.ID, t.AttemptID)
	}
	w, err := sessionWakes(ctx, tx, sessionID)
	if err != nil || len(w.Wakes) > 0 || w.Omitted > 0 {
		return err
	}
	lead, err := waitLead(ctx, tx, t.AttemptID)
	if err != nil {
		return err
	}
	return waitEnded(ctx, tx, t.ID, t.AttemptID, "idle:"+t.AttemptID+":"+now(),
		lead+" Its background work ended. "+IdleMessage)
}

// waits reports whether a turn that just ended idle leaves its task
// working (rule 1): the session holds a wake, or a cycle it started after
// the prompt's own idle edge runs.
func waits(ctx context.Context, tx *sql.Tx, a Attempt) (bool, error) {
	var since sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT cycle_since FROM sessions WHERE id=?`, a.SessionID).Scan(&since); err != nil {
		return false, err
	}
	w, err := sessionWakes(ctx, tx, a.SessionID)
	if err != nil || (len(w.Wakes) == 0 && w.Omitted == 0 && !since.Valid) {
		return false, err
	}
	return true, event(ctx, tx, a.TaskID, a.ID, "attempt.waiting", waitingText(Background{RunningSince: since.String, Wakes: w.Wakes, Omitted: w.Omitted}))
}

// ExpireWaits applies the deadline rule to the session's waiting task
// (rule 5): once every wake has a declared end, and the latest of them and
// the last cycle edge are grace in the past with no cycle running, the
// task is no-report. It returns when the rule acts next (zero for never).
// It reads declared times, never silence; the write transaction checks
// again what the read saw.
func (s *Store) ExpireWaits(ctx context.Context, sessionID string, now time.Time, grace time.Duration) (time.Time, error) {
	e, err := expiry(ctx, s.db, sessionID, grace)
	if err != nil || e == nil || now.Before(e.deadline) {
		if e == nil {
			return time.Time{}, err
		}
		return e.deadline, err
	}
	var next time.Time
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		next = time.Time{}
		e, err := expiry(ctx, tx, sessionID, grace)
		if err != nil || e == nil {
			return err
		}
		if now.Before(e.deadline) {
			next = e.deadline
			return nil
		}
		detail := fmt.Sprintf("The declared wait ended (%s due %s) and no turn started. %s",
			wakeName(e.latest), clock(e.latest.Due), IdleMessage)
		return waitEnded(ctx, tx, e.taskID, e.attemptID, "idle:"+e.attemptID+":due:"+e.latest.Due, detail)
	})
	return next, err
}

type waitExpiry struct {
	taskID, attemptID string
	latest            Wake
	deadline          time.Time
}

// expiry is when the session's waiting task's wait ends by the deadline
// rule, or nil when it does not wait or a wake has no declared end.
func expiry(ctx context.Context, q querier, sessionID string, grace time.Duration) (*waitExpiry, error) {
	var e waitExpiry
	var raw, cycle sql.NullString
	err := q.QueryRowContext(ctx, `SELECT a.id,a.task_id,s.wakes,s.cycle_since FROM attempts a JOIN tasks t ON t.id=a.task_id AND t.current_attempt=a.id
JOIN sessions s ON s.id=a.session_id WHERE a.session_id=? AND a.host_turn IS NOT NULL AND a.idle=1 AND t.state='working' AND t.cancel_requested=0
AND NOT EXISTS (SELECT 1 FROM results r WHERE r.attempt_id=a.id)
AND a.host_turn=(SELECT max(host_turn) FROM attempts WHERE session_id=?1)`, sessionID).Scan(&e.attemptID, &e.taskID, &raw, &cycle)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (cycle.Valid || !raw.Valid)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var w ObservedWakes
	if err := json.Unmarshal([]byte(raw.String), &w); err != nil {
		return nil, err
	}
	if len(w.Wakes) == 0 || w.Omitted > 0 {
		return nil, nil
	}
	var due time.Time
	for _, k := range w.Wakes {
		d, err := time.Parse(time.RFC3339Nano, k.Due)
		if err != nil {
			return nil, nil // a wake without a declared end holds (rule 6)
		}
		if d.After(due) {
			e.latest, due = k, d
		}
	}
	if at, err := time.Parse(time.RFC3339Nano, w.CycleAt); err == nil && at.After(due) {
		due = at
	}
	e.deadline = due.Add(grace)
	return &e, nil
}

// backgroundOf is the wait of a task its session's work holds, or nil.
func backgroundOf(ctx context.Context, q querier, t Task) (*Background, error) {
	if t.State != Working && t.State != InputRequired {
		return nil, nil
	}
	out, err := backgrounds(ctx, q, []string{t.ID})
	return out[t.ID], err
}

// backgrounds reads, in one query, the waits of those of the tasks that
// their session's work holds (heldSQL).
func backgrounds(ctx context.Context, q querier, taskIDs []string) (map[string]*Background, error) {
	out := map[string]*Background{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT t.id,COALESCE(s.wakes,''),COALESCE(s.cycle_since,'') FROM tasks t JOIN attempts a ON a.id=t.current_attempt
JOIN sessions s ON s.id=a.session_id WHERE t.id IN (SELECT value FROM json_each(?)) AND `+heldSQL, jsonList(taskIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw, since string
		if err := rows.Scan(&id, &raw, &since); err != nil {
			return nil, err
		}
		var w ObservedWakes
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &w); err != nil {
				return nil, err
			}
		}
		b := &Background{RunningSince: since, Wakes: w.Wakes, Omitted: w.Omitted, Since: since}
		for _, k := range w.Wakes {
			if b.Since == "" || earlier(k.Since, b.Since) {
				b.Since = k.Since
			}
		}
		out[id] = b
	}
	return out, rows.Err()
}

// earlier reports whether RFC 3339 time a is before b. The host's JSON gives
// wake times with a fraction of any length, so they are compared as times,
// not text; a time that does not parse is not earlier.
func earlier(a, b string) bool {
	x, err := time.Parse(time.RFC3339Nano, a)
	if err != nil {
		return false
	}
	y, err := time.Parse(time.RFC3339Nano, b)
	return err != nil || x.Before(y)
}

// waitingShown bounds the wakes the waiting text names.
const waitingShown = 5

// waitingText is the waiting line of a working task's wait: "Running on
// its own since 12:41." while its cycle runs, then "Waiting for its own
// background work: monitor 'CI checks' since 12:01, ends by 12:31; wakeup
// due 12:40." Times are the daemon's local clock.
func waitingText(b Background) string {
	var parts []string
	if b.RunningSince != "" {
		parts = append(parts, "Running on its own since "+clock(b.RunningSince)+".")
	}
	var wakes []string
	for i, k := range b.Wakes {
		if i == waitingShown {
			break
		}
		wakes = append(wakes, wakeLine(k))
	}
	if more := len(b.Wakes) - len(wakes); more > 0 {
		wakes = append(wakes, fmt.Sprintf("%d more", more))
	}
	if b.Omitted > 0 {
		// Left out of the record (a bound): their end is not known.
		wakes = append(wakes, fmt.Sprintf("%d not listed, their end unknown", b.Omitted))
	}
	if len(wakes) > 0 {
		parts = append(parts, "Waiting for its own background work: "+strings.Join(wakes, "; ")+".")
	}
	return strings.Join(parts, " ")
}

func wakeLine(k Wake) string {
	if k.Kind == "wakeup" && k.Due != "" {
		return wakeName(k) + " due " + clock(k.Due)
	}
	out := wakeName(k) + " since " + clock(k.Since)
	if k.Due != "" {
		out += ", ends by " + clock(k.Due)
	}
	if k.Ended {
		out += ", ended"
	}
	return out
}

func wakeName(k Wake) string {
	if k.Label == "" {
		return k.Kind
	}
	return k.Kind + " '" + k.Label + "'"
}

// clock is an RFC 3339 time as HH:MM on the daemon's clock, the text
// itself when it does not parse.
func clock(at string) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return at
	}
	return t.Local().Format("15:04")
}
