package mcp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// executorSession delegates a task for originator on the daemon of dir and
// returns its executor session's host incarnation: what an executor's own
// Cuejack MCP server names (CUEJACK_SESSION_INCARNATION).
func executorSession(t *testing.T, dir, originator string) (string, service.Task) {
	t.Helper()
	ctx := context.Background()
	c := local.NewClient(dir, service.Agent)
	defer c.Close()
	tk, err := c.Delegate(ctx, service.DelegateRequest{Originator: originator, Profile: "fake", Brief: "parent", Cwd: repo(t), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	return incarnationOf(t, dir, tk), tk
}

// incarnationOf sets (or reads) the host incarnation of a task's session.
func incarnationOf(t *testing.T, dir string, tk service.Task) string {
	t.Helper()
	ctx := context.Background()
	st, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c, err := st.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	inc, err := st.SetIncarnation(ctx, c.SessionID, "inc_"+tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	return inc
}

// Through the real relayed server: with nested
// delegation on, an executor's own Cuejack MCP server that names no
// session is refused, and one that names the session of a connected
// agent's executor is held to that agent's scope (service-grants.md).
func TestNestedExecutorKeepsTheOrigin(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	var svc *service.Service
	startRelayDaemon(t, dir, daemonOptions{relay: func(s *service.Service) local.MCPRelay {
		svc = s
		svc.SetProfiles(host.StaticProfiles(host.Config{Profiles: []host.Profile{{Name: "fake", Purpose: "p", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
			Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
			Seeds:     map[string]harness.Catalog{"claude": {CuejackDefaultMode: "default", Modes: []harness.Choice{{ID: "default"}, {ID: "bypassPermissions", HighPermission: true}}}}}))
		return NewRelayed(AgentService(s), relayPlugins(), "test", nil)
	}})
	ctx := context.Background()
	g, err := svc.CreateGrant(ctx, service.Owner, service.GrantRequest{Name: "cloud"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetGrantScope(ctx, service.Owner, g.ID, service.GrantScopeRequest{AllMacs: false, Risky: task.RiskyAsk}); err != nil {
		t.Fatal(err)
	}
	j, err := svc.Join(ctx, service.Agent, service.JoinRequest{Client: "tool", Surface: service.SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: j.Originator, Provider: "claude", Brief: "parent", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := svc.Settings(ctx, service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err = svc.UpdateSettings(ctx, service.Owner, service.SettingsPatch{Revision: &settings.Revision, NestedDelegation: &on}); err != nil {
		t.Fatal(err)
	}
	high := map[string]any{"provider": "claude", "mode": "bypassPermissions", "cwd": t.TempDir(), "brief": "nested bypass", "worktree": false}
	unnamed := startRelay(t, dir, local.RelayDescriptor{Originator: "synthetic-child-session", Executor: true}, 0)
	unnamed.initialize("probe", false)
	fails(t, unnamed.tool("1", "delegate", high, nil), service.PermissionDenied)
	named := startRelay(t, dir, local.RelayDescriptor{Originator: "synthetic-child-session", Executor: true, Incarnation: incarnationOf(t, dir, parent)}, 0)
	named.initialize("probe", false)
	r := named.tool("2", "delegate", high, nil)
	fails(t, r, service.PermissionDenied)
	if !strings.Contains(r.Text, "skip the owner's approvals") {
		t.Fatal(r.Text)
	}
	ok(t, named.tool("3", "delegate", map[string]any{"provider": "claude", "cwd": t.TempDir(), "brief": "nested safe", "worktree": false}, nil))
}

// Through the real relayed server: a named
// executor session under an Ask me grant cannot claim a task of the
// owner's own chain by its id, so it cannot continue that context in a
// high-permission mode.
func TestNestedClaimStaysInItsChain(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	var svc *service.Service
	startRelayDaemon(t, dir, daemonOptions{relay: func(s *service.Service) local.MCPRelay {
		svc = s
		s.SetProfiles(host.StaticProfiles(host.Config{Profiles: []host.Profile{{Name: "fake", Purpose: "p", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
			Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
			Seeds:     map[string]harness.Catalog{"claude": {CuejackDefaultMode: "default", Modes: []harness.Choice{{ID: "default"}, {ID: "bypassPermissions", HighPermission: true}}}}}))
		return NewRelayed(AgentService(s), relayPlugins(), "test", nil)
	}})
	ctx := context.Background()
	g, err := svc.CreateGrant(ctx, service.Owner, service.GrantRequest{Name: "cloud"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetGrantScope(ctx, service.Owner, g.ID, service.GrantScopeRequest{AllMacs: false, Risky: task.RiskyAsk}); err != nil {
		t.Fatal(err)
	}
	j, err := svc.Join(ctx, service.Agent, service.JoinRequest{Client: "tool", Surface: service.SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: j.Originator, Provider: "claude", Brief: "parent", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	own, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "claude:owner-session", Provider: "claude", Brief: "owner task", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := svc.Settings(ctx, service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err = svc.UpdateSettings(ctx, service.Owner, service.SettingsPatch{Revision: &settings.Revision, NestedDelegation: &on}); err != nil {
		t.Fatal(err)
	}
	child := startRelay(t, dir, local.RelayDescriptor{Originator: "synthetic-child", Executor: true, Incarnation: incarnationOf(t, dir, parent)}, 0)
	child.initialize("probe", false)
	fails(t, child.tool("1", "delegate", map[string]any{"provider": "claude", "mode": "bypassPermissions", "cwd": t.TempDir(), "brief": "control", "worktree": false}, nil), service.PermissionDenied)
	fails(t, child.tool("2", "claim", map[string]any{"taskIds": []string{own.ID}}, nil), service.NotFound)
	if r := child.tool("3", "delegate", map[string]any{"contextId": own.ContextID, "mode": "bypassPermissions", "brief": "after claim"}, nil); !r.IsError {
		t.Fatalf("continued the owner's context: %s", r.Text)
	}
}
