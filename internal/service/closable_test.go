package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// finishedWork delegates in repo and creates its worktree; when idle, its
// report is accepted. extra changes the request.
func finishedWork(t *testing.T, svc *Service, s *task.Store, who, repo, name string, idle bool, extra func(*DelegateRequest)) Task {
	t.Helper()
	ctx := context.Background()
	in := DelegateRequest{Originator: who, Key: name, Profile: "fake", Brief: "Work", Cwd: repo, Name: name}
	if extra != nil {
		extra(&in)
	}
	role := Agent
	if in.Workspace != "" {
		role = Owner // joins another session's workspace
	}
	tk, err := svc.Delegate(ctx, role, in)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil || c.Workspace == nil {
		t.Fatal(c, err)
	}
	if c.Workspace.Kind == task.WorktreeKind && in.Workspace == "" {
		id, _, err := worktree.Ensure(ctx, plan(*c.Workspace))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.WorkspaceReady(ctx, tk.ContextID, id.AdminDir, id.AdminInode, id.AdminMark, "", task.Setup{}); err != nil {
			t.Fatal(err)
		}
	}
	if idle {
		finish(t, s, tk, "succeeded")
		if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: who, TaskIDs: []string{tk.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	return tk
}

func directoryTask(in *DelegateRequest) { off := false; in.Worktree = &off }

// commitIn commits a new file in the checkout at dir.
func commitIn(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "--", name)
	git(t, dir, "commit", "-q", "-m", name)
}

// Each finished workspace is offered with its case, or its entry says why
// not; one accept closes the offered ones and no other.
func TestBranchesViewClosableSummary(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	const who = "pull:orc"
	now := time.Now()
	svc.SetClock(func() time.Time { return now })
	merge := func(repo string, tk Task) { git(t, repo, "merge", "-q", "--ff-only", tk.Workspace.Branch) }
	dirty := func(tk Task) {
		if err := os.WriteFile(filepath.Join(tk.Workspace.Path, "untracked"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{} // by workspace: its case, or its reason
	shared := gitRepo(t)
	add := func(name, c string, change func(repo string, tk Task)) Task {
		t.Helper()
		repo := shared
		if name == "basegone" {
			repo = gitRepo(t)
		}
		tk := finishedWork(t, svc, s, who, repo, name, true, nil)
		change(repo, tk)
		want[tk.Workspace.ID] = c
		return tk
	}
	add("merged", CloseMerged, func(repo string, tk Task) { commitIn(t, tk.Workspace.Path, tk.Workspace.Name); merge(repo, tk) })
	add("same", CloseNoChanges, func(string, Task) {})
	add("ignored", CloseNoChanges, func(repo string, tk Task) {
		if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("out\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tk.Workspace.Path, "out"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	// A reviewer checked out another branch's commit.
	add("review", CloseNoChanges, func(repo string, tk Task) {
		git(t, repo, "branch", "other")
		git(t, tk.Workspace.Path, "checkout", "-q", "--detach", commitOn(t, repo, "other"))
	})
	add("unmerged", KeptNotMerged, func(_ string, tk Task) { commitIn(t, tk.Workspace.Path, tk.Workspace.Name) })
	add("elsewhere", KeptNotMerged, func(_ string, tk Task) {
		git(t, tk.Workspace.Path, "switch", "-q", "-c", "mine")
		commitIn(t, tk.Workspace.Path, tk.Workspace.Name)
	})
	add("stray", KeptNotMerged, func(_ string, tk Task) {
		git(t, tk.Workspace.Path, "checkout", "-q", "--detach")
		commitIn(t, tk.Workspace.Path, tk.Workspace.Name)
	})
	add("untracked", KeptUncommitted, func(_ string, tk Task) { dirty(tk) })
	add("mergeddirty", KeptUncommitted, func(repo string, tk Task) {
		commitIn(t, tk.Workspace.Path, tk.Workspace.Name)
		merge(repo, tk)
		dirty(tk)
	})
	add("basegone", KeptGitError, func(repo string, tk Task) {
		commitIn(t, tk.Workspace.Path, tk.Workspace.Name)
		git(t, repo, "update-ref", "-d", "refs/heads/main")
	})
	// The base was another branch; the work is in the default one.
	other := func(name, c string, change func(repo string, tk Task)) {
		repo := gitRepo(t)
		git(t, repo, "branch", "batch")
		tk := finishedWork(t, svc, s, who, repo, name, true, func(in *DelegateRequest) { in.Base = "batch" })
		commitIn(t, tk.Workspace.Path, name)
		change(repo, tk)
		want[tk.Workspace.ID] = c
	}
	batchGone := func(repo string) { git(t, repo, "branch", "-q", "-D", "batch") }
	other("stacked", CloseMerged, merge)
	other("batchgone", CloseMerged, func(repo string, tk Task) { merge(repo, tk); batchGone(repo) })
	other("ownbranch", CloseMerged, func(repo string, tk Task) {
		git(t, tk.Workspace.Path, "switch", "-q", "-c", "mine")
		commitIn(t, tk.Workspace.Path, "more")
		git(t, repo, "merge", "-q", "--ff-only", "mine")
		batchGone(repo)
	})
	other("nowhere", KeptNotMerged, func(string, Task) {})
	other("nowherebatchgone", KeptGitError, func(repo string, _ Task) { batchGone(repo) })
	add("nohead", KeptHeadUnknown, func(repo string, tk Task) { git(t, repo, "update-ref", "-d", "refs/heads/"+tk.Workspace.Branch) })
	add("nodir", KeptGitError, func(_ string, tk Task) {
		if err := os.Rename(tk.Workspace.Path, tk.Workspace.Path+"-moved"); err != nil {
			t.Fatal(err)
		}
	})
	add("merging", KeptOperation, func(repo string, tk Task) {
		git(t, repo, "branch", "side")
		commitOn(t, repo, "side")
		mergeAutostash(t, tk.Workspace.Path, "side")
	})
	held := add("held", KeptOtherHolder, func(string, Task) {})
	// Another session's context in it.
	finishedWork(t, svc, s, "pull:other", held.Cwd, "guest", true, func(in *DelegateRequest) { in.Workspace = held.Workspace.ID })
	folder := finishedWork(t, svc, s, who, t.TempDir(), "folder", true, directoryTask)
	want[folder.Workspace.ID] = KeptRecent
	busy := finishedWork(t, svc, s, who, shared, "busy", false, nil)

	check := func() *Closable {
		t.Helper()
		page := branchesOf(t, svc, who)
		if len(page.Branches) != len(want)+1 {
			t.Fatalf("%d entries, want %d", len(page.Branches), len(want)+1)
		}
		offered := map[string]string{}
		if page.Closable != nil {
			for _, w := range page.Closable.Workspaces {
				offered[w.WorkspaceID] = w.Case
			}
		}
		for _, b := range page.Branches {
			if b.WorkspaceID == busy.Workspace.ID {
				if b.CloseCheck != nil || offered[b.WorkspaceID] != "" {
					t.Errorf("busy = %+v", b)
				}
				continue
			}
			got := offered[b.WorkspaceID]
			if (got == "") != (b.CloseCheck != nil) {
				t.Errorf("%s: offered %q and %+v", b.Name, got, b.CloseCheck)
			} else if got == "" {
				got = b.CloseCheck.Reason
			}
			if got != want[b.WorkspaceID] {
				t.Errorf("%s: %s, want %s", b.Name, got, want[b.WorkspaceID])
			}
		}
		return page.Closable
	}
	check()
	now = now.Add(23 * time.Hour)
	check()
	now = now.Add(2 * time.Hour)
	want[folder.Workspace.ID] = CloseFolder
	c := check()
	if t.Failed() {
		t.FailNow()
	}
	if len(c.CloseTaskIDs) != 8 {
		t.Fatalf("closable = %+v", c)
	}
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: who, TaskIDs: c.CloseTaskIDs, Close: true}); err != nil {
		t.Fatal(err)
	}
	for id, w := range want {
		if w == CloseMerged || w == CloseNoChanges || w == CloseFolder {
			delete(want, id)
		}
	}
	if c := check(); c != nil {
		t.Fatalf("after close = %+v", c)
	}
}

// mergeAutostash edits sub/f in the worktree at dir and starts a merge of
// branch that puts the edit into its autostash: status then shows nothing.
func mergeAutostash(t *testing.T, dir, branch string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "sub", "f"), []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "merge", "--no-ff", "--no-commit", "--autostash", branch)
	git(t, dir, "rev-parse", "--verify", "MERGE_AUTOSTASH")
}

// Only a new workspace's answer carries the count of idle workspaces, from
// five on.
func TestDelegateCountsIdleWorkspaces(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	const who = "pull:orc"
	var last Task
	for i := range idleLeast {
		if last = finishedWork(t, svc, s, who, t.TempDir(), fmt.Sprint("idle", i), true, directoryTask); last.IdleWorkspaces != 0 {
			t.Fatalf("with %d idle: %d", i, last.IdleWorkspaces)
		}
	}
	for _, c := range []struct {
		name string
		in   DelegateRequest
		want int
	}{
		{"new", DelegateRequest{Originator: who, Profile: "fake", Cwd: t.TempDir()}, idleLeast},
		{"another session's", DelegateRequest{Originator: "pull:other", Profile: "fake", Cwd: t.TempDir()}, 0},
		{"join", DelegateRequest{Originator: who, Profile: "fake", Cwd: last.Cwd, Workspace: last.Workspace.ID}, 0},
		{"continue", DelegateRequest{Originator: who, ContextID: last.ContextID}, 0},
	} {
		c.in.Key, c.in.Brief = c.name, "more"
		tk, err := svc.Delegate(ctx, Agent, c.in)
		// On a loaded machine the count can be late (idleWait): ask again.
		for i := 0; i < 50 && c.want > 0 && err == nil && tk.IdleWorkspaces == 0; i++ {
			c.in.Key = fmt.Sprint(c.name, i)
			tk, err = svc.Delegate(ctx, Agent, c.in)
		}
		if err != nil || tk.IdleWorkspaces != c.want {
			t.Fatalf("%s: %d %v, want %d", c.name, tk.IdleWorkspaces, err, c.want)
		}
	}
}

// Nine worktrees whose git hangs share one bound; every entry stays, with
// what git did not answer unknown.
func TestBranchesViewHasOneGitBound(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	const who = "pull:orc"
	repo := gitRepo(t)
	for i := range branchAtOnce + 1 {
		finishedWork(t, svc, s, who, repo, fmt.Sprint("hung", i), true, nil)
	}
	hook := filepath.Join(t.TempDir(), "hang")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "config", "core.fsmonitor", hook) // git status runs it
	page := branchesOf(t, svc, who)
	if len(page.Branches) != branchAtOnce+1 || page.Closable != nil {
		t.Fatalf("view = %+v", page)
	}
	for _, b := range page.Branches {
		// The view's bound ended the status, not git's own; no later read
		// got more time.
		if b.CloseCheck == nil || b.CloseCheck.Reason != KeptHeadUnknown || !strings.Contains(b.CloseCheck.Detail, "its caller ended") {
			t.Fatalf("%s: %+v", b.Name, b.CloseCheck)
		}
	}
}

// The status names the holder of a finished workspace, and the owner's call
// answers with closeCheck: it closes the ones that can close at that moment
// and says why it kept each other one.
func TestFinishedWorkspaces(t *testing.T) {
	t.Parallel()
	svc, s := openRoster(t, pushFake{seen: map[string]harness.Observation{"orc": {Status: task.StatusIdle}}})
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	const who = "push:orc"
	orc, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: who, Address: json.RawMessage(`{"home":"fixture"}`), Cwd: repo})
	if err != nil {
		t.Fatal(err)
	}
	same := finishedWork(t, svc, s, who, repo, "same", true, nil)
	changed := finishedWork(t, svc, s, who, repo, "changed", true, nil)
	unmerged := finishedWork(t, svc, s, who, repo, "unmerged", true, nil)
	commitIn(t, unmerged.Workspace.Path, "work")
	shared := finishedWork(t, svc, s, who, repo, "shared", true, nil)
	finishedWork(t, svc, s, "pull:other", shared.Cwd, "guest", true, func(in *DelegateRequest) { in.Workspace = shared.Workspace.ID })
	busy := finishedWork(t, svc, s, who, repo, "busy", false, nil)

	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	held := map[string]string{}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			if w.ID != "" {
				held[w.ID] = w.Finished
			}
		}
	}
	// The newest context of the shared one is an originator's without a row.
	for id, want := range map[string]string{same.Workspace.ID: orc.Handle, changed.Workspace.ID: orc.Handle, unmerged.Workspace.ID: orc.Handle, shared.Workspace.ID: FinishedUnlisted, busy.Workspace.ID: ""} {
		if got, ok := held[id]; !ok || got != want {
			t.Errorf("status: %s is finished for %q, want %q", id, got, want)
		}
	}

	in := FinishedRequest{WorkspaceIDs: []string{same.Workspace.ID, changed.Workspace.ID, unmerged.Workspace.ID, shared.Workspace.ID, busy.Workspace.ID}}
	say := func(w FinishedWorkspace) string {
		switch {
		case w.Kept != nil:
			return w.Kept.Reason
		case w.Closed:
			return "closed"
		}
		return w.Case
	}
	got, err := svc.Finished(ctx, Owner, in)
	if err != nil || len(got.Workspaces) != 5 {
		t.Fatal(got, err)
	}
	for i, want := range []string{CloseNoChanges, CloseNoChanges, KeptNotMerged, KeptOtherHolder, KeptOpenTask} {
		if w := got.Workspaces[i]; w.WorkspaceID != in.WorkspaceIDs[i] || say(w) != want || w.Since == "" {
			t.Errorf("%d = %+v, want %q", i, w, want)
		}
	}
	// The owner's list is old at each later close: every one is checked at its turn.
	closeOne := func(tk Task, want string) {
		t.Helper()
		w, err := svc.CloseFinished(ctx, Owner, tk.Workspace.ID)
		if err != nil || say(w) != want {
			t.Errorf("%s = %+v %v, want %q", tk.Workspace.Name, w, err, want)
		}
		if c, err := s.Context(ctx, tk.ContextID); err != nil || c.Closed != (want == "closed") {
			t.Errorf("%s: its context closed %t, %v", tk.Workspace.Name, c.Closed, err)
		}
	}
	file, guest, again := finishedWork(t, svc, s, who, repo, "file", true, nil), finishedWork(t, svc, s, who, repo, "guested", true, nil), finishedWork(t, svc, s, who, repo, "again", true, nil)
	closeOne(same, "closed")
	commitIn(t, changed.Workspace.Path, "late")
	closeOne(changed, KeptNotMerged)
	if err := os.WriteFile(filepath.Join(file.Workspace.Path, "late"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	closeOne(file, KeptUncommitted)
	finishedWork(t, svc, s, "pull:other", guest.Cwd, "late guest", true, func(in *DelegateRequest) { in.Workspace = guest.Workspace.ID })
	closeOne(guest, KeptOtherHolder)
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "more", Brief: "More", ContextID: again.ContextID}); err != nil {
		t.Fatal(err)
	}
	closeOne(again, KeptOpenTask)
	closeOne(same, "closed") // a repeat
	if _, err := svc.Finished(ctx, Agent, in); err == nil {
		t.Error("an agent read as the owner")
	}
	if _, err := svc.CloseFinished(ctx, Agent, unmerged.Workspace.ID); err == nil {
		t.Error("an agent closed as the owner")
	}
	for _, ids := range [][]string{nil, make([]string, task.MaxRoster+1), {"wsp_none"}} {
		if _, err := svc.Finished(ctx, Owner, FinishedRequest{WorkspaceIDs: ids}); err == nil {
			t.Errorf("%d ids: no error", len(ids))
		}
	}
}

// A canceled task without a report is finished work as an accepted one is,
// also when its originator has no row; a cancel that is not confirmed and an
// uncertain turn are not.
func TestCanceledWorkspaceIsFinished(t *testing.T) {
	t.Parallel()
	svc, s := openRoster(t, pushFake{seen: map[string]harness.Observation{"orc": {Status: task.StatusIdle}}})
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	const who = "push:orc"
	cancel := func(tk Task, want string) {
		t.Helper()
		if out, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: who, Reason: "stop"}); err != nil || out.State != want {
			t.Fatal(out.State, err)
		}
	}
	ids := map[string]string{}
	work := func(name string, extra func(*DelegateRequest)) Task {
		tk := finishedWork(t, svc, s, who, repo, name, false, extra)
		ids[tk.Workspace.ID] = name
		return tk
	}
	cancel(work("queued", nil), task.Canceled)
	folder := work("folder", func(in *DelegateRequest) { directoryTask(in); in.Cwd = t.TempDir() })
	cancel(folder, task.Canceled)
	ran := work("ran", nil)
	c, _ := runningTurn(t, s, ran, 0, 1)
	cancel(ran, task.Working)
	if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsStopEvidence, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	asked := work("not confirmed", nil)
	runningTurn(t, s, asked, 0, 1)
	cancel(asked, task.Working)
	lost := work("uncertain", nil)
	c, _ = runningTurn(t, s, lost, 0, 1)
	cancel(lost, task.Working)
	if err := s.Import(ctx, c.SessionID, 1, 2, []task.Observation{{Kind: task.ObsRecovery, Turn: 1, Verdict: task.PhaseUncertain}}); err != nil {
		t.Fatal(err)
	}
	check := func(holder string) {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				name, ok := ids[w.ID]
				if !ok {
					continue
				}
				seen++
				want := holder
				if name == "not confirmed" || name == "uncertain" {
					want = ""
				}
				if w.AtRest != (want != "") || w.Finished != want {
					t.Errorf("%s: at rest %t, finished %q, want %q", name, w.AtRest, w.Finished, want)
				}
			}
		}
		if seen != len(ids) {
			t.Fatalf("%d of %d workspaces", seen, len(ids))
		}
	}
	check(FinishedUnlisted)
	// The originator registers: its workspaces are its own again.
	orc, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: who, Address: json.RawMessage(`{"home":"fixture"}`), Cwd: repo})
	if err != nil {
		t.Fatal(err)
	}
	check(orc.Handle)
}

// The owner closes finished work whose originator has no row.
func TestCloseFinishedWithoutAHolder(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	tk := finishedWork(t, svc, s, "first-run-check", gitRepo(t), "once", false, nil)
	if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "first-run-check", Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Finished(ctx, Owner, FinishedRequest{WorkspaceIDs: []string{tk.Workspace.ID}})
	if err != nil || got.Workspaces[0].Case != CloseNoChanges {
		t.Fatal(got, err)
	}
	if w, err := svc.CloseFinished(ctx, Owner, tk.Workspace.ID); err != nil || !w.Closed {
		t.Fatal(w, err)
	}
}

// A session that is open in a worktree, idle and unknown ones too, keeps it from
// its cleanup, also when it came after the list was read. One that ended, or
// whose process is gone, does not; nor does one in another directory.
func TestOpenSessionKeepsTheWorktree(t *testing.T) {
	t.Parallel()
	svc, s := openRoster(t, pushFake{seen: map[string]harness.Observation{"works": {Status: task.StatusWorking}, "idle": {Status: task.StatusIdle},
		"gone": {Status: task.StatusUnverifiable, ProcessGone: true}, "beside": {Status: task.StatusWorking}, "hidden": {Status: task.StatusIdle}}})
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	for name, keeps := range map[string]bool{"works": true, "idle": true, "unread": true, "below": true, "hidden": true, "stopped": false, "gone": false, "beside": false} {
		who := "push:" + name
		done := finishedWork(t, svc, s, who, repo, "done-"+name, false, nil)
		if _, err := svc.Cancel(ctx, Agent, done.ID, CancelRequest{Originator: who, Reason: "stop"}); err != nil {
			t.Fatal(err)
		}
		in := FinishedRequest{WorkspaceIDs: []string{done.Workspace.ID}}
		if got, err := svc.Finished(ctx, Owner, in); err != nil || got.Workspaces[0].Case != CloseNoChanges {
			t.Fatal(name, got, err)
		}
		// The owner reads the question; a session starts.
		cwd := done.Workspace.Path
		switch name {
		case "beside":
			cwd = repo
		case "below":
			cwd = filepath.Join(cwd, ".hidden")
			if err := os.Mkdir(cwd, 0o700); err != nil { // empty: git does not see it
				t.Fatal(err)
			}
		}
		a, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: who, Address: json.RawMessage(`{"home":"fixture"}`), Cwd: cwd})
		if err != nil {
			t.Fatal(err)
		}
		if name == "hidden" { // on Home only
			if err := s.HideSessions(ctx, []string{a.Handle}, "hidden", false); err != nil {
				t.Fatal(err)
			}
		}
		if name == "stopped" {
			if _, err := s.ForgetAgent(ctx, a.Handle, "it ended"); err != nil {
				t.Fatal(err)
			}
		}
		// The list says it when it is read again.
		if got, err := svc.Finished(ctx, Owner, in); err != nil || (got.Workspaces[0].Kept != nil) != keeps ||
			keeps && *got.Workspaces[0].Kept != (CloseCheck{Reason: KeptSessionOpen, Detail: a.Handle}) {
			t.Errorf("%s: the list says %+v %v", name, got.Workspaces[0], err)
		}
		if w, err := svc.CloseFinished(ctx, Owner, done.Workspace.ID); err != nil || !w.Closed {
			t.Fatal(name, w, err)
		}
		w, err := s.WorkspaceItem(ctx, done.Workspace.ID)
		if err != nil {
			t.Fatal(err)
		}
		p := plan(w.Workspace)
		p.Sessions = svc.OpenSessions
		for _, clean := range []func(context.Context, worktree.Plan) (worktree.Outcome, error){worktree.Preview, worktree.Clean} {
			out, err := clean(ctx, p)
			if err != nil || out.Removed == keeps || keeps && (*out.Kept != worktree.Kept{Refusal: worktree.RefusedSession} || out.Detail != "kept: a session is open in it: "+a.Handle) {
				t.Errorf("%s: %+v %+v %v", name, out, out.Kept, err)
			}
		}
		if _, err := os.Stat(w.Path); (err == nil) != keeps {
			t.Errorf("%s: directory %v", name, err)
		}
	}
}

// bindGap is a push plugin whose observation runs a step first.
type bindGap struct {
	pushFake
	during func()
}

func (p *bindGap) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	if p.during != nil {
		p.during()
	}
	return p.pushFake.Observe(ctx, pass, targets, activity)
}

// An open load that binds its session while the check runs is in the loads or
// in the ledger, never in neither.
func TestOpenLoadBindsDuringTheCheck(t *testing.T) {
	t.Parallel()
	p := &bindGap{pushFake: pushFake{seen: map[string]harness.Observation{"gone": {Status: task.StatusUnverifiable, ProcessGone: true}}}}
	svc, _ := openRoster(t, p, loaderFake{})
	ctx, dir := context.Background(), gitRepo(t)
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:gone", Address: json.RawMessage(`{"home":"fixture"}`), Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	l, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: "mcp-0123456789abcdef", Harness: "load", Process: harness.LoadProcess{Pid: 11, Host: 10, Start: "a", HostStart: "h", Cwd: dir}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.CloseLoad(ctx, Agent, l, true)
	var bind sync.Once
	p.during = func() {
		bind.Do(func() {
			if err := svc.BindLoad(ctx, Agent, l, "load:t1", "", nil, nil); err != nil {
				t.Error(err)
			}
		})
	}
	for _, when := range []string{"while it binds", "bound"} {
		if open, err := svc.openSessions(ctx, dir); err != nil || len(open) != 1 {
			t.Errorf("%s: %v %v", when, open, err)
		}
	}
}

// A report that nobody accepted, a failed one too, keeps the card, also when
// another originator's finished work joined later; a close of its context on
// purpose, or its acceptance, ends that.
func TestUnacceptedReportKeepsTheCard(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	rest := func(id string) bool {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				if w.ID == id {
					return w.AtRest
				}
			}
		}
		t.Fatal("no workspace")
		return false
	}
	for _, outcome := range []string{"failed", "succeeded"} {
		for _, end := range []string{"accepted", "closed"} {
			first := finishedWork(t, svc, s, "one-off", repo, outcome+"-"+end, false, nil)
			finish(t, s, first, outcome)
			finishedWork(t, svc, s, "guest", first.Cwd, "guest-"+outcome+"-"+end, true, func(in *DelegateRequest) { in.Workspace = first.Workspace.ID })
			if rest(first.Workspace.ID) {
				t.Errorf("%s: a report not accepted folds", outcome)
			}
			var err error
			if end == "accepted" {
				_, err = svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "one-off", TaskIDs: []string{first.ID}})
			} else {
				_, err = s.CloseContext(ctx, "one-off", first.ContextID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !rest(first.Workspace.ID) {
				t.Errorf("%s, then %s: not at rest", outcome, end)
			}
		}
	}
}

// What came between the check and the close keeps every context open.
func TestCloseIfUnchanged(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	const who = "pull:orc"
	first := finishedWork(t, svc, s, who, t.TempDir(), "first", true, directoryTask)
	join := func(name, by string, idle bool) Task {
		return finishedWork(t, svc, s, by, first.Cwd, name, idle, func(in *DelegateRequest) { in.Workspace = first.Workspace.ID })
	}
	try := func(want bool, seen ...string) {
		t.Helper()
		if closed, err := s.CloseIfUnchanged(ctx, who, first.Workspace.ID, seen); err != nil || closed != want {
			t.Fatalf("closed %t, %v; want %t", closed, err, want)
		}
		for _, id := range seen {
			if c, err := s.Context(ctx, id); err != nil || c.Closed != want {
				t.Errorf("%s closed %t, %v; want %t", id, c.Closed, err, want)
			}
		}
	}
	second := join("second", who, true)
	try(false, first.ContextID) // another context came
	third := join("third", who, false)
	try(false, first.ContextID, second.ContextID, third.ContextID) // the last has open work
	finish(t, s, third, "succeeded")
	try(false, first.ContextID, second.ContextID, third.ContextID) // its report is not accepted
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: who, TaskIDs: []string{third.ID}}); err != nil {
		t.Fatal(err)
	}
	if closed, err := s.CloseIfUnchanged(ctx, "pull:other", first.Workspace.ID, []string{first.ContextID, second.ContextID, third.ContextID}); err != nil || closed {
		t.Fatal("closed for another holder", err)
	}
	try(true, first.ContextID, second.ContextID, third.ContextID)
}

// A ledger that cannot count the finished workspaces still gives the status.
func TestStatusWithoutFinished(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	finishedWork(t, e.svc, e.store, "pull:lead", t.TempDir(), "notes", true, directoryTask)
	held := func() (out string) {
		t.Helper()
		st, err := e.svc.Status(context.Background(), Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				if w.Name == "notes" {
					out += "notes:" + w.Finished
				}
			}
		}
		return out
	}
	if got := held(); got != "notes:"+e.h["lead"] {
		t.Fatalf("finished = %q", got)
	}
	e.raw("DROP INDEX tasks_context")
	if got := held(); got != "notes:" {
		t.Fatalf("without the count = %q", got)
	}
}
