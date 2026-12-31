package executor_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/worktree"
)

func inContext(tk service.Task) func(*service.DelegateRequest) {
	return func(r *service.DelegateRequest) { r.ContextID, r.Profile, r.Cwd = tk.ContextID, "", "" }
}

// agentCwd is the cwd the fake agent's session was created with.
func (e *env) agentCwd(tk service.Task) string {
	e.t.Helper()
	h, err := hello(e.hostDir(tk))
	if err != nil {
		e.t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(e.agent, h.ACPSessionID+".json"))
	if err != nil {
		e.t.Fatal(err)
	}
	var s struct{ Cwd string }
	if err := json.Unmarshal(b, &s); err != nil {
		e.t.Fatal(err)
	}
	return s.Cwd
}

func (e *env) worktreeState(tk service.Task, want ...string) *service.Workspace {
	e.t.Helper()
	d := e.wait(tk, "worktree "+strings.Join(want, "|"), func(d service.TaskDetail) bool {
		return d.Workspace != nil && strings.Contains(" "+strings.Join(want, " ")+" ", " "+d.Workspace.State+" ")
	})
	return d.Workspace
}

func worktrees(t *testing.T, repo string) int {
	return strings.Count(git(t, repo, "worktree", "list"), "\n") + 1
}

// A new context gets its own worktree by default, branched from the current
// branch at the commit resolved at delegation and named from the brief. The
// executor runs in it, follow-up tasks in the context reuse it, and closing
// the context removes a clean worktree and its merged branch.
func TestWorktreeLifecycle(t *testing.T) {
	e := newEnv(t)
	head := git(t, e.work, "rev-parse", "HEAD")
	tk := e.delegate("fake:report first")
	w := tk.Workspace
	if w == nil || w.State != task.WorkspacePending || w.Name != "fake-report-first" || w.Branch != "cuejack/fake-report-first" ||
		w.Base != "main" || w.BaseCommit != head || w.Path != filepath.Join(e.root, "worktrees", "work", "fake-report-first") {
		t.Fatalf("worktree = %+v", w)
	}
	e.wait(tk, "completed", state(task.Completed))
	if e.worktreeState(tk, task.WorkspaceReady); e.agentCwd(tk) != w.Path {
		t.Fatalf("the executor ran in %s, not the worktree", e.agentCwd(tk))
	}
	// Its identity, the admin directory git links to it, is recorded.
	if rec, err := e.store.Workspace(e.ctx, tk.ContextID); err != nil || !strings.Contains(rec.AdminDir, filepath.Join(".git", "worktrees")) {
		t.Fatalf("recorded identity = %+v %v", rec, err)
	}
	// A commit on the base after delegation does not move the worktree.
	git(t, e.work, "commit", "-q", "--allow-empty", "-m", "later")
	next := e.delegate("fake:report second", inContext(tk))
	e.wait(next, "completed", state(task.Completed))
	if next.Workspace == nil || next.Workspace.Path != w.Path || worktrees(t, e.work) != 2 {
		t.Fatalf("follow-up worktree = %+v (%d worktrees)", next.Workspace, worktrees(t, e.work))
	}
	if got := git(t, w.Path, "rev-parse", "HEAD"); got != head {
		t.Fatalf("worktree HEAD = %s, want the recorded base %s", got, head)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	// The branch is at its base commit: the base contains it, so it goes too.
	if got := e.worktreeState(tk, task.WorkspaceRemoved); got.Detail != "removed; branch "+w.Branch+" deleted" {
		t.Fatalf("worktree = %+v", got)
	}
	if _, err := os.Stat(w.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree directory still exists: %v", err)
	}
	if git(t, e.work, "branch", "--list", w.Branch) != "" {
		t.Fatal("the merged branch was kept")
	}
	events, err := e.svc.Events(e.ctx, service.Owner, next.ID, 0)
	if err != nil || !hasEvent(events, "worktree.removed") {
		t.Fatalf("events = %+v %v", events, err)
	}
}

func TestWorktreeInclude(t *testing.T) {
	e := newEnv(t)
	for name, body := range map[string]string{".gitignore": ".env\n", ".env": "TOKEN=fixture\n", ".worktreeinclude": ".env\n*.log\n"} {
		if err := os.WriteFile(filepath.Join(e.work, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, e.work, "add", ".gitignore")
	git(t, e.work, "commit", "-q", "-m", "ignore")
	tk := e.delegate("fake:report")
	e.wait(tk, "completed", state(task.Completed))
	w := e.worktreeState(tk, task.WorkspaceReady)
	// Cloned where the volume can clone, else copied.
	want := "skipped 1: *.log: patterns are not supported, only literal paths; cloned 1: .env"
	if copied := strings.Replace(want, "cloned", "copied", 1); w.Include == copied {
		want = copied
	}
	if w.Include != want {
		t.Fatalf("include = %q, want %q", w.Include, want)
	}
	if b, err := os.ReadFile(filepath.Join(w.Path, ".env")); err != nil || string(b) != "TOKEN=fixture\n" {
		t.Fatalf(".env = %q %v", b, err)
	}
	events, err := e.svc.Events(e.ctx, service.Owner, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind == "worktree.created" && ev.Detail != w.Path+"; "+want {
			t.Fatalf("worktree.created detail = %q", ev.Detail)
		}
	}
	if !hasEvent(events, "worktree.created") {
		t.Fatalf("events = %+v", events)
	}
}

func hasEvent(events []service.Event, kind string) bool {
	for _, ev := range events {
		if ev.Kind == kind {
			return true
		}
	}
	return false
}

// Cleanup never discards work: uncommitted files or commits on no branch keep
// the directory, with the reason readable on the task after close. Commits on
// the context branch are not at risk: the worktree goes and the branch stays
// unless the base contains it.
func TestWorktreeCleanupKeepsWork(t *testing.T) {
	for name, c := range map[string]struct {
		work   func(t *testing.T, repo, path string)
		state  string
		detail string
	}{
		"uncommitted": {func(t *testing.T, _, path string) {
			if err := os.WriteFile(filepath.Join(path, "draft"), []byte("x\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, task.WorkspaceKept, "1 uncommitted file"},
		"detached commit": {func(t *testing.T, _, path string) {
			git(t, path, "checkout", "-q", "--detach")
			git(t, path, "commit", "-q", "--allow-empty", "-m", "work")
		}, task.WorkspaceKept, "1 commit on no branch and not in the base"},
		"merge with an autostash": {func(t *testing.T, repo, path string) {
			git(t, repo, "branch", "side")
			side := git(t, repo, "commit-tree", "side^{tree}", "-p", "side", "-m", "side")
			git(t, repo, "update-ref", "refs/heads/side", side)
			file := strings.Split(git(t, path, "ls-files"), "\n")[0]
			if err := os.WriteFile(filepath.Join(path, file), []byte("edited\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			git(t, path, "merge", "--no-ff", "--no-commit", "--autostash", "side")
			git(t, path, "rev-parse", "--verify", "MERGE_AUTOSTASH")
		}, task.WorkspaceKept, "a merge in progress"},
		"unmerged commit": {func(t *testing.T, _, path string) {
			git(t, path, "commit", "-q", "--allow-empty", "-m", "work")
		}, task.WorkspaceRemoved, " kept: 1 commit not in main"},
		"merged, not pushed": {func(t *testing.T, repo, path string) {
			git(t, path, "commit", "-q", "--allow-empty", "-m", "work")
			git(t, repo, "merge", "-q", "--ff-only", git(t, path, "branch", "--show-current"))
		}, task.WorkspaceRemoved, " deleted"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			tk := e.delegate("fake:report work")
			e.wait(tk, "completed", state(task.Completed))
			w := e.worktreeState(tk, task.WorkspaceReady)
			c.work(t, e.work, w.Path)
			x, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"})
			if err != nil {
				t.Fatal(err)
			}
			// The close may come before the reported turn ends: the
			// cleanup then waits for it first. When the worktree went
			// during the close's checks, the close predicts nothing; work
			// that keeps it is always named.
			kept := c.state == task.WorkspaceKept
			now := x.Workspace.CleanupNow
			if now == nil && kept || now != nil && (now.Removed == kept || now.OwnerForce != kept || kept != (now.Kept != nil) ||
				kept && strings.TrimPrefix(now.Detail, "cleanup waits for the turn of task "+tk.ID+" to end ("+task.TurnEnding+"); then: ") != "kept: "+c.detail) {
				t.Fatalf("close says %+v", now)
			}
			got := e.worktreeState(tk, task.WorkspaceKept, task.WorkspaceRemoved)
			if got.State != c.state || !strings.Contains(got.Detail, c.detail) {
				t.Fatalf("worktree = %+v", got)
			}
			_, err = os.Stat(w.Path)
			if kept := err == nil; kept != (c.state == task.WorkspaceKept) {
				t.Fatalf("directory kept = %v", kept)
			}
		})
	}
}

// heldRead holds the first git status in the repository (a read of a
// worktree's files) and the check that git worktree remove makes, as git's
// file system monitor, until the test lets each go on; after holdClaim, the
// second status too, the cleanup's own first check. The monitor then fails,
// so git looks at the files itself; it ends with its directory.
type heldRead struct {
	t   *testing.T
	dir string
}

func holdReads(t *testing.T, repo string) heldRead {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
cd '` + dir + `' || exit 1
hold() { touch "$1.held"; while [ -e monitor ] && [ ! -e "$1.go" ]; do sleep 0.01; done; }
# Only git worktree remove names the work tree to its status.
if [ -n "$GIT_WORK_TREE" ]; then hold remove
elif mkdir first 2>/dev/null; then hold read
elif [ -e claims ] && mkdir second 2>/dev/null; then hold claim
fi
exit 1
`
	monitor := filepath.Join(dir, "monitor")
	if err := os.WriteFile(monitor, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "config", "core.fsmonitor", monitor)
	return heldRead{t, dir}
}

func (h heldRead) holdClaim() { touch(h.t, filepath.Join(h.dir, "claims")) }

func (h heldRead) held(step string) {
	h.t.Helper()
	testenv.Eventually(h.t, "git to be held in its "+step, 10*time.Second, func() bool { return exists(filepath.Join(h.dir, step+".held")) })
}

func (h heldRead) release(step string) { touch(h.t, filepath.Join(h.dir, step+".go")) }

// during runs read, holds it in git, and returns its result once then ran.
// Also when the test fails, the held git and read end first.
func during[T any](h heldRead, read func() T, then func()) T {
	h.t.Helper()
	done, ended := make(chan T, 1), make(chan struct{})
	go func() { defer close(ended); done <- read() }()
	h.t.Cleanup(func() {
		h.release("read")
		h.release("claim")
		h.release("remove")
		testenv.Await(h.t, "the held read", 15*time.Second, ended)
	})
	h.held("read")
	then()
	h.release("read")
	return testenv.Await(h.t, "the held read", 15*time.Second, done)
}

// holdClaims makes the driver wait before each claim of a cleanup that when
// selects, until release.
func (e *env) holdClaims(when func(task.Workspace) bool) (release func()) {
	e.shutdown()
	claim := make(chan struct{})
	release = sync.OnceFunc(func() { close(claim) })
	e.beforeClaim = func(w task.Workspace) {
		if when(w) {
			<-claim
		}
	}
	e.daemon()
	e.t.Cleanup(release) // before the driver's shutdown, which waits for it
	return release
}

// The cleanup starts while git reads the worktree for the close's answer.
// What git then says is no evidence: the answer waits for the outcome, and
// names the work that kept the worktree; it predicts nothing once the
// worktree is removed, or when the cleanup outlasts the wait.
func TestCloseWhileTheCleanupRuns(t *testing.T) {
	for name, c := range map[string]struct {
		state string
		then  func(t *testing.T, e *env, h heldRead, tk service.Task, path string)
		kept  string // the answer's detail; "" for no prediction
	}{
		// The cleanup's own checks are not over when the close's end, and
		// nothing is removed.
		"a draft before the close": {task.WorkspaceKept, func(t *testing.T, _ *env, h heldRead, _ service.Task, _ string) {
			h.held("claim")
			time.AfterFunc(300*time.Millisecond, func() { _ = os.WriteFile(filepath.Join(h.dir, "claim.go"), nil, 0o600) })
		}, "kept: 1 uncommitted file"},
		"whole": {task.WorkspaceRemoved, func(t *testing.T, e *env, h heldRead, tk service.Task, _ string) {
			h.release("remove")
			e.worktreeState(tk, task.WorkspaceRemoved)
		}, ""},
		// As git leaves it while it deletes the tree, past the bound.
		"half done": {task.WorkspaceRemoved, func(t *testing.T, _ *env, h heldRead, _ service.Task, path string) {
			h.held("remove")
			if err := os.Remove(filepath.Join(path, "README")); err != nil {
				t.Fatal(err)
			}
		}, ""},
		"refused with a draft": {task.WorkspaceKept, func(t *testing.T, e *env, h heldRead, tk service.Task, path string) {
			h.held("remove")
			if err := os.WriteFile(filepath.Join(path, "draft"), []byte("keep me\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			h.release("remove")
			e.worktreeState(tk, task.WorkspaceKept)
		}, "kept: git worktree failed (exit 128)"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			release := e.holdClaims(func(task.Workspace) bool { return true })
			tk := e.delegate("fake:report work")
			e.wait(tk, "the turn's end", func(d service.TaskDetail) bool {
				return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
			})
			w := e.worktreeState(tk, task.WorkspaceReady)
			h := holdReads(t, e.work)
			switch name {
			case "a draft before the close":
				h.holdClaim()
				if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("keep me\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "half done":
				e.svc.SetCleanupWait(200 * time.Millisecond)
			}
			type answer struct {
				x   service.Context
				err error
			}
			got := during(h, func() answer {
				x, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"})
				return answer{x, err}
			}, func() {
				release()
				c.then(t, e, h, tk, w.Path)
			})
			var want *service.Cleanup
			if c.kept != "" {
				want = &service.Cleanup{Detail: c.kept, OwnerForce: true, Kept: &worktree.Kept{Files: 1}}
			}
			if got.err != nil || !got.x.Closed || !reflect.DeepEqual(got.x.Workspace.CleanupNow, want) {
				t.Fatalf("close = %+v cleanup %+v %v", got.x, got.x.Workspace.CleanupNow, got.err)
			}
			if name == "half done" {
				git(t, w.Path, "-c", "core.fsmonitor=false", "checkout", "README")
				h.release("remove")
			}
			if end := e.worktreeState(tk, task.WorkspaceKept, task.WorkspaceRemoved); end.State != c.state || exists(w.Path) != (c.state == task.WorkspaceKept) {
				t.Fatalf("worktree = %+v", end)
			}
			if b, err := os.ReadFile(filepath.Join(w.Path, "draft")); c.state == task.WorkspaceKept && string(b) != "keep me\n" {
				t.Fatalf("draft = %q %v", b, err)
			}
		})
	}
}

// The checks' result stands only for the same users: a context that joined
// the ready worktree during them is what keeps it.
func TestCloseWhileAnotherContextJoins(t *testing.T) {
	e := newEnv(t)
	e.holdClaims(func(task.Workspace) bool { return true })
	tk := e.delegate("fake:report work")
	e.wait(tk, "completed", state(task.Completed))
	w := e.worktreeState(tk, task.WorkspaceReady)
	var joined service.Task
	got := during(holdReads(t, e.work), func() *service.Cleanup {
		x, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"})
		if err != nil {
			return &service.Cleanup{Detail: err.Error()}
		}
		return x.Workspace.CleanupNow
	}, func() {
		joined = e.delegate("fake:report more", func(in *service.DelegateRequest) { in.Workspace = w.ID })
	})
	if got == nil || got.Removed || !strings.HasPrefix(got.Detail, "kept while other open contexts use it: "+joined.ContextID) {
		t.Fatalf("cleanup = %+v", got)
	}
}

// While the canceled turn stops, the task itself keeps the context open;
// the cancel's close runs when it is canceled.
func TestCancelSaysWhatCloseDoesToTheWorktree(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:slow")
	e.wait(tk, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	w := e.worktreeState(tk, task.WorkspaceReady)
	if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cancel := service.CancelRequest{Originator: "orig", Reason: "no longer needed", Close: true}
	got, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, cancel)
	if err != nil || !got.CancelRequested || got.Closing == nil || got.Closing.Context.Closed ||
		fmt.Sprint(got.Closing.OpenTaskIDs) != "["+tk.ID+"]" {
		t.Fatalf("cancel = %+v %+v %v", got, got.Closing, err)
	}
	want := service.Cleanup{Detail: "kept: 1 uncommitted file", OwnerForce: true, Kept: &worktree.Kept{Files: 1}}
	if got.Workspace == nil || got.Workspace.CleanupNow == nil || !reflect.DeepEqual(*got.Workspace.CleanupNow, want) {
		t.Fatalf("workspace = %+v", got.Workspace)
	}
	e.wait(tk, "canceled", state(task.Canceled))
	// The cancel's close ran when the task was canceled, with no second
	// call, and the cleanup then keeps the work.
	if kept := e.worktreeState(tk, task.WorkspaceKept, task.WorkspaceRemoved); kept.State != task.WorkspaceKept || kept.Detail != want.Detail {
		t.Fatalf("worktree = %+v", kept)
	}
	// An exact repeat returns the closed context and names the owner's way.
	got, err = e.svc.Cancel(e.ctx, service.Agent, tk.ID, cancel)
	if err != nil || got.Closing == nil || !got.Closing.Context.Closed || got.Workspace == nil || got.Workspace.State != task.WorkspaceKept ||
		got.Workspace.CleanupNow == nil || !reflect.DeepEqual(*got.Workspace.CleanupNow, service.Cleanup{OwnerForce: true, Kept: &worktree.Kept{Files: 1}}) {
		t.Fatalf("cancel after the cleanup = %+v %+v %v", got.Workspace, got.Closing, err)
	}
}

// A kept result the ledger already records still names the owner's forced
// close on a repeated close or cancel with close, from the same checks; a
// locked worktree, which the force would not remove, names none.
func TestCancelRecordedKeptCommand(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report work")
	e.wait(tk, "completed", state(task.Completed))
	w := e.worktreeState(tk, task.WorkspaceReady)
	if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := service.OriginatorRequest{Originator: "orig"}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, orig); err != nil {
		t.Fatal(err)
	}
	e.worktreeState(tk, task.WorkspaceKept)
	x, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, orig)
	if err != nil || x.Workspace == nil || x.Workspace.State != task.WorkspaceKept || x.Workspace.Detail != "kept: 1 uncommitted file" ||
		x.Workspace.CleanupNow == nil || !reflect.DeepEqual(*x.Workspace.CleanupNow, service.Cleanup{OwnerForce: true, Kept: &worktree.Kept{Files: 1}}) {
		t.Fatalf("close again = %+v %v", x.Workspace, err)
	}
	git(t, e.work, "worktree", "lock", w.Path)
	if x, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, orig); err != nil || x.Workspace.CleanupNow == nil || x.Workspace.CleanupNow.OwnerForce {
		t.Fatalf("close of a locked kept worktree = %+v %v", x.Workspace, err)
	}
}

// A lost delegate reply repeated with the same key, or without a key within
// the keyless window, returns the same task and context, so it never creates
// a second worktree.
func TestWorktreeIdempotentDelegate(t *testing.T) {
	e := newEnv(t)
	key := func(r *service.DelegateRequest) { r.Key = "key-worktree-1" }
	tk := e.delegate("fake:report once", key)
	again := e.delegate("fake:report once", key)
	if again.ID != tk.ID || again.ContextID != tk.ContextID {
		t.Fatalf("repeat = %s/%s, first = %s/%s", again.ID, again.ContextID, tk.ID, tk.ContextID)
	}
	e.wait(tk, "completed", state(task.Completed))
	git(t, e.work, "commit", "-q", "--allow-empty", "-m", "base moved")
	if late := e.delegate("fake:report once", key); late.ID != tk.ID {
		t.Fatal("a repeat after the base moved created another task")
	}
	if n := worktrees(t, e.work); n != 2 {
		t.Fatalf("%d worktrees", n)
	}
	// Without a key, the keyless window answers an identical repeat with the
	// original task: its digest holds the worktree choice as requested, so a
	// base that moved meanwhile still matches, and no second worktree appears.
	keyless := e.delegate("fake:report keyless")
	e.wait(keyless, "completed", state(task.Completed))
	git(t, e.work, "commit", "-q", "--allow-empty", "-m", "base moved again")
	if again := e.delegate("fake:report keyless"); !again.Deduplicated || again.ID != keyless.ID || again.ContextID != keyless.ContextID {
		t.Fatalf("keyless repeat = %s/%s dedup %v, first %s/%s", again.ID, again.ContextID, again.Deduplicated, keyless.ID, keyless.ContextID)
	}
	if n := worktrees(t, e.work); n != 3 {
		t.Fatalf("%d worktrees after a keyless repeat", n)
	}
}

// Worktree options fail explicitly: a cwd outside a repository with
// worktree, base, branch or defaultBase given, an unknown base, a base
// without a worktree, and a continued context whose worktree choice differs.
func TestWorktreeOptionsFailExplicitly(t *testing.T) {
	e := newEnv(t)
	plain := t.TempDir()
	off := func(r *service.DelegateRequest) { r.Worktree = new(bool) }
	for name, c := range map[string]struct {
		edit func(*service.DelegateRequest)
		want string
	}{
		"worktree outside git": {func(r *service.DelegateRequest) { r.Cwd, r.Worktree = plain, new(bool); *r.Worktree = true },
			"not inside a git repository; omit worktree"},
		"base outside git":   {func(r *service.DelegateRequest) { r.Cwd, r.Base = plain, "main" }, "base, branch and defaultBase need one"},
		"branch outside git": {func(r *service.DelegateRequest) { r.Cwd, r.Branch = plain, "x/y" }, "base, branch and defaultBase need one"},
		"default outside git": {func(r *service.DelegateRequest) { r.Cwd, r.Base, r.DefaultBase = plain, "main", true },
			"base, branch and defaultBase need one"},
		"unknown base":      {func(r *service.DelegateRequest) { r.Base = "no-such-branch" }, "does not name a commit"},
		"base without one":  {func(r *service.DelegateRequest) { off(r); r.Base = "main" }, "base main does not go with worktree false"},
		"name of two lines": {func(r *service.DelegateRequest) { r.Name = "fix\nit" }, "name is the agent's name"},
	} {
		in := service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: "fake:report", Cwd: e.work}
		c.edit(&in)
		if _, err := e.svc.Delegate(e.ctx, service.Agent, in); service.CodeOf(err) != service.InvalidArgument || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// Opting out runs in cwd itself: a directory workspace, named after the
	// agent, in any language.
	tk := e.delegate("fake:report", func(r *service.DelegateRequest) { off(r); r.Cwd = plain; r.Name = "修复" })
	e.wait(tk, "completed", state(task.Completed))
	if w := tk.Workspace; w == nil || w.Kind != task.DirectoryKind || w.Path != plain || w.Title != "修复" || !strings.HasPrefix(w.Name, "ws-") ||
		w.Branch != "" || tk.Title != "修复" || e.agentCwd(tk) != plain {
		t.Fatalf("opted-out task = %+v %+v in %s", tk, tk.Workspace, e.agentCwd(tk))
	}
	if tk.Workspace.DirectoryWhy != "" {
		t.Fatalf("an opt-out says why: %q", tk.Workspace.DirectoryWhy)
	}
	// Outside git without worktree given: a directory workspace that says
	// why, in the result only.
	dir := e.delegate("fake:report", func(r *service.DelegateRequest) { r.Cwd = t.TempDir() })
	e.wait(dir, "completed", state(task.Completed))
	if w := dir.Workspace; w == nil || w.Kind != task.DirectoryKind || w.DirectoryWhy != service.NotInGit || e.agentCwd(dir) != w.Path {
		t.Fatalf("task outside git = %+v in %s", dir.Workspace, e.agentCwd(dir))
	}
	if d, err := e.svc.Task(e.ctx, service.Agent, dir.ID, service.TaskQuery{Originator: "orig"}); err != nil ||
		d.Workspace.Kind != task.DirectoryKind || d.Workspace.DirectoryWhy != "" {
		t.Fatalf("read = %+v, %v", d.Workspace, err)
	}
	ws, err := e.svc.CreateWorkspace(e.ctx, service.Agent, service.WorkspaceCreateRequest{Originator: "orig", Name: "notes", Cwd: plain})
	if err != nil || ws.Workspace.Kind != task.DirectoryKind || ws.Workspace.DirectoryWhy != service.NotInGit {
		t.Fatalf("workspace create outside git = %+v, %v", ws, err)
	}
	in := service.DelegateRequest{Originator: "orig", Brief: "more", ContextID: tk.ContextID, Worktree: new(bool)}
	*in.Worktree = true
	if _, err := e.svc.Delegate(e.ctx, service.Agent, in); service.CodeOf(err) != service.InvalidArgument {
		t.Fatalf("worktree on for a context without one: %v", err)
	}
}

// When the worktree cannot be created, the turn fails before any host
// receives it, with a daemon result naming why. Cleanup never touches a
// directory that is not the context's worktree.
func TestWorktreeCreationFailureFailsTask(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	s, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{e.prof}), nil)
	svc.SetWorktreeRoot(filepath.Join(e.root, "worktrees"))
	tk, err := svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: "fake:report", Cwd: e.work})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	// Something else already holds the worktree's path.
	if err := os.MkdirAll(tk.Workspace.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tk.Workspace.Path, "other"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.daemon()
	d := e.wait(tk, "failed", state(task.Failed))
	if d.Report == nil || d.Report.Source != "daemon" || !strings.Contains(d.Report.Summary, "the worktree cannot be used") {
		t.Fatalf("report = %+v", d.Report)
	}
	if e.prompts("Cuejack task: "+tk.ID) != 0 {
		t.Fatal("the turn reached the executor")
	}
	if kinds(e.notices()) != "result" {
		t.Fatalf("notices = %s", kinds(e.notices()))
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if w := e.worktreeState(tk, task.WorkspaceKept); !strings.Contains(w.Detail, "left untouched") {
		t.Fatalf("worktree = %+v", w)
	}
	if _, err := os.Stat(filepath.Join(tk.Workspace.Path, "other")); err != nil {
		t.Fatal("cleanup touched a directory it does not own")
	}
}

// When Cuejack cannot write its mark into the worktree git just made, the
// task fails and says what the owner can do. A worktree that the user then
// makes at the path is theirs: a later task there fails the same way, and a
// close keeps it with its ignored files.
func TestWorktreeNotMarkedIsNotTaken(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	e := newEnv(t)
	hook := filepath.Join(e.work, ".git", "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nchmod 500 \"$(git rev-parse --absolute-git-dir)\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	fails := func(tk service.Task, why string) *service.Workspace {
		t.Helper()
		d := e.wait(tk, "failed", state(task.Failed))
		if d.Report == nil || !strings.Contains(d.Report.Summary, why) || !strings.Contains(d.Report.Summary, "The folder is kept unchanged") ||
			!strings.Contains(d.Report.Summary, "then try again") {
			t.Fatalf("report = %+v", d.Report)
		}
		t.Log(d.Report.Summary)
		return d.Workspace
	}
	first := e.delegate("fake:report first")
	w := fails(first, "could not mark it as its own")
	if err := errors.Join(os.Chmod(git(t, w.Path, "rev-parse", "--absolute-git-dir"), 0o700), os.Remove(hook)); err != nil {
		t.Fatal(err)
	}
	git(t, e.work, "worktree", "remove", w.Path)
	git(t, e.work, "worktree", "add", "-q", w.Path, w.Branch)
	if err := os.WriteFile(filepath.Join(e.work, ".git", "info", "exclude"), []byte("draft.local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(w.Path, "draft.local")
	if err := os.WriteFile(draft, []byte("the owner's"), 0o600); err != nil {
		t.Fatal(err)
	}
	next := e.delegate("fake:report next", func(in *service.DelegateRequest) { in.Workspace = w.ID })
	fails(next, "does not have this workspace's mark")
	for _, tk := range []service.Task{next, first} {
		if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
			t.Fatal(err)
		}
	}
	e.worktreeState(first, task.WorkspaceKept)
	if b, err := os.ReadFile(draft); err != nil || string(b) != "the owner's" {
		t.Fatalf("the owner's file: %q %v", b, err)
	}
}

// The task's timeline is the host journal's summary, one short line each:
// the turn start, permission waits and answers, the turn end and idle. The
// view returns the last 20 lines by default and any count up to 200; the
// ledger keeps 200 per attempt. No line carries the prompt (with its nonce)
// or the originator binding.
func TestTimelineBounds(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:permit")
	e.wait(tk, "approval", state(task.InputRequired+"/"+task.ReasonApproval))
	ap := e.notices()[0].ApprovalID
	if _, err := e.svc.Decide(e.ctx, service.Agent, ap, service.DecideRequest{Originator: "orig", Option: "allow", Reason: "fixture"}); err != nil {
		t.Fatal(err)
	}
	d := e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	joined := strings.Join(d.Activity, "\n")
	for _, want := range []string{"turn started", "permission requested: ", "permission answered: allow (by link)", "turn ended: end_turn", "idle: the turn ended without a report"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("timeline lacks %q:\n%s", want, joined)
		}
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "fake:calls=250"}); err != nil {
		t.Fatal(err)
	}
	d = e.wait(tk, "idle again", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 2 && d.Attempts[1].Idle && d.State == task.InputRequired
	})
	if len(d.Activity) != 20 || d.Activity[19] != "idle: the turn ended without a report" {
		t.Fatalf("default view = %d lines, last %q", len(d.Activity), d.Activity[len(d.Activity)-1])
	}
	all, err := e.svc.Task(e.ctx, service.Agent, tk.ID, service.TaskQuery{Originator: "orig", Activity: 200})
	if err != nil || len(all.Activity) != 200 {
		t.Fatalf("200 lines = %d %v", len(all.Activity), err)
	}
	for _, line := range all.Activity {
		if len(line) > host.LineLimit || strings.ContainsAny(line, "\n\r\x1b") || strings.Contains(line, "Receipt nonce") || strings.Contains(line, "orig") {
			t.Fatalf("line %q", line)
		}
	}
	if five, err := e.svc.Task(e.ctx, service.Agent, tk.ID, service.TaskQuery{Originator: "orig", Activity: 5}); err != nil || len(five.Activity) != 5 {
		t.Fatalf("5 lines = %d %v", len(five.Activity), err)
	}
	if _, err := e.svc.Task(e.ctx, service.Agent, tk.ID, service.TaskQuery{Originator: "orig", Activity: 201}); service.CodeOf(err) != service.InvalidArgument {
		t.Fatalf("201 lines: %v", err)
	}
	// Retention: the second attempt's 250 tool calls keep its last 200 lines.
	lines, err := e.store.ActivityAfter(e.ctx, task.Scope{TaskID: tk.ID}, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	perAttempt := map[string]int{}
	for _, l := range lines {
		perAttempt[l.AttemptID]++
	}
	if perAttempt[d.Attempts[1].ID] != 200 || perAttempt[d.Attempts[0].ID] == 0 {
		t.Fatalf("lines per attempt = %v", perAttempt)
	}
}

// A context's worktree directory deleted behind its back is not recreated:
// the next turn fails with the reason, which the task's worktree shows, and
// git's registration and the branch are left for the owner.
func TestWorktreeMissingFailsTurn(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report first")
	e.wait(tk, "completed", state(task.Completed))
	w := e.worktreeState(tk, task.WorkspaceReady)
	if err := os.RemoveAll(w.Path); err != nil {
		t.Fatal(err)
	}
	next := e.delegate("fake:report second", inContext(tk))
	d := e.wait(next, "failed", state(task.Failed))
	if d.Report == nil || d.Report.Source != "daemon" || !strings.Contains(d.Report.Summary, "worktree directory missing; the registration and branch are kept; owner action needed") {
		t.Fatalf("report = %+v", d.Report)
	}
	if d.Workspace == nil || !strings.Contains(d.Workspace.Detail, "worktree directory missing") {
		t.Fatalf("worktree = %+v", d.Workspace)
	}
	if e.prompts("Cuejack task: "+next.ID) != 0 {
		t.Fatal("the turn reached the executor")
	}
	if _, err := os.Stat(w.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the worktree was recreated")
	}
	if !strings.Contains(git(t, e.work, "worktree", "list"), w.Path) || git(t, e.work, "branch", "--list", w.Branch) == "" {
		t.Fatal("the registration or the branch was touched")
	}
}

// An executor may create and commit on a branch of its own inside its
// worktree: the next turn still runs there. Closing the context removes the
// worktree, since a branch holds the commits; the executor's branch is kept
// and the context's own, at its base, is deleted.
func TestWorktreeExecutorBranch(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report first")
	e.wait(tk, "completed", state(task.Completed))
	w := e.worktreeState(tk, task.WorkspaceReady)
	git(t, w.Path, "checkout", "-q", "-b", "fix-x")
	git(t, w.Path, "commit", "-q", "--allow-empty", "-m", "the executor's fix")
	next := e.delegate("fake:report second", inContext(tk))
	if d := e.wait(next, "completed or failed", func(d service.TaskDetail) bool { return task.Terminal(d.State) }); d.State != task.Completed {
		t.Fatalf("the turn after a branch switch = %s %+v", d.State, d.Report)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	got := e.worktreeState(tk, task.WorkspaceKept, task.WorkspaceRemoved)
	if got.State != task.WorkspaceRemoved || got.Detail != "removed; branch "+w.Branch+" deleted" {
		t.Fatalf("worktree = %+v", got)
	}
	if git(t, e.work, "branch", "--list", "fix-x") == "" || git(t, e.work, "rev-parse", "fix-x") == git(t, e.work, "rev-parse", "main") {
		t.Fatal("the executor's branch was deleted or lost its commit")
	}
	if git(t, e.work, "branch", "--list", w.Branch) != "" {
		t.Fatal("the context branch was kept")
	}
}

// Work starts from a feature branch and lands on the repository's default
// base, which the feature branch lacks: the close's preview and the cleanup
// both delete the context's branch and name the default base. The cleanup
// waits until the close's preview returned.
func TestWorktreeBranchMergedIntoDefaultBase(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	previewed := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(previewed) }) }
	e.beforeClaim = func(task.Workspace) { <-previewed }
	e.daemon()
	t.Cleanup(release) // before the driver's shutdown, which waits for it
	git(t, e.work, "branch", "feature")
	git(t, e.work, "update-ref", "refs/remotes/origin/dev", "main")
	setter := e.delegate("fake:report set", func(in *service.DelegateRequest) { in.Base, in.DefaultBase = "origin/dev", true })
	tk := e.delegate("fake:report work", func(in *service.DelegateRequest) { in.Base = "feature" })
	e.wait(setter, "completed", state(task.Completed))
	// The preview names the turn it waits for until the reported turn ended,
	// which can come well after the completed state.
	e.wait(tk, "turn ended", func(d service.TaskDetail) bool {
		return d.State == task.Completed && len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
	})
	w := e.worktreeState(tk, task.WorkspaceReady)
	git(t, w.Path, "commit", "-q", "--allow-empty", "-m", "the work")
	git(t, e.work, "update-ref", "refs/remotes/origin/dev", git(t, w.Path, "rev-parse", "HEAD"))
	x, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"})
	if err != nil || x.Workspace == nil || x.Workspace.CleanupNow == nil ||
		x.Workspace.CleanupNow.Detail != "would be removed if git allows it; branch "+w.Branch+" would be deleted: merged into origin/dev" {
		t.Fatalf("close = %+v %v", x.Workspace, err)
	}
	release()
	got := e.worktreeState(tk, task.WorkspaceKept, task.WorkspaceRemoved)
	if got.State != task.WorkspaceRemoved || got.Detail != "removed; branch "+w.Branch+" deleted: merged into origin/dev" {
		t.Fatalf("worktree = %+v", got)
	}
	if git(t, e.work, "branch", "--list", w.Branch) != "" {
		t.Fatal("the merged branch was kept")
	}
}

// Without a recorded default base, a branch whose temporary base is gone is
// deleted when the default branch has its commits.
func TestWorktreeBranchMergedIntoDefaultBranch(t *testing.T) {
	e := newEnv(t)
	git(t, e.work, "branch", "batch")
	tk := e.delegate("fake:report work", func(in *service.DelegateRequest) { in.Base = "batch" })
	e.wait(tk, "turn ended", func(d service.TaskDetail) bool {
		return d.State == task.Completed && len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
	})
	w := e.worktreeState(tk, task.WorkspaceReady)
	git(t, w.Path, "commit", "-q", "--allow-empty", "-m", "the work")
	git(t, e.work, "merge", "-q", "--ff-only", w.Branch)
	git(t, e.work, "branch", "-q", "-D", "batch")
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	got := e.worktreeState(tk, task.WorkspaceKept, task.WorkspaceRemoved)
	if got.State != task.WorkspaceRemoved || got.Detail != "removed; branch "+w.Branch+" deleted: merged into main" {
		t.Fatalf("worktree = %+v", got)
	}
}

// The driver commits an attempt and stops before the prompt reaches
// the host; the worktree is then deleted. On restart the pending attempt is
// resent (the driver never fails a resend, its host may hold it), and the
// host refuses the new nonce because the session's directory is gone, before
// any intent: the task fails with the reason and the turn never runs.
func TestPendingAttemptAfterWorktreeDeleted(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report first")
	// The report completes the task; the session is free once the turn ended.
	e.wait(tk, "turn ended", func(d service.TaskDetail) bool {
		return d.State == task.Completed && len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
	})
	w := e.worktreeState(tk, task.WorkspaceReady)
	e.shutdown()
	s, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{e.prof}), nil)
	svc.SetWorktreeRoot(filepath.Join(e.root, "worktrees"))
	next, err := svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Brief: "fake:report second", ContextID: tk.ContextID})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(e.ctx, tk.ContextID)
	if a, err := s.NextAttempt(e.ctx, c.SessionID, func(task.Framing) string { return "fake:report second" }); err != nil || a == nil {
		t.Fatal("attempt", err)
	}
	s.Close()
	if err := os.RemoveAll(w.Path); err != nil {
		t.Fatal(err)
	}
	e.daemon()
	d := e.wait(next, "failed", state(task.Failed))
	if d.Report == nil || d.Report.Source != "daemon" || !strings.Contains(d.Report.Summary, "working directory") {
		t.Fatalf("report = %+v", d.Report)
	}
	if e.prompts("Cuejack task: "+next.ID) != 0 || count(e.hostDir(tk), host.RecPromptIntent) != 1 {
		t.Fatal("the turn reached the executor")
	}
}

// A named workspace's branch is cuejack/<name> and its directory
// <root>/<repository>/<name>; the name is normalized. A clash with a
// workspace, a branch Cuejack did not create or a directory gets the next
// suffix: nothing existing is taken over.
func TestWorkspaceNames(t *testing.T) {
	e := newEnv(t)
	named := func(name string) func(*service.DelegateRequest) {
		return func(r *service.DelegateRequest) { r.Name = name }
	}
	first := e.delegate("fake:report a", named("Fix Login!"))
	if w := first.Workspace; w.Name != "fix-login" || w.Branch != "cuejack/fix-login" || w.Path != filepath.Join(e.root, "worktrees", "work", "fix-login") {
		t.Fatalf("named workspace = %+v", w)
	}
	second := e.delegate("fake:report b", named("fix-login"))
	git(t, e.work, "branch", "cuejack/fix-login-3")
	if err := os.MkdirAll(filepath.Join(e.root, "worktrees", "work", "fix-login-4"), 0o700); err != nil {
		t.Fatal(err)
	}
	third := e.delegate("fake:report c", named("fix-login"))
	if second.Workspace.Name != "fix-login-2" || third.Workspace.Name != "fix-login-5" || third.Workspace.Branch != "cuejack/fix-login-5" {
		t.Fatalf("clashes = %+v, %+v", second.Workspace, third.Workspace)
	}
	for _, tk := range []service.Task{first, second, third} {
		e.wait(tk, "completed", state(task.Completed))
		e.worktreeState(tk, task.WorkspaceReady)
	}
	if got := git(t, e.work, "rev-parse", "cuejack/fix-login-3"); got != git(t, e.work, "rev-parse", "main") {
		t.Fatal("a branch Cuejack did not create moved")
	}
}

// A reviewer context works in its worker's workspace: same directory, no new
// worktree, and it sees the worker's later commit with no checkout. Closing
// the worker keeps the workspace and says who uses it; closing the reviewer,
// the last one, runs the cleanup. A kept workspace can be joined again.
func TestWorkspaceSharedByReviewer(t *testing.T) {
	e := newEnv(t)
	worker := e.delegate("fake:report work", func(r *service.DelegateRequest) { r.Name = "feature" })
	e.wait(worker, "completed", state(task.Completed))
	w := e.worktreeState(worker, task.WorkspaceReady)
	git(t, w.Path, "commit", "-q", "--allow-empty", "-m", "worker change")
	reviewer := e.delegate("fake:report review", func(r *service.DelegateRequest) { r.Workspace = "feature" })
	// The delegate result names the other contexts that use it.
	if rw := reviewer.Workspace; rw == nil || rw.ID != w.ID || rw.Path != w.Path || worktrees(t, e.work) != 2 ||
		len(rw.Others) != 1 || rw.Others[0] != worker.ContextID {
		t.Fatalf("reviewer workspace = %+v (%d worktrees)", rw, worktrees(t, e.work))
	}
	e.wait(reviewer, "completed", state(task.Completed))
	if e.agentCwd(reviewer) != w.Path {
		t.Fatalf("the reviewer ran in %s", e.agentCwd(reviewer))
	}
	// agent show names the executor's workspace.
	agents, _, err := e.store.Agents(e.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, a := range agents {
		if a.NativeKey != reviewer.ContextID {
			continue
		}
		shown = true
		d, err := e.svc.Agent(e.ctx, service.Owner, service.AgentRequest{Agent: a.Handle})
		if err != nil || d.WorkspaceName != "feature" || d.WorkspaceTitle != "feature" || d.WorkspacePath != w.Path {
			t.Fatalf("agent show = %+v %v", d, err)
		}
	}
	if !shown {
		t.Fatal("the reviewer is not on the roster")
	}
	// The worker commits again; the reviewer's directory has it at once.
	git(t, w.Path, "commit", "-q", "--allow-empty", "-m", "worker fix")
	if got := git(t, e.agentCwd(reviewer), "log", "-1", "--format=%s"); got != "worker fix" {
		t.Fatalf("the reviewer sees %q", got)
	}
	closed, err := e.svc.Close(e.ctx, service.Agent, worker.ContextID, service.OriginatorRequest{Originator: "orig"})
	if err != nil || closed.Workspace == nil || len(closed.Workspace.Others) != 1 || closed.Workspace.Others[0] != reviewer.ContextID {
		t.Fatalf("closed worker = %+v %v", closed.Workspace, err)
	}
	// It names the reviewer's task, whose report waits, and the accept
	// that closes its context.
	if c := closed.Workspace.CleanupNow; c == nil || c.Detail != "kept while other open contexts use it: "+reviewer.ContextID+" ("+reviewer.ID+" report not accepted). "+
		"All tasks of "+reviewer.ContextID+" ended. To close it: accept with close taskIds ["+reviewer.ID+"]" {
		t.Fatalf("cleanup = %+v", c)
	}
	again := e.delegate("fake:report again", inContext(reviewer))
	e.wait(again, "completed", state(task.Completed))
	if st := e.task(again.ID).Workspace.State; st != task.WorkspaceReady {
		t.Fatalf("the workspace was cleaned while the reviewer is open: %s", st)
	}
	// Uncommitted work keeps it at the last close.
	if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, reviewer.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if got := e.worktreeState(reviewer, task.WorkspaceKept); !strings.Contains(got.Detail, "1 uncommitted file") {
		t.Fatalf("workspace = %+v", got)
	}
	if got := e.task(worker.ID).Workspace; got.State != task.WorkspaceKept {
		t.Fatalf("the worker's view = %+v", got)
	}
	// Joining the kept workspace makes it active again; its last close
	// cleans it up.
	if err := os.Remove(filepath.Join(w.Path, "draft")); err != nil {
		t.Fatal(err)
	}
	late := e.delegate("fake:report late", func(r *service.DelegateRequest) { r.Workspace = w.ID })
	e.wait(late, "completed", state(task.Completed))
	if late.Workspace.State != task.WorkspaceReady || e.agentCwd(late) != w.Path {
		t.Fatalf("joined kept workspace = %+v", late.Workspace)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, late.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if got := e.worktreeState(late, task.WorkspaceRemoved); !strings.Contains(got.Detail, "kept: 2 commits not in main") {
		t.Fatalf("workspace = %+v", got)
	}
	if _, err := os.Stat(w.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the directory stays: %v", err)
	}
}

// Joining refuses, with a clear message: a workspace of another repository,
// one whose directory is missing, one of a context the caller never held
// (the owner may join any), and workspace with base, name or worktree false.
func TestWorkspaceJoinRefusals(t *testing.T) {
	e := newEnv(t)
	worker := e.delegate("fake:report work", func(r *service.DelegateRequest) { r.Name = "feature" })
	e.wait(worker, "completed", state(task.Completed))
	w := e.worktreeState(worker, task.WorkspaceReady)
	other := t.TempDir()
	gitRepo(t, other)
	join := func(r *service.DelegateRequest) { r.Workspace = "feature" }
	for name, c := range map[string]struct {
		edit func(*service.DelegateRequest)
		code service.Code
		want string
	}{
		"with base":         {func(r *service.DelegateRequest) { join(r); r.Base = "main" }, service.InvalidArgument, "base main does not go with workspace"},
		"with worktree off": {func(r *service.DelegateRequest) { join(r); r.Worktree = new(bool) }, service.InvalidArgument, "worktree false does not go with workspace"},
		"unknown":           {func(r *service.DelegateRequest) { r.Workspace = "nothing" }, service.NotFound, "names no workspace"},
		"another repository": {func(r *service.DelegateRequest) { join(r); r.Cwd = other }, service.InvalidArgument,
			"in another repository than cwd"},
		"a foreign originator": {func(r *service.DelegateRequest) { join(r); r.Originator = "stranger" }, service.NotFound, "names no workspace"},
	} {
		in := service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: "fake:report " + name, Cwd: e.work}
		c.edit(&in)
		if _, err := e.svc.Delegate(e.ctx, service.Agent, in); service.CodeOf(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	owned := service.DelegateRequest{Originator: "owner", Profile: "fake", Brief: "fake:report owner", Cwd: e.work, Workspace: "feature"}
	if tk, err := e.svc.Delegate(e.ctx, service.Owner, owned); err != nil || tk.Workspace.ID != w.ID {
		t.Fatalf("the owner's join = %+v %v", tk.Workspace, err)
	}
	moved := w.Path + ".moved"
	if err := os.Rename(w.Path, moved); err != nil {
		t.Fatal(err)
	}
	in := service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: "fake:report missing", Cwd: e.work, Workspace: "feature"}
	if _, err := e.svc.Delegate(e.ctx, service.Agent, in); service.CodeOf(err) != service.Conflict || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing directory: %v", err)
	}
}

// A context that joins a workspace after the cleanup listing and
// before the claim, and closes while its host still runs, keeps the worktree.
// The claim comes first; it returns every session of every context that
// used the workspace, and nothing is removed while a host of one runs. The
// claim stays (no context can join), and a later pass cleans up once the
// host is gone.
func TestCleanupWaitsForTheHostOfALateJoiner(t *testing.T) {
	var mu sync.Mutex
	var hook func(string)
	e := newEnv(t)
	// Only this env's driver runs the hook.
	e.shutdown()
	e.beforeClaim = func(listed task.Workspace) {
		mu.Lock()
		h := hook
		hook = nil
		mu.Unlock()
		if h != nil {
			h(listed.ID)
		}
	}
	e.daemon()
	worker := e.delegate("fake:report work", func(r *service.DelegateRequest) { r.Name = "feature" })
	e.wait(worker, "completed", state(task.Completed))
	w := e.worktreeState(worker, task.WorkspaceReady)
	var release func()
	joined := make(chan error, 1)
	mu.Lock()
	hook = func(id string) {
		// Its profile is not configured, so no host starts for it; the lock
		// stands in for its host, still running after the ledger closed its
		// session.
		late, _, err := e.store.Delegate(e.ctx, task.Delegate{Originator: "orig", Key: "late", Profile: "unconfigured", Brief: "b",
			Cwd: e.work, Workspace: w.Name, Join: id})
		if err == nil {
			_, err = e.store.Cancel(e.ctx, task.CancelRequest{Originator: "orig", TaskID: late.ID, Reason: "done"})
		}
		var c task.Context
		if err == nil {
			c, err = e.store.CloseContext(e.ctx, "orig", late.ContextID)
		}
		var dir string
		if err == nil {
			dir, err = host.Dir(e.root, c.SessionID)
		}
		if err == nil {
			err = os.MkdirAll(dir, 0o700)
		}
		if err == nil {
			release = e.holdLock(dir)
		}
		joined <- err
	}
	mu.Unlock()
	if _, err := e.svc.Close(e.ctx, service.Agent, worker.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-joined:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no cleanup pass reached the claim")
	}
	defer release()
	// Several passes (50 ms apart) find the late host running.
	time.Sleep(500 * time.Millisecond)
	if got := e.task(worker.ID).Workspace; got.State != task.WorkspaceCleaning {
		t.Fatalf("workspace = %+v", got)
	}
	if _, err := os.Stat(w.Path); err != nil {
		t.Fatalf("the worktree was removed under a running host: %v", err)
	}
	release()
	if got := e.worktreeState(worker, task.WorkspaceRemoved); !strings.Contains(got.Detail, "removed") {
		t.Fatalf("workspace = %+v", got)
	}
}

// A kept workspace whose directory and branch were removed by hand is
// recorded as removed when the daemon starts; one whose branch remains
// stays kept, until a later cleanup pass meets it with the branch gone too.
// Cuejack removes nothing itself.
func TestKeptWorkspaceRemovedOutsideCuejack(t *testing.T) {
	e := newEnv(t)
	var kept []service.Task
	var places []*service.Workspace
	for _, brief := range []string{"fake:report gone", "fake:report branch stays"} {
		tk := e.delegate(brief)
		e.wait(tk, "completed", state(task.Completed))
		w := e.worktreeState(tk, task.WorkspaceReady)
		if err := os.WriteFile(filepath.Join(w.Path, "draft"), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
			t.Fatal(err)
		}
		kept, places = append(kept, tk), append(places, e.worktreeState(tk, task.WorkspaceKept))
	}
	e.shutdown()
	for i, w := range places {
		git(t, e.work, "worktree", "remove", "--force", w.Path)
		if i == 0 {
			git(t, e.work, "branch", "-D", w.Branch)
		}
	}
	e.daemon()
	if got := e.worktreeState(kept[0], task.WorkspaceRemoved); got.Detail != task.VanishedDetail {
		t.Fatalf("worktree = %+v", got)
	}
	if got := e.task(kept[1].ID).Workspace; got.State != task.WorkspaceKept || !strings.Contains(got.Detail, "1 uncommitted file") {
		t.Fatalf("a workspace whose branch remains = %+v", got)
	}
	git(t, e.work, "branch", "-D", places[1].Branch)
	other := e.delegate("fake:report other")
	e.wait(other, "completed", state(task.Completed))
	if _, err := e.svc.Close(e.ctx, service.Agent, other.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.worktreeState(other, task.WorkspaceRemoved)
	if got := e.worktreeState(kept[1], task.WorkspaceRemoved); got.Detail != task.VanishedDetail {
		t.Fatalf("worktree = %+v", got)
	}
}
