package task

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var commit = strings.Repeat("a", 40)

func withWorktree(in *Delegate) {
	in.Worktree = &WorkspacePlan{Root: "/state/worktrees", Dir: "work", Name: "fix-login", Repo: "/work", Subdir: "pkg", Base: "main",
		BaseRef: "refs/heads/main", Commit: commit}
}

// joining makes a new context work in an existing workspace.
func joining(w *Workspace) func(*Delegate) {
	return func(in *Delegate) { in.Workspace, in.Join = w.Name, w.ID }
}

// A new context records its new workspace with the delegation: the name
// names the branch and, under the root and the repository's directory, the
// path; the session runs in the same subdirectory of the worktree, and a
// repeat names the same workspace. A name or path a live workspace has is
// not given twice. A continued context must match the workspace choice;
// cleanup applies once, after a claim.
func TestWorktreeRecordedWithContext(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "b", withWorktree)
	w := tk.Workspace
	if w == nil || w.State != WorkspacePending || w.Name != "fix-login" || w.Path != "/state/worktrees/work/fix-login" ||
		w.Root != "/state/worktrees" || w.Branch != BranchPrefix+"fix-login" || w.Commit != commit || !strings.HasPrefix(w.ID, "wsp_") {
		t.Fatalf("worktree = %+v", w)
	}
	ses, err := f.s.Session(f.ctx, f.session(tk))
	if err != nil || ses.Cwd != filepath.Join(w.Path, "pkg") {
		t.Fatalf("session cwd = %q %v", ses.Cwd, err)
	}
	if again := f.delegate("k1", "b", withWorktree); again.ContextID != tk.ContextID {
		t.Fatal("a repeated key named another context")
	}
	dup := Delegate{Originator: "orig", Key: "k-dup", Profile: "fake", Brief: "b", Cwd: "/work"}
	withWorktree(&dup)
	if _, _, err := f.s.Delegate(f.ctx, dup); !errors.Is(err, ErrNameTaken) || !errors.Is(err, ErrConflict) {
		t.Fatalf("a taken name: %v", err)
	}
	no, yes := false, true
	for name, edit := range map[string]func(*Delegate){
		"off for a worktree context": func(in *Delegate) { in.WorktreeOption = &no },
		"another base":               func(in *Delegate) { in.Base = "dev" },
		"another workspace":          func(in *Delegate) { in.Workspace = "other" },
		"a new plan":                 withWorktree,
		"a join":                     func(in *Delegate) { in.Join = w.ID },
		"base without a worktree": func(in *Delegate) {
			in.ContextID, in.Profile, in.Cwd, in.WorktreeOption, in.Base = "", "fake", "/work", &no, "main"
		},
		"workspace with a base": func(in *Delegate) {
			in.ContextID, in.Profile, in.Cwd, in.Workspace, in.Join, in.Base = "", "fake", "/work", w.Name, w.ID, "main"
		},
		"workspace not resolved": func(in *Delegate) { in.ContextID, in.Profile, in.Cwd, in.Workspace = "", "fake", "/work", w.Name },
	} {
		in := Delegate{Originator: "orig", Key: "k-" + name, Brief: "b", ContextID: tk.ContextID}
		edit(&in)
		if _, _, err := f.s.Delegate(f.ctx, in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k-on", Brief: "b", ContextID: tk.ContextID, WorktreeOption: &yes, Base: "main",
		Name: "Fix Login"}); err != nil {
		t.Fatalf("matching options: %v", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k-ws", Brief: "b", ContextID: tk.ContextID, Workspace: w.ID}); err != nil {
		t.Fatalf("matching workspace: %v", err)
	}
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 3, "", "", Setup{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a new identity for a ready worktree: %v", err)
	}
	if err := f.s.WorkspaceTrouble(f.ctx, tk.ContextID, "worktree directory missing"); err != nil {
		t.Fatal(err)
	}
	if w, _ := f.s.Workspace(f.ctx, tk.ContextID); w.Detail != "worktree directory missing" {
		t.Fatalf("trouble = %+v", w)
	}
	if err := f.s.WorkspaceTrouble(f.ctx, tk.ContextID, ""); err != nil {
		t.Fatal(err)
	}
	if claimed, _, err := f.s.WorkspaceCleaning(f.ctx, w.ID); err != nil || claimed != nil {
		t.Fatalf("an open context's workspace was claimed: %v %v", claimed, err)
	}
	f.end(tk.ContextID)
	if claimed, _, err := f.s.WorkspaceCleaning(f.ctx, w.ID); err != nil || claimed != nil {
		t.Fatalf("claimed while the session closes: %v %v", claimed, err)
	}
	if err := f.s.MarkClosed(f.ctx, ses.ID); err != nil {
		t.Fatal(err)
	}
	if claimed, _, err := f.s.WorkspaceCleaning(f.ctx, w.ID); err != nil || claimed == nil {
		t.Fatalf("claim = %v %v", claimed, err)
	}
	for range 2 {
		if err := f.s.WorkspaceCleaned(f.ctx, w.ID, WorkspaceKept, "kept: 1 uncommitted file", KeptBranch{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.WorkspaceCleaned(f.ctx, w.ID, WorkspaceRemoved, "", KeptBranch{}); err != nil {
		t.Fatal(err)
	}
	if w, _ := f.s.Workspace(f.ctx, tk.ContextID); w.State != WorkspaceKept || w.Detail != "kept: 1 uncommitted file" {
		t.Fatalf("cleanup applied twice: %+v", w)
	}
}

// end cancels a context's open tasks and closes it; a session whose host
// never started closes at once.
func (f *fixture) end(contextID string) Context {
	f.t.Helper()
	rows, err := f.s.db.Query(`SELECT id FROM tasks WHERE context_id=? AND state NOT IN ('completed','failed','canceled','rejected')`, contextID)
	if err != nil {
		f.t.Fatal(err)
	}
	var open []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		open = append(open, id)
	}
	rows.Close()
	for _, id := range open {
		if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: id, Reason: "done"}); err != nil {
			f.t.Fatal(err)
		}
	}
	c, err := f.s.CloseContext(f.ctx, "", contextID)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func TestWorkspaceShared(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	worker := f.delegate("k1", "work", withWorktree)
	w := worker.Workspace
	var in Delegate
	if err := f.s.WorkspaceReady(f.ctx, worker.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{w.Name, w.ID} {
		if got, err := f.s.FindWorkspace(f.ctx, ref, "orig", false); err != nil || got.ID != w.ID {
			t.Fatalf("find %s = %+v %v", ref, got, err)
		}
	}
	if _, err := f.s.FindWorkspace(f.ctx, w.Name, "stranger", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stranger found the workspace: %v", err)
	}
	if got, err := f.s.FindWorkspace(f.ctx, w.Name, "", true); err != nil || got.ID != w.ID {
		t.Fatalf("the owner did not find it: %+v %v", got, err)
	}
	in = Delegate{Originator: "stranger", Key: "k-stranger", Profile: "fake", Brief: "b", Cwd: "/work"}
	joining(w)(&in)
	if _, _, err := f.s.Delegate(f.ctx, in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stranger joined: %v", err)
	}
	reviewer := f.delegate("k2", "review", joining(w))
	rses, err := f.s.Session(f.ctx, f.session(reviewer))
	if err != nil || reviewer.Workspace.ID != w.ID || rses.Cwd != filepath.Join(w.Path, "pkg") {
		t.Fatalf("reviewer = %+v cwd %q %v", reviewer.Workspace, rses.Cwd, err)
	}
	if c := f.end(worker.ContextID); !c.Closed || fmt.Sprint(c.Workspace.Others) != fmt.Sprint([]string{reviewer.ContextID}) {
		t.Fatalf("closed worker = %+v", c.Workspace)
	}
	if list, err := f.s.WorkspaceCleanups(f.ctx); err != nil || len(list) != 0 {
		t.Fatalf("cleanups while the reviewer is open = %+v %v", list, err)
	}
	if c := f.end(reviewer.ContextID); c.Workspace.Others != nil {
		t.Fatalf("closed reviewer = %+v", c.Workspace)
	}
	if list, err := f.s.WorkspaceCleanups(f.ctx); err != nil || len(list) != 0 {
		t.Fatalf("cleanups while the reviewer's session closes = %+v %v", list, err)
	}
	if err := f.s.MarkClosed(f.ctx, rses.ID); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.WorkspaceCleanups(f.ctx)
	if err != nil || len(list) != 1 || list[0].ID != w.ID {
		t.Fatalf("cleanups = %+v %v", list, err)
	}
	// The claim returns the sessions of every context that used it; a
	// repeated claim returns them again.
	for range 2 {
		claimed, sessions, err := f.s.WorkspaceCleaning(f.ctx, w.ID)
		if err != nil || claimed == nil || len(sessions) != 2 || sessions[1] != rses.ID {
			t.Fatalf("claim = %v %v %v", claimed, sessions, err)
		}
	}
	in = Delegate{Originator: "orig", Key: "k-cleaning", Profile: "fake", Brief: "b", Cwd: "/work"}
	joining(w)(&in)
	if _, _, err := f.s.Delegate(f.ctx, in); !errors.Is(err, ErrConflict) {
		t.Fatalf("joined a workspace being cleaned up: %v", err)
	}
	if err := f.s.WorkspaceCleaned(f.ctx, w.ID, WorkspaceKept, "kept: 1 uncommitted file", KeptBranch{}); err != nil {
		t.Fatal(err)
	}
	f.events(worker.ID, "worktree.kept", "kept: 1 uncommitted file")
	f.events(reviewer.ID, "worktree.kept", "kept: 1 uncommitted file")

	again := f.delegate("k3", "again", joining(w))
	if again.Workspace.State != WorkspaceReady || again.Workspace.Detail != "" {
		t.Fatalf("joined kept workspace = %+v", again.Workspace)
	}
	f.end(again.ContextID)
	if claimed, _, err := f.s.WorkspaceCleaning(f.ctx, w.ID); err != nil || claimed == nil {
		t.Fatalf("claim = %v %v", claimed, err)
	}
	if err := f.s.WorkspaceCleaned(f.ctx, w.ID, WorkspaceRemoved, "removed; branch cuejack/fix-login deleted", KeptBranch{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.FindWorkspace(f.ctx, w.Name, "orig", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a removed workspace's name still names it: %v", err)
	}
	in = Delegate{Originator: "orig", Key: "k-removed", Profile: "fake", Brief: "b", Cwd: "/work", Workspace: w.ID, Join: w.ID}
	if _, _, err := f.s.Delegate(f.ctx, in); !errors.Is(err, ErrConflict) {
		t.Fatalf("joined a removed workspace: %v", err)
	}
	if next := f.delegate("k4", "next", withWorktree); next.Workspace.ID == w.ID || next.Workspace.Name != w.Name {
		t.Fatalf("a removed workspace's name is not free: %+v", next.Workspace)
	}
}

// A workspace name is a slug: lowercase ASCII letters, digits and single
// hyphens, at most 48 characters; derived from a brief's first words, with
// a numeric suffix on a clash.
func TestWorkspaceNames(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Fix Login!": "fix-login", "  --a__b--  ": "a-b", "don't stop": "dont-stop", "Ünïcode 修复 v2": "n-code-v2",
		strings.Repeat("abcdefghij-", 6): "abcdefghij-abcdefghij-abcdefghij-abcdefghij",
	} {
		if got, ok := NormalizeName(in); !ok || got != want {
			t.Errorf("NormalizeName(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "修复", "---"} {
		if got, ok := NormalizeName(in); ok {
			t.Errorf("NormalizeName(%q) = %q", in, got)
		}
	}
	for in, want := range map[string]string{
		"You are a Claude worker on Cuejack. Read AGENTS.md": "you-are-a-claude-worker",
		"Review branch cuejack/fix-login":                    "review-branch-cuejack-fix-login",
		"修复登录":                                               "work",
	} {
		if got := DeriveName(in); got != want {
			t.Errorf("DeriveName(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("a", MaxName)
	if Suffixed("fix", 1) != "fix" || Suffixed("fix", 2) != "fix-2" || Suffixed(long, 12) != strings.Repeat("a", MaxName-3)+"-12" {
		t.Fatal(Suffixed("fix", 2), Suffixed(long, 12))
	}
}

// Adjustments merge into a standing override with a revision; the values
// requested since the last applied revision are pending. The session's answer
// is recorded once per revision. A failed revision is answered but not
// applied: the settings last in effect stay, new turns wait, and the next
// adjustment replaces it, starting from the override last applied.
func TestAdjustRevisions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "b")
	ses := f.session(tk)
	if _, err := f.s.Adjust(f.ctx, "orig", tk.ContextID, Adjustment{Mode: "plan"}); err != nil {
		t.Fatal(err)
	}
	c, err := f.s.Adjust(f.ctx, "orig", tk.ContextID, Adjustment{Model: "b"})
	if err != nil || c.AdjustRevision != 2 || c.Adjust != (Adjustment{Mode: "plan", Model: "b", By: AdjustBy{Mode: AdjustByRequest, Model: AdjustByRequest}}) {
		t.Fatalf("context = %+v %v", c, err)
	}
	if err := f.s.SettingsInEffect(f.ctx, tk.ContextID, map[string]string{"mode": "plan", "model": "b"}, []string{"mode"}, nil); err != nil {
		t.Fatal(err)
	}
	if c.AdjustPending != (Adjustment{Mode: "plan", Model: "b", By: AdjustBy{Mode: AdjustByRequest, Model: AdjustByRequest}}) {
		t.Fatalf("pending = %+v", c.AdjustPending)
	}
	if err := f.s.AdjustAnswered(f.ctx, tk.ContextID, 2, ""); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.Context(f.ctx, tk.ContextID); c.AdjustPending != (Adjustment{}) {
		t.Fatalf("pending after applying = %+v", c.AdjustPending)
	}
	if err := f.s.AdjustAnswered(f.ctx, tk.ContextID, 1, "stale"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Adjust(f.ctx, "orig", tk.ContextID, Adjustment{Effort: "max"}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.AdjustAnswered(f.ctx, tk.ContextID, 3, "thought_level max is not offered"); err != nil {
		t.Fatal(err)
	}
	c, _ = f.s.Context(f.ctx, tk.ContextID)
	if c.AdjustAnswered != 3 || c.AdjustApplied != 2 || !c.AdjustBlocked() || c.AdjustEffective["model"] != "b" ||
		len(c.AdjustUnverified) != 1 || c.AdjustUnverified[0] != "mode" {
		t.Fatalf("context after a failure = %+v", c)
	}
	if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a != nil {
		t.Fatalf("a turn started while the adjustment failed: %+v %v", a, err)
	}
	c, err = f.s.Adjust(f.ctx, "orig", tk.ContextID, Adjustment{Effort: "low"})
	by := AdjustBy{Mode: AdjustByRequest, Model: AdjustByRequest, Effort: AdjustByRequest}
	if err != nil || c.AdjustBlocked() || c.Adjust != (Adjustment{Mode: "plan", Model: "b", Effort: "low", By: by}) ||
		c.AdjustPending != (Adjustment{Effort: "low", By: AdjustBy{Effort: AdjustByRequest}}) {
		t.Fatalf("replacing the failed revision = %+v %v", c, err)
	}
	if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a == nil {
		t.Fatalf("the replaced adjustment still blocks: %v", err)
	}
}

// A session's host-unreachable condition keeps its first time, an
// unchanged report writes nothing, and each start and end is one event on
// the context's latest task. Tasks show it only while not terminal. Every
// close path ends it the same way: MarkClosed, and closing a context whose
// session never started; a closed session never takes it again.
func TestHostUnreachableCondition(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	first := time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC)
	for i, reason := range []string{"lock held", "lock held", "hello: timeout"} {
		if err := f.s.HostUnreachable(f.ctx, ses, reason, first.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	got := f.get(tk.ID).HostUnreachable
	if got == nil || got.Reason != "hello: timeout" || got.Since != Stamp(first) {
		t.Fatalf("task condition = %+v", got)
	}
	if c, _ := f.s.Context(f.ctx, tk.ContextID); c.HostUnreachable == nil {
		t.Fatal("the context lacks the condition")
	}
	if s, _ := f.s.Session(f.ctx, ses); s.Unreachable == nil {
		t.Fatal("the session lacks the condition")
	}
	for range 2 {
		if err := f.s.EndHostCondition(f.ctx, ses, HostAnswered); err != nil {
			t.Fatal(err)
		}
	}
	if f.get(tk.ID).HostUnreachable != nil {
		t.Fatal("the condition survived its end")
	}
	f.events(tk.ID, "host.unreachable", "lock held")
	f.events(tk.ID, "host.unreachable.ended", HostAnswered)

	// MarkClosed ends it, once.
	if err := f.s.HostUnreachable(f.ctx, ses, "lock held", first); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.write(`UPDATE sessions SET state='closing' WHERE id=?`, ses); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.s.MarkClosed(f.ctx, ses); err != nil {
			t.Fatal(err)
		}
	}
	// A closed session never takes the condition again.
	if err := f.s.HostUnreachable(f.ctx, ses, "the host does not serve its link", first); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.s.Session(f.ctx, ses); s.Unreachable != nil || s.State != "closed" {
		t.Fatalf("closed session = %s %+v", s.State, s.Unreachable)
	}
	f.events(tk.ID, "host.unreachable", "lock held", "lock held")
	f.events(tk.ID, "host.unreachable.ended", HostAnswered, "session closed")

	// Closing a context whose session never started ends it, once.
	other := f.delegate("k2", "never started")
	c, err := f.s.Context(f.ctx, other.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.HostUnreachable(f.ctx, c.SessionID, "profile fake is not configured", first); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: other.ID, Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CloseContext(f.ctx, "orig", other.ContextID); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.Context(f.ctx, other.ContextID); c.HostUnreachable != nil {
		t.Fatal("a closed context keeps the condition")
	}
	if s, _ := f.s.Session(f.ctx, c.SessionID); s.State != "closed" || s.Unreachable != nil {
		t.Fatalf("unstarted session = %s %+v", s.State, s.Unreachable)
	}
	f.events(other.ID, "host.unreachable.ended", "session closed")
}

// events checks the details of a task's events of kind, in order.
func (f *fixture) events(taskID, kind string, want ...string) {
	f.t.Helper()
	evs, err := f.s.Events(f.ctx, taskID, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, e := range evs {
		if e.Kind == kind {
			got = append(got, e.Detail)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		f.t.Fatalf("%s events = %q, want %q", kind, got, want)
	}
}

// Also the reply to the revision, a turn without an adjustment, a repeat
// import after a restart and an older revision's record.
func TestAdjustSideEffects(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, s: s, ctx: context.Background(), seq: map[string]int64{}}
	t.Cleanup(func() { f.s.Close() })
	tk := f.delegate("k1", "b")
	ctxOf := func() Context {
		t.Helper()
		c, err := f.s.Context(f.ctx, tk.ContextID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	set := func(effective map[string]string, applied *Applied) Context {
		t.Helper()
		if err := f.s.SettingsInEffect(f.ctx, tk.ContextID, effective, nil, applied); err != nil {
			t.Fatal(err)
		}
		return ctxOf()
	}
	imported := func(rev int64, before, requested, effective map[string]string) Context {
		t.Helper()
		f.observe(ctxOf().SessionID, Observation{Kind: ObsConfig, Settings: &ObservedSettings{Revision: rev, Before: before, Requested: requested, Effective: effective}})
		return ctxOf()
	}
	adjust := func(a Adjustment) int64 {
		t.Helper()
		c, err := f.s.Adjust(f.ctx, "orig", tk.ContextID, a)
		if err != nil {
			t.Fatal(err)
		}
		return c.AdjustRevision
	}
	first := map[string]string{"mode": "acceptEdits", "model": "opus", "thought_level": "high"}
	if c := set(first, nil); len(c.AdjustSideEffects) != 0 {
		t.Fatalf("first report: %v", c.AdjustSideEffects)
	}
	rev := adjust(Adjustment{Model: "sonnet"})
	switched := map[string]string{"mode": "acceptEdits", "model": "sonnet", "thought_level": "xhigh"}
	// The reply answers the revision with the settings now, which a later
	// change already moved: it records no side effect.
	now := map[string]string{"mode": "plan", "model": "sonnet", "thought_level": "xhigh"}
	if c := set(now, &Applied{Revision: rev, Requested: map[string]string{"model": "sonnet"}}); len(c.AdjustSideEffects) != 0 || c.AdjustApplied != rev {
		t.Fatalf("reply: %+v", c)
	}
	c := imported(rev, first, map[string]string{"model": "sonnet"}, switched)
	if len(c.AdjustSideEffects) != 1 || c.AdjustSideEffects["thought_level"] != "model" {
		t.Fatalf("model switch: %+v", c)
	}
	// The ledger is reopened and the same record imported again.
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if f.s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	c = imported(rev, first, map[string]string{"model": "sonnet"}, switched)
	if len(c.AdjustSideEffects) != 1 || c.AdjustSideEffects["thought_level"] != "model" {
		t.Fatalf("imported again: %+v", c)
	}
	if c := set(switched, nil); c.AdjustSideEffects["thought_level"] != "model" {
		t.Fatalf("plain turn: %v", c.AdjustSideEffects)
	}
	older := rev
	rev = adjust(Adjustment{Model: "haiku", Effort: "low"})
	requested := map[string]string{"model": "haiku", "thought_level": "low"}
	set(map[string]string{"mode": "plan", "model": "haiku", "thought_level": "low"}, &Applied{Revision: rev, Requested: requested})
	c = imported(rev, switched, requested, map[string]string{"mode": "plan", "model": "haiku", "thought_level": "low"})
	if len(c.AdjustSideEffects) != 1 || c.AdjustSideEffects["mode"] != "model+thought_level" {
		t.Fatalf("second adjustment: %v", c.AdjustSideEffects)
	}
	if c := imported(older, first, map[string]string{"model": "sonnet"}, switched); c.AdjustSideEffects["mode"] != "model+thought_level" {
		t.Fatalf("an older record replaced a newer one's: %v", c.AdjustSideEffects)
	}
}

// A claim moves the context.
func TestWorkspaceJoinFollowsTheHolder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work", withWorktree)
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Claim(f.ctx, "fork", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.FindWorkspace(f.ctx, "fix-login", "fork", false); err != nil || got.ID != tk.Workspace.ID {
		t.Fatalf("the new holder = %+v %v", got, err)
	}
	if _, err := f.s.FindWorkspace(f.ctx, "fix-login", "orig", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the former holder: %v", err)
	}
}

// An inode above 1<<63 is stored and read as itself.
func TestLargeInodesAreKept(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.removed("k1", KeptBranch{Tip: tipA, Repository: "/r/.git", RepositoryInode: 1 << 63})
	if looks, err := f.s.BranchLooks(f.ctx, "/r/.git"); err != nil || len(looks) != 1 || looks[0].Kept.RepositoryInode != 1<<63 {
		t.Fatalf("looks = %+v %v", looks, err)
	}
	tk := f.delegate("k2", "work", func(in *Delegate) { withWorktree(in); in.Worktree.Name = "large" })
	for range 2 { // a repeat is the same record
		if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/large", math.MaxUint64, "", "", Setup{}); err != nil {
			t.Fatal(err)
		}
	}
	if w, err := f.s.Workspace(f.ctx, tk.ContextID); err != nil || w == nil || w.AdminInode != math.MaxUint64 {
		t.Fatalf("workspace = %+v %v", w, err)
	}
}

// A worktree recorded before ledger step 129 keeps its state and identity,
// with no mark; one recorded now keeps its mark.
func TestAdminMarkStep(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	_, err := db.Exec(`INSERT INTO workspaces(id,kind,name,repo,base,base_commit,branch,root,path,state,admin_dir,admin_inode,created_at,updated_at)
VALUES('ws_old','worktree','old','/work','main',?1,'cuejack/old','/state','/state/old','ready','/work/.git/worktrees/old',7,?2,?2)`, commit, now())
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	w, err := scanWorkspace(s.db.QueryRow(`SELECT ` + workspaceColumns + ` FROM workspaces w WHERE w.id='ws_old'`))
	if err != nil || w.State != WorkspaceReady || w.AdminDir != "/work/.git/worktrees/old" || w.AdminInode != 7 || w.AdminMark != "" {
		t.Fatalf("workspace = %+v %v", w, err)
	}
	f := newFixture(t)
	tk := f.delegate("k1", "work", withWorktree)
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "mark", "", Setup{}); err != nil {
		t.Fatal(err)
	}
	if w, err := f.s.Workspace(f.ctx, tk.ContextID); err != nil || w == nil || w.AdminMark != "mark" {
		t.Fatalf("workspace = %+v %v", w, err)
	}
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "other", "", Setup{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("another mark: %v", err)
	}
}
