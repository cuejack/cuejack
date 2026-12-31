package service

import (
	"context"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// scopeFixture is a service whose claude provider has a high-permission
// mode, with a connected agent's joined handle.
func scopeFixture(t *testing.T) (*Service, *task.Store, RemoteGrant, Joined) {
	t.Helper()
	svc, store := open(t)
	seed := harness.Catalog{CuejackDefaultMode: "default",
		Modes: []harness.Choice{{ID: "default"}, {ID: "bypassPermissions", HighPermission: true}}}
	svc.profiles = host.StaticProfiles(host.Config{Profiles: []host.Profile{fixtureProfile},
		Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
		Seeds:     map[string]harness.Catalog{"claude": seed}})
	ctx := context.Background()
	g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	j, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	return svc, store, g.RemoteGrant, j
}

func setScope(t *testing.T, svc *Service, id string, allMacs bool, risky string) {
	t.Helper()
	if g, err := svc.SetGrantScope(context.Background(), Owner, id, GrantScopeRequest{AllMacs: allMacs, Risky: risky}); err != nil || g.Risky != risky || g.AllMacs != allMacs {
		t.Fatal(g, err)
	}
}

func denied(t *testing.T, what string, err error, words string) {
	t.Helper()
	if CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), words) {
		t.Fatalf("%s: %v", what, err)
	}
}

// executorOf marks ctx as the calls of tk's executor session (mcp.Nested).
func executorOf(t *testing.T, store *task.Store, tk Task) context.Context {
	t.Helper()
	ctx := context.Background()
	c, err := store.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	inc, err := store.SetIncarnation(ctx, c.SessionID, "inc_"+tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	return WithExecutorSession(ctx, inc)
}

// The default scope is Let its agents decide and all Macs (decisions
// "Risky steps, final", "Use all my Macs default").
func TestGrantScopeDefaults(t *testing.T) {
	t.Parallel()
	_, _, g, _ := scopeFixture(t)
	if !g.AllMacs || g.Risky != task.RiskyAgents {
		t.Fatalf("default scope: %+v", g)
	}
}

func TestModeCeilingPerLevel(t *testing.T) {
	t.Parallel()
	for _, risky := range []string{task.RiskyAsk, task.RiskyAgents, task.RiskyNever} {
		t.Run(risky, func(t *testing.T) {
			svc, store, g, j := scopeFixture(t)
			ctx := context.Background()
			setScope(t, svc, g.ID, false, risky)
			me, cwd := j.Originator, t.TempDir()
			check := func(what string, err error) {
				t.Helper()
				if risky == task.RiskyNever {
					if err != nil {
						t.Fatalf("%s under never: %v", what, err)
					}
					return
				}
				denied(t, what, err, "skip the owner's approvals")
			}
			_, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Provider: "claude", Mode: "bypassPermissions", Brief: "high", Cwd: cwd, Worktree: new(bool)})
			check("new context", err)
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Provider: "claude", Brief: "normal", Cwd: cwd, Worktree: new(bool)})
			if err != nil || tk.HighPermission {
				t.Fatalf("a default mode: %+v %v", tk, err)
			}
			if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, ContextID: tk.ContextID, Brief: "continue", Mode: "default", Key: "control"}); err != nil {
				t.Fatal("a normal continuation:", err)
			}
			_, err = svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, ContextID: tk.ContextID, Brief: "continue high", Mode: "bypassPermissions", Key: "bypass"})
			check("continuation", err)
			if risky != task.RiskyNever {
				if c, _ := store.Context(ctx, tk.ContextID); c.AdjustPending.Mode == "bypassPermissions" || c.Adjust.Mode == "bypassPermissions" {
					t.Fatalf("a refused continuation recorded its mode: %+v", c.AdjustPending)
				}
			}
			_, err = svc.Adjust(ctx, Agent, tk.ContextID, AdjustRequest{Originator: me, Mode: "bypassPermissions"})
			check("adjust mode", err)
		})
	}
}

func TestLimitedDefaultMode(t *testing.T) {
	t.Parallel()
	for _, risky := range []string{task.RiskyAsk, task.RiskyAgents, task.RiskyNever} {
		t.Run(risky, func(t *testing.T) {
			svc, _, g, j := scopeFixture(t)
			seed := harness.Catalog{CuejackDefaultMode: "bypassPermissions", LimitedDefaultMode: "acceptEdits",
				Modes: []harness.Choice{{ID: "default"}, {ID: "acceptEdits"}, {ID: "bypassPermissions", HighPermission: true}}}
			svc.profiles = host.StaticProfiles(host.Config{Profiles: []host.Profile{fixtureProfile},
				Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
				Seeds:     map[string]harness.Catalog{"claude": seed}})
			ctx := context.Background()
			setScope(t, svc, g.ID, false, risky)
			me, cwd := j.Originator, t.TempDir()
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Provider: "claude", Brief: "no mode", Cwd: cwd, Worktree: new(bool)})
			if err != nil {
				t.Fatal(err)
			}
			got := tk
			if got.Options == nil || got.Options.Context == nil {
				t.Fatalf("no options: %+v", got)
			}
			mode, source := got.Options.Context.Resolved["mode"], got.Options.Context.Sources["mode"]
			want, wantSource := "acceptEdits", host.ModeFromLimit
			if risky == task.RiskyNever {
				want, wantSource = "bypassPermissions", host.ModeFromCuejack
			}
			if mode != want || source != wantSource || got.Options.HighPermission != (risky == task.RiskyNever) {
				t.Fatalf("mode %q from %q (high %v), want %q from %q", mode, source, got.Options.HighPermission, want, wantSource)
			}
			_, err = svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Provider: "claude", Mode: "bypassPermissions", Brief: "high", Cwd: cwd, Worktree: new(bool)})
			if risky == task.RiskyNever {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				denied(t, "a requested high mode", err, "skip the owner's approvals")
			}
		})
	}
}

// A provider that allows the limited default but not the high default.
func TestLimitedDefaultWithinTheOwnersModes(t *testing.T) {
	t.Parallel()
	svc, _, g, j := scopeFixture(t)
	seed := harness.Catalog{CuejackDefaultMode: "bypassPermissions", LimitedDefaultMode: "acceptEdits",
		Modes: []harness.Choice{{ID: "default"}, {ID: "acceptEdits"}, {ID: "bypassPermissions", HighPermission: true}}}
	svc.profiles = host.StaticProfiles(host.Config{Profiles: []host.Profile{fixtureProfile},
		Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Modes: []string{"default", "acceptEdits"}}},
		Seeds:     map[string]harness.Catalog{"claude": seed}})
	ctx := context.Background()
	setScope(t, svc, g.ID, false, task.RiskyAgents)
	me, cwd := j.Originator, t.TempDir()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Provider: "claude", Brief: "no mode", Cwd: cwd, Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	if c := tk.Options.Context; c.Resolved["mode"] != "acceptEdits" || c.Sources["mode"] != host.ModeFromLimit {
		t.Fatalf("mode %q from %q", c.Resolved["mode"], c.Sources["mode"])
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Provider: "claude", Mode: "bypassPermissions", Brief: "high", Cwd: cwd, Worktree: new(bool)}); CodeOf(err) == "" {
		t.Fatal("a named high mode ran")
	}
	if _, err := svc.Delegate(ctx, Owner, DelegateRequest{Originator: "owner-cli", Provider: "claude", Brief: "owner", Cwd: cwd, Worktree: new(bool)}); CodeOf(err) != InvalidArgument ||
		!strings.Contains(err.Error(), "the default mode bypassPermissions (Cuejack default) is not allowed") {
		t.Fatalf("the owner's high default: %v", err)
	}
}

func TestRespondPerLevel(t *testing.T) {
	t.Parallel()
	for _, risky := range []string{task.RiskyAsk, task.RiskyAgents, task.RiskyNever} {
		t.Run(risky, func(t *testing.T) {
			svc, store, g, j := scopeFixture(t)
			ctx := context.Background()
			setScope(t, svc, g.ID, false, risky)
			me := j.Originator
			id := askApproval(t, store, delegate(t, svc, me, "k1"))
			_, err := svc.Decide(ctx, Agent, id, DecideRequest{Originator: me, Option: "allow", Reason: "r"})
			if risky != task.RiskyAsk {
				if err != nil {
					t.Fatalf("decide under %s: %v", risky, err)
				}
				return
			}
			denied(t, "decide under ask", err, "Only the owner decides")
			if a, err := svc.Approval(ctx, Owner, "", id); err != nil || !a.Escalated || a.State != "pending" {
				t.Fatalf("not escalated to the owner: %+v %v", a, err)
			}
			if a, err := svc.Decide(ctx, Owner, id, DecideRequest{Option: "allow", Reason: "owner"}); err != nil || a.Decision != "allow" {
				t.Fatalf("the owner's decision: %+v %v", a, err)
			}
			id = askApproval(t, store, delegate(t, svc, me, "k2"))
			if a, err := svc.Decide(ctx, Agent, id, DecideRequest{Originator: me, Escalate: true, Reason: "r"}); err != nil || !a.Escalated {
				t.Fatal("escalate:", a, err)
			}
		})
	}
}

// The origin follows the chain: a context an
// executor starts inherits its own context's origin, through two nesting
// levels, so the grandchild is held to the connected agent's scope: no
// high-permission mode, no other machine, only the owner answers under
// Ask me. An unknown executor session and a revoked grant stop the chain.
func TestOriginFollowsNestedDelegation(t *testing.T) {
	t.Parallel()
	svc, store, g, j := scopeFixture(t)
	ctx := context.Background()
	setScope(t, svc, g.ID, false, task.RiskyAsk)
	parent, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: j.Originator, Provider: "claude", Brief: "parent", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	// Level 1: the parent's executor, under its own native originator.
	one := executorOf(t, store, parent)
	_, err = svc.Delegate(one, Agent, DelegateRequest{Originator: "claude:child-1", Provider: "claude", Mode: "bypassPermissions", Brief: "c1 high", Cwd: t.TempDir(), Worktree: new(bool)})
	denied(t, "level 1 high mode", err, "skip the owner's approvals")
	child, err := svc.Delegate(one, Agent, DelegateRequest{Originator: "claude:child-1", Provider: "claude", Brief: "child", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	if o, err := store.ContextOrigin(ctx, child.ContextID); err != nil || o.Grant != g.ID {
		t.Fatalf("the child's origin: %+v %v", o, err)
	}
	// Level 2: the child's executor.
	two := executorOf(t, store, child)
	_, err = svc.Delegate(two, Agent, DelegateRequest{Originator: "claude:child-2", Provider: "claude", Mode: "bypassPermissions", Brief: "c2 high", Cwd: t.TempDir(), Worktree: new(bool)})
	denied(t, "level 2 high mode", err, "skip the owner's approvals")
	_, err = svc.Delegate(two, Agent, DelegateRequest{Originator: "claude:child-2", Machine: "mbp", Provider: "claude", Brief: "away", Cwd: "/x"})
	denied(t, "level 2 other machine", err, "only this computer")
	grandchild, err := svc.Delegate(two, Agent, DelegateRequest{Originator: "claude:child-2", Profile: "fake", Brief: "grandchild", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	id := askApproval(t, store, grandchild)
	_, err = svc.Decide(two, Agent, id, DecideRequest{Originator: "claude:child-2", Option: "allow", Reason: "r"})
	denied(t, "level 2 decide under ask", err, "Only the owner decides")
	// The owner's own chain has no limit.
	own, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "claude:owner-session", Provider: "claude", Brief: "own", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	if tk, err := svc.Delegate(executorOf(t, store, own), Agent, DelegateRequest{Originator: "claude:own-child", Provider: "claude", Mode: "bypassPermissions",
		Brief: "own high", Cwd: t.TempDir(), Worktree: new(bool)}); err != nil || !tk.HighPermission {
		t.Fatalf("the owner's chain: %+v %v", tk, err)
	} else {
		// The roster reads every executor's context in one query and
		// marks the high-permission one, as one agent's read does.
		list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine, Gone: true})
		if err != nil {
			t.Fatal(err)
		}
		high := map[string]bool{}
		for _, a := range list.Agents {
			if a.Kind == task.KindExecutor {
				high[a.NativeKey] = a.HighPermission
				d, err := svc.Agent(ctx, Owner, AgentRequest{AgentsRequest: AgentsRequest{Scope: ScopeMachine, Gone: true}, Agent: a.Handle})
				if err != nil || d.HighPermission != a.HighPermission {
					t.Fatalf("agent %s: %v, list %v: %v", a.Handle, d.HighPermission, a.HighPermission, err)
				}
			}
		}
		if mark, ok := high[tk.ContextID]; !ok || !mark || high[own.ContextID] {
			t.Fatalf("the roster's marks: %v", high)
		}
	}
	// An executor session Cuejack does not know is refused.
	_, err = svc.Delegate(WithExecutorSession(ctx, "inc_unknown"), Agent, DelegateRequest{Originator: "claude:x", Profile: "fake", Brief: "x", Cwd: t.TempDir(), Worktree: new(bool)})
	denied(t, "unknown session", err, "does not know the executor session")
	// Revoked: the chain takes no new work, at any level.
	if _, err := svc.RevokeGrant(ctx, Owner, g.ID); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Delegate(two, Agent, DelegateRequest{Originator: "claude:child-2", Profile: "fake", Brief: "after", Cwd: t.TempDir(), Worktree: new(bool)})
	denied(t, "revoked chain delegate", err, "was revoked")
	_, err = svc.Message(one, Agent, child.ID, MessageRequest{Originator: "claude:child-1", Text: "more"})
	denied(t, "revoked chain message", err, "was revoked")
}

func TestUseAllMyMacs(t *testing.T) {
	t.Parallel()
	svc, _, g, j := scopeFixture(t)
	ctx := context.Background()
	setScope(t, svc, g.ID, false, task.RiskyAgents)
	_, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: j.Originator, Machine: "mbp", Provider: "claude", Brief: "b", Cwd: "/x"})
	denied(t, "delegate machine", err, "only this computer")
	_, err = svc.Send(ctx, Agent, SendRequest{Originator: j.Originator, To: "s1@mbp", Text: "hi"})
	denied(t, "send to another machine", err, "only this computer")
	setScope(t, svc, g.ID, true, task.RiskyAgents)
	if _, err = svc.Delegate(ctx, Agent, DelegateRequest{Originator: j.Originator, Machine: "mbp", Provider: "claude", Brief: "b", Cwd: "/x"}); CodeOf(err) != NotFound {
		t.Fatal("all Macs:", err)
	}
	// Scope changes are the owner's, and a revoked grant keeps its scope.
	if _, err := svc.SetGrantScope(ctx, Agent, g.ID, GrantScopeRequest{Risky: task.RiskyNever}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	if _, err := svc.SetGrantScope(ctx, Owner, g.ID, GrantScopeRequest{Risky: "sometimes"}); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	if _, err := svc.RevokeGrant(ctx, Owner, g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetGrantScope(ctx, Owner, g.ID, GrantScopeRequest{Risky: task.RiskyNever}); CodeOf(err) != Conflict {
		t.Fatal(err)
	}
}

// Another machine's request carries a level (federation intake): its new
// context records it and admitMode holds it there; without one, a machine
// grant keeps its behavior.
func TestCarriedOriginOnIntake(t *testing.T) {
	t.Parallel()
	svc, store, _, _ := scopeFixture(t)
	ctx := context.Background()
	link := task.LinkOriginator("grant_machine1")
	carried := withOrigin(ctx, task.Origin{Risky: task.RiskyAsk})
	_, err := svc.Delegate(carried, Agent, DelegateRequest{Originator: link, Provider: "claude", Mode: "bypassPermissions", Brief: "high", Cwd: t.TempDir(), Worktree: new(bool)})
	denied(t, "carried ask", err, "skip the owner's approvals")
	tk, err := svc.Delegate(carried, Agent, DelegateRequest{Originator: link, Provider: "claude", Brief: "safe", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	if o, err := store.ContextOrigin(ctx, tk.ContextID); err != nil || o.Risky != task.RiskyAsk || o.AllMacs {
		t.Fatalf("recorded origin: %+v %v", o, err)
	}
	// Later calls of the link carry no origin; the context's holds.
	_, err = svc.Adjust(ctx, Agent, tk.ContextID, AdjustRequest{Originator: link, Mode: "bypassPermissions"})
	denied(t, "adjust on a carried context", err, "skip the owner's approvals")
	id := askApproval(t, store, func() Task {
		out, err := svc.Delegate(carried, Agent, DelegateRequest{Originator: link, Profile: "fake", Brief: "f", Cwd: t.TempDir(), Worktree: new(bool)})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}())
	_, err = svc.Decide(ctx, Agent, id, DecideRequest{Originator: link, Option: "allow", Reason: "r"})
	denied(t, "decide on a carried ask context", err, "Only the owner decides")
}

// A connected agent sees and reaches every agent of this Mac, as a local
// caller does: local sessions and other grants' conversations.
func TestGrantSeesThisMac(t *testing.T) {
	t.Parallel()
	svc, _, _, j := scopeFixture(t)
	ctx := context.Background()
	local := join(t, svc, "c-local")
	g2, _ := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "other"})
	other, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: "grant:" + g2.ID, Grant: g2.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: j.Originator, Scope: ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, a := range list.Agents {
		seen[a.Handle] = true
	}
	if !seen[local.Handle] || !seen[other.Handle] {
		t.Fatalf("a grant does not see this Mac's agents: %+v", list.Agents)
	}
	for _, to := range []string{local.Handle, other.Handle} {
		if _, err := svc.Send(ctx, Agent, SendRequest{Originator: j.Originator, To: to, Text: "hello " + to}); err != nil {
			t.Fatal(to, err)
		}
	}
}

// A machine grant (federation) keeps its behavior: its link handle has no
// origin of its own, so without a carried one it delegates in a
// high-permission mode and decides one-time options as before.
func TestMachineGrantUnaffected(t *testing.T) {
	t.Parallel()
	svc, store, _, _ := scopeFixture(t)
	ctx := context.Background()
	link := task.LinkOriginator("grant_machine1")
	if o, err := store.OriginOf(ctx, link); o != (task.Origin{}) || err != nil {
		t.Fatal(o, err)
	}
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: link, Provider: "claude", Mode: "bypassPermissions", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil || !tk.HighPermission {
		t.Fatal(tk, err)
	}
	approval := askApproval(t, store, delegate(t, svc, link, "k"))
	if _, err := svc.Decide(ctx, Agent, approval, DecideRequest{Originator: link, Option: "allow", Reason: "r"}); err != nil {
		t.Fatal(err)
	}
}

// Work in a connected agent's chain claims
// only tasks of that chain (one origin comparison in the claim's
// transaction). A task of the owner's own chain is refused, so its
// unlimited origin never reaches the claimer's bypass continuation or
// approval answer. A task of its own chain moves, and a decision on it
// follows the chain's level; an owner's session still claims as before.
func TestClaimStaysInItsChain(t *testing.T) {
	t.Parallel()
	svc, store, g, j := scopeFixture(t)
	ctx := context.Background()
	setScope(t, svc, g.ID, false, task.RiskyAsk)
	parent, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: j.Originator, Provider: "claude", Brief: "parent", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	nested, native := executorOf(t, store, parent), "claude:nested-native"
	own, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "claude:owner-session", Provider: "claude", Brief: "owner", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Claim(nested, Agent, ClaimRequest{Originator: native, TaskIDs: []string{own.ID}}); CodeOf(err) != NotFound {
		t.Fatalf("claim of another chain: %v", err)
	}
	id := askApproval(t, store, own)
	_, err = svc.Decide(nested, Agent, id, DecideRequest{Originator: native, Option: "allow", Reason: "r"})
	if c := CodeOf(err); c != NotFound && c != PermissionDenied {
		t.Fatalf("decide on the owner's task: %v", err)
	}
	if a, _ := svc.Approval(ctx, Owner, "", id); a.Decision != "" {
		t.Fatalf("decided: %+v", a)
	}
	_, err = svc.Delegate(nested, Agent, DelegateRequest{Originator: native, ContextID: own.ContextID, Brief: "high", Mode: "bypassPermissions", Key: "high"})
	if err == nil {
		t.Fatal("a continuation of the owner's context")
	}
	if c, _ := store.Context(ctx, own.ContextID); c.AdjustPending.Mode == "bypassPermissions" {
		t.Fatalf("recorded %+v", c.AdjustPending)
	}
	// Its own chain: the agent's other task moves to the executor, and the
	// level holds for a decision on it.
	sibling := delegate(t, svc, j.Originator, "sibling")
	if _, err := svc.Claim(nested, Agent, ClaimRequest{Originator: native, TaskIDs: []string{sibling.ID}}); err != nil {
		t.Fatal("claim in its chain:", err)
	}
	id = askApproval(t, store, sibling)
	_, err = svc.Decide(nested, Agent, id, DecideRequest{Originator: native, Option: "allow", Reason: "r"})
	denied(t, "decide on a claimed task under ask", err, "Only the owner decides")
	setScope(t, svc, g.ID, false, task.RiskyAgents)
	id = askApproval(t, store, delegate(t, svc, j.Originator, "sibling-2"))
	if _, err := svc.Claim(nested, Agent, ClaimRequest{Originator: native, TaskIDs: []string{store2Task(t, store, id)}}); err != nil {
		t.Fatal(err)
	}
	if a, err := svc.Decide(nested, Agent, id, DecideRequest{Originator: native, Option: "allow", Reason: "r"}); err != nil || a.Decision != "allow" {
		t.Fatalf("decide on a claimed task under agents: %+v %v", a, err)
	}
	// An owner's session claims as before, any chain's task included.
	if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "claude:owner-2", TaskIDs: []string{own.ID, sibling.ID}}); err != nil {
		t.Fatal(err)
	}
}

// store2Task is the task of an approval.
func store2Task(t *testing.T, store *task.Store, approval string) string {
	t.Helper()
	a, err := store.Approval(context.Background(), "", approval)
	if err != nil {
		t.Fatal(err)
	}
	return a.TaskID
}

// On the receiving side, a request of another
// machine carries the sending grant's level now, which holds for that
// request unless the chain's root holds a newer revision; recording it on
// the root is the accepted request's transaction's (task.ReceiptIn.Carried,
// TestEveryControlCarriesTheLevel), so a request without a receipt changes
// nothing, and a descendant reads the root.
func TestCarriedLevelFollowsTheSender(t *testing.T) {
	t.Parallel()
	svc, store, _, _ := scopeFixture(t)
	ctx := context.Background()
	link := task.LinkOriginator("grant_machine1")
	ask3 := withOrigin(ctx, task.Origin{Risky: task.RiskyAsk, AllMacs: true, Revision: 3})
	root, err := svc.Delegate(ask3, Agent, DelegateRequest{Originator: link, Provider: "claude", Brief: "root", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.Delegate(executorOf(t, store, root), Agent, DelegateRequest{Originator: "claude:b-child", Provider: "claude", Brief: "child", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	if o, err := store.ContextOrigin(ctx, child.ContextID); err != nil || o.Context != root.ContextID || o.Risky != task.RiskyAsk || o.Revision != 3 {
		t.Fatalf("the child's origin: %+v %v", o, err)
	}
	// An older request under Never ask does not lift the root's Ask me.
	never2 := withOrigin(ctx, task.Origin{Risky: task.RiskyNever, AllMacs: true, Revision: 2})
	_, err = svc.Adjust(never2, Agent, root.ContextID, AdjustRequest{Originator: link, Mode: "bypassPermissions"})
	denied(t, "an older request", err, "skip the owner's approvals")
	// A newer one holds for itself; the root keeps its level until an
	// accepted request of another machine records one.
	never4 := withOrigin(ctx, task.Origin{Risky: task.RiskyNever, AllMacs: true, Revision: 4})
	if _, err := svc.Adjust(never4, Agent, root.ContextID, AdjustRequest{Originator: link, Mode: "bypassPermissions"}); err != nil {
		t.Fatal("a newer request:", err)
	}
	if o, err := store.ContextOrigin(ctx, root.ContextID); err != nil || o.Risky != task.RiskyAsk || o.Revision != 3 {
		t.Fatalf("a request without a receipt changed the root: %+v %v", o, err)
	}
	_, err = svc.Adjust(executorOf(t, store, root), Agent, child.ContextID, AdjustRequest{Originator: "claude:b-child", Mode: "bypassPermissions"})
	denied(t, "the child", err, "skip the owner's approvals")
	// A request without a level (an older sender) keeps the root's.
	_, err = svc.Adjust(ctx, Agent, root.ContextID, AdjustRequest{Originator: link, Mode: "bypassPermissions"})
	denied(t, "no level", err, "skip the owner's approvals")
}

func TestConnectedAgentOnTheRoster(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "ChatGPT"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GrantByToken(ctx, task.TokenHash(g.Token)); err != nil {
		t.Fatal(err)
	}
	j, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: j.Originator, Scope: ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	var own *AgentView
	for i := range list.Agents {
		if list.Agents[i].You {
			own = &list.Agents[i]
		}
	}
	if own == nil || own.Status != task.StatusConnected || own.LastActive == "" || own.LastActiveAgo == "" || strings.Contains(own.Why, MayStillRun) {
		t.Fatalf("own row: %+v", own)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Handle == j.Handle {
					found = a.Status == task.StatusConnected && a.LastSeen != "" && a.LastActive == ""
					if !found {
						t.Fatalf("status node: %+v", a)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("no status node for the connected agent")
	}
}
