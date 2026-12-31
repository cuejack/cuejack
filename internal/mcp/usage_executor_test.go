package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A relayed Codex executor with nested delegation counts its usage once.
// The conditional variant, a root report without the marker for a session
// that also has a joined registration, is a known residual; it is not
// asserted here.
func TestNestedExecutorUsageCountsOnce(t *testing.T) {
	dir := stateDir(t)
	var svc *service.Service
	startRelayDaemon(t, dir, daemonOptions{relay: func(s *service.Service) local.MCPRelay {
		svc = s
		return NewRelayed(AgentService(s), relayPlugins(), "test", nil)
	}})
	ctx := context.Background()
	inc, tk := executorSession(t, dir, "orch")
	settings, err := svc.Settings(ctx, service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err = svc.UpdateSettings(ctx, service.Owner, service.SettingsPatch{Revision: &settings.Revision, NestedDelegation: &on}); err != nil {
		t.Fatal(err)
	}
	st := ledger(t, dir)
	c, err := st.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	count := func(n int64) harness.TokenCount { return harness.TokenCount{State: harness.TokensReported, Value: n} }
	d := codex.Plugin{}.UsageReports().Recorded()
	u := &task.ObservedUsage{State: task.UsageReported, Provider: "codex", Declared: &d, TurnUsage: harness.TurnUsage{Decoder: "codex-acp.1", Source: harness.SourceModelUsage, Models: []harness.ModelUsage{{Model: "gpt-test", ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn, Input: count(10), Output: count(2), CacheRead: count(0), CacheWrite: count(0), Reasoning: count(0)}}}}
	if err := st.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, Seq: 1, AttemptID: a.ID, Turn: 1}, {Kind: task.ObsTurnEnd, Seq: 2, Turn: 1, StopReason: "end_turn", Usage: u}}); err != nil {
		t.Fatal(err)
	}
	// The hook's root session id is retained even for an executor's child.
	const native = "executor-native"
	hook := func(nonce string, child bool) []byte {
		agent := ""
		if child {
			agent = "child-1-agent"
		}
		raw, _ := json.Marshal(map[string]any{"hook_event_name": "PostModelRequest", "session_id": native, "turn_id": "t1", "agent_id": agent, "model": "gpt-test", "token_usage": map[string]int{"input_tokens": 10, "cached_input_tokens": 0, "cache_write_input_tokens": 0, "output_tokens": 2, "reasoning_output_tokens": 0}})
		h, ok := (codex.Plugin{}).ReadUsageHook(raw, false, nonce, time.Now())
		if !ok {
			t.Fatal("no hook report")
		}
		body, _ := json.Marshal(service.SpoolReport{Tokens: service.TokensReport{Session: h.Session, Integration: h.Integration, Projection: codex.ReportProjectionID, Items: []json.RawMessage{h.Item}}})
		return body
	}
	// Negative control: a child hook without an executor environment is held
	// while young, then refused, with one permanent loss entry and no row.
	body := hook("child-1", true)
	if held, err := svc.ApplySpoolReport(ctx, "spool-before", body, true); err != nil || !held {
		t.Fatal(held, err)
	}
	if held, err := svc.ApplySpoolReport(ctx, "spool-before", body, false); err != nil || held {
		t.Fatal(held, err)
	}
	before, err := svc.Usage(ctx, service.Owner, service.UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if l := before.Machines[0].Loss; *before.Total.Input.Tokens != 10 || before.Total.Records != 1 || len(l) != 1 ||
		l[0].Reason != task.RefusedNotRegistered || l[0].Scope != service.UsageScopeOutside {
		t.Fatalf("before=%+v", before)
	}
	// The executor relay has no Join callback or Load. It still has the
	// production RegisterOriginator callback and a pinned Codex home.
	relay := startRelay(t, dir, local.RelayDescriptor{Client: "codex", Executor: true, Incarnation: inc, Home: filepath.Join(t.TempDir(), "codex-home")}, 0)
	relay.initialize("codex", false)
	ok(t, relay.tool("1", "tasks", map[string]any{}, map[string]any{"threadId": native, "sessionId": native}))
	if known, err := st.HasRecord(ctx, "codex:"+native); err != nil || !known {
		t.Fatalf("the executor's tool call wrote no delivery registration: %v, %v", known, err)
	}
	// With the marker nothing was published for the executor's session,
	// so nothing is applied here. A second child report without it is
	// refused as the first was.
	if held, err := svc.ApplySpoolReport(ctx, "spool-after", hook("child-2", true), false); err != nil || held {
		t.Fatal(held, err)
	}
	after, err := svc.Usage(ctx, service.Owner, service.UsageQuery{By: service.UsageBySession})
	if err != nil {
		t.Fatal(err)
	}
	if *after.Total.Input.Tokens != 10 || after.Total.Records != 1 || len(after.Groups) != 1 {
		t.Fatalf("input=%d records=%d; want 10 and 1", *after.Total.Input.Tokens, after.Total.Records)
	}
	if l := after.Machines[0].Loss; len(l) != 1 || l[0].Reason != task.RefusedNotRegistered || l[0].Count != 2 || l[0].Scope != service.UsageScopeOutside {
		t.Fatalf("loss = %+v", l)
	}
	if _, _, err := st.UsageSeriesOf(ctx, "codex:"+native); err != task.ErrNotFound {
		t.Fatalf("the executor's session has a series: %v", err)
	}
}
