package task

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// removed runs a worktree workspace to a removal that records kept.
func (f *fixture) removed(key string, kept KeptBranch) (Task, Workspace) {
	f.t.Helper()
	tk := f.delegate(key, "work", withWorktree)
	w := tk.Workspace
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
		f.t.Fatal(err)
	}
	f.end(tk.ContextID)
	ses, err := f.s.Session(f.ctx, f.session(tk))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.s.MarkClosed(f.ctx, ses.ID); err != nil {
		f.t.Fatal(err)
	}
	if claimed, _, err := f.s.WorkspaceCleaning(f.ctx, w.ID); err != nil || claimed == nil {
		f.t.Fatalf("claim = %v %v", claimed, err)
	}
	if err := f.s.WorkspaceCleaned(f.ctx, w.ID, WorkspaceRemoved, "removed; branch cuejack/fix-login kept: 1 commit not in main", kept); err != nil {
		f.t.Fatal(err)
	}
	return tk, *w
}

var tipA, tipB = strings.Repeat("a", 40), strings.Repeat("b", 40)

func TestKeptBranchWaitsForALook(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.s.WorkspaceCleaned(f.ctx, "ws_none", WorkspaceKept, "kept", KeptBranch{Tip: tipA, Repository: "/r/.git", RepositoryInode: 2}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a kept worktree recorded a kept branch: %v", err)
	}
	first, w1 := f.removed("k1", KeptBranch{Tip: tipA, Repository: "/r/.git", RepositoryInode: 2})
	second, w2 := f.removed("k2", KeptBranch{Tip: tipB, Repository: "/other/.git", RepositoryInode: 2})
	_, w3 := f.removed("k3", KeptBranch{})

	ids := func(repository string) string {
		t.Helper()
		list, err := f.s.BranchLooks(f.ctx, repository)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, w := range list {
			out = append(out, w.ID)
		}
		return strings.Join(out, " ")
	}
	if got := ids(""); got != w2.ID+" "+w1.ID {
		t.Fatalf("looks = %s; want %s %s (not %s)", got, w2.ID, w1.ID, w3.ID)
	}
	if got := ids("/r/.git"); got != w1.ID {
		t.Fatalf("looks of /r = %s", got)
	}
	if list, _ := f.s.BranchLooks(f.ctx, "/r/.git"); list[0].Kept != (KeptBranch{Tip: tipA, Repository: "/r/.git", RepositoryInode: 2}) {
		t.Fatalf("kept = %+v", list[0].Kept)
	}
	// A repeated record changes nothing, also after a look ended the wait.
	if err := f.s.BranchLooked(f.ctx, w1.ID, tipB, true, "x"); err != nil || ids("/r/.git") != w1.ID {
		t.Fatalf("a look at another tip ended the wait: %v", err)
	}
	if err := f.s.BranchLooked(f.ctx, w1.ID, tipA, true, "branch cuejack/fix-login deleted"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.BranchLooked(f.ctx, w1.ID, tipA, true, "branch cuejack/fix-login deleted"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.WorkspaceCleaned(f.ctx, w1.ID, WorkspaceRemoved, "again", KeptBranch{Tip: tipA, Repository: "/r/.git", RepositoryInode: 2}); err != nil || ids("/r/.git") != "" {
		t.Fatalf("a repeated cleanup recorded the branch again: %v", err)
	}
	got, err := f.s.Workspace(f.ctx, first.ContextID)
	if err != nil || got == nil || got.Detail != "removed; branch cuejack/fix-login kept: 1 commit not in main; then branch cuejack/fix-login deleted" {
		t.Fatalf("detail = %+v %v", got, err)
	}
	f.events(first.ID, "worktree.branch.deleted", "branch cuejack/fix-login deleted")
	// Any other end only ends the wait.
	if err := f.s.BranchLooked(f.ctx, w2.ID, tipB, false, "branch cuejack/fix-login kept: it moved after the cleanup"); err != nil || ids("") != "" {
		t.Fatalf("looks = %q %v", ids(""), err)
	}
	if got, _ := f.s.Workspace(f.ctx, second.ContextID); got == nil || strings.Contains(got.Detail, "after the cleanup") {
		t.Fatalf("a settled look changed the detail: %+v", got)
	}
	// The ledger keeps a branch only on a removed worktree.
	if _, err := f.s.write(`UPDATE workspaces SET state='kept' WHERE id=?`, w1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.write(`UPDATE workspaces SET branch_tip=?,branch_repository='/r/.git',branch_repository_inode=2 WHERE id=?`, tipA, w1.ID); err == nil {
		t.Fatal("a kept workspace took a kept branch")
	}
}

func TestBranchLooksAreBounded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, w := f.removed("k1", KeptBranch{Tip: tipA, Repository: "/r/.git", RepositoryInode: 2})
	for i := range MaxBranchLooks + 2 {
		if _, err := f.s.write(`INSERT INTO workspaces (id,kind,name,title,repo,subdir,base,base_ref,base_commit,branch,root,path,state,
admin_dir,admin_inode,detail,created_by,force,created_at,updated_at,branch_tip,branch_repository,branch_repository_inode)
SELECT ?,kind,name,title,repo,subdir,base,base_ref,base_commit,branch,root,path,state,admin_dir,admin_inode,detail,created_by,force,created_at,updated_at,branch_tip,branch_repository,branch_repository_inode
FROM workspaces WHERE id=?`, fmt.Sprintf("ws_copy%03d", i), w.ID); err != nil {
			t.Fatal(err)
		}
	}
	list, err := f.s.BranchLooks(f.ctx, "/r/.git")
	if err != nil || len(list) != MaxBranchLooks {
		t.Fatalf("looks = %d %v", len(list), err)
	}
	if list[0].ID != fmt.Sprintf("ws_copy%03d", MaxBranchLooks+1) || list[MaxBranchLooks-1].ID != "ws_copy002" {
		t.Fatalf("looks run from %s to %s, not the newest first", list[0].ID, list[MaxBranchLooks-1].ID)
	}
}
