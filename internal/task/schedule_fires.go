package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/schedule"
)

// FireIn is one evaluation of a schedule at the wall time At, or with Manual a
// manual run at At. A new-task target's run is prepared before it (Run, at
// Revision), or could not be (PrepareError).
type FireIn struct {
	ScheduleID   string
	At           time.Time
	Manual       bool
	Revision     int64
	Run          *Delegate
	PrepareError string
}

// FireOut is what an evaluation decided: the occurrences it wrote or
// folded into, in order, and the schedule after it.
type FireOut struct {
	Decided  []Occurrence
	Schedule Schedule
}

// FireSchedule evaluates a schedule in one transaction.
func (s *Store) FireSchedule(ctx context.Context, in FireIn) (FireOut, error) {
	var out FireOut
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		out = FireOut{}
		sc, err := scheduleByID(ctx, tx, in.ScheduleID)
		if err != nil {
			return err
		}
		if in.Revision != 0 && in.Revision != sc.Revision {
			return ErrScheduleStale
		}
		spec, err := sc.Spec()
		if err != nil {
			return err
		}
		f := &fire{s: s, tx: tx, sc: sc, spec: spec, in: in}
		if err := f.settle(ctx); err != nil {
			return err
		}
		switch {
		case in.Manual:
			err = f.manual(ctx)
		case sc.State == ScheduleFinalPending:
			err = f.final(ctx)
		default:
			err = f.dues(ctx)
		}
		if err != nil {
			return err
		}
		out.Decided = f.decided
		out.Schedule, err = scheduleByID(ctx, tx, sc.ID)
		return err
	})
	return out, err
}

// fireCrash, set by tests, fails an evaluation at a step ("effect",
// "occurrence", "cursor"), as a crash before its commit would.
var fireCrash func(step string) error

func crashAt(step string) error {
	if fireCrash == nil {
		return nil
	}
	return fireCrash(step)
}

// fire is one evaluation's state inside its transaction.
type fire struct {
	s       *Store
	tx      *sql.Tx
	sc      Schedule
	spec    schedule.Spec
	in      FireIn
	decided []Occurrence
	// open is the run in flight, when one is: why later dues wait.
	open       *Occurrence
	openReason string
	// framed: this evaluation admitted a routine's run framed final.
	framed bool
}

// dues decides the passed dues of an active schedule.
func (f *fire) dues(ctx context.Context) error {
	sc := f.sc
	if sc.State != ScheduleActive || sc.NextDue.IsZero() || sc.NextDue.After(f.in.At) {
		return nil
	}
	latest, older, of, ol, _ := f.spec.Passed(sc.NextDue, f.in.At)
	if older > 0 {
		if err := f.skip(ctx, of, ol, older, SkipMissed, ""); err != nil {
			return err
		}
	}
	if f.spec.Late(latest, f.in.At, sc.Grace) {
		if err := f.skip(ctx, latest, latest, 1, SkipMissed, ""); err != nil {
			return err
		}
	} else if err := f.decide(ctx, latest); err != nil {
		return err
	}
	next, more := f.spec.Next(latest)
	if _, err := f.tx.ExecContext(ctx, `UPDATE schedules SET cursor=?,next_due=?,updated_at=? WHERE id=?`,
		Stamp(latest), nullTime(next, more), now(), sc.ID); err != nil {
		return err
	}
	if err := crashAt("cursor"); err != nil {
		return err
	}
	return f.endIfDone(ctx)
}

func nullTime(t time.Time, ok bool) any {
	if !ok {
		return nil
	}
	return Stamp(t)
}

// endIfDone ends the schedule when no admissible due remains.
func (f *fire) endIfDone(ctx context.Context) error {
	sc, err := scheduleByID(ctx, f.tx, f.sc.ID)
	if err != nil || sc.State == ScheduleEnded {
		return err
	}
	reason := ""
	switch {
	case sc.MaxRuns > 0 && sc.Runs >= sc.MaxRuns:
		reason = EndMaxRuns
	// The cursor may be of an earlier cadence; the next due is of this one.
	case sc.NextDue.IsZero() && sc.Cadence.Once() && !sc.Cadence.At.After(f.in.At):
		reason = EndOnce
	case sc.NextDue.IsZero() && !sc.Until.IsZero():
		reason = EndUntil
	case sc.NextDue.IsZero():
		reason = EndNoDue
	}
	if reason == "" {
		return nil
	}
	// A routine's cutoff with no run framed final owes a summary turn.
	if sc.Routine && !f.framed && reason != EndOnce {
		return f.finalPending(ctx, reason)
	}
	if f.ranOnce() {
		return markEnded(ctx, f.tx, sc, reason)
	}
	return endSchedule(ctx, f.tx, sc, reason, "")
}

// ranOnce reports whether this evaluation made the run of a one-time
// schedule: its end is no news, as the run itself arrives.
func (f *fire) ranOnce() bool {
	n := len(f.decided)
	return f.sc.Cadence.Once() && !f.in.Manual && n > 0 && f.decided[n-1].Outcome == Admitted
}

// endSchedule ends a schedule with its reason and one notice to its route
// (none when the route itself deleted it: by is that route).
func endSchedule(ctx context.Context, tx *sql.Tx, sc Schedule, reason, by string) error {
	if err := markEnded(ctx, tx, sc, reason); err != nil {
		return err
	}
	if reason == EndDeleted && by == sc.Route {
		return nil
	}
	made := "1 run"
	if n := runsAfter(ctx, tx, sc); n != 1 {
		made = fmt.Sprintf("%d runs", n)
	}
	return notifySchedule(ctx, tx, sc, "ended", fmt.Sprintf("Schedule %s ended: %s. It made %s.", sc.Label(), endWords(sc, reason), made))
}

// markEnded writes a schedule's end and its event, without a notice.
func markEnded(ctx context.Context, tx *sql.Tx, sc Schedule, reason string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE schedules SET state='ended',end_reason=?,next_due=NULL,revision=revision+1,updated_at=? WHERE id=? AND state<>'ended'`,
		reason, now(), sc.ID); err != nil {
		return err
	}
	return scheduleEvent(ctx, tx, sc.ID, "schedule.ended", reason)
}

func runsAfter(ctx context.Context, q querier, sc Schedule) int {
	var n int
	if q.QueryRowContext(ctx, `SELECT runs FROM schedules WHERE id=?`, sc.ID).Scan(&n) != nil {
		return sc.Runs
	}
	return n
}

func endWords(sc Schedule, reason string) string {
	switch reason {
	case EndUntil:
		return "it reached its end time"
	case EndMaxRuns:
		return "it made the number of runs it was set for"
	case EndOnce:
		return "its only run time passed"
	case EndTaskEnded:
		return "its task " + sc.TaskID + " ended"
	case EndDeleted:
		return "it was deleted"
	}
	return "it has no more run times"
}

// dueText is a due as the views and notices say it: the time in the
// schedule's zone.
func (f *fire) dueText(t time.Time) string {
	return t.In(f.spec.Zone).Format("2006-01-02 15:04 MST")
}

// decide admits the due or skips it with its reason.
func (f *fire) decide(ctx context.Context, due time.Time) error {
	reason, detail, err := f.admission(ctx, due)
	if err != nil || reason != "" {
		if err != nil {
			return err
		}
		return f.skip(ctx, due, due, 1, reason, detail)
	}
	return f.admit(ctx, Stamp(due), due)
}

// admission is why a due is not admitted now, "" when it is.
func (f *fire) admission(ctx context.Context, due time.Time) (reason, detail string, _ error) {
	if f.open != nil {
		return f.openReason, "", nil
	}
	sc := f.sc
	switch sc.Target {
	case TargetDelegate:
		if f.in.PrepareError != "" {
			return SkipInvalid, f.in.PrepareError, nil
		}
		if f.in.Run == nil {
			return SkipInvalid, "the run was not prepared", nil
		}
	case TargetAgent:
		err := scheduleRecipient(ctx, f.tx, sc.Handle)
		switch {
		case errors.Is(err, ErrRecipientEnded), errors.Is(err, ErrNotFound):
			return SkipGone, "", nil
		case errors.Is(err, ErrNotTarget):
			return SkipInvalid, "the target takes no messages", nil
		case err != nil:
			return "", "", err
		}
		switch err := ownQueueRoom(ctx, f.tx, sc.Handle); {
		case errors.Is(err, ErrQueueFull):
			return SkipFull, "", nil
		case err != nil:
			return "", "", err
		}
	case TargetTask:
		t, err := load(ctx, f.tx, sc.TaskID)
		if err != nil {
			return "", "", err
		}
		if r := taskWait(t); r != "" {
			return r, "", nil
		}
		busy, err := sessionBusy(ctx, f.tx, t)
		if err != nil {
			return "", "", err
		}
		var queued int
		if err := f.tx.QueryRowContext(ctx, `SELECT count(*) FROM messages WHERE task_id=? AND state='queued'`, t.ID).Scan(&queued); err != nil {
			return "", "", err
		}
		if busy || queued > 0 || t.CancelRequested {
			return SkipBusy, "", nil
		}
	}
	if !due.IsZero() && !sc.Cadence.Once() && !sc.LastAdmitted.IsZero() && due.Sub(sc.LastAdmitted) < schedule.MinGap {
		return SkipTooSoon, "", nil
	}
	return "", "", nil
}

// taskWait is the skip reason a task's wait gives: uncertain while it
// waits for owner resolution, approval while an approval or a question
// waits; "" otherwise.
func taskWait(t Task) string {
	switch {
	case t.Reason == ReasonOwnerResolution:
		return SkipUncertain
	case t.Reason == ReasonApproval || t.Reason == ReasonQuestion:
		return SkipApproval
	}
	return ""
}

// ScheduleKey is the request key of a run: schedule:<id>:<due> (a due's
// stamp, or manual:<n>).
func ScheduleKey(id, due string) string { return SchedulePrefix + id + ":" + due }

// admit makes the run of an admitted due (or manual run): its task or
// message under the run's key, its occurrence, the counts and events. A
// run the ledger refuses (a template that no longer holds, a target that
// refuses the message) is skipped invalid instead, so no fire fails
// silently; a workspace name another delegation took meanwhile fails the
// evaluation, which the next one tries again.
func (f *fire) admit(ctx context.Context, dueKey string, due time.Time) error {
	sc := f.sc
	run := sc.Runs + 1
	key := ScheduleKey(sc.ID, dueKey)
	if sc.Routine {
		// Framed final when no later run is admissible.
		_, more := f.spec.Next(due)
		f.framed = (sc.MaxRuns > 0 && run >= sc.MaxRuns) || (!due.IsZero() && !more)
	}
	if _, err := f.tx.ExecContext(ctx, `SAVEPOINT schedule_run`); err != nil {
		return err
	}
	o := Occurrence{ScheduleID: sc.ID, Due: dueKey, LastDue: dueKey, Count: 1, Outcome: Admitted, Run: run}
	reason, detail, err := f.effect(ctx, &o, key, run, due)
	if err == nil && reason == "" {
		if _, err := f.tx.ExecContext(ctx, `RELEASE schedule_run`); err != nil {
			return err
		}
	} else {
		if _, rerr := f.tx.ExecContext(ctx, `ROLLBACK TO schedule_run`); rerr != nil {
			return rerr
		}
		if _, rerr := f.tx.ExecContext(ctx, `RELEASE schedule_run`); rerr != nil {
			return rerr
		}
		f.framed = false // no run was made
		if errors.Is(err, ErrNameTaken) || (err != nil && reason == "") {
			return err
		}
		if f.in.Manual {
			return &RunRefused{Reason: reason, Detail: detail}
		}
		return f.skip(ctx, due, due, 1, reason, detail)
	}
	if err := crashAt("effect"); err != nil {
		return err
	}
	last := due
	if f.in.Manual {
		last = f.in.At
	}
	what := o.TaskID + o.MessageID + o.PeerMessageID
	stored, err := writeAdmitted(ctx, f.tx, sc, admitRow{o: o, budget: true, last: last, manual: f.in.Manual,
		fired: fmt.Sprintf("run %d (%s): %s", run, dueKey, what), taskFired: fmt.Sprintf("%s run %d (%s): message %s", sc.ID, run, dueKey, o.MessageID)})
	if err != nil {
		return err
	}
	f.decided = append(f.decided, stored)
	f.sc.Runs, f.sc.LastAdmitted = run, last
	f.open, f.openReason = &stored, SkipBusy
	return nil
}

// admitRow is an admitted occurrence to write: o holds its due, run and the
// effect it made (none for a routine's initial run, which its task's brief
// carries). fired is the schedule's schedule.fired detail, taskFired that of
// the schedule's target task ("" for none).
type admitRow struct {
	o         Occurrence
	budget    bool
	last      time.Time
	manual    bool
	fired     string
	taskFired string
}

// writeAdmitted writes an admitted occurrence, its counts and its
// schedule.fired events in the caller's transaction, and returns the
// stored row. Every admission writes through it: a fire's run, a
// routine's initial run and its summary.
func writeAdmitted(ctx context.Context, tx *sql.Tx, sc Schedule, r admitRow) (Occurrence, error) {
	o := r.o
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO schedule_occurrences(schedule_id,due,outcome,run,task_id,message_id,peer_message_id,count,last_due,created_at,updated_at)
VALUES(?,?,'admitted',?,?,?,?,1,?,?,?)`, sc.ID, o.Due, o.Run, nullable(o.TaskID), nullable(o.MessageID), nullable(o.PeerMessageID), o.Due, at, at); err != nil {
		return Occurrence{}, err
	}
	if err := crashAt("occurrence"); err != nil {
		return Occurrence{}, err
	}
	if r.budget {
		manual := 0
		if r.manual {
			manual = 1
		}
		if _, err := tx.ExecContext(ctx, `UPDATE schedules SET runs=runs+1,manual_runs=manual_runs+?,last_admitted=?,updated_at=? WHERE id=?`,
			manual, Stamp(r.last), at, sc.ID); err != nil {
			return Occurrence{}, err
		}
	}
	if err := scheduleEvent(ctx, tx, sc.ID, "schedule.fired", r.fired); err != nil {
		return Occurrence{}, err
	}
	if o.TaskID != "" {
		if err := event(ctx, tx, o.TaskID, "", "schedule.fired", fmt.Sprintf("%s run %d (%s)", sc.ID, o.Run, o.Due)); err != nil {
			return Occurrence{}, err
		}
	}
	if sc.TaskID != "" && r.taskFired != "" {
		if err := event(ctx, tx, sc.TaskID, "", "schedule.fired", r.taskFired); err != nil {
			return Occurrence{}, err
		}
	}
	return scanOccurrence(tx.QueryRowContext(ctx, `SELECT `+occurrenceColumns+` FROM schedule_occurrences WHERE schedule_id=? AND due=?`, sc.ID, o.Due))
}

// settleOccurrence settles an admitted run in flight with how it settled
// and the attempt that carried it ("" keeps the one recorded): the one
// settlement write of a fire's settle and a routine's wait.
func settleOccurrence(ctx context.Context, tx *sql.Tx, sequence int64, settled, attemptID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE schedule_occurrences SET settled=?,attempt_id=COALESCE(?,attempt_id),updated_at=? WHERE sequence=?`,
		settled, nullable(attemptID), now(), sequence)
	return err
}

// effect writes the run's task or message, or says why the target
// refuses it (a skip reason and detail).
func (f *fire) effect(ctx context.Context, o *Occurrence, key string, run int, due time.Time) (reason, detail string, _ error) {
	sc := f.sc
	when := "now"
	if !due.IsZero() {
		when = f.dueText(due)
	}
	switch sc.Target {
	case TargetDelegate:
		d := *f.in.Run
		d.Originator, d.Key, d.Recent, d.Receipt = sc.KeyOwner, key, 0, nil
		d.Brief = strings.TrimRight(d.Brief, "\n") + "\n\n" + fmt.Sprintf("This task is run %d of schedule %s. Finish with task_done.", run, sc.Label())
		peer, err := d.check()
		if err != nil || peer {
			return SkipInvalid, "the template is not a valid delegation", nil
		}
		var id string
		var outcome DelegateOutcome
		if err := f.s.delegateTx(ctx, f.tx, d, delegateDigest(d), false, &id, &outcome, nil); err != nil {
			if errors.Is(err, ErrNameTaken) {
				return "", "", err
			}
			return SkipInvalid, "the delegation was refused: " + errText(err), nil
		}
		if sc.Route != sc.KeyOwner {
			// Later runs belong to the route a claim set.
			var contextID string
			if err := f.tx.QueryRowContext(ctx, `SELECT context_id FROM tasks WHERE id=?`, id).Scan(&contextID); err != nil {
				return "", "", err
			}
			if _, err := f.tx.ExecContext(ctx, `UPDATE tasks SET route=? WHERE id=?`, sc.Route, id); err != nil {
				return "", "", err
			}
			if _, err := f.tx.ExecContext(ctx, `UPDATE contexts SET route=? WHERE id=?`, sc.Route, contextID); err != nil {
				return "", "", err
			}
		}
		o.TaskID = id
	case TargetAgent:
		m, _, err := sendLocked(ctx, f.tx, SendIn{Sender: SchedulePrefix + sc.ID, To: sc.Handle, Recipient: sc.Handle, Key: key, Body: sc.Text,
			Delivery: DeliveryQueue, ScheduleID: sc.ID})
		switch {
		case errors.Is(err, ErrRecipientEnded), errors.Is(err, ErrNotFound):
			return SkipGone, "", nil
		case errors.Is(err, ErrQueueFull):
			return SkipFull, "", nil
		case err != nil:
			return SkipInvalid, "the message was refused: " + errText(err), nil
		}
		o.PeerMessageID = m.ID
	case TargetTask:
		t, err := load(ctx, f.tx, sc.TaskID)
		if err != nil {
			return "", "", err
		}
		text := fmt.Sprintf("Schedule %s sends this message on a timer (run %d, due %s).\n\n%s", sc.Label(), run, when, sc.Text)
		if sc.Routine {
			text = routineRunText(sc, run, when, f.framed)
		}
		m, _, err := message(ctx, f.tx, MessageIn{Originator: t.Originator, TaskID: t.ID, Key: key, Text: text, WhenBusy: FollowUp})
		switch {
		case errors.Is(err, ErrAwaitsOwner):
			return SkipUncertain, "", nil
		case errors.Is(err, ErrCancelRequested), errors.Is(err, ErrBusy):
			return SkipBusy, "", nil
		case err != nil:
			return SkipInvalid, "the message was refused: " + errText(err), nil
		}
		o.MessageID = m.ID
	}
	return "", "", nil
}

// errText is an error's text without the kind it wraps.
func errText(err error) string {
	s := err.Error()
	for _, kind := range []error{ErrInvalid, ErrConflict, ErrNotFound, ErrDenied} {
		s = strings.TrimSuffix(s, ": "+kind.Error())
	}
	return s
}

// skip records count dues (first to last) skipped for reason: folded into the
// schedule's last occurrence when that is a skip of the same reason, else a
// new row and one notice to the route.
func (f *fire) skip(ctx context.Context, first, last time.Time, count int, reason, detail string) error {
	sc := f.sc
	at := now()
	prev, prevErr := scanOccurrence(f.tx.QueryRowContext(ctx, `SELECT `+occurrenceColumns+` FROM schedule_occurrences WHERE schedule_id=? ORDER BY sequence DESC LIMIT 1`, sc.ID))
	if prevErr != nil && !errors.Is(prevErr, ErrNotFound) {
		return prevErr
	}
	if _, err := f.tx.ExecContext(ctx, `UPDATE schedules SET skips=skips+?,updated_at=? WHERE id=?`, count, at, sc.ID); err != nil {
		return err
	}
	if err := scheduleEvent(ctx, f.tx, sc.ID, "schedule.skipped", fmt.Sprintf("%s: %d due(s) %s to %s", reason, count, Stamp(first), Stamp(last))); err != nil {
		return err
	}
	if prevErr == nil && prev.Outcome == Skipped && prev.Reason == reason {
		if _, err := f.tx.ExecContext(ctx, `UPDATE schedule_occurrences SET count=count+?,last_due=?,detail=?,updated_at=? WHERE sequence=?`,
			count, Stamp(last), clipText(detail, 2048), at, prev.Sequence); err != nil {
			return err
		}
		prev.Count += count
		prev.LastDue, prev.Detail = Stamp(last), detail
		if n := len(f.decided); n > 0 && f.decided[n-1].Sequence == prev.Sequence {
			f.decided[n-1] = prev // this evaluation wrote the row it folds into
		} else {
			f.decided = append(f.decided, prev)
		}
		return nil
	}
	res, err := f.tx.ExecContext(ctx, `INSERT INTO schedule_occurrences(schedule_id,due,outcome,reason,detail,count,last_due,created_at,updated_at)
VALUES(?,?,'skipped',?,?,?,?,?,?)`, sc.ID, Stamp(first), reason, clipText(detail, 2048), count, Stamp(last), at, at)
	if err != nil {
		return err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return err
	}
	o, err := scanOccurrence(f.tx.QueryRowContext(ctx, `SELECT `+occurrenceColumns+` FROM schedule_occurrences WHERE sequence=?`, seq))
	if err != nil {
		return err
	}
	f.decided = append(f.decided, o)
	return notifySchedule(ctx, f.tx, sc, "skip:"+strconv.FormatInt(seq, 10), f.skipText(ctx, o, first, last))
}

// skipText is the notice of a streak's first skip: what was skipped, why,
// and what the route can do; of a schedule that ends with this due, to set a
// new one, as an ended one takes no change.
func (f *fire) skipText(ctx context.Context, o Occurrence, first, last time.Time) string {
	sc := f.sc
	lead := fmt.Sprintf("Schedule %s skipped the %s run", sc.Label(), f.dueText(first))
	session := sessionLabel(sc)
	run := ""
	if f.open != nil {
		run = f.open.TaskID
		if run == "" {
			run = sc.TaskID
		}
	}
	then := func(advice string) string {
		// A routine without a further due still has its summary run.
		if _, more := f.spec.Next(last); !more && !sc.Routine {
			advice = " Set a new schedule if it must still run."
		}
		return advice
	}
	switch o.Reason {
	case SkipMissed:
		next := "It has no more run times."
		if n, ok := f.spec.Next(last); ok {
			next = "The next run time is " + f.dueText(n) + "."
		}
		if o.Count > 1 || !first.Equal(last) {
			return fmt.Sprintf("Schedule %s missed %d runs from %s to %s: Cuejack did not run then, the computer slept, or the run came too late for its grace. %s",
				sc.Label(), o.Count, f.dueText(first), f.dueText(last), next)
		}
		return fmt.Sprintf("Schedule %s missed the %s run: Cuejack did not run then, the computer slept, or the run came too late for its grace. %s",
			sc.Label(), f.dueText(first), next)
	case SkipBusy:
		if sc.Target == TargetTask {
			return lead + fmt.Sprintf(": task %s is busy (a turn runs, or a message or its last run waits).", sc.TaskID) + then(" Later dues are skipped until it is free.")
		}
		return lead + fmt.Sprintf(": its last run, task %s, has not ended.", run) + then(" Later dues are skipped until it ends.")
	case SkipPending:
		return lead + fmt.Sprintf(": session %s has not read the last message.", session) + then("")
	case SkipApproval:
		return lead + fmt.Sprintf(": task %s waits for an approval or a question.", run) + then(" Later dues are skipped until it is answered.")
	case SkipUncertain:
		return lead + fmt.Sprintf(": the result of task %s is not known. Only the human owner can resolve it.", run) + then(" Later dues are skipped until then.")
	case SkipTooSoon:
		return lead + ": it came less than 5m after the last run." + then("")
	case SkipGone:
		return lead + fmt.Sprintf(". Session %s ended.", session) +
			then(fmt.Sprintf(" If it was cleared, point the schedule at the new session: cuejack schedule edit %s --agent HANDLE.", sc.Name))
	case SkipFull:
		return lead + fmt.Sprintf(": session %s holds %d messages it did not read.", session, MaxQueued) + then("")
	}
	return lead + ": " + o.Detail + "." + then(" Change the schedule with cuejack schedule edit "+sc.Name+".")
}

// sessionLabel is the target session's handle with its shown name, for the
// text of a schedule notice.
func sessionLabel(sc Schedule) string {
	name, _ := Shown(sc.HandleName, sc.Handle)
	return sc.Handle + " (" + string(name) + ")"
}

// settle settles the schedule's runs in flight. A run still in flight is
// f.open, with the skip reason it gives later dues.
func (f *fire) settle(ctx context.Context) error {
	rows, err := f.tx.QueryContext(ctx, `SELECT `+occurrenceColumns+` FROM schedule_occurrences WHERE schedule_id=? AND outcome='admitted' AND settled=''
ORDER BY sequence`, f.sc.ID)
	if err != nil {
		return err
	}
	var open []Occurrence
	for rows.Next() {
		o, err := scanOccurrence(rows)
		if err != nil {
			rows.Close()
			return err
		}
		open = append(open, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range open {
		settled, attempt, reason, err := f.state(ctx, o)
		if err != nil {
			return err
		}
		if settled == "" {
			oc := o
			f.open, f.openReason = &oc, reason
			continue
		}
		if err := settleOccurrence(ctx, f.tx, o.Sequence, settled, attempt); err != nil {
			return err
		}
		if settled == "ended" && f.sc.Retain == RetainCloseOnEnd {
			if err := closeRun(ctx, f.tx, o.TaskID); err != nil {
				return err
			}
		}
	}
	return nil
}

// state is how an admitted run stands: settled ("" while in flight), the
// attempt that carried a task message, and the skip reason a run in
// flight gives.
func (f *fire) state(ctx context.Context, o Occurrence) (settled, attempt, reason string, _ error) {
	switch {
	case o.Due == DueInitial:
		// A routine's first run: its task's first brief attempt.
		t, err := load(ctx, f.tx, f.sc.TaskID)
		if err != nil {
			return "", "", "", err
		}
		if Terminal(t.State) {
			return "settled", "", "", nil
		}
		var phase string
		if o.AttemptID != "" {
			if err := f.tx.QueryRowContext(ctx, `SELECT phase FROM attempts WHERE id=?`, o.AttemptID).Scan(&phase); err != nil {
				return "", "", "", err
			}
		}
		// Before its attempt, or with one the host never took (the brief
		// goes again), the run has not started.
		return attemptState(phase, t.Reason, o.AttemptID, o.AttemptID == "" || phase == PhaseUnsent)
	case o.TaskID != "":
		t, err := load(ctx, f.tx, o.TaskID)
		if err != nil {
			return "", "", "", err
		}
		if Terminal(t.State) {
			return "ended", "", "", nil
		}
		if r := taskWait(t); r != "" {
			return "", "", r, nil
		}
		return "", "", SkipBusy, nil
	case o.PeerMessageID != "":
		var state string
		if err := f.tx.QueryRowContext(ctx, `SELECT state FROM peer_messages WHERE id=?`, o.PeerMessageID).Scan(&state); err != nil {
			return "", "", "", err
		}
		switch state {
		case MessageDelivered, MessageAcked:
			return state, "", "", nil
		case MessageQueued:
			return "", "", SkipPending, nil
		}
		return "gone", "", "", nil
	case o.MessageID != "":
		var state, attemptID, phase, taskReason string
		if err := f.tx.QueryRowContext(ctx, `SELECT m.state,COALESCE(m.attempt_id,''),COALESCE(a.phase,''),COALESCE(t.reason,'') FROM messages m
JOIN tasks t ON t.id=m.task_id LEFT JOIN attempts a ON a.id=m.attempt_id WHERE m.id=?`, o.MessageID).Scan(&state, &attemptID, &phase, &taskReason); err != nil {
			return "", "", "", err
		}
		if state == "dropped" {
			return "dropped", "", "", nil
		}
		return attemptState(phase, taskReason, attemptID, state == "queued")
	}
	return "settled", "", "", nil
}

// attemptState is how a run its attempt carries stands: in flight while
// the work is uncertain, queued, waits for an input or runs; else settled.
func attemptState(phase, taskReason, attemptID string, queued bool) (settled, attempt, reason string, _ error) {
	switch {
	case taskReason == ReasonOwnerResolution || phase == PhaseUncertain:
		return "", "", SkipUncertain, nil
	case queued:
		return "", "", SkipBusy, nil
	case taskReason == ReasonApproval || taskReason == ReasonQuestion:
		return "", "", SkipApproval, nil
	case phase == PhasePending || phase == PhaseRunning || phase == PhaseCancelling || phase == PhaseDraining:
		return "", "", SkipBusy, nil
	}
	return "settled", attemptID, "", nil
}

// closeRun closes the context of a run whose task ended, for a closeOnEnd
// schedule, when no other task of the context is open.
func closeRun(ctx context.Context, tx *sql.Tx, taskID string) error {
	var contextID string
	if err := tx.QueryRowContext(ctx, `SELECT context_id FROM tasks WHERE id=?`, taskID).Scan(&contextID); err != nil {
		return err
	}
	c, err := contextByID(ctx, tx, contextID)
	if err != nil || c.Closed {
		return err
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE context_id=? AND state NOT IN ('completed','failed','canceled','rejected')`, c.ID).
		Scan(&active); err != nil || active > 0 {
		return err
	}
	_, err = closeContext(ctx, tx, c, false)
	return err
}

// manual admits a manual run now; a run not admitted is refused with its
// reason, and nothing is recorded.
func (f *fire) manual(ctx context.Context) error {
	sc := f.sc
	if sc.State == ScheduleEnded {
		return ErrScheduleEnded
	}
	if sc.State == ScheduleFinalPending {
		return ErrSummaryPending
	}
	if !sc.Until.IsZero() && !f.in.At.Before(sc.Until) {
		return &RunRefused{Reason: "until", Detail: "the schedule's end time passed"}
	}
	reason, detail, err := f.admission(ctx, time.Time{})
	if err != nil {
		return err
	}
	if reason != "" {
		if detail == "" {
			detail = refusedWords(reason)
		}
		return &RunRefused{Reason: reason, Detail: detail}
	}
	if err := f.admit(ctx, "manual:"+strconv.Itoa(sc.ManualRuns+1), time.Time{}); err != nil {
		return err
	}
	return f.endIfDone(ctx)
}

func refusedWords(reason string) string {
	switch reason {
	case SkipBusy:
		return "its last run, or its target task, has not settled"
	case SkipPending:
		return "the session has not read the last message"
	case SkipApproval:
		return "its last run waits for an approval or a question"
	case SkipUncertain:
		return "the result of its last run is not known; only the human owner can resolve it"
	case SkipGone:
		return "the session ended"
	case SkipFull:
		return "the session holds 100 messages it did not read"
	}
	return reason
}

// SettleSchedules settles the runs in flight of every schedule that has
// one (closing closeOnEnd contexts), so views and closes do not wait for
// a due.
func (s *Store) SettleSchedules(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT schedule_id FROM schedule_occurrences WHERE outcome='admitted' AND settled=''`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		err := s.inTx(ctx, func(tx *sql.Tx) error {
			sc, err := scheduleByID(ctx, tx, id)
			if err != nil {
				return err
			}
			spec, err := sc.Spec()
			if err != nil {
				return err
			}
			f := &fire{s: s, tx: tx, sc: sc, spec: spec}
			return f.settle(ctx)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
