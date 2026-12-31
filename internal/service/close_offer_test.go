package service

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// A report lands after the branches read.
func TestCloseOfferAcceptsOnlyReportsItShowed(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	other := shareWorkspace(t, svc, "me", "other", worker)
	run(worker)
	read := branchesOf(t, svc, "me").Branches
	if len(read) != 1 || !slices.Equal(read[0].CloseTaskIDs, []string{worker.ID}) ||
		!keptAs(read[0].KeptContexts, other.ContextID, KeptOpenTask) {
		t.Fatalf("view = %+v", read)
	}
	run(other) // lands after the read
	out, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: read[0].CloseTaskIDs, Close: true})
	if err != nil || len(out.Contexts) != 1 || !out.Contexts[0].Context.Closed {
		t.Fatalf("accept = %+v %v", out, err)
	}
	if c, _ := s.Context(ctx, other.ContextID); c.Closed || accepted(t, s, other.ID) {
		t.Fatalf("other closed=%v accepted=%v", c.Closed, accepted(t, s, other.ID))
	}
	// The next read offers it; that accept closes the workspace.
	next := branchesOf(t, svc, "me").Branches
	if len(next) != 1 || !slices.Equal(next[0].CloseTaskIDs, []string{other.ID}) || len(next[0].KeptContexts) != 0 {
		t.Fatalf("next view = %+v", next)
	}
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: next[0].CloseTaskIDs, Close: true}); err != nil {
		t.Fatal(err)
	}
	if left := branchesOf(t, svc, "me").Branches; len(left) != 0 {
		t.Fatalf("after close = %+v", left)
	}
}

// An escalated question of a task whose report was accepted.
func TestCloseOfferKeepsAnOwnerQuestion(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	worker := worktreeTask(t, svc, s)
	c, err := s.Context(ctx, worker.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_owner_question"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "fixture" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	obs := []task.Observation{
		{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?", OutsideTurn: true}},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"},
	}
	if err := s.Import(ctx, c.SessionID, 0, 4, obs); err != nil {
		t.Fatal(err)
	}
	qs, _, err := s.Questions(ctx, "me", 0, false)
	if err != nil || len(qs) != 1 {
		t.Fatal(qs, err)
	}
	q, err := s.AnswerQuestion(ctx, task.Answer{Originator: "me", ID: qs[0].ID, Escalate: true, Reason: "owner decides"})
	if err != nil || !q.Escalated {
		t.Fatal(q, err)
	}
	if _, err := svc.Accept(ctx, Agent, worker.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	view := branchesOf(t, svc, "me").Branches
	if len(view) != 1 || len(view[0].Tasks) != 0 || len(view[0].CloseTaskIDs) != 0 ||
		!keptAs(view[0].KeptContexts, worker.ContextID, KeptOpenTask) {
		t.Fatalf("view = %+v", view)
	}
	out, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{worker.ID}, Close: true})
	if err != nil || len(out.Contexts) != 1 || out.Contexts[0].Context.Closed || !slices.Equal(out.Contexts[0].OpenTaskIDs, []string{worker.ID}) {
		t.Fatalf("accept = %+v %v", out, err)
	}
	if _, err := s.AnswerQuestion(ctx, task.Answer{Owner: true, ID: q.ID, Action: "decline", Reason: "owner decision"}); errors.Is(err, task.ErrSessionClosed) || err != nil {
		t.Fatalf("owner answer: %v", err)
	}
}

// A context with a task another session claimed.
func TestCloseOfferKeepsAPartialClaim(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	sibling, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", ContextID: worker.ContextID, Brief: "sibling"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []Task{worker, sibling} {
		run(tk)
		if _, err := svc.Accept(ctx, Agent, tk.ID, OriginatorRequest{Originator: "me"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "fork", TaskIDs: []string{sibling.ID}}); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"fork", "me"} {
		for _, b := range branchesOf(t, svc, who).Branches {
			if b.WorkspaceID == worker.Workspace.ID && (len(b.CloseTaskIDs) != 0 ||
				!keptAs(b.KeptContexts, worker.ContextID, KeptOtherHolder)) {
				t.Fatalf("%s view = %+v", who, b)
			}
		}
	}
}

// A workspace whose open task lies past the open-task read.
func TestCloseOfferPastTheOpenTaskCut(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	worker := worktreeTask(t, svc, s)
	reporter(t, s)(worker)
	if _, err := svc.Accept(ctx, Agent, worker.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	filler := delegate(t, svc, "me", "filler")
	for i := 1; i < branchPages*100; i++ {
		if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", ContextID: filler.ContextID, Key: "cut-" + strconv.Itoa(i), Brief: "filler"}); err != nil {
			t.Fatal(i, err)
		}
	}
	stillOpen := shareWorkspace(t, svc, "me", "still-open", worker)
	page := branchesOf(t, svc, "me")
	if !page.More {
		t.Fatal("the read did not stop at its limit")
	}
	for _, b := range page.Branches {
		if b.WorkspaceID == worker.Workspace.ID {
			t.Fatalf("listed although task %s is open past the cut: %+v", stillOpen.ID, b)
		}
	}
}

// keptAs reports whether kept is the one context id kept for reason.
func keptAs(kept []KeptContext, id, reason string) bool {
	return len(kept) == 1 && kept[0].ContextID == id && kept[0].Reason == reason
}

// A context whose report is not a row of the entry (21 reports, 20
// rows).
func TestCloseOfferNeedsEveryReportShown(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	all := []Task{worker}
	for i := range 20 {
		all = append(all, shareWorkspace(t, svc, "me", "r"+strconv.Itoa(i), worker))
	}
	for _, tk := range all {
		run(tk)
	}
	b := branchesOf(t, svc, "me").Branches
	if len(b) != 1 || len(b[0].Tasks) != 20 || b[0].MoreTasks != 1 || len(b[0].CloseTaskIDs) != 20 || slices.Contains(b[0].CloseTaskIDs, worker.ID) {
		t.Fatalf("view = %+v", b)
	}
	if k := b[0].KeptContexts; len(k) != 1 || k[0].ContextID != worker.ContextID || k[0].Reason != KeptReportsNotShown ||
		!slices.Equal(k[0].TaskIDs, []string{worker.ID}) || k[0].Next != nextNotShown {
		t.Fatalf("kept = %+v", k)
	}
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: b[0].CloseTaskIDs, Close: true}); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Context(ctx, worker.ContextID); c.Closed || accepted(t, s, worker.ID) {
		t.Fatalf("the context not shown closed=%v accepted=%v", c.Closed, accepted(t, s, worker.ID))
	}
	if _, err := svc.Accept(ctx, Agent, worker.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	if b = branchesOf(t, svc, "me").Branches; len(b) != 1 || !slices.Equal(b[0].CloseTaskIDs, []string{worker.ID}) || len(b[0].KeptContexts) != 0 {
		t.Fatalf("next view = %+v", b)
	}
}

// A report lands after the rows are read and before the contexts are.
func TestCloseOfferLateReportBetweenReads(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	other := shareWorkspace(t, svc, "me", "other", worker)
	run(worker)
	once := false
	svc.afterRows = func() {
		if !once {
			once = true
			run(other)
		}
	}
	b := branchesOf(t, svc, "me").Branches
	if len(b) != 1 || !slices.Equal(b[0].CloseTaskIDs, []string{worker.ID}) {
		t.Fatalf("view = %+v", b)
	}
	if k := b[0].KeptContexts; len(k) != 1 || k[0].ContextID != other.ContextID || k[0].Reason != KeptReportsNotShown ||
		!slices.Equal(k[0].TaskIDs, []string{other.ID}) {
		t.Fatalf("kept = %+v", k)
	}
	if bt := taskIn(TaskPage{Branches: b}, other.ID); bt.State != task.Submitted {
		t.Fatalf("row = %+v", bt)
	}
}

// A context that needs 101 reports accepted.
func TestCloseOfferWholeSetOrNone(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	queued := []Task{worker}
	for i := 1; i <= 100; i++ {
		tk, err := svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: "me", ContextID: worker.ContextID,
			Key: "q" + strconv.Itoa(i), Brief: "queued"})
		if err != nil {
			t.Fatal(err)
		}
		queued = append(queued, tk)
	}
	for _, tk := range queued {
		run(tk)
	}
	b := branchesOf(t, svc, "me").Branches
	if len(b) != 1 || len(b[0].CloseTaskIDs) != 0 {
		t.Fatalf("view offered %d ids: %+v", len(b[0].CloseTaskIDs), b)
	}
	if k := b[0].KeptContexts; len(k) != 1 || k[0].Reason != KeptReportsNotShown || len(k[0].TaskIDs) != keptTaskIDs ||
		k[0].TaskIDs[0] != worker.ID || k[0].MoreTaskIDs != 101-20-keptTaskIDs {
		t.Fatalf("kept = %+v", k)
	}
}
