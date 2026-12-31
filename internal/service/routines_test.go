package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

func TestDelegateRoutine(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	svc.SetClock(func() time.Time { return s0 })
	ctx := context.Background()
	cwd := t.TempDir()
	req := DelegateRequest{Originator: "me", Key: "k", Profile: "fake", Brief: "check CI", Title: "ci-watch", Cwd: cwd, Worktree: new(bool),
		Routine: &RoutineRequest{Every: "1h", Zone: "UTC", MaxRuns: 3}}
	tk, err := svc.Delegate(ctx, Agent, req)
	if err != nil {
		t.Fatal(err)
	}
	r := tk.Routine
	if r == nil || r.Name != "ci-watch" || r.Runs != 1 || r.MaxRuns != 3 || r.State != task.ScheduleActive || r.NextRun != task.Stamp(s0.Add(time.Hour)) ||
		r.LastRun == nil || r.LastRun.Due != task.DueInitial || r.Cadence == "" {
		t.Fatalf("%+v", r)
	}
	again, err := svc.Delegate(ctx, Agent, req)
	if err != nil || again.ID != tk.ID {
		t.Fatal(again.ID, err)
	}
	if list, _ := store.Schedules(ctx, task.ScheduleFilter{Owner: true}); len(list) != 1 || !list[0].Routine {
		t.Fatal(list)
	}
	v, err := svc.ScheduleShow(ctx, Agent, "ci-watch", ScheduleRef{Originator: "me"})
	if err != nil || !v.Routine || !strings.Contains(v.Delivery, "routine run") {
		t.Fatalf("%+v %v", v, err)
	}
	for _, c := range []struct {
		edit func(*DelegateRequest)
		want string
	}{
		{func(d *DelegateRequest) { d.Routine = &RoutineRequest{} }, "every or cron"},
		{func(d *DelegateRequest) { d.Routine = &RoutineRequest{Every: "1h", Cron: "0 9 * * *"} }, "exactly one of every"},
		{func(d *DelegateRequest) {
			d.Routine = &RoutineRequest{Every: "1h", Until: "2026-10-26T08:00", Zone: "UTC"}
		}, "until must be in the future"},
		{func(d *DelegateRequest) {
			d.Routine = &RoutineRequest{Every: "2h", Until: "2026-10-26T10:00", Zone: "UTC"}
		}, "no due before until"},
		{func(d *DelegateRequest) { d.To = "claude-1" }, "executor of this machine"},
		{func(d *DelegateRequest) { d.Machine = "mini" }, "executor of this machine"},
	} {
		in := req
		in.Key = "other"
		c.edit(&in)
		if _, err := svc.Delegate(ctx, Agent, in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%+v: %v, want %q", in.Routine, err, c.want)
		}
	}
}

func TestScheduleCreateRoutine(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	svc.SetClock(func() time.Time { return s0 })
	ctx := context.Background()
	tk := delegate(t, svc, "me", "k")
	if _, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Originator: "me", Name: "w", Task: tk.ID, Routine: true, At: "2026-10-26T12:00", Zone: "UTC"}); err == nil ||
		!strings.Contains(err.Error(), "every or cron") {
		t.Fatal(err)
	}
	v, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Originator: "me", Name: "watch", Task: tk.ID, Routine: true, Every: "1h", Zone: "UTC",
		Until: "2026-10-26T12:30"})
	if err != nil || !v.Routine || v.TargetText != "routine of task "+tk.ID {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Originator: "me", Name: "again", Task: tk.ID, Routine: true, Every: "1h"}); err == nil ||
		!strings.Contains(err.Error(), "has a routine") {
		t.Fatal(err)
	}
	got, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "me"})
	if err != nil || got.Routine == nil || got.Routine.ScheduleID != v.ID || got.Routine.Runs != 0 {
		t.Fatalf("%+v %v", got.Routine, err)
	}
	// An until edited to before the next due is a cutoff with no run
	// framed final: the summary turn is pending.
	if _, err := svc.EditSchedule(ctx, Agent, "watch", ScheduleEditRequest{Originator: "me", Until: "2026-10-26T09:30"}); err != nil {
		t.Fatal(err)
	}
	show, err := svc.ScheduleShow(ctx, Agent, v.ID, ScheduleRef{Originator: "me"})
	if err != nil || show.State != task.ScheduleFinalPending || show.EndReason != task.EndUntil || show.NextDue != "" {
		t.Fatalf("%+v %v", show, err)
	}
	if _, err := svc.EditSchedule(ctx, Agent, v.ID, ScheduleEditRequest{Originator: "me", Every: "2h"}); err == nil ||
		!strings.Contains(err.Error(), "final summary turn is pending") {
		t.Fatal(err)
	}
	if _, err := svc.RunSchedule(ctx, Agent, v.ID, ScheduleRef{Originator: "me"}); err == nil || !strings.Contains(err.Error(), "final summary") {
		t.Fatal(err)
	}
}

// An identical retry at +45m, when no due is left before until, and at +2h,
// after until.
func TestRoutineRetryAfterTheClockMoved(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	now := s0
	svc.SetClock(func() time.Time { return now })
	ctx := context.Background()
	req := DelegateRequest{Originator: "me", Key: "k", Profile: "fake", Brief: "check CI", Title: "ci", Cwd: t.TempDir(), Worktree: new(bool),
		Routine: &RoutineRequest{Every: "1h", Zone: "UTC", Until: "2026-10-26T10:30"}}
	tk, err := svc.Delegate(ctx, Agent, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, later := range []time.Duration{45 * time.Minute, 2 * time.Hour} {
		now = s0.Add(later)
		again, err := svc.Delegate(ctx, Agent, req)
		if err != nil || again.ID != tk.ID {
			t.Fatalf("+%s: %s %v", later, again.ID, err)
		}
	}
	if list, _ := store.Schedules(ctx, task.ScheduleFilter{Owner: true, Ended: true}); len(list) != 1 {
		t.Fatal(list)
	}
	// A new request is still checked at now.
	req.Key = "k2"
	if _, err := svc.Delegate(ctx, Agent, req); err == nil || !strings.Contains(err.Error(), "until must be in the future") {
		t.Fatal(err)
	}
}

// fakeSleepers records the pre-wakes asked for.
type fakeSleepers struct {
	mu    sync.Mutex
	asked []string
}

func (f *fakeSleepers) Asleep(string) bool                     { return true }
func (f *fakeSleepers) Awake(string) *host.AwakeReason         { return nil }
func (f *fakeSleepers) Prewakes() map[string]host.PrewakeCount { return nil }
func (f *fakeSleepers) Prewake(contextID, signal string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, contextID+" "+signal)
}

func (f *fakeSleepers) list() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func TestRoutinePrewakeTiming(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	svc.SetClock(func() time.Time { return s0 })
	sl := &fakeSleepers{}
	svc.SetSleepers(sl)
	ctx := context.Background()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "k", Profile: "fake", Brief: "check CI", Title: "ci-watch", Cwd: t.TempDir(),
		Worktree: new(bool), Routine: &RoutineRequest{Every: "1h", Zone: "UTC"}})
	if err != nil {
		t.Fatal(err)
	}
	due := s0.Add(time.Hour)
	clock := newClock(due.Add(-40 * time.Second))
	runTimer(t, svc, clock)
	d, timer := clock.sleep(t)
	if d != 30*time.Second || len(sl.list()) != 0 {
		t.Fatalf("slept %v, asked %v; want 30s to the lead and no pre-wake", d, sl.list())
	}
	clock.set(due.Add(-PrewakeLead))
	timer <- time.Time{}
	d, _ = clock.sleep(t)
	if want := []string{tk.ContextID + " " + host.PrewakeRoutine}; !slices.Equal(sl.list(), want) || d != PrewakeLead {
		t.Fatalf("asked %v, slept %v; want %v and %v to the due", sl.list(), d, want, PrewakeLead)
	}
	if _, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "me"}); err != nil || len(sl.list()) != 1 {
		t.Fatalf("a plain read asked a pre-wake: %v %v", sl.list(), err)
	}
	if _, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "me", Prewake: true}); err != nil ||
		sl.list()[1] != tk.ContextID+" "+host.PrewakeRead {
		t.Fatalf("the task tool's read: %v %v", sl.list(), err)
	}
}
