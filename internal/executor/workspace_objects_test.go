package executor_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/worktree"
)

func TestCreateThenDelegateWorkerAndReviewer(t *testing.T) {
	e := newEnv(t)
	created, err := e.svc.CreateWorkspace(e.ctx, service.Agent, service.WorkspaceCreateRequest{Originator: "orig", Name: "登录修复", Cwd: e.work,
		Branch: "fix/login"})
	if err != nil || created.Workspace.State != task.WorkspacePending {
		t.Fatalf("create = %+v %v", created, err)
	}
	ws := created.Workspace
	worker := e.delegate("fake:report work", func(r *service.DelegateRequest) { r.Workspace, r.Name = ws.ID, "worker" })
	reviewer := e.delegate("fake:report review", func(r *service.DelegateRequest) { r.Workspace, r.Name = "登录修复", "reviewer" })
	for _, tk := range []service.Task{worker, reviewer} {
		e.wait(tk, "completed", state(task.Completed))
		if got := e.agentCwd(tk); got != ws.Path {
			t.Fatalf("%s works in %s, not %s", tk.Title, got, ws.Path)
		}
	}
	w := e.worktreeState(worker, task.WorkspaceReady)
	if w.ID != ws.ID || w.Branch != "fix/login" || git(t, w.Path, "branch", "--show-current") != "fix/login" {
		t.Fatalf("workspace = %+v", w)
	}
	if n := worktrees(t, e.work); n != 2 {
		t.Fatalf("%d worktrees", n)
	}
	for _, tk := range []service.Task{worker, reviewer} {
		if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.worktreeState(worker, task.WorkspaceRemoved); !strings.Contains(got.Detail, "branch fix/login deleted") {
		t.Fatalf("cleanup = %+v", got)
	}
}

func TestOwnerForcesAKeptWorkspace(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report work")
	e.wait(tk, "completed", state(task.Completed))
	w := e.worktreeState(tk, task.WorkspaceReady)
	if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, w.Path, "commit", "-q", "--allow-empty", "-m", "work")
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.worktreeState(tk, task.WorkspaceKept)
	// The owner's read gives the reasons as the cleanup's checks give them
	// now, typed; an agent's read has none.
	if got, err := e.svc.Workspace(e.ctx, service.Owner, w.ID, service.OriginatorRequest{}); err != nil || got.CleanupNow == nil || !got.CleanupNow.OwnerForce ||
		got.CleanupNow.Kept == nil || *got.CleanupNow.Kept != (worktree.Kept{Files: 1}) {
		t.Fatalf("owner read = %+v %v", got.CleanupNow, err)
	}
	if got, err := e.svc.Workspace(e.ctx, service.Agent, w.ID, service.OriginatorRequest{Originator: "orig"}); err != nil || got.CleanupNow != nil {
		t.Fatalf("agent read = %+v %v", got.CleanupNow, err)
	}
	if _, err := e.svc.CloseWorkspace(e.ctx, service.Agent, w.ID, service.WorkspaceCloseRequest{Originator: "orig", Force: true}); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("an agent forced: %v", err)
	}
	if _, err := e.svc.CloseWorkspace(e.ctx, service.Owner, w.ID, service.WorkspaceCloseRequest{}); service.CodeOf(err) != service.Conflict ||
		!strings.Contains(err.Error(), "close again with force") {
		t.Fatalf("kept without force: %v", err)
	}
	if out, err := e.svc.CloseWorkspace(e.ctx, service.Owner, w.ID, service.WorkspaceCloseRequest{Force: true}); err != nil || !out.Force {
		t.Fatalf("force = %+v %v", out, err)
	}
	got := e.worktreeState(tk, task.WorkspaceRemoved)
	if !strings.Contains(got.Detail, "removed by the owner's force, with 1 uncommitted file") || !strings.Contains(got.Detail, "kept: 1 commit not in main") {
		t.Fatalf("forced = %+v", got)
	}
	if _, err := os.Stat(w.Path); !os.IsNotExist(err) {
		t.Fatalf("directory: %v", err)
	}
	if git(t, e.work, "branch", "--list", w.Branch) == "" {
		t.Fatal("the branch with a commit was deleted")
	}
}

// The owner's read of a kept worktree while the forced removal takes it away:
// the files that go are not named as work.
func TestOwnerReadsAKeptWorkspaceDuringItsRemoval(t *testing.T) {
	e := newEnv(t)
	release := e.holdClaims(func(w task.Workspace) bool { return w.Force })
	tk := e.delegate("fake:report work")
	e.wait(tk, "completed", state(task.Completed))
	w := e.worktreeState(tk, task.WorkspaceReady)
	if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.worktreeState(tk, task.WorkspaceKept)
	h := holdReads(t, e.work)
	h.release("remove")
	got := during(h, func() *service.Cleanup {
		x, err := e.svc.Workspace(e.ctx, service.Owner, w.ID, service.OriginatorRequest{})
		if err != nil {
			return &service.Cleanup{Detail: err.Error()}
		}
		return x.CleanupNow
	}, func() {
		if _, err := e.svc.CloseWorkspace(e.ctx, service.Owner, w.ID, service.WorkspaceCloseRequest{Force: true}); err != nil {
			t.Fatal(err)
		}
		release()
		e.worktreeState(tk, task.WorkspaceRemoved)
	})
	if got != nil {
		t.Fatalf("cleanup = %+v", got)
	}
}

// A directory workspace (worktree false) closes with its last context and
// Cuejack removes nothing.
func TestDirectoryWorkspaceClosesAndRemovesNothing(t *testing.T) {
	e := newEnv(t)
	plain := t.TempDir()
	tk := e.delegate("fake:report notes", func(r *service.DelegateRequest) { r.Worktree, r.Cwd = new(bool), plain })
	e.wait(tk, "completed", state(task.Completed))
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	got := e.worktreeState(tk, task.WorkspaceClosed)
	if got.Kind != task.DirectoryKind || !strings.Contains(got.Detail, "never removes") {
		t.Fatalf("closed = %+v", got)
	}
	if _, err := os.Stat(plain); err != nil {
		t.Fatal(err)
	}
}

// The cleanup decides from the workspace as its
// claim committed it. The owner forces a kept workspace; after the cleanup
// listed it (force on), a late context joins (which clears the force),
// writes a draft and closes before the claim. The claim succeeds on a
// ready workspace without force, so the cleanup checks the work and keeps
// it; the listed, stale force must not remove the late draft.
//
// Rule: a workspace cleanup decides from the workspace as its claim
// committed it, never from the listing it began with. It must fail when
// cleanup uses the listed snapshot (`w := listed` for
// `w := *claimed` in driver.cleanup) and when a join does not clear the
// owner's force. The original context keeps its harness session, so no
// automatic delete starts a host for it: the forced pass then reaches the
// claimed-versus-listed decision instead of returning at the guard for a
// running host, after which a fresh listing would hide a stale snapshot
// (the review's witness).
func TestLateJoinCancelsAForcedRemoval(t *testing.T) {
	var mu sync.Mutex
	var hook func(string)
	e := newEnv(t)
	e.shutdown()
	// The hook acts only on a pass that listed the owner's force: an
	// earlier pass of the kept workspace, already past its listing when
	// the force came, must not join (it would clear the force before the
	// owner's call returns).
	e.beforeClaim = func(listed task.Workspace) {
		if !listed.Force {
			return
		}
		mu.Lock()
		h := hook
		hook = nil
		mu.Unlock()
		if h != nil {
			h(listed.ID)
		}
	}
	e.daemon()
	keep := true
	worker := e.delegate("fake:report work", func(in *service.DelegateRequest) { in.KeepSession = &keep })
	e.wait(worker, "completed", state(task.Completed))
	w := e.worktreeState(worker, task.WorkspaceReady)
	if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, worker.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.worktreeState(worker, task.WorkspaceKept)
	joined := make(chan error, 1)
	mu.Lock()
	hook = func(id string) {
		// Its profile is not configured, so no host starts for it.
		late, _, err := e.store.Delegate(e.ctx, task.Delegate{Originator: "orig", Key: "late", Profile: "unconfigured", Brief: "b",
			Cwd: e.work, Workspace: w.Name, Join: id})
		if err == nil {
			err = os.WriteFile(filepath.Join(w.Path, "late-draft"), []byte("y\n"), 0o600)
		}
		if err == nil {
			_, err = e.store.Cancel(e.ctx, task.CancelRequest{Originator: "orig", TaskID: late.ID, Reason: "done"})
		}
		var c task.Context
		if err == nil {
			c, err = e.store.CloseContext(e.ctx, "orig", late.ContextID)
		}
		if err == nil {
			err = e.store.MarkClosed(e.ctx, c.SessionID)
		}
		joined <- err
	}
	mu.Unlock()
	if out, err := e.svc.CloseWorkspace(e.ctx, service.Owner, w.ID, service.WorkspaceCloseRequest{Force: true}); err != nil || !out.Force {
		t.Fatalf("force = %+v %v", out, err)
	}
	select {
	case err := <-joined:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testenv.Scale(20 * time.Second)): // a guard of the test
		t.Fatal("no cleanup pass reached the claim")
	}
	got := e.worktreeState(worker, task.WorkspaceKept, task.WorkspaceRemoved)
	if got.State != task.WorkspaceKept || !strings.Contains(got.Detail, "2 uncommitted files") || got.Force {
		t.Fatalf("workspace = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(w.Path, "late-draft")); err != nil {
		t.Fatalf("the late draft: %v", err)
	}
}

func TestAgentWorkspaceOperations(t *testing.T) {
	e := newEnv(t)
	create := func(name string, worktree bool) service.CreatedWorkspace {
		t.Helper()
		out, err := e.svc.CreateWorkspace(e.ctx, service.Agent, service.WorkspaceCreateRequest{Originator: "orig", Name: name, Cwd: e.work,
			Worktree: &worktree})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	w := create("登录修复", true).Workspace
	if w.Title != "登录修复" || !strings.HasPrefix(w.Name, "ws-") || w.State != task.WorkspacePending || w.Kind != "worktree" {
		t.Fatalf("create = %+v", w)
	}
	if again := create("登录修复", true); !again.Deduplicated || again.Workspace.ID != w.ID {
		t.Fatalf("repeat = %+v", again)
	}
	for _, name := range []string{"worker", "reviewer"} {
		e.delegate("fake:report "+name, func(r *service.DelegateRequest) { r.Workspace, r.Name = "登录修复", name })
	}
	list, err := e.svc.Workspaces(e.ctx, service.Agent, service.WorkspacesQuery{Originator: "orig"})
	if err != nil || len(list.Workspaces) != 1 || len(list.Workspaces[0].Others) != 2 {
		t.Fatalf("list = %+v %v", list, err)
	}
	closeAs := func(who, ref string) (service.Workspace, error) {
		return e.svc.CloseWorkspace(e.ctx, service.Agent, ref, service.WorkspaceCloseRequest{Originator: who})
	}
	if _, err := closeAs("orig", w.ID); service.CodeOf(err) != service.Conflict {
		t.Fatalf("close in use: %v", err)
	}
	empty := create("notes", false).Workspace
	if empty.Kind != "directory" || empty.State != task.WorkspaceReady || empty.Path != e.work {
		t.Fatalf("directory = %+v", empty)
	}
	if _, err := closeAs("other", empty.ID); service.CodeOf(err) != service.NotFound {
		t.Fatalf("another originator's close: %v", err)
	}
	if c, err := closeAs("orig", "notes"); err != nil || c.State != "closed" {
		t.Fatalf("close = %+v %v", c, err)
	}
}

// An agent's accept with close leaves a worktree that two sessions have open;
// each of them keeps it, from the owner's force too. When both ended, nothing
// removes it by itself, and the force does.
func TestOpenSessionsKeepAWorktreeFromEveryClose(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report work")
	e.wait(tk, "completed", state(task.Completed))
	w := e.worktreeState(tk, task.WorkspaceReady)
	var open []string
	for _, name := range []string{"one", "two"} {
		a, err := e.store.RegisterAgent(e.ctx, task.AgentRegistration{Harness: "term", Surface: "cli", NativeKey: name, Originator: "term:" + name, Repository: worktree.Repository(e.ctx, w.Path), Cwd: w.Path, Address: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, a.Handle)
	}
	_, err := e.svc.AcceptTasks(e.ctx, service.Agent, service.AcceptRequest{Originator: "orig", TaskIDs: []string{tk.ID}, Close: true})
	if err != nil {
		t.Fatal(err)
	}
	kept := func(detail string) {
		t.Helper()
		if got := e.worktreeState(tk, task.WorkspaceKept); got.Detail != detail {
			t.Fatalf("kept = %q, want %q", got.Detail, detail)
		}
		if _, err := os.Stat(w.Path); err != nil {
			t.Fatal(err)
		}
	}
	kept("kept: a session is open in it: " + open[0] + ", " + open[1])
	if _, err := e.store.ForgetAgent(e.ctx, open[0], "it ended"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The owner's close says what to do, with force or not; a force that is asked
	// for all the same, as for a session that comes later, removes nothing.
	advice := "A session is open in the worktree. Close again with force after it ended. End session " + open[1] + ". If it is long gone: cuejack agent forget " + open[1] + " --reason \"...\""
	for _, forced := range []bool{false, true} {
		if _, err := e.svc.CloseWorkspace(e.ctx, service.Owner, w.ID, service.WorkspaceCloseRequest{Force: forced}); service.CodeOf(err) != service.Conflict || !strings.HasSuffix(err.Error(), advice) {
			t.Fatalf("close, force %t: %v", forced, err)
		}
	}
	if _, err := e.store.CloseWorkspace(e.ctx, task.CloseWorkspace{ID: w.ID, Owner: true, Force: true}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "the force ended", func(service.TaskDetail) bool {
		it, err := e.store.WorkspaceItem(e.ctx, w.ID)
		return err == nil && it.State == task.WorkspaceKept && !it.Force
	})
	kept("kept: 1 uncommitted file, a session is open in it: " + open[1])
	if got, err := e.svc.Workspace(e.ctx, service.Owner, w.ID, service.OriginatorRequest{}); err != nil || got.CleanupNow == nil || got.CleanupNow.OwnerForce ||
		*got.CleanupNow.Kept != (worktree.Kept{Files: 1, Refusal: worktree.RefusedSession}) || !slices.Equal(got.CleanupNow.Sessions, []worktree.OpenSession{{Handle: open[1], Forget: true}}) {
		t.Fatalf("owner read = %+v %v", got.CleanupNow, err)
	}
	if _, err := e.store.ForgetAgent(e.ctx, open[1], "it ended"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CloseWorkspace(e.ctx, service.Owner, w.ID, service.WorkspaceCloseRequest{Force: true}); err != nil {
		t.Fatal(err)
	}
	e.worktreeState(tk, task.WorkspaceRemoved)
}
