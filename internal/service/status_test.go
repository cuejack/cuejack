package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// statusAgents maps each agent of a snapshot to its workspace.
func statusAgents(s Status) (map[string]StatusAgent, map[string]StatusWorkspace) {
	agents, places := map[string]StatusAgent{}, map[string]StatusWorkspace{}
	for _, r := range s.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				agents[a.Handle], places[a.Handle] = a, w
			}
		}
	}
	return agents, places
}

func TestDormantRosterAndOpenTasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := pushFake{seen: map[string]harness.Observation{"t1": {Status: task.StatusUnverifiable, Dormant: true, Why: "Not loaded."}}}
	svc, store := openRoster(t, p)
	a, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:t1", Address: json.RawMessage(`{"home":"fixture"}`), Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	check := func(open bool) {
		t.Helper()
		list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
		if err != nil || !handles(list)[a.Handle].Dormant || handles(list)[a.Handle].Status != task.StatusUnverifiable {
			t.Fatal(list, err)
		}
		d, err := svc.Agent(ctx, Owner, AgentRequest{Agent: a.Handle})
		if err != nil || !d.Dormant || d.Status != task.StatusUnverifiable || d.Why != "Not loaded. "+MayStillRun {
			t.Fatal(d, err)
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		agents, _ := statusAgents(st)
		got := agents[a.Handle]
		if !got.Dormant || got.OpenTasks > 0 != open || got.Status != task.StatusUnverifiable || got.Why != d.Why {
			t.Fatal(got)
		}
	}
	check(false)
	tk := delegate(t, svc, "push:t1", "originated")
	check(true)
	if _, err := svc.Cancel(ctx, Owner, tk.ID, CancelRequest{Reason: "fixture done"}); err != nil {
		t.Fatal(err)
	}
	check(false)
	// Assigned peer work also protects the session, even outside the visible window.
	peer, _, err := store.Delegate(ctx, task.Delegate{Originator: "push:other", Key: "peer", Brief: "Synthetic peer task", To: a.Handle, Assignee: a.Handle})
	if err != nil {
		t.Fatal(err)
	}
	check(true)
	if _, err := svc.Cancel(ctx, Owner, peer.ID, CancelRequest{Reason: "fixture done"}); err != nil {
		t.Fatal(err)
	}
	check(false)
	p.seen["t1"] = harness.Observation{Status: task.StatusIdle}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	agents, _ := statusAgents(st)
	if got := agents[a.Handle]; got.Dormant || got.Status != task.StatusIdle {
		t.Fatal(got)
	}
}

// listedFake is a push plugin whose harness proves that a session ended, by a
// list that every load's host gives (agy's lock).
type listedFake struct{ pushFake }

func (listedFake) UnboundLoad() (string, string)      { return "x", "y" }
func (listedFake) LoadAddress(string) json.RawMessage { return nil }
func (listedFake) TakesHome() bool                    { return false }
func (listedFake) Binder(harness.BindOptions) (harness.Binder, error) {
	return nil, harness.ErrRejected
}
func (listedFake) ListsLoad(*harness.Pass, json.RawMessage, harness.LoadProcess) bool { return true }

// endedFake reads every session as ended, and runs meanwhile once while it reads.
type endedFake struct {
	listedFake
	meanwhile *func()
}

func (p endedFake) Observe(_ context.Context, _ *harness.Pass, ts []harness.Target, _ bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range ts {
		out[t.Native] = harness.Observation{Status: task.StatusUnverifiable, Ended: true}
	}
	if f := *p.meanwhile; f != nil {
		*p.meanwhile = nil
		f()
	}
	return out
}

// An end that was read before the session registered again ends nothing: the
// session stays, and so does a message that came to it since.
func TestALateEndLeavesANewRegistration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := endedFake{listedFake{pushFake{}}, new(func())}
	svc, store := openRoster(t, p)
	cwd := t.TempDir()
	join := func(who string) task.Agent {
		t.Helper()
		v, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: who, Address: json.RawMessage(`{"home":"fixture"}`), Cwd: cwd})
		if err != nil {
			t.Fatal(err)
		}
		a, err := store.AgentByHandle(ctx, v.Handle)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.RegisterOriginator(ctx, who, json.RawMessage(`{"home":"fixture"}`)); err != nil {
			t.Fatal(err)
		}
		return a
	}
	from, old := join("push:t2"), join("push:t1")
	var sent task.PeerMessage
	*p.meanwhile = func() {
		join("push:t1")
		var err error
		if sent, _, err = store.Send(ctx, task.SendIn{Key: "once", Sender: from.Handle, To: old.Handle, Recipient: old.Handle, Body: "after the resume"}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(a task.Agent) (state, message string) {
		t.Helper()
		if _, err := svc.observe(ctx, harness.NewPass(), []task.Agent{a}, false); err != nil {
			t.Fatal(err)
		}
		now, err := store.AgentByHandle(ctx, a.Handle)
		if err != nil {
			t.Fatal(err)
		}
		m, err := store.PeerMessageByID(ctx, sent.ID)
		if err != nil {
			t.Fatal(err)
		}
		return now.State, m.State
	}
	if state, message := read(old); state != task.AgentActive || message != task.MessageQueued {
		t.Errorf("the late end: session %s, message %s", state, message)
	}
	now, err := store.AgentByHandle(ctx, old.Handle)
	if err != nil {
		t.Fatal(err)
	}
	if state, message := read(now); state != task.AgentGone || message != task.MessageUndeliverable {
		t.Errorf("an end of the new registration: session %s, message %s", state, message)
	}
}

// A poll of a session that did not change commits nothing, so a reader that
// follows the ledger's commits does not read again.
func TestAPollOfAnIdleSessionCommitsNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	seen := map[string]harness.Observation{"t1": {Status: task.StatusIdle, LastActive: time.Now().Add(-time.Hour)}}
	svc, store := openRoster(t, listedFake{pushFake{hosted: map[string][]string{`{"home":"fixture"}`: {"t1"}}, seen: seen}})
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:t1", Address: json.RawMessage(`{"home":"fixture"}`), Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	commits := func() int64 {
		t.Helper()
		before := store.Commits()
		if _, err := svc.Status(ctx, Owner, StatusRequest{}); err != nil {
			t.Fatal(err)
		}
		return store.Commits() - before
	}
	commits()
	if n := commits(); n != 0 {
		t.Errorf("%d commits for a session that did not change", n)
	}
	seen["t1"] = harness.Observation{Status: task.StatusIdle, LastActive: time.Now()}
	if n := commits(); n == 0 {
		t.Error("a new activity was not recorded")
	}
}

// A session that never had a waiter ends on its plugin's proof, also one that
// joined by its own call; an unknown read never ends it. When its harness lists
// it again it is back under its handle, and a notice that waited is still there.
func TestAListedSessionEndsOnProofAndComesBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const at = `{"home":"fixture"}`
	p := listedFake{pushFake{hosted: map[string][]string{at: {"t1", "t2"}}, seen: map[string]harness.Observation{
		"t1": {Status: task.StatusIdle}, "t2": {Status: task.StatusIdle}}}}
	svc, store := openRoster(t, p)
	joined, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:t1", Address: json.RawMessage(at), Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RegisterOriginator(ctx, "push:t1", json.RawMessage(at)); err != nil {
		t.Fatal(err)
	}
	status := func() map[string]string {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		agents, _ := statusAgents(st)
		out := map[string]string{}
		for _, a := range agents {
			if a.Kind == task.KindExecutor {
				continue
			}
			id := "push:t2"
			if a.Handle == joined.Handle {
				id = "push:t1"
			}
			out[id] = a.Status + " " + a.Handle
		}
		return out
	}
	first := status()
	if first["push:t1"] != task.StatusIdle+" "+joined.Handle || !strings.HasPrefix(first["push:t2"], task.StatusIdle) {
		t.Fatal(first)
	}
	tk := delegate(t, svc, "push:t1", "the work")
	for _, id := range []string{"t1", "t2"} {
		p.seen[id] = harness.Observation{Status: task.StatusUnverifiable, Why: "Not read."}
	}
	if got := status(); !strings.HasPrefix(got["push:t1"], task.StatusUnverifiable) || !strings.HasPrefix(got["push:t2"], task.StatusUnverifiable) {
		t.Fatal("an unknown read ended a session", got)
	}
	p.hosted[at] = nil
	for _, id := range []string{"t1", "t2"} {
		p.seen[id] = harness.Observation{Status: task.StatusUnverifiable, Ended: true, Why: "Closed."}
	}
	for range 2 {
		if got := status(); !strings.HasPrefix(got["push:t1"], task.StatusStopped) || !strings.HasPrefix(got["push:t2"], task.StatusStopped) {
			t.Fatal("the proof of an end did not end them", got)
		}
	}
	if holder, err := store.Holder(ctx, task.Scope{TaskID: tk.ID}); err != nil || holder != "push:t1" {
		t.Fatal("the task moved", holder, err)
	}
	p.hosted[at] = []string{"t1", "t2"}
	for _, id := range []string{"t1", "t2"} {
		p.seen[id] = harness.Observation{Status: task.StatusIdle}
	}
	if got := status(); got["push:t1"] != first["push:t1"] || got["push:t2"] != first["push:t2"] {
		t.Fatal("a session that is listed again is not back", got, first)
	}
}

// The owner's snapshot covers the whole machine: every originator's tasks,
// worktree and local workspaces under their repository, attached sessions
// (unverifiable marked, stopped kept for 24 hours), pending approvals
// with their options and the attention counts. Closed contexts show only
// on request. The agent socket is refused.
func TestStatusShowsTheMachine(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	repo := gitRepo(t)
	plain := t.TempDir()
	inWorktree, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: "k1", Profile: "fake",
		Brief: "\n  Review the parser change and report\nDetails follow.", Cwd: repo, Name: "parser"})
	if err != nil {
		t.Fatal(err)
	}
	local := delegate(t, svc, "pull:b", "k2")
	approval := askApproval(t, store, local)
	ended := delegate(t, svc, "pull:b", "k3")
	if _, err := svc.Cancel(ctx, Owner, ended.ID, CancelRequest{Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Close(ctx, Owner, ended.ContextID, OriginatorRequest{}); err != nil {
		t.Fatal(err)
	}
	for _, w := range []WaiterRequest{{Originator: "pull:s1", Waiter: "w", Cwd: repo}, {Originator: "pull:s2", Waiter: "w", Cwd: plain}} {
		if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.ReleaseWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "w"}); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Status(ctx, Agent, StatusRequest{}); CodeOf(err) != PermissionDenied {
		t.Fatal("an agent read the status", err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	agents, places := statusAgents(st)
	var executor, session, other StatusAgent
	for _, a := range agents {
		switch {
		case a.ContextID == inWorktree.ContextID:
			executor = a
		case a.ContextID == local.ContextID:
			other = a
		case a.Kind == task.KindSession && a.Status != task.StatusStopped:
			session = a
		}
	}
	if len(agents) != 4 || executor.Handle == "" || other.Handle == "" || session.Handle == "" {
		t.Fatal("not the open executors and the live session", agents)
	}
	// The worktree: the ledger's workspace record, used by its executor.
	w := places[executor.Handle]
	if w.Kind != WorkspaceWorktree || w.Name != "parser" || w.Branch != "cuejack/parser" || w.State != task.WorkspacePending ||
		len(w.UsedBy) != 1 || w.UsedBy[0] != executor.Handle {
		t.Fatal(w)
	}
	if len(executor.Tasks) != 1 || executor.Tasks[0].TaskID != inWorktree.ID || executor.Tasks[0].State != task.Submitted ||
		executor.Tasks[0].Title != "parser" || executor.Profile != "fake" || executor.Provider != "claude" {
		t.Fatal(executor)
	}
	// The session works in the main checkout: a local workspace with its
	// branch, in the same repository as the worktree.
	sw := places[session.Handle]
	if sw.Kind != WorkspaceLocal || sw.Path != repo || sw.Branch != "main" || session.Status != task.StatusUnverifiable ||
		!strings.HasSuffix(session.Why, MayStillRun) {
		t.Fatal(sw, session)
	}
	var repository StatusRepository
	for _, r := range st.Repositories {
		for _, x := range r.Workspaces {
			if x.Path == repo {
				repository = r
			}
		}
	}
	if len(repository.Workspaces) != 2 || repository.Workspaces[0].Kind != WorkspaceWorktree || filepath.Base(repository.Repository) != ".git" {
		t.Fatal("the worktree and the checkout do not share their repository", repository)
	}
	// Another originator's executor without a worktree: its directory
	// workspace.
	if ow := places[other.Handle]; ow.Kind != WorkspaceDirectory || ow.ID == "" || len(other.Tasks) != 1 || other.Tasks[0].TaskID != local.ID ||
		other.Tasks[0].State != task.InputRequired || other.Tasks[0].Reason != task.ReasonApproval {
		t.Fatal(ow, other)
	}
	if len(st.Approvals) != 1 {
		t.Fatal(st.Approvals)
	}
	if a := st.Approvals[0]; a.ID != approval || a.TaskID != local.ID || a.Agent != other.Handle || len(a.Options) != 5 || a.Options[0].ID != "allow" ||
		a.Options[0].Kind != "allow_once" {
		t.Fatal(a)
	}
	if st.Attention != (StatusAttention{Approvals: 1}) || st.Revision == "" {
		t.Fatal(st.Attention, st.Revision)
	}
	// Closed contexts on request: the canceled task's executor, marked.
	all, err := svc.Status(ctx, Owner, StatusRequest{Closed: true})
	if err != nil {
		t.Fatal(err)
	}
	agents, _ = statusAgents(all)
	found := false
	for _, a := range agents {
		if a.ContextID == ended.ContextID {
			found = a.Closed && a.Status == task.StatusGone && len(a.Tasks) == 1 && a.Tasks[0].State == task.Canceled
		}
		if a.Kind == task.KindSession && a.Handle != session.Handle && a.Status != task.StatusStopped {
			t.Fatal("an unexpected session is shown", a)
		}
	}
	if !found || all.Revision == st.Revision {
		t.Fatal("the closed context is not shown with closed", agents)
	}
}

func TestStatusShowsEffectiveSettings(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: "k1", Profile: "fake", Model: "small",
		Brief: "fixture", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	executor := func() (StatusAgent, string) {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		agents, _ := statusAgents(st)
		for _, a := range agents {
			if a.ContextID == tk.ContextID {
				return a, st.Revision
			}
		}
		t.Fatal("no executor", agents)
		return StatusAgent{}, ""
	}
	a, rev := executor()
	if a.Model != "small" || a.Effort != "" {
		t.Fatalf("requested: %+v", a)
	}
	if _, again := executor(); again != rev {
		t.Fatal("the revision moved without a change")
	}
	if err := store.SettingsInEffect(ctx, tk.ContextID, map[string]string{"model": "big", "thought_level": "high", "mode": "plan"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	a, moved := executor()
	if a.Model != "big" || a.Effort != "high" || a.Mode != "plan" || moved == rev {
		t.Fatalf("in effect: %+v (revision moved: %v)", a, moved != rev)
	}
	if _, again := executor(); again != moved {
		t.Fatal("the revision moved without a change")
	}
}

func TestDelegateTitle(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	first, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: "k1", Profile: "fake", Brief: "You are a worker.\nFix the parser.",
		Title: "  Fix the parser ", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil || first.Title != "Fix the parser" {
		t.Fatal(first, err)
	}
	next, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: "k2", ContextID: first.ContextID, Brief: "Round 2.\nFix the findings.",
		Title: "Fix the review findings"})
	if err != nil || next.Title != "Fix the review findings" {
		t.Fatal(next, err)
	}
	plain, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: "k3", ContextID: first.ContextID, Brief: "Round 3.\nCheck it."})
	if err != nil || plain.Title != "" {
		t.Fatal(plain, err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: "k1", Profile: "fake", Brief: "You are a worker.\nFix the parser.",
		Title: "Another title", Cwd: first.Cwd, Worktree: new(bool)}); CodeOf(err) != Conflict {
		t.Fatal("a changed title did not conflict", err)
	}
	for _, bad := range []string{"two\nlines", strings.Repeat("é", task.MaxTitle+1), "tab\there"} {
		if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: "bad", ContextID: first.ContextID, Brief: "b", Title: bad}); CodeOf(err) != InvalidArgument ||
			!strings.Contains(err.Error(), fmt.Sprintf("The title has %d characters. A title is one line of at most %d characters", utf8.RuneCountInString(bad), task.MaxTitle)) {
			t.Fatalf("title %q: %v", bad, err)
		}
	}
	long := strings.Repeat("é", task.MaxTitle)
	if tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: "long", ContextID: first.ContextID, Brief: "b", Title: long}); err != nil || tk.Title != long {
		t.Fatalf("a title at the bound: %v", err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	agents, _ := statusAgents(st)
	for _, a := range agents {
		for _, x := range a.Tasks {
			titles[x.TaskID] = x.Title
		}
	}
	if titles[first.ID] != "Fix the parser" || titles[next.ID] != "Fix the review findings" || titles[plain.ID] != "Round 3." {
		t.Fatal(titles)
	}
}

// A waiting status read returns when a task changes or the roster changes
// (a session appears, an MCP era is seen), well before the periodic
// rebuild; without a change it returns the same revision at the end of
// its wait.
func TestStatusWakesOnChange(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	first := delegate(t, svc, "pull:a", "k1")
	for _, change := range []struct {
		name string
		do   func() error
	}{
		{"task", func() error {
			_, err := svc.Cancel(ctx, Owner, first.ID, CancelRequest{Reason: "not needed"})
			return err
		}},
		{"session", func() error {
			_, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w", Cwd: t.TempDir()})
			return err
		}},
		{"mcp era", func() error {
			_, err := svc.RecordMCP(ctx, Agent, MCPRequest{Originator: "pull:s1", Era: EraModern})
			return err
		}},
	} {
		before, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		errs := make(chan error, 1)
		go func() {
			time.Sleep(300 * time.Millisecond)
			errs <- change.do()
		}()
		start := time.Now()
		after, err := svc.Status(ctx, Owner, StatusRequest{Since: before.Revision, Wait: 20 * time.Second})
		if err != nil || <-errs != nil {
			t.Fatal(change.name, err)
		}
		if after.Revision == before.Revision || time.Since(start) >= statusRebuild {
			t.Fatalf("%s: revision %s after %v", change.name, after.Revision, time.Since(start))
		}
	}
	now, _ := svc.Status(ctx, Owner, StatusRequest{})
	start := time.Now()
	same, err := svc.Status(ctx, Owner, StatusRequest{Since: now.Revision, Wait: 600 * time.Millisecond})
	if err != nil || same.Revision != now.Revision || time.Since(start) < 600*time.Millisecond {
		t.Fatal("an unchanged snapshot did not wait", err, time.Since(start))
	}
	if _, err := svc.Status(ctx, Owner, StatusRequest{Wait: 31 * time.Second}); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
}

// A streaming executor does not wake a waiting status read: activity lines
// stay out of the mark and the revision. A rebuild still refreshes the
// latest line the snapshot carries.
func TestStatusIgnoresActivityLines(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	svc.SetWaits(Waits{StatusRebuild: 200 * time.Millisecond})
	ctx := context.Background()
	tk := delegate(t, svc, "pull:a", "k1")
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if err := store.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	before, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	streamed := make(chan error, 1)
	go func() {
		seq := int64(1)
		defer func() { close(streamed) }()
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			seq++
			obs := task.Observation{Seq: seq, Kind: task.ObsActivity, AttemptID: a.ID, Line: fmt.Sprintf("message: part %d", seq)}
			if err := store.Import(ctx, c.SessionID, seq-1, seq, []task.Observation{obs}); err != nil {
				streamed <- err
				return
			}
		}
	}()
	start := time.Now()
	after, err := svc.Status(ctx, Owner, StatusRequest{Since: before.Revision, Wait: time.Second})
	close(stop)
	if e := <-streamed; e != nil {
		t.Fatal(e)
	}
	if err != nil || after.Revision != before.Revision || time.Since(start) < time.Second {
		t.Fatal("activity lines ended the wait", err, time.Since(start))
	}
	agents, _ := statusAgents(after)
	for _, ag := range agents {
		if ag.ContextID == tk.ContextID && (ag.Tasks[0].Activity == nil || !strings.HasPrefix(ag.Tasks[0].Activity.Text, "message: part")) {
			t.Fatal("the rebuild did not refresh the latest line", ag.Tasks[0])
		}
	}
}

// What the ledger does not record is seen by the periodic rebuild: a
// waiter that falls silent turns its session unverifiable, and a session
// renamed in its harness shows its new name. A name is read live while a
// snapshot is built (only for a session seen now), so no ledger mark could
// see it first.
func TestStatusRebuildSeesSilenceAndNames(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	names := &sync.Map{}
	reg, err := newRegistry(pullFake{names: names})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(store, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	svc.SetWaits(Waits{StatusRebuild: 200 * time.Millisecond})
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s1", Waiter: "w", Seq: 1, Activity: json.RawMessage(`{"running":false}`)}); err != nil {
		t.Fatal(err)
	}
	session := func(st Status) StatusAgent {
		agents, _ := statusAgents(st)
		for _, a := range agents {
			return a
		}
		t.Fatal("no session", st)
		return StatusAgent{}
	}
	before, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || session(before).Status != task.StatusIdle {
		t.Fatal(before, err)
	}
	// during runs a change while a status read waits on before, and returns
	// what the read returned once the rebuild saw it.
	during := func(before Status, change func()) Status {
		t.Helper()
		go func() {
			time.Sleep(300 * time.Millisecond)
			change()
		}()
		start := time.Now()
		after, err := svc.Status(ctx, Owner, StatusRequest{Since: before.Revision, Wait: 5 * time.Second})
		if took := time.Since(start); err != nil || took < 300*time.Millisecond || took > 2*time.Second {
			t.Fatal(err, took)
		}
		return after
	}
	named := during(before, func() { names.Store("s1", harness.Name{Text: "Fix the parser", Source: harness.NameAuto}) })
	if a := session(named); a.Name != "Fix the parser" || a.Source != harness.NameAuto {
		t.Fatal("a new name was not seen", a)
	}
	named = during(named, func() { names.Store("s1", "renamed") })
	if a := session(named); a.Name != "renamed" || a.Source != harness.NameUser {
		t.Fatal("a rename was not seen", a)
	}
	// Silent for two minutes: nothing in the ledger changes but time.
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
	silent := during(named, func() {
		if _, err := db.Exec(`UPDATE originators SET seen_at=? WHERE id='pull:s1'`, old); err != nil {
			t.Error(err)
		}
	})
	if session(silent).Status != task.StatusUnverifiable {
		t.Fatal("a silent waiter was not seen", session(silent))
	}
}

// A status read records as removed a kept workspace whose directory and
// branch no longer exist, and no longer shows it; one whose branch remains
// stays kept and shown.
func TestStatusRecordsVanishedWorkspaces(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	repo := gitRepo(t)
	ids := map[string]string{}
	for _, name := range []string{"gone", "stays"} {
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: name, Profile: "fake", Brief: "b", Cwd: repo, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Cancel(ctx, Owner, tk.ID, CancelRequest{Reason: "not needed"}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Close(ctx, Owner, tk.ContextID, OriginatorRequest{}); err != nil {
			t.Fatal(err)
		}
		ids[name] = tk.Workspace.ID
		if claimed, _, err := store.WorkspaceCleaning(ctx, tk.Workspace.ID); err != nil || claimed == nil {
			t.Fatal(claimed, err)
		}
		if err := store.WorkspaceCleaned(ctx, tk.Workspace.ID, task.WorkspaceKept, "kept: 1 uncommitted file", task.KeptBranch{}); err != nil {
			t.Fatal(err)
		}
	}
	// Neither directory exists (no driver created them); only one branch.
	git(t, repo, "branch", "cuejack/stays")
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]string{}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			shown[w.Name] = w.State
		}
	}
	if _, ok := shown["gone"]; ok || shown["stays"] != task.WorkspaceKept {
		t.Fatal(shown)
	}
	all, err := store.StatusWorkspaces(ctx, []string{ids["gone"], ids["stays"]})
	if err != nil {
		t.Fatal(err)
	}
	seq := map[string]int64{}
	for _, w := range all {
		if w.ID == ids["gone"] && (w.State != task.WorkspaceRemoved || w.Detail != task.VanishedDetail) {
			t.Fatal(w)
		}
		seq[w.ID] = w.Seq
	}
	// Seq is creation order and stays when an older workspace is removed.
	if seq[ids["gone"]] <= 0 || seq[ids["stays"]] <= seq[ids["gone"]] {
		t.Fatalf("seq: %v", seq)
	}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			if w.Name == "stays" && w.Seq != seq[ids["stays"]] {
				t.Fatalf("snapshot seq %d, ledger %d", w.Seq, seq[ids["stays"]])
			}
		}
	}
}

// keepWorkspace delegates into a new workspace named name from cwd, then
// records it kept, as a cleanup that found work would; ready, when set,
// first creates its worktree with git and records its admin directory.
func keepWorkspace(t *testing.T, svc *Service, store *task.Store, cwd, name string, ready bool) Task {
	t.Helper()
	ctx := context.Background()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: name, Profile: "fake", Brief: "b", Cwd: cwd, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	if ready {
		git(t, cwd, "worktree", "add", "-q", "-b", tk.Workspace.Branch, tk.Workspace.Path)
		out, err := exec.Command("git", "-C", tk.Workspace.Path, "rev-parse", "--path-format=absolute", "--git-dir").Output()
		if err != nil {
			t.Fatal(err)
		}
		admin, _ := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
		if err := store.WorkspaceReady(ctx, tk.ContextID, admin, 2, "", "", task.Setup{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Cancel(ctx, Owner, tk.ID, CancelRequest{Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Close(ctx, Owner, tk.ContextID, OriginatorRequest{}); err != nil {
		t.Fatal(err)
	}
	if claimed, _, err := store.WorkspaceCleaning(ctx, tk.Workspace.ID); err != nil || claimed == nil {
		t.Fatal(claimed, err)
	}
	if err := store.WorkspaceCleaned(ctx, tk.Workspace.ID, task.WorkspaceKept, "kept: 1 uncommitted file", task.KeptBranch{}); err != nil {
		t.Fatal(err)
	}
	return tk
}

// shownWorkspaces maps the names of the worktrees a status read shows to
// their states.
func shownWorkspaces(t *testing.T, svc *Service) map[string]string {
	t.Helper()
	st, err := svc.Status(context.Background(), Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]string{}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			if w.Kind == WorkspaceWorktree {
				shown[w.Name] = w.State
			}
		}
	}
	return shown
}

// A status read records nothing when it cannot prove the branch gone: a
// repository moved after its workspace's directory went, or a linked
// checkout the work was delegated from removed while the main repository
// still holds the branch. Once the branch is deleted from the repository
// that owns it, the read records the workspace removed.
func TestStatusKeepsWorkspacesItCannotJudge(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	moving := gitRepo(t)
	keepWorkspace(t, svc, store, moving, "moved", false)
	git(t, moving, "branch", "cuejack/moved")
	if err := os.Rename(moving, moving+"-moved"); err != nil {
		t.Fatal(err)
	}
	main := gitRepo(t)
	source := filepath.Join(t.TempDir(), "source")
	git(t, main, "worktree", "add", "-q", "-b", "source", source)
	linked := keepWorkspace(t, svc, store, source, "linked", true)
	git(t, main, "worktree", "remove", "--force", linked.Workspace.Path)
	git(t, main, "worktree", "remove", "--force", source)
	if shown := shownWorkspaces(t, svc); shown["moved"] != task.WorkspaceKept || shown["linked"] != task.WorkspaceKept {
		t.Fatal("a workspace whose branch may live on was recorded removed", shown)
	}
	git(t, main, "branch", "-D", "cuejack/linked")
	if shown := shownWorkspaces(t, svc); shown["moved"] != task.WorkspaceKept {
		t.Fatal(shown)
	} else if _, ok := shown["linked"]; ok {
		t.Fatal("the branch is gone from the repository that owns it, but the workspace is still shown", shown)
	}
}

func TestWorkspaceTitleKeepsItsFirstTask(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	first, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:first", Key: "first", Profile: "fake", Cwd: gitRepo(t), Name: "parser", Title: "First task title", Brief: "First brief"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Cancel(ctx, Owner, first.ID, CancelRequest{Reason: "synthetic test"}); err != nil {
		t.Fatal(err)
	}
	for i := range 7 {
		next, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:first", Key: fmt.Sprint(i), ContextID: first.ContextID, Title: "Later title", Brief: "Later brief"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Cancel(ctx, Owner, next.ID, CancelRequest{Reason: "synthetic test"}); err != nil {
			t.Fatal(err)
		}
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, places := statusAgents(st)
	found := false
	for _, ws := range places {
		if ws.Name == "parser" {
			found = true
			if ws.Title != "First task title" {
				t.Fatal(ws)
			}
			for _, a := range ws.Agents {
				for _, tk := range a.Tasks {
					if tk.TaskID == first.ID {
						t.Fatal("first task should be outside the task window")
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("workspace missing")
	}
}

func TestStatusSamePathWorkspaces(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	repo := gitRepo(t)
	off := false
	_, err := svc.Delegate(t.Context(), Agent, DelegateRequest{Originator: "pull:owner", Key: "review", Profile: "fake", Brief: "Directory task", Cwd: repo, Name: "Directory executor", Worktree: &off})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RegisterWaiter(t.Context(), Agent, WaiterRequest{Originator: "pull:attached", Waiter: "w", Cwd: repo}); err != nil {
		t.Fatal(err)
	}
	s, err := svc.Status(t.Context(), Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	counts, agents := map[string]int{}, 0
	for _, r := range s.Repositories {
		for _, w := range r.Workspaces {
			counts[w.Path]++
			if w.Path == repo {
				agents = len(w.Agents)
			}
			for _, a := range w.Agents {
				if a.Kind == "executor" && (a.RecordedName != (task.RecordedName{}) || a.Profile != "fake" || a.Harness != "claude") {
					// The status carries the recorded name, none here: paired
					// machines resolve from it.
					t.Fatalf("pre-dispatch unnamed executor contract: %+v", a)
				}
			}
			t.Logf("kind=%s id=%s path=%s agents=%v", w.Kind, w.ID, w.Path, w.Agents)
		}
	}
	// One directory is one node: the attached session joins the directory
	// workspace record at its checkout.
	if counts[repo] != 1 || agents != 2 {
		t.Fatalf("expected one workspace identity with both agents at %s: %s", repo, raw)
	}
}

func TestStatusShowsLastSeen(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	tk := delegate(t, svc, "pull:a", "k1")
	start := time.Now().Add(-time.Second)
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var session, executor *StatusAgent
	agents, _ := statusAgents(st)
	for _, a := range agents {
		switch a.Kind {
		case task.KindSession:
			session = &a
		case task.KindExecutor:
			executor = &a
		}
	}
	if session == nil || executor == nil {
		t.Fatalf("want a session and the executor of %s: %+v", tk.ID, agents)
	}
	if at, err := time.Parse(time.RFC3339, session.LastSeen); err != nil || at.Before(start.Truncate(time.Second)) || at.After(time.Now()) {
		t.Fatalf("session lastSeen = %q, want the registration or a later poll", session.LastSeen)
	}
	if executor.LastSeen != "" {
		t.Fatalf("an executor has no lastSeen, got %q", executor.LastSeen)
	}
	sent := st.Revision
	st.Revision = "" // as when the service hashed it
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for k := range w.Agents {
				if w.Agents[k].Handle == session.Handle {
					w.Agents[k].LastSeen = "2030-01-01T00:00:00Z"
				}
			}
		}
	}
	if agents, _ := statusAgents(st); agents[session.Handle].LastSeen != "2030-01-01T00:00:00Z" || mustRevision(t, st) != sent {
		t.Fatal("a session's moved lastSeen changed the revision")
	}
}

func TestLastSeenIsTheLatestRecordedSighting(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 10, 16, 11, 13, 40, 0, time.UTC)
	stamp := func(d time.Duration) string { return t0.Add(d).Format(time.RFC3339Nano) }
	for _, c := range []struct {
		name string
		a    task.Agent
		o    harness.Observation
		use  *MCPUse
		want string
	}{
		{"nothing", task.Agent{}, harness.Observation{}, nil, ""},
		{"registration", task.Agent{CreatedAt: stamp(0)}, harness.Observation{}, nil, "2026-10-16T11:13:40Z"},
		{"waiter poll", task.Agent{CreatedAt: stamp(0), SeenAt: stamp(time.Hour)}, harness.Observation{}, nil, "2026-10-16T12:13:40Z"},
		{"tool call", task.Agent{CreatedAt: stamp(0)}, harness.Observation{}, &MCPUse{SeenAt: stamp(2 * time.Hour)}, "2026-10-16T13:13:40Z"},
		{"activity", task.Agent{CreatedAt: stamp(0), SeenAt: "bad"}, harness.Observation{LastActive: t0.Add(3 * time.Hour)}, nil, "2026-10-16T14:13:40Z"},
	} {
		if got := lastSeen(c.a, c.o, c.use); got != c.want {
			t.Errorf("%s: lastSeen = %q, want %q", c.name, got, c.want)
		}
	}
}

// A local repository's kind comes from current metadata, not its name: a
// separate git dir with only a linked checkout in the snapshot is git, a
// plain directory is directory.
func TestStatusRepositoryKind(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	root := t.TempDir()
	checkout := filepath.Join(root, "checkout")
	git(t, root, "init", "-q", "-b", "main", "--separate-git-dir="+filepath.Join(root, "metadata"), checkout)
	git(t, checkout, "commit", "--allow-empty", "-q", "-m", "fixture")
	linked := filepath.Join(root, "linked")
	git(t, checkout, "worktree", "add", "-q", "-b", "side", linked)
	plain := t.TempDir()
	for native, cwd := range map[string]string{"linked": linked, "plain": plain} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:" + native, Waiter: "w" + native, Cwd: cwd}); err != nil {
			t.Fatal(err)
		}
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			kinds[filepath.Base(w.Path)] = r.Kind
		}
	}
	if kinds["linked"] != RepositoryGit || kinds[filepath.Base(plain)] != RepositoryDirectory {
		t.Fatalf("repository kinds = %v", kinds)
	}
}

// A stray repository above the temporary root (an empty /tmp/.git) gets
// one answer from status and from delegate: with GIT_CEILING_DIRECTORIES
// below it, a plain directory is outside git for both (a Lobby row, a
// directory workspace); without it, both see the stray repository (a Git
// row, a refused base). The stray repository is in a test directory.
func TestStrayRepositoryStatusAndDelegateAgree(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	ctx := context.Background()
	stray := t.TempDir()
	git(t, stray, "init", "-q")
	tmp := filepath.Join(stray, "tmp")
	plain := filepath.Join(tmp, "plain")
	if err := os.MkdirAll(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ceiling string
		outside bool
	}{{tmp, true}, {"", false}} {
		t.Setenv("GIT_CEILING_DIRECTORIES", c.ceiling)
		svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
		svc.SetWorktreeRoot(t.TempDir())
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:plain", Waiter: "w", Cwd: plain}); err != nil {
			t.Fatal(err)
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		var row StatusWorkspace
		var kind string
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				if w.Kind == WorkspaceLocal {
					row, kind = w, r.Kind
				}
			}
		}
		tk, derr := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:orc", Profile: "fake", Cwd: plain, Brief: "notes"})
		if c.outside {
			if row.Path != plain || !row.Lobby || kind == RepositoryGit || derr != nil || tk.Workspace == nil || tk.Workspace.DirectoryWhy != NotInGit {
				t.Fatalf("below the ceiling: status %+v %q, delegate %+v %v: want outside git for both", row, kind, tk.Workspace, derr)
			}
			continue
		}
		if row.Path != stray || row.Lobby || kind != RepositoryGit || derr == nil || strings.Contains(derr.Error(), NotInGit) {
			t.Fatalf("no ceiling: status %+v %q, delegate %v: want the stray repository for both", row, kind, derr)
		}
	}
}

// Every git read of one snapshot shares the read's budget: a
// git that never answers leaves each row whose checkout needs git unknown
// (no branch, no Git evidence) within StatusBuild, with one row or with
// several, and a row's checkout is not read again for its main-checkout
// mark. Testenv's GIT_CEILING_DIRECTORIES makes every checkout git's to
// decide.
func TestStatusStalledGitStaysWithinBudget(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	ctx := context.Background()
	for _, rows := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d rows", rows), func(t *testing.T) {
			svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
			svc.SetWaits(Waits{StatusBuild: StatusBuild})
			repos := map[string]bool{}
			for i := range rows {
				repo := gitRepo(t)
				repos[repo] = true
				native := fmt.Sprintf("pull:r%d", i)
				if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: native, Waiter: "w", Cwd: filepath.Join(repo, "sub")}); err != nil {
					t.Fatal(err)
				}
			}
			bin := t.TempDir()
			calls := filepath.Join(bin, "calls")
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$*\" >> '"+calls+"'\nexec sleep 20\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			start := time.Now()
			st, err := svc.Status(ctx, Owner, StatusRequest{})
			took := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			if took > StatusBuild+time.Second {
				t.Fatalf("the snapshot took %v, past its budget %v", took, StatusBuild)
			}
			seen := 0
			for _, r := range st.Repositories {
				for _, w := range r.Workspaces {
					if w.Kind != WorkspaceLocal || !repos[w.Path] {
						continue
					}
					seen++
					if w.Branch != "" || r.Kind == RepositoryGit || w.InMain != "" {
						t.Fatalf("a row git did not answer for is not unknown: %+v kind %q", w, r.Kind)
					}
				}
			}
			b, _ := os.ReadFile(calls)
			if seen != rows || strings.Count(string(b), "\n") > rows {
				t.Fatalf("%d rows of %d; git calls:\n%s", seen, rows, b)
			}
		})
	}
}

// An agent at an explicit directory workspace's path is one observation:
// the row it joins and the row's main-checkout mark read the same one, so
// git runs once (testenv's ceiling leaves the checkout to git). A git that
// fails at once, while the snapshot's deadline is still live, leaves the
// row unknown: no branch and no inMain.
func TestStatusDirectoryWorkspaceObservedOnce(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	ctx := context.Background()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"git answers": "exec '" + real + "' \"$@\"\n", "git fails at once, then answers": "[ -e \"$(dirname \"$0\")/failed\" ] && exec '" + real + "' \"$@\"\ntouch \"$(dirname \"$0\")/failed\"\nexit 2\n"} {
		t.Run(name, func(t *testing.T) {
			svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
			repo := gitRepo(t)
			no := false
			if _, err := svc.CreateWorkspace(ctx, Owner, WorkspaceCreateRequest{Cwd: repo, Name: "Here", Worktree: &no}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:here", Waiter: "w", Cwd: repo}); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			calls := filepath.Join(bin, "calls")
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$*\" >> '"+calls+"'\n"+body), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			st, err := svc.Status(ctx, Owner, StatusRequest{})
			if err != nil {
				t.Fatal(err)
			}
			var rows []StatusWorkspace
			for _, r := range st.Repositories {
				rows = append(rows, r.Workspaces...)
			}
			b, _ := os.ReadFile(calls)
			if len(rows) != 1 || rows[0].Kind != WorkspaceDirectory || len(rows[0].Agents) != 1 || strings.Count(string(b), "rev-parse --show-toplevel") != 1 {
				t.Fatalf("rows %+v; git calls:\n%s", rows, b)
			}
			want, branch := ".", "main"
			if name != "git answers" {
				want, branch = "", ""
			}
			if rows[0].InMain != want || rows[0].Branch != branch {
				t.Fatalf("%s: inMain %q branch %q, want %q %q", name, rows[0].InMain, rows[0].Branch, want, branch)
			}
		})
	}
}

// A session in a symbolic link from outside any repository into a
// directory of the main checkout keeps its place there: the link is
// resolved once and the checkout found on the physical path, with a
// ceiling (git decides) and without one (the plain case).
func TestStatusSymlinkIntoMainCheckout(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	ctx := context.Background()
	for _, ceiling := range []bool{true, false} {
		t.Run(fmt.Sprintf("ceiling %v", ceiling), func(t *testing.T) {
			if !ceiling {
				t.Setenv("GIT_CEILING_DIRECTORIES", "")
			}
			svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
			repo := gitRepo(t)
			if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(filepath.Join(repo, "sub"), link); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(t.TempDir(), "alias")
			if err := os.Symlink(repo, alias); err != nil {
				t.Fatal(err)
			}
			for native, cwd := range map[string]string{"link": link, "alias": filepath.Join(alias, "sub")} {
				if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:" + native, Waiter: "w", Cwd: cwd}); err != nil {
					t.Fatal(err)
				}
			}
			st, err := svc.Status(ctx, Owner, StatusRequest{})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, r := range st.Repositories {
				for _, w := range r.Workspaces {
					got[w.Path] = w.InMain + " " + w.Branch
				}
			}
			if len(got) != 2 || got[link] != "sub main" || got[alias] != ". main" {
				t.Fatalf("rows: %v", got)
			}
		})
	}
}

// The daemon marks the rows in a repository's main checkout from its own
// files, so another machine's menu bar groups them unchanged.
func TestStatusMarksMainCheckout(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	root := t.TempDir()
	checkout := filepath.Join(root, "checkout")
	git(t, root, "init", "-q", "-b", "main", checkout)
	git(t, checkout, "commit", "--allow-empty", "-q", "-m", "fixture")
	linked := filepath.Join(root, "linked")
	git(t, checkout, "worktree", "add", "-q", "-b", "side", linked)
	plain := t.TempDir()
	for native, cwd := range map[string]string{"main": checkout, "linked": linked, "plain": plain} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:" + native, Waiter: "w" + native, Cwd: cwd}); err != nil {
			t.Fatal(err)
		}
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	inMain := map[string]string{}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			inMain[filepath.Base(w.Path)] = w.InMain
		}
	}
	if len(inMain) != 3 || inMain["checkout"] != "." || inMain["linked"] != "" || inMain[filepath.Base(plain)] != "" {
		t.Fatalf("inMain = %v", inMain)
	}
}

func TestStatusExecutorOriginator(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	for _, w := range []WaiterRequest{{Originator: "pull:s1", Waiter: "w", Cwd: t.TempDir()}, {Originator: "pull:s2", Waiter: "w", Cwd: t.TempDir()}} {
		if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.ReleaseWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "w"}); err != nil {
		t.Fatal(err)
	}
	live, released, unknown := delegate(t, svc, "pull:s1", "k1"), delegate(t, svc, "pull:s2", "k2"), delegate(t, svc, "pull:nobody", "k3")
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	agents, _ := statusAgents(st)
	session, stopped := "", ""
	got := map[string]string{}
	for _, a := range agents {
		if a.Kind == task.KindSession && a.Status != task.StatusStopped {
			session = a.Handle
		}
		if a.Kind == task.KindSession && a.Status == task.StatusStopped {
			stopped = a.Handle
		}
		if a.Kind == task.KindExecutor {
			got[a.ContextID] = a.Originator
		} else if a.Originator != "" {
			t.Fatal("a session has an originator", a)
		}
	}
	if session == "" || got[live.ContextID] != session || stopped == "" || got[released.ContextID] != stopped || got[unknown.ContextID] != "" || len(got) != 3 {
		t.Fatal(session, got)
	}
}

// A fake plugin proves the core uses the capability, not a harness name.
type chatPlacement struct {
	pushFake
	root string
}

func (p chatPlacement) NoProjectLabel(cwd string) string {
	if cwd == p.root {
		return "Private chat · 2026-11-01"
	}
	return ""
}
func TestStatusListPlacement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, plain, chat, explicit := gitRepo(t), t.TempDir(), t.TempDir(), t.TempDir()
	p := chatPlacement{pushFake: pushFake{seen: map[string]harness.Observation{}}, root: chat}
	svc, _ := openRoster(t, p)
	no := false
	if _, err := svc.CreateWorkspace(ctx, Owner, WorkspaceCreateRequest{Cwd: explicit, Name: "Explicit", Worktree: &no}); err != nil {
		t.Fatal(err)
	}
	for i, dir := range []string{repo, plain, chat, explicit, ""} {
		native := fmt.Sprintf("placement-%d", i)
		p.seen[native] = harness.Observation{Status: task.StatusIdle}
		a, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:" + native, Cwd: dir, Address: json.RawMessage(`{"home":"fixture"}`)})
		if err != nil {
			t.Fatal(err)
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		agents, places := statusAgents(st)
		wantLobby := i == 1 || i == 2 || i == 4
		if places[a.Handle].Lobby != wantLobby {
			t.Fatalf("path %q: %+v", dir, places[a.Handle])
		}
		if i == 2 && agents[a.Handle].DirectoryLabel != "Private chat · 2026-11-01" {
			t.Fatal(agents[a.Handle])
		}
		if agents[a.Handle].Cwd != dir || agents[a.Handle].Status != task.StatusIdle {
			t.Fatal("display changed session", agents[a.Handle])
		}
	}
	// Explicit registration overrides the same plugin-owned folder, without
	// changing the durable session identity or its raw directory.
	if _, err := svc.CreateWorkspace(ctx, Owner, WorkspaceCreateRequest{Cwd: chat, Name: "Promoted", Worktree: &no}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, places := statusAgents(st)
	for _, w := range places {
		if w.Path == chat && w.Lobby {
			t.Fatal("explicit workspace stayed in Lobby", w)
		}
	}
	// The promoted directory is one node: the session joins the record,
	// never a second local row at the same path.
	var atChat []StatusWorkspace
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			if w.Path == chat {
				atChat = append(atChat, w)
			}
		}
	}
	if len(atChat) != 1 || atChat[0].Kind != WorkspaceDirectory || atChat[0].Title != "Promoted" || len(atChat[0].Agents) != 1 {
		t.Fatal("the promoted directory is not one directory workspace with its session", atChat)
	}
}

// Reuse the review's synthetic observer with the real plugin's naming rule.
// No harness process or normal state is used.
type codexChatPlacement struct{ pushFake }

func (codexChatPlacement) NoProjectLabel(cwd string) string {
	return (codex.Plugin{}).NoProjectLabel(cwd)
}

func TestStatusGitInChatRoot(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	for _, tc := range []struct {
		name                        string
		git, namer, explicit, lobby bool
	}{
		{"plain-chat", false, true, false, true},
		{"git-project", true, true, false, false},
		{"git-without-hint", true, false, false, false},
		{"explicit-chat", false, true, true, false},
		{"explicit-git-project", true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			dir := filepath.Join(home, "Documents", "Codex", "2026-11-01", "game")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if tc.git {
				git(t, dir, "init", "-q", "-b", "main")
			}
			p := codexChatPlacement{pushFake{seen: map[string]harness.Observation{"chat": {Status: task.StatusIdle}}}}
			var plugin harness.Plugin = p
			if !tc.namer {
				plugin = p.pushFake
			}
			svc, _ := openRoster(t, plugin)
			ctx := context.Background()
			if tc.explicit {
				no := false
				if _, err := svc.CreateWorkspace(ctx, Owner, WorkspaceCreateRequest{Cwd: dir, Name: "Project", Worktree: &no}); err != nil {
					t.Fatal(err)
				}
			}
			a, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:chat", Cwd: dir, Address: json.RawMessage(`{"home":"fixture"}`)})
			if err != nil {
				t.Fatal(err)
			}
			st, err := svc.Status(ctx, Owner, StatusRequest{})
			if err != nil {
				t.Fatal(err)
			}
			agents, places := statusAgents(st)
			w := places[a.Handle]
			if w.Lobby != tc.lobby || tc.git && w.Branch != "main" {
				t.Fatalf("placement: %+v", w)
			}
			wantLabel := ""
			if tc.lobby && tc.namer {
				wantLabel = "Codex chat · 2026-11-01"
			}
			if agents[a.Handle].DirectoryLabel != wantLabel || agents[a.Handle].Cwd != dir {
				t.Fatal(agents[a.Handle])
			}
			for _, r := range st.Repositories {
				for _, place := range r.Workspaces {
					for _, row := range place.Agents {
						if row.Handle == a.Handle && (r.Kind == RepositoryGit) != tc.git {
							t.Fatalf("repository kind: %+v", r)
						}
					}
				}
			}
		})
	}
}

func TestStatusGitInitAfterRegistration(t *testing.T) {
	t.Parallel()
	ctx, dir := context.Background(), t.TempDir()
	p := chatPlacement{pushFake: pushFake{seen: map[string]harness.Observation{"new-project": {Status: task.StatusIdle}}}, root: dir}
	svc, store := openRoster(t, p)
	req := RegisterAgentRequest{Originator: "push:new-project", Cwd: dir, Address: json.RawMessage(`{"home":"fixture"}`)}
	a, err := svc.RegisterAgent(ctx, Agent, req)
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.AgentByHandle(ctx, a.Handle)
	if err != nil {
		t.Fatal(err)
	}
	read := func(wantGit bool) {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		agents, places := statusAgents(st)
		w := places[a.Handle]
		if w.Lobby == wantGit || wantGit && w.Branch != "main" {
			t.Fatalf("placement: %+v", w)
		}
		if wantGit && agents[a.Handle].DirectoryLabel != "" {
			t.Fatal("project kept a chat hint", agents[a.Handle])
		}
		for _, r := range st.Repositories {
			for _, place := range r.Workspaces {
				for _, row := range place.Agents {
					if row.Handle == a.Handle && (r.Kind == RepositoryGit) != wantGit {
						t.Fatalf("repository kind: %+v", r)
					}
				}
			}
		}
		after, err := store.AgentByHandle(ctx, a.Handle)
		if err != nil {
			t.Fatal(err)
		}
		if before.Handle != after.Handle || before.Repository != after.Repository || before.Cwd != after.Cwd || before.NativeKey != after.NativeKey || string(before.Address) != string(after.Address) {
			t.Fatalf("status changed identity or routing: before=%+v after=%+v", before, after)
		}
	}
	read(false)
	git(t, dir, "init", "-q", "-b", "main")
	read(true) // No registration or ledger placement write between the reads.
	// The review's re-registration control saves a Git key. The following
	// status reads must still use current metadata instead of that saved key.
	registered, err := svc.RegisterAgent(ctx, Agent, req)
	if err != nil || registered.Handle != a.Handle {
		t.Fatal(registered, err)
	}
	before, err = store.AgentByHandle(ctx, a.Handle)
	if err != nil {
		t.Fatal(err)
	}
	read(true)
	// Removing current Git evidence must not reuse the saved Git kind either.
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	read(false)
}

// A changed reason of a host condition moves the status mark: the status shows
// the reason, and the change records no event.
func TestStatusMarkMovesOnHostReason(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "orig", "host")
	c, err := store.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.HostUnreachable(ctx, c.SessionID, "first reason", time.Now()); err != nil {
		t.Fatal(err)
	}
	first, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := svc.statusMark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.HostUnreachable(ctx, c.SessionID, "second reason", time.Now()); err != nil {
		t.Fatal(err)
	}
	after, err := svc.statusMark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	was, _ := statusAgents(first)
	now, _ := statusAgents(second)
	found := false
	for h, a := range was {
		if a.ContextID == tk.ContextID {
			if !strings.Contains(a.Why, "first reason") || !strings.Contains(now[h].Why, "second reason") {
				t.Fatal(a, now[h])
			}
			found = true
		}
	}
	if !found || first.Revision == second.Revision {
		t.Fatal("the status does not show the changed reason")
	}
	if before == after {
		t.Fatal("the status shows a new reason, but the mark did not move")
	}
	// The same reason again changes nothing and does not move the mark.
	if err := store.HostUnreachable(ctx, c.SessionID, "second reason", time.Now()); err != nil {
		t.Fatal(err)
	}
	if again, _ := svc.statusMark(ctx); again != after {
		t.Fatal("the same reason moved the mark")
	}
}

func TestStatusDirectoryCardJoinsOriginatorProject(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	repo, scratch := gitRepo(t), t.TempDir()
	for _, o := range []string{"pull:s1", "pull:s2"} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: o, Waiter: "w", Cwd: repo}); err != nil {
			t.Fatal(err)
		}
	}
	dir := func(name string) string {
		p := filepath.Join(scratch, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	no := false
	run := func(originator, key, cwd string) Task {
		t.Helper()
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: originator, Key: key, Profile: "fake", Brief: "Probe " + key, Cwd: cwd, Worktree: &no})
		if err != nil {
			t.Fatal(key, err)
		}
		return tk
	}
	owned := run("pull:s1", "owned", dir("c7-odd-tile"))
	orphan := run("pull:nobody", "orphan", dir("orphan"))
	// A session in Lobby (a plain directory) has no project row.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:lobby", Waiter: "w", Cwd: dir("lobby")}); err != nil {
		t.Fatal(err)
	}
	lobby := run("pull:lobby", "lobbied", dir("lobbied"))
	inside := run("pull:s1", "inside", repo)
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	type at struct{ repo, title string }
	got := map[string]at{}
	sessionRepo := ""
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			if w.ID != "" {
				got[w.ID] = at{r.Repository, w.Title}
			}
			for _, a := range w.Agents {
				if a.Kind == task.KindSession && r.Kind == RepositoryGit {
					sessionRepo = r.Repository
				}
			}
		}
	}
	if sessionRepo == "" || got[owned.Workspace.ID] != (at{sessionRepo, "c7-odd-tile"}) {
		t.Fatalf("owned: %+v in %q", got[owned.Workspace.ID], sessionRepo)
	}
	if w := got[orphan.Workspace.ID]; filepath.Base(w.repo) != "orphan" || w.title == "orphan" {
		t.Fatalf("orphan moved: %+v", w)
	}
	if w := got[lobby.Workspace.ID]; filepath.Base(w.repo) != "lobbied" || w.title == "lobbied" {
		t.Fatalf("lobby's card moved: %+v", w)
	}
	if w := got[inside.Workspace.ID]; w.repo != sessionRepo || w.title == filepath.Base(repo) {
		t.Fatalf("inside: %+v", w)
	}
	// A workspace record holds one originator's contexts; several stay
	// where they are.
	two := []task.WorkspaceTask{{Originator: "pull:s1"}, {Originator: "pull:s2"}}
	of := func(t task.WorkspaceTask) string { return t.Originator }
	if soleOriginator(two, of) != "" || soleOriginator(nil, of) != "" || soleOriginator(two[:1], of) != "pull:s1" {
		t.Fatal("soleOriginator")
	}
}
