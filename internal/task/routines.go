package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/schedule"
)

// A Routine (例行任务) is one task that its executor does periodically: a
// task-target schedule with routine semantics drives its runs. Its
// first run is the task's brief; each later run is the schedule's message.
// Between runs the task stays working, held by the ledger's routine wait,
// never by a harness timer.

// The dues of a routine's runs that no cadence instant names: the brief's
// run, and the summary turn after a cutoff with no run framed final.
const (
	DueInitial = "initial"
	DueFinal   = "final"
)

// FinalRetry is how soon an evaluation tries a pending summary again
// after a run in flight, an approval or uncertain work kept it out.
const FinalRetry = time.Minute

// RoutineIn makes a delegation a routine. Given is the request as written, for
// the delegation's digest: a retry with the same flags finds its task though
// the start (now) moved.
type RoutineIn struct {
	Name         string
	SetBy        string
	Cadence      schedule.Cadence
	Zone         string
	Start, Until time.Time
	MaxRuns      int
	Grace        *time.Duration
	Text         string
	Given        string
}

// Routine is a task's routine in its views: its schedule and its newest
// occurrence.
type Routine struct {
	Schedule Schedule
	Last     *Occurrence
}

// routineWaitSQL says, for the task t, its current attempt a and the routine
// schedule sc, that t waits between runs.
const routineWaitSQL = `sc.routine=1 AND sc.task_id=t.id AND (sc.state='final-pending' OR (sc.state='active' AND sc.next_due IS NOT NULL))
AND a.id=t.current_attempt AND a.idle=1 AND a.harness_error='' AND a.refused=0 AND t.state='working' AND t.cancel_requested=0
AND NOT EXISTS (SELECT 1 FROM results r WHERE r.attempt_id=a.id)
AND EXISTS (SELECT 1 FROM schedule_occurrences o WHERE o.schedule_id=sc.id AND o.outcome='admitted' AND o.due<>'final'
  AND (o.attempt_id=a.id OR o.message_id IN (SELECT m.id FROM messages m WHERE m.attempt_id=a.id)))`

// routineHold is a routine wait: the schedule that holds the task.
type routineHold struct {
	scheduleID, name, state, nextDue string
}

// line is the waiting line of a routine wait, on the daemon's clock.
func (h routineHold) line() string {
	if h.state == ScheduleFinalPending {
		return "Final summary pending (routine '" + h.name + "')."
	}
	return "Next run at " + clock(h.nextDue) + " (routine '" + h.name + "')."
}

// routineWaits reads, in one query, the routine waits of those of the
// tasks that wait between runs.
func routineWaits(ctx context.Context, q querier, taskIDs []string) (map[string]routineHold, error) {
	out := map[string]routineHold{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT t.id,sc.id,sc.name,sc.state,COALESCE(sc.next_due,'') FROM tasks t JOIN attempts a ON a.id=t.current_attempt
JOIN schedules sc ON sc.task_id=t.id WHERE t.id IN (SELECT value FROM json_each(?)) AND `+routineWaitSQL, jsonList(taskIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var h routineHold
		if err := rows.Scan(&id, &h.scheduleID, &h.name, &h.state, &h.nextDue); err != nil {
			return nil, err
		}
		out[id] = h
	}
	return out, rows.Err()
}

// routineCheck is the routine wait that attempt a's idle end gives its task,
// or nil.
func routineCheck(ctx context.Context, q querier, attemptID string) (*routineHold, error) {
	var h routineHold
	err := q.QueryRowContext(ctx, `SELECT sc.id,sc.name,sc.state,COALESCE(sc.next_due,'') FROM attempts a JOIN tasks t ON t.current_attempt=a.id
JOIN schedules sc ON sc.task_id=t.id WHERE a.id=? AND `+routineWaitSQL, attemptID).Scan(&h.scheduleID, &h.name, &h.state, &h.nextDue)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}

// routineNoReport is how a routine run that does not wait ends: the
// task is no-report with a detail that names the routine, and a paused
// routine records its pause so that resume can restore the wait.
type routineNoReport struct {
	fact, detail, paused string
}

// apply makes the task no-report with its idle notice.
func (r routineNoReport) apply(ctx context.Context, tx *sql.Tx, taskID, attemptID string) error {
	if err := setState(ctx, tx, taskID, InputRequired, ReasonNoReport); err != nil {
		return err
	}
	if r.paused != "" {
		if err := event(ctx, tx, taskID, attemptID, "routine.paused", r.paused); err != nil {
			return err
		}
	}
	return notifyDetail(ctx, tx, taskID, attemptID, NoticeIdle, r.fact, r.detail)
}

// routineWait applies a's idle end without a report to a routine: held when
// its task stays working, end when the run ends no-report with a detail.
func routineWait(ctx context.Context, tx *sql.Tx, a Attempt) (held bool, end *routineNoReport, _ error) {
	h, err := routineCheck(ctx, tx, a.ID)
	if err != nil {
		return false, nil, err
	}
	if h != nil {
		if err := settleCarried(ctx, tx, h.scheduleID, a.ID); err != nil {
			return false, nil, err
		}
		if h.state == ScheduleFinalPending {
			// The summary waited for this run: the timer tries it now.
			if _, err := tx.ExecContext(ctx, `UPDATE schedules SET next_due=?,updated_at=? WHERE id=?`, now(), now(), h.scheduleID); err != nil {
				return false, nil, err
			}
		}
		return true, nil, event(ctx, tx, a.TaskID, a.ID, "attempt.waiting", "routine: "+h.line())
	}
	if a.HarnessError != "" || a.Refused {
		return false, nil, nil
	}
	var id, name, state, reason string
	err = tx.QueryRowContext(ctx, `SELECT sc.id,sc.name,sc.state,sc.end_reason FROM schedules sc WHERE sc.task_id=? AND sc.routine=1
AND EXISTS (SELECT 1 FROM schedule_occurrences o WHERE o.schedule_id=sc.id AND o.outcome='admitted' AND o.due<>'final'
  AND (o.attempt_id=?2 OR o.message_id IN (SELECT m.id FROM messages m WHERE m.attempt_id=?2)))
ORDER BY sc.sequence DESC LIMIT 1`, a.TaskID, a.ID).Scan(&id, &name, &state, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	switch {
	case state == SchedulePaused:
		seq, err := lastPause(ctx, tx, id)
		if err != nil {
			return false, nil, err
		}
		return false, &routineNoReport{fact: pauseFact(a.ID, seq), detail: "The turn ended without a report. " + pausedText(name), paused: pauseMark(id, seq)}, nil
	case state == ScheduleEnded && reason == EndDeleted:
		return false, &routineNoReport{fact: "idle:" + a.ID + ":deleted", detail: "The turn ended without a report. " + deletedText(name)}, nil
	}
	return false, nil, nil
}

// settleCarried settles the schedule's run in flight that attempt attemptID
// carried (its brief's, or a fire's message), if one is open.
func settleCarried(ctx context.Context, tx *sql.Tx, scheduleID, attemptID string) error {
	var seq int64
	err := tx.QueryRowContext(ctx, `SELECT sequence FROM schedule_occurrences WHERE schedule_id=? AND outcome='admitted' AND settled=''
AND (attempt_id=?2 OR message_id IN (SELECT id FROM messages WHERE attempt_id=?2))`, scheduleID, attemptID).Scan(&seq)
	if err != nil {
		return notFoundOK(err)
	}
	return settleOccurrence(ctx, tx, seq, "settled", attemptID)
}

func pausedText(name string) string {
	return "Routine '" + name + "' is paused. Resume it, send to the task, or cancel it."
}

func deletedText(name string) string {
	return "Routine '" + name + "' was deleted. Send to the task to continue, or cancel it."
}

func pauseFact(attemptID string, seq int64) string {
	return "idle:" + attemptID + ":paused:" + strconv.FormatInt(seq, 10)
}

func pauseMark(scheduleID string, seq int64) string {
	return scheduleID + " pause " + strconv.FormatInt(seq, 10)
}

// lastPause is the sequence of the schedule's latest pause event: what
// identifies one pause for its resume.
func lastPause(ctx context.Context, q querier, scheduleID string) (int64, error) {
	var seq sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT max(sequence) FROM schedule_events WHERE schedule_id=? AND kind='schedule.paused'`, scheduleID).Scan(&seq)
	return seq.Int64, err
}

// routineWaiting is the task and attempt of a routine's wait, "" when its task
// does not wait between runs or its session's own work holds it.
func routineWaiting(ctx context.Context, tx *sql.Tx, scheduleID string) (taskID, attemptID string, _ error) {
	err := tx.QueryRowContext(ctx, `SELECT t.id,a.id FROM schedules sc JOIN tasks t ON t.id=sc.task_id JOIN attempts a ON a.id=t.current_attempt
JOIN sessions s ON s.id=a.session_id WHERE sc.id=? AND `+routineWaitSQL+` AND NOT (`+heldSQL+`)`, scheduleID).Scan(&taskID, &attemptID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return taskID, attemptID, err
}

// pauseRoutine ends a routine's wait at its pause.
func pauseRoutine(ctx context.Context, tx *sql.Tx, sc Schedule, taskID, attemptID string) error {
	seq, err := lastPause(ctx, tx, sc.ID)
	if err != nil {
		return err
	}
	return routineNoReport{fact: pauseFact(attemptID, seq), detail: pausedText(sc.Name), paused: pauseMark(sc.ID, seq)}.apply(ctx, tx, taskID, attemptID)
}

// resumeRoutine restores the wait that the resumed pause ended, when the task
// is still in the state that pause set.
func resumeRoutine(ctx context.Context, tx *sql.Tx, sc Schedule, seq int64) error {
	t, err := load(ctx, tx, sc.TaskID)
	if err != nil || t.State != InputRequired || t.Reason != ReasonNoReport || t.CancelRequested {
		return err
	}
	var kind, detail, attemptID string
	err = tx.QueryRowContext(ctx, `SELECT kind,detail,COALESCE(attempt_id,'') FROM events WHERE task_id=? ORDER BY sequence DESC LIMIT 1`, t.ID).
		Scan(&kind, &detail, &attemptID)
	if err != nil || kind != "routine.paused" || detail != pauseMark(sc.ID, seq) || attemptID != t.AttemptID {
		return notFoundOK(err)
	}
	if err := setState(ctx, tx, t.ID, Working, ""); err != nil {
		return err
	}
	h, err := routineCheck(ctx, tx, t.AttemptID)
	if err != nil {
		return err
	}
	if h == nil {
		// No next run (the resume found the routine ended): the pause's
		// state stays.
		return setState(ctx, tx, t.ID, InputRequired, ReasonNoReport)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE fact=? AND acked_at IS NULL AND superseded_at IS NULL`,
		now(), pauseFact(t.AttemptID, seq)); err != nil {
		return err
	}
	return event(ctx, tx, t.ID, t.AttemptID, "attempt.waiting", "routine: "+h.line())
}

func notFoundOK(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// deleteRoutine ends a routine's wait at its delete.
func deleteRoutine(ctx context.Context, tx *sql.Tx, sc Schedule, taskID, attemptID string) error {
	return routineNoReport{fact: "idle:" + attemptID + ":deleted", detail: deletedText(sc.Name)}.apply(ctx, tx, taskID, attemptID)
}

// The fire texts of a routine.
const (
	routineCheckText = "Send findings that need attention to your originator. End your turn without task_done unless the routine is over."
	routineLastText  = "This is the last run. Do the check, then call task_done with a summary of the whole routine."
)

// routineBriefText is the line the brief of a routine's first run ends
// with; final when the routine has one run.
func routineBriefText(name string, final bool) string {
	if final {
		return "This task is a routine of one run (schedule '" + name + "'). Do the check now. Send findings that need attention to your originator. " +
			routineLastText
	}
	return "This task is a routine: schedule '" + name + "' sends you a message for each later run. Do the first check now. " + routineCheckText
}

// routineRunText is a later run's message.
func routineRunText(sc Schedule, run int, when string, final bool) string {
	out := fmt.Sprintf("Routine %s, run %d, due %s. Run one check of this routine. ", sc.Label(), run, when)
	if final {
		out += "Send findings that need attention to your originator. " + routineLastText
	} else {
		out += routineCheckText
	}
	if strings.TrimSpace(sc.Text) != "" {
		out += "\n\n" + sc.Text
	}
	return out
}

// routineSummaryText is the summary turn's message.
func (f *fire) routineSummaryText() string {
	sc := f.sc
	why := "ended: " + endWords(sc, sc.EndReason)
	if sc.EndReason == EndUntil && !sc.Until.IsZero() {
		why = "ended at " + f.dueText(sc.Until)
	}
	return fmt.Sprintf("Routine %s %s. Do not start a new check. Call task_done with a summary of the whole routine.", sc.Label(), why)
}

// createRoutine makes a new task a routine in its delegation's transaction:
// its schedule, the admitted occurrence initial that its first attempt
// carries, and the brief's routine line.
func createRoutine(ctx context.Context, tx *sql.Tx, in Delegate, taskID, title string) error {
	r := in.Routine
	if r.Cadence.Once() || r.MaxRuns < 0 || len(r.Text) > 255<<10 || (r.Grace != nil && *r.Grace < 0) {
		return ErrInvalid
	}
	spec, err := schedule.New(r.Cadence, r.Zone, r.Start, r.Until)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	first, ok := spec.First()
	if !ok {
		return ErrNoDue
	}
	id, err := identifier("sch_")
	if err != nil {
		return err
	}
	name := strings.TrimSpace(r.Name)
	if name == "" {
		name = title
	}
	if name == "" || !CheckLabel(name) {
		name = taskID
	}
	if name, err = freeScheduleName(ctx, tx, in.Originator, Schedule{ID: id, Name: name}); err != nil {
		return err
	}
	cadence, err := json.Marshal(r.Cadence)
	if err != nil {
		return err
	}
	var grace, maxRuns, until any
	if r.Grace != nil {
		grace = r.Grace.Milliseconds()
	}
	if r.MaxRuns > 0 {
		maxRuns = r.MaxRuns
	}
	if !spec.Until.IsZero() {
		until = Stamp(spec.Until)
	}
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO schedules(id,name,route,key_owner,set_by,target,text,task_id,cadence,tz,start_at,until_at,max_runs,grace_ms,
state,next_due,cursor,last_admitted,runs,created_at,updated_at,routine) VALUES(?,?,?,?,?,'task',?,?,?,?,?,?,?,?,'active',?,NULL,NULL,0,?,?,1)`,
		id, name, in.Originator, in.Originator, r.SetBy, r.Text, taskID, string(cadence), schedule.ZoneName(spec.Zone), Stamp(spec.Start), until, maxRuns, grace,
		Stamp(first), at, at); err != nil {
		return err
	}
	if err := scheduleEvent(ctx, tx, id, "schedule.created", "routine of task "+taskID+": "+spec.Describe()+", first due "+Stamp(first)); err != nil {
		return err
	}
	// Run 1 has no effect of its own: the brief carries it.
	if _, err := writeAdmitted(ctx, tx, Schedule{ID: id}, admitRow{o: Occurrence{Due: DueInitial, Run: 1}, budget: true, last: spec.Start,
		fired: "run 1 (initial): the brief of task " + taskID}); err != nil {
		return err
	}
	final := r.MaxRuns == 1
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET brief=brief||? WHERE id=?`, "\n\n"+routineBriefText(name, final), taskID); err != nil {
		return err
	}
	if !final {
		return nil
	}
	// Its one run is the brief: it ends as any schedule does.
	sc, err := scheduleByID(ctx, tx, id)
	if err != nil {
		return err
	}
	return endSchedule(ctx, tx, sc, EndMaxRuns, "")
}

// bindInitial records on a routine's first brief attempt the occurrence
// initial it carries, while that run has not settled.
func bindInitial(ctx context.Context, tx *sql.Tx, taskID, attemptID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE schedule_occurrences SET attempt_id=?,updated_at=? WHERE due='initial' AND outcome='admitted' AND settled=''
AND schedule_id IN (SELECT id FROM schedules WHERE task_id=? AND routine=1)`, attemptID, now(), taskID)
	return err
}

// finalPending makes a routine whose cutoff came with no run framed final wait
// for its summary turn.
func (f *fire) finalPending(ctx context.Context, reason string) error {
	at := f.in.At
	if at.IsZero() {
		at = time.Now()
	}
	if _, err := f.tx.ExecContext(ctx, `UPDATE schedules SET state='final-pending',end_reason=?,next_due=?,revision=revision+1,updated_at=? WHERE id=?
AND state IN ('active','paused')`, reason, Stamp(at), now(), f.sc.ID); err != nil {
		return err
	}
	return scheduleEvent(ctx, f.tx, f.sc.ID, "schedule.final-pending", reason)
}

// final admits a routine's summary turn once, by the admission rule, and ends
// the schedule.
func (f *fire) final(ctx context.Context) error {
	sc := f.sc
	reason, _, err := f.admission(ctx, time.Time{})
	if err != nil {
		return err
	}
	if reason == "" {
		var t Task
		if t, err = load(ctx, f.tx, sc.TaskID); err != nil {
			return err
		}
		var m Message
		m, _, err = message(ctx, f.tx, MessageIn{Originator: t.Originator, TaskID: t.ID, Key: ScheduleKey(sc.ID, DueFinal), Text: f.routineSummaryText(),
			WhenBusy: FollowUp})
		switch {
		case errors.Is(err, ErrAwaitsOwner), errors.Is(err, ErrCancelRequested), errors.Is(err, ErrBusy):
			reason = SkipBusy
		case err != nil:
			return err
		default:
			return f.admitFinal(ctx, m.ID)
		}
	}
	_, err = f.tx.ExecContext(ctx, `UPDATE schedules SET next_due=?,updated_at=? WHERE id=?`, Stamp(f.in.At.Add(FinalRetry)), now(), sc.ID)
	return err
}

func (f *fire) admitFinal(ctx context.Context, messageID string) error {
	sc := f.sc
	if err := crashAt("effect"); err != nil {
		return err
	}
	// Outside the budget: runs and last_admitted stay.
	stored, err := writeAdmitted(ctx, f.tx, sc, admitRow{o: Occurrence{Due: DueFinal, Run: sc.Runs + 1, MessageID: messageID},
		fired: "final summary: " + messageID, taskFired: sc.ID + " final summary: message " + messageID})
	if err != nil {
		return err
	}
	f.decided = append(f.decided, stored)
	return endSchedule(ctx, f.tx, sc, sc.EndReason, "")
}

// routineOf is a task's newest routine, nil for none.
func routineOf(ctx context.Context, q querier, taskID string) (*Routine, error) {
	sc, err := scanSchedule(q.QueryRowContext(ctx, `SELECT `+scheduleColumns+scheduleFrom+` WHERE s.task_id=? AND s.routine=1
ORDER BY s.sequence DESC LIMIT 1`, taskID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r := &Routine{Schedule: sc}
	o, err := scanOccurrence(q.QueryRowContext(ctx, `SELECT `+occurrenceColumns+` FROM schedule_occurrences WHERE schedule_id=? ORDER BY sequence DESC LIMIT 1`, sc.ID))
	switch {
	case err == nil:
		r.Last = &o
	case !errors.Is(err, ErrNotFound):
		return nil, err
	}
	return r, nil
}

// RoutineDue is the next due of an active routine and the context of its task.
type RoutineDue struct {
	ContextID string
	Due       time.Time
}

// RoutineDues lists the next due of each active routine with its task's
// context, for the timer's pre-wakes.
func (s *Store) RoutineDues(ctx context.Context) ([]RoutineDue, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.context_id,s.next_due FROM schedules s JOIN tasks t ON t.id=s.task_id
WHERE s.routine=1 AND s.state='active' AND s.next_due IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RoutineDue
	for rows.Next() {
		var r RoutineDue
		var due string
		if err := rows.Scan(&r.ContextID, &due); err != nil {
			return nil, err
		}
		if r.Due, err = time.Parse(time.RFC3339Nano, due); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
