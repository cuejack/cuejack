package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/schedule"
)

// ScheduleChange is a pause, resume, edit or delete of a schedule by its
// route (Route; the owner: Owner), at the wall time At.
type ScheduleChange struct {
	ID    string
	Route string
	Owner bool
	At    time.Time
}

func changeable(ctx context.Context, tx *sql.Tx, c ScheduleChange) (Schedule, error) {
	sc, err := scheduleByID(ctx, tx, c.ID)
	if err != nil {
		return sc, err
	}
	if !c.Owner && sc.Route != c.Route {
		return Schedule{}, ErrNotFound
	}
	if sc.State == ScheduleEnded {
		return Schedule{}, ErrScheduleEnded
	}
	return sc, nil
}

// PauseSchedule stops its fires until resume.
func (s *Store) PauseSchedule(ctx context.Context, c ScheduleChange) (Schedule, error) {
	var out Schedule
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		sc, err := changeable(ctx, tx, c)
		if err != nil {
			return err
		}
		if sc.State == ScheduleActive {
			// A routine's wait ends at its pause.
			taskID, attemptID, err := routineWaiting(ctx, tx, sc.ID)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE schedules SET state='paused',revision=revision+1,updated_at=? WHERE id=?`, now(), sc.ID); err != nil {
				return err
			}
			if err := scheduleEvent(ctx, tx, sc.ID, "schedule.paused", ""); err != nil {
				return err
			}
			if attemptID != "" {
				if err := pauseRoutine(ctx, tx, sc, taskID, attemptID); err != nil {
					return err
				}
			}
		}
		out, err = scheduleByID(ctx, tx, sc.ID)
		return err
	})
	return out, err
}

// ResumeSchedule makes a paused schedule active again from the next due after
// now.
func (s *Store) ResumeSchedule(ctx context.Context, c ScheduleChange) (Schedule, error) {
	var out Schedule
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		sc, err := changeable(ctx, tx, c)
		if err != nil {
			return err
		}
		if sc.State == SchedulePaused {
			pause, err := lastPause(ctx, tx, sc.ID)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE schedules SET state='active',revision=revision+1,updated_at=? WHERE id=?`, now(), sc.ID); err != nil {
				return err
			}
			if err := scheduleEvent(ctx, tx, sc.ID, "schedule.resumed", ""); err != nil {
				return err
			}
			if err := s.foldPassed(ctx, tx, sc.ID, c.At); err != nil {
				return err
			}
			if sc.Routine {
				if err := resumeRoutine(ctx, tx, sc, pause); err != nil {
					return err
				}
			}
		}
		out, err = scheduleByID(ctx, tx, sc.ID)
		return err
	})
	return out, err
}

// foldPassed records the dues of a schedule up to at as one missed row
// and moves its cursor past them, then ends it when no due remains.
func (s *Store) foldPassed(ctx context.Context, tx *sql.Tx, id string, at time.Time) error {
	sc, err := scheduleByID(ctx, tx, id)
	if err != nil {
		return err
	}
	spec, err := sc.Spec()
	if err != nil {
		return err
	}
	f := &fire{s: s, tx: tx, sc: sc, spec: spec, in: FireIn{At: at}}
	if !sc.NextDue.IsZero() && !sc.NextDue.After(at) {
		latest, older, of, _, _ := spec.Passed(sc.NextDue, at)
		first := latest
		if older > 0 {
			first = of
		}
		if err := f.skip(ctx, first, latest, older+1, SkipMissed, ""); err != nil {
			return err
		}
		next, more := spec.Next(latest)
		if _, err := tx.ExecContext(ctx, `UPDATE schedules SET cursor=?,next_due=?,updated_at=? WHERE id=?`, Stamp(latest), nullTime(next, more), now(), id); err != nil {
			return err
		}
	}
	return f.endIfDone(ctx)
}

// DeleteSchedule ends a schedule (reason deleted); its rows stay.
func (s *Store) DeleteSchedule(ctx context.Context, c ScheduleChange) (Schedule, error) {
	var out Schedule
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		sc, err := changeable(ctx, tx, c)
		if err != nil {
			return err
		}
		by := c.Route
		if c.Owner {
			by = ""
		}
		// A routine's wait ends at its delete.
		taskID, attemptID, err := routineWaiting(ctx, tx, sc.ID)
		if err != nil {
			return err
		}
		if err := endSchedule(ctx, tx, sc, EndDeleted, by); err != nil {
			return err
		}
		if attemptID != "" {
			if err := deleteRoutine(ctx, tx, sc, taskID, attemptID); err != nil {
				return err
			}
		}
		out, err = scheduleByID(ctx, tx, sc.ID)
		return err
	})
	return out, err
}

// ScheduleEdit changes a schedule from its next due on: nil fields stay. Until
// with ClearUntil removes the cutoff; MaxRuns 0 with ClearMaxRuns removes the
// budget; ClearGrace the fixed grace.
type ScheduleEdit struct {
	ScheduleChange
	Name       *string
	Cadence    *schedule.Cadence
	Zone       *string
	Until      *time.Time
	ClearUntil bool
	MaxRuns    *int
	Grace      *time.Duration
	ClearGrace bool
	Text       *string
	Handle     *string
	Template   *Template
	Retain     *string
}

// EditSchedule applies an edit in one transaction: the next due is
// recomputed from the later of now and the cursor, so a due already
// decided is never decided again; a schedule the edit leaves with no
// admissible due ends.
func (s *Store) EditSchedule(ctx context.Context, e ScheduleEdit) (Schedule, error) {
	var out Schedule
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		sc, err := changeable(ctx, tx, e.ScheduleChange)
		if err != nil {
			return err
		}
		if sc.State == ScheduleFinalPending {
			return ErrSummaryPending
		}
		in := ScheduleIn{Name: sc.Name, Route: sc.Route, KeyOwner: sc.KeyOwner, SetBy: sc.SetBy, Target: sc.Target, Template: sc.Template, Text: sc.Text,
			Handle: sc.Handle, TaskID: sc.TaskID, Cadence: sc.Cadence, Zone: sc.Zone, Start: sc.Start, Until: sc.Until, MaxRuns: sc.MaxRuns,
			Grace: sc.Grace, Retain: sc.Retain, Routine: sc.Routine}
		var changed []string
		if e.Name != nil {
			in.Name, changed = *e.Name, append(changed, "name")
		}
		if e.Cadence != nil {
			in.Cadence, changed = *e.Cadence, append(changed, "cadence")
		}
		if e.Zone != nil {
			in.Zone, changed = *e.Zone, append(changed, "tz")
		}
		if e.Until != nil {
			in.Until, changed = *e.Until, append(changed, "until")
		}
		if e.ClearUntil {
			in.Until, changed = time.Time{}, append(changed, "until")
		}
		if e.MaxRuns != nil {
			in.MaxRuns, changed = *e.MaxRuns, append(changed, "max-runs")
		}
		if e.Grace != nil {
			in.Grace, changed = e.Grace, append(changed, "grace")
		}
		if e.ClearGrace {
			in.Grace, changed = nil, append(changed, "grace")
		}
		if e.Text != nil {
			in.Text, changed = *e.Text, append(changed, "text")
		}
		if e.Template != nil {
			in.Template, changed = e.Template, append(changed, "template")
		}
		if e.Retain != nil {
			in.Retain, changed = *e.Retain, append(changed, "retain")
		}
		if e.Handle != nil {
			if sc.Target != TargetAgent {
				return ErrInvalid
			}
			if err := scheduleRecipient(ctx, tx, *e.Handle); err != nil {
				return err
			}
			in.Handle, changed = *e.Handle, append(changed, "agent")
		}
		if err := in.check(); err != nil {
			return err
		}
		spec, err := schedule.New(in.Cadence, in.Zone, in.Start, in.Until)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		from := e.At
		if sc.Cursor.After(from) {
			from = sc.Cursor
		}
		next, more := spec.Next(from)
		if sc.Cadence.Once() && e.Cadence == nil {
			// A one-time schedule that has not ended still owes its due.
			next, more = spec.First()
		}
		template, cadence := "{}", []byte(nil)
		if in.Template != nil {
			b, err := json.Marshal(in.Template)
			if err != nil {
				return err
			}
			template = string(b)
		}
		if cadence, err = json.Marshal(in.Cadence); err != nil {
			return err
		}
		var grace, maxRuns, until any
		if in.Grace != nil {
			grace = in.Grace.Milliseconds()
		}
		if in.MaxRuns > 0 {
			maxRuns = in.MaxRuns
		}
		if !spec.Until.IsZero() {
			until = Stamp(spec.Until)
		}
		_, err = tx.ExecContext(ctx, `UPDATE schedules SET name=?,template=?,text=?,handle=?,cadence=?,tz=?,until_at=?,max_runs=?,grace_ms=?,retain=?,next_due=?,
revision=revision+1,updated_at=? WHERE id=?`, in.Name, template, in.Text, nullable(in.Handle), string(cadence), schedule.ZoneName(spec.Zone), until, maxRuns,
			grace, in.Retain, nullTime(next, more), now(), sc.ID)
		if isUnique(err) {
			return ErrScheduleName
		}
		if err != nil {
			return err
		}
		if err := scheduleEvent(ctx, tx, sc.ID, "schedule.edited", strings.Join(changed, ",")); err != nil {
			return err
		}
		sc, err = scheduleByID(ctx, tx, sc.ID)
		if err != nil {
			return err
		}
		f := &fire{s: s, tx: tx, sc: sc, spec: spec, in: FireIn{At: e.At}}
		if err := f.endIfDone(ctx); err != nil {
			return err
		}
		out, err = scheduleByID(ctx, tx, sc.ID)
		return err
	})
	return out, err
}

// ClaimSchedule moves a schedule's route to originator, with its pending
// schedule notices, in one transaction. A task target follows its task's claim
// instead (ErrInvalid here).
func (s *Store) ClaimSchedule(ctx context.Context, id, originator string) (Schedule, error) {
	if !short(originator) {
		return Schedule{}, ErrInvalid
	}
	var out Schedule
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		sc, err := scheduleByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if sc.State == ScheduleEnded {
			return ErrScheduleEnded
		}
		if sc.Target == TargetTask {
			return ErrInvalid
		}
		mine, err := grantOf(ctx, tx, originator)
		if err != nil {
			return err
		}
		if theirs, err := grantOf(ctx, tx, sc.Route); err != nil {
			return err
		} else if theirs != mine {
			return ErrOtherGrant
		}
		if err := moveSchedule(ctx, tx, sc, originator, sc.Name); err != nil {
			return err
		}
		out, err = scheduleByID(ctx, tx, id)
		return err
	})
	return out, err
}

// moveSchedule sets a schedule's route, under the name given (its own, or
// one free in the new route), bumps its routing version, moves the
// notices its prior route holds at the prior routing version and tells
// the old route. A notice addressed to an earlier holder (its claim
// notice) stays with that holder.
func moveSchedule(ctx context.Context, tx *sql.Tx, sc Schedule, originator, name string) error {
	if sc.Route == originator {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE schedules SET route=?,name=?,route_version=route_version+1,revision=revision+1,updated_at=? WHERE id=?`,
		originator, name, now(), sc.ID)
	if isUnique(err) {
		return ErrScheduleName
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notices SET originator=?,route_version=?
WHERE schedule_id=? AND originator=? AND route_version=? AND acked_at IS NULL AND superseded_at IS NULL`,
		originator, sc.RouteVersion+1, sc.ID, sc.Route, sc.RouteVersion); err != nil {
		return err
	}
	if err := scheduleEvent(ctx, tx, sc.ID, "schedule.claimed", sc.Route+" -> "+originator); err != nil {
		return err
	}
	if sc.Route == "" {
		return nil
	}
	old := sc
	var version int64
	if err := tx.QueryRowContext(ctx, `SELECT route_version FROM schedules WHERE id=?`, sc.ID).Scan(&version); err != nil {
		return err
	}
	// The old route is told on its own stream, outside the schedule's route.
	nid, err := identifier("ntc_")
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,route_version,kind,fact,schedule_id,detail,created_at) VALUES(?,?,?,'schedule',?,?,?,?)
ON CONFLICT(fact) DO NOTHING`, nid, old.Route, version, "schedule:"+sc.ID+":claimed:"+strconv.FormatInt(version, 10), sc.ID,
		fmt.Sprintf("Schedule %s was claimed by %s. Its runs and notices go there now.", sc.Label(), originator), now())
	return err
}

// endTaskSchedules ends the schedules that target a task, in the transaction
// that ends the task.
func endTaskSchedules(ctx context.Context, tx *sql.Tx, taskID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+scheduleColumns+scheduleFrom+` WHERE s.task_id=? AND s.state<>'ended'`, taskID)
	if err != nil {
		return err
	}
	var list []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			rows.Close()
			return err
		}
		list = append(list, sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, sc := range list {
		if err := endSchedule(ctx, tx, sc, EndTaskEnded, ""); err != nil {
			return err
		}
	}
	return nil
}

// followTaskClaim moves the schedules that target a task to the task's new
// holder, in the claim's transaction.
func followTaskClaim(ctx context.Context, tx *sql.Tx, taskID, originator string) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+scheduleColumns+scheduleFrom+` WHERE s.task_id=? AND s.state<>'ended'`, taskID)
	if err != nil {
		return err
	}
	var list []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			rows.Close()
			return err
		}
		list = append(list, sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, sc := range list {
		name, err := freeScheduleName(ctx, tx, originator, sc)
		if err != nil {
			return err
		}
		if err := moveSchedule(ctx, tx, sc, originator, name); err != nil {
			return err
		}
	}
	return nil
}

// freeScheduleName is a name for sc that no other schedule of route uses
// (among those not ended): its own, else its own with " (2)", " (3)" and
// so on, else its id. A schedule's name never fails a task's claim.
func freeScheduleName(ctx context.Context, tx *sql.Tx, route string, sc Schedule) (string, error) {
	taken := func(name string) (bool, error) {
		var n int
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM schedules WHERE COALESCE(route,'')=? AND name=? AND state<>'ended' AND id<>?`,
			route, name, sc.ID).Scan(&n)
		return n > 0, err
	}
	for i := 1; i <= 100; i++ {
		name := sc.Name
		if i > 1 {
			suffix := " (" + strconv.Itoa(i) + ")"
			name = clipText(sc.Name, MaxScheduleName-len(suffix)-4) + suffix
		}
		if used, err := taken(name); err != nil || !used {
			return name, err
		}
	}
	return sc.ID, nil // ids are unique, so no schedule has this name
}
