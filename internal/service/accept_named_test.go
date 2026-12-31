package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// worktreeTask delegates a task for "me" into a new worktree and creates
// it, as the executor does at its first session: its branch is at the
// base, so the workspace reads as merged until a commit is made in it.
func worktreeTask(t *testing.T, svc *Service, s *task.Store) Task {
	t.Helper()
	ctx := context.Background()
	svc.SetWorktreeRoot(t.TempDir())
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "worker", Profile: "fake", Brief: "worker", Cwd: gitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil || c.Workspace == nil {
		t.Fatal(c, err)
	}
	id, _, err := worktree.Ensure(ctx, plan(*c.Workspace))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WorkspaceReady(ctx, tk.ContextID, id.AdminDir, id.AdminInode, id.AdminMark, "", task.Setup{}); err != nil {
		t.Fatal(err)
	}
	return tk
}

// shareWorkspace delegates a task for who in tk's workspace, in a new
// context, as a reviewer is delegated beside a worker.
func shareWorkspace(t *testing.T, svc *Service, who, key string, tk Task) Task {
	t.Helper()
	out, err := svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: who, Key: key, Profile: "fake", Brief: key,
		Cwd: tk.Cwd, Workspace: tk.Workspace.ID})
	if err != nil || out.ContextID == tk.ContextID {
		t.Fatal(out, err)
	}
	return out
}

func accepted(t *testing.T, s *task.Store, id string) bool {
	t.Helper()
	tk, err := s.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return tk.Result != nil && tk.Result.AcceptedAt != ""
}

// Accept with close accepts and closes only what the call names, also
// when the workspace reads as merged and its worktree now holds unmerged
// work on another branch.
func TestAcceptCloseClosesOnlyNamedContexts(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	reviewer := shareWorkspace(t, svc, "me", "reviewer", worker)
	run(worker)
	run(reviewer)
	p := worker.Workspace.Path
	git(t, p, "checkout", "-q", "-b", "unmerged-current")
	if err := os.WriteFile(filepath.Join(p, "new"), []byte("work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, p, "add", "new")
	git(t, p, "commit", "-q", "-m", "unmerged work")

	out, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{reviewer.ID}, Close: true})
	if err != nil || len(out.Contexts) != 1 || out.Contexts[0].Context.ID != reviewer.ContextID || !out.Contexts[0].Context.Closed {
		t.Fatalf("accept = %+v %v", out, err)
	}
	if c, _ := s.Context(ctx, worker.ContextID); c.Closed || accepted(t, s, worker.ID) {
		t.Fatalf("the worker's context closed=%v, report accepted=%v", c.Closed, accepted(t, s, worker.ID))
	}
}

// A repeat of accept with close, after a task of another context of the
// workspace finished, accepts and closes nothing the call did not name.
func TestAcceptCloseRepeatTouchesNoOtherContext(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	other := shareWorkspace(t, svc, "me", "other", worker)
	run(worker)
	call := AcceptRequest{Originator: "me", TaskIDs: []string{worker.ID}, Close: true}
	if _, err := svc.AcceptTasks(ctx, Agent, call); err != nil {
		t.Fatal(err)
	}
	run(other)
	again, err := svc.AcceptTasks(ctx, Agent, call)
	if err != nil || len(again.Contexts) != 1 || again.Tasks[0].Outcome != AlreadyAccepted {
		t.Fatalf("repeat = %+v %v", again, err)
	}
	if c, _ := s.Context(ctx, other.ContextID); c.Closed || accepted(t, s, other.ID) {
		t.Fatalf("the other context closed=%v, report accepted=%v", c.Closed, accepted(t, s, other.ID))
	}
}

// One accept with close of a worker and its reviewer gives their
// workspace once, in the last line, as it is after the call; the worker's
// line names no step still owed.
func TestAcceptCloseGivesASharedWorkspaceOnce(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	reviewer := shareWorkspace(t, svc, "me", "reviewer", worker)
	run(worker)
	run(reviewer)
	out, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{reviewer.ID, worker.ID}, Close: true})
	if err != nil || len(out.Contexts) != 2 {
		t.Fatalf("accept = %+v %v", out, err)
	}
	if c := out.Contexts[0]; !c.Context.Closed || c.Context.Workspace != nil || c.WorkspaceWith != worker.ContextID {
		t.Fatalf("reviewer line = %+v", c)
	}
	w := out.Contexts[1].Context.Workspace
	if !out.Contexts[1].Context.Closed || w == nil || w.ID != worker.Workspace.ID || len(w.Others) != 0 || w.CleanupNow == nil ||
		strings.Contains(w.CleanupNow.Detail, "kept while") {
		t.Fatalf("worker line = %+v workspace %+v", out.Contexts[1], w)
	}
}

// One call waits for running cleanups within one bound: once the first used
// it up, the next does not wait. The request's end ends a wait too.
func TestCleanupWaitIsSharedAndBounded(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := worktreeTask(t, svc, s)
	// Its session never started, so the close ends it at once.
	if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "me", Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	before, err := s.CloseContext(ctx, "me", tk.ContextID)
	if err != nil || before.Workspace.State != task.WorkspaceReady {
		t.Fatalf("close = %+v %v", before.Workspace, err)
	}
	if w, _, err := s.WorkspaceCleaning(ctx, before.Workspace.ID); err != nil || w == nil {
		t.Fatalf("claim = %+v %v", w, err)
	}
	left := 120 * time.Millisecond
	if out, _ := svc.cleanupNow(ctx, "me", tk.ContextID, before.Workspace, &left); out != nil || left > 0 {
		t.Fatalf("first = %+v, %v left", out, left)
	}
	used := left
	if out, _ := svc.cleanupNow(ctx, "me", tk.ContextID, before.Workspace, &left); out != nil || left != used {
		t.Fatalf("second = %+v, waited %v", out, used-left)
	}
	left = time.Hour
	ended, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if out, _ := svc.cleanupNow(ended, "me", tk.ContextID, before.Workspace, &left); out != nil || ended.Err() == nil {
		t.Fatalf("canceled = %+v %v", out, ended.Err())
	}
}

// The branch that a finished cleanup kept is in a repeated accept with close
// too, from its record.
func TestRepeatedAcceptNamesTheKeptBranch(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := worktreeTask(t, svc, s)
	reporter(t, s)(tk)
	in := AcceptRequest{Originator: "me", TaskIDs: []string{tk.ID}, Close: true}
	if _, err := svc.AcceptTasks(ctx, Agent, in); err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkClosed(ctx, c.SessionID); err != nil {
		t.Fatal(err)
	}
	if w, _, err := s.WorkspaceCleaning(ctx, c.Workspace.ID); err != nil || w == nil {
		t.Fatalf("claim = %+v %v", w, err)
	}
	if err := s.WorkspaceCleaned(ctx, c.Workspace.ID, task.WorkspaceRemoved, "removed", task.KeptBranch{Tip: strings.Repeat("a", 40), Repository: "/r/.git", RepositoryInode: 2}); err != nil {
		t.Fatal(err)
	}
	out, err := svc.AcceptTasks(ctx, Agent, in)
	if err != nil || len(out.Contexts) != 1 || out.Contexts[0].Context.Workspace == nil {
		t.Fatalf("repeat = %+v %v", out, err)
	}
	if n := out.Contexts[0].Context.Workspace.CleanupNow; n == nil || !n.Removed || !strings.HasPrefix(n.BranchKept, "kept at aaaaaaaaaaaa ") {
		t.Fatalf("cleanup = %+v", n)
	}
}

func TestKeptWorkspaceNamesEveryReportToAccept(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	worker := worktreeTask(t, svc, s)
	r1 := shareWorkspace(t, svc, "me", "r1", worker)
	r2 := shareWorkspace(t, svc, "me", "r2", worker)
	// A third context whose task has not ended: labeled open, never
	// offered a close (one line said a task was open and its context
	// done).
	running := shareWorkspace(t, svc, "me", "running", worker)
	run(worker)
	run(r1)
	run(r2)
	out, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{worker.ID}, Close: true})
	if err != nil || len(out.Contexts) != 1 || out.Contexts[0].Context.Workspace == nil {
		t.Fatalf("accept = %+v %v", out, err)
	}
	n := out.Contexts[0].Context.Workspace.CleanupNow
	want := "kept while other open contexts use it: " + r1.ContextID + " (" + r1.ID + " report not accepted), " +
		r2.ContextID + " (" + r2.ID + " report not accepted), " + running.ContextID + " (" + running.ID + " open). " +
		"All tasks of " + r1.ContextID + ", " + r2.ContextID + " ended. To close them: accept with close taskIds [" + r1.ID + ", " + r2.ID + "]"
	if n == nil || n.Detail != want {
		t.Fatalf("detail = %+v, want %q", n, want)
	}
	next, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{r1.ID, r2.ID}, Close: true})
	if err != nil || len(next.Contexts) != 2 || !next.Contexts[0].Context.Closed || !next.Contexts[1].Context.Closed {
		t.Fatalf("next = %+v %v", next, err)
	}
	// The workspace is in the last close's line only, which names only
	// the context that stays open.
	if c := next.Contexts[0]; c.Context.Workspace != nil || c.WorkspaceWith != r2.ContextID {
		t.Fatalf("first line = %+v", c)
	}
	if n, want := next.Contexts[1].Context.Workspace.CleanupNow, "kept while other open contexts use it: "+running.ContextID+" ("+running.ID+" open)"; n == nil || n.Detail != want {
		t.Fatalf("detail = %+v, want %q", n, want)
	}
	if it, err := s.WorkspaceItem(ctx, worker.Workspace.ID); err != nil || len(it.Others) != 1 || it.Others[0] != running.ContextID {
		t.Fatalf("workspace = %+v %v", it, err)
	}
	// Once its report is accepted, the context is offered by its newest
	// task, labeled done.
	run(running)
	if _, err := svc.Accept(ctx, Agent, running.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	if got, want := svc.usedBy(ctx, "me", []string{running.ContextID}), "kept while other open contexts use it: "+running.ContextID+
		" ("+running.ID+" done). All tasks of "+running.ContextID+" ended. To close it: accept with close taskIds ["+running.ID+"]"; got != want {
		t.Fatalf("detail = %q, want %q", got, want)
	}
}
