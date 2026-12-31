package service

import (
	"context"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

func TestContinuationAfterAFailedAdjustment(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "orig", "first")
	c, err := svc.Adjust(ctx, Agent, tk.ContextID, AdjustRequest{Originator: "orig", Model: "small", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AdjustAnswered(ctx, tk.ContextID, c.Adjustment.Revision, "effort refused"); err != nil {
		t.Fatal(err)
	}
	next, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "next", ContextID: tk.ContextID, Brief: "next", Model: "small", Effort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Context(ctx, tk.ContextID)
	byNext := task.AdjustBy{Model: next.ID, Effort: next.ID}
	if err != nil || got.AdjustPending != (task.Adjustment{Model: "small", Effort: "low", By: byNext}) || got.AdjustBlocked() {
		t.Fatalf("context = %+v %v", got, err)
	}
	if r := next.Options.Requested; r["model"] != "small" || r["effort"] != "low" {
		t.Fatalf("requested = %+v", r)
	}
	// The same options again after another failure: the retry replaces it.
	if err := s.AdjustAnswered(ctx, tk.ContextID, got.AdjustRevision, "transient failure"); err != nil {
		t.Fatal(err)
	}
	again, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "again", ContextID: tk.ContextID, Brief: "again", Model: "small", Effort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	byAgain := task.AdjustBy{Model: again.ID, Effort: again.ID}
	if got, err = s.Context(ctx, tk.ContextID); err != nil || got.AdjustBlocked() || got.AdjustPending != (task.Adjustment{Model: "small", Effort: "low", By: byAgain}) {
		t.Fatalf("after a retry = %+v %v", got, err)
	}
}

// A continuation's options are checked against the owner's limits; a
// repeat adjusts nothing more; a value it does not name stays.
func TestContinuationLimitsAndIdempotency(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "first", Profile: "fake", Cwd: "/work", Brief: "first",
		Snapshot: &task.Snapshot{Config: []byte(`{"name":"fake","adjust":{"models":["small"]}}`)}})
	if err != nil {
		t.Fatal(err)
	}
	in := DelegateRequest{Originator: "orig", Key: "next", ContextID: tk.ContextID, Brief: "next", Model: "forbidden"}
	if _, err := svc.Delegate(ctx, Agent, in); CodeOf(err) != InvalidArgument {
		t.Fatalf("owner limits not enforced: %v", err)
	}
	in.Model = "small"
	next, err := svc.Delegate(ctx, Agent, in)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	rev := c.AdjustRevision
	if again, err := svc.Delegate(ctx, Agent, in); err != nil || again.ID != next.ID {
		t.Fatalf("repeat = %+v %v", again, err)
	}
	if c, _ = s.Context(ctx, tk.ContextID); c.AdjustRevision != rev {
		t.Fatal("a repeat adjusted again")
	}
	in.Key, in.Model, in.Effort = "effort", "", "low"
	if _, err := svc.Delegate(ctx, Agent, in); err != nil {
		t.Fatal(err)
	}
	if c, _ = s.Context(ctx, tk.ContextID); c.Adjust.Model != "small" || c.Adjust.Effort != "low" {
		t.Fatalf("adjust = %+v", c.Adjust)
	}
}

func TestContextOptionsTrackTheLatestReport(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "orig", "first")
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Seq: 1, Kind: task.ObsConfig,
		Launch: &task.ObservedLaunch{Applied: map[string]string{"model": "a"}, Targets: map[string]string{"model": "a"}}}}); err != nil {
		t.Fatal(err)
	}
	for _, effective := range []string{"b", "a"} {
		if err := s.SettingsInEffect(ctx, c.ID, map[string]string{"model": effective}, []string{"model"}, nil); err != nil {
			t.Fatal(err)
		}
		got, err := svc.Task(ctx, Owner, tk.ID, TaskQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if o := got.Options.Context; o.Effective["model"] != effective || len(o.Unverified) != 1 || o.Unverified[0] != "model" {
			t.Fatalf("context options = %+v", o)
		}
		if got.Options.Ran != nil {
			t.Fatalf("no turn of the task ran, yet ran = %+v", got.Options.Ran)
		}
	}
}

// importTurn imports the host journal of one turn of attempt a in session:
// a next-turn adjustment that applied revision (0: none) and set every
// effective setting as its target, the prompt, its end and idle.
func importTurn(t *testing.T, s *task.Store, session string, seq *int64, turn int, a *task.Attempt, revision int64, effective map[string]string, unverified []string) {
	t.Helper()
	ctx := context.Background()
	var obs []task.Observation
	if effective != nil {
		origins := map[string]task.TargetOrigin{}
		for k := range effective {
			origins[k] = task.TargetOrigin{Request: task.OriginRevision, Revision: revision}
		}
		obs = append(obs, task.Observation{Kind: task.ObsNote, AttemptID: a.ID,
			Settings: &task.ObservedSettings{Effective: effective, Unverified: unverified, Revision: revision, Origins: origins, OriginsStated: true}})
	}
	obs = append(obs, task.Observation{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: turn},
		task.Observation{Kind: task.ObsTurnEnd, Turn: turn, StopReason: "end_turn"}, task.Observation{Kind: task.ObsIdle, AttemptID: a.ID})
	for i := range obs {
		obs[i].Seq = *seq + int64(i) + 1
	}
	if err := s.Import(ctx, session, *seq, *seq+int64(len(obs)), obs); err != nil {
		t.Fatal(err)
	}
	*seq += int64(len(obs))
}

func TestTurnRecordsTheRevisionItApplied(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "orig", "first")
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	first, err := s.Adjust(ctx, "orig", c.ID, task.Adjustment{Model: "small"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if _, err := s.Adjust(ctx, "orig", c.ID, task.Adjustment{Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	var seq int64
	importTurn(t, s, c.SessionID, &seq, 1, a, first.AdjustRevision, map[string]string{"model": "small"}, nil)
	got, err := svc.Task(ctx, Owner, tk.ID, TaskQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if st := got.Attempts[0].Settings; st == nil || st.Sources["model"] != SourceAdjust || st.Effective["model"] != "small" {
		t.Fatalf("settings = %+v", st)
	}
}

func TestTurnHistoryStaysApartFromTheContext(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "orig", "first")
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Seq: 1, Kind: task.ObsConfig,
		Launch: &task.ObservedLaunch{Applied: map[string]string{"model": "zero"}}, Settings: &task.ObservedSettings{Effective: map[string]string{"model": "zero"}}}}); err != nil {
		t.Fatal(err)
	}
	seq := int64(1)
	for i, model := range []string{"one", "two"} {
		if i > 0 {
			if _, _, err := s.Message(ctx, task.MessageIn{Originator: "orig", TaskID: tk.ID, Key: "m", Text: "continue"}); err != nil {
				t.Fatal(err)
			}
		}
		adj, err := s.Adjust(ctx, "orig", c.ID, task.Adjustment{Model: model})
		if err != nil {
			t.Fatal(err)
		}
		a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
		if err != nil || a == nil {
			t.Fatal(a, err)
		}
		importTurn(t, s, c.SessionID, &seq, i+1, a, adj.AdjustRevision, map[string]string{"model": model}, []string{"model"})
	}
	if err := s.SettingsInEffect(ctx, c.ID, map[string]string{"model": "current"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	d, err := svc.Task(ctx, Owner, tk.ID, TaskQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Attempts) != 2 || d.Attempts[0].Settings.Effective["model"] != "one" || d.Attempts[1].Settings.Effective["model"] != "two" ||
		d.Options.Ran.Effective["model"] != "two" || d.Options.Context.Effective["model"] != "current" || len(d.Options.Requested) != 0 {
		t.Fatalf("history mixed with the context: %+v", d)
	}
	for _, a := range d.Attempts {
		if a.Settings.Sources["model"] != SourceAdjust || len(a.Settings.Unverified) != 1 {
			t.Fatalf("settings = %+v", a.Settings)
		}
	}
}

func TestTurnFromBeforeTheUpgradeSaysItsSourceIsUnknown(t *testing.T) {
	t.Parallel()
	f := task.OptionFacts{Options: task.Options{Model: "m"}, Config: []byte(`{"model":"m"}`)}
	got := attemptSettings(f, &task.TurnSettings{Effective: map[string]string{"model": "n", "thought_level": "low"}, AdjustUnknown: true})
	if got.Sources["model"] != SourceNotRecorded || got.Sources["effort"] != SourceNotRecorded {
		t.Fatalf("sources = %+v", got.Sources)
	}
}

func TestContextWithoutSnapshotHasNoProfile(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "old", Profile: "fake", Brief: "b", Cwd: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Adjust(ctx, Agent, tk.ContextID, AdjustRequest{Originator: "orig", Model: "small"}); CodeOf(err) != Unavailable || !strings.Contains(err.Error(), "no configuration snapshot") {
		t.Fatalf("adjust = %v", err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "next", ContextID: tk.ContextID, Brief: "next", Model: "small"}); CodeOf(err) != Unavailable {
		t.Fatalf("continuation = %v", err)
	}
}
