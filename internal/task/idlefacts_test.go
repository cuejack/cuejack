package task

import (
	"testing"
	"time"
)

func TestIdleMessageSentenceHolds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	before := f.delegate("k1", "before")
	ses := f.session(before)
	a := f.start(ses)
	f.idle(ses, a)
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: before.ID, Key: "m1", Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	f.report(ses, a, "succeeded", true)
	if got := f.state(before.ID, Completed); got.AttemptID != a.ID || got.Result == nil || got.Result.AttemptID != a.ID {
		t.Fatalf("a report before the message was taken: %+v", got)
	}

	after := f.delegate("k2", "after", func(d *Delegate) { d.ContextID, d.Profile, d.Cwd = before.ContextID, "", "" })
	b := f.start(ses)
	f.idle(ses, b)
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: after.ID, Key: "m2", Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	c := f.start(ses)
	if c == nil || c.TaskID != after.ID {
		t.Fatalf("the message was not taken: %+v", c)
	}
	f.report(ses, b, "succeeded", true)
	if got := f.state(after.ID, Working); got.AttemptID != c.ID || got.Result != nil {
		t.Fatalf("a report after the message was taken changed the task: %+v", got)
	}
}

func TestIdleDetailStatesFacts(t *testing.T) {
	t.Parallel()
	const start = "The turn ended without a report. "
	cases := []struct {
		v    IdleView
		want string
	}{
		{IdleView{Background: 1}, start + "1 background process still runs. " + IdleMessage},
		{IdleView{Background: 3}, start + "3 background processes still run. " + IdleMessage},
		{IdleView{BackgroundUnknown: true}, start + "Process list unavailable: background processes may still run. " + IdleMessage},
		{IdleView{HarnessError: "e."}, start + "Harness error: e. " + IdleMessage},
		{IdleView{Refused: true, HarnessError: "Flagged."}, "The provider refused the turn, and the turn ended without a report. Provider message: Flagged. " + IdleMessage},
		{IdleView{Refused: true, Background: 1}, "The provider refused the turn, and the turn ended without a report. 1 background process still runs. " + IdleMessage},
		{IdleView{ToolsFailed: 2}, start + "Every tool call in this turn failed (2 of 2). The task's activity shows the error. " + IdleMessage},
		{IdleView{}, ""},
	}
	for _, c := range cases {
		if got := IdleDetail(c.v); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.v, got, c.want)
		}
	}
	if IdleText("") != start+IdleMessage || IdleText("x") != "x" {
		t.Errorf("IdleText: %q", IdleText(""))
	}
	if IdleMessage != "A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task." {
		t.Errorf("IdleMessage = %q", IdleMessage)
	}
}

// A prompt end with a counted process and a pending wake.
func TestViewsShowTheWaitEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	since := time.Now().UTC()
	f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(since)}),
		wakesObs(ObservedWakes{Wakes: []Wake{shellWake(since, 0, false)}, Cycle: CycleRunning, CycleAt: rfc(since)}),
		Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"}, Observation{Kind: ObsIdle, AttemptID: a.ID, Background: 1})
	f.state(tk.ID, Working)
	ran := since.Add(time.Second)
	f.observe(ses, wakesObs(ObservedWakes{Wakes: []Wake{shellWake(since, 0, true)}, Cycle: CycleRunning, CycleAt: rfc(ran)}),
		wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(ran)}),
		wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(ran.Add(time.Second))}))
	want := "The turn it started on its own ended without a report. " + IdleMessage
	if d := f.idleDetails(tk.ID); len(d) != 1 || d[0] != want {
		t.Fatalf("idle notices = %q", d)
	}
	if got := f.state(tk.ID, InputRequired+"/"+ReasonNoReport); got.Idle.Detail() != want {
		t.Fatalf("task view = %q", got.Idle.Detail())
	}
	list, err := f.s.AgentTasks(f.ctx, Agent{Kind: "executor", NativeKey: tk.ContextID})
	if err != nil || len(list) != 1 || list[0].Idle.Detail() != want {
		t.Fatalf("agent tasks = %+v %v", list, err)
	}
}
