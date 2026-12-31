package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	planview "github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/task"
)

// A human status wait changes for semantic plans, never duplicate observations.
// The pending approval, task state and all model-delivery inputs stay unchanged.
func TestPlanHumanViewsOnly(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "orig", "plan")
	approval := askApproval(t, store, tk)
	c, err := store.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	seq := int64(2)
	p := planview.Bound([]planview.Item{{Content: "Check storage", Status: "in_progress", Priority: "medium"}})
	initial, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.Notices(ctx, "orig", nil)
	if err != nil {
		t.Fatal(err)
	}
	importPlan := func() {
		t.Helper()
		if err := store.Import(ctx, c.SessionID, seq, seq+1, []task.Observation{{Seq: seq + 1, Kind: task.ObsNote, Turn: 1, Plan: &p, Line: "plan updated", At: task.Stamp(time.Now())}}); err != nil {
			t.Fatal(err)
		}
		seq++
	}
	changed := make(chan Status, 1)
	failed := make(chan error, 1)
	go func() {
		st, err := svc.Status(ctx, Owner, StatusRequest{Since: initial.Revision, Wait: 2})
		if err != nil {
			failed <- err
		} else {
			changed <- st
		}
	}()
	importPlan()
	var st Status
	select {
	case st = <-changed:
	case err := <-failed:
		t.Fatal(err)
	case <-time.After(4 * time.Second):
		t.Fatal("plan did not wake human status")
	}
	if st.Revision == initial.Revision {
		t.Fatal("plan did not change snapshot revision")
	}
	var summary *planview.Summary
	agents, _ := statusAgents(st)
	for _, a := range agents {
		for _, tk := range a.Tasks {
			if tk.TaskID != "" && tk.Plan != nil {
				summary = tk.Plan
			}
		}
	}
	if summary == nil || summary.Total != 1 || summary.Revision != 1 || len(summary.Statuses) != 1 {
		t.Fatal(summary)
	}
	importPlan()
	same, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || same.Revision != st.Revision {
		t.Fatal(same.Revision, st.Revision, err)
	}
	p.Entries[0].Content = "Check the updated storage path"
	importPlan()
	renamed, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || renamed.Revision == same.Revision {
		t.Fatal("label change did not move semantic revision", err)
	}
	for _, role := range []Role{Agent, Owner} {
		d, err := svc.Task(ctx, role, tk.ID, TaskQuery{Originator: "orig"})
		if err != nil || d.LatestPlan == nil || d.LatestPlan.Entries[0].Content != p.Entries[0].Content || d.State != task.InputRequired || role == Agent && d.ApprovalID != approval {
			t.Fatal(d, err)
		}
		snap := snapshot(d)
		b, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		var back TaskDetail
		if err := json.Unmarshal(b, &back); err != nil || back.LatestPlan == nil || back.LatestPlan.Total != 1 {
			t.Fatal(back, err)
		}
	}
	after, err := store.Notices(ctx, "orig", nil)
	if err != nil || len(after) != len(before) {
		t.Fatal(after, before, err)
	}
	// Another originator has exactly the existing task-data boundary.
	if _, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "other"}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
}

func TestPlanCurrentHint(t *testing.T) {
	t.Parallel()
	p := planview.Bound([]planview.Item{{Content: "done", Status: "completed"}, {Content: "Run make race", Status: "in_progress"}, {Content: "later", Status: "pending"}})
	s := p.Summary()
	if s.Current != "Run make race" || len(s.Statuses) != 3 || s.Completed != 1 {
		t.Fatal(s)
	}
	p.Entries[1].Status = "completed"
	if s := p.Summary(); s.Current != "" {
		t.Fatal("guessed a pending hint", s)
	}
}
