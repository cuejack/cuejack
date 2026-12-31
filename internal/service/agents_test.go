package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// pullFake is a pull plugin like Claude's: its sessions report their turns,
// and it reads names from a table (a name source).
type pullFake struct{ names *sync.Map }

func (pullFake) Name() string                       { return "pull" }
func (pullFake) Kind() harness.Kind                 { return harness.Pull }
func (pullFake) CheckAddress(json.RawMessage) error { return errors.New("no address") }
func (pullFake) Observe(_ context.Context, _ *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		o := harness.Observation{Status: task.StatusIdle}
		var a harness.Activity
		if t.Silent {
			// Like Claude's: a silent driver's report is no current state.
			o = harness.Observation{Status: task.StatusUnverifiable}
		} else if json.Unmarshal(t.Report, &a) == nil {
			if a.Running {
				o.Status = task.StatusWorking
			}
			if activity {
				o.Activity = &a
			}
		} else {
			// Like Claude's: no report from the current waiter, no state.
			o = harness.Observation{Status: task.StatusUnverifiable, Why: "no report"}
		}
		out[t.Native] = o
	}
	return out
}

var _ harness.Namer = pullFake{}

// SessionName answers a stored harness.Name, or a stored string as the
// user's name.
func (p pullFake) SessionName(_ context.Context, _ *harness.Pass, t harness.Target) (harness.Name, error) {
	switch name, _ := p.names.Load(t.Native); v := name.(type) {
	case harness.Name:
		return v, nil
	case string:
		return harness.Name{Text: v, Source: harness.NameUser}, nil
	}
	return harness.Name{}, nil
}

// pushFake is a push plugin like Codex's: it enumerates the sessions an
// address hosts and reads each one live.
type pushFake struct {
	hosted map[string][]string            // address -> natives
	seen   map[string]harness.Observation // native -> observation
}

func (pushFake) Name() string                       { return "push" }
func (pushFake) Kind() harness.Kind                 { return harness.Push }
func (pushFake) CheckAddress(json.RawMessage) error { return nil }
func (pushFake) Open(context.Context, harness.Target) (harness.Session, error) {
	return nil, errors.New("not in this test")
}
func (p pushFake) Observe(_ context.Context, _ *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		if o, ok := p.seen[t.Native]; ok {
			out[t.Native] = o
		}
	}
	return out
}
func (p pushFake) Enumerate(_ context.Context, _ *harness.Pass, address json.RawMessage, _ harness.Daemon) ([]string, error) {
	return p.hosted[string(address)], nil
}

// Place is the address's home field.
func (p pushFake) Place(address json.RawMessage) string {
	var a struct{ Home string }
	if json.Unmarshal(address, &a) != nil || a.Home == "" {
		return string(address)
	}
	return a.Home
}

var _ harness.Enumerator = pushFake{}

func openRoster(t *testing.T, plugins ...harness.Plugin) (*Service, *task.Store) {
	t.Helper()
	s := openFresh(t)
	reg, err := newRegistry(plugins...)
	if err != nil {
		t.Fatal(err)
	}
	p := fixtureProfile
	p.Provider, p.Path = "claude", "/bin/sh"
	svc := New(s, host.ProfilesConfig(reg, []host.Profile{p}), reg)
	svc.SetWorktreeRoot(t.TempDir())
	// A read waits 1 ms for a report; the tests of the wait set it back. The
	// status budget only ends a hang: git has the time it needs on a busy
	// machine, and a test of the budget sets its own.
	svc.SetWaits(Waits{Report: time.Millisecond, LinkReport: time.Millisecond, StatusBuild: time.Minute})
	return svc, s
}

// gitRepo creates a repository with one commit; git runs with a fixed
// identity and no signing.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "f"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=f", "-c", "user.email=f@invalid", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func handles(list AgentList) map[string]AgentView {
	out := map[string]AgentView{}
	for _, a := range list.Agents {
		out[a.Handle] = a
	}
	return out
}

func TestRosterNameStorageErrors(t *testing.T) {
	t.Parallel()
	for _, failure := range []struct {
		name, trigger string
		code          Code
	}{
		{"write", `CREATE TRIGGER fail_name BEFORE UPDATE OF name ON agents BEGIN SELECT RAISE(ABORT,'name write failed'); END`, Internal},
		{"reread", `CREATE TRIGGER remove_named_agent AFTER UPDATE OF name ON agents BEGIN DELETE FROM agents WHERE handle=NEW.handle; END`, NotFound},
	} {
		for _, read := range []struct {
			name string
			run  func(context.Context, *Service, string) error
		}{
			{"list", func(ctx context.Context, svc *Service, _ string) error {
				_, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
				return err
			}},
			{"agent", func(ctx context.Context, svc *Service, handle string) error {
				_, err := svc.Agent(ctx, Owner, AgentRequest{Agent: handle})
				return err
			}},
			{"status", func(ctx context.Context, svc *Service, _ string) error {
				_, err := svc.Status(ctx, Owner, StatusRequest{})
				return err
			}},
		} {
			t.Run(failure.name+"/"+read.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "tasks.db")
				fresh.Copy(t, path)
				s, err := task.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { s.Close() })
				names := &sync.Map{}
				names.Store("s1", "New name")
				reg, err := newRegistry(modesFake{pullFake{names: names}})
				if err != nil {
					t.Fatal(err)
				}
				svc := New(s, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
				svc.SetWaits(Waits{Report: time.Millisecond})
				ctx := context.Background()
				if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w", Cwd: t.TempDir()}); err != nil {
					t.Fatal(err)
				}
				if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:sender", Waiter: "wsender", Cwd: t.TempDir()}); err != nil {
					t.Fatal(err)
				}
				agents, err := s.AgentsOf(ctx, "pull:s1")
				if err != nil || len(agents) != 1 {
					t.Fatal(agents, err)
				}
				handle := agents[0].Handle
				if err := s.SetAgentName(ctx, handle, "Old name", task.NameUser); err != nil {
					t.Fatal(err)
				}
				db, err := testenv.OpenLedger(path)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := db.Exec(failure.trigger); err != nil {
					t.Fatal(err)
				}
				if err := read.run(ctx, svc, handle); err == nil || CodeOf(err) != failure.code {
					t.Fatalf("name %s failure: %v", failure.name, err)
				}
			})
		}
	}
}

func nameFailurePeers(t *testing.T) (*Service, *task.Store, *sql.DB, *sync.Map, map[string]string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	names := &sync.Map{}
	reg, err := newRegistry(modesFake{pullFake{names: names}})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(s, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	h := peers(t, svc, names, map[string]string{"lead": "Lead", "p1": "Peer"})
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	report(t, svc, "p1", 1, `{"turnId":"turn-a","running":true}`)
	return svc, s, db, names, h
}

func failPeerName(t *testing.T, db *sql.DB, names *sync.Map) {
	t.Helper()
	names.Store("p1", "Changed title")
	if _, err := db.Exec(`CREATE TRIGGER fail_name BEFORE UPDATE OF name ON agents BEGIN SELECT RAISE(ABORT,'name write failed'); END`); err != nil {
		t.Fatal(err)
	}
}

func TestPeerMessageRetrySurvivesNameFailure(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"message-k", ""} {
		t.Run("key="+key, func(t *testing.T) {
			svc, store, db, names, h := nameFailurePeers(t)
			ctx := context.Background()
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: h["p1"], Brief: "review it"})
			if err != nil {
				t.Fatal(err)
			}
			p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:p1", Waiter: "wp1"}, 0)
			if err != nil {
				t.Fatal(err)
			}
			var refs []NoticeRef
			for _, n := range p.Notices {
				refs = append(refs, NoticeRef{ID: n.ID, TurnID: "turn-a"})
			}
			if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: "pull:p1", Refs: refs}); err != nil {
				t.Fatal(err)
			}
			req := MessageRequest{Originator: "pull:lead", Key: key, Text: "into the turn"}
			first, err := svc.Message(ctx, Agent, tk.ID, req)
			if err != nil || first.Delivery != task.DeliverySteer || first.State != "sent" {
				t.Fatal(first, err)
			}
			failPeerName(t, db, names)
			direct, _, err := store.Message(ctx, task.MessageIn{Originator: req.Originator, TaskID: tk.ID, Key: first.Key, Text: req.Text})
			if err != nil || direct.ID != first.ID {
				t.Fatal("ledger retry unavailable", direct, err)
			}
			req.Delivery = task.DeliverySteer // The omitted mode and steer are the same request.
			again, err := svc.Message(ctx, Agent, tk.ID, req)
			if err != nil || again.ID != first.ID || again.Key != first.Key || again.State != first.State ||
				again.Delivery != first.Delivery || again.Deduplicated != (key == "") {
				t.Fatalf("committed retry under name failure = %+v %v", again, err)
			}
			changed := req
			changed.Key, changed.Text = first.Key, "different input"
			if _, err := svc.Message(ctx, Agent, tk.ID, changed); CodeOf(err) != Conflict {
				t.Fatalf("key reuse under name failure = %v", err)
			}
			changed.Key = "fresh-k"
			if _, err := svc.Message(ctx, Agent, tk.ID, changed); err == nil || CodeOf(err) != Internal {
				t.Fatalf("fresh message hid name failure: %v", err)
			}
			if ms, err := store.Messages(ctx, tk.ID); err != nil || len(ms) != 1 || ms[0].ID != first.ID || ms[0].State != "sent" {
				t.Fatal("failed message persisted or committed message changed", ms, err)
			}
			changed.Delivery = task.DeliveryQueue
			if _, err := svc.Message(ctx, Agent, tk.ID, changed); err != nil {
				t.Fatal("explicit queue should not observe", err)
			}
		})
	}
}

func TestSendRetrySurvivesNameFailure(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"send-k", ""} {
		t.Run("key="+key, func(t *testing.T) {
			svc, store, db, names, h := nameFailurePeers(t)
			ctx := context.Background()
			req := SendRequest{Originator: "pull:lead", To: h["p1"], Key: key, Text: "first", Delivery: task.DeliverySteer}
			first, err := svc.Send(ctx, Agent, req)
			if err != nil {
				t.Fatal(err)
			}
			failPeerName(t, db, names)
			again, err := svc.Send(ctx, Agent, req)
			if err != nil || again.MessageID != first.MessageID || again.Key != first.Key || !again.Deduplicated {
				t.Fatal("committed send retry", again, err)
			}
			req.Key, req.Text = "send-fresh", "must not commit"
			if _, err := svc.Send(ctx, Agent, req); err == nil || CodeOf(err) != Internal {
				t.Fatal("fresh send hid name failure", err)
			}
			if _, err := store.FindSent(ctx, task.SendIn{Sender: h["lead"], To: req.To, Key: req.Key, Body: req.Text, Delivery: req.Delivery}); err != task.ErrNotFound {
				t.Fatal("failed send persisted", err)
			}
		})
	}
}

// The repository scope is the git common dir: a session in a linked worktree
// and an executor in its context worktree share it with the main checkout;
// another repository and a plain directory do not. Machine lists everyone;
// all is refused as not covered yet.
func TestRosterScopeFollowsRepository(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	repo := gitRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, repo, "worktree", "add", "-q", "-b", "side", linked)
	other, plain := gitRepo(t), t.TempDir()
	for i, cwd := range []string{linked, other, plain} {
		w := WaiterRequest{Originator: "pull:s" + string(rune('1'+i)), Waiter: "w", Cwd: cwd}
		if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s1", Profile: "fake", Brief: "b", Cwd: filepath.Join(repo, "sub")})
	if err != nil || tk.Workspace == nil {
		t.Fatal(tk, err)
	}
	mine, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "pull:s1"})
	if err != nil || mine.Scope != ScopeRepository || len(mine.Agents) != 2 {
		t.Fatal(mine, err)
	}
	var exec, me AgentView
	for _, a := range mine.Agents {
		if a.Kind == task.KindExecutor {
			exec = a
		} else {
			me = a
		}
	}
	if !me.You || me.Cwd != linked || me.Delivery != "push" || me.Status != task.StatusUnverifiable || me.NativeKey != "" ||
		exec.Profile != "fake" || exec.Harness != "claude" || exec.Status != task.StatusIdle || !strings.HasPrefix(exec.Cwd, tk.Workspace.Path) {
		t.Fatalf("%+v %+v", me, exec)
	}
	if len(mine.NotCovered) != 0 {
		t.Fatal(mine.NotCovered)
	}
	// By cwd: the main checkout's subdirectory names the same repository.
	byCwd, err := svc.Agents(ctx, Owner, AgentsRequest{Cwd: filepath.Join(repo, "sub")})
	if err != nil || len(byCwd.Agents) != 2 || byCwd.Repository != mine.Repository {
		t.Fatal(byCwd, err)
	}
	machine, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(machine.Agents) != 4 {
		t.Fatal(machine, err)
	}
	for _, a := range machine.Agents {
		if a.NativeKey == "" {
			t.Fatal("the owner view lacks the native key", a)
		}
	}
	// All serves this machine and the paired ones (none here).
	if all, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "pull:s1", Scope: ScopeAll}); err != nil || all.Scope != ScopeAll ||
		len(all.Agents) != 4 || len(all.NotCovered) != 0 {
		t.Fatal(all, err)
	}
	if _, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "nobody"}); CodeOf(err) != InvalidArgument {
		t.Fatal("a caller without a place listed its repository", err)
	}
	// "workspace" names a worktree record now; it is not a roster scope.
	if _, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "pull:s1", Scope: "workspace"}); CodeOf(err) != InvalidArgument {
		t.Fatal("the old scope name was accepted", err)
	}
	if b, _ := json.Marshal(mine); !strings.Contains(string(b), `"repository":"`) || strings.Contains(string(b), `"workspace"`) {
		t.Fatal(string(b))
	}
}

// A session's status comes from its newest waiter and what that waiter
// reported. An old waiter's report is refused. A silent or unobservable
// session is unverifiable, never gone; it is gone only after its release.
func TestRosterStatusFromTrustedObservations(t *testing.T) {
	t.Parallel()
	push := pushFake{seen: map[string]harness.Observation{}}
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}}, push)
	ctx := context.Background()
	w1 := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: "/"}
	w2 := WaiterRequest{Originator: "pull:s1", Waiter: "w2", Cwd: "/"}
	for _, w := range []WaiterRequest{w1, w2} {
		if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
			t.Fatal(err)
		}
	}
	machine := AgentsRequest{Scope: ScopeMachine}
	seq := int64(0)
	report := func(w WaiterRequest, activity string) error {
		seq++
		_, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: w.Originator, Waiter: w.Waiter, Seq: seq, Activity: json.RawMessage(activity)})
		return err
	}
	if err := report(w2, `{"turnId":"t1","running":true,"prompt":"do it","steps":["Bash"]}`); err != nil {
		t.Fatal(err)
	}
	if err := report(w1, `{"turnId":"t0","running":false}`); CodeOf(err) != Conflict {
		t.Fatal("an old waiter's report was accepted", err)
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine})
	if err != nil || len(list.Agents) != 1 || list.Agents[0].Status != task.StatusWorking {
		t.Fatal(list, err)
	}
	h := list.Agents[0].Handle
	d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: h, AgentsRequest: AgentsRequest{Originator: "pull:s1"}})
	if err != nil || d.Activity == nil || !d.Activity.Running || d.Activity.Prompt != "do it" || d.Activity.Source != "pull" {
		t.Fatal(d, err)
	}
	// The same session on a second surface is a second handle; each one
	// gets its own status.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w2", Cwd: "/", Surface: "desktop"}); err != nil {
		t.Fatal(err)
	}
	both, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if len(both.Agents) != 2 || both.Agents[0].Status != task.StatusWorking || both.Agents[1].Status != task.StatusWorking ||
		!strings.HasPrefix(both.Agents[1].Handle, "pull-desktop-") {
		t.Fatal(both)
	}
	// An old waiter's release changes nothing; the current one's ends it.
	if r, _ := svc.ReleaseWaiter(ctx, Agent, w1); r["released"] {
		t.Fatal("an old waiter released the session")
	}
	// A push session nothing can read is unverifiable, and stays listed.
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:t1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "nobody:x"}); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	list, _ = svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	for _, a := range list.Agents {
		if a.Harness == "push" && (a.Status != task.StatusUnverifiable || !strings.HasSuffix(a.Why, ". "+MayStillRun)) {
			t.Fatal("an unobserved session is not unverifiable, or its why does not say it may still run", a)
		}
	}
	if _, err := svc.ReleaseWaiter(ctx, Agent, w2); err != nil {
		t.Fatal(err)
	}
	gone, _ := svc.Agent(ctx, Owner, AgentRequest{Agent: h})
	if gone.Status != task.StatusStopped {
		t.Fatal(gone)
	}
	if list, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine}); len(list.Agents) != 3 {
		t.Fatal("a stopped session must stay listed", list)
	}
	if list, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine, Gone: true}); len(list.Agents) != 3 {
		t.Fatal(list)
	}
	// Resumed: the same handle comes back. Until its new waiter reports,
	// nothing tells its state: unverifiable, not idle.
	w3 := WaiterRequest{Originator: "pull:s1", Waiter: "w3", Cwd: "/"}
	if _, err := svc.RegisterWaiter(ctx, Agent, w3); err != nil {
		t.Fatal(err)
	}
	if back, _ := svc.Agents(ctx, Owner, machine); back.Agents[0].Handle != h || back.Agents[0].Status != task.StatusUnverifiable {
		t.Fatal("a resumed session before its first report", back)
	}
	if err := report(w3, `{"running":false}`); err != nil {
		t.Fatal(err)
	}
	if back, _ := svc.Agents(ctx, Owner, machine); back.Agents[0].Status != task.StatusIdle {
		t.Fatal("a resumed session is not idle under its handle", back)
	}
}

// Sessions an address hosts join the roster when they are listed, with the
// cwd their plugin observes, so they fall in their workspace.
func TestRosterEnumeratesHostedSessions(t *testing.T) {
	t.Parallel()
	repo := gitRepo(t)
	push := pushFake{hosted: map[string][]string{`{"home":"h"}`: {"t1", "t2"}},
		seen: map[string]harness.Observation{"t1": {Status: task.StatusIdle, Cwd: repo}, "t2": {Status: task.StatusWorking, Cwd: filepath.Join(repo, "sub")}}}
	svc, _ := openRoster(t, push)
	ctx := context.Background()
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:t1", Address: json.RawMessage(`{"home":"h"}`)}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "push:t1"})
	if err != nil || len(list.Agents) != 2 {
		t.Fatal(list, err)
	}
	statuses := map[string]string{}
	for _, a := range list.Agents {
		statuses[a.Cwd] = a.Status
	}
	if statuses[repo] != task.StatusIdle || statuses[filepath.Join(repo, "sub")] != task.StatusWorking {
		t.Fatal(statuses)
	}
}

// A session name always shows, with its source, even when two listed agents
// share it (a list tells them apart, display.SharedNames). A name resolves
// to one handle, a shared name is a conflict naming the handles, and
// renaming never changes the handle.
func TestRosterSharedNamesShowButDoNotResolve(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	for i, name := range []string{"alpha", "alpha", "beta"} {
		native := "s" + string(rune('1'+i))
		names.Store(native, name)
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:" + native, Waiter: "w", Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "pull:s1"})
	if err != nil || len(list.Agents) != 3 {
		t.Fatal(list, err)
	}
	shown := map[string]int{}
	var beta string
	for _, a := range list.Agents {
		// Views always show the name and its source, shared or not.
		shown[string(a.Name)]++
		if a.NameSource != harness.NameUser {
			t.Fatal(a)
		}
		if a.Name == "beta" {
			beta = a.Handle
		}
	}
	if shown["alpha"] != 2 || shown["beta"] != 1 {
		t.Fatal(list)
	}
	// The shared name is shown but resolves to no agent.
	d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "beta", AgentsRequest: AgentsRequest{Originator: "pull:s1"}})
	if err != nil || d.Handle != beta || d.Name != "beta" {
		t.Fatal(d, err)
	}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "alpha", AgentsRequest: AgentsRequest{Originator: "pull:s1"}}); CodeOf(err) != Conflict ||
		strings.Count(err.Error(), "pull-cli-") != 2 {
		t.Fatal(err)
	}
	// An automatic title or a preview is a name too, with its source.
	names.Store("s3", harness.Name{Text: "gamma", Source: harness.NameUser})
	svc.Agents(ctx, Agent, AgentsRequest{Originator: "pull:s1"})
	if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "gamma", AgentsRequest: AgentsRequest{Originator: "pull:s1"}}); err != nil || d.Handle != beta ||
		d.NameSource != harness.NameUser {
		t.Fatal("a rename changed the identity", d, err)
	}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "beta", AgentsRequest: AgentsRequest{Originator: "pull:s1"}}); CodeOf(err) != NotFound {
		t.Fatal("an old name still resolves", err)
	}
}

// The name Cuejack gave a session it opened (a Codex terminal's thread)
// is not the agent's: it is not recorded, shown or resolved, and two
// terminals of one repository do not collide on it. A name the human
// sets later is read as theirs.
func TestRosterIgnoresTheNameCuejackGave(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	for _, native := range []string{"s1", "s2"} {
		source := harness.NameAuto
		if native == "s2" {
			source = harness.NameUser
		}
		names.Store(native, harness.Name{Text: harness.OpenedNamePrefix + "repo", Source: source})
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:" + native, Waiter: "w", Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	scope := AgentsRequest{Originator: "pull:s1"}
	list, err := svc.Agents(ctx, Agent, scope)
	if err != nil || len(list.Agents) != 2 {
		t.Fatal(list, err)
	}
	for _, a := range list.Agents {
		if string(a.Name) != task.Nickname(a.Handle) || a.NameSource != task.NameNickname {
			t.Fatalf("Cuejack's name shown as the agent's: %+v", a)
		}
	}
	for _, native := range []string{"s1", "s2"} {
		if rec, err := s.AgentsOf(ctx, "pull:"+native); err != nil || len(rec) != 1 || rec[0].Name.Name != "" {
			t.Fatalf("recorded = %+v %v", rec, err)
		}
	}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: harness.OpenedNamePrefix + "repo", AgentsRequest: scope}); CodeOf(err) != NotFound {
		t.Fatalf("Cuejack's name resolved: %v", err)
	}
	names.Store("s2", harness.Name{Text: "fix auth", Source: harness.NameAuto})
	list, err = svc.Agents(ctx, Agent, scope)
	renamed := 0
	for _, a := range list.Agents {
		if a.Name == "fix auth" && a.NameSource == harness.NameAuto {
			renamed++
		}
	}
	if err != nil || renamed != 1 {
		t.Fatalf("the human's rename: %+v %v", list, err)
	}
}

// An agent reads another agent's open tasks as counts only: a task id is a
// claim capability. The holder and the owner see the ids. An executor's
// activity is its journal timeline.
func TestAgentShowScopesTaskIDs(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	tk := delegate(t, svc, "pull:s1", "k")
	askApproval(t, store, tk)
	list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(list.Agents) != 1 || list.Agents[0].Status != task.StatusWaitingOnUser {
		t.Fatal(list, err)
	}
	h := list.Agents[0].Handle
	theirs, err := svc.Agent(ctx, Agent, AgentRequest{Agent: h, AgentsRequest: AgentsRequest{Originator: "pull:s2"}})
	if err != nil || len(theirs.Tasks) != 0 || theirs.OtherTasks[task.InputRequired] != 1 || theirs.NativeKey != "" {
		t.Fatal(theirs, err)
	}
	mine, err := svc.Agent(ctx, Agent, AgentRequest{Agent: h, AgentsRequest: AgentsRequest{Originator: "pull:s1"}})
	if err != nil || len(mine.Tasks) != 1 || mine.Tasks[0].TaskID != tk.ID || mine.Activity == nil || mine.Activity.Source != "journal" {
		t.Fatal(mine, err)
	}
	if owner, _ := svc.Agent(ctx, Owner, AgentRequest{Agent: h}); len(owner.Tasks) != 1 || owner.NativeKey != tk.ContextID {
		t.Fatal(owner)
	}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "nope", AgentsRequest: AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
}

// Reading a live pull session asks it for its activity through its
// waiter's poll, which returns at once; the read uses the fresh report.
func TestAgentShowAsksTheSessionToReport(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	svc.SetWaits(Waits{Report: 30 * time.Second})
	var reads atomic.Int32
	svc.pollRead = func() { reads.Add(1) }
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: "/"}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	list, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	h := list.Agents[0].Handle
	// The session's driver: a long poll that reports when asked.
	go func() {
		for i := 0; i < 2; i++ {
			p, err := svc.Poll(ctx, Agent, w, 10*time.Second)
			if err != nil {
				return
			}
			if p.Report {
				svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s1", Waiter: "w1", Seq: 1,
					Activity: json.RawMessage(`{"turnId":"t7","running":true,"prompt":"now","steps":["Read"]}`)})
				return
			}
		}
	}()
	testenv.Eventually(t, "the driver's poll", 10*time.Second, func() bool { return reads.Load() > 0 })
	start := time.Now()
	d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: h, AgentsRequest: AgentsRequest{Originator: "pull:s2"}})
	if err != nil || d.Status != task.StatusWorking || d.Activity == nil || d.Activity.TurnID != "t7" || time.Since(start) > 10*time.Second {
		t.Fatal(d, err, time.Since(start))
	}
}

// An unverifiable session shows its last trusted activity: the last turn
// the plugin reports, or, once nothing can be read, the last time Cuejack
// saw it in a turn.
func TestUnverifiableShowsLastActive(t *testing.T) {
	t.Parallel()
	push := pushFake{seen: map[string]harness.Observation{"t1": {Status: task.StatusWorking}}}
	svc, _ := openRoster(t, push)
	ctx := context.Background()
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:t1"}); err != nil {
		t.Fatal(err)
	}
	machine := AgentsRequest{Scope: ScopeMachine}
	list, _ := svc.Agents(ctx, Owner, machine)
	if a := list.Agents[0]; a.Status != task.StatusWorking || a.LastActiveAgo != "0s ago" {
		t.Fatal(a)
	}
	// The app-server stopped: nothing reads the thread any more.
	delete(push.seen, "t1")
	list, _ = svc.Agents(ctx, Owner, machine)
	if a := list.Agents[0]; a.Status != task.StatusUnverifiable || a.LastActive == "" || a.LastActiveAgo != "0s ago" {
		t.Fatal("the last activity Cuejack saw is not shown", a)
	}
	// An idle thread reports its last turn's time itself.
	turn := time.Now().Add(-3*time.Minute - time.Second)
	push.seen["t1"] = harness.Observation{Status: task.StatusUnverifiable, Why: "idle", LastActive: turn}
	list, _ = svc.Agents(ctx, Owner, machine)
	if a := list.Agents[0]; a.LastActiveAgo != "3m ago" {
		t.Fatal(a)
	}
	now := time.Now()
	for d, want := range map[time.Duration]string{40 * time.Second: "40s ago", 90 * time.Minute: "1h ago", 72 * time.Hour: "3d ago"} {
		if got := Ago(now.Add(-d), now); got != want {
			t.Fatal(d, got)
		}
	}
}

// An executor's activity shows its lines to any agent, but a line's task
// id only to the task's holder and the owner: a task id is a claim
// capability.
func TestAgentActivityHidesOthersTaskIDs(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	tk := delegate(t, svc, "pull:s1", "k")
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := store.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1, Line: "prompt sent"}}); err != nil {
		t.Fatal(err)
	}
	list, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	h := list.Agents[0].Handle
	read := func(role Role, who string) AgentDetail {
		t.Helper()
		d, err := svc.Agent(ctx, role, AgentRequest{Agent: h, AgentsRequest: AgentsRequest{Originator: who}})
		if err != nil || d.Activity == nil || len(d.Activity.Lines) != 1 || d.Activity.Lines[0].Text != "prompt sent" {
			t.Fatal(d, err)
		}
		return d
	}
	if d := read(Agent, "pull:s2"); d.Activity.Lines[0].TaskID != "" {
		t.Fatal("another agent saw the task id in the activity", d.Activity.Lines[0])
	}
	if d := read(Agent, "pull:s1"); d.Activity.Lines[0].TaskID != tk.ID {
		t.Fatal("the holder lost its task id", d.Activity.Lines[0])
	}
	if d := read(Owner, ""); d.Activity.Lines[0].TaskID != tk.ID {
		t.Fatal(d.Activity.Lines[0])
	}
	// After a claim, the new holder sees it and the old one does not.
	if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "pull:s2", TaskIDs: []string{tk.ID}}); err != nil {
		t.Fatal(err)
	}
	if d := read(Agent, "pull:s1"); d.Activity.Lines[0].TaskID != "" {
		t.Fatal(d.Activity.Lines[0])
	}
}

// A read that asked a session to report stops waiting when a newer waiter
// replaces the asked one, and returns the latest record: the old
// generation's working report is not the session's state. The request is
// bound to its generation: the newer waiter's poll is not asked.
func TestAgentShowStopsAtANewWaiter(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	svc.SetWaits(Waits{Report: 30 * time.Second})
	ctx := context.Background()
	old := WaiterRequest{Originator: "pull:s1", Waiter: "old", Cwd: "/"}
	if _, err := svc.RegisterWaiter(ctx, Agent, old); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s1", Waiter: "old", Seq: 1, Activity: json.RawMessage(`{"running":true}`)}); err != nil {
		t.Fatal(err)
	}
	list, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	h := list.Agents[0].Handle
	if list.Agents[0].Status != task.StatusWorking {
		t.Fatal(list)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "new", Cwd: "/"})
	}()
	start := time.Now()
	d, err := svc.Agent(ctx, Owner, AgentRequest{Agent: h})
	if err != nil || d.Status != task.StatusUnverifiable || time.Since(start) > 10*time.Second {
		t.Fatal(d, err, time.Since(start))
	}
	// The new waiter is not asked by the old request.
	if p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "new"}, 0); err != nil || p.Report {
		t.Fatal(p, err)
	}
}

// A session registered while its plugin could not read its cwd (the Codex
// app-server did not answer) gets its place before the workspace filter, so
// a workspace listing includes it once the cwd can be read.
func TestUnplacedSessionJoinsItsRepository(t *testing.T) {
	t.Parallel()
	repo := gitRepo(t)
	push := pushFake{seen: map[string]harness.Observation{}}
	svc, _ := openRoster(t, push)
	ctx := context.Background()
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:t1", Address: json.RawMessage(`{"home":"h"}`)}); err != nil {
		t.Fatal(err)
	}
	inRepo := AgentsRequest{Cwd: repo}
	if list, _ := svc.Agents(ctx, Owner, inRepo); len(list.Agents) != 0 {
		t.Fatal(list)
	}
	push.seen["t1"] = harness.Observation{Status: task.StatusWorking, Cwd: filepath.Join(repo, "sub")}
	list, err := svc.Agents(ctx, Owner, inRepo)
	if err != nil || len(list.Agents) != 1 || list.Agents[0].Cwd != filepath.Join(repo, "sub") || list.Agents[0].Status != task.StatusWorking {
		t.Fatal(list, err)
	}
}

// The daemon orders one waiter's reports by seq: a report that is not newer
// than the newest recorded is stale, a final result that changes nothing,
// so an idle retry never overwrites a working report that landed first.
// A new waiter generation starts its own order.
func TestStaleReportIsRejected(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	send := func(waiter string, seq int64, activity string) Observed {
		t.Helper()
		out, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s1", Waiter: waiter, Seq: seq, Activity: json.RawMessage(activity)})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	status := func() string {
		list, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
		return list.Agents[0].Status
	}
	// The idle report (seq 1) failed in transport; the working one (seq 2) landed.
	if out := send("w1", 2, `{"running":true}`); !out.Recorded || out.Stale {
		t.Fatal(out)
	}
	if out := send("w1", 1, `{"running":false}`); out.Recorded || !out.Stale {
		t.Fatal("the idle retry was not stale", out)
	}
	if out := send("w1", 2, `{"running":false}`); !out.Stale {
		t.Fatal("a repeat of the newest seq was not stale", out)
	}
	if got := status(); got != task.StatusWorking {
		t.Fatal("a stale report changed the state", got)
	}
	if out := send("w1", 3, `{"running":false}`); !out.Recorded {
		t.Fatal(out)
	}
	if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s1", Waiter: "w1", Activity: json.RawMessage(`{}`)}); CodeOf(err) != InvalidArgument {
		t.Fatal("a report without a seq", err)
	}
	// A new waiter generation orders its own reports from 1.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w2", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	if out := send("w2", 1, `{"running":true}`); !out.Recorded {
		t.Fatal(out)
	}
}

// A new workspace's name is picked from its stem each time: when another
// delegation records the picked name first, the retry takes the next suffix of
// the stem, never a suffix of a suffix.
func TestFreeNameRetriesFromTheStem(t *testing.T) {
	t.Parallel()
	svc, s := openRoster(t)
	ctx := context.Background()
	p := &task.WorkspacePlan{Root: t.TempDir(), Dir: "repo", Repo: gitRepo(t), Base: "main", Commit: strings.Repeat("a", 40)}
	record := func(name string) {
		t.Helper()
		plan := *p
		plan.Name = name
		if _, _, err := s.Delegate(ctx, task.Delegate{Originator: "o", Key: name, Profile: "fake", Brief: "b", Cwd: p.Repo, Worktree: &plan}); err != nil {
			t.Fatal(err)
		}
	}
	record("fix")
	if err := svc.freeName(ctx, p, "fix"); err != nil || p.Name != "fix-2" {
		t.Fatalf("first pick = %q %v", p.Name, err)
	}
	record("fix-2") // another delegation took it meanwhile
	if err := svc.freeName(ctx, p, "fix"); err != nil || p.Name != "fix-3" {
		t.Fatalf("retry = %q %v", p.Name, err)
	}
}

func TestNicknameShowsButDoesNotResolve(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	for _, native := range []string{"s1", "s2"} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:" + native, Waiter: "w", Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "pull:s1"})
	if err != nil || len(list.Agents) != 2 {
		t.Fatal(list, err)
	}
	var other AgentView
	for _, a := range list.Agents {
		if string(a.Name) != task.Nickname(a.Handle) || a.NameSource != task.NameNickname {
			t.Fatalf("view %+v: want the nickname %q", a, task.Nickname(a.Handle))
		}
		if !a.You {
			other = a
		}
	}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: string(other.Name), AgentsRequest: AgentsRequest{Originator: "pull:s1"}}); CodeOf(err) != NotFound {
		t.Fatal("a nickname resolved an agent", err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: string(other.Name), Text: "hello"}); CodeOf(err) != NotFound {
		t.Fatal("a nickname resolved a send", err)
	}
}
