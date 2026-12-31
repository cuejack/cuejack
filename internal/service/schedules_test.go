package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

var s0 = time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)

// fakeClock has a wall clock the test sets and timers the test fires, apart: a
// jump of the wall clock wakes no timer, and a timer can fire late, as after a
// suspend.
type fakeClock struct {
	mu     sync.Mutex
	wall   time.Time
	asked  chan time.Duration
	timers chan chan time.Time
}

func newClock(at time.Time) *fakeClock {
	return &fakeClock{wall: at, asked: make(chan time.Duration, 16), timers: make(chan chan time.Time, 16)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wall
}

func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	c.wall = t
	c.mu.Unlock()
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.asked <- d
	c.timers <- ch
	return ch
}

// sleep waits for the timer to ask for a sleep, and returns its length and
// the timer.
func (c *fakeClock) sleep(t *testing.T) (time.Duration, chan time.Time) {
	t.Helper()
	select {
	case d := <-c.asked:
		return d, <-c.timers
	case <-time.After(testenv.Scale(10 * time.Second)):
		t.Fatal("the timer did not sleep")
	}
	return 0, nil
}

// beatSetup is a service with a pull session (as the Claude Mod's) and an
// owner's hourly heartbeat to it from s0.
func beatSetup(t *testing.T) (*Service, *task.Store, string, ScheduleView) {
	t.Helper()
	svc, store := openRoster(t, hookFake{})
	svc.SetClock(func() time.Time { return s0 })
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "hooked:s1", Waiter: "w1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	list, _ := store.AgentsOf(ctx, "hooked:s1")
	v, err := svc.CreateSchedule(ctx, Owner, ScheduleRequest{Name: "beat", Agent: list[0].Handle, Text: "check the build", Every: "1h", Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	return svc, store, list[0].Handle, v
}

func runTimer(t *testing.T, svc *Service, clock *fakeClock) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); svc.RunSchedules(ctx, clock, func(err error) { t.Error(err) }) }()
	t.Cleanup(func() { cancel(); <-done })
}

func occurrences(t *testing.T, svc *Service, name string) []ScheduleOccurrence {
	t.Helper()
	v, err := svc.ScheduleShow(context.Background(), Owner, name, ScheduleRef{})
	if err != nil {
		t.Fatal(err)
	}
	return v.Occurrences
}

// A forward jump of the wall clock, which wakes no Go timer, fires the due
// within the interval.
func TestWallJumpForwardFiresWithinInterval(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := beatSetup(t)
	clock := newClock(s0)
	runTimer(t, svc, clock)
	d, timer := clock.sleep(t)
	if d != ScheduleInterval {
		t.Fatalf("slept %v with the next due an hour away, want %v", d, ScheduleInterval)
	}
	clock.set(s0.Add(time.Hour + 30*time.Second))
	timer <- time.Time{}
	d, _ = clock.sleep(t)
	if o := occurrences(t, svc, "beat"); len(o) != 1 || o[0].Outcome != task.Admitted || o[0].Due != task.Stamp(s0.Add(time.Hour)) {
		t.Fatal(o)
	}
	if d > ScheduleInterval {
		t.Fatal(d)
	}
}

// A suspend stops the timer's clock but not the wall clock: on resume the
// latest due within its grace runs once and the earlier ones fold into one
// missed record.
func TestSuspendThenResume(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := beatSetup(t)
	clock := newClock(s0)
	runTimer(t, svc, clock)
	_, timer := clock.sleep(t)
	clock.set(s0.Add(3*time.Hour + 10*time.Minute)) // the Mac slept
	timer <- time.Time{}
	clock.sleep(t)
	o := occurrences(t, svc, "beat")
	if len(o) != 2 || o[1].Reason != task.SkipMissed || o[1].Count != 2 || o[0].Outcome != task.Admitted || o[0].Due != task.Stamp(s0.Add(3*time.Hour)) {
		t.Fatal(o)
	}
}

func TestHeartbeatToIdleClaudeSession(t *testing.T) {
	t.Parallel()
	svc, store, _, v := beatSetup(t)
	ctx := context.Background()
	if err := svc.EvaluateSchedules(ctx, s0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "hooked:s1", Waiter: "w1"}, 0)
	if err != nil || p.Digest == "" {
		t.Fatalf("%+v %v", p, err)
	}
	for _, want := range []string{"from schedule 'beat' (set by the owner)", "Scheduled message. Cuejack sends it on a timer that the owner set. It is not live input from your user.",
		"check the build", "Nothing replies to it."} {
		if !strings.Contains(p.Text, want) {
			t.Fatalf("missing %q in:\n%s", want, p.Text)
		}
	}
	if len(p.Notices) != 1 || p.Notices[0].Message == nil || p.Notices[0].Message.Metadata.Schedule == nil ||
		p.Notices[0].Message.Metadata.Schedule.SetBy != "the owner" {
		t.Fatalf("%+v", p.Notices)
	}
	if inputs, err := store.NextInput(ctx, "hooked:s1", false); err != nil || inputs != nil {
		t.Fatal("a heartbeat took the owner-input path", inputs, err)
	}
	if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: "hooked:s1", IDs: []string{p.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.EvaluateSchedules(ctx, s0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	o := occurrences(t, svc, v.Name)
	if len(o) != 2 || o[0].Outcome != task.Admitted || o[1].Settled != "acked" {
		t.Fatal(o)
	}
}

// A heartbeat to a Codex thread rides the thread's turn hook as any message
// does: the Stop hook carries the digest once.
func TestHeartbeatToCodexThread(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := beatSetup(t)
	ctx := context.Background()
	if err := svc.EvaluateSchedules(ctx, s0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	out, err := svc.Hook(ctx, Agent, HookRequest{Originator: "hooked:s1", Event: harness.HookStop, TurnID: "t1"})
	if err != nil || !strings.Contains(out.Text, "from schedule 'beat'") || !strings.Contains(out.Text, "check the build") {
		t.Fatalf("%+v %v", out, err)
	}
	if again, _ := svc.Hook(ctx, Agent, HookRequest{Originator: "hooked:s1", Event: harness.HookStop, TurnID: "t2"}); again.Digest != "" {
		t.Fatal("handed twice")
	}
}

func TestCreateScheduleChecks(t *testing.T) {
	t.Parallel()
	svc, store, handle, _ := beatSetup(t)
	ctx := context.Background()
	base := ScheduleRequest{Name: "x", Agent: handle, Text: "hi", Every: "1h"}
	for _, c := range []struct {
		edit func(*ScheduleRequest)
		want string
	}{
		{func(r *ScheduleRequest) { r.Task = "task_1" }, "exactly one target"},
		{func(r *ScheduleRequest) { r.Cron = "0 9 * * *" }, "exactly one of every"},
		{func(r *ScheduleRequest) { r.Every = "4m" }, "at least 5m"},
		{func(r *ScheduleRequest) { r.Every, r.At = "", "2026-10-26T08:00" }, "at must be in the future"},
		{func(r *ScheduleRequest) { r.Machine = "mini" }, RemoteSchedule},
		{func(r *ScheduleRequest) { r.Agent = handle + "@mini" }, ""},
		{func(r *ScheduleRequest) { r.Every, r.At, r.Zone = "", "2026-03-29T02:30", "Europe/Berlin" }, "does not exist"},
		{func(r *ScheduleRequest) {
			r.Agent, r.Text, r.Delegate = "", "", &ScheduleTemplate{Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)}
		}, "needs a route"},
		{func(r *ScheduleRequest) {
			r.Agent, r.Text, r.Route, r.Delegate = "", "", "me", &ScheduleTemplate{Profile: "nope", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)}
		}, "nope"},
		{func(r *ScheduleRequest) { r.Name = "beat" }, "has this name"},
	} {
		in := base
		c.edit(&in)
		_, err := svc.CreateSchedule(ctx, Owner, in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%+v: %v, want %q", in, err, c.want)
		}
	}
	if _, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Name: "y", Route: "x", Originator: "me", Agent: handle, Text: "hi", Every: "1h"}); err == nil {
		t.Fatal("an agent named a route")
	}
	j, _, err := store.JoinAgent(ctx, task.JoinIn{Client: "desktop", Surface: "app", Connection: "con_1", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := svc.CreateSchedule(ctx, Owner, ScheduleRequest{Name: "pull", Agent: j.Handle, Text: "hi", Cron: "*/3 * * * *"})
	if err != nil || len(v.Warnings) != 2 || !strings.Contains(v.Warnings[0], "A run does not wake it") || !strings.Contains(v.Warnings[1], "less than 5m apart") ||
		!strings.Contains(v.Delivery, "not woken") {
		t.Fatalf("%+v %v", v, err)
	}
	// A delegating schedule of an agent: its template resolves now, and
	// each run is that agent's task.
	d, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Name: "report", Originator: "me", Every: "1h", Zone: "UTC",
		Delegate: &ScheduleTemplate{Profile: "fake", Brief: "write the report", Cwd: t.TempDir(), Worktree: new(bool)}})
	if err != nil || d.Route != "me" || d.SetBy != "agent me" || d.Target != task.TargetDelegate || d.Retain != task.RetainUntilAccepted {
		t.Fatalf("%+v %v", d, err)
	}
	if err := svc.EvaluateSchedules(ctx, s0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	o := occurrences(t, svc, d.ID)
	if len(o) != 1 || o[0].TaskID == "" {
		t.Fatal(o)
	}
	tk, err := svc.Task(ctx, Agent, o[0].TaskID, TaskQuery{Originator: "me"})
	if err != nil || tk.Title != "report · 2026-10-26 10:00" {
		t.Fatalf("%+v %v", tk.Title, err)
	}
	if list, _ := svc.Schedules(ctx, Agent, ScheduleQuery{Originator: "me"}); len(list.Schedules) != 1 {
		t.Fatal(list)
	}
	if list, _ := svc.Schedules(ctx, Owner, ScheduleQuery{}); len(list.Schedules) != 3 {
		t.Fatal(list)
	}
	if _, err := svc.PauseSchedule(ctx, Agent, "beat", ScheduleRef{Originator: "me"}); err == nil {
		t.Fatal("an agent paused the owner's schedule")
	}
	// A manual run while one is in flight is refused with why.
	if _, err := svc.RunSchedule(ctx, Agent, "report", ScheduleRef{Originator: "me"}); err == nil || !strings.Contains(err.Error(), "has not settled") {
		t.Fatal(err)
	}
}

// The run in flight is read on its own, not from the 20 newest rows: a
// heartbeat the session never reads stays in flight in the view after more
// than 20 later rows.
func TestInFlightOutsideRecentHistory(t *testing.T) {
	t.Parallel()
	svc, store, _, v := beatSetup(t)
	ctx := context.Background()
	if err := svc.EvaluateSchedules(ctx, s0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i := 3; i <= 25; i += 2 {
		if err := svc.EvaluateSchedules(ctx, s0.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	all, err := store.Occurrences(ctx, v.ID, 100)
	if err != nil || len(all) <= 20 {
		t.Fatal(len(all), err)
	}
	first := all[len(all)-1]
	if first.Outcome != task.Admitted || first.Settled != "" {
		t.Fatal(first)
	}
	got, err := svc.ScheduleShow(ctx, Owner, v.ID, ScheduleRef{})
	if err != nil || got.InFlight == nil || got.InFlight.Due != first.Due || len(got.Occurrences) != 20 {
		t.Fatalf("%+v %v", got.InFlight, err)
	}
	list, _ := svc.Schedules(ctx, Owner, ScheduleQuery{})
	if len(list.Schedules) != 1 || list.Schedules[0].InFlight == nil {
		t.Fatal(list)
	}
}

func TestOneShotAfterStart(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	svc.SetClock(func() time.Time { return s0 })
	ctx := context.Background()
	start := task.Stamp(s0.Add(2 * time.Hour))
	tmpl := &ScheduleTemplate{Profile: "fake", Brief: "a check", Cwd: t.TempDir(), Worktree: new(bool)}
	for _, c := range []struct {
		at time.Duration
		ok bool
	}{{time.Hour, false}, {2 * time.Hour, false}, {3 * time.Hour, true}} {
		name := fmt.Sprintf("once-%v", c.at)
		at := task.Stamp(s0.Add(c.at))
		v, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Originator: "me", Name: name, Delegate: tmpl, At: at, Start: start, Zone: "UTC"})
		if c.ok != (err == nil) || (err != nil && CodeOf(err) != InvalidArgument) {
			t.Fatalf("at %v: %v", c.at, err)
		}
		if c.ok && v.NextDue != at {
			t.Fatalf("at %v: next due %s", c.at, v.NextDue)
		}
	}
	if _, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Originator: "me", Name: "edited", Delegate: tmpl, Every: "1h", Start: start, Zone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at time.Duration
		ok bool
	}{{time.Hour, false}, {2 * time.Hour, false}, {3 * time.Hour, true}} {
		at := task.Stamp(s0.Add(c.at))
		v, err := svc.EditSchedule(ctx, Agent, "edited", ScheduleEditRequest{Originator: "me", At: at})
		if c.ok != (err == nil) || (err != nil && CodeOf(err) != InvalidArgument) {
			t.Fatalf("edit at %v: %v", c.at, err)
		}
		if c.ok && (v.NextDue != at || v.State != task.ScheduleActive) {
			t.Fatalf("edit at %v: %+v", c.at, v)
		}
	}
}

// The value stays a known originator, so the handle check passes it.
func TestLegacyHandleScheduleWarnsUntilClaim(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t)
	svc.SetClock(func() time.Time { return s0 })
	ctx := t.Context()
	j := join(t, svc, "c1")
	// The stored shape from before the handle check: the service call skips
	// only the sockets' entry check.
	v, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Name: "nightly-full", Originator: j.Handle, Cron: "0 3 * * *", Zone: "UTC",
		Delegate: &ScheduleTemplate{Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)}})
	if err != nil {
		t.Fatal(err)
	}
	claim := "cuejack schedule claim " + v.ID + " --owner --originator " + j.Originator
	warned := func(ws []string) bool {
		return len(ws) == 1 && strings.Contains(ws[0], `Route "`+j.Handle+`" is a handle`) && strings.Contains(ws[0], `originator is "`+j.Originator+`"`) &&
			strings.HasSuffix(ws[0], claim)
	}
	if !warned(v.Warnings) {
		t.Fatal("create", v.Warnings)
	}
	own, err := svc.Schedules(ctx, Owner, ScheduleQuery{})
	if err != nil || len(own.Schedules) != 1 || !warned(own.Schedules[0].Warnings) {
		t.Fatal("list", own, err)
	}
	if sv, err := svc.ScheduleShow(ctx, Owner, v.ID, ScheduleRef{}); err != nil || !warned(sv.Warnings) {
		t.Fatal("show", sv.Warnings, err)
	}
	if err := svc.CheckCaller(ctx, j.Handle); err != nil {
		t.Fatal("a known originator that equals a handle:", err)
	}
	// The timer keeps running it.
	if err := svc.EvaluateSchedules(ctx, s0.Add(18*time.Hour)); err != nil {
		t.Fatal(err)
	}
	o := occurrences(t, svc, v.ID)
	if len(o) != 1 || o[0].TaskID == "" {
		t.Fatal(o)
	}
	first, err := svc.Task(ctx, Owner, o[0].TaskID, TaskQuery{})
	if err != nil {
		t.Fatal(err)
	}
	finish(t, store, first.Task, "succeeded")
	c, err := svc.ClaimSchedule(ctx, Owner, v.ID, ScheduleRef{Originator: j.Originator})
	if err != nil || len(c.Warnings) != 0 {
		t.Fatal("claim", c.Warnings, err)
	}
	run, err := svc.RunSchedule(ctx, Agent, v.ID, ScheduleRef{Originator: j.Originator})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Task(WithJoined(ctx, BindRequest{Handle: j.Handle, Connection: "c1"}), Agent, run.Run.TaskID, TaskQuery{Originator: j.Originator}); err != nil {
		t.Fatal("after claim", err)
	}
}

// "+D" is D from now, by the service's clock, at creation and in an edit.
func TestScheduleAtFromNow(t *testing.T) {
	t.Parallel()
	svc, _, handle, _ := beatSetup(t)
	ctx := context.Background()
	for at, want := range map[string]time.Duration{"+30m": 30 * time.Minute, "+2h": 2 * time.Hour, "+1d": 24 * time.Hour} {
		v, err := svc.CreateSchedule(ctx, Owner, ScheduleRequest{Name: "at " + at, Agent: handle, Text: "x", At: at, Zone: "Europe/Berlin"})
		if err != nil || v.NextDue != task.Stamp(s0.Add(want)) {
			t.Fatalf("%s: due %s %v, want %s", at, v.NextDue, err, s0.Add(want))
		}
	}
	svc.SetClock(func() time.Time { return s0.Add(time.Hour) })
	if v, err := svc.EditSchedule(ctx, Owner, "at +2h", ScheduleEditRequest{At: "+2h"}); err != nil || v.NextDue != task.Stamp(s0.Add(3*time.Hour)) {
		t.Fatal(v.NextDue, err)
	}
	for _, at := range []string{"2h", "+0m", "+-2h", "+soon"} {
		if _, err := svc.CreateSchedule(ctx, Owner, ScheduleRequest{Name: "bad", Agent: handle, Text: "x", At: at}); CodeOf(err) != InvalidArgument {
			t.Fatal(at, err)
		}
	}
}
