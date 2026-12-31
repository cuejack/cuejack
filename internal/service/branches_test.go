package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

// journal imports observations into each session's ledger in order, as the
// executor driver would from its host journal.
type journal struct {
	t     *testing.T
	s     *task.Store
	seq   map[string]int64
	turns map[string]int
}

func newJournal(t *testing.T, s *task.Store) *journal {
	return &journal{t: t, s: s, seq: map[string]int64{}, turns: map[string]int{}}
}

// report runs tk's next attempt to a report with the typed fields.
func (j *journal) report(tk Task, typed outputs.Typed) {
	j.t.Helper()
	ctx := context.Background()
	c, err := j.s.Context(ctx, tk.ContextID)
	if err != nil {
		j.t.Fatal(err)
	}
	j.s.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := j.s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil || a.TaskID != tk.ID {
		j.t.Fatalf("attempt = %+v %v", a, err)
	}
	j.turns[c.SessionID]++
	turn := j.turns[c.SessionID]
	obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: turn},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done", Outputs: typed}},
		{Kind: task.ObsTurnEnd, Turn: turn}}
	from := j.seq[c.SessionID]
	j.seq[c.SessionID] = from + int64(len(obs))
	if err := j.s.Import(ctx, c.SessionID, from, j.seq[c.SessionID], obs); err != nil {
		j.t.Fatal(err)
	}
}

func branchesOf(t *testing.T, svc *Service, who string) TaskPage {
	t.Helper()
	page, err := svc.Tasks(context.Background(), Agent, TasksQuery{Originator: who, View: ViewBranches})
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", ref).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// One worker and reviewer round on a workspace, and a report without
// typed fields.
func TestBranchesViewFollowsTypedReports(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	j := newJournal(t, s)
	repo := gitRepo(t)
	const who = "pull:orc"
	worker, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "w1", Profile: "fake", Brief: "Fix the parser", Cwd: repo, Name: "parser"})
	if err != nil {
		t.Fatal(err)
	}
	ws := worker.Workspace
	// The branch does not exist before the session creates the worktree:
	// its head is unknown, never a guess.
	b := branchesOf(t, svc, who).Branches
	if len(b) != 1 || b[0].WorkspaceID != ws.ID || b[0].Branch != ws.Branch || b[0].Head != "" || b[0].HeadUnknown == "" ||
		len(b[0].Tasks) != 1 || b[0].Tasks[0].WaitsFor != WaitsExecutor || b[0].Rounds != 0 {
		t.Fatalf("branches = %+v", b)
	}
	git(t, repo, "branch", ws.Branch)
	h1 := revParse(t, repo, ws.Branch)
	j.report(worker, outputs.Typed{Head: h1, Run: []string{"make check: pass"}})

	reviewer, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "r1", Profile: "fake", Brief: "Review", Cwd: repo,
		Workspace: ws.ID, Name: "parser reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	b = branchesOf(t, svc, who).Branches
	tasks := map[string]BranchTask{}
	for _, bt := range b[0].Tasks {
		tasks[bt.TaskID] = bt
	}
	if b[0].Head != h1 || b[0].HeadUnknown != "" || tasks[worker.ID].Role != WaitsWorker || tasks[worker.ID].WaitsFor != WaitsOrchestrator ||
		tasks[worker.ID].Head != h1 || tasks[reviewer.ID].Role != "" || tasks[reviewer.ID].WaitsFor != WaitsExecutor ||
		strings.Join(b[0].WaitsFor, ",") != "orchestrator,executor" {
		t.Fatalf("after the worker = %+v", b)
	}

	j.report(reviewer, outputs.Typed{Verdict: outputs.NOGO, Head: h1, Findings: []outputs.Finding{
		{ID: "F1", Severity: "P1", Location: "a.go:1", Scenario: "empty input"}, {ID: "F2", Severity: "P3", Location: "b.go:2", Scenario: "typo"}}})
	b = branchesOf(t, svc, who).Branches
	if b[0].Rounds != 1 || b[0].ApprovedHead != "" || strings.Join(b[0].OpenFindings, ",") != "F1,F2" {
		t.Fatalf("after NOGO = %+v", b)
	}

	// The rework runs in the worker's context, the re-review in the
	// reviewer's: each waits for its role.
	rework, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "w2", Brief: "Fix F1", ContextID: worker.ContextID})
	if err != nil {
		t.Fatal(err)
	}
	if bt := taskIn(branchesOf(t, svc, who), rework.ID); bt.WaitsFor != WaitsWorker {
		t.Fatalf("rework = %+v", bt)
	}
	h2 := commitOn(t, repo, ws.Branch)
	j.report(rework, outputs.Typed{Head: h2, Run: []string{"make check: pass again"}})
	// The rework accepted the worker's report: the view keeps the rework,
	// and the review state stays.
	if page := branchesOf(t, svc, who); taskIn(page, worker.ID).TaskID != "" ||
		taskIn(page, rework.ID).Head != h2 || strings.Join(page.Branches[0].OpenFindings, ",") != "F1,F2" {
		t.Fatalf("after the rework = %+v", page.Branches)
	}
	again, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "r2", Brief: "Review again", ContextID: reviewer.ContextID})
	if err != nil {
		t.Fatal(err)
	}
	if bt := taskIn(branchesOf(t, svc, who), again.ID); bt.WaitsFor != WaitsReviewer {
		t.Fatalf("re-review = %+v", bt)
	}
	j.report(again, outputs.Typed{Verdict: outputs.GO, Head: h2})
	b = branchesOf(t, svc, who).Branches
	if b[0].Head != h2 || b[0].Rounds != 2 || b[0].ApprovedHead != h2 || len(b[0].OpenFindings) != 0 {
		t.Fatalf("after GO = %+v", b)
	}

	// A report without typed fields is unknown: no round, no approval.
	plain, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "p", Profile: "fake", Brief: "Look", Cwd: repo,
		Workspace: ws.ID, Name: "looker"})
	if err != nil {
		t.Fatal(err)
	}
	j.report(plain, outputs.Typed{})
	b = branchesOf(t, svc, who).Branches
	if bt := taskIn(branchesOf(t, svc, who), plain.ID); b[0].Rounds != 2 || b[0].ApprovedHead != h2 || bt.Role != "" || bt.Verdict != "" {
		t.Fatalf("after a plain report = %+v", b)
	}
	// A later commit moves the head off the approved one; both are shown.
	h3 := commitOn(t, repo, ws.Branch)
	if b = branchesOf(t, svc, who).Branches; b[0].Head != h3 || b[0].ApprovedHead != h2 {
		t.Fatalf("after a new commit = %+v", b)
	}
	// Another originator sees none of it.
	if other := branchesOf(t, svc, "pull:other"); len(other.Branches) != 0 {
		t.Fatalf("other = %+v", other)
	}
	// Accepted, the branch has no open task: it stays in the view while
	// its contexts are open, with the ids that close them,
	// and leaves the view once they are closed.
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: who,
		TaskIDs: []string{again.ID, reviewer.ID, plain.ID, rework.ID, worker.ID}}); err != nil {
		t.Fatal(err)
	}
	if b = branchesOf(t, svc, who).Branches; len(b) != 1 || len(b[0].Tasks) != 0 || len(b[0].CloseTaskIDs) != 3 ||
		len(b[0].KeptContexts) != 0 || b[0].Head != h3 || b[0].Merged {
		t.Fatalf("after accept = %+v", b)
	}
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: who, TaskIDs: b[0].CloseTaskIDs, Close: true}); err != nil {
		t.Fatal(err)
	}
	if b = branchesOf(t, svc, who).Branches; len(b) != 0 {
		t.Fatalf("after close = %+v", b)
	}
	// The view takes no other argument.
	if _, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: who, View: ViewBranches, All: true}); CodeOf(err) != InvalidArgument {
		t.Fatalf("view with all: %v", err)
	}
	if _, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: who, View: "runs"}); CodeOf(err) != InvalidArgument {
		t.Fatalf("unknown view: %v", err)
	}
}

func TestBranchesViewApprovalWaits(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	id := askApproval(t, s, tk)
	if bt := taskIn(branchesOf(t, svc, "o"), tk.ID); bt.WaitsFor != WaitsOrchestrator || bt.ApprovalID != id {
		t.Fatalf("pending = %+v", bt)
	}
	if _, err := svc.Decide(ctx, Agent, id, DecideRequest{Originator: "o", Escalate: true, Reason: "not mine"}); err != nil {
		t.Fatal(err)
	}
	if bt := taskIn(branchesOf(t, svc, "o"), tk.ID); bt.WaitsFor != WaitsOwner || bt.ApprovalID != "" {
		t.Fatalf("escalated = %+v", bt)
	}
}

func TestBranchesViewIsBounded(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	// 101 tasks: past one 100-task page of the read and past the bytes
	// of about 69 branches.
	for i := range 101 {
		if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "o", Key: "k" + string(rune('a'+i%26)) + string(rune('a'+i/26)),
			Profile: "fake", Brief: strings.Repeat("long brief line ", 10), Cwd: t.TempDir(), Worktree: new(bool)}); err != nil {
			t.Fatal(err)
		}
	}
	page := branchesOf(t, svc, "o")
	raw, _ := json.Marshal(page.Branches)
	if page.Omitted == 0 || len(raw) > BranchesBytes || len(page.Branches)+page.Omitted != 101 || page.More {
		t.Fatalf("%d branches, %d omitted, %d bytes", len(page.Branches), page.Omitted, len(raw))
	}
}

func taskIn(page TaskPage, id string) BranchTask {
	for _, b := range page.Branches {
		for _, bt := range b.Tasks {
			if bt.TaskID == id {
				return bt
			}
		}
	}
	return BranchTask{}
}

// commitOn adds an empty commit on branch without checking it out.
func commitOn(t *testing.T, repo, branch string) string {
	t.Helper()
	tree := revParse(t, repo, branch+"^{tree}")
	out, err := exec.Command("git", "-C", repo, "-c", "user.name=f", "-c", "user.email=f@invalid", "commit-tree", tree, "-p", branch, "-m", "next").Output()
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.TrimSpace(string(out))
	git(t, repo, "update-ref", "refs/heads/"+branch, sha)
	return sha
}

func TestBranchesViewApprovesOnlyBranchCommits(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	j := newJournal(t, s)
	repo := gitRepo(t)
	const who = "pull:orc"
	worker, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "w", Profile: "fake", Brief: "Work", Cwd: repo, Name: "checked"})
	if err != nil {
		t.Fatal(err)
	}
	branch := worker.Workspace.Branch
	git(t, repo, "branch", branch)
	h1 := revParse(t, repo, branch)
	h2 := commitOn(t, repo, branch)
	out, err := exec.Command("git", "-C", repo, "-c", "user.name=f", "-c", "user.email=f@invalid", "commit-tree", h1+"^{tree}", "-p", h1, "-m", "side").Output()
	if err != nil {
		t.Fatal(err)
	}
	side := strings.TrimSpace(string(out))
	reviewer := ""
	gate := func(key, head string) Branch {
		t.Helper()
		in := DelegateRequest{Originator: who, Key: key, Brief: "Review", ContextID: reviewer}
		if reviewer == "" {
			in.Profile, in.Cwd, in.Workspace, in.Name = "fake", repo, worker.Workspace.ID, "reviewer"
		}
		tk, err := svc.Delegate(ctx, Agent, in)
		if err != nil {
			t.Fatal(err)
		}
		reviewer = tk.ContextID
		j.report(tk, outputs.Typed{Verdict: outputs.GO, Head: head})
		for _, b := range branchesOf(t, svc, who).Branches {
			if b.WorkspaceID == worker.Workspace.ID {
				return b
			}
		}
		t.Fatal("no branch")
		return Branch{}
	}
	const fake = "0123456789abcdef0123456789abcdef01234567"
	if b := gate("r1", fake); b.ApprovedHead != "" || b.GoHead != fake || b.GoNotCounted != "not a commit in the repository" {
		t.Fatalf("fabricated head = %+v", b)
	}
	if b := gate("r2", side); b.ApprovedHead != "" || b.GoHead != side || b.GoNotCounted != "not in the history of the branch head" {
		t.Fatalf("off-branch head = %+v", b)
	}
	if b := gate("r3", h1); b.Head != h2 || b.ApprovedHead != h1 || b.GoHead != "" || b.GoNotCounted != "" {
		t.Fatalf("earlier branch commit = %+v", b)
	}
	// An annotated tag of the branch head is not a commit.
	git(t, repo, "tag", "-a", "review-tag", "-m", "tag", h2)
	tag := revParse(t, repo, "refs/tags/review-tag")
	if b := gate("r4", tag); b.ApprovedHead != "" || b.GoHead != tag || b.GoNotCounted != "not a commit in the repository" {
		t.Fatalf("tag object = %+v", b)
	}
	// A directory workspace outside git has no branch.
	off := false
	loose, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:other", Key: "l", Profile: "fake", Brief: "Review", Name: "loose",
		Cwd: t.TempDir(), Worktree: &off})
	if err != nil {
		t.Fatal(err)
	}
	j.report(loose, outputs.Typed{Verdict: outputs.GO, Head: h2})
	if b := branchesOf(t, svc, "pull:other").Branches; len(b) != 1 || b[0].ApprovedHead != "" || b[0].GoHead != h2 ||
		b[0].GoNotCounted != "no branch to check it against" {
		t.Fatalf("no workspace = %+v", b)
	}
}

// Several reviewers on one workspace.
func TestBranchesViewSeveralReviewers(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	j := newJournal(t, s)
	repo := gitRepo(t)
	const who = "pull:orc"
	worker, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "w", Profile: "fake", Brief: "Work", Cwd: repo, Name: "multi"})
	if err != nil {
		t.Fatal(err)
	}
	git(t, repo, "branch", worker.Workspace.Branch)
	h1 := revParse(t, repo, worker.Workspace.Branch)
	h2 := commitOn(t, repo, worker.Workspace.Branch)
	review := func(key string, contextID string) Task {
		in := DelegateRequest{Originator: who, Key: key, Brief: "Review " + key}
		if contextID == "" {
			in.Profile, in.Cwd, in.Workspace, in.Name = "fake", repo, worker.Workspace.ID, "reviewer "+key
		} else {
			in.ContextID = contextID
		}
		tk, err := svc.Delegate(ctx, Agent, in)
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	nogo := func(ids ...string) outputs.Typed {
		o := outputs.Typed{Verdict: outputs.NOGO, Head: h1}
		for _, id := range ids {
			o.Findings = append(o.Findings, outputs.Finding{ID: id, Severity: "P2", Location: "a.go:1", Scenario: "s"})
		}
		return o
	}
	state := func() Branch {
		t.Helper()
		b := branchesOf(t, svc, who).Branches
		if len(b) != 1 {
			t.Fatalf("branches = %+v", b)
		}
		return b[0]
	}
	a := review("a", "")
	j.report(a, nogo("A1", "X"))
	b := review("b", "")
	j.report(b, outputs.Typed{Verdict: outputs.GO, Head: h1})
	if got := state(); got.Rounds != 2 || got.ApprovedHead != "" || strings.Join(got.OpenFindings, ",") != "A1,X" {
		t.Fatalf("A NOGO, B GO = %+v", got)
	}
	// A's re-review at a GO on another head than B's: no approved head.
	a2 := review("a2", a.ContextID)
	j.report(a2, outputs.Typed{Verdict: outputs.GO, Head: h2})
	if got := state(); got.ApprovedHead != "" || len(got.OpenFindings) != 0 {
		t.Fatalf("GO on two heads = %+v", got)
	}
	b2 := review("b2", b.ContextID)
	j.report(b2, outputs.Typed{Verdict: outputs.GO, Head: h2})
	if got := state(); got.ApprovedHead != h2 || got.Rounds != 4 {
		t.Fatalf("both GO on h2 = %+v", got)
	}
	// A later NOGO in one context withdraws the approval.
	b3 := review("b3", b.ContextID)
	j.report(b3, nogo("B1", "X"))
	if got := state(); got.ApprovedHead != "" || strings.Join(got.OpenFindings, ",") != "B1,X" {
		t.Fatalf("B NOGO after GO = %+v", got)
	}
	// A context the orchestrator closed no longer counts.
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: who, TaskIDs: []string{b.ID, b2.ID, b3.ID}, Close: true}); err != nil {
		t.Fatal(err)
	}
	if got := state(); got.ApprovedHead != h2 || len(got.OpenFindings) != 0 || got.Rounds != 5 {
		t.Fatalf("B closed = %+v", got)
	}
}

// More contexts of typed reports than one read takes.
func TestBranchesViewTruncatedHistory(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	j := newJournal(t, s)
	repo := gitRepo(t)
	const who = "pull:orc"
	first, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "first", Profile: "fake", Brief: "Work", Cwd: repo, Name: "long"})
	if err != nil {
		t.Fatal(err)
	}
	// The verdicts name the branch's real head, so only the truncation
	// keeps it from being approved.
	git(t, repo, "branch", first.Workspace.Branch)
	h := revParse(t, repo, first.Workspace.Branch)
	var done []string
	for i := range branchContexts + 1 {
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: fmt.Sprint("r", i), Profile: "fake", Brief: "Review",
			Cwd: repo, Workspace: first.Workspace.ID, Name: fmt.Sprint("reviewer ", i)})
		if err != nil {
			t.Fatal(err)
		}
		j.report(tk, outputs.Typed{Verdict: outputs.GO, Head: h})
		done = append(done, tk.ID)
	}
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: who, TaskIDs: done}); err != nil {
		t.Fatal(err)
	}
	b := branchesOf(t, svc, who).Branches
	if len(b) != 1 || len(b[0].Tasks) != 1 || b[0].Tasks[0].TaskID != first.ID || !b[0].HistoryTruncated || b[0].ApprovedHead != "" ||
		b[0].Rounds != branchContexts+1 {
		t.Fatalf("branches = %+v", b)
	}
}

// A branch's task gives its report's conclusion, not the lists of its
// checks. The newest tasks stay: by count, then by the bound in encoded
// bytes (a title full of '<' grows sixfold).
func TestBranchesViewBoundKeepsTheNewestTasks(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	j := newJournal(t, s)
	head := strings.Repeat("a", 40)
	typed := outputs.Typed{Verdict: outputs.NOGO, Head: head, Run: []string{"make check: FAIL"}, NotRun: []outputs.NotRun{{Check: "make race", Reason: "check failed"}}}
	rounds := []Task{delegate(t, svc, "o", "k")}
	for i := range branchTasks {
		next, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "o", Key: fmt.Sprint("n", i), Brief: "round", ContextID: rounds[0].ContextID})
		if err != nil {
			t.Fatal(err)
		}
		rounds = append(rounds, next)
	}
	for _, r := range rounds {
		j.report(r, typed)
	}
	page := branchesOf(t, svc, "o")
	last := taskIn(page, rounds[branchTasks].ID)
	raw, _ := json.Marshal(page.Branches)
	if len(page.Branches) != 1 || page.Branches[0].MoreTasks != 1 || len(page.Branches[0].Tasks) != branchTasks ||
		taskIn(page, rounds[0].ID).TaskID != "" || last.Verdict != outputs.NOGO || last.Head != head || strings.Contains(string(raw), "make ") {
		t.Fatalf("21 tasks = %s", raw)
	}
	b := Branch{WaitsFor: []string{}}
	for i := range branchTasks {
		b.Tasks = append(b.Tasks, BranchTask{TaskID: fmt.Sprint("t", i), Title: strings.Repeat("<", task.MaxTitle), Waiting: strings.Repeat("&", 200)})
	}
	b = fit(b)
	raw, _ = json.Marshal([]Branch{b})
	if len(raw) > BranchesBytes || b.MoreTasks == 0 || b.MoreTasks+len(b.Tasks) != branchTasks || b.Tasks[len(b.Tasks)-1].TaskID != fmt.Sprint("t", branchTasks-1) {
		t.Fatalf("%d bytes, %d more tasks", len(raw), b.MoreTasks)
	}
}

func TestTaskReadGivesTheBranchHead(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	const who = "pull:orc"
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "w1", Profile: "fake", Brief: "Fix the parser", Cwd: repo, Name: "parser"})
	if err != nil {
		t.Fatal(err)
	}
	read := func(role Role, q TaskQuery) *Workspace {
		d, err := svc.Task(ctx, role, tk.ID, q)
		if err != nil {
			t.Fatal(err)
		}
		return d.Workspace
	}
	if w := read(Agent, TaskQuery{Originator: who, Head: true}); w.State != task.WorkspacePending || w.Head != "" || w.HeadUnknown != "" {
		t.Fatalf("pending workspace = %+v", w)
	}
	git(t, repo, "branch", tk.Workspace.Branch)
	if err := s.WorkspaceReady(ctx, tk.ContextID, repo+"/.git/worktrees/parser", 2, "", "", task.Setup{}); err != nil {
		t.Fatal(err)
	}
	if w := read(Agent, TaskQuery{Originator: who, Head: true}); w.Head != revParse(t, repo, tk.Workspace.Branch) || w.HeadUnknown != "" || w.Branch != tk.Workspace.Branch {
		t.Fatalf("ready workspace = %+v", w)
	}
	h := commitOn(t, repo, tk.Workspace.Branch)
	// git on PATH now logs each run, then runs the real one.
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, runs := t.TempDir(), filepath.Join(t.TempDir(), "runs")
	wrapper := "#!/bin/sh\necho run >> '" + runs + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	count := func() int {
		raw, _ := os.ReadFile(runs)
		return strings.Count(string(raw), "run")
	}
	if w := read(Owner, TaskQuery{Activity: 20}); w.Head != "" || w.Branch != tk.Workspace.Branch || count() != 0 {
		t.Fatalf("a read without head = %+v, %d git runs", w, count())
	}
	if w := read(Agent, TaskQuery{Originator: who}); w.Head != "" || count() != 0 {
		t.Fatalf("an agent read without head = %+v, %d git runs", w, count())
	}
	if w := read(Agent, TaskQuery{Originator: who, Head: true}); w.Head != h || count() == 0 {
		t.Fatalf("after a commit = %+v, want head %s; %d git runs", w, h, count())
	}
}

func TestBranchesViewMarksMergedBranches(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	const who = "pull:orc"
	worker, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "w", Profile: "fake", Brief: "Work", Cwd: repo, Name: "merge-me"})
	if err != nil {
		t.Fatal(err)
	}
	branch := worker.Workspace.Branch
	git(t, repo, "branch", branch)
	state := func() Branch {
		t.Helper()
		b := branchesOf(t, svc, who).Branches
		if len(b) != 1 {
			t.Fatalf("branches = %+v", b)
		}
		return b[0]
	}
	if b := state(); b.Merged || b.MergedUnknown != "" {
		t.Fatalf("at its creation commit = %+v", b)
	}
	h := commitOn(t, repo, branch)
	if b := state(); b.Merged || b.MergedUnknown != "" {
		t.Fatalf("a commit only on the branch = %+v", b)
	}
	git(t, repo, "update-ref", "refs/heads/main", h)
	if b := state(); !b.Merged || b.MergedUnknown != "" {
		t.Fatalf("after the merge = %+v", b)
	}
	git(t, repo, "update-ref", "-d", "refs/heads/main")
	if b := state(); b.Merged || !strings.HasPrefix(b.MergedUnknown, "git could not check it: ") {
		t.Fatalf("base gone = %+v", b)
	}
}

// A review canceled while idle whose attempt later reports GO on the
// branch head.
func TestCanceledReviewLateGOIsNoRound(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	const who = "pull:orc"
	review, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "r", Profile: "fake", Brief: "Review", Cwd: repo, Name: "review"})
	if err != nil {
		t.Fatal(err)
	}
	git(t, repo, "branch", review.Workspace.Branch)
	head := revParse(t, repo, review.Workspace.Branch)
	c, err := s.Context(ctx, review.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "review" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 3, []task.Observation{
		{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, {Kind: task.ObsTurnEnd, Turn: 1}, {Kind: task.ObsIdle, AttemptID: a.ID},
	}); err != nil {
		t.Fatal(err)
	}
	if canceled, err := s.Cancel(ctx, task.CancelRequest{Originator: who, TaskID: review.ID, Reason: "stop"}); err != nil || canceled.State != task.Canceled {
		t.Fatal(canceled, err)
	}
	if err := s.Import(ctx, c.SessionID, 3, 4, []task.Observation{{Kind: task.ObsReport, AttemptID: a.ID,
		Report: &task.ObservedReport{Outcome: "succeeded", Summary: "late review", Late: true, Outputs: outputs.Typed{Verdict: outputs.GO, Head: head}}}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(ctx, review.ID); err != nil || got.State != task.Canceled || got.Result != nil {
		t.Fatal(got, err)
	}
	view := branchesOf(t, svc, who).Branches
	chain, err := s.StatusChains(ctx, []string{review.Workspace.ID})
	if err != nil || len(view) != 1 {
		t.Fatal(view, err)
	}
	row := chain.Tasks[review.Workspace.ID][0]
	if view[0].ApprovedHead != "" || view[0].Rounds != 0 || chain.Rounds[review.Workspace.ID] != 0 || row.Reported || row.Verdict != "" {
		t.Fatalf("approvedHead %q rounds %d, status rounds %d, row %+v", view[0].ApprovedHead, view[0].Rounds, chain.Rounds[review.Workspace.ID], row)
	}
}

// Entries go in whole, in order, within one accept's ids; the rest are
// kept with the overAcceptBound reason and its next step.
func TestClosableWithinOneAccept(t *testing.T) {
	t.Parallel()
	ids := func(p string, n int) []string {
		var out []string
		for i := range n {
			out = append(out, fmt.Sprintf("%s%d", p, i))
		}
		return out
	}
	entry := func(id string, n int) Branch {
		return Branch{WorkspaceID: id, Name: id, Tasks: []BranchTask{}, CloseTaskIDs: ids(id, n), closeCase: CloseMerged}
	}
	busy := entry("busy", 1)
	busy.Tasks, busy.closeCase = []BranchTask{{TaskID: "t"}}, ""
	kept := entry("held", 1)
	kept.closeCase = ""
	kept.KeptContexts = []KeptContext{{ContextID: "c", Reason: KeptOtherHolder}}
	unknown := entry("unknown", 1)
	unknown.closeCase, unknown.CloseCheck = "", &CloseCheck{Reason: KeptGitError}
	c := closableOf([]Branch{busy, kept, unknown, entry("a", 60), entry("b", 50), entry("c", 40)})
	if c == nil || len(c.CloseTaskIDs) != 100 || len(c.Workspaces) != 2 || c.Workspaces[0].WorkspaceID != "a" || c.Workspaces[1].WorkspaceID != "c" ||
		len(c.Kept) != 1 || c.Kept[0].WorkspaceID != "b" || c.Kept[0].Reason != KeptOverBound || c.Kept[0].Next != nextAfterThis || c.Kept[0].CloseTaskIDs != nil {
		t.Fatalf("closable = %+v", c)
	}
	if c := closableOf([]Branch{busy, kept, unknown}); c != nil {
		t.Fatalf("none = %+v", c)
	}
}
