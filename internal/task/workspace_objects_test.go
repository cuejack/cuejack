package task

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func emptyWorktree(name, title string) *WorkspacePlan {
	return &WorkspacePlan{Title: title, Root: "/state/worktrees", Dir: "work", Name: name, Repo: "/work", Base: "main",
		BaseRef: "refs/heads/main", Commit: commit}
}

func (f *fixture) create(originator, key, name string, plan *WorkspacePlan, edit ...func(*CreateWorkspace)) (Workspace, bool, error) {
	f.t.Helper()
	in := CreateWorkspace{Originator: originator, Key: key, Name: name, Cwd: "/work", Plan: plan}
	for _, e := range edit {
		e(&in)
	}
	return f.s.CreateWorkspace(f.ctx, in)
}

// Repeats by key and without one, other agents, and the driver's cleanup.
func TestWorkspaceCreatedBeforeItsAgents(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	w, dedup, err := f.create("orig", "c1", "登录修复", emptyWorktree("fix-login", "登录修复"))
	if err != nil || dedup || w.State != WorkspacePending || w.Kind != WorktreeKind || w.CreatedBy != "orig" || w.Title != "登录修复" ||
		w.Branch != "cuejack/fix-login" || w.Display() != "登录修复" {
		t.Fatalf("create = %+v %v %v", w, dedup, err)
	}
	if again, dedup, err := f.create("orig", "c1", "登录修复", emptyWorktree("fix-login-2", "登录修复")); err != nil || dedup || again.ID != w.ID {
		t.Fatalf("repeat = %+v %v %v", again, dedup, err)
	}
	if _, _, err := f.create("orig", "c1", "other", emptyWorktree("other", "other")); !errors.Is(err, ErrConflict) {
		t.Fatalf("a key reused for other content: %v", err)
	}
	recent := func(in *CreateWorkspace) { in.Recent = time.Minute }
	k, _, err := f.create("orig", "c2", "keyless", emptyWorktree("keyless", "keyless"), recent)
	if err != nil {
		t.Fatal(err)
	}
	if again, dedup, err := f.create("orig", "c3", "keyless", emptyWorktree("keyless-2", "keyless"), recent); err != nil || !dedup || again.ID != k.ID {
		t.Fatalf("keyless repeat = %+v %v %v", again, dedup, err)
	}
	if got, err := f.s.ExistingWorkspace(f.ctx, CreateWorkspace{Originator: "orig", Key: "c1", Name: "登录修复", Cwd: "/work"}); err != nil || got.ID != w.ID {
		t.Fatalf("existing = %+v %v", got, err)
	}
	if _, _, err := f.create("orig", "c4", "x", emptyWorktree("fix-login", "")); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("a taken name: %v", err)
	}
	if list, err := f.s.WorkspaceCleanups(f.ctx); err != nil || len(list) != 0 {
		t.Fatalf("an empty workspace is a cleanup: %+v %v", list, err)
	}
	for _, ref := range []string{w.ID, w.Name, w.Title} {
		if got, err := f.s.FindWorkspace(f.ctx, ref, "orig", false); err != nil || got.ID != w.ID {
			t.Fatalf("find %s = %+v %v", ref, got, err)
		}
		if _, err := f.s.FindWorkspace(f.ctx, ref, "stranger", false); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a stranger found %s: %v", ref, err)
		}
	}
	if list, err := f.s.Workspaces(f.ctx, "stranger", false, false); err != nil || len(list) != 0 {
		t.Fatalf("stranger's list = %+v %v", list, err)
	}
	if list, err := f.s.Workspaces(f.ctx, "orig", false, false); err != nil || len(list) != 2 || list[1].ID != w.ID || list[1].Used != 0 {
		t.Fatalf("creator's list = %+v %v", list, err)
	}
	if _, err := f.s.CloseWorkspace(f.ctx, CloseWorkspace{ID: w.ID, Originator: "stranger"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stranger closed it: %v", err)
	}
	// Create, then delegate a worker and a reviewer into it.
	worker := f.delegate("w1", "work", func(in *Delegate) { in.Workspace, in.Join, in.Name = w.Title, w.ID, "worker" })
	if worker.Workspace == nil || worker.Workspace.ID != w.ID || worker.Title != "worker" {
		t.Fatalf("worker = %+v %+v", worker, worker.Workspace)
	}
	reviewer := f.delegate("r1", "review", joining(&w))
	if reviewer.Workspace.ID != w.ID {
		t.Fatalf("reviewer = %+v", reviewer.Workspace)
	}
	if _, err := f.s.CloseWorkspace(f.ctx, CloseWorkspace{ID: w.ID, Originator: "orig"}); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("closed while in use: %v", err)
	}
	if list, err := f.s.Workspaces(f.ctx, "orig", false, false); err != nil || len(list[1].Others) != 2 || list[1].Used != 2 {
		t.Fatalf("list in use = %+v %v", list, err)
	}
	// The creator closes the other, empty one; its name is free again.
	closed, err := f.s.CloseWorkspace(f.ctx, CloseWorkspace{ID: k.ID, Originator: "orig"})
	if err != nil || closed.State != WorkspaceClosed || !strings.Contains(closed.Detail, "its creator") {
		t.Fatalf("close empty = %+v %v", closed, err)
	}
	if again, err := f.s.CloseWorkspace(f.ctx, CloseWorkspace{ID: k.ID, Originator: "orig"}); err != nil || again.State != WorkspaceClosed {
		t.Fatalf("close again = %+v %v", again, err)
	}
	if _, _, err := f.create("orig", "c5", "keyless", emptyWorktree("keyless", "")); err != nil {
		t.Fatalf("a closed workspace's name: %v", err)
	}
	if _, err := f.s.FindWorkspace(f.ctx, k.ID, "orig", false); err != nil {
		t.Fatalf("a closed workspace by id: %v", err)
	}
	in := Delegate{Originator: "orig", Key: "late", Profile: "fake", Brief: "b", Cwd: "/work"}
	joining(&closed)(&in)
	if _, _, err := f.s.Delegate(f.ctx, in); !errors.Is(err, ErrConflict) {
		t.Fatalf("joined a closed workspace: %v", err)
	}
}

// A display name more than one live workspace has is ambiguous; the slug
// and the id are not.
func TestWorkspaceDisplayNameAmbiguous(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, _, err := f.create("orig", "a", "评审", emptyWorktree("ws-aaaaaaaa", "评审"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.create("orig", "b", "评审", emptyWorktree("ws-bbbbbbbb", "评审")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.FindWorkspace(f.ctx, "评审", "orig", false); !errors.Is(err, ErrAmbiguous) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("ambiguous: %v", err)
	}
	if got, err := f.s.FindWorkspace(f.ctx, a.Name, "orig", false); err != nil || got.ID != a.ID {
		t.Fatalf("by slug = %+v %v", got, err)
	}
	if got, err := f.s.FindWorkspace(f.ctx, "评审", "stranger", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger = %+v %v", got, err)
	}
	if FallbackName("wsp_0123456789abcdef") != "ws-01234567" {
		t.Fatal(FallbackName("wsp_0123456789abcdef"))
	}
}

// A directory workspace is the directory itself, ready at once: several
// may name one directory, a context works in it, and its cleanup closes
// it, removing nothing.
func TestDirectoryWorkspace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	off := false
	dir := func(name string) func(*Delegate) {
		return func(in *Delegate) {
			in.WorktreeOption = &off
			in.Worktree = &WorkspacePlan{Kind: DirectoryKind, Name: name, Directory: "/work", Repo: "/work"}
		}
	}
	tk := f.delegate("d1", "b", dir("notes"))
	w := tk.Workspace
	if w == nil || w.Kind != DirectoryKind || w.State != WorkspaceReady || w.Path != "/work" || w.Branch != "" || w.Base != "" {
		t.Fatalf("directory = %+v", w)
	}
	ses, err := f.s.Session(f.ctx, f.session(tk))
	if err != nil || ses.Cwd != "/work" {
		t.Fatalf("cwd = %q %v", ses.Cwd, err)
	}
	if other := f.delegate("d2", "b", dir("notes-2")); other.Workspace.Path != "/work" {
		t.Fatalf("second = %+v", other.Workspace)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "d3", Brief: "b", ContextID: tk.ContextID, WorktreeOption: &off}); err != nil {
		t.Fatalf("worktree false matches a directory: %v", err)
	}
	joined := f.delegate("d4", "review", joining(w))
	if joined.Workspace.ID != w.ID {
		t.Fatalf("joined = %+v", joined.Workspace)
	}
	f.end(tk.ContextID)
	f.end(joined.ContextID)
	for _, id := range []string{tk.ContextID, joined.ContextID} {
		c, _ := f.s.Context(f.ctx, id)
		if err := f.s.MarkClosed(f.ctx, c.SessionID); err != nil {
			t.Fatal(err)
		}
	}
	if claimed, _, err := f.s.WorkspaceCleaning(f.ctx, w.ID); err != nil || claimed == nil {
		t.Fatalf("claim = %v %v", claimed, err)
	}
	if err := f.s.WorkspaceCleaned(f.ctx, w.ID, WorkspaceClosed, "closed; the directory stays", KeptBranch{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.Workspace(f.ctx, tk.ContextID); got.State != WorkspaceClosed {
		t.Fatalf("after cleanup = %+v", got)
	}
}

func TestOwnerForcesAKeptWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "b", withWorktree)
	w := tk.Workspace
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
		t.Fatal(err)
	}
	f.end(tk.ContextID)
	if err := f.s.MarkClosed(f.ctx, f.session(tk)); err != nil {
		t.Fatal(err)
	}
	if claimed, _, err := f.s.WorkspaceCleaning(f.ctx, w.ID); err != nil || claimed == nil {
		t.Fatalf("claim = %v %v", claimed, err)
	}
	if err := f.s.WorkspaceCleaned(f.ctx, w.ID, WorkspaceKept, "kept: 1 uncommitted file", KeptBranch{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CloseWorkspace(f.ctx, CloseWorkspace{ID: w.ID, Originator: "orig", Force: true}); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent forced: %v", err)
	}
	if _, err := f.s.CloseWorkspace(f.ctx, CloseWorkspace{ID: w.ID, Owner: true}); !errors.Is(err, ErrWorkspaceKept) {
		t.Fatalf("kept without force: %v", err)
	}
	if got, err := f.s.CloseWorkspace(f.ctx, CloseWorkspace{ID: w.ID, Owner: true, Force: true}); err != nil || !got.Force || got.State != WorkspaceKept {
		t.Fatalf("force = %+v %v", got, err)
	}
	if list, err := f.s.WorkspaceCleanups(f.ctx); err != nil || len(list) != 1 || !list[0].Force {
		t.Fatalf("forced cleanups = %+v %v", list, err)
	}
	if claimed, _, err := f.s.WorkspaceCleaning(f.ctx, w.ID); err != nil || claimed == nil {
		t.Fatalf("forced claim = %v %v", claimed, err)
	}
	if err := f.s.WorkspaceCleaned(f.ctx, w.ID, WorkspaceRemoved, "removed by force", KeptBranch{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.Workspace(f.ctx, tk.ContextID); got.State != WorkspaceRemoved || got.Force {
		t.Fatalf("after force = %+v", got)
	}
}

// A retry with the same key returns the original.
func TestDelegateNameIsTheTaskName(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	named := func(name, title string) func(*Delegate) {
		return func(in *Delegate) { in.Name, in.Title = name, title }
	}
	tk := f.delegate("n1", "b", withWorktree, named("fix-login", ""))
	if tk.Title != "fix-login" {
		t.Fatalf("title = %q", tk.Title)
	}
	if again := f.delegate("n1", "b", withWorktree, named("fix-login", "")); again.ID != tk.ID {
		t.Fatal("a retry made new work")
	}
	both := f.delegate("n2", "b", named("登录", "Login fix"))
	if both.Title != "Login fix" {
		t.Fatalf("title with both = %q", both.Title)
	}
	cont := f.delegate("n3", "more", func(in *Delegate) { in.ContextID, in.Profile, in.Cwd, in.Name = tk.ContextID, "", "", "second pass" })
	if cont.Title != "second pass" {
		t.Fatalf("continued = %q", cont.Title)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "n4", Profile: "fake", Brief: "b", Cwd: "/work", Name: "two\nlines"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a name of two lines: %v", err)
	}
	if ses, err := f.s.Session(f.ctx, f.session(tk)); err != nil || ses.Cwd != filepath.Join(tk.Workspace.Path, "pkg") {
		t.Fatalf("session = %+v %v", ses, err)
	}
}

func TestOwnerCreatedWorkspaceIsForAnyAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	w, _, err := f.create("", "o1", "shared", emptyWorktree("shared", "shared"), func(in *CreateWorkspace) { in.Owner = true })
	if err != nil || w.CreatedBy != "" {
		t.Fatalf("owner's = %+v %v", w, err)
	}
	if _, err := f.s.FindWorkspace(f.ctx, "shared", "anyone", false); err != nil {
		t.Fatalf("an agent did not find it: %v", err)
	}
	if list, err := f.s.Workspaces(f.ctx, "anyone", false, false); err != nil || len(list) != 1 {
		t.Fatalf("agent's list = %+v %v", list, err)
	}
	if _, err := f.s.CloseWorkspace(f.ctx, CloseWorkspace{ID: w.ID, Originator: "anyone"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent closed the owner's: %v", err)
	}
	f.delegate("j1", "b", joining(&w))
	if _, err := f.s.FindWorkspace(f.ctx, "shared", "anyone", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a non-holder found it after use: %v", err)
	}
	if _, _, err := f.create("x", "o1", "shared", emptyWorktree("shared-2", "shared")); err != nil {
		t.Fatalf("another creator's key: %v", err)
	}
}

// Also a retry of a request whose name the rule now refuses.
func TestAgentNameIsCountedInCharacters(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	name := strings.Repeat("𝔸", 65) // 260 bytes
	tk := f.delegate("u1", "b", func(in *Delegate) { in.Name = name })
	if tk.Title != name {
		t.Fatalf("title = %q", tk.Title)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "u2", Profile: "fake", Brief: "b", Cwd: "/work",
		Name: strings.Repeat("𝔸", 81)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("81 characters: %v", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "u3", Profile: "fake", Brief: "b", Cwd: "/work",
		Name: "a name", Title: "two\nlines"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a bad title: %v", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "u4", Profile: "fake", Brief: "b", Cwd: "/work",
		Name: "two\nlines", Title: "A title"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a bad name beside a title: %v", err)
	}
	// A request from before: its name named a workspace (a slug of up to
	// 256 bytes then, never checked as a title).
	old := Delegate{Originator: "orig", Key: "pre", Profile: "fake", Brief: "b", Cwd: "/work", Name: strings.Repeat("x", 250) + "\nslug"}
	pre := f.delegate("pre-seed", "b")
	if _, err := f.s.write(`UPDATE tasks SET request_key='pre',request_digest=? WHERE id=?`, delegateDigest(old), pre.ID); err != nil {
		t.Fatal(err)
	}
	if again, _, err := f.s.Delegate(f.ctx, old); err != nil || again.ID != pre.ID {
		t.Fatalf("retry from before = %+v %v", again, err)
	}
}

// Display is the workspace's display name: its title, else its name.
func (w Workspace) Display() string {
	if w.Title != "" {
		return w.Title
	}
	return w.Name
}
