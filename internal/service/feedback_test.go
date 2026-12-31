package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

func TestToolFeedbackList(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	j := newJournal(t, s)
	setProviders(svc, map[string]host.Provider{"claude": {Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh"}})
	// A profile names no provider; the provider's harness version comes
	// from its catalog.
	delegate := func(key, provider string) Task {
		d := DelegateRequest{Originator: "me", Key: key, Profile: "fake", Brief: key, Cwd: t.TempDir(), Worktree: new(bool)}
		if provider != "" {
			d.Profile, d.Provider = "", provider
		}
		tk, err := svc.Delegate(ctx, Agent, d)
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	first, plain, second := delegate("first", ""), delegate("plain", ""), delegate("second", "claude")
	j.report(first, outputs.Typed{ToolFeedback: []outputs.ToolFeedback{{Tool: "make race", Problem: "no progress", Suggestion: "print the package"}}})
	j.report(plain, outputs.Typed{Run: []string{"make check: pass"}})
	// The session journals its settings before the turn; the list reads
	// them from the ledger, never from the report.
	c, err := s.Context(ctx, second.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCatalog(ctx, c.Provider, "fp1", []byte(`{"harness":"fake 1.0","models":[],"modes":[]}`)); err != nil {
		t.Fatal(err)
	}
	effective := map[string]string{"model": "big", "thought_level": "high", "speed": "fast", "mode": "agent"}
	if err := s.Import(ctx, c.SessionID, 0, 2, []task.Observation{
		{Kind: task.ObsCapabilities, Capabilities: []byte(`{"protocolVersion":1,"agentInfo":{"name":"fake-acp","version":"0.9.0"}}`)},
		{Kind: task.ObsConfig, Settings: &task.ObservedSettings{Effective: effective}}}); err != nil {
		t.Fatal(err)
	}
	j.seq[c.SessionID] = 2
	j.report(second, outputs.Typed{ToolFeedback: []outputs.ToolFeedback{{Tool: "git", Problem: "a", Suggestion: "b"}, {Tool: "task_done", Problem: "c", Suggestion: "d"}}})

	// The adapter and the harness are upgraded after the report.
	if err := s.SaveCatalog(ctx, c.Provider, "fp2", []byte(`{"harness":"fake 2.0","models":[],"modes":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, j.seq[c.SessionID], j.seq[c.SessionID]+1, []task.Observation{
		{Kind: task.ObsCapabilities, Capabilities: []byte(`{"protocolVersion":1,"agentInfo":{"name":"fake-acp","version":"1.0.0"}}`)}}); err != nil {
		t.Fatal(err)
	}
	j.seq[c.SessionID]++

	var e *Error
	if _, err := svc.ToolFeedback(ctx, Agent, ""); !errors.As(err, &e) || e.Code != PermissionDenied {
		t.Fatalf("agent read = %v", err)
	}
	if _, err := svc.ToolFeedback(ctx, Owner, "yesterday"); !errors.As(err, &e) || e.Code != InvalidArgument {
		t.Fatalf("bad since = %v", err)
	}
	list, err := svc.ToolFeedback(ctx, Owner, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Reports) != 2 || list.More {
		t.Fatalf("list = %+v", list)
	}
	r0, r1 := list.Reports[0], list.Reports[1]
	if r0.TaskID != second.ID || len(r0.ToolFeedback) != 2 || r0.ToolFeedback[1].Tool != "task_done" || r0.Provider != "claude" || r1.Profile != "fake" || r0.RecordedAt == "" ||
		r0.Model != "big" || r0.Effort != "high" || r0.Speed != "fast" || r1.Model != "" ||
		r0.AdapterVersion != "fake-acp@0.9.0" || r0.HarnessVersion != "fake 1.0" || r1.AdapterVersion != "" || r1.HarnessVersion != "" ||
		r1.TaskID != first.ID || r1.ToolFeedback[0].Suggestion != "print the package" {
		t.Fatalf("reports = %+v", list.Reports)
	}
	// The originator reads the tool feedback of its own task's report, as
	// the rest of the report; another originator cannot read the task.
	if tk, err := svc.Task(ctx, Agent, first.ID, TaskQuery{Originator: "me"}); err != nil || tk.Report == nil || len(tk.Report.ToolFeedback) != 1 ||
		tk.Report.ToolFeedback[0].Tool != "make race" {
		t.Fatalf("originator task = %+v %v", tk, err)
	}
	if tk, err := svc.Task(ctx, Agent, first.ID, TaskQuery{Originator: "other"}); !errors.As(err, &e) || e.Code != NotFound || tk.Report != nil {
		t.Fatalf("other originator = %+v %v", tk, err)
	}
	if list, err := svc.ToolFeedback(ctx, Owner, time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)); err != nil || len(list.Reports) != 0 {
		t.Fatalf("since tomorrow = %+v %v", list, err)
	}
}
