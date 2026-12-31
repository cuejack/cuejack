package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

func TestDelegateBranch(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	const who = "pull:orc"
	d := func(in DelegateRequest) (Task, error) {
		in.Originator, in.Profile, in.Cwd = who, "fake", repo
		if in.Brief == "" {
			in.Brief = "work"
		}
		return svc.Delegate(ctx, Agent, in)
	}
	tk, err := d(DelegateRequest{Key: "a", Name: "fix", Branch: "acme/fix/parser"})
	if err != nil || tk.Workspace == nil || tk.Workspace.Branch != "acme/fix/parser" || tk.Workspace.BaseSource != BaseCurrent {
		t.Fatalf("branch: %+v %v", tk.Workspace, err)
	}
	for _, bad := range []string{"-x", "a..b", "acme/fix/", "with space"} {
		if _, err := d(DelegateRequest{Key: "bad" + bad, Branch: bad}); CodeOf(err) != InvalidArgument {
			t.Fatalf("branch %q: %v", bad, err)
		}
	}
	git(t, repo, "branch", "acme/feature/taken")
	if _, err := d(DelegateRequest{Key: "taken", Branch: "acme/feature/taken"}); CodeOf(err) != Conflict ||
		!strings.Contains(err.Error(), `"acme/feature/taken" exists`) || !strings.Contains(err.Error(), "give another branch") {
		t.Fatalf("existing branch: %v", err)
	}
	off := false
	for name, in := range map[string]DelegateRequest{
		"contextId":      {ContextID: tk.ContextID},
		"workspace":      {Workspace: tk.Workspace.ID},
		"worktree false": {Worktree: &off},
		"to":             {To: "someone"},
		"machine":        {Machine: "studio"},
	} {
		in.Key, in.Branch = "refused "+name, "acme/fix/other"
		if _, err := d(in); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "branch names the branch of a new worktree") {
			t.Fatalf("branch with %s: %v", name, err)
		}
	}
}

func TestRepositoryDefaultBase(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	git(t, repo, "branch", "dev")
	dev := commitOn(t, repo, "dev")
	git(t, repo, "update-ref", "refs/remotes/origin/dev", dev)
	main := revParse(t, repo, "main")
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, repo, "worktree", "add", "-q", "-b", "side", linked)
	const who = "pull:orc"
	n := 0
	d := func(cwd string, in DelegateRequest) (Task, error) {
		n++
		in.Originator, in.Profile, in.Cwd, in.Key, in.Brief = who, "fake", cwd, "k"+string(rune('a'+n)), "work"
		return svc.Delegate(ctx, Agent, in)
	}
	base := func(tk Task, err error, ref, commit, source string) {
		t.Helper()
		if err != nil || tk.Workspace == nil || tk.Workspace.Base != ref || tk.Workspace.BaseCommit != commit || tk.Workspace.BaseSource != source {
			t.Fatalf("base: %+v %v; want %s %s %s", tk.Workspace, err, ref, commit, source)
		}
	}
	// No default: the current branch.
	tk, err := d(repo, DelegateRequest{})
	base(tk, err, "main", main, BaseCurrent)
	// Refused: without base, a bad ref, no new worktree. Nothing is set.
	if _, err := d(repo, DelegateRequest{DefaultBase: true}); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "defaultBase needs base") {
		t.Fatalf("defaultBase without base: %v", err)
	}
	if _, err := d(repo, DelegateRequest{DefaultBase: true, Base: "origin/nope"}); CodeOf(err) != InvalidArgument {
		t.Fatalf("bad ref: %v", err)
	}
	off := false
	for _, in := range []DelegateRequest{{ContextID: tk.ContextID}, {Workspace: tk.Workspace.ID}, {Worktree: &off}} {
		in.DefaultBase, in.Base = true, "origin/dev"
		if _, err := d(repo, in); CodeOf(err) != InvalidArgument {
			t.Fatalf("defaultBase with %+v: %v", in, err)
		}
	}
	if list, err := svc.RepoBases(ctx, Owner); err != nil || len(list.RepoBases) != 0 {
		t.Fatalf("after refusals: %+v %v", list, err)
	}
	// A plain base never sets it.
	tk, err = d(repo, DelegateRequest{Base: "dev"})
	base(tk, err, "dev", dev, BaseGiven)
	tk, err = d(repo, DelegateRequest{})
	base(tk, err, "main", main, BaseCurrent)
	// Set by this call, then used from the main checkout and a linked worktree.
	tk, err = d(repo, DelegateRequest{Base: "origin/dev", DefaultBase: true})
	base(tk, err, "origin/dev", dev, BaseSetDefault)
	set := tk
	tk, err = d(filepath.Join(repo, "sub"), DelegateRequest{})
	base(tk, err, "origin/dev", dev, BaseRepoDefault)
	tk, err = d(linked, DelegateRequest{})
	base(tk, err, "origin/dev", dev, BaseRepoDefault)
	// base overrides it; another repository has none.
	tk, err = d(repo, DelegateRequest{Base: "main"})
	base(tk, err, "main", main, BaseGiven)
	tk, err = d(gitRepo(t), DelegateRequest{})
	if err != nil || tk.Workspace.BaseSource != BaseCurrent {
		t.Fatalf("another repository: %+v %v", tk.Workspace, err)
	}
	// A repeat returns the original and does not say the source again.
	again, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Profile: "fake", Cwd: repo, Key: set.Key, Brief: "work", Base: "origin/dev",
		DefaultBase: true})
	if err != nil || again.ID != set.ID || again.Workspace.BaseSource != "" || again.Workspace.Base != "origin/dev" {
		t.Fatalf("repeat: %+v", again.Workspace)
	}
	// The owner lists and clears it; an agent does neither.
	if _, err := svc.RepoBases(ctx, Agent); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent list: %v", err)
	}
	if _, err := svc.ClearRepoBase(ctx, Agent, RepoBaseClearRequest{Path: repo}); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent clear: %v", err)
	}
	list, err := svc.RepoBases(ctx, Owner)
	if err != nil || len(list.RepoBases) != 1 || list.RepoBases[0].Ref != "origin/dev" || list.RepoBases[0].SetBy != who || list.RepoBases[0].SetAt == "" ||
		!strings.HasSuffix(list.RepoBases[0].Repository, "/.git") {
		t.Fatalf("list: %+v %v", list, err)
	}
	if b, err := svc.ClearRepoBase(ctx, Owner, RepoBaseClearRequest{Path: linked}); err != nil || b.Ref != "origin/dev" {
		t.Fatalf("clear: %+v %v", b, err)
	}
	if _, err := svc.ClearRepoBase(ctx, Owner, RepoBaseClearRequest{Path: repo}); CodeOf(err) != NotFound {
		t.Fatalf("clear again: %v", err)
	}
	tk, err = d(repo, DelegateRequest{})
	base(tk, err, "main", main, BaseCurrent)
	// A default whose ref is gone fails with the way out.
	if _, err := d(repo, DelegateRequest{Base: "dev", DefaultBase: true}); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "update-ref", "-d", "refs/heads/dev")
	if _, err := d(repo, DelegateRequest{}); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "the repository default base") {
		t.Fatalf("gone default: %v", err)
	}
}

func TestDirectoryWorkspaceBranch(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	repo := gitRepo(t)
	adopted := filepath.Join(t.TempDir(), "adopted")
	git(t, repo, "worktree", "add", "-q", "-b", "acme/fix/x", adopted)
	const who = "pull:orc"
	off := false
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "a", Profile: "fake", Cwd: adopted, Brief: "work", Worktree: &off})
	if err != nil || tk.Workspace == nil || tk.Workspace.Branch != "acme/fix/x" {
		t.Fatalf("delegate: %+v %v", tk.Workspace, err)
	}
	head := commitOn(t, repo, "acme/fix/x")
	git(t, adopted, "reset", "-q", "--hard", head)
	b := branchesOf(t, svc, who).Branches
	if len(b) != 1 || b[0].Branch != "acme/fix/x" || b[0].Head != head || b[0].HeadFrom != HeadFromDirectory || b[0].HeadUnknown != "" {
		t.Fatalf("branches = %+v", b)
	}
	git(t, adopted, "checkout", "-q", "--detach")
	if b := branchesOf(t, svc, who).Branches; b[0].Branch != "" || b[0].Head != head || b[0].HeadFrom != HeadFromDirectory {
		t.Fatalf("detached = %+v", b)
	}
	// A deleted directory is unknown, never a directory outside git.
	gone := filepath.Join(t.TempDir(), "gone")
	git(t, repo, "worktree", "add", "-q", "-b", "acme/fix/gone", gone)
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:gone", Key: "c", Profile: "fake", Cwd: gone, Brief: "work", Worktree: &off}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	if b := branchesOf(t, svc, "pull:gone").Branches; b[0].HeadUnknown == "" || b[0].HeadFrom != HeadFromDirectory || b[0].Head != "" {
		t.Fatalf("deleted directory = %+v", b)
	}
	plain := t.TempDir()
	other, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:other", Key: "b", Profile: "fake", Cwd: plain, Brief: "work", Worktree: &off})
	if err != nil || other.Workspace.Branch != "" {
		t.Fatalf("plain: %+v %v", other.Workspace, err)
	}
	if b := branchesOf(t, svc, "pull:other").Branches; b[0].Branch != "" || b[0].Head != "" || b[0].HeadFrom != "" || b[0].HeadUnknown != "" {
		t.Fatalf("plain branches = %+v", b)
	}
}

func TestOutsideGitNeedsNoWorktreeRoot(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	plain := t.TempDir()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:orc", Profile: "fake", Cwd: plain, Brief: "notes"})
	if err != nil || tk.Workspace == nil || tk.Workspace.Kind != "directory" || tk.Workspace.Path != plain || tk.Workspace.DirectoryWhy != NotInGit {
		t.Fatalf("outside git: %+v %v", tk.Workspace, err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:orc", Profile: "fake", Cwd: gitRepo(t), Brief: "code"}); CodeOf(err) != Unavailable {
		t.Fatalf("in git without a root: %v", err)
	}
}

// A git checkout that git cannot check: a bad config, and unsafe ownership
// (exit 128).
func TestGitProbeFailureIsNotOutsideGit(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	ctx := context.Background()
	refuse := func(t *testing.T, svc *Service, repo, want string) {
		t.Helper()
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:orc", Profile: "fake", Cwd: repo, Brief: "work"})
		if CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), NotInGit) {
			t.Fatalf("delegate: %+v %v", tk.Workspace, err)
		}
		ws, err := svc.CreateWorkspace(ctx, Agent, WorkspaceCreateRequest{Originator: "pull:orc", Cwd: repo, Name: "probe"})
		if CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), NotInGit) {
			t.Fatalf("workspace create: %+v %v", ws, err)
		}
	}
	t.Run("bad config", func(t *testing.T) {
		svc, _ := open(t)
		svc.SetWorktreeRoot(t.TempDir())
		repo := gitRepo(t)
		if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[broken\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		refuse(t, svc, repo, "bad config line 1")
	})
	t.Run("included config named like the answer", func(t *testing.T) {
		svc, _ := open(t)
		svc.SetWorktreeRoot(t.TempDir())
		repo := gitRepo(t)
		included := filepath.Join(repo, "not a git repository.conf")
		if err := os.WriteFile(included, []byte("[broken\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "config", "include.path", included)
		refuse(t, svc, repo, "bad config line 1")
		// The head reader says it is unknown, never outside git.
		if _, _, unknown, _ := headNow(ctx, &task.Workspace{Kind: task.DirectoryKind, Path: repo}); !strings.Contains(unknown, "bad config") {
			t.Fatalf("headUnknown = %q", unknown)
		}
	})
	t.Run("dubious ownership", func(t *testing.T) {
		svc, _ := open(t)
		svc.SetWorktreeRoot(t.TempDir())
		repo := gitRepo(t)
		real, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		// git answers the repository probe as for a checkout another user owns.
		shim := t.TempDir()
		script := "#!/bin/sh\ncase \" $* \" in\n*' --show-toplevel --show-prefix '*) echo 'fatal: detected dubious ownership in repository' >&2; exit 128;;\nesac\nexec '" +
			real + "' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
		refuse(t, svc, repo, "dubious ownership")
	})
}
