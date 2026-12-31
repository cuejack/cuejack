package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cuejack/cuejack/internal/schedule"
	"github.com/cuejack/cuejack/internal/task"
)

// RoutineRequest makes a delegation a Routine (例行任务): the task and a schedule
// that sends it a run on its cadence, in one transaction.
type RoutineRequest struct {
	Every   string `json:"every,omitempty"`
	Cron    string `json:"cron,omitempty"`
	Zone    string `json:"tz,omitempty"`
	Until   string `json:"until,omitempty"`
	MaxRuns int    `json:"maxRuns,omitempty"`
	Grace   string `json:"grace,omitempty"`
	Text    string `json:"text,omitempty"`
}

// RoutineView is a task's routine.
type RoutineView struct {
	ScheduleID string `json:"scheduleId"`
	Name       string `json:"name"`
	// State is active, paused, final-pending (its summary turn waits) or
	// ended, with EndReason.
	State     string `json:"state"`
	EndReason string `json:"endReason,omitempty"`
	Cadence   string `json:"cadence"`
	Zone      string `json:"tz"`
	NextRun   string `json:"nextRun,omitempty"`
	Until     string `json:"until,omitempty"`
	MaxRuns   int    `json:"maxRuns,omitempty"`
	Runs      int    `json:"runs"`
	Skips     int    `json:"skips,omitempty"`
	// LastRun is the newest run or skip of the routine.
	LastRun *ScheduleOccurrence `json:"lastRun,omitempty"`
}

// routineIn checks a delegation's routine and resolves it at now: the
// cadence (every or cron, never at), the zone, the cutoff and the budget.
// Given keeps the request as written for the delegation's digest.
func (s *Service) routineIn(ctx context.Context, role Role, in DelegateRequest) (*task.RoutineIn, error) {
	r := in.Routine
	zone, err := schedule.Zone(r.Zone)
	if err != nil {
		return nil, fail(InvalidArgument, err.Error())
	}
	now := s.now()
	if r.Every == "" && r.Cron == "" {
		return nil, fail(InvalidArgument, "A routine runs on every or cron.")
	}
	cadence, err := parseCadence(r.Every, r.Cron, "", zone, now)
	if err != nil {
		return nil, err
	}
	var until time.Time
	if r.Until != "" {
		if until, err = schedule.ParseTime(r.Until, zone); err != nil {
			return nil, fail(InvalidArgument, "until: "+err.Error())
		}
		if !until.After(now) {
			return nil, fail(InvalidArgument, "until must be in the future.")
		}
	}
	if r.MaxRuns < 0 {
		return nil, fail(InvalidArgument, "maxRuns must be at least 1.")
	}
	grace, err := parseGrace(r.Grace)
	if err != nil {
		return nil, err
	}
	out := &task.RoutineIn{Name: in.Title, Cadence: cadence, Zone: schedule.ZoneName(zone), Start: now, Until: until, MaxRuns: r.MaxRuns, Grace: grace,
		Text: r.Text}
	if out.Name == "" {
		out.Name = in.Name
	}
	spec, err := schedule.New(cadence, out.Zone, now, out.Until)
	if err != nil {
		return nil, fail(InvalidArgument, err.Error())
	}
	if _, ok := spec.First(); !ok {
		return nil, fail(InvalidArgument, "The cadence has no due before until. Change the cadence or until.")
	}
	if out.SetBy, err = s.setBy(ctx, in.Originator, role == Owner); err != nil {
		return nil, err
	}
	if out.Given, err = routineGiven(*r); err != nil {
		return nil, err
	}
	return out, nil
}

// routineGiven is a routine request as written, for the delegation's
// digest.
func routineGiven(r RoutineRequest) (string, error) {
	b, err := json.Marshal(r)
	return string(b), err
}

// wireRoutine is a task's routine view, nil for none.
func wireRoutine(r *task.Routine) *RoutineView {
	if r == nil {
		return nil
	}
	sc := r.Schedule
	v := &RoutineView{ScheduleID: sc.ID, Name: sc.Name, State: sc.State, EndReason: sc.EndReason, Zone: sc.Zone, MaxRuns: sc.MaxRuns,
		Runs: sc.Runs, Skips: sc.Skips}
	if spec, err := sc.Spec(); err == nil {
		v.Cadence = spec.Describe()
	}
	if !sc.NextDue.IsZero() && sc.State == task.ScheduleActive {
		v.NextRun = task.Stamp(sc.NextDue)
	}
	if !sc.Until.IsZero() {
		v.Until = task.Stamp(sc.Until)
	}
	if r.Last != nil {
		last := wireOccurrence(*r.Last)
		v.LastRun = &last
	}
	return v
}
