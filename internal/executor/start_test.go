package executor_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// waitIdle delegates into workspace (a name) or, with ctx, continues that
// task's context, starting once the workspace is idle.
func waitIdle(workspace string, ctx *service.Task) func(*service.DelegateRequest) {
	return func(r *service.DelegateRequest) {
		r.Start = task.StartWorkspaceIdle
		if ctx != nil {
			inContext(*ctx)(r)
			return
		}
		r.Workspace = workspace
	}
}

// held checks that a task stays submitted, without an attempt, for several
// driver passes, and returns why it waits.
func (e *env) held(tk service.Task) string {
	e.t.Helper()
	time.Sleep(400 * time.Millisecond)
	d := e.task(tk.ID)
	if d.State != task.Submitted || len(d.Attempts) != 0 || d.Waiting == "" {
		e.t.Fatalf("task %s was not held: %s %+v waiting %q", tk.ID, d.State, d.Attempts, d.Waiting)
	}
	return d.Waiting
}

func running(d service.TaskDetail) bool {
	return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
}

func (e *env) cancel(tk service.Task) {
	e.t.Helper()
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "test"}); err != nil {
		e.t.Fatal(err)
	}
}

func TestWorkspaceIdleStartsInOrder(t *testing.T) {
	e := newEnv(t)
	worker := e.delegate("work\nfake:slow", func(r *service.DelegateRequest) { r.Name = "feature" })
	e.wait(worker, "running", running)
	free := e.delegate("fake:report free", func(r *service.DelegateRequest) { r.Workspace = "feature" })
	e.wait(free, "completed while the worker runs", state(task.Completed))

	a := e.delegate("a\nfake:slow", waitIdle("feature", nil))
	b := e.delegate("fake:report b", waitIdle("feature", nil))
	c := e.delegate("fake:report c", waitIdle("", &free))
	if a.Start != task.StartWorkspaceIdle || !strings.Contains(a.Waiting, "workspace feature") || !strings.Contains(a.Waiting, worker.ID) {
		t.Fatalf("a = %+v", a)
	}
	if w := e.held(b); !strings.Contains(w, a.ID) {
		t.Fatalf("b waits: %s", w)
	}
	if w := e.held(c); !strings.Contains(w, a.ID) {
		t.Fatalf("c waits: %s", w)
	}
	// The status snapshot shows why.
	st, err := e.svc.Status(e.ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, ag := range w.Agents {
				for _, x := range ag.Tasks {
					shown = shown || (x.TaskID == b.ID && strings.Contains(x.Waiting, a.ID))
				}
			}
		}
	}
	if !shown {
		t.Fatalf("status = %+v", st)
	}

	e.cancel(worker)
	e.wait(a, "a runs", running)
	if w := e.held(b); !strings.Contains(w, "Task "+a.ID+" has a turn") {
		t.Fatalf("b waits: %s", w)
	}
	if w := e.held(c); !strings.Contains(w, b.ID) {
		t.Fatalf("c waits: %s", w)
	}
	e.cancel(a)
	e.wait(b, "b completed", state(task.Completed))
	dc := e.wait(c, "c completed", state(task.Completed))
	// c's turn started only after b's turn ended.
	if db := e.task(b.ID); db.Attempts[0].EndedAt == "" || !before(t, db.Attempts[0].EndedAt, dc.Attempts[0].CreatedAt) {
		t.Fatalf("c started at %s, before b ended at %s", dc.Attempts[0].CreatedAt, db.Attempts[0].EndedAt)
	}
}

func before(t *testing.T, a, b string) bool {
	t.Helper()
	x, err := time.Parse(time.RFC3339Nano, a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := time.Parse(time.RFC3339Nano, b)
	if err != nil {
		t.Fatal(err)
	}
	return !y.Before(x)
}

// A waiting task can be canceled at once, and the wait is the ledger's: it
// holds across a daemon restart, and the task starts once the workspace is
// idle, without re-executing anything.
func TestWorkspaceIdleCancelAndRestart(t *testing.T) {
	e := newEnv(t)
	worker := e.delegate("work\nfake:slow", func(r *service.DelegateRequest) { r.Name = "feature" })
	e.wait(worker, "running", running)
	first := e.delegate("fake:report first", waitIdle("feature", nil))
	second := e.delegate("fake:report second", waitIdle("feature", nil))
	if w := e.held(second); !strings.Contains(w, first.ID) {
		t.Fatalf("second waits: %s", w)
	}
	e.cancel(first)
	if d := e.task(first.ID); d.State != task.Canceled || len(d.Attempts) != 0 {
		t.Fatalf("canceled while waiting = %+v", d)
	}
	if w := e.held(second); !strings.Contains(w, worker.ID) {
		t.Fatalf("second waits: %s", w)
	}

	e.shutdown()
	e.daemon()
	if w := e.held(second); !strings.Contains(w, worker.ID) {
		t.Fatalf("after a restart second waits: %s", w)
	}
	e.cancel(worker)
	d := e.wait(second, "second completed", state(task.Completed))
	if len(d.Attempts) != 1 || d.Waiting != "" {
		t.Fatalf("second = %+v", d)
	}
	if d := e.task(worker.ID); d.State != task.Canceled || len(d.Attempts) != 1 {
		t.Fatalf("worker = %+v", d)
	}
}

// A turn that waits for an approval runs: it holds a waiting task until it
// ends.
func TestWorkspaceIdleApprovalHolds(t *testing.T) {
	e := newEnv(t)
	worker := e.delegate("work\nfake:permit", func(r *service.DelegateRequest) { r.Name = "feature" })
	e.wait(worker, "approval", state(task.InputRequired+"/"+task.ReasonApproval))
	reviewer := e.delegate("fake:report review", waitIdle("feature", nil))
	if w := e.held(reviewer); !strings.Contains(w, worker.ID) {
		t.Fatalf("reviewer waits: %s", w)
	}
	n := e.notices()
	if len(n) != 1 || n[0].ApprovalID == "" {
		t.Fatalf("notices = %+v", n)
	}
	if _, err := e.svc.Decide(e.ctx, service.Agent, n[0].ApprovalID, service.DecideRequest{Originator: "orig", Option: "allow", Reason: "fixture"}); err != nil {
		t.Fatal(err)
	}
	e.wait(reviewer, "completed", state(task.Completed))
}

func TestWorkspaceIdleWaitsForAReferencedReport(t *testing.T) {
	e := newEnv(t)
	worker := e.delegate("just answer", func(r *service.DelegateRequest) { r.Name = "feature" })
	e.wait(worker, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	elsewhere := e.delegate("just answer")
	e.wait(elsewhere, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	reviewer := e.delegate("fake:report review", waitIdle("feature", nil), func(r *service.DelegateRequest) {
		r.ReferenceTaskIDs = []string{elsewhere.ID, worker.ID}
	})
	if w := e.held(reviewer); !strings.Contains(w, "report of task "+worker.ID) {
		t.Fatalf("reviewer waits: %s", w)
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, worker.ID, service.MessageRequest{Originator: "orig", Text: "fake:report go on"}); err != nil {
		t.Fatal(err)
	}
	e.wait(worker, "completed", state(task.Completed))
	e.wait(reviewer, "completed", state(task.Completed))
	if e.prompts("Report of task "+worker.ID) != 1 {
		b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
		t.Fatalf("the reviewer's brief lacks the report:\n%s", b)
	}
}

// start workspaceIdle needs an existing workspace.
func TestWorkspaceIdleNeedsAWorkspace(t *testing.T) {
	e := newEnv(t)
	for _, in := range []service.DelegateRequest{
		{Originator: "orig", Profile: "fake", Brief: "b", Cwd: e.work, Start: task.StartWorkspaceIdle},
		{Originator: "orig", Profile: "fake", Brief: "b", Cwd: e.work, Start: "later"},
		{Originator: "orig", Profile: "fake", Brief: "b", Cwd: e.work, Worktree: new(bool), Start: task.StartWorkspaceIdle},
	} {
		if _, err := e.svc.Delegate(e.ctx, service.Agent, in); service.CodeOf(err) != service.InvalidArgument {
			t.Fatalf("delegate %+v: %v", in, err)
		}
	}
	// worktree false gives a directory workspace, which a
	// continuation can wait for.
	plain := e.delegate("fake:report", func(r *service.DelegateRequest) { r.Worktree = new(bool) })
	e.wait(plain, "completed", state(task.Completed))
	next, err := e.svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Brief: "fake:report", ContextID: plain.ContextID, Start: task.StartWorkspaceIdle})
	if err != nil || next.Workspace == nil || next.Workspace.Kind != task.DirectoryKind {
		t.Fatalf("continuation in a directory workspace: %+v %v", next.Workspace, err)
	}
}
