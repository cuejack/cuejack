package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// pairedB pairs this machine with machine b (unreachable at its address)
// and returns the pairing, whose grant has view when view is set.
func pairedB(t *testing.T, s *task.Store, view bool) task.Machine {
	t.Helper()
	ctx := context.Background()
	m, _, err := s.AddMachine(ctx, task.Machine{PairingID: "pai_bbb1", Name: "b", MachineID: "mch_" + strings.Repeat("b", 32), Address: "127.0.0.1:1",
		Pin: strings.Repeat("1", 64), Fingerprint: strings.Repeat("2", 64)}, strings.Repeat("3", 64))
	if err != nil {
		t.Fatal(err)
	}
	if m, err = s.MachinePaired(ctx, m.PairingID, "grant_b", "hep_"+strings.Repeat("e", 32), task.Scopes{View: view}); err != nil {
		t.Fatal(err)
	}
	return m
}

// seeB gives machine b's view a snapshot with these agents, one workspace
// each, and returns the worker's run.
func seeB(svc *Service, m task.Machine, agents ...StatusAgent) int64 {
	run := svc.views.open(m.PairingID, m.Name, m.MachineID)
	st := &Status{Revision: "r_b"}
	for _, a := range agents {
		st.Repositories = append(st.Repositories, StatusRepository{Workspaces: []StatusWorkspace{{Path: "/w/" + a.Handle, Agents: []StatusAgent{a}}}})
	}
	svc.views.observed(m.PairingID, run, "run_b", st)
	return run
}

func bSession(handle, name string) StatusAgent {
	return StatusAgent{Handle: handle, RecordedName: task.RecordedName{Name: name}, Kind: task.KindSession, Harness: "claude", Status: task.StatusIdle, Cwd: "/b/" + handle}
}

func TestRemoteAgentsStale(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openRoster(t, pullFake{names: &sync.Map{}})
	m := pairedB(t, s, true)
	all := AgentsRequest{Scope: ScopeAll}
	if l, err := svc.Agents(ctx, Owner, all); err != nil || len(l.Agents) != 0 || !strings.Contains(strings.Join(l.NotCovered, " "), "Machine b did not answer yet") {
		t.Fatal(l, err)
	}
	exec := StatusAgent{Handle: "fake-aaaaaa", Kind: task.KindExecutor, Status: task.StatusIdle}
	run := seeB(svc, m, bSession("claude-cli-aaaaaa", "api work"), exec, bSession("bad@handle", ""), bSession("codex-cli-bbbbbb", "codex-cli-bbbbbb"))
	l, err := svc.Agents(ctx, Agent, all)
	if err != nil || len(l.Agents) != 2 || len(l.NotCovered) != 0 {
		t.Fatal(l, err)
	}
	got := l.Agents[0]
	if got.Handle != "claude-cli-aaaaaa@b" || got.Machine != "b" || got.Name != "api work" || got.Status != task.StatusIdle || got.Cwd != "/b/claude-cli-aaaaaa" ||
		got.Kind != task.KindSession || got.Harness != "claude" {
		t.Fatalf("line: %+v", got)
	}
	if string(l.Agents[1].Name) != task.Nickname("codex-cli-bbbbbb") || l.Agents[1].NameSource != task.NameNickname {
		t.Fatalf("an unnamed session shows its nickname (roster.R51): %+v", l.Agents[1])
	}
	if l, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine}); err != nil || len(l.Agents) != 0 ||
		strings.Join(l.NotCovered, " ") != "2 sessions on paired machines; scope all lists them." {
		t.Fatal(l, err)
	}
	stale := func(want string) {
		t.Helper()
		l, err := svc.Agents(ctx, Owner, all)
		if err != nil || len(l.Agents) != 2 {
			t.Fatal(l, err)
		}
		for _, a := range l.Agents {
			if a.Status != task.StatusUnverifiable || a.Why != "Machine b is unreachable since "+want+". It may still run." {
				t.Fatalf("stale line: %+v", a)
			}
		}
	}
	// Reachable but older than 30 s: since its last answer.
	old := time.Now().Add(-31 * time.Second).UTC()
	svc.views.mu.Lock()
	svc.views.entries[m.PairingID].observed = old
	svc.views.mu.Unlock()
	stale(old.Format(time.RFC3339))
	// Unreachable: since the first failure.
	svc.views.failed(m.PairingID, run, errors.New("cut"), time.Second)
	svc.views.mu.Lock()
	since := svc.views.entries[m.PairingID].unreachable.UTC().Format(time.RFC3339)
	svc.views.mu.Unlock()
	stale(since)
	// A failure right after a fresh answer: unreachable at once.
	svc.views.observed(m.PairingID, run, "run_b", svc.views.entries[m.PairingID].view.View)
	svc.views.failed(m.PairingID, run, errors.New("cut"), time.Second)
	svc.views.mu.Lock()
	since = svc.views.entries[m.PairingID].unreachable.UTC().Format(time.RFC3339)
	svc.views.mu.Unlock()
	stale(since)
	// A fresh answer vouches again.
	svc.views.observed(m.PairingID, run, "run_b", svc.views.entries[m.PairingID].view.View)
	if l, _ := svc.Agents(ctx, Owner, all); l.Agents[0].Status != task.StatusIdle {
		t.Fatalf("fresh: %+v", l.Agents[0])
	}
}

// A paired machine's row kept only for its live task is not
// listed and resolves nothing: a local name it shares stays local. A stopped
// row within its 24 hours still counts.
func TestRemoteHoldingRowIsNoTarget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": "twin", "s3": "recent"})
	m := pairedB(t, s, true)
	held, recent := bSession("claude-cli-aaaaaa", "twin"), bSession("claude-cli-bbbbbb", "recent")
	held.Status, held.Holding, recent.Status = task.StatusStopped, true, task.StatusStopped
	seeB(svc, m, held, recent)
	l, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeAll})
	if err != nil {
		t.Fatal(err)
	}
	var remote []string
	for _, a := range l.Agents {
		if a.Machine != "" {
			remote = append(remote, a.Handle)
		}
	}
	if strings.Join(remote, " ") != "claude-cli-bbbbbb@b" {
		t.Fatal("listed:", remote)
	}
	if r, err := svc.target(ctx, Agent, "pull:s1", "twin"); err != nil || r.remote != nil || r.agent.Handle != h["s2"] {
		t.Fatalf("held twin: %+v %v", r, err)
	}
	if _, err := svc.target(ctx, Agent, "pull:s1", "claude-cli-aaaaaa@b"); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if _, err := svc.target(ctx, Agent, "pull:s1", "recent"); CodeOf(err) != Conflict {
		t.Fatal("a stopped row within 24 hours still resolves:", err)
	}
}

// send and delegate resolve the same way: a send to an unreachable machine is
// unavailable, and delegate sends no task to another machine yet.
func TestResolveAcrossMachines(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": "twin", "s3": "claude-cli-0dead0"})
	m := pairedB(t, s, true)
	seeB(svc, m, bSession("claude-cli-abcdef", "claude-cli-eeeeee"), bSession("claude-cli-aaaaaa", "twin"), bSession("claude-cli-bbbbbb", "solo"), bSession("claude-cli-cccccc", "pair"),
		bSession("claude-cli-dddddd", "pair"), bSession("claude-cli-ffffff", "api work"))
	resolve := func(to string) (target, error) {
		t.Helper()
		var local []task.Agent
		if a, err := s.AgentByHandle(ctx, to); err == nil {
			local = []task.Agent{a}
		} else if found, err := svc.named(ctx, harness.NewPass(), Owner, AgentRequest{Agent: to, AgentsRequest: AgentsRequest{Scope: ScopeMachine}}); err == nil {
			local = found
		}
		return svc.resolve(ctx, to, local, true)
	}
	for to, want := range map[string]string{"solo": "claude-cli-bbbbbb", "claude-cli-bbbbbb": "claude-cli-bbbbbb", "claude-cli-aaaaaa@b": "claude-cli-aaaaaa",
		"twin@b": "claude-cli-aaaaaa", "api work@b": "claude-cli-ffffff"} {
		if r, err := resolve(to); err != nil || r.remote == nil || r.remote.handle != want || r.remote.machine != "b" {
			t.Fatalf("%s: %+v %v", to, r, err)
		}
	}
	if r, err := resolve("lead"); err != nil || r.remote != nil || r.agent.Handle != h["s1"] {
		t.Fatalf("local: %+v %v", r, err)
	}
	_, err := resolve("twin")
	if CodeOf(err) != Conflict || !strings.Contains(err.Error(), h["s2"]+" (cwd /)") ||
		!strings.Contains(err.Error(), "claude-cli-aaaaaa@b (machine b, cwd /b/claude-cli-aaaaaa)") {
		t.Fatal(err)
	}
	if _, err := resolve("pair"); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "claude-cli-cccccc@b") || !strings.Contains(err.Error(), "claude-cli-dddddd@b") {
		t.Fatal(err)
	}
	if _, err := resolve("pair@b"); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "claude-cli-cccccc@b") || !strings.Contains(err.Error(), "claude-cli-dddddd@b") {
		t.Fatal(err)
	}
	// A name works too, but not one in the form of a handle.
	for to, handle := range map[string]bool{"claude-cli-eeeeee@b": true, "claude-cli-0dead0": true, "nobody@b": false, "nobody": false} {
		_, err := resolve(to)
		if err == nil || strings.Contains(err.Error(), "the agent's name works too.") == handle ||
			strings.Contains(err.Error(), "reads this spelling as a handle, never as a name.") != handle {
			t.Fatalf("%s: %v", to, err)
		}
	}
	for to, code := range map[string]Code{"nobody": NotFound, "API @ v2": NotFound, "api work@c": NotFound, "claude-cli-eeeeee@b": NotFound, "claude-cli-eeeeee": NotFound, "claude-cli-0dead0": NotFound, "claude-cli-aaaaaa@c": NotFound, "lead@b": NotFound} {
		if _, err := resolve(to); CodeOf(err) != code {
			t.Fatalf("%s: %v", to, err)
		}
	}
	// A handle that is gone never reaches a session that has it as its name.
	for _, to := range []string{"claude-cli-0dead0", "claude-cli-eeeeee", "claude-cli-eeeeee@b"} {
		if out, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: to, Text: "x"}); CodeOf(err) != NotFound {
			t.Fatalf("%s: %+v %v", to, out, err)
		}
	}
	// The public paths: agents reads; send finds b unreachable; delegate
	// refuses for now.
	read := AgentRequest{Agent: "twin", AgentsRequest: AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}}
	if _, err := svc.Agent(ctx, Agent, read); CodeOf(err) != Conflict {
		t.Fatal(err)
	}
	read.Agent = "solo"
	if d, err := svc.Agent(ctx, Agent, read); err != nil || d.Handle != "claude-cli-bbbbbb@b" || d.Reachable == nil || *d.Reachable {
		t.Fatalf("remote read: %+v %v", d, err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "twin", Text: "x"}); CodeOf(err) != Conflict ||
		!strings.Contains(err.Error(), "claude-cli-aaaaaa@b") {
		t.Fatal(err)
	}
	// B unreachable: the send is held.
	if got, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "solo", Text: "x"}); err != nil || got.Status != task.ForwardQueued ||
		!strings.Contains(got.Note, "Machine b is away.") {
		t.Fatal(got, err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s1", To: "claude-cli-bbbbbb@b", Brief: "b"}); CodeOf(err) != Unavailable {
		t.Fatal(err)
	}
	// A connected agent sees this Mac's agents, and other machines' only
	// with Use all my Macs.
	g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	j, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: "c1", Grant: g.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetGrantScope(ctx, Owner, g.ID, GrantScopeRequest{AllMacs: false, Risky: task.RiskyAgents}); err != nil {
		t.Fatal(err)
	}
	machines := func() int {
		l, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: j.Originator, Scope: ScopeAll})
		if err != nil || len(l.Agents) < 3 {
			t.Fatal(l, err)
		}
		n := 0
		for _, a := range l.Agents {
			if a.Machine != "" {
				n++
			}
		}
		return n
	}
	if n := machines(); n != 0 {
		t.Fatalf("this Mac only: %d sessions of other machines", n)
	}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "solo", AgentsRequest: AgentsRequest{Originator: j.Originator, Scope: ScopeMachine}}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if _, err := svc.SetGrantScope(ctx, Owner, g.ID, GrantScopeRequest{AllMacs: true, Risky: task.RiskyAsk}); err != nil {
		t.Fatal(err)
	}
	if n := machines(); n == 0 {
		t.Fatal("all Macs: no session of another machine")
	}
	if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "solo", AgentsRequest: AgentsRequest{Originator: j.Originator, Scope: ScopeMachine}}); err != nil || d.Handle != "claude-cli-bbbbbb@b" {
		t.Fatal(d, err)
	}
	// A local handle stays local.
	if r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "x"}); err != nil || r.To != h["s2"] {
		t.Fatal(r, err)
	}
}

func TestRemoteNicknameDoesNotResolve(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	peers(t, svc, names, map[string]string{"s1": "lead"})
	m := pairedB(t, s, true)
	unnamed, empty, named := "claude-cli-aaaaaa", "claude-cli-bbbbbb", "claude-cli-cccccc"
	star := task.Nickname(unnamed)
	// A human name equal to the unnamed session's nickname is a recorded name.
	if task.Nickname(empty) == star || task.Nickname(named) == star {
		t.Fatal("the fixture handles must not share the nickname")
	}
	user := bSession(named, star)
	user.Source = task.NameUser
	seeB(svc, m, bSession(unnamed, unnamed), bSession(empty, ""), user)
	l, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "pull:s1", Scope: ScopeAll})
	if err != nil {
		t.Fatal(l, err)
	}
	shown := map[string]AgentView{}
	for _, a := range l.Agents {
		shown[a.Handle] = a
	}
	for _, h := range []string{unnamed, empty} {
		if v := shown[h+"@b"]; string(v.Name) != task.Nickname(h) || v.NameSource != task.NameNickname {
			t.Fatalf("%s: %+v", h, v)
		}
	}
	if v := shown[named+"@b"]; string(v.Name) != star || v.NameSource != task.NameUser {
		t.Fatalf("user name: %+v", v)
	}
	read := func(to string) error {
		_, err := svc.Agent(ctx, Agent, AgentRequest{Agent: to, AgentsRequest: AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}})
		return err
	}
	nick := task.Nickname(empty)
	if err := read(nick); CodeOf(err) != NotFound {
		t.Fatal("agent by nickname:", err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: nick, Text: "x"}); CodeOf(err) != NotFound {
		t.Fatal("send by nickname:", err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s1", To: nick, Brief: "b"}); CodeOf(err) != NotFound {
		t.Fatal("delegate by nickname:", err)
	}
	// By handle, and by the recorded user name (the star name as a human name).
	if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: empty, AgentsRequest: AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}}); err != nil || d.Handle != empty+"@b" {
		t.Fatal(d, err)
	}
	if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: star, AgentsRequest: AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}}); err != nil || d.Handle != named+"@b" {
		t.Fatal("user name:", d, err)
	}
	if got, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: star, Text: "x"}); err != nil || got.To != named+"@b" || got.Status != task.ForwardQueued {
		t.Fatal("send by user name:", got, err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s1", To: star, Brief: "b"}); CodeOf(err) != Unavailable {
		t.Fatal("delegate by user name reaches the transport:", err)
	}
}

func TestLinkAgentsNeedTheScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"s1": "lead"})
	m := pairedB(t, s, false)
	seeB(svc, m, bSession("claude-cli-aaaaaa", "api work"))
	for _, scope := range []string{ScopeAll, ScopeMachine} {
		if l, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: scope}); err != nil || len(l.Agents) != 1 || len(l.NotCovered) != 0 {
			t.Fatal(l, err)
		}
	}
	const denied = "Machine b does not share its sessions."
	in := AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "claude-cli-aaaaaa@b", AgentsRequest: in}); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), denied) {
		t.Fatal(err)
	}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "api work", AgentsRequest: in}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "claude-cli-aaaaaa@b", Text: "x"}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s1", To: "claude-cli-aaaaaa@b", Brief: "b"}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	// On the machine that has the session: the routes need view.
	if _, err := svc.LinkAgent(ctx, MachineGrant{ID: "grant_a"}, h["s1"]); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	fh, err := svc.FederationHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.LinkSend(ctx, MachineGrant{ID: "grant_a"}, fh.Epoch, federation.Send{Key: "fwd_1", To: h["s1"], From: "x", Text: "x",
		Delivery: task.DeliveryQueue, MessageID: "msg_" + strings.Repeat("1", 32), Thread: "thr_" + strings.Repeat("1", 32)}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	// A peer task needs view too, and no project root.
	if _, err := svc.LinkDelegate(ctx, MachineGrant{ID: "grant_a", Scopes: federation.Scopes{Projects: []string{"/"}}}, fh.Epoch,
		federation.Delegate{Key: "fwd_2", To: h["s1"], From: "x", Brief: "b"}); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "did not grant view") {
		t.Fatal(err)
	}
	g := MachineGrant{ID: "grant_a", Scopes: federation.Scopes{View: true}}
	// The receiving side refuses a blank or oversized brief itself.
	for _, brief := range []string{" \n", strings.Repeat("x", task.MaxMessageBody+1)} {
		if _, err := svc.LinkDelegate(ctx, g, fh.Epoch, federation.Delegate{Key: "fwd_3", To: h["s1"], From: "x", Brief: brief}); CodeOf(err) != InvalidArgument ||
			!strings.Contains(err.Error(), "16 KiB") {
			t.Fatalf("brief of %d bytes: %v", len(brief), err)
		}
	}
	if d, err := svc.LinkAgent(ctx, g, h["s1"]); err != nil || d.Handle != h["s1"] || d.NativeKey != "" {
		t.Fatal(d, err)
	}
}

func TestRemoteAgentReadBounded(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	ctx := context.Background()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	svc.SetWaits(Waits{LinkReport: linkReport}) // the bound holds with the report wait
	h := peers(t, svc, names, map[string]string{"s1": "lead"})
	steps := make([]string, 30)
	for i := range steps {
		steps[i] = strings.Repeat("é", 100) + "\nmore"
	}
	ring, _ := json.Marshal(map[string]any{"running": true, "turnId": "t1", "prompt": strings.Repeat("p", 3000), "text": strings.Repeat("t", 3000), "steps": steps})
	if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s1", Waiter: "ws1", Seq: 1, Activity: ring}); err != nil {
		t.Fatal(err)
	}
	g := MachineGrant{ID: "grant_a", Scopes: federation.Scopes{View: true}}
	start := time.Now()
	d, err := svc.LinkAgent(ctx, g, h["s1"])
	if err != nil || time.Since(start) > linkAgentWait {
		t.Fatal(d, err, time.Since(start))
	}
	a := d.Activity
	if a == nil || len(a.Steps) == 0 || len(a.Steps) > federation.MaxAgentLines-2 || len(a.Prompt) != federation.MaxAgentLine || len(a.Text) > federation.MaxAgentLine {
		t.Fatalf("activity: %+v", a)
	}
	for _, step := range a.Steps {
		if len(step) > federation.MaxAgentLine || strings.Contains(step, "\n") {
			t.Fatalf("step: %q", step)
		}
	}
	raw, _ := json.Marshal(d)
	if len(raw) > federation.MaxAgentAnswer {
		t.Fatal(len(raw))
	}
	// Steps and tasks past the bound: the newest steps stay, the other
	// tasks are counted by state.
	many := AgentDetail{AgentView: AgentView{Handle: "h"}, Activity: &AgentActivity{Steps: steps}}
	for range 25 {
		many.Tasks = append(many.Tasks, AgentTaskView{TaskID: "task_x", State: "working"})
	}
	boundAgent(&many)
	if len(many.Tasks) != federation.MaxAgentLines || many.OtherTasks["working"] != 5 || len(many.Activity.Steps) != federation.MaxAgentLines-2 {
		t.Fatalf("tasks: %d %v", len(many.Tasks), many.OtherTasks)
	}
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s1", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	l, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	var exec string
	for _, a := range l.Agents {
		if a.Kind == task.KindExecutor && a.NativeKey == tk.ContextID {
			exec = a.Handle
		}
	}
	for _, handle := range []string{exec, "nobody", "x@y", ""} {
		if _, err := svc.LinkAgent(ctx, g, handle); CodeOf(err) != NotFound && CodeOf(err) != InvalidArgument {
			t.Fatalf("%q: %v", handle, err)
		}
	}
}

// In quarantine this machine's agents see no session of another machine: no
// line, no resolution, no read; the owner's view goes on.
func TestRemoteSessionsInQuarantine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	peers(t, svc, names, map[string]string{"s1": "lead"})
	m := pairedB(t, s, true)
	if _, err := s.DeclareRestored(ctx, 0); err != nil {
		t.Fatal(err)
	}
	seeB(svc, m, bSession("claude-cli-aaaaaa", "new after quarantine"))
	l, err := svc.Agents(ctx, Agent, AgentsRequest{Scope: ScopeAll})
	if err != nil || len(l.Agents) != 1 || strings.Join(l.NotCovered, " ") != inQuarantine {
		t.Fatalf("quarantined listing: %+v %v", l, err)
	}
	in := AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}
	if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "claude-cli-aaaaaa@b", AgentsRequest: in}); CodeOf(err) != Unavailable {
		t.Fatal(err)
	}
	for _, to := range []string{"new after quarantine", "claude-cli-aaaaaa"} {
		if _, err := svc.Agent(ctx, Agent, AgentRequest{Agent: to, AgentsRequest: in}); CodeOf(err) != NotFound {
			t.Fatalf("%s: %v", to, err)
		}
	}
	if st, err := svc.Status(ctx, Owner, StatusRequest{}); err != nil || len(st.Machines) != 1 || st.Machines[0].View == nil {
		t.Fatalf("the owner's view: %+v %v", st.Machines, err)
	}
	// The read itself rechecks: a session resolved before the quarantine
	// is not read.
	r := remoteSession{pairingID: m.PairingID, machine: "b", handle: "claude-cli-aaaaaa"}
	if _, err := svc.remoteAgent(ctx, r); CodeOf(err) != Unavailable {
		t.Fatal(err)
	}
}

// Resolution reads every session of every snapshot, not the listing's first
// 500: a name another machine's session shares past the cut is still a
// conflict, and its qualified handle still resolves.
func TestResolveBeyondTheListingCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	peers(t, svc, names, map[string]string{"s1": "lead", "s2": "twin"})
	var many []StatusAgent
	for i := range maxRemoteSessions {
		many = append(many, bSession(fmt.Sprintf("claude-cli-%06d", i), fmt.Sprintf("n%d", i)))
	}
	seeB(svc, pairedB(t, s, true), many...)
	c, _, err := s.AddMachine(ctx, task.Machine{PairingID: "pai_ccc1", Name: "c", MachineID: "mch_" + strings.Repeat("c", 32), Address: "127.0.0.1:1",
		Pin: strings.Repeat("1", 64), Fingerprint: strings.Repeat("5", 64)}, strings.Repeat("4", 64))
	if err != nil {
		t.Fatal(err)
	}
	if c, err = s.MachinePaired(ctx, c.PairingID, "grant_c", "hep_"+strings.Repeat("e", 32), task.Scopes{View: true}); err != nil {
		t.Fatal(err)
	}
	seeB(svc, c, bSession("claude-cli-cccccc", "twin"))
	l, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeAll})
	if err != nil || len(l.Agents) != 2+maxRemoteSessions || !strings.Contains(strings.Join(l.NotCovered, " "), "1 more sessions on paired machines are left out.") {
		t.Fatalf("listing: %d %v %v", len(l.Agents), l.NotCovered, err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "twin", Text: "x"}); CodeOf(err) != Conflict ||
		!strings.Contains(err.Error(), "claude-cli-cccccc@c (machine c") {
		t.Fatal(err)
	}
	in := AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}
	if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: "claude-cli-cccccc@c", AgentsRequest: in}); err != nil || d.Handle != "claude-cli-cccccc@c" {
		t.Fatal(d, err)
	}
}

// The route's bound starts at its entry: a ledger held busy counts against it.
func TestLinkAgentDeadlineFromEntry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"s1": "one", "s2": "two"})
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "queue", Delivery: "queue"}); err != nil {
		t.Fatal(err)
	}
	held, release, txDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := s.BeginDigest(ctx, "pull:s2", "pull", task.DigestOptions{Fit: func(n []task.Notice) int { close(held); <-release; return len(n) }})
		txDone <- err
	}()
	<-held
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := svc.LinkAgent(ctx, MachineGrant{ID: "grant_a", Scopes: federation.Scopes{View: true}}, h["s1"])
		done <- err
	}()
	select {
	case err := <-done:
		// Unavailable: the held ledger made the read wait out its bound.
		if CodeOf(err) != Unavailable {
			close(release)
			<-txDone
			t.Fatalf("the route ended with %v, not at its bound", err)
		}
	case <-time.After(linkAgentWait + 250*time.Millisecond):
		close(release)
		<-txDone
		t.Fatalf("the route ran past its bound: %v", time.Since(start))
	}
	close(release)
	if err := <-txDone; err != nil {
		t.Fatal(err)
	}
}

// A name with @ that is no qualified handle stays a name of this machine.
func TestLocalNameWithAt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": "API @ v2", "s3": "ops@Home"})
	seeB(svc, pairedB(t, s, true), bSession("claude-cli-aaaaaa", "x"))
	for _, name := range []string{"API @ v2", "ops@Home"} {
		native := map[string]string{"API @ v2": "s2", "ops@Home": "s3"}[name]
		if r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: name, Text: "x"}); err != nil || r.To != h[native] {
			t.Fatalf("send %q: %+v %v", name, r, err)
		}
		if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: name, AgentsRequest: AgentsRequest{Originator: "pull:s1", Scope: ScopeMachine}}); err != nil || d.Handle != h[native] {
			t.Fatalf("read %q: %+v %v", name, d, err)
		}
	}
	for to, want := range map[string]bool{"claude-cli-aaaaaa@b": true, "API @ v2": false, "a@B": false, "a@b c": false, "@b": false, "a b@b": false, "a@": false} {
		if _, _, ok := qualifiedHandle(to); ok != want {
			t.Fatalf("%q: %v", to, ok)
		}
	}
}
