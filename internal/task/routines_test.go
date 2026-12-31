package task

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/schedule"
)

var errCrash = errors.New("crash")

// routine delegates a routine of the fixture's originator: every hour
// from t0, titled "mail".
func (f *fixture) routine(key string, edit ...func(*RoutineIn)) (Task, Schedule) {
	f.t.Helper()
	r := &RoutineIn{Cadence: schedule.Cadence{Every: time.Hour}, Zone: "UTC", Start: t0, Given: "every 1h"}
	for _, e := range edit {
		e(r)
	}
	tk := f.delegate(key, "check the mail", func(d *Delegate) { d.Title, d.Routine = "mail", r })
	got := f.get(tk.ID)
	if got.Routine == nil {
		f.t.Fatal("no routine")
	}
	return got, got.Routine.Schedule
}

// firstRun runs the routine's brief to an idle end without a report.
func (f *fixture) firstRun(tk Task) (string, *Attempt) {
	f.t.Helper()
	ses := f.session(tk)
	a := f.start(ses)
	f.idle(ses, a)
	return ses, a
}

func (f *fixture) taskNotices(taskID, kind string) []Notice {
	f.t.Helper()
	var out []Notice
	for _, n := range f.notices() {
		if n.TaskID == taskID && n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}

func (f *fixture) queued(taskID string) int {
	var n int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM messages WHERE task_id=? AND state='queued'`, taskID).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// The brief is run 1, bound to the occurrence initial.
func TestRoutineFirstRunWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	if !strings.HasSuffix(tk.Brief, "This task is a routine: schedule 'mail' sends you a message for each later run. Do the first check now. "+
		"Send findings that need attention to your originator. End your turn without task_done unless the routine is over.") {
		t.Fatal(tk.Brief)
	}
	if sc.Runs != 1 || !sc.Routine || sc.Target != TargetTask || !sc.NextDue.Equal(t0.Add(time.Hour)) || sc.Route != "orig" {
		t.Fatalf("%+v", sc)
	}
	if list := f.occurrences(sc.ID); len(list) != 1 || list[0].Due != DueInitial || list[0].Outcome != Admitted || list[0].Run != 1 {
		t.Fatal(list)
	}
	// While the brief has not run, the first due is skipped busy.
	_, a := f.firstRun(tk)
	got := f.state(tk.ID, Working)
	if got.Waiting != "Next run at "+clock(Stamp(t0.Add(time.Hour)))+" (routine 'mail')." || got.Background != nil {
		t.Fatalf("%q %+v", got.Waiting, got.Background)
	}
	if n := f.taskNotices(tk.ID, NoticeIdle); len(n) != 0 {
		t.Fatal(n)
	}
	if o := f.occurrences(sc.ID)[0]; o.Settled != "settled" || o.AttemptID != a.ID {
		t.Fatal(o)
	}
	if got.Routine.Last == nil || got.Routine.Last.Due != DueInitial {
		t.Fatalf("%+v", got.Routine)
	}
}

// A later run is the schedule's message.
func TestRoutineRunWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k", func(r *RoutineIn) { r.Text = "Look at the inbox." })
	ses, _ := f.firstRun(tk)
	o := f.fire(sc, t0.Add(time.Hour)).Decided[0]
	if o.Outcome != Admitted || o.Run != 2 {
		t.Fatal(o)
	}
	m, err := f.s.MessageByID(f.ctx, o.MessageID)
	if err != nil || m.Text != "Routine 'mail', run 2, due 2026-10-26 10:00 UTC. Run one check of this routine. "+
		"Send findings that need attention to your originator. End your turn without task_done unless the routine is over.\n\nLook at the inbox." {
		t.Fatalf("%q %v", m.Text, err)
	}
	b := f.start(ses)
	if b == nil || b.MessageID != o.MessageID {
		t.Fatalf("%+v", b)
	}
	f.idle(ses, b)
	got := f.state(tk.ID, Working)
	if !strings.HasPrefix(got.Waiting, "Next run at ") || len(f.taskNotices(tk.ID, NoticeIdle)) != 0 {
		t.Fatal(got.Waiting, f.notices())
	}
	if o := f.fire(f.sched(sc.ID), t0.Add(2*time.Hour)).Decided[0]; o.Outcome != Admitted || o.Run != 3 {
		t.Fatal(o)
	}
}

func TestRoutineMaxRunsOneMustReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k", func(r *RoutineIn) { r.MaxRuns = 1 })
	if sc.State != ScheduleEnded || sc.EndReason != EndMaxRuns || !strings.HasSuffix(tk.Brief, routineLastText) {
		t.Fatalf("%+v %q", sc, tk.Brief)
	}
	// It ended as any schedule does.
	f.routine("k", func(r *RoutineIn) { r.MaxRuns = 1 })
	if n := f.scheduleNotices("orig"); len(n) != 1 || !strings.Contains(n[0].Detail, "it made the number of runs it was set for") {
		t.Fatal(n)
	}
	f.firstRun(tk)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if len(f.taskNotices(tk.ID, NoticeIdle)) != 1 {
		t.Fatal(f.notices())
	}
	due, err := f.s.DueSchedules(f.ctx, t0.Add(48*time.Hour))
	if err != nil || len(due) != 0 {
		t.Fatal(due, err)
	}
}

func TestPausedRoutineIsNoReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	f.firstRun(tk)
	if _, err := f.s.PauseSchedule(f.ctx, ScheduleChange{ID: sc.ID, Route: "orig", At: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	n := f.taskNotices(tk.ID, NoticeIdle)
	if len(n) != 1 || n[0].Detail != "Routine 'mail' is paused. Resume it, send to the task, or cancel it." {
		t.Fatal(n)
	}
	// A run that ends while its routine is paused is no-report, with the
	// same detail.
	f2 := newFixture(t)
	tk2, sc2 := f2.routine("k")
	ses := f2.session(tk2)
	a := f2.start(ses)
	if _, err := f2.s.PauseSchedule(f2.ctx, ScheduleChange{ID: sc2.ID, Route: "orig", At: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	f2.idle(ses, a)
	f2.state(tk2.ID, InputRequired+"/"+ReasonNoReport)
	if n := f2.taskNotices(tk2.ID, NoticeIdle); len(n) != 1 || !strings.HasSuffix(n[0].Detail, "Routine 'mail' is paused. Resume it, send to the task, or cancel it.") {
		t.Fatal(n)
	}
	if _, err := f2.s.ResumeSchedule(f2.ctx, ScheduleChange{ID: sc2.ID, Route: "orig", At: t0.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	f2.state(tk2.ID, Working)
}

// After the pause, an ordinary message ran and ended without a report.
func TestResumeRestoresOnlyItsOwnPause(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	ses, _ := f.firstRun(tk)
	change := ScheduleChange{ID: sc.ID, Route: "orig", At: t0.Add(time.Minute)}
	if _, err := f.s.PauseSchedule(f.ctx, change); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ResumeSchedule(f.ctx, change); err != nil {
		t.Fatal(err)
	}
	got := f.state(tk.ID, Working)
	if !strings.HasPrefix(got.Waiting, "Next run at ") || len(f.taskNotices(tk.ID, NoticeIdle)) != 0 {
		t.Fatal(got.Waiting, f.notices())
	}
	if _, err := f.s.PauseSchedule(f.ctx, change); err != nil {
		t.Fatal(err)
	}
	f.message(tk.ID, "m1", "also look at the spam folder", FollowUp)
	b := f.start(ses)
	f.idle(ses, b)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if _, err := f.s.ResumeSchedule(f.ctx, change); err != nil {
		t.Fatal(err)
	}
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
}

func TestDeletedScheduleEndsTheWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	f.firstRun(tk)
	if _, err := f.s.DeleteSchedule(f.ctx, ScheduleChange{ID: sc.ID, Route: "orig", At: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if n := f.taskNotices(tk.ID, NoticeIdle); len(n) != 1 || !strings.Contains(n[0].Detail, "Routine 'mail' was deleted.") {
		t.Fatal(n)
	}
	if got := f.sched(sc.ID); got.State != ScheduleEnded || got.EndReason != EndDeleted {
		t.Fatalf("%+v", got)
	}
}

func TestHarnessErrorRunIsNoReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	ses := f.session(tk)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"},
		Observation{Kind: ObsIdle, AttemptID: a.ID, HarnessError: "API Error: 529 overloaded"})
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if n := f.taskNotices(tk.ID, NoticeIdle); len(n) != 1 || !strings.Contains(n[0].Detail, "529") {
		t.Fatal(n)
	}
	if got := f.sched(sc.ID); got.State != ScheduleActive {
		t.Fatal(got.State)
	}
	if o := f.fire(sc, t0.Add(time.Hour)).Decided[0]; o.Outcome != Admitted {
		t.Fatal(o)
	}
}

func TestOrdinaryMessageWithoutReportIsNoReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	ses, _ := f.firstRun(tk)
	f.message(tk.ID, "m1", "what did you find?", FollowUp)
	b := f.start(ses)
	if b == nil {
		t.Fatal("the message started no turn")
	}
	f.idle(ses, b)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if len(f.taskNotices(tk.ID, NoticeIdle)) != 1 {
		t.Fatal(f.notices())
	}
	if got := f.sched(sc.ID); got.State != ScheduleActive {
		t.Fatal(got.State)
	}
	if o := f.fire(sc, t0.Add(time.Hour)).Decided[0]; o.Outcome != Admitted {
		t.Fatal(o)
	}
}

func TestFinalFramingAtLastDue(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k", func(r *RoutineIn) { r.Until = t0.Add(150 * time.Minute) })
	ses, _ := f.firstRun(tk)
	o := f.fire(sc, t0.Add(time.Hour)).Decided[0]
	b := f.start(ses)
	f.idle(ses, b)
	f.state(tk.ID, Working)
	o = f.fire(f.sched(sc.ID), t0.Add(2*time.Hour)).Decided[0]
	m, _ := f.s.MessageByID(f.ctx, o.MessageID)
	if !strings.HasSuffix(m.Text, "Send findings that need attention to your originator. "+routineLastText) {
		t.Fatal(m.Text)
	}
	if got := f.sched(sc.ID); got.State != ScheduleEnded || got.EndReason != EndUntil {
		t.Fatalf("%+v", got)
	}
	c := f.start(ses)
	f.idle(ses, c)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
}

func TestFinalRunWithoutReportIsNoReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc, ses := f.busyAtUntil()
	f.fire(f.sched(sc.ID), t0.Add(91*time.Minute))
	s := f.start(ses)
	f.idle(ses, s)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	if got := f.sched(sc.ID); got.State != ScheduleEnded || got.EndReason != EndUntil {
		t.Fatalf("%+v", got)
	}
}

// busyAtUntil is a routine until t0+90m whose brief still runs at its
// last due (10:00): the due is skipped busy and the cutoff makes the
// routine final-pending; the brief then ends without a report.
func (f *fixture) busyAtUntil() (Task, Schedule, string) {
	f.t.Helper()
	tk, sc := f.routine("k", func(r *RoutineIn) { r.Until = t0.Add(90 * time.Minute) })
	ses := f.session(tk)
	a := f.start(ses)
	out := f.fire(sc, t0.Add(time.Hour))
	if o := out.Decided[0]; o.Reason != SkipBusy || out.Schedule.State != ScheduleFinalPending || out.Schedule.EndReason != EndUntil {
		f.t.Fatalf("%+v %+v", o, out.Schedule)
	}
	f.idle(ses, a)
	got := f.state(tk.ID, Working)
	if got.Waiting != "Final summary pending (routine 'mail')." || len(f.taskNotices(tk.ID, NoticeIdle)) != 0 {
		f.t.Fatal(got.Waiting, f.notices())
	}
	return tk, f.sched(sc.ID), ses
}

// The run is busy at the cutoff.
func TestBusyAtUntil(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc, ses := f.busyAtUntil()
	// The run's wait set the summary due now, which wakes the timer.
	if sc.NextDue.After(time.Now()) {
		t.Fatal("the summary is not due", sc.NextDue)
	}
	due, err := f.s.DueSchedules(f.ctx, time.Now().Add(time.Second))
	if err != nil || len(due) != 1 {
		t.Fatal(due, err)
	}
	out := f.fire(sc, t0.Add(91*time.Minute))
	o := out.Decided[0]
	if o.Due != DueFinal || o.Outcome != Admitted || out.Schedule.State != ScheduleEnded || out.Schedule.EndReason != EndUntil || out.Schedule.Runs != 1 {
		t.Fatalf("%+v %+v", o, out.Schedule)
	}
	m, _ := f.s.MessageByID(f.ctx, o.MessageID)
	if m.Text != "Routine 'mail' ended at 2026-10-26 10:30 UTC. Do not start a new check. Call task_done with a summary of the whole routine." ||
		m.Key != ScheduleKey(sc.ID, DueFinal) {
		t.Fatalf("%+v", m)
	}
	s := f.start(ses)
	f.report(ses, s, "succeeded", false)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(s), StopReason: "end_turn"})
	f.state(tk.ID, Completed)
	if n := f.scheduleNotices("orig"); len(n) == 0 || !strings.Contains(n[len(n)-1].Detail, "it reached its end time") {
		t.Fatal(n)
	}
}

func TestApprovalAtUntil(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k", func(r *RoutineIn) { r.Until = t0.Add(90 * time.Minute) })
	ses := f.session(tk)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1",
		ToolCall: raw(map[string]string{"toolCallId": "c1"}), Options: raw([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})}})
	out := f.fire(sc, t0.Add(time.Hour))
	if o := out.Decided[0]; o.Reason != SkipApproval || out.Schedule.State != ScheduleFinalPending {
		t.Fatalf("%+v %+v", o, out.Schedule)
	}
	at := t0.Add(61 * time.Minute)
	out = f.fire(out.Schedule, at)
	if len(out.Decided) != 0 || out.Schedule.State != ScheduleFinalPending || !out.Schedule.NextDue.Equal(at.Add(FinalRetry)) {
		t.Fatalf("%+v", out)
	}
	f.observe(ses, Observation{Kind: ObsApprovalDecided, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1", Outcome: "selected", OptionID: "allow", By: "owner"}})
	f.idle(ses, a)
	f.state(tk.ID, Working)
	out = f.fire(f.sched(sc.ID), t0.Add(70*time.Minute))
	if len(out.Decided) != 1 || out.Decided[0].Due != DueFinal || out.Schedule.State != ScheduleEnded {
		t.Fatalf("%+v", out)
	}
}

func TestCrashBeforeFinalAdmission(t *testing.T) {
	f := newFixture(t)
	tk, sc, _ := f.busyAtUntil()
	for _, step := range []string{"effect", "occurrence"} {
		fireCrash = func(at string) error {
			if at == step {
				return errCrash
			}
			return nil
		}
		_, err := f.tryFire(sc, t0.Add(91*time.Minute))
		fireCrash = nil
		must(t, err, errCrash)
		if got := f.sched(sc.ID); got.State != ScheduleFinalPending || f.queued(tk.ID) != 0 {
			t.Fatal(step, got.State, f.queued(tk.ID))
		}
	}
	f.fire(sc, t0.Add(92*time.Minute))
	if f.queued(tk.ID) != 1 || f.sched(sc.ID).State != ScheduleEnded {
		t.Fatal(f.queued(tk.ID), f.sched(sc.ID).State)
	}
}

func TestCrashAfterFinalAdmission(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	tk, sc, _ := f.busyAtUntil()
	f.fire(sc, t0.Add(91*time.Minute))
	f.s.Close()
	f = fixtureAt(t, path)
	if _, err := f.tryFire(f.sched(sc.ID), t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int
	f.s.db.QueryRow(`SELECT count(*) FROM messages WHERE task_id=?`, tk.ID).Scan(&n)
	if n != 1 || f.sched(sc.ID).State != ScheduleEnded {
		t.Fatal(n, f.sched(sc.ID).State)
	}
}

func TestRoutineQueuedAcrossTwoDuesAndRestart(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	tk, sc := f.routine("k")
	f.firstRun(tk)
	f.fire(sc, t0.Add(time.Hour))
	f.fire(f.sched(sc.ID), t0.Add(2*time.Hour))
	f.s.Close()
	f = fixtureAt(t, path)
	out := f.fire(f.sched(sc.ID), t0.Add(3*time.Hour))
	if o := out.Decided[0]; o.Reason != SkipBusy || o.Count != 2 {
		t.Fatal(o)
	}
	if f.queued(tk.ID) != 1 {
		t.Fatal(f.queued(tk.ID))
	}
}

// The report's transaction fails once, then the host replays the journal.
func TestEarlyTaskDoneEndsRoutine(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	ses, _ := f.firstRun(tk)
	f.fire(sc, t0.Add(time.Hour))
	b := f.start(ses)
	if _, err := f.s.write(`CREATE TRIGGER crash_end BEFORE UPDATE OF state ON schedules WHEN NEW.state='ended' BEGIN SELECT RAISE(ABORT,'crash'); END`); err != nil {
		t.Fatal(err)
	}
	report := []Observation{{Kind: ObsReport, AttemptID: b.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "all quiet"}, Seq: f.seq[ses] + 1, At: now()}}
	if err := f.s.Import(f.ctx, ses, f.seq[ses], f.seq[ses]+1, report); err == nil {
		t.Fatal("the import did not fail")
	}
	f.state(tk.ID, Working)
	if got := f.sched(sc.ID); got.State != ScheduleActive {
		t.Fatal(got.State)
	}
	if _, err := f.s.write(`DROP TRIGGER crash_end`); err != nil {
		t.Fatal(err)
	}
	f.report(ses, b, "succeeded", false)
	f.state(tk.ID, Completed)
	if got := f.sched(sc.ID); got.State != ScheduleEnded || got.EndReason != EndTaskEnded {
		t.Fatalf("%+v", got)
	}
}

func TestFailedTaskDoneEndsRoutine(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	ses := f.session(tk)
	a := f.start(ses)
	f.report(ses, a, "failed", false)
	f.state(tk.ID, Failed)
	if got := f.sched(sc.ID); got.State != ScheduleEnded || got.EndReason != EndTaskEnded {
		t.Fatalf("%+v", got)
	}
}

func TestCancelStopsTheRoutine(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	f.firstRun(tk)
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "enough"}); err != nil {
		t.Fatal(err)
	}
	f.state(tk.ID, Canceled)
	if got := f.sched(sc.ID); got.State != ScheduleEnded || got.EndReason != EndTaskEnded {
		t.Fatalf("%+v", got)
	}
}

// A fire prepared before the claim is stale.
func TestRoutineClaimRacesFire(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	f.firstRun(tk)
	if _, err := f.s.Claim(f.ctx, "other", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	_, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: sc.ID, At: t0.Add(time.Hour), Revision: sc.Revision})
	must(t, err, ErrScheduleStale)
	got := f.sched(sc.ID)
	if got.Route != "other" {
		t.Fatal(got.Route)
	}
	out, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: sc.ID, At: t0.Add(time.Hour), Revision: got.Revision})
	if err != nil || out.Decided[0].Outcome != Admitted {
		t.Fatal(out, err)
	}
	var from string
	f.s.db.QueryRow(`SELECT originator FROM messages WHERE id=?`, out.Decided[0].MessageID).Scan(&from)
	if from != "other" || f.queued(tk.ID) != 1 {
		t.Fatal(from, f.queued(tk.ID))
	}
}

func TestBackgroundEndKeepsTheRoutineWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, _ := f.routine("k")
	ses := f.session(tk)
	a := f.start(ses)
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(time.Now().UTC(), 0, false)}}))
	f.idle(ses, a)
	f.state(tk.ID, Working)
	f.observe(ses, wakesObs(ObservedWakes{}))
	got := f.state(tk.ID, Working)
	if !strings.HasPrefix(got.Waiting, "Next run at ") || len(f.taskNotices(tk.ID, NoticeIdle)) != 0 {
		t.Fatal(got.Waiting, f.notices())
	}
}

func TestRoutineDelegateIsIdempotent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, sc := f.routine("k")
	again, _ := f.routine("k")
	if again.ID != tk.ID {
		t.Fatal(again.ID)
	}
	var n int
	f.s.db.QueryRow(`SELECT count(*) FROM schedules`).Scan(&n)
	if n != 1 {
		t.Fatal(n)
	}
	_, err := f.s.CreateSchedule(f.ctx, ScheduleIn{Name: "second", Route: "orig", Target: TargetTask, TaskID: tk.ID, Routine: true,
		Cadence: schedule.Cadence{Every: time.Hour}, Zone: "UTC", Start: t0})
	must(t, err, ErrHasRoutine)
	_, _, err = f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k", Profile: "fake", Brief: "check the mail", Cwd: "/work", Title: "mail"})
	must(t, err, ErrConflict)
	_ = sc
}

func TestRoutineOfAnOpenTask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "watch the build")
	ses := f.session(tk)
	a := f.start(ses)
	f.idle(ses, a)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	sc, err := f.s.CreateSchedule(f.ctx, ScheduleIn{Name: "watch", Route: "orig", Target: TargetTask, TaskID: tk.ID, Routine: true,
		Cadence: schedule.Cadence{Every: time.Hour}, Zone: "UTC", Start: t0})
	if err != nil {
		t.Fatal(err)
	}
	o := f.fire(sc, t0.Add(time.Hour)).Decided[0]
	if o.Run != 1 {
		t.Fatal(o)
	}
	b := f.start(ses)
	f.idle(ses, b)
	f.state(tk.ID, Working)
	_, err = f.s.CreateSchedule(f.ctx, ScheduleIn{Name: "once", Route: "orig", Target: TargetTask, TaskID: tk.ID, Routine: true,
		Cadence: schedule.Cadence{At: t0.Add(time.Hour)}, Zone: "UTC", Start: t0})
	must(t, err, ErrInvalid)
}

func TestStatusShowsRoutineWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, _ := f.routine("k")
	f.firstRun(tk)
	list, _, err := f.s.StatusTasks(f.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range list {
		if st.ID == tk.ID {
			if st.State != Working || !strings.HasPrefix(st.Waiting, "Next run at ") || st.Background != nil {
				t.Fatalf("%+v", st)
			}
			return
		}
	}
	t.Fatal("the task is not in the snapshot")
}
