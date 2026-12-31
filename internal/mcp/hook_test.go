package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// awaitApproval delegates a task from thread and puts an approval request
// of its executor in the ledger, as the executor driver would: one pending
// notice for the thread.
func awaitApproval(t *testing.T, p *acp.Peer, dir, thread string) string {
	t.Helper()
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": t.TempDir(), "brief": "b", "worktree": false},
		map[string]any{"threadId": thread}))
	store := ledger(t, dir)
	ctx := context.Background()
	c, err := store.Context(ctx, d["contextId"].(string))
	if err != nil {
		t.Fatal(err)
	}
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}})
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	return d["taskId"].(string)
}

// The hook tool is not listed but answers.
func TestHookToolHandsTheDigestOnce(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	p := originatorPeer(t, dir, &codex.Binder{})
	tools := call(t, p, "tools/list", nil)["tools"].([]any)
	var names []string
	for _, tool := range tools {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	slices.Sort(names)
	if !slices.Equal(names, toolNames) || slices.Contains(names, HookToolName) {
		t.Fatalf("tools/list = %v", names)
	}
	meta := map[string]any{"threadId": "thr-h"}
	hook := func(event string) toolResult {
		t.Helper()
		r := use(t, p, HookToolName, map[string]any{"event": event, "turn_id": "turn-1"}, meta)
		if r.IsError || r.Structured != nil {
			t.Fatalf("hook %s = %+v", event, r)
		}
		return r
	}
	if r := hook(harness.HookStop); r.Text != "" {
		t.Fatalf("nothing pending, Stop = %q", r.Text)
	}
	taskID := awaitApproval(t, p, dir, "thr-h")
	var stop struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(hook(harness.HookStop).Text), &stop); err != nil || stop.Decision != "block" ||
		!strings.Contains(stop.Reason, taskID) || !strings.Contains(stop.Reason, "approval appr_") {
		t.Fatalf("Stop = %+v, %v", stop, err)
	}
	if r := hook(harness.HookStop); r.Text != "" {
		t.Fatalf("a second Stop = %q", r.Text)
	}
	if n := ok(t, use(t, p, "notices", nil, meta))["notices"].([]any); len(n) != 0 {
		t.Fatalf("a handed notice is still pending: %v", n)
	}
	second := awaitApproval(t, p, dir, "thr-h")
	var start struct {
		Out struct{ HookEventName, AdditionalContext string } `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(hook(harness.HookPromptSubmit).Text), &start); err != nil ||
		start.Out.HookEventName != harness.HookPromptSubmit || !strings.Contains(start.Out.AdditionalContext, second) {
		t.Fatalf("UserPromptSubmit = %+v, %v", start, err)
	}
	awaitApproval(t, p, dir, "thr-h")
	fails(t, use(t, p, HookToolName, map[string]any{"event": "PreToolUse"}, meta), service.InvalidArgument)
	// The state-only events answer at once and hand nothing.
	for _, event := range []string{harness.HookSessionStart, harness.HookInterrupt, harness.HookPermission} {
		if r := use(t, p, HookToolName, map[string]any{"event": event, "turn_id": "t-x"}, meta); r.IsError || r.Text != "" {
			t.Fatalf("%s = %+v", event, r)
		}
	}
	page, err := agentOf(t, dir).Notices(context.Background(), service.NoticesRequest{Originator: "codex:thr-h"}, 0)
	if err != nil || len(page.Notices) != 1 {
		t.Fatalf("a refused event took notices: %+v, %v", page, err)
	}
}

// PostToolUse answers with a pointer while notices are not delivered;
// nothing is handed.
func TestHookToolPointsAfterAToolCall(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	p := originatorPeer(t, dir, &codex.Binder{})
	meta := map[string]any{"threadId": "thr-p"}
	post := func() string {
		t.Helper()
		r := use(t, p, HookToolName, map[string]any{"event": harness.HookPostToolUse, "turn_id": "turn-1", "session_id": "thr-p", "tool_name": "shell"}, meta)
		if r.IsError {
			t.Fatalf("PostToolUse = %+v", r)
		}
		return r.Text
	}
	if got := post(); got != "" {
		t.Fatalf("nothing pending: %q", got)
	}
	taskID := awaitApproval(t, p, dir, "thr-p")
	var out struct {
		Out struct{ HookEventName, AdditionalContext string } `json:"hookSpecificOutput"`
	}
	text := post()
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.Out.HookEventName != harness.HookPostToolUse ||
		out.Out.AdditionalContext != "Read 1 pending Cuejack notice now with the mcp__cuejack__notices tool: it can change your current work." ||
		strings.Contains(text, taskID) || strings.Contains(text, "appr_") {
		t.Fatalf("PostToolUse = %s, %v", text, err)
	}
	if again := post(); again != text {
		t.Fatalf("an ignored pointer is not repeated: %q", again)
	}
	var stop struct{ Decision, Reason string }
	r := use(t, p, HookToolName, map[string]any{"event": harness.HookStop, "turn_id": "turn-1"}, meta)
	if err := json.Unmarshal([]byte(r.Text), &stop); err != nil || stop.Decision != "block" || !strings.Contains(stop.Reason, taskID) {
		t.Fatalf("Stop after the pointer = %+v, %v", stop, err)
	}
	// A notice the session pulled is delivered: no pointer and no Stop
	// hand for it.
	second := awaitApproval(t, p, dir, "thr-p")
	if n := ok(t, use(t, p, "notices", nil, meta))["notices"].([]any); len(n) != 1 {
		t.Fatalf("pull = %v", n)
	}
	if got := post(); got != "" {
		t.Fatalf("a pulled notice was pointed at: %q", got)
	}
	if r := use(t, p, HookToolName, map[string]any{"event": harness.HookStop, "turn_id": "turn-2"}, meta); r.Text != "" || strings.Contains(r.Text, second) {
		t.Fatalf("Stop handed a pulled notice again: %q", r.Text)
	}
}

func TestHookToolInAnExecutorGivesNothing(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	p := originatorPeer(t, dir, &codex.Binder{})
	awaitApproval(t, p, dir, "thr-x")
	allowed := func(context.Context) (bool, error) { return true, nil }
	executor := originatorPeer(t, dir, Nested{Inner: &codex.Binder{}, Allowed: allowed})
	r := use(t, executor, HookToolName, map[string]any{"event": harness.HookStop, "turn_id": "t"}, map[string]any{"threadId": "thr-x"})
	if r.IsError || r.Text != "" {
		t.Fatalf("executor hook = %+v", r)
	}
	if n := ok(t, use(t, p, "notices", nil, map[string]any{"threadId": "thr-x"}))["notices"].([]any); len(n) != 1 {
		t.Fatalf("the executor's hook took notices: %v", n)
	}
}

// slowBinder binds after delay, or fails when its context ends first.
type slowBinder struct{ delay time.Duration }

func (b slowBinder) Bind(ctx context.Context, c harness.Call) (string, json.RawMessage, error) {
	select {
	case <-ctx.Done():
		return "", nil, ctx.Err()
	case <-time.After(b.delay):
		return "codex:thr-slow", c.Arguments, nil
	}
}

// recordingService answers Hook with a digest and records when it was asked.
type recordingService struct {
	Service
	mu sync.Mutex
	at []time.Duration
	t0 time.Time
}

func (s *recordingService) Hook(ctx context.Context, _ service.HookRequest) (service.HookAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at = append(s.at, time.Since(s.t0))
	return service.HookAnswer{Digest: "dgt_x", Text: "Cuejack: fixture"}, nil
}

func TestHookDeadlineCoversBinding(t *testing.T) {
	svc := &recordingService{t0: time.Now()}
	tool := hookTool(svc, slowBinder{delay: hookWait + 200*time.Millisecond})
	r := tool.Call(context.Background(), Call{Arguments: json.RawMessage(`{"event":"Stop","turn_id":"t"}`), Meta: json.RawMessage(`{"threadId":"thr"}`)})
	if elapsed := time.Since(svc.t0); !r.IsError || len(svc.at) != 0 || elapsed > hookWait+time.Second {
		t.Fatalf("a slow binding: result %+v, hook asked at %v, after %v", r, svc.at, elapsed)
	}
	var registered, joined int
	binder := &codex.Binder{Home: t.TempDir(),
		Register: func(context.Context, string, json.RawMessage) error { registered++; return nil },
		Join:     func(context.Context, string, json.RawMessage) error { joined++; return nil }}
	svc = &recordingService{t0: time.Now()}
	r = hookTool(svc, binder).Call(context.Background(), Call{Arguments: json.RawMessage(`{"event":"Stop","turn_id":"t"}`), Meta: json.RawMessage(`{"threadId":"thr"}`)})
	if r.IsError || len(svc.at) != 1 || registered != 0 || joined != 0 {
		t.Fatalf("codex binder: result %+v, asked %v, registered %d, joined %d", r, svc.at, registered, joined)
	}
}

// A session that only runs hooks and never called Cuejack (a desktop app's
// title helper) gets nothing and leaves no record.
func TestHookOfAHelperSessionLeavesNoRecord(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	binder := &codex.Binder{Home: "/codex/home",
		Register: func(ctx context.Context, id string, address json.RawMessage) error {
			_, err := c.RegisterOriginator(ctx, service.RegisterRequest{Originator: id, Address: address})
			return err
		},
		Join: func(ctx context.Context, id string, address json.RawMessage) error {
			_, err := c.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
			return err
		}}
	p := originatorPeer(t, dir, binder)
	for _, event := range []string{harness.HookPromptSubmit, harness.HookStop} {
		if r := use(t, p, HookToolName, map[string]any{"event": event, "turn_id": "t-helper"}, map[string]any{"threadId": "thr-helper"}); r.IsError || r.Text != "" {
			t.Fatalf("helper %s = %+v", event, r)
		}
	}
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	page, err := owner.Originators(context.Background(), "codex", "")
	if err != nil || len(page.Originators) != 0 {
		t.Fatalf("originators = %+v, %v", page, err)
	}
	agents, err := c.Agents(context.Background(), service.AgentsRequest{Scope: "machine", Gone: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprint(agents), "thr-helper") {
		t.Fatalf("the helper joined the roster: %+v", agents)
	}
}

// Resolve passes a Codex thread as it is: it is its own role.
func (s *recordingService) Resolve(_ context.Context, originator string) (string, error) {
	return originator, nil
}

// CheckCaller accepts every originator.
func (s *recordingService) CheckCaller(context.Context, string) error { return nil }
