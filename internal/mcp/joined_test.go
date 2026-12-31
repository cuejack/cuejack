package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/claude"

	"github.com/cuejack/cuejack/internal/acp"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// joinedPeer runs a join-mode server (a bare --originator) for one client
// connection that says who it is at initialize and answers roots/list
// with roots, when it declares them.
func joinedPeer(t *testing.T, dir, client string, roots []string) *acp.Peer {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := agentOf(t, dir)
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		_ = serveTools(ctx, inR, outW, c, NewJoined(c.BindJoined, nil), io.Discard)
		outW.Close()
	}()
	t.Cleanup(func() { stop(); inW.Close() })
	var p *acp.Peer
	ready := make(chan struct{})
	p = acp.NewPeer(outR, inW, func(f acp.Frame) error {
		<-ready
		if f.IsRequest() && f.Method == "roots/list" {
			list := []map[string]string{{"uri": "https://example.invalid/x"}}
			for _, r := range roots {
				list = append(list, map[string]string{"uri": "file://" + r, "name": "root"})
			}
			go p.Respond(f.ID, map[string]any{"roots": list})
		}
		return nil
	})
	close(ready)
	params := map[string]any{"protocolVersion": "2025-11-25", "clientInfo": map[string]string{"name": client, "version": "1"}, "capabilities": map[string]any{}}
	if roots != nil {
		params["capabilities"] = map[string]any{"roots": map[string]any{}}
	}
	call(t, p, "initialize", params)
	return p
}

// A client that binds automatically (Codex, Claude) never sees join or
// leave, and its tools take no handle; integrate pre-approves only those.
func TestAutomaticClientsNeverSeeJoin(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	for _, b := range []Binder{&codex.Binder{}, claude.Binder{}, Explicit("me"),
		Nested{Inner: &codex.Binder{}, Allowed: func(context.Context) (bool, error) { return true, nil }}} {
		p := originatorPeer(t, dir, b)
		for _, v := range call(t, p, "tools/list", nil)["tools"].([]any) {
			tool := v.(map[string]any)
			if tool["name"] == "join" || tool["name"] == "leave" {
				t.Fatalf("%T lists %s", b, tool["name"])
			}
			if props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any); props[HandleField] != nil {
				t.Fatalf("%T: %s takes a handle", b, tool["name"])
			}
		}
	}
	if names := OriginatorToolNames(); slices.Contains(names, "join") || slices.Contains(names, "leave") {
		t.Fatal(names)
	}
	// In join mode both lead the list, and every other tool requires handle.
	p := joinedPeer(t, dir, "some-client", nil)
	tools := call(t, p, "tools/list", nil)["tools"].([]any)
	if tools[0].(map[string]any)["name"] != "join" || tools[1].(map[string]any)["name"] != "leave" || len(tools) != len(toolNames)+2 {
		t.Fatal(tools)
	}
	for _, v := range tools[2:] {
		tool := v.(map[string]any)
		s := tool["inputSchema"].(map[string]any)
		checkSchema(t, tool["name"].(string), s)
		if !slices.Contains(s["required"].([]any), any(HandleField)) {
			t.Fatalf("%s: handle is not required", tool["name"])
		}
	}
}

// One connection carries two conversations with the same name: each join
// makes its own handle, a message to one never reaches the other, a call
// without a handle is refused with what to do, and a keyed join repeated
// after a lost reply returns the same handle.
func TestJoinedConversationsStaySeparate(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := joinedPeer(t, dir, "Some Client", nil)
	hello := call(t, p, "initialize", map[string]any{"protocolVersion": "2025-11-25", "clientInfo": map[string]string{"name": "Some Client"}})
	if !strings.HasPrefix(hello["instructions"].(string), "First call join") {
		t.Fatal(hello)
	}
	r := use(t, p, "agents", map[string]any{"scope": "machine"}, nil)
	fails(t, r, service.PermissionDenied)
	if !strings.Contains(r.Text, "Call join first") {
		t.Fatal(r.Text)
	}
	one := ok(t, use(t, p, "join", map[string]any{"name": "chat", "key": "k1"}, nil))
	two := ok(t, use(t, p, "join", map[string]any{"name": "chat", "key": "k2"}, nil))
	h1, h2 := one["handle"].(string), two["handle"].(string)
	if h1 == h2 || !strings.HasPrefix(h1, "some-client-generic-") || one["scope"] != service.ScopeMachine || one["deduplicated"] != nil {
		t.Fatal(one, two)
	}
	// The reply was lost: the same key on the same connection returns it.
	again := ok(t, use(t, p, "join", map[string]any{"name": "chat", "key": "k1"}, nil))
	if again["handle"] != h1 || again["deduplicated"] != true {
		t.Fatal(again)
	}
	// The same key with other content is another conversation: refused.
	fails(t, use(t, p, "join", map[string]any{"name": "other", "key": "k1"}, nil), service.Conflict)
	// Without a key every join is new.
	if a, b := ok(t, use(t, p, "join", nil, nil)), ok(t, use(t, p, "join", nil, nil)); a["handle"] == b["handle"] {
		t.Fatal(a, b)
	}
	list := ok(t, use(t, p, "agents", map[string]any{"scope": "machine", "handle": h1}, nil))["agents"].([]any)
	mine := 0
	for _, x := range list {
		a := x.(map[string]any)
		if a["kind"] != task.KindJoined || a["status"] != task.StatusUnverifiable {
			t.Fatal(a)
		}
		if a["you"] == true {
			mine++
			if a["handle"] != h1 {
				t.Fatal(a)
			}
		}
		// Both conversations are named chat, so each shows it with the
		// short id of its handle; the others have no name.
		handle := a["handle"].(string)
		if (handle == h1 || handle == h2) != (a["name"] == "chat · "+handle[strings.LastIndex(handle, "-")+1:]) {
			t.Fatal("a shared name is not told apart", a)
		}
	}
	if mine != 1 || len(list) != 4 {
		t.Fatal(list)
	}
	sent := ok(t, use(t, p, "send", map[string]any{"to": h2, "text": "for two only", "handle": h1}, nil))
	if sent["to"] != h2 || sent["delivery"] != task.DeliveryQueue {
		t.Fatal(sent)
	}
	if got := ok(t, use(t, p, "notices", map[string]any{"handle": h1}, nil))["notices"].([]any); len(got) != 0 {
		t.Fatal("the other conversation got it", got)
	}
	got := ok(t, use(t, p, "notices", map[string]any{"handle": h2}, nil))["notices"].([]any)
	if len(got) != 1 || got[0].(map[string]any)["text"] != "for two only" || got[0].(map[string]any)["from"] != h1 {
		t.Fatal(got)
	}
	fails(t, use(t, p, "notices", map[string]any{"handle": "nobody-generic-000000"}, nil), service.NotFound)
}

// A message to a joined handle waits for its pull, whatever its status:
// the handle is unverifiable, and notices with it return the message.
// Steer and interrupt to it are delivered as queue, and the receipt says
// so. The handle survives its connection: after a reconnect,
// join(handle=) binds it to the new connection, and the old connection's
// calls are refused from then on.
func TestJoinedHandleReadsByPullAcrossReconnects(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	sender := originatorPeer(t, dir, &codex.Binder{Join: func(ctx context.Context, id string, address json.RawMessage) error {
		_, err := c.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
		return err
	}})
	thread := map[string]any{"threadId": "thr-a"}
	work := repo(t)
	old := joinedPeer(t, dir, "Claude Desktop", nil)
	r := use(t, old, "join", map[string]any{"name": "desk"}, nil)
	fails(t, r, service.InvalidArgument)
	if !strings.Contains(r.Text, "Give cwd") {
		t.Fatal(r.Text)
	}
	// "workspace" names a worktree record now; join takes no such input.
	fails(t, use(t, old, "join", map[string]any{"name": "desk", "workspace": work}, nil), service.InvalidArgument)
	joined := ok(t, use(t, old, "join", map[string]any{"name": "desk", "cwd": work}, nil))
	h := joined["handle"].(string)
	if !strings.HasPrefix(h, "claude-desktop-") || joined["cwd"] != work || joined["scope"] != service.ScopeRepository {
		t.Fatal(joined)
	}
	view := ok(t, use(t, sender, "agents", map[string]any{"agent": h}, thread))
	if view["status"] != task.StatusUnverifiable || view["kind"] != task.KindJoined || view["delivery"] != "pull" || view["name"] != "desk" {
		t.Fatal(view)
	}
	first := ok(t, use(t, sender, "send", map[string]any{"to": "desk", "text": "hello desk"}, thread))
	// The default (steer) finds no turn in a joined client: queue, saying why.
	if note, _ := first["deliveryNote"].(string); !strings.Contains(note, "as queue") || first["delivery"] != task.DeliveryQueue {
		t.Fatal(first)
	}
	steer, err := c.Send(context.Background(), service.SendRequest{Originator: "codex:thr-a", To: h, Text: "steer me", Delivery: task.DeliverySteer})
	if err != nil || steer.Delivery != task.DeliveryQueue || !strings.Contains(steer.DeliveryNote, "as queue") {
		t.Fatal(steer, err)
	}
	if again, err := c.Send(context.Background(), service.SendRequest{Originator: "codex:thr-a", To: h, Text: "steer me", Delivery: task.DeliverySteer}); err != nil ||
		again.MessageID != steer.MessageID || !again.Deduplicated || again.DeliveryNote == "" {
		t.Fatal(again, err)
	}
	if _, err := c.Send(context.Background(), service.SendRequest{Originator: "codex:thr-a", To: h, Text: "x", Delivery: "later"}); service.CodeOf(err) != service.InvalidArgument {
		t.Fatal(err)
	}

	// Read what waits, so the old connection's long poll has nothing yet.
	got := ok(t, use(t, old, "notices", map[string]any{"handle": h}, nil))["notices"].([]any)
	if len(got) != 2 || got[0].(map[string]any)["text"] != "hello desk" || got[1].(map[string]any)["text"] != "steer me" {
		t.Fatal(got)
	}
	ok(t, use(t, old, "notices", map[string]any{"handle": h, "ack": []string{got[0].(map[string]any)["id"].(string), got[1].(map[string]any)["id"].(string)}}, nil))
	// A new connection opens; the handle stays on the roster, unverifiable.
	fresh := joinedPeer(t, dir, "Claude Desktop", nil)
	fails(t, use(t, fresh, "notices", map[string]any{"handle": h}, nil), service.Conflict)
	polled := make(chan toolResult, 1)
	go func() { polled <- use(t, old, "notices", map[string]any{"handle": h, "waitSeconds": 20}, nil) }()
	time.Sleep(300 * time.Millisecond)
	rebound := ok(t, use(t, fresh, "join", map[string]any{"handle": h}, nil))
	if rebound["handle"] != h || rebound["rebound"] != true || rebound["cwd"] != work {
		t.Fatal(rebound)
	}
	third := ok(t, use(t, sender, "send", map[string]any{"to": h, "text": "after the rebind"}, thread))
	// The old connection's pending poll stops at its next re-read.
	if r := <-polled; !r.IsError || r.code() != string(service.Conflict) || strings.Contains(r.Text, "after the rebind") {
		t.Fatal(r.Text)
	}
	got = ok(t, use(t, fresh, "notices", map[string]any{"handle": h}, nil))["notices"].([]any)
	if len(got) != 1 || got[0].(map[string]any)["messageId"] != third["messageId"] {
		t.Fatal(got)
	}
	// The old connection is fenced: a newer generation took the handle.
	r = use(t, old, "notices", map[string]any{"handle": h}, nil)
	fails(t, r, service.Conflict)
	if !strings.Contains(r.Text, "another MCP connection") {
		t.Fatal(r.Text)
	}
	// The joined cwd's repository scopes the listing.
	if list := ok(t, use(t, fresh, "agents", map[string]any{"handle": h}, nil)); list["scope"] != service.ScopeRepository ||
		len(list["agents"].([]any)) != 1 {
		t.Fatal(list)
	}
	fails(t, use(t, fresh, "join", map[string]any{"handle": h, "name": "x"}, nil), service.InvalidArgument)
	fails(t, use(t, fresh, "join", map[string]any{"handle": "nobody-generic-000000"}, nil), service.NotFound)
}

// leave marks the handle left: messages it did not acknowledge become
// undeliverable and each sender is told once; every later call with the
// handle fails, and a send to it is refused. Leaving again is no error.
func TestLeaveEndsTheHandle(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := joinedPeer(t, dir, "tool", nil)
	from := ok(t, use(t, p, "join", map[string]any{"name": "from"}, nil))["handle"].(string)
	to := ok(t, use(t, p, "join", map[string]any{"name": "to"}, nil))["handle"].(string)
	sent := ok(t, use(t, p, "send", map[string]any{"to": to, "text": "unread", "handle": from}, nil))
	left := ok(t, use(t, p, "leave", map[string]any{"handle": to}, nil))
	if left["state"] != task.AgentLeft {
		t.Fatal(left)
	}
	if again := ok(t, use(t, p, "leave", map[string]any{"handle": to}, nil)); again["state"] != task.AgentLeft {
		t.Fatal(again)
	}
	r := use(t, p, "notices", map[string]any{"handle": to}, nil)
	fails(t, r, service.Conflict)
	if !strings.Contains(r.Text, "left") {
		t.Fatal(r.Text)
	}
	fails(t, use(t, p, "join", map[string]any{"handle": to}, nil), service.Conflict)
	fails(t, use(t, p, "send", map[string]any{"to": to, "text": "more", "handle": from}, nil), service.Conflict)
	got := ok(t, use(t, p, "notices", map[string]any{"handle": from}, nil))["notices"].([]any)
	if len(got) != 1 || got[0].(map[string]any)["kind"] != task.NoticeUndeliverable || got[0].(map[string]any)["messageId"] != sent["messageId"] {
		t.Fatal(got)
	}
	gone := ok(t, use(t, p, "agents", map[string]any{"agent": to, "handle": from}, nil))
	if gone["status"] != task.StatusGone {
		t.Fatal(gone)
	}
}

// A client that shares its roots joins in its first local root; a generic
// client without roots or a cwd joins at machine scope.
func TestJoinTakesTheCwdFromRoots(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	work := repo(t)
	p := joinedPeer(t, dir, "Claude Desktop", []string{work})
	j := ok(t, use(t, p, "join", nil, nil))
	if j["cwd"] != work || j["scope"] != service.ScopeRepository {
		t.Fatal(j)
	}
	// A desktop client with no roots and no cwd is refused.
	fails(t, use(t, joinedPeer(t, dir, "Claude Desktop", []string{}), "join", nil, nil), service.InvalidArgument)
}

// A modern client has no roots, and the server never sends it a request:
// a desktop client without cwd is refused as in legacy, a generic
// one joins at machine scope, and the surface comes from the `_meta`
// clientInfo.
func TestModernJoinHasNoRoots(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := agentOf(t, dir)
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		_ = serveTools(ctx, inR, outW, c, NewJoined(c.BindJoined, plugins), io.Discard)
		outW.Close()
	}()
	t.Cleanup(func() { stop(); inW.Close() })
	p := acp.NewPeer(outR, inW, func(f acp.Frame) error {
		if f.IsRequest() {
			t.Errorf("the server sent a request in modern mode: %s", f.Raw)
		}
		return nil
	})
	r := use(t, p, "join", map[string]any{}, modernMeta("claude-ai"))
	fails(t, r, service.InvalidArgument)
	if !strings.Contains(r.Text, "Give cwd") {
		t.Fatal(r.Text)
	}
	g := ok(t, use(t, p, "join", map[string]any{}, modernMeta("Some Client")))
	if !strings.HasPrefix(g["handle"].(string), "some-client-generic-") || g["scope"] != service.ScopeMachine || g["cwd"] != nil {
		t.Fatal(g)
	}
	work := repo(t)
	j := ok(t, use(t, p, "join", map[string]any{"cwd": work}, modernMeta("claude-ai")))
	h, _ := j["handle"].(string)
	if !strings.HasPrefix(h, "claude-desktop-") || j["cwd"] != work || j["scope"] != service.ScopeRepository {
		t.Fatal(j)
	}
	ok(t, use(t, p, "tasks", map[string]any{"handle": h}, modernMeta("claude-ai")))
	// A rebind by handle needs no cwd.
	ok(t, use(t, p, "join", map[string]any{"handle": h}, modernMeta("claude-ai")))
}

func TestClientIdentity(t *testing.T) {
	t.Parallel()
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		plugins               *harness.Registry
		name, client, surface string
	}{
		{plugins, "claude-ai", "claude", service.SurfaceDesktop},
		{nil, "claude-ai", "claude-ai", service.SurfaceGeneric},
		{plugins, "ChatGPT Desktop", "chatgpt", service.SurfaceDesktop},
		{plugins, "Some Client", "some-client", service.SurfaceGeneric},
		{plugins, "claude-code", "claude-code", service.SurfaceGeneric},
		{plugins, "", "mcp", service.SurfaceGeneric},
		{plugins, "!!!", "mcp", service.SurfaceGeneric},
		{plugins, "desktop", "mcp", service.SurfaceDesktop},
		{plugins, "a-very-long-client-name-that-goes-on", "a-very-long-client-name", service.SurfaceGeneric},
	} {
		client, surface := clientIdentity(acp.Implementation{Name: c.name}, c.plugins)
		if client != c.client || surface != c.surface {
			t.Errorf("%q: %q %q", c.name, client, surface)
		}
	}
}

// An executor never enters the join mode, also when the owner allows
// nested delegation: join and leave are not listed, a call to them is an
// unknown tool, and every other call is refused.
func TestExecutorNeverJoins(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	c := agentOf(t, dir)
	p := originatorPeer(t, dir, Nested{Inner: NewJoined(c.BindJoined, nil), Allowed: func(context.Context) (bool, error) { return true, nil }})
	for _, v := range call(t, p, "tools/list", nil)["tools"].([]any) {
		tool := v.(map[string]any)
		if tool["name"] == "join" || tool["name"] == "leave" || tool["inputSchema"].(map[string]any)["properties"].(map[string]any)[HandleField] != nil {
			t.Fatal(tool)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out map[string]any
	if err := p.Call(ctx, "tools/call", map[string]any{"name": "join", "arguments": map[string]any{}}, &out); err == nil {
		t.Fatal("join answered in an executor", out)
	}
	r := use(t, p, "tasks", map[string]any{"handle": "x"}, nil)
	fails(t, r, service.PermissionDenied)
	if !strings.Contains(r.Text, "join is not available") {
		t.Fatal(r.Text)
	}
	if list, _, err := ledger(t, dir).Agents(context.Background(), true); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

// NewJoined returns a Joined binder with a fresh connection id.
func NewJoined(check func(ctx context.Context, in service.BindRequest) (service.Joined, error), clients *harness.Registry) *Joined {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return &Joined{Connection: "mcp-" + hex.EncodeToString(b), Check: check, Clients: clients}
}
