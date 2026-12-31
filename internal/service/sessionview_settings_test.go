package service

import (
	"context"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// settingsSetup is a pull session "lead" whose executor profile "fake"
// (provider claude) asks for model small and effort low, and may change
// to big and high.
func settingsSetup(t *testing.T) *digestEnv {
	t.Helper()
	p := fixtureProfile
	p.Provider, p.Path = "claude", "/bin/sh"
	p.Model, p.Effort = "small", "low"
	p.Adjust.Models, p.Adjust.Efforts = []string{"small", "big"}, []string{"low", "high"}
	return digestSetupWith(t, p)
}

// delegateWith delegates title from lead with the call's model and
// effort ("" asks for none).
func (e *digestEnv) delegateWith(title, model, effort string) Task {
	e.t.Helper()
	tk, err := e.svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: "pull:lead", Key: title, Profile: "fake", Brief: "fixture\nsecond line",
		Title: title, Model: model, Effort: effort, Cwd: e.t.TempDir(), Worktree: new(bool)})
	if err != nil {
		e.t.Fatal(err)
	}
	return tk
}

// reportedSettings starts the task's next turn after its session reported
// these settings in effect, with the model's display name.
func reportedSettings(t *testing.T, s *task.Store, tk Task, effective map[string]string, modelName string) *session {
	t.Helper()
	c, err := s.Context(context.Background(), tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(context.Background(), c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	ses := &session{t: t, s: s, id: c.SessionID}
	ses.add(task.Observation{Kind: task.ObsConfig, Settings: &task.ObservedSettings{Effective: effective, ModelName: modelName}})
	ses.next()
	return ses
}

func taskOf(t *testing.T, v SessionView, id string) SessionTask {
	t.Helper()
	for _, x := range v.Sessions[0].Tasks {
		if x.TaskID == id {
			return x
		}
	}
	t.Fatalf("no task %s in %+v", id, v.Sessions[0].Tasks)
	return SessionTask{}
}

// A queued task without an attempt and a running one.
func TestSessionViewTaskSettings(t *testing.T) {
	t.Parallel()
	e := settingsSetup(t)
	profile := e.delegateWith("by profile", "", "")
	override := e.delegateWith("overridden", "big", "high")
	running := e.delegateWith("running", "", "")
	reportedSettings(t, e.store, running, map[string]string{"model": "big", "thought_level": "high"}, "Big Model")
	v := e.view("lead")
	if s := taskOf(t, v, profile.ID).Settings; s == nil || *s != (WorkerSettings{Basis: SettingsRequested, Provider: "claude", Profile: "fake", Model: "small", Effort: "low"}) {
		t.Fatalf("by profile: %+v", s)
	}
	if s := taskOf(t, v, override.ID).Settings; s == nil || *s != (WorkerSettings{Basis: SettingsRequested, Provider: "claude", Profile: "fake", Model: "big", Effort: "high"}) {
		t.Fatalf("override: %+v", s)
	}
	if s := taskOf(t, v, running.ID).Settings; s == nil || *s != (WorkerSettings{Basis: SettingsEffective, Provider: "claude", Profile: "fake", Model: "big", ModelName: "Big Model", Effort: "high"}) {
		t.Fatalf("running: %+v", s)
	}
}

// The idle notice of the first turn, after the next turn runs with other
// settings.
func TestSessionViewNoticeSettingsAreItsAttempts(t *testing.T) {
	t.Parallel()
	e := settingsSetup(t)
	ctx := context.Background()
	tk := e.delegateWith("two turns", "", "")
	ses := reportedSettings(t, e.store, tk, map[string]string{"model": "small", "thought_level": "low"}, "Small Model")
	// The first turn ends without a report: the idle notice is about it.
	ses.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: ses.att})
	first := ses.att
	p, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0)
	if err != nil || len(p.Notices) != 1 || p.Notices[0].AttemptID != first {
		t.Fatal(p, err)
	}
	if _, err := e.svc.Adjust(ctx, Agent, tk.ContextID, AdjustRequest{Originator: "pull:lead", Model: "big", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	ses.add(task.Observation{Kind: task.ObsConfig, Settings: &task.ObservedSettings{Effective: map[string]string{"model": "big", "thought_level": "high"}, ModelName: "Big Model"}})
	ses.next()
	if ses.att == first {
		t.Fatal("no second attempt")
	}
	s := e.view("lead").Sessions[0]
	if cur := taskOf(t, e.view("lead"), tk.ID).Settings; cur == nil || cur.Model != "big" || cur.ModelName != "Big Model" || cur.Basis != SettingsEffective {
		t.Fatalf("current: %+v", cur)
	}
	if len(s.Notices) != 1 || s.Notices[0].Task == nil || s.Notices[0].Task.Settings == nil ||
		*s.Notices[0].Task.Settings != (WorkerSettings{Basis: SettingsEffective, Provider: "claude", Profile: "fake", Model: "small", ModelName: "Small Model", Effort: "low"}) {
		t.Fatalf("notice: %+v", s.Notices)
	}
}

func TestSessionViewUntitledTaskShowsItsBriefLine(t *testing.T) {
	t.Parallel()
	e := settingsSetup(t)
	tk := e.delegateWith("", "", "")
	if x := taskOf(t, e.view("lead"), tk.ID); x.Title != "fixture" {
		t.Fatalf("%+v", x)
	}
}

func TestSessionViewBadSettingsLoseNothingElse(t *testing.T) {
	t.Parallel()
	e := settingsSetup(t)
	healthy := e.delegateWith("healthy", "", "")
	bad := e.delegateWith("bad", "", "")
	ses := reportedSettings(t, e.store, bad, map[string]string{"model": "big", "thought_level": "high"}, "Big Model")
	e.raw(`UPDATE attempts SET settings='[]' WHERE id=?`, ses.att)
	v := e.view("lead")
	if s := taskOf(t, v, healthy.ID).Settings; s == nil || s.Basis != SettingsRequested || s.Model != "small" {
		t.Fatalf("healthy: %+v", s)
	}
	if s := taskOf(t, v, bad.ID).Settings; s == nil || *s != (WorkerSettings{Basis: SettingsUnreadable, Provider: "claude", Profile: "fake"}) {
		t.Fatalf("bad: %+v", s)
	}
	// The tasks list shares the task projection (complete): it keeps the
	// task and marks its latest turn's settings unreadable.
	page, err := e.svc.Tasks(context.Background(), Owner, TasksQuery{Originator: "pull:lead"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range page.Tasks {
		if x.ID == bad.ID {
			found = x.Options != nil && x.Options.Ran == nil && x.Options.RanUnreadable
		}
	}
	if !found || len(page.Tasks) != 2 {
		t.Fatalf("tasks list: %+v", page.Tasks)
	}
}

func TestSessionViewOldNoticeSurvivesANewerBadAttempt(t *testing.T) {
	t.Parallel()
	e := settingsSetup(t)
	ctx := context.Background()
	tk := e.delegateWith("two turns", "", "")
	ses := reportedSettings(t, e.store, tk, map[string]string{"model": "small", "thought_level": "low"}, "Small Model")
	ses.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: ses.att})
	if p, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0); err != nil || len(p.Notices) != 1 {
		t.Fatal(p, err)
	}
	if _, err := e.svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	ses.add(task.Observation{Kind: task.ObsConfig, Settings: &task.ObservedSettings{Effective: map[string]string{"model": "big", "thought_level": "high"}}})
	ses.next()
	e.raw(`UPDATE attempts SET settings='[]' WHERE id=?`, ses.att)
	s := e.view("lead").Sessions[0]
	if len(s.Notices) != 1 || s.Notices[0].Evidence != EvidenceVisible || s.Notices[0].Task == nil || s.Notices[0].Task.Settings == nil ||
		*s.Notices[0].Task.Settings != (WorkerSettings{Basis: SettingsEffective, Provider: "claude", Profile: "fake", Model: "small", ModelName: "Small Model", Effort: "low"}) {
		t.Fatalf("notice: %+v", s.Notices)
	}
	if cur := taskOf(t, e.view("lead"), tk.ID).Settings; cur == nil || cur.Basis != SettingsUnreadable {
		t.Fatalf("current: %+v", cur)
	}
}

// A message changed the context's targets after the past attempt.
func TestSessionViewPastAttemptWithoutSettingsShowsNone(t *testing.T) {
	t.Parallel()
	e := settingsSetup(t)
	ctx := context.Background()
	tk := e.delegateWith("two turns", "", "")
	ses := started(t, e.store, tk)
	ses.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: ses.att})
	if p, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0); err != nil || len(p.Notices) != 1 {
		t.Fatal(p, err)
	}
	before := e.view("lead").Sessions[0].Notices
	if len(before) != 1 || before[0].Task.Settings == nil || *before[0].Task.Settings != (WorkerSettings{Basis: SettingsRequested, Provider: "claude", Profile: "fake", Model: "small", Effort: "low"}) {
		t.Fatalf("current attempt: %+v", before)
	}
	if _, err := e.svc.Adjust(ctx, Agent, tk.ContextID, AdjustRequest{Originator: "pull:lead", Model: "big", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	ses.next()
	after := e.view("lead").Sessions[0]
	if len(after.Notices) != 1 || after.Notices[0].Task == nil || after.Notices[0].Task.Settings != nil {
		t.Fatalf("past attempt: %+v", after.Notices[0].Task)
	}
	if cur := taskOf(t, e.view("lead"), tk.ID).Settings; cur == nil || cur.Basis != SettingsRequested || cur.Model != "big" || cur.Effort != "high" {
		t.Fatalf("current: %+v", cur)
	}
}
