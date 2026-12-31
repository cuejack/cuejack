package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// syncLog is a log the server writes while the test reads it.
type syncLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// eraOf polls the owner's view of an agent until its MCP era satisfies
// want: reports go in the background.
func eraOf(t *testing.T, owner *local.Client, handle string, want func(*service.MCPUse) bool) *service.MCPUse {
	t.Helper()
	var m *service.MCPUse
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		d, err := owner.Agent(context.Background(), service.AgentRequest{Agent: handle})
		if err != nil {
			t.Fatal(err)
		}
		if m = d.MCP; want(m) {
			return m
		}
	}
	t.Fatalf("mcp of %s = %+v", handle, m)
	return nil
}

func TestEraIsRecorded(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	join := func(ctx context.Context, id string, address json.RawMessage) error {
		_, err := c.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
		return err
	}
	// The first report fails; it is dropped, and the next call reports again.
	// The test waits for that failure before the next call: else the two
	// calls can coalesce into the one pending report that fails (the
	// reporter keeps only the latest per originator), and nothing reports
	// again until a later call.
	var reports atomic.Int32
	failed := make(chan struct{})
	report := func(ctx context.Context, in service.MCPRequest) error {
		if reports.Add(1) == 1 {
			close(failed)
			return errors.New("the first report fails")
		}
		return recordOn(c)(ctx, in)
	}
	var log syncLog
	p := peerOf(t, c, &codex.Binder{Home: "/codex/home", Join: join}, &log, report)
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18", "clientInfo": map[string]string{"name": "codex-mcp-client", "version": "0.161.0"}})
	meta := map[string]any{"threadId": "thr-1"}
	ok(t, use(t, p, "tasks", nil, meta))
	select {
	case <-failed:
	case <-time.After(5 * time.Second):
		t.Fatal("the first call was not reported")
	}
	list := ok(t, use(t, p, "agents", map[string]any{"scope": "machine"}, meta))
	shown := list["agents"].([]any)[0].(map[string]any)
	if shown["mcp"] != nil {
		t.Fatalf("an agent view carries mcp: %v", shown)
	}
	handle := shown["handle"].(string)
	legacy := func(m *service.MCPUse) bool {
		return m != nil && m.Era == EraLegacy && m.Protocol == "2025-06-18" && m.Client == "codex-mcp-client 0.161.0" && m.SeenAt != ""
	}
	eraOf(t, owner, handle, legacy)
	// Latest call wins: legacy, modern, legacy again shows legacy.
	modern := modernMeta("Codex")
	modern["threadId"] = "thr-1"
	ok(t, use(t, p, "tasks", nil, modern))
	eraOf(t, owner, handle, func(m *service.MCPUse) bool {
		return m != nil && m.Era == EraModern && m.Protocol == "2026-07-28" && m.Client == "Codex 1"
	})
	ok(t, use(t, p, "tasks", nil, meta))
	eraOf(t, owner, handle, legacy)
	ok(t, use(t, p, "tasks", nil, modern))
	got := log.String()
	for _, want := range []string{"cuejack mcp: legacy era, protocol 2025-06-18, client codex-mcp-client 0.161.0\n",
		"cuejack mcp: modern era, protocol 2026-07-28, client Codex 1\n"} {
		if strings.Count(got, want) != 1 {
			t.Fatalf("log = %q", got)
		}
	}
	if _, err := c.RecordMCP(context.Background(), service.MCPRequest{Originator: "me", Era: "future"}); service.CodeOf(err) != service.InvalidArgument {
		t.Fatal("an unknown era was taken", err)
	}
	if service.EraLegacy != EraLegacy || service.EraModern != EraModern {
		t.Fatal("the daemon and the server name the eras differently")
	}
}

// A joined handle's report holds only on its current connection: after a
// rebind, the old connection's report is refused and changes nothing.
func TestEraFollowsTheJoinedFence(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	c := agentOf(t, dir)
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	ctx := context.Background()
	j, err := c.Join(ctx, service.JoinRequest{Client: "some-client", Surface: "generic", Connection: "mcp-old", Name: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	old := service.WithJoined(ctx, service.BindRequest{Handle: j.Handle, Connection: "mcp-old"})
	if _, err := c.RecordMCP(old, service.MCPRequest{Originator: j.Originator, Era: EraLegacy, Client: "old"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Join(ctx, service.JoinRequest{Client: "some-client", Surface: "generic", Connection: "mcp-new", Handle: j.Handle}); err != nil {
		t.Fatal(err)
	}
	fresh := service.WithJoined(ctx, service.BindRequest{Handle: j.Handle, Connection: "mcp-new"})
	if _, err := c.RecordMCP(fresh, service.MCPRequest{Originator: j.Originator, Era: EraModern, Client: "new"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecordMCP(old, service.MCPRequest{Originator: j.Originator, Era: EraLegacy, Client: "old"}); service.CodeOf(err) != service.Conflict {
		t.Fatalf("the old connection recorded: %v", err)
	}
	if d, err := owner.Agent(ctx, service.AgentRequest{Agent: j.Handle}); err != nil || d.MCP == nil || d.MCP.Client != "new" || d.MCP.Era != EraModern {
		t.Fatalf("mcp = %+v %v", d.MCP, err)
	}
	// Through the server, a joined conversation's calls are reported too.
	jp := joinedPeer(t, dir, "Other Client", nil)
	call(t, jp, "initialize", map[string]any{"protocolVersion": "2025-11-25", "clientInfo": map[string]string{"name": "Other Client", "version": "3"}})
	h := ok(t, use(t, jp, "join", map[string]any{"name": "chat2", "key": "k1"}, nil))["handle"].(string)
	ok(t, use(t, jp, "tasks", map[string]any{"handle": h}, nil))
	eraOf(t, owner, h, func(m *service.MCPUse) bool { return m != nil && m.Era == EraLegacy && m.Client == "Other Client 3" })
}

// The reporter lives as long as its server: when the server returns, the
// report in flight is cancelled, pending ones are dropped, no report starts
// after it and the reporter goroutine has ended. Pending originators are
// bounded, the oldest dropped first.
func TestEraReporterEndsWithTheServer(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var started []string
	first, released := make(chan struct{}), make(chan struct{})
	report := func(ctx context.Context, in service.MCPRequest) error {
		mu.Lock()
		started = append(started, in.Originator)
		n := len(started)
		mu.Unlock()
		if n == 1 {
			close(first)
			<-ctx.Done()
			close(released)
		}
		return ctx.Err()
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		// A daemon that is down: the calls fail, their reports still queue.
		served <- serveOriginator(ctx, inR, outW, downService{}, &codex.Binder{}, "test", io.Discard, report)
		outW.Close()
	}()
	p := acp.NewPeer(outR, inW, nil)
	defer inW.Close()
	for _, thread := range []string{"thr-1", "thr-2", "thr-3"} {
		fails(t, use(t, p, "tasks", nil, map[string]any{"threadId": thread}), service.Unavailable)
		if thread == "thr-1" {
			<-first
		}
	}
	stop()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	select {
	case <-released:
	default:
		t.Fatal("the report in flight was not cancelled before the server returned")
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(started) != 1 || started[0] != "codex:thr-1" {
		t.Fatalf("reports started: %v", started)
	}

	// Pending originators are bounded while one report blocks.
	block := make(chan struct{})
	e := newEras(context.Background(), func(ctx context.Context, _ service.MCPRequest) error {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return nil
	})
	for i := 0; i < maxPendingEras+10; i++ {
		e.record(context.Background(), fmt.Sprintf("o-%d", i), &Session{era: EraLegacy}, time.Now())
	}
	e.mu.Lock()
	n, oldest := len(e.order), e.order[0]
	e.mu.Unlock()
	if n > maxPendingEras || oldest == "o-1" {
		t.Fatalf("%d pending, oldest %s", n, oldest)
	}
	e.stop()
	e.record(context.Background(), "late", &Session{era: EraLegacy}, time.Now())
	if e.pending != nil || e.running {
		t.Fatal("a stopped reporter took a report")
	}
	close(block)
}

// Forget must not strand a thread whose long-lived Binder cached its join.
func TestForgottenCodexReturnsOnNextCallWithSameBinder(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	var joins atomic.Int64
	b := &codex.Binder{Join: func(ctx context.Context, id string, address json.RawMessage) error {
		joins.Add(1)
		_, err := c.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
		return err
	}}
	p := originatorPeer(t, dir, b)
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18", "clientInfo": map[string]string{"name": "codex-mcp-client"}})
	meta := map[string]any{"threadId": "thr-forget"}
	shown := ok(t, use(t, p, "agents", map[string]any{"scope": "machine"}, meta))["agents"].([]any)[0].(map[string]any)
	handle := shown["handle"].(string)
	eraOf(t, owner, handle, func(m *service.MCPUse) bool { return m != nil })
	if _, err := owner.ForgetAgent(t.Context(), service.ForgetAgentRequest{Agent: handle, Reason: "old acceptance"}); err != nil {
		t.Fatal(err)
	}
	list, err := owner.Agents(t.Context(), service.AgentsRequest{Scope: service.ScopeMachine})
	if err != nil || len(list.Agents) != 0 {
		t.Fatal(list, err)
	}
	ok(t, use(t, p, "tasks", nil, meta))
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		d, err := owner.Agent(t.Context(), service.AgentRequest{Agent: handle})
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "gone" {
			if joins.Load() != 1 || d.Handle != handle || d.ForgetReason != "old acceptance" {
				t.Fatal("identity or cached join changed", d, joins.Load())
			}
			return
		}
	}
	t.Fatal("same MCP process did not revive forgotten thread")
}

// This models a completed bound call whose background era report is queued
// behind another originator. No record call occurs after the owner forgets.
func TestPreForgetQueuedEraDoesNotRevive(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	a, err := c.RegisterAgent(t.Context(), service.RegisterAgentRequest{Originator: "codex:forgotten"})
	if err != nil {
		t.Fatal(err)
	}
	blocked, release, processed := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	e := newEras(t.Context(), func(ctx context.Context, in service.MCPRequest) error {
		if in.Originator == "codex:blocker" {
			close(blocked)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		}
		_, err := c.RecordMCP(ctx, in)
		processed <- err
		return err
	})
	defer e.stop()
	e.record(t.Context(), "codex:blocker", &Session{era: EraLegacy}, time.Now())
	<-blocked
	e.record(t.Context(), "codex:forgotten", &Session{era: EraLegacy}, time.Now())
	if _, err := owner.ForgetAgent(t.Context(), service.ForgetAgentRequest{Agent: a.Handle, Reason: "old run ended"}); err != nil {
		t.Fatal(err)
	}
	before, err := owner.Agent(t.Context(), service.AgentRequest{Agent: a.Handle})
	if err != nil || before.Status != "gone" {
		t.Fatal(before, err)
	}
	close(release)
	select {
	case err := <-processed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("report did not finish")
	}
	after, err := owner.Agent(t.Context(), service.AgentRequest{Agent: a.Handle})
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "gone" {
		t.Fatalf("pre-forget queued report revived %s with no new bound call: before=%s after=%s reason=%q", a.Handle, before.Status, after.Status, after.ForgetReason)
	}

	// The same reporter can revive the same handle on a genuinely new call.
	e.record(t.Context(), "codex:forgotten", &Session{era: EraLegacy}, time.Now())
	select {
	case err := <-processed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fresh report did not finish")
	}
	fresh, err := owner.Agent(t.Context(), service.AgentRequest{Agent: a.Handle})
	if err != nil || fresh.Status == "gone" || fresh.Handle != a.Handle || fresh.ForgetReason != "old run ended" {
		t.Fatal("fresh contact did not revive stable handle", fresh, err)
	}
}

// downService answers tasks as a daemon that is down would.
type downService struct{ Service }

func (downService) Tasks(context.Context, service.TasksQuery) (service.TaskPage, error) {
	return service.TaskPage{}, &service.Error{Code: service.Unavailable, Message: "the daemon is down"}
}

// Resolve passes the caller as it is: the down daemon fails at the
// tool's own call.
func (downService) Resolve(_ context.Context, originator string) (string, error) {
	return originator, nil
}

// CheckCaller accepts every originator.
func (downService) CheckCaller(context.Context, string) error { return nil }

// Two executor connections of one client, then a new client.
func TestStateLinesOncePerProcess(t *testing.T) {
	t.Parallel()
	var log syncLog
	r := NewRelayed(nil, relayPlugins(), "test", &log)
	off := Nested{Inner: Explicit("me"), Allowed: func(context.Context) (bool, error) { return false, nil }}
	connect := func(client string) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = Serve(ctx, inR, outW, originatorServer(ctx, nil, off, "test", r.lines, nil))
			outW.Close()
		}()
		p := acp.NewPeer(outR, inW, nil)
		call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18", "clientInfo": map[string]string{"name": client, "version": "1"}})
		stop()
		inW.Close()
		<-done
	}
	connect("codex-mcp-client")
	connect("codex-mcp-client")
	connect("claude-code")
	got := log.String()
	for want, n := range map[string]int{
		"cuejack mcp: legacy era, protocol 2025-06-18, client codex-mcp-client 1\n":                               1,
		"cuejack mcp: legacy era, protocol 2025-06-18, client claude-code 1\n":                                    1,
		"cuejack mcp: no originator tools are listed: this is an executor session and nested delegation is off\n": 1,
	} {
		if strings.Count(got, want) != n {
			t.Fatalf("want %d lines of %q:\n%s", n, want, got)
		}
	}
}
