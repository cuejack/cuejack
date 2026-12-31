package task

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/schedule"
)

var t0 = time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)

// hourly is a new-task schedule of the fixture's originator: every hour
// from t0.
func (f *fixture) hourly(name string, edit ...func(*ScheduleIn)) Schedule {
	f.t.Helper()
	in := ScheduleIn{Name: name, Route: "orig", KeyOwner: "orig", Target: TargetDelegate,
		Template: &Template{Profile: "fake", Brief: "write the report", Cwd: "/work"},
		Cadence:  schedule.Cadence{Every: time.Hour}, Zone: "UTC", Start: t0}
	for _, e := range edit {
		e(&in)
	}
	sc, err := f.s.CreateSchedule(f.ctx, in)
	if err != nil {
		f.t.Fatal(err)
	}
	return sc
}

// run is a prepared run of a new-task schedule, as the service resolves
// its template.
func run() *Delegate { return &Delegate{Profile: "fake", Brief: "write the report", Cwd: "/work"} }

// fire evaluates the schedule at the wall time at.
func (f *fixture) fire(sc Schedule, at time.Time) FireOut {
	f.t.Helper()
	out, err := f.tryFire(sc, at)
	if err != nil {
		f.t.Fatalf("fire at %s: %v", at, err)
	}
	return out
}

func (f *fixture) tryFire(sc Schedule, at time.Time) (FireOut, error) {
	in := FireIn{ScheduleID: sc.ID, At: at}
	if sc.Target == TargetDelegate {
		in.Run = run()
	}
	return f.s.FireSchedule(f.ctx, in)
}

func (f *fixture) sched(id string) Schedule {
	f.t.Helper()
	sc, err := f.s.Schedule(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return sc
}

func (f *fixture) occurrences(id string) []Occurrence {
	f.t.Helper()
	list, err := f.s.Occurrences(f.ctx, id, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

// runTasks are the tasks the schedule's runs made, oldest first.
func (f *fixture) runTasks(id string) []string {
	f.t.Helper()
	var out []string
	rows, err := f.s.db.Query(`SELECT id FROM tasks WHERE request_key LIKE ? ORDER BY sequence`, ScheduleKey(id, "")+"%")
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		rows.Scan(&t)
		out = append(out, t)
	}
	return out
}

func (f *fixture) scheduleNotices(originator string) []Notice {
	f.t.Helper()
	all, err := f.s.Notices(f.ctx, originator, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []Notice
	for _, n := range all {
		if n.Kind == NoticeSchedule {
			out = append(out, n)
		}
	}
	return out
}

// finishRun ends a run's task with a report.
func (f *fixture) finishRun(taskID string) {
	f.t.Helper()
	ses := f.session(f.get(taskID))
	a := f.start(ses)
	f.report(ses, a, "succeeded", false)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
	f.state(taskID, Completed)
}

func TestScheduleFiresNewTask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	if !sc.NextDue.Equal(t0.Add(time.Hour)) || sc.State != ScheduleActive {
		t.Fatal(sc.NextDue, sc.State)
	}
	if out := f.fire(sc, t0.Add(59*time.Minute)); len(out.Decided) != 0 {
		t.Fatal("fired before the due", out.Decided)
	}
	out := f.fire(sc, t0.Add(time.Hour+time.Second))
	if len(out.Decided) != 1 || out.Decided[0].Outcome != Admitted || out.Decided[0].Run != 1 || out.Decided[0].TaskID == "" {
		t.Fatal(out.Decided)
	}
	tk := f.get(out.Decided[0].TaskID)
	if tk.Key != ScheduleKey(sc.ID, Stamp(t0.Add(time.Hour))) || tk.Originator != "orig" || tk.State != Submitted ||
		!strings.HasSuffix(tk.Brief, "This task is run 1 of schedule 'report'. Finish with task_done.") {
		t.Fatalf("%+v", tk)
	}
	got := out.Schedule
	if !got.Cursor.Equal(t0.Add(time.Hour)) || !got.NextDue.Equal(t0.Add(2*time.Hour)) || got.Runs != 1 || !got.LastAdmitted.Equal(t0.Add(time.Hour)) {
		t.Fatalf("%+v", got)
	}
	// The same evaluation again decides nothing.
	if again := f.fire(got, t0.Add(time.Hour+2*time.Second)); len(again.Decided) != 0 {
		t.Fatal(again.Decided)
	}
}

// A crash at any step of a fire, then a restart.
func TestFireIsIdempotentAfterCrash(t *testing.T) {
	for _, step := range []string{"effect", "occurrence", "cursor"} {
		t.Run(step, func(t *testing.T) {
			path := freshPath(t)
			f := fixtureAt(t, path)
			sc := f.hourly("report")
			crash := errors.New("crash")
			fireCrash = func(s string) error {
				if s == step {
					return crash
				}
				return nil
			}
			_, err := f.tryFire(sc, t0.Add(time.Hour))
			fireCrash = nil
			if !errors.Is(err, crash) {
				t.Fatal(err)
			}
			if n := len(f.runTasks(sc.ID)); n != 0 || len(f.occurrences(sc.ID)) != 0 || !f.sched(sc.ID).Cursor.IsZero() {
				t.Fatal("a crashed fire left", n, f.occurrences(sc.ID))
			}
			f.fire(sc, t0.Add(time.Hour+time.Minute))
			f.fire(sc, t0.Add(time.Hour+time.Minute))
			f.s.Close()
			f = fixtureAt(t, path)
			f.fire(f.sched(sc.ID), t0.Add(time.Hour+90*time.Second))
			if n := len(f.runTasks(sc.ID)); n != 1 {
				t.Fatal("runs", n)
			}
		})
	}
}

func TestSubmittedTaskKeepsOccurrenceInFlight(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	sc := f.hourly("report")
	first := f.fire(sc, t0.Add(time.Hour)).Decided[0]
	out := f.fire(sc, t0.Add(2*time.Hour))
	if o := out.Decided[0]; o.Outcome != Skipped || o.Reason != SkipBusy || o.Count != 1 {
		t.Fatal(o)
	}
	f.s.Close()
	f = fixtureAt(t, path)
	out = f.fire(f.sched(sc.ID), t0.Add(3*time.Hour))
	if o := out.Decided[0]; o.Reason != SkipBusy || o.Count != 2 || o.LastDue != Stamp(t0.Add(3*time.Hour)) {
		t.Fatal(o)
	}
	ns := f.scheduleNotices("orig")
	if len(ns) != 1 || !strings.Contains(ns[0].Detail, "its last run, task "+first.TaskID+", has not ended") || ns[0].ScheduleID != sc.ID {
		t.Fatal(ns)
	}
	f.finishRun(first.TaskID)
	out = f.fire(f.sched(sc.ID), t0.Add(4*time.Hour))
	if o := out.Decided[0]; o.Outcome != Admitted || o.Run != 2 {
		t.Fatal(o)
	}
	if got := f.occurrences(sc.ID); got[len(got)-1].Settled != "ended" || out.Schedule.Skips != 2 {
		t.Fatal(got, out.Schedule.Skips)
	}
}

func TestUncertainRunBlocksLaterFires(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	runTask := f.fire(sc, t0.Add(time.Hour)).Decided[0].TaskID
	ses := f.session(f.get(runTask))
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsRecovery, Turn: f.turnOf(a), Verdict: PhaseUncertain})
	for i := 2; i <= 4; i++ {
		out := f.fire(f.sched(sc.ID), t0.Add(time.Duration(i)*time.Hour))
		if o := out.Decided[0]; o.Reason != SkipUncertain || o.Count != i-1 {
			t.Fatal(i, o)
		}
	}
	if n := len(f.runTasks(sc.ID)); n != 1 {
		t.Fatal("re-ran uncertain work", n)
	}
	ns := f.scheduleNotices("orig")
	if len(ns) != 1 || !strings.Contains(ns[0].Detail, "Only the human owner can resolve it") {
		t.Fatal(ns)
	}
}

func TestMissedDuesRunOnceWithinGrace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	out := f.fire(sc, t0.Add(5*time.Hour+10*time.Minute))
	if len(out.Decided) != 2 {
		t.Fatal(out.Decided)
	}
	missed, ran := out.Decided[0], out.Decided[1]
	if missed.Reason != SkipMissed || missed.Count != 4 || missed.Due != Stamp(t0.Add(time.Hour)) || missed.LastDue != Stamp(t0.Add(4*time.Hour)) {
		t.Fatal(missed)
	}
	if ran.Outcome != Admitted || ran.Due != Stamp(t0.Add(5*time.Hour)) {
		t.Fatal(ran)
	}
	f.finishRun(ran.TaskID)
	// 40 minutes late: past the hourly grace (30m) and the tolerance (2m).
	out = f.fire(f.sched(sc.ID), t0.Add(7*time.Hour+40*time.Minute))
	if len(out.Decided) != 1 || out.Decided[0].Reason != SkipMissed || out.Decided[0].Count != 2 || out.Decided[0].LastDue != Stamp(t0.Add(7*time.Hour)) {
		t.Fatal(out.Decided)
	}
	if ns := f.scheduleNotices("orig"); len(ns) != 2 || !strings.Contains(ns[0].Detail, "missed 4 runs") {
		t.Fatal(ns)
	}
	if got := out.Schedule; !got.NextDue.Equal(t0.Add(8*time.Hour)) || got.Runs != 1 || got.Skips != 6 {
		t.Fatalf("%+v", got)
	}
}

func TestPauseResumeSkipsTheGap(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	if _, err := f.s.PauseSchedule(f.ctx, ScheduleChange{ID: sc.ID, Route: "orig", At: t0}); err != nil {
		t.Fatal(err)
	}
	if out := f.fire(f.sched(sc.ID), t0.Add(2*time.Hour)); len(out.Decided) != 0 {
		t.Fatal("a paused schedule fired")
	}
	got, err := f.s.ResumeSchedule(f.ctx, ScheduleChange{ID: sc.ID, Route: "orig", At: t0.Add(3*time.Hour + 30*time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != ScheduleActive || !got.NextDue.Equal(t0.Add(4*time.Hour)) || got.Skips != 3 {
		t.Fatalf("%+v", got)
	}
	if o := f.occurrences(sc.ID); len(o) != 1 || o[0].Reason != SkipMissed || o[0].Count != 3 {
		t.Fatal(o)
	}
	if _, err := f.s.PauseSchedule(f.ctx, ScheduleChange{ID: sc.ID, Route: "other", At: t0}); !errors.Is(err, ErrNotFound) {
		t.Fatal("another route paused it:", err)
	}
}

func TestScheduleClaimRacesFire(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	f.fire(sc, t0.Add(time.Hour+10*time.Minute)) // a skip notice later moves with the claim
	runTask := f.runTasks(sc.ID)[0]
	f.fire(f.sched(sc.ID), t0.Add(2*time.Hour))
	prepared := f.sched(sc.ID)
	claimed, err := f.s.ClaimSchedule(f.ctx, sc.ID, "other")
	if err != nil || claimed.Route != "other" || claimed.RouteVersion != 2 || claimed.KeyOwner != "orig" {
		t.Fatalf("%+v %v", claimed, err)
	}
	f.finishRun(runTask)
	_, err = f.s.FireSchedule(f.ctx, FireIn{ScheduleID: sc.ID, At: t0.Add(3 * time.Hour), Revision: prepared.Revision, Run: run()})
	must(t, err, ErrScheduleStale)
	out, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: sc.ID, At: t0.Add(3 * time.Hour), Revision: claimed.Revision, Run: run()})
	if err != nil {
		t.Fatal(err)
	}
	tk := f.get(out.Decided[0].TaskID)
	var originator string
	f.s.db.QueryRow(`SELECT originator FROM tasks WHERE id=?`, tk.ID).Scan(&originator)
	if tk.Originator != "other" || originator != "orig" || tk.Key != ScheduleKey(sc.ID, Stamp(t0.Add(3*time.Hour))) {
		t.Fatalf("holder %s key owner %s key %s", tk.Originator, originator, tk.Key)
	}
	if n := f.scheduleNotices("other"); len(n) != 1 || n[0].RouteVersion != 2 {
		t.Fatal("the pending notice did not move:", n)
	}
	if n := f.scheduleNotices("orig"); len(n) != 1 || !strings.Contains(n[0].Detail, "was claimed by other") {
		t.Fatal(n)
	}
}

func TestRetainUntilAccepted(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	runTask := f.fire(sc, t0.Add(time.Hour)).Decided[0].TaskID
	f.finishRun(runTask)
	if err := f.s.SettleSchedules(f.ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.Context(f.ctx, f.get(runTask).ContextID); c.Closed {
		t.Fatal("closed before accept")
	}
	if list, _ := f.s.OpenRuns(f.ctx, sc.ID); len(list) != 1 || list[0].TaskID != runTask || list[0].Accepted {
		t.Fatal(list)
	}
	if _, _, err := f.s.Accept(f.ctx, "orig", runTask); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.Context(f.ctx, f.get(runTask).ContextID); c.Closed {
		t.Fatal("accept closed the context")
	}
	if list, _ := f.s.OpenRuns(f.ctx, sc.ID); len(list) != 1 || list[0].TaskID != runTask || !list[0].Accepted {
		t.Fatal("an accepted run with an open context left the list:", list)
	}
	if _, _, err := f.s.CloseIfSettled(f.ctx, "orig", f.get(runTask).ContextID); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.s.OpenRuns(f.ctx, sc.ID); len(list) != 0 {
		t.Fatal(list)
	}
}

func TestCloseOnEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report", func(in *ScheduleIn) { in.Retain = RetainCloseOnEnd })
	runTask := f.fire(sc, t0.Add(time.Hour)).Decided[0].TaskID
	f.finishRun(runTask)
	if err := f.s.SettleSchedules(f.ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.Context(f.ctx, f.get(runTask).ContextID); !c.Closed {
		t.Fatal("closeOnEnd left the context open")
	}
}

func TestMaxRunsOne(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report", func(in *ScheduleIn) { in.MaxRuns = 1 })
	out := f.fire(sc, t0.Add(time.Hour))
	if out.Schedule.State != ScheduleEnded || out.Schedule.EndReason != EndMaxRuns || out.Schedule.Runs != 1 {
		t.Fatalf("%+v", out.Schedule)
	}
	runTask := out.Decided[0].TaskID
	f.state(runTask, Submitted)
	f.finishRun(runTask)
	if out := f.fire(f.sched(sc.ID), t0.Add(2*time.Hour)); len(out.Decided) != 0 {
		t.Fatal("an ended schedule fired")
	}
}

func TestManualRunCountsInBudget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report", func(in *ScheduleIn) { in.MaxRuns = 2 })
	manual, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: sc.ID, At: t0.Add(10 * time.Minute), Manual: true, Run: run()})
	if err != nil || manual.Decided[0].Due != "manual:1" || manual.Schedule.Runs != 1 || manual.Schedule.ManualRuns != 1 {
		t.Fatalf("%+v %v", manual, err)
	}
	_, err = f.s.FireSchedule(f.ctx, FireIn{ScheduleID: sc.ID, At: t0.Add(11 * time.Minute), Manual: true, Run: run()})
	var refused *RunRefused
	if !errors.As(err, &refused) || refused.Reason != SkipBusy {
		t.Fatal(err)
	}
	f.finishRun(manual.Decided[0].TaskID)
	out := f.fire(f.sched(sc.ID), t0.Add(time.Hour))
	if out.Decided[0].Outcome != Admitted || out.Schedule.State != ScheduleEnded || out.Schedule.EndReason != EndMaxRuns {
		t.Fatalf("%+v", out)
	}
}

func TestUntilDuringInFlightRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report", func(in *ScheduleIn) { in.Until = t0.Add(90 * time.Minute) })
	out := f.fire(sc, t0.Add(time.Hour))
	if out.Schedule.State != ScheduleEnded || out.Schedule.EndReason != EndUntil {
		t.Fatalf("%+v", out.Schedule)
	}
	f.finishRun(out.Decided[0].TaskID)
	if ns := f.scheduleNotices("orig"); len(ns) != 1 || !strings.Contains(ns[0].Detail, "it reached its end time") {
		t.Fatal(ns)
	}
}

func TestOneShotEnds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	at := t0.Add(time.Hour)
	once := func(name string) Schedule {
		return f.hourly(name, func(in *ScheduleIn) { in.Cadence = schedule.Cadence{At: at} })
	}
	a := once("a")
	if out := f.fire(a, at.Add(11*time.Hour)); out.Decided[0].Outcome != Admitted || out.Schedule.EndReason != EndOnce {
		t.Fatalf("%+v", out)
	}
	b := once("b")
	if out := f.fire(b, at.Add(13*time.Hour)); out.Decided[0].Reason != SkipMissed || out.Schedule.EndReason != EndOnce {
		t.Fatalf("%+v", out)
	}
	// The run of a is its news, also when it used the budget; b made none.
	c := f.hourly("c", func(in *ScheduleIn) { in.Cadence, in.MaxRuns = schedule.Cadence{At: at}, 1 })
	if out := f.fire(c, at); out.Schedule.State != ScheduleEnded || out.Schedule.EndReason != EndMaxRuns {
		t.Fatalf("%+v", out)
	}
	ns := f.scheduleNotices("orig")
	if len(ns) != 2 || !strings.Contains(ns[0].Detail, "Schedule 'b' missed the ") || !strings.HasSuffix(ns[0].Detail, " It has no more run times.") ||
		ns[1].Detail != "Schedule 'b' ended: its only run time passed. It made 0 runs." {
		t.Fatal(ns)
	}
	// A manual run is not the run it was set for.
	d := f.hourly("d", func(in *ScheduleIn) { in.Cadence, in.MaxRuns = schedule.Cadence{At: at}, 1 })
	if _, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: d.ID, At: t0, Manual: true, Run: run()}); err != nil {
		t.Fatal(err)
	}
	if ns := f.scheduleNotices("orig"); len(ns) != 3 || ns[2].ScheduleName != "d" {
		t.Fatal(ns)
	}
	// A due that waits for that run is skipped, and the end is told.
	e := once("e")
	if _, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: e.ID, At: t0, Manual: true, Run: run()}); err != nil {
		t.Fatal(err)
	}
	f.fire(f.sched(e.ID), at)
	if ns := f.scheduleNotices("orig"); len(ns) != 5 || !strings.Contains(ns[3].Detail, "skipped") || ns[4].Detail != "Schedule 'e' ended: its only run time passed. It made 1 run." {
		t.Fatal(ns)
	}
	for _, id := range []string{a.ID, c.ID} {
		if n := f.count(`SELECT count(*) FROM schedule_events WHERE kind='schedule.ended' AND schedule_id=?`, id); n != 1 {
			t.Fatal(id, n)
		}
	}
}

// The last skip of a schedule offers no edit: the schedule ended with it.
func TestFinalSkipOffersANewSchedule(t *testing.T) {
	t.Parallel()
	const anew = " Set a new schedule if it must still run."
	for _, once := range []bool{true, false} {
		f := newFixture(t)
		cadence := schedule.Cadence{Every: time.Hour}
		if once {
			cadence = schedule.Cadence{At: t0.Add(time.Hour)}
		}
		timed := func(in *ScheduleIn) { in.Cadence = cadence }
		gone, err := f.s.CreateSchedule(f.ctx, ScheduleIn{Name: "gone", Route: "orig", Target: TargetAgent, Handle: f.peer("s1"), Text: "x", Cadence: cadence, Zone: "UTC", Start: t0})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.ReleaseWaiter(f.ctx, "claude:s1", "wtr_s1"); err != nil {
			t.Fatal(err)
		}
		f.fire(gone, t0.Add(time.Hour))
		bad := f.hourly("bad", timed)
		if _, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: bad.ID, At: t0.Add(time.Hour), PrepareError: "no such profile"}); err != nil {
			t.Fatal(err)
		}
		busy := f.hourly("busy", timed)
		if _, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: busy.ID, At: t0, Manual: true, Run: run()}); err != nil {
			t.Fatal(err)
		}
		f.fire(f.sched(busy.ID), t0.Add(time.Hour))
		var skips []string
		for _, n := range f.scheduleNotices("orig") {
			if strings.Contains(n.Detail, " skipped the ") {
				skips = append(skips, n.Detail)
			}
		}
		if len(skips) != 3 {
			t.Fatal(skips)
		}
		for i, old := range []string{"schedule edit gone", "schedule edit bad", "Later dues"} {
			if strings.HasSuffix(skips[i], anew) != once || strings.Contains(skips[i], old) == once {
				t.Errorf("once %v: %q", once, skips[i])
			}
		}
	}
}

// A one-time schedule ends by its own due, not by a run of an earlier cadence.
func TestOneShotEndsByItsOwnDue(t *testing.T) {
	t.Parallel()
	half := t0.Add(90 * time.Minute)
	at := t0.Add(5 * time.Hour)
	name, later := "renamed", at.Add(time.Hour)
	change := func(sc Schedule, when time.Time) ScheduleChange {
		return ScheduleChange{ID: sc.ID, Route: "orig", At: when}
	}
	edit := func(t *testing.T, f *fixture, sc Schedule, when time.Time, e ScheduleEdit) Schedule {
		t.Helper()
		e.ScheduleChange = change(sc, when)
		out, err := f.s.EditSchedule(f.ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	waits := func(t *testing.T, sc Schedule, due time.Time) {
		t.Helper()
		if sc.State != ScheduleActive || !sc.NextDue.Equal(due) {
			t.Fatalf("state %s (%s), next due %s, want %s", sc.State, sc.EndReason, sc.NextDue, due)
		}
	}
	// ran is a repeating schedule that ran once, made one-time.
	ran := func(t *testing.T, f *fixture) Schedule {
		t.Helper()
		sc := f.hourly("s")
		f.finishRun(f.fire(sc, t0.Add(time.Hour)).Decided[0].TaskID)
		return edit(t, f, sc, half, ScheduleEdit{Cadence: &schedule.Cadence{At: at}})
	}
	runsAndEnds := func(t *testing.T, f *fixture, sc Schedule, when time.Time) {
		t.Helper()
		out := f.fire(f.sched(sc.ID), when)
		if len(out.Decided) != 1 || out.Decided[0].Outcome != Admitted || out.Schedule.EndReason != EndOnce {
			t.Fatalf("%+v", out)
		}
		if ns := f.scheduleNotices("orig"); len(ns) != 0 {
			t.Fatal(ns)
		}
	}
	for _, c := range []struct {
		name string
		do   func(t *testing.T, f *fixture)
	}{
		{"repeating to one-time", func(t *testing.T, f *fixture) {
			sc := ran(t, f)
			waits(t, sc, at)
			runsAndEnds(t, f, sc, at)
		}},
		{"then a later time", func(t *testing.T, f *fixture) {
			sc := edit(t, f, ran(t, f), half, ScheduleEdit{Cadence: &schedule.Cadence{At: later}})
			waits(t, sc, later)
			runsAndEnds(t, f, sc, later)
		}},
		{"then a pause and a resume before the due", func(t *testing.T, f *fixture) {
			sc := ran(t, f)
			if _, err := f.s.PauseSchedule(f.ctx, change(sc, half)); err != nil {
				t.Fatal(err)
			}
			sc, err := f.s.ResumeSchedule(f.ctx, change(sc, half.Add(time.Minute)))
			if err != nil {
				t.Fatal(err)
			}
			waits(t, sc, at)
			runsAndEnds(t, f, sc, at)
		}},
		{"then a manual run before the due", func(t *testing.T, f *fixture) {
			sc := ran(t, f)
			m, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: sc.ID, At: half, Manual: true, Run: run()})
			if err != nil {
				t.Fatal(err)
			}
			waits(t, m.Schedule, at)
			f.finishRun(m.Decided[0].TaskID)
			runsAndEnds(t, f, sc, at)
		}},
		// The due passed and no fire decided it yet: another name keeps it.
		{"then another edit as the due passes", func(t *testing.T, f *fixture) {
			sc := edit(t, f, ran(t, f), at.Add(time.Second), ScheduleEdit{Name: &name})
			waits(t, sc, at)
			runsAndEnds(t, f, sc, at.Add(2*time.Second))
		}},
		{"one-time to repeating", func(t *testing.T, f *fixture) {
			sc := f.hourly("s", func(in *ScheduleIn) { in.Cadence = schedule.Cadence{At: at} })
			sc = edit(t, f, sc, half, ScheduleEdit{Cadence: &schedule.Cadence{Every: time.Hour}})
			waits(t, sc, t0.Add(2*time.Hour))
			if out := f.fire(sc, t0.Add(2*time.Hour)); out.Decided[0].Outcome != Admitted {
				t.Fatalf("%+v", out)
			} else {
				waits(t, out.Schedule, t0.Add(3*time.Hour))
			}
		}},
		{"a later time after its due ran or was missed", func(t *testing.T, f *fixture) {
			for how, when := range map[string]time.Time{"ran": at, "missed": at.Add(13 * time.Hour)} {
				sc := f.hourly(how, func(in *ScheduleIn) { in.Cadence = schedule.Cadence{At: at} })
				f.fire(sc, when)
				_, err := f.s.EditSchedule(f.ctx, ScheduleEdit{ScheduleChange: change(sc, when), Cadence: &schedule.Cadence{At: when.Add(time.Hour)}})
				must(t, err, ErrScheduleEnded)
			}
		}},
		{"a time that is past", func(t *testing.T, f *fixture) {
			sc := f.hourly("s", func(in *ScheduleIn) { in.Until = t0.Add(48 * time.Hour) })
			sc = edit(t, f, sc, half, ScheduleEdit{Cadence: &schedule.Cadence{At: t0.Add(time.Minute)}})
			if sc.EndReason != EndOnce {
				t.Fatalf("%+v", sc)
			}
		}},
		{"an end time before its due", func(t *testing.T, f *fixture) {
			until := at.Add(-time.Minute)
			if sc := edit(t, f, ran(t, f), half, ScheduleEdit{Until: &until}); sc.EndReason != EndUntil {
				t.Fatalf("%+v", sc)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.do(t, newFixture(t))
		})
	}
}

// A one-time message reaches its session as one notice, under the schedule's
// name.
func TestOneShotMessageIsOneNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	h := f.peer("s1")
	sc, err := f.s.CreateSchedule(f.ctx, ScheduleIn{Name: "later", Route: "claude:s1", Target: TargetAgent, Handle: h, Text: "look again",
		Cadence: schedule.Cadence{At: t0.Add(time.Hour)}, Zone: "UTC", Start: t0})
	if err != nil {
		t.Fatal(err)
	}
	f.fire(sc, t0.Add(time.Hour))
	ns, err := f.s.Notices(f.ctx, "claude:s1", nil)
	if err != nil || len(ns) != 1 || ns[0].Kind != NoticeMessage {
		t.Fatal(ns, err)
	}
	m := ns[0].Message
	if name, _ := Shown(m.FromName, m.From); name != "later" || m.ScheduleName != "later" {
		t.Fatalf("%q %+v", name, m)
	}
}

func TestEndedNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a := f.hourly("a", func(in *ScheduleIn) { in.MaxRuns = 1 })
	f.fire(a, t0.Add(time.Hour))
	b := f.hourly("b")
	if _, err := f.s.DeleteSchedule(f.ctx, ScheduleChange{ID: b.ID, Route: "orig", At: t0}); err != nil {
		t.Fatal(err)
	}
	c := f.hourly("c")
	if _, err := f.s.DeleteSchedule(f.ctx, ScheduleChange{ID: c.ID, Owner: true, At: t0}); err != nil {
		t.Fatal(err)
	}
	ns := f.scheduleNotices("orig")
	if len(ns) != 2 || ns[0].ScheduleName != "a" || !strings.Contains(ns[0].Detail, "Schedule 'a' ended: it made the number of runs it was set for. It made 1 run.") ||
		ns[1].ScheduleName != "c" || !strings.Contains(ns[1].Detail, "it was deleted") {
		t.Fatal(ns)
	}
	if _, err := f.s.EditSchedule(f.ctx, ScheduleEdit{ScheduleChange: ScheduleChange{ID: b.ID, Route: "orig", At: t0}}); !errors.Is(err, ErrScheduleEnded) {
		t.Fatal(err)
	}
	// A name is free again once its schedule ended.
	f.hourly("b")
}

// 09:03 on 2028-02-29 comes 3 min after the 09:00 run, though no scan from
// 2026 finds it.
func TestMinimumGapAtAdmission(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("leap", func(in *ScheduleIn) { in.Cadence = schedule.Cadence{Cron: "0,3 9 29 2 *"}; in.Start = t0 })
	leap := time.Date(2028, 2, 29, 9, 0, 0, 0, time.UTC)
	if !sc.NextDue.Equal(leap) {
		t.Fatal(sc.NextDue)
	}
	runTask := f.fire(sc, leap).Decided[0].TaskID
	f.finishRun(runTask)
	out := f.fire(f.sched(sc.ID), leap.Add(3*time.Minute))
	if o := out.Decided[0]; o.Reason != SkipTooSoon {
		t.Fatal(o)
	}
	// A start beyond any scan horizon.
	far := f.hourly("far", func(in *ScheduleIn) { in.Start = time.Date(2090, 1, 1, 0, 0, 0, 0, time.UTC) })
	if !far.NextDue.Equal(time.Date(2090, 1, 1, 1, 0, 0, 0, time.UTC)) {
		t.Fatal(far.NextDue)
	}
	// --at: a manual run one minute before does not hold back the one-shot.
	once := f.hourly("once", func(in *ScheduleIn) { in.Cadence = schedule.Cadence{At: t0.Add(time.Hour)} })
	m, err := f.s.FireSchedule(f.ctx, FireIn{ScheduleID: once.ID, At: t0.Add(59 * time.Minute), Manual: true, Run: run()})
	if err != nil {
		t.Fatal(err)
	}
	f.finishRun(m.Decided[0].TaskID)
	if out := f.fire(f.sched(once.ID), t0.Add(time.Hour)); out.Decided[0].Outcome != Admitted {
		t.Fatal(out.Decided)
	}
}

func TestWallJumpBackwardKeepsCursor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	f.fire(sc, t0.Add(2*time.Hour))
	after := f.sched(sc.ID)
	if out := f.fire(after, t0.Add(30*time.Minute)); len(out.Decided) != 0 {
		t.Fatal(out.Decided)
	}
	g := 10 * time.Minute
	edited, err := f.s.EditSchedule(f.ctx, ScheduleEdit{ScheduleChange: ScheduleChange{ID: sc.ID, Route: "orig", At: t0}, Grace: &g})
	if err != nil {
		t.Fatal(err)
	}
	if !edited.Cursor.Equal(after.Cursor) || !edited.NextDue.Equal(t0.Add(3*time.Hour)) {
		t.Fatalf("%+v", edited)
	}
}

func TestTaskEndEndsSchedule(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "watch the build")
	sc := f.taskSchedule(tk.ID)
	if sc.Route != "orig" {
		t.Fatal(sc.Route)
	}
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	if got := f.sched(sc.ID); got.State != ScheduleEnded || got.EndReason != EndTaskEnded {
		t.Fatalf("%+v", got)
	}
	_, err := f.s.CreateSchedule(f.ctx, ScheduleIn{Name: "late", Route: "orig", Target: TargetTask, TaskID: tk.ID, Text: "check",
		Cadence: schedule.Cadence{Every: time.Hour}, Zone: "UTC", Start: t0})
	must(t, err, ErrTaskEnded)
}

func (f *fixture) taskSchedule(taskID string) Schedule {
	f.t.Helper()
	sc, err := f.s.CreateSchedule(f.ctx, ScheduleIn{Name: "watch", Route: "orig", Target: TargetTask, TaskID: taskID, Text: "check the build",
		Cadence: schedule.Cadence{Every: time.Hour}, Zone: "UTC", Start: t0})
	if err != nil {
		f.t.Fatal(err)
	}
	return sc
}

func TestTaskClaimMovesSchedule(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "watch the build")
	sc := f.taskSchedule(tk.ID)
	f.fire(sc, t0.Add(time.Hour)) // the task has not started: skipped busy, one notice
	if _, err := f.s.Claim(f.ctx, "other", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	got := f.sched(sc.ID)
	if got.Route != "other" || got.RouteVersion != 2 {
		t.Fatalf("%+v", got)
	}
	if n := f.scheduleNotices("other"); len(n) != 1 {
		t.Fatal(n)
	}
	_, err := f.s.ClaimSchedule(f.ctx, sc.ID, "third")
	must(t, err, ErrInvalid)
}

func TestTaskHeartbeatIsNoReportAsToday(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "watch the build")
	ses := f.session(tk)
	a := f.start(ses)
	f.idle(ses, a)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	sc := f.taskSchedule(tk.ID)
	o := f.fire(sc, t0.Add(time.Hour)).Decided[0]
	m, err := f.s.MessageByID(f.ctx, o.MessageID)
	if err != nil || m.WhenBusy != FollowUp || !strings.HasPrefix(m.Text, "Schedule 'watch' sends this message on a timer (run 1, due 2026-10-26 10:00 UTC).") ||
		!strings.HasSuffix(m.Text, "check the build") {
		t.Fatalf("%+v %v", m, err)
	}
	b := f.start(ses)
	if b == nil || b.MessageID != o.MessageID {
		t.Fatalf("%+v", b)
	}
	if out := f.fire(f.sched(sc.ID), t0.Add(2*time.Hour)); out.Decided[0].Reason != SkipBusy {
		t.Fatal(out.Decided)
	}
	f.idle(ses, b)
	f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
	out := f.fire(f.sched(sc.ID), t0.Add(3*time.Hour))
	if out.Decided[0].Outcome != Admitted {
		t.Fatal(out.Decided)
	}
	if list := f.occurrences(sc.ID); list[2].Settled != "settled" || list[2].AttemptID != b.ID {
		t.Fatal(list)
	}
}

func TestQueuedTaskHeartbeatAcrossTwoDuesAndRestart(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	tk := f.delegate("k", "watch the build")
	ses := f.session(tk)
	a := f.start(ses)
	f.idle(ses, a)
	sc := f.taskSchedule(tk.ID)
	f.fire(sc, t0.Add(time.Hour))
	f.fire(f.sched(sc.ID), t0.Add(2*time.Hour))
	f.s.Close()
	f = fixtureAt(t, path)
	out := f.fire(f.sched(sc.ID), t0.Add(3*time.Hour))
	if o := out.Decided[0]; o.Reason != SkipBusy || o.Count != 2 {
		t.Fatal(o)
	}
	var queued int
	f.s.db.QueryRow(`SELECT count(*) FROM messages WHERE task_id=? AND state='queued'`, tk.ID).Scan(&queued)
	if queued != 1 {
		t.Fatal("queued messages", queued)
	}
}

func TestTaskHeartbeatSkipsWhenOtherMessageQueued(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "watch the build")
	ses := f.session(tk)
	a := f.start(ses)
	f.idle(ses, a)
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "m1", Text: "also this", WhenBusy: FollowUp}); err != nil {
		t.Fatal(err)
	}
	sc := f.taskSchedule(tk.ID)
	if o := f.fire(sc, t0.Add(time.Hour)).Decided[0]; o.Reason != SkipBusy {
		t.Fatal(o)
	}
}

// heartbeat is a schedule of the owner's that sends to a session.
func (f *fixture) heartbeat(handle string, route string) Schedule {
	f.t.Helper()
	sc, err := f.s.CreateSchedule(f.ctx, ScheduleIn{Name: "beat", Route: route, Target: TargetAgent, Handle: handle, Text: "check the mail",
		Cadence: schedule.Cadence{Every: time.Hour}, Zone: "UTC", Start: t0})
	if err != nil {
		f.t.Fatal(err)
	}
	return sc
}

func TestHeartbeatToBusySessionQueues(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	h := f.peer("s1")
	sc := f.heartbeat(h, "")
	o := f.fire(sc, t0.Add(time.Hour)).Decided[0]
	m, err := f.s.PeerMessageByID(f.ctx, o.PeerMessageID)
	if err != nil || m.Mode != DeliveryQueue || m.Delivery != DeliveryQueue || m.From != SchedulePrefix+sc.ID || m.Schedule != sc.ID ||
		m.ScheduleName != "beat" || m.SetBy != "" || m.ReplyHandle != "" || m.State != MessageQueued || m.Body != "check the mail" {
		t.Fatalf("%+v %v", m, err)
	}
	ns, _ := f.s.Notices(f.ctx, "claude:s1", nil)
	if len(ns) != 1 || ns[0].Kind != NoticeMessage || ns[0].Message.Schedule != sc.ID {
		t.Fatal(ns)
	}
}

func TestHeartbeatToJoinedClientWaitsForPull(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	j, _, err := f.s.JoinAgent(f.ctx, JoinIn{Client: "desktop", Surface: "app", Connection: "con_1", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	route := f.peer("owner-session")
	var routeOriginator string
	f.s.db.QueryRow(`SELECT originator FROM agents WHERE handle=?`, route).Scan(&routeOriginator)
	sc := f.heartbeat(j.Handle, routeOriginator)
	f.fire(sc, t0.Add(time.Hour))
	f.fire(f.sched(sc.ID), t0.Add(2*time.Hour))
	out := f.fire(f.sched(sc.ID), t0.Add(3*time.Hour))
	if o := out.Decided[0]; o.Reason != SkipPending || o.Count != 2 {
		t.Fatal(o)
	}
	if ns := f.scheduleNotices(routeOriginator); len(ns) != 1 || !strings.Contains(ns[0].Detail, "has not read the last message") {
		t.Fatal(ns)
	}
	// The client's own read delivers it.
	if _, err := f.s.ReadNotices(f.ctx, j.Originator, nil, ReadOptions{Delivered: true}); err != nil {
		t.Fatal(err)
	}
	if out = f.fire(f.sched(sc.ID), t0.Add(4*time.Hour)); out.Decided[0].Outcome != Admitted {
		t.Fatal(out.Decided)
	}
	m, err := f.s.PeerMessageByID(f.ctx, out.Decided[0].PeerMessageID)
	if err != nil || m.ReplyHandle != route {
		t.Fatal("reply route", m.ReplyHandle, route, err)
	}
}

func TestHeartbeatAfterClearSkipsGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	h := f.peer("s1")
	route := f.peer("orch")
	sc := f.heartbeat(h, "claude:orch")
	o := f.fire(sc, t0.Add(time.Hour)).Decided[0]
	if _, err := f.s.ReleaseWaiter(f.ctx, "claude:s1", "wtr_s1"); err != nil {
		t.Fatal(err)
	}
	fresh := f.peer("s1b")
	f.fire(f.sched(sc.ID), t0.Add(2*time.Hour))
	out := f.fire(f.sched(sc.ID), t0.Add(3*time.Hour))
	if o := out.Decided[0]; o.Reason != SkipGone || o.Count != 2 {
		t.Fatal(o)
	}
	if list := f.occurrences(sc.ID); list[len(list)-1].Settled != "gone" || list[len(list)-1].PeerMessageID != o.PeerMessageID {
		t.Fatal(list)
	}
	ns := f.scheduleNotices("claude:orch")
	if len(ns) != 1 || !strings.Contains(ns[0].Detail, "Session "+h+" ("+Nickname(h)+") ended. If it was cleared, point the schedule at the new session: cuejack schedule edit beat --agent HANDLE.") {
		t.Fatal(ns)
	}
	if n, _ := f.s.Notices(f.ctx, "claude:s1b", nil); len(n) != 0 {
		t.Fatal("the new handle got a heartbeat", n)
	}
	handle := fresh
	if _, err := f.s.EditSchedule(f.ctx, ScheduleEdit{ScheduleChange: ScheduleChange{ID: sc.ID, Route: "claude:orch", At: t0.Add(3 * time.Hour)},
		Handle: &handle}); err != nil {
		t.Fatal(err)
	}
	if out := f.fire(f.sched(sc.ID), t0.Add(4*time.Hour)); out.Decided[0].Outcome != Admitted {
		t.Fatal(out.Decided)
	}
	_ = route
}

func TestHeartbeatTargetFoundAfterResumeAndRestart(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	h := f.peer("s1")
	sc := f.heartbeat(h, "")
	f.s.Close()
	f = fixtureAt(t, path)
	if again := f.peer("s1"); again != h {
		t.Fatal("a resume changed the handle")
	}
	o := f.fire(f.sched(sc.ID), t0.Add(time.Hour)).Decided[0]
	if m, _ := f.s.PeerMessageByID(f.ctx, o.PeerMessageID); m.To != h {
		t.Fatal(m.To)
	}
}

func TestHeartbeatFullRecipient(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	h, other := f.peer("s1"), f.peer("s2")
	for i := range MaxQueued {
		f.send(SendIn{Sender: other, Recipient: h, Key: "k" + string(rune('a'+i%26)) + strings.Repeat("x", i/26), Body: "hi"})
	}
	sc := f.heartbeat(h, "")
	if o := f.fire(sc, t0.Add(time.Hour)).Decided[0]; o.Reason != SkipFull {
		t.Fatal(o)
	}
}

// An unrelated edit, a cadence edit and a zone edit.
func TestEditKeepsFutureStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	start := t0.Add(24 * time.Hour)
	sc := f.hourly("future", func(in *ScheduleIn) { in.Cadence = schedule.Cadence{Cron: "0 * * * *"}; in.Start = start })
	if !sc.NextDue.Equal(start.Add(time.Hour)) {
		t.Fatal(sc.NextDue)
	}
	at := ScheduleChange{ID: sc.ID, Route: "orig", At: t0}
	g, text := time.Minute, "x"
	cron := schedule.Cadence{Cron: "30 * * * *"}
	every := schedule.Cadence{Every: 2 * time.Hour}
	zone := "Europe/Berlin"
	for _, c := range []struct {
		name string
		edit ScheduleEdit
		want time.Time
	}{
		{"grace", ScheduleEdit{ScheduleChange: at, Grace: &g}, start.Add(time.Hour)},
		{"retain", ScheduleEdit{ScheduleChange: at, Template: &Template{Profile: "fake", Brief: text, Cwd: "/work"}}, start.Add(time.Hour)},
		{"cron", ScheduleEdit{ScheduleChange: at, Cadence: &cron}, start.Add(30 * time.Minute)},
		{"zone", ScheduleEdit{ScheduleChange: at, Zone: &zone}, start.Add(30 * time.Minute)},
		{"every", ScheduleEdit{ScheduleChange: at, Cadence: &every}, start.Add(2 * time.Hour)},
	} {
		got, err := f.s.EditSchedule(f.ctx, c.edit)
		if err != nil {
			t.Fatal(c.name, err)
		}
		if !got.NextDue.Equal(c.want) {
			t.Fatalf("%s: next due %s, want %s (start %s)", c.name, got.NextDue, c.want, start)
		}
	}
	if out := f.fire(f.sched(sc.ID), start); len(out.Decided) != 0 {
		t.Fatal("ran at the start", out.Decided)
	}
}

func TestTaskClaimNameCollision(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("target", "watch")
	sc := f.taskSchedule(tk.ID)
	f.hourly("watch", func(in *ScheduleIn) { in.Route, in.KeyOwner = "other", "other" })
	f.hourly("watch (2)", func(in *ScheduleIn) { in.Route, in.KeyOwner = "other", "other" })
	f.hourly(sc.Name + " (" + sc.ID[4:10] + ")") // the old fallback, taken in the source route
	if _, err := f.s.Claim(f.ctx, "other", []string{tk.ID}); err != nil {
		t.Fatal("a schedule name blocked a task claim:", err)
	}
	got := f.sched(sc.ID)
	if got.Route != "other" || got.Name != "watch (3)" {
		t.Fatalf("%+v", got)
	}
	// Back to the first holder: its own name is free there again.
	if _, err := f.s.Claim(f.ctx, "orig", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	if got := f.sched(sc.ID); got.Route != "orig" || got.Name != "watch (3)" {
		t.Fatalf("%+v", got)
	}
}

// A -> B -> C and back to A.
func TestRepeatedClaimKeepsOldNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	claim := func(to string) {
		t.Helper()
		if _, err := f.s.ClaimSchedule(f.ctx, sc.ID, to); err != nil {
			t.Fatal(err)
		}
	}
	claim("second")
	if n := f.scheduleNotices("orig"); len(n) != 1 || !strings.Contains(n[0].Detail, "was claimed by second") {
		t.Fatal(n)
	}
	f.fire(f.sched(sc.ID), t0.Add(time.Hour+40*time.Minute)) // a missed notice to second
	claim("third")
	if n := f.scheduleNotices("orig"); len(n) != 1 || !strings.Contains(n[0].Detail, "was claimed by second") {
		t.Fatal("the second claim took the first holder's notice:", n)
	}
	second, third := f.scheduleNotices("second"), f.scheduleNotices("third")
	if len(second) != 1 || !strings.Contains(second[0].Detail, "was claimed by third") {
		t.Fatal(second)
	}
	if len(third) != 1 || !strings.Contains(third[0].Detail, "missed") || third[0].RouteVersion != 3 {
		t.Fatal(third)
	}
	claim("orig")
	orig := f.scheduleNotices("orig")
	if len(orig) != 2 || !strings.Contains(orig[0].Detail, "was claimed by second") || !strings.Contains(orig[1].Detail, "missed") {
		t.Fatal(orig)
	}
	if n := f.scheduleNotices("third"); len(n) != 1 || !strings.Contains(n[0].Detail, "was claimed by orig") {
		t.Fatal(n)
	}
}

func TestHeartbeatFireCrashAndRestart(t *testing.T) {
	for _, step := range []string{"effect", "occurrence", "cursor"} {
		t.Run(step, func(t *testing.T) {
			path := freshPath(t)
			f := fixtureAt(t, path)
			sc := f.heartbeat(f.peer("target"), "orig")
			crash := errors.New("crash")
			fireCrash = func(s string) error {
				if s == step {
					return crash
				}
				return nil
			}
			_, err := f.tryFire(sc, t0.Add(time.Hour))
			fireCrash = nil
			count := func() (n int) {
				f.s.db.QueryRow(`SELECT count(*) FROM peer_messages WHERE schedule_id=?`, sc.ID).Scan(&n)
				return n
			}
			if !errors.Is(err, crash) || count() != 0 || len(f.occurrences(sc.ID)) != 0 || !f.sched(sc.ID).Cursor.IsZero() {
				t.Fatal("a crashed fire left something", err, count())
			}
			f.s.Close()
			f = fixtureAt(t, path)
			f.fire(sc, t0.Add(time.Hour))
			f.fire(sc, t0.Add(time.Hour))
			if n := count(); n != 1 {
				t.Fatal("messages", n)
			}
		})
	}
}

// A probe found this case: show by name after a one-shot ended.
func TestFindEndedScheduleByName(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	at := t0.Add(time.Hour)
	old := f.hourly("probe", func(in *ScheduleIn) { in.Cadence = schedule.Cadence{At: at} })
	f.fire(old, at)
	newer := f.hourly("probe", func(in *ScheduleIn) { in.Cadence = schedule.Cadence{At: at} })
	f.fire(newer, at)
	got, err := f.s.FindSchedule(f.ctx, "orig", "probe", false)
	if err != nil || got.ID != newer.ID || got.State != ScheduleEnded {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := f.s.FindSchedule(f.ctx, "", "probe", true); err != nil || got.ID != newer.ID {
		t.Fatalf("%+v %v", got, err)
	}
	_, err = f.s.FindSchedule(f.ctx, "other", "probe", false)
	must(t, err, ErrNotFound)
	live := f.hourly("probe")
	if got, err := f.s.FindSchedule(f.ctx, "orig", "probe", false); err != nil || got.ID != live.ID {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestOccurrenceRulesInSchema(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sc := f.hourly("report")
	runTask := f.fire(sc, t0.Add(time.Hour+time.Second)).Decided[0].TaskID
	tx, err := f.s.unlocked().BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	at := Stamp(t0)
	insert := func(due string, run int, settled string, taskID any) error {
		_, err := tx.Exec(`INSERT INTO schedule_occurrences(schedule_id,due,outcome,run,settled,task_id,count,last_due,created_at,updated_at)
VALUES(?,?,'admitted',?,?,?,1,?,?,?)`, sc.ID, due, run, settled, taskID, due, at, at)
		return err
	}
	for _, c := range []struct {
		name, settled, refused string
		run                    int
		taskID                 any
	}{
		{"second run in flight", "", "UNIQUE", 2, runTask},
		{"repeated run number", "ended", "UNIQUE", 1, runTask},
		{"no effect reference", "ended", "CHECK", 2, nil},
	} {
		if err := insert("probe:"+c.name, c.run, c.settled, c.taskID); err == nil || !strings.Contains(err.Error(), c.refused+" constraint failed") {
			t.Fatal(c.name, err)
		}
	}
	// The same row with a new number, settled, and its effect is taken.
	if err := insert("probe:control", 2, "ended", runTask); err != nil {
		t.Fatal(err)
	}
}
