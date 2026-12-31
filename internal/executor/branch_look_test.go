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

func TestKeptBranchLookedAgain(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	looks := make(chan string, 16)
	e.lookedAgain = func(repository string) { looks <- repository }
	e.daemon()
	look := func(want string) string {
		t.Helper()
		select {
		case got := <-looks:
			if (want == "") != (got == "") {
				t.Fatalf("look of %q, want %q", got, want)
			}
			return got
		case <-time.After(60 * time.Second):
			t.Fatal("no look")
		}
		return ""
	}
	look("") // the driver's start
	// kept runs a task in cwd, commits in its worktree and closes it: the
	// cleanup removes the worktree and keeps the branch.
	kept := func(cwd, brief string) (service.Task, string, string) {
		t.Helper()
		tk := e.delegate(brief, func(in *service.DelegateRequest) { in.Cwd = cwd })
		e.wait(tk, "turn ended", func(d service.TaskDetail) bool {
			return d.State == task.Completed && len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
		})
		w := e.worktreeState(tk, task.WorkspaceReady)
		git(t, w.Path, "commit", "-q", "--allow-empty", "-m", brief)
		tip := git(t, w.Path, "rev-parse", "HEAD")
		if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
			t.Fatal(err)
		}
		got := e.worktreeState(tk, task.WorkspaceKept, task.WorkspaceRemoved)
		if got.State != task.WorkspaceRemoved || got.Detail != "removed; branch "+w.Branch+" kept: 1 commit not in main" {
			t.Fatalf("worktree = %+v", got)
		}
		return tk, w.Branch, tip
	}
	branch := func(repo, name string) string {
		return git(t, repo, "for-each-ref", "--format=%(objectname)", "refs/heads/"+name)
	}
	waiting := func(tk service.Task) task.KeptBranch {
		t.Helper()
		w, err := e.store.Workspace(e.ctx, tk.ContextID)
		if err != nil || w == nil {
			t.Fatal(err)
		}
		return w.Kept
	}

	one, oneBranch, oneTip := kept(e.work, "fake:report one")
	here := look("work")
	if waiting(one).Tip != oneTip {
		t.Fatalf("kept = %+v", waiting(one))
	}
	git(t, e.work, "merge", "-q", "--ff-only", oneTip) // merged after the close

	other := filepath.Join(e.root, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	gitRepo(t, other)
	_, _, _ = kept(other, "fake:report two")
	if there := look("other"); there == here {
		t.Fatalf("the two repositories share the key %q", here)
	}
	if branch(e.work, oneBranch) != oneTip || waiting(one).Tip != oneTip {
		t.Fatal("a close in another repository looked at this one's branch")
	}

	three, threeBranch, threeTip := kept(e.work, "fake:report three")
	look("work")
	if branch(e.work, oneBranch) != "" || waiting(one) != (task.KeptBranch{}) {
		t.Fatal("the merged branch was kept")
	}
	if w, _ := e.store.Workspace(e.ctx, one.ContextID); !strings.HasSuffix(w.Detail, "; then branch "+oneBranch+" deleted") {
		t.Fatalf("detail = %q", w.Detail)
	}
	if branch(e.work, threeBranch) != threeTip {
		t.Fatal("the branch just kept was deleted")
	}

	e.shutdown()
	git(t, e.work, "merge", "-q", "--ff-only", threeTip)
	e.daemon()
	look("")
	if branch(e.work, threeBranch) != "" || waiting(three) != (task.KeptBranch{}) {
		t.Fatal("the driver's start did not delete the merged branch")
	}
}
