package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

func TestOwnerForgetAuthorityNamesAndRevival(t *testing.T) {
	t.Parallel()
	address := json.RawMessage(`{"home":"fixture"}`)
	svc, store := openRoster(t, pushFake{hosted: map[string][]string{string(address): {"s1", "s2"}}, seen: map[string]harness.Observation{}}, pullFake{names: &sync.Map{}})
	ctx := t.Context()
	a, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:s1", Address: address})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:s2", Address: address})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAgentName(ctx, a.Handle, "old acceptance", task.NameOwner); err != nil {
		t.Fatal(err)
	}
	request := ForgetAgentRequest{Agent: a.Handle, Reason: "Acceptance run ended"}
	for _, role := range []Role{Agent, 0, 99} {
		if _, err := svc.ForgetAgent(ctx, role, request); CodeOf(err) != PermissionDenied {
			t.Fatal(role, err)
		}
	}
	if _, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: a.Handle}); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	request.Agent = "old acceptance"
	request.Scope = ScopeMachine
	forgotten, err := svc.ForgetAgent(ctx, Owner, request)
	if err != nil || forgotten.Status != task.StatusGone || forgotten.Handle != a.Handle || forgotten.ForgetReason != request.Reason {
		t.Fatal(forgotten, err)
	}
	firstAt := forgotten.ForgotAt
	request.Reason = "retry with another reason"
	again, err := svc.ForgetAgent(ctx, Owner, request)
	if err != nil || again.ForgotAt != firstAt || again.ForgetReason != "Acceptance run ended" {
		t.Fatal(again, err)
	}
	// An omitted reason on a no-op repeat does not replace the decision.
	omitted, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: a.Handle})
	if err != nil || omitted.ForgotAt != firstAt || omitted.ForgetReason != "Acceptance run ended" {
		t.Fatal(omitted, err)
	}
	// A loaded thread on the same shared app-server is not a new contact.
	list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(list.Agents) != 1 || list.Agents[0].Handle != b.Handle {
		t.Fatal("listing revived forgotten session", list, err)
	}
	gone, err := svc.Agent(ctx, Owner, AgentRequest{Agent: a.Handle})
	if err != nil || gone.Status != task.StatusGone || gone.ForgetReason != "Acceptance run ended" {
		t.Fatal(gone, err)
	}
	agentView, err := svc.Agent(ctx, Agent, AgentRequest{Agent: a.Handle})
	if err != nil || agentView.ForgetReason != "" || agentView.ForgotAt != "" {
		t.Fatal("owner decision exposed on agent socket", agentView, err)
	}
	for _, calledAt := range []string{"", "2020-01-01T00:00:00Z", firstAt} {
		if out, err := svc.RecordMCP(ctx, Agent, MCPRequest{Originator: "push:s1", Era: EraModern, CalledAt: calledAt}); err != nil || !out.Recorded {
			t.Fatal("old diagnostic rejected", out, err)
		}
		got, err := svc.Agent(ctx, Owner, AgentRequest{Agent: a.Handle})
		if err != nil || got.Status != task.StatusGone || got.ForgotAt != firstAt {
			t.Fatal("old/undated report revived session", got, err)
		}
	}
	for _, calledAt := range []string{"bad timestamp", time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)} {
		if _, err := svc.RecordMCP(ctx, Agent, MCPRequest{Originator: "push:s1", Era: EraModern, CalledAt: calledAt}); CodeOf(err) != InvalidArgument {
			t.Fatal("invalid call time accepted", err)
		}
	}
	if _, err := svc.RecordMCP(ctx, Agent, MCPRequest{Originator: "push:s1", Era: EraModern, CalledAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	live, err := svc.Agent(ctx, Owner, AgentRequest{Agent: a.Handle})
	if err != nil || live.Handle != a.Handle || live.Status == task.StatusGone || live.ForgetReason != "Acceptance run ended" {
		t.Fatal("next MCP contact did not restore the handle", live, err)
	}
	// A shared name must not choose one of two sessions, even if one is gone.
	if err := store.SetAgentName(ctx, b.Handle, "old acceptance", task.NameOwner); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ForgetAgent(ctx, Owner, request); CodeOf(err) != Conflict {
		t.Fatal("ambiguous name accepted", err)
	}
	joined, err := svc.Join(ctx, Agent, JoinRequest{Client: "fixture", Surface: "generic", Connection: "conn", Name: "joined"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: joined.Handle, Reason: "gone"}); CodeOf(err) != InvalidArgument {
		t.Fatal("joined handle forgotten", err)
	}
}

// Simulate a forget arriving after an enumeration snapshot and before its
// registration commits: discovery must check the decision in the ledger.
type forgetDuringObservation struct {
	pushFake
	beforeRegister func()
}

func (p forgetDuringObservation) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	for _, target := range targets {
		if target.Native == "new" {
			p.beforeRegister()
		}
	}
	return p.pushFake.Observe(ctx, pass, targets, activity)
}
func TestEnumerationCannotUndoConcurrentOwnerForget(t *testing.T) {
	t.Parallel()
	address := json.RawMessage(`{"home":"fixture"}`)
	var store *task.Store
	var once sync.Once
	var handle string
	plugin := forgetDuringObservation{pushFake: pushFake{hosted: map[string][]string{string(address): {"seed", "new"}}, seen: map[string]harness.Observation{}}, beforeRegister: func() {
		once.Do(func() {
			a, err := store.RegisterAgent(t.Context(), task.AgentRegistration{Harness: "push", Surface: "cli", NativeKey: "new", Address: address})
			if err != nil {
				t.Fatal(err)
			}
			handle = a.Handle
			if _, err := store.ForgetAgent(t.Context(), handle, "Owner decision during discovery"); err != nil {
				t.Fatal(err)
			}
		})
	}}
	svc, s := openRoster(t, plugin)
	store = s
	if _, err := svc.RegisterAgent(t.Context(), Agent, RegisterAgentRequest{Originator: "push:seed", Address: address}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.Agents(t.Context(), Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(list.Agents) != 1 {
		t.Fatal("discovery undid owner decision", list, err)
	}
	a, err := store.AgentByHandle(t.Context(), handle)
	if err != nil || !a.Forgotten || a.State != task.AgentGone {
		t.Fatal(a, err)
	}
}
