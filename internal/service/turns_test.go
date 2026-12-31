package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// reportedTurn delegates a worker in a new worktree workspace and a
// reviewer that starts once the workspace is idle, and runs the worker's
// attempt to its report without the turn's end.
type reportedTurn struct {
	svc              *Service
	s                *task.Store
	worker, reviewer Task
	session          string
}

const turnWho = "pull:orc"

func newReportedTurn(t *testing.T) reportedTurn {
	t.Helper()
	svc, s := openRoster(t, pullFake{names: &sync.Map{}})
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	worker, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: turnWho, Key: "w1", Profile: "fake", Brief: "Fix the parser", Cwd: repo, Name: "parser"})
	if err != nil {
		t.Fatal(err)
	}
	reviewer, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: turnWho, Key: "r1", Profile: "fake", Brief: "Review", Cwd: repo,
		Workspace: worker.Workspace.ID, Name: "parser reviewer", Start: task.StartWorkspaceIdle})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, worker.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	s.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil || a.TaskID != worker.ID {
		t.Fatalf("attempt = %+v %v", a, err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}}); err != nil {
		t.Fatal(err)
	}
	return reportedTurn{svc: svc, s: s, worker: worker, reviewer: reviewer, session: c.SessionID}
}

// check asserts the worker's turn note in every service view, and the
// sentence the reviewer's workspace wait gives for the worker's turn.
func (r reportedTurn) check(t *testing.T, note, wait string) {
	t.Helper()
	ctx, svc, worker := context.Background(), r.svc, r.worker
	d, err := svc.Task(ctx, Agent, worker.ID, TaskQuery{Originator: turnWho})
	if err != nil || d.State != task.Completed || len(d.Attempts) != 1 || d.Attempts[0].Note != note || d.Turn != note {
		t.Fatalf("task = %+v %v", d, err)
	}
	page := branchesOf(t, svc, turnWho)
	if bt := taskIn(page, worker.ID); bt.Turn != note {
		t.Fatalf("branch task = %+v", bt)
	}
	if got := taskIn(page, r.reviewer.ID).Waiting; wait == "" && strings.Contains(got, worker.ID) || wait != "" && !strings.Contains(got, wait) {
		t.Fatalf("reviewer waits: %q", got)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{Closed: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, repo := range st.Repositories {
		for _, w := range repo.Workspaces {
			for _, ag := range w.Agents {
				for _, tk := range ag.Tasks {
					if tk.TaskID == worker.ID {
						found = true
						if tk.Turn != note {
							t.Fatalf("status task = %+v", tk)
						}
					}
				}
			}
		}
	}
	if !found {
		t.Fatalf("status lacks the task: %+v", st.Repositories)
	}
	var conv Conversation
	if _, _, err := svc.convStatus(ctx, &conv, worker.ContextID); err != nil || conv.Task == nil || conv.Task.Turn != note {
		t.Fatalf("conversation task = %+v %v", conv.Task, err)
	}
	w, err := svc.Watch(ctx, Agent, WatchRequest{Originator: turnWho, TaskID: worker.ID})
	if err != nil || w.Snapshot == nil || len(w.Snapshot.Tasks) != 1 || w.Snapshot.Tasks[0].Turn != note {
		t.Fatalf("watch = %+v %v", w.Snapshot, err)
	}
}

// closeAll closes the reviewer's context and then the worker's, and
// returns what the last close says of the cleanup.
func (r reportedTurn) closeAll(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	if _, err := r.svc.Cancel(ctx, Agent, r.reviewer.ID, CancelRequest{Originator: turnWho, Reason: "not needed", Close: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Accept(ctx, Agent, r.worker.ID, OriginatorRequest{Originator: turnWho}); err != nil {
		t.Fatal(err)
	}
	closed, err := r.svc.Close(ctx, Agent, r.worker.ContextID, OriginatorRequest{Originator: turnWho})
	if err != nil || closed.Workspace == nil || closed.Workspace.CleanupNow == nil {
		t.Fatalf("closed = %+v %v", closed.Workspace, err)
	}
	return closed.Workspace.CleanupNow.Detail
}

const notCreated = "nothing to remove: the worktree is not created yet"

func TestReportedTurnEndingIsNamed(t *testing.T) {
	t.Parallel()
	r := newReportedTurn(t)
	ctx := context.Background()
	r.check(t, task.TurnEnding, "Task "+r.worker.ID+" reported; the turn is ending.")
	if got, want := r.closeAll(t), "cleanup waits for the turn of task "+r.worker.ID+" to end (reported; the turn is ending); then: "+notCreated; got != want {
		t.Fatalf("cleanup = %q", got)
	}
	if err := r.s.Import(ctx, r.session, 2, 3, []task.Observation{{Kind: task.ObsTurnEnd, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	d, err := r.svc.Task(ctx, Agent, r.worker.ID, TaskQuery{Originator: turnWho})
	if err != nil || d.Turn != "" || d.Attempts[0].Note != "" || d.Attempts[0].Phase != task.PhaseEnded {
		t.Fatalf("after the turn end = %+v %v", d, err)
	}
	r.check(t, "", "")
	c, err := r.s.Context(ctx, r.worker.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if w := afterTurn(r.svc.cleanupNow(ctx, "", c.ID, c.Workspace, r.svc.newCleanupWait())); w == nil || w.Detail != notCreated {
		t.Fatalf("cleanup = %+v", w)
	}
}

// The reported turn has not ended when its context closes, and another
// context joins the ready worktree during the close's checks: that context
// keeps it, so the answer names no wait for the turn.
func TestCloseNamesNoTurnWhenAnotherContextJoined(t *testing.T) {
	t.Parallel()
	r := newReportedTurn(t)
	ctx := context.Background()
	if _, err := r.svc.Cancel(ctx, Agent, r.reviewer.ID, CancelRequest{Originator: turnWho, Reason: "not needed", Close: true}); err != nil {
		t.Fatal(err)
	}
	c, err := r.s.Context(ctx, r.worker.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := worktree.Ensure(ctx, plan(*c.Workspace))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.WorkspaceReady(ctx, c.ID, id.AdminDir, id.AdminInode, id.AdminMark, "", task.Setup{}); err != nil {
		t.Fatal(err)
	}
	// The close as it committed: alone, with the turn open.
	closed, err := r.s.CloseContext(ctx, turnWho, c.ID)
	if err != nil || closed.Workspace.TurnOf != r.worker.ID || len(closed.Workspace.Others) != 0 {
		t.Fatalf("closed = %+v %v", closed.Workspace, err)
	}
	if out := r.svc.closedContext(ctx, turnWho, closed, r.svc.newCleanupWait()); !strings.HasPrefix(out.Workspace.CleanupNow.Detail, "cleanup waits for the turn of task "+r.worker.ID+" to end") {
		t.Fatalf("alone = %+v", out.Workspace.CleanupNow)
	}
	joined, err := r.svc.Delegate(ctx, Agent, DelegateRequest{Originator: turnWho, Key: "r2", Profile: "fake", Brief: "Review again",
		Cwd: r.worker.Cwd, Workspace: closed.Workspace.ID})
	if err != nil {
		t.Fatal(err)
	}
	if out := r.svc.closedContext(ctx, turnWho, closed, r.svc.newCleanupWait()); !strings.HasPrefix(out.Workspace.CleanupNow.Detail, "kept while other open contexts use it: "+joined.ContextID) {
		t.Fatalf("joined = %+v", out.Workspace.CleanupNow)
	}
}

// A report followed by recovery to uncertain is not an ending turn:
// no view shows the note, the workspace wait names a turn
// that has not ended, and the cleanup waits for it without the note.
func TestReportThenUncertainShowsNoEndingNote(t *testing.T) {
	t.Parallel()
	r := newReportedTurn(t)
	if err := r.s.Import(context.Background(), r.session, 2, 3, []task.Observation{{Kind: task.ObsRecovery, Turn: 1, Verdict: task.PhaseUncertain}}); err != nil {
		t.Fatal(err)
	}
	r.check(t, "", "Task "+r.worker.ID+" has a turn that has not ended.")
	if got, want := r.closeAll(t), "cleanup waits for the turn of task "+r.worker.ID+" to end; then: "+notCreated; got != want {
		t.Fatalf("cleanup = %q", got)
	}
}

// A recovery to uncertain lands during the head read (a fake git holds it).
func TestTaskReadTurnCoherence(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	r := newReportedTurn(t)
	ctx := context.Background()
	if err := r.s.WorkspaceReady(ctx, r.worker.ContextID, "/work/.git/worktrees/parser", 2, "", "", task.Setup{}); err != nil {
		t.Fatal(err)
	}
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, gate := t.TempDir(), filepath.Join(t.TempDir(), "gate")
	script := "#!/bin/sh\ntouch '" + gate + ".in'\nwhile [ ! -f '" + gate + ".out' ]; do sleep 0.01; done\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	type read struct {
		d   TaskDetail
		err error
	}
	done := make(chan read, 1)
	go func() {
		d, err := r.svc.Task(ctx, Agent, r.worker.ID, TaskQuery{Originator: turnWho, Head: true})
		done <- read{d, err}
	}()
	for {
		if _, err := os.Stat(gate + ".in"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := r.s.Import(ctx, r.session, 2, 3, []task.Observation{{Kind: task.ObsRecovery, Turn: 1, Verdict: task.PhaseUncertain}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gate+".out", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || len(got.d.Attempts) != 1 || got.d.Attempts[0].Phase != task.PhaseUncertain || got.d.Attempts[0].Note != "" || got.d.Turn != "" {
		t.Fatalf("task = %+v %v", got.d, got.err)
	}
}
