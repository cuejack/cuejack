package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The acceptance tests of the MCP relay, with
// synthetic clients and temporary daemons.

// rawRelay is a daemon MCP server of another version: answer gives each
// request's raw result or error.
type rawRelay struct {
	catalog local.RelayCatalog
	answer  func(f acp.Frame) (json.RawMessage, *acp.RPCError)
}

func (r rawRelay) Accept(context.Context, local.RelayDescriptor) (local.RelaySession, error) {
	return r, nil
}
func (r rawRelay) Catalog() local.RelayCatalog { return r.catalog }
func (r rawRelay) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var peer *acp.Peer
	ready := make(chan struct{})
	peer = acp.NewPeer(in, out, func(f acp.Frame) error {
		<-ready
		if f.IsRequest() {
			if res, e := r.answer(f); e != nil {
				_ = peer.RespondError(f.ID, e)
			} else {
				_ = peer.Respond(f.ID, res)
			}
		}
		return nil
	})
	close(ready)
	select {
	case <-peer.Done():
	case <-ctx.Done():
	}
	return nil
}

func rawDaemon(r rawRelay) daemonOptions {
	return daemonOptions{relay: func(*service.Service) local.MCPRelay { return r }}
}

// v1Answer is an old daemon: its delegate knows no name argument and its
// result has no workspace.
func v1Answer(f acp.Frame) (json.RawMessage, *acp.RPCError) {
	switch f.Method {
	case "initialize":
		return json.RawMessage(`{"protocolVersion":"2025-06-18","capabilities":{"tools":{"listChanged":true}},"serverInfo":{"name":"cuejack","version":"v1"}}`), nil
	case "tools/list":
		return json.RawMessage(`{"tools":[{"name":"delegate","description":"v1","inputSchema":{"type":"object"}}]}`), nil
	case "tools/call":
		if bytes.Contains(f.Params, []byte(`"name":"relay-ws"`)) {
			return json.RawMessage(`{"content":[{"type":"text","text":"invalid_argument: unknown argument \"name\""}],"isError":true,` +
				`"structuredContent":{"error":{"code":"invalid_argument","message":"unknown argument \"name\""}}}`), nil
		}
		return json.RawMessage(`{"content":[{"type":"text","text":"{}"}],"structuredContent":{}}`), nil
	}
	return nil, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "method not found"}
}

// listChanged waits for the relay's notifications/tools/list_changed.
func (c *relayClient) listChanged() {
	c.t.Helper()
	if m := c.next(); string(m["method"]) != `"notifications/tools/list_changed"` || m["id"] != nil {
		c.t.Fatalf("want notifications/tools/list_changed, got %s", frame(m))
	}
}

// canonical is v as JSON with its numbers kept exact, for comparison.
func canonical(t *testing.T, raw []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return v
}

func modernParams(name string, args any) map[string]any {
	return map[string]any{"name": name, "arguments": args, "_meta": modernMeta("probe")}
}

// 1. An old relay process outlives the daemon it started with. After the
// daemon is replaced, a new argument is accepted and the new result fields
// arrive, in both eras, and ids above 2^53 come back exactly. What another
// daemon answers, nested unknown fields, content blocks and error data
// included, reaches the client unchanged.
func TestOldRelayGetsTheNewDaemonsBehavior(t *testing.T) {
	dir := stateDir(t)
	v1 := startRelayDaemon(t, dir, rawDaemon(rawRelay{catalog: local.RelayCatalog{Catalog: "c1", Tools: "t1"}, answer: v1Answer}))
	// A relay of the first builds names its build.
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch", Build: "v0.1.0"}, 0)
	c.initialize("probe", false)
	work := repo(t)
	args := map[string]any{"profile": "fake", "cwd": work, "brief": "b", "name": "relay-ws"}
	fails(t, c.tool("1", "delegate", args, nil), service.InvalidArgument)

	v1.stop()
	v2 := startRelayDaemon(t, dir, daemonOptions{})
	c.listChanged()
	got := ok(t, c.tool("2", "delegate", args, nil))
	if w, _ := got["workspace"].(map[string]any); w["name"] != "relay-ws" || w["branch"] != "cuejack/relay-ws" {
		t.Fatalf("delegate = %v", got)
	}
	// Exact ids above 2^53, legacy and modern.
	big := "9007199254740993"
	if m := c.request(big, "tools/list", map[string]any{}); string(m["id"]) != big || m["result"] == nil {
		t.Fatalf("legacy big id: %s", frame(m))
	}
	big = "9007199254740995"
	m := c.request(big, "tools/call", modernParams("tasks", map[string]any{}))
	var modern struct {
		ResultType string `json:"resultType"`
	}
	if _ = json.Unmarshal(m["result"], &modern); string(m["id"]) != big || modern.ResultType != "complete" {
		t.Fatalf("modern big id: %s", frame(m))
	}

	// Another daemon's answers pass unchanged.
	result := `{"content":[{"type":"text","text":"x"},{"type":"image","data":"AAAA","mimeType":"image/png"},{"type":"future","n":12345678901234567890}],` +
		`"structuredContent":{"a":{"b":{"c":[1,{"d":null}]}},"workspace":{"name":"w","newField":{"deep":true}}},"isError":false,"futureTop":"kept"}`
	errorData := `{"retryAfter":3,"nested":{"x":[1,2]}}`
	v2.stop()
	startRelayDaemon(t, dir, rawDaemon(rawRelay{catalog: local.RelayCatalog{Catalog: "c3", Tools: "t3"}, answer: func(f acp.Frame) (json.RawMessage, *acp.RPCError) {
		switch {
		case f.Method == "initialize":
			return v1Answer(f)
		case bytes.Contains(f.Params, []byte(`"fail"`)):
			return nil, &acp.RPCError{Code: -32042, Message: "new error", Data: json.RawMessage(errorData)}
		}
		return json.RawMessage(result), nil
	}}))
	c.listChanged()
	m = c.request("3", "tools/call", map[string]any{"name": "delegate", "arguments": map[string]any{}})
	if !reflect.DeepEqual(canonical(t, m["result"]), canonical(t, []byte(result))) {
		t.Fatalf("result changed:\n%s\n%s", m["result"], result)
	}
	m = c.request("4", "tools/call", map[string]any{"name": "fail"})
	if !reflect.DeepEqual(canonical(t, m["error"]), canonical(t, []byte(`{"code":-32042,"message":"new error","data":`+errorData+`}`))) {
		t.Fatalf("error changed: %s", m["error"])
	}
}

// originatorOf is the originator of a task in the ledger.
func originatorOf(t *testing.T, dir, id string) string {
	t.Helper()
	tk, err := ledger(t, dir).Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return tk.Originator
}

// taskCount counts an originator's tasks, ended or not, and their attempts.
func taskCount(t *testing.T, dir, originator string) (tasks, attempts int) {
	t.Helper()
	s := ledger(t, dir)
	list, _, err := s.List(context.Background(), task.TaskFilter{Originator: originator})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range list {
		a, err := s.Attempts(context.Background(), tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		attempts += len(a)
	}
	return len(list), attempts
}

// 2. Nothing crosses between Codex threads on one relay, Claude sessions
// on one relay, joined conversations on one relay, or relays with equal
// JSON-RPC ids: not calls, cancellations, roots or answers. A call with
// missing metadata fails before any service work.
func TestRelaysNeverCrossRoute(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	work := repo(t)
	brief := map[string]any{"profile": "fake", "cwd": work, "brief": "b", "worktree": false}
	thread := func(id string) map[string]any { return map[string]any{"threadId": id} }

	// Two Codex threads on one relay.
	a := startRelay(t, dir, local.RelayDescriptor{Client: "codex"}, 0)
	a.initialize("codex", false)
	d := ok(t, a.tool("1", "delegate", brief, thread("t1")))
	if o := originatorOf(t, dir, d["taskId"].(string)); o != "codex:t1" {
		t.Fatalf("originator %q", o)
	}
	// The binder has the relay's Codex home, here none, never the daemon's
	// own $CODEX_HOME (which this test process has set).
	if os.Getenv("CODEX_HOME") == "" || !strings.Contains(fmt.Sprint(d["pushDelivery"]), "does not know its CODEX_HOME") {
		t.Fatalf("push delivery: %v", d["pushDelivery"])
	}
	if n := len(ok(t, a.tool("2", "tasks", map[string]any{}, thread("t2")))["tasks"].([]any)); n != 0 {
		t.Fatalf("thread t2 sees %d tasks of t1", n)
	}
	total := func() int { n, _ := taskCount(t, dir, ""); return n }
	before := total()
	fails(t, a.tool("3", "delegate", brief, nil), service.PermissionDenied)
	if n := total(); n != before {
		t.Fatalf("a call without a thread made %d tasks", n-before)
	}

	// Two relays with the same ids: a cancel on one ends only its own wait.
	b := startRelay(t, dir, local.RelayDescriptor{Client: "codex"}, 0)
	b.initialize("codex", false)
	wait := func(c *relayClient, th string, seconds int) {
		c.sendJSON(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call",
			"params": map[string]any{"name": "notices", "arguments": map[string]any{"waitSeconds": seconds}, "_meta": thread(th)}})
	}
	wait(a, "t1", 30)
	wait(b, "t3", 1)
	a.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	if m := b.next(); string(m["id"]) != "7" || toolOf(t, m).IsError {
		t.Fatalf("relay b: %s", frame(m))
	}
	a.quiet(2 * time.Second)

	// Two Claude sessions on one relay; no session id fails before work.
	agent := local.NewClient(dir, service.Agent)
	defer agent.Close()
	for _, s := range []string{"s1", "s2"} {
		if _, err := agent.RegisterWaiter(context.Background(), service.WaiterRequest{Originator: "claude:" + s, Waiter: "w-" + s}); err != nil {
			t.Fatal(err)
		}
	}
	cl := startRelay(t, dir, local.RelayDescriptor{Client: "claude"}, 0)
	cl.initialize("claude-code", false)
	with := func(s string) map[string]any {
		out := map[string]any{claude.SessionField: s}
		for k, v := range brief {
			out[k] = v
		}
		return out
	}
	for i, s := range []string{"s1", "s2"} {
		d := ok(t, cl.tool(fmt.Sprint(10+i), "delegate", with(s), nil))
		if o := originatorOf(t, dir, d["taskId"].(string)); o != "claude:"+s {
			t.Fatalf("session %s: originator %q", s, o)
		}
	}
	before = total()
	fails(t, cl.tool("12", "delegate", brief, nil), service.PermissionDenied)
	if n := total(); n != before {
		t.Fatalf("a call without a session made %d tasks", n-before)
	}

	// Two joined conversations on one relay, and roots per relay: the
	// daemon's roots/list reaches the client under the relay's own id, and
	// the answer goes back to the relay that asked.
	j1 := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	j1.initialize("probe", true)
	j2 := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	j2.initialize("probe", true)
	join := func(c *relayClient, id, root string) string {
		c.t.Helper()
		c.sendJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": "join", "arguments": map[string]any{}}})
		ask := c.next()
		var rid string
		if string(ask["method"]) != `"roots/list"` || json.Unmarshal(ask["id"], &rid) != nil || !strings.HasPrefix(rid, "cuejack-relay-") {
			c.t.Fatalf("want roots/list under a relay id, got %s", frame(ask))
		}
		c.sendJSON(map[string]any{"jsonrpc": "2.0", "id": rid, "result": map[string]any{"roots": []any{map[string]any{"uri": "file://" + root}}}})
		m := c.next()
		r := ok(c.t, toolOf(c.t, m))
		if r["cwd"] != root {
			c.t.Fatalf("joined with %v, want %s", r["cwd"], root)
		}
		return r["handle"].(string)
	}
	root1, root2 := repo(t), repo(t)
	h1 := join(j1, "1", root1)
	h2 := join(j2, "1", root2)
	h3 := ok(t, j1.tool("2", "join", map[string]any{"cwd": root1}, nil))["handle"].(string)
	if h1 == h3 || h1 == h2 {
		t.Fatalf("handles %s %s %s", h1, h2, h3)
	}
	d = ok(t, j1.tool("3", "delegate", map[string]any{"handle": h1, "profile": "fake", "cwd": work, "brief": "b", "worktree": false}, nil))
	if o := originatorOf(t, dir, d["taskId"].(string)); o != task.JoinedPrefix+h1 {
		t.Fatalf("originator %q", o)
	}
	if n := len(ok(t, j1.tool("4", "tasks", map[string]any{"handle": h3}, nil))["tasks"].([]any)); n != 0 {
		t.Fatalf("conversation %s sees %d tasks of %s", h3, n, h1)
	}
	// Another relay cannot use a handle bound to j1, and without one a call
	// fails before work.
	fails(t, j2.tool("2", "tasks", map[string]any{"handle": h1}, nil), service.Conflict)
	fails(t, j2.tool("3", "delegate", brief, nil), service.PermissionDenied)
}

// 3. A daemon restart keeps a live relay's joined generation. A new
// relay's join(handle) takes the handle over and fences the old relay's
// write and long poll; the old relay does not take it back when it
// reconnects; leave stays final.
func TestRelayKeepsItsJoinedGenerationAcrossRestarts(t *testing.T) {
	dir := stateDir(t)
	d1 := startRelayDaemon(t, dir, daemonOptions{})
	work := repo(t)
	old := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	old.initialize("probe", false)
	h := ok(t, old.tool("1", "join", map[string]any{"cwd": work}, nil))["handle"].(string)
	d1.stop()
	d2 := startRelayDaemon(t, dir, daemonOptions{})
	ok(t, old.tool("2", "tasks", map[string]any{"handle": h}, nil))

	// The old relay waits; a new relay takes the handle over.
	old.sendJSON(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "notices", "arguments": map[string]any{"handle": h, "waitSeconds": 30}}})
	time.Sleep(300 * time.Millisecond) // the wait is under way
	fresh := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	fresh.initialize("probe", false)
	if r := ok(t, fresh.tool("1", "join", map[string]any{"handle": h}, nil)); r["rebound"] != true {
		t.Fatalf("join(handle) = %v", r)
	}
	if m := old.next(); string(m["id"]) != "3" {
		t.Fatalf("old relay: %s", frame(m))
	} else {
		fails(t, toolOf(t, m), service.Conflict)
	}
	brief := map[string]any{"handle": h, "profile": "fake", "cwd": work, "brief": "b", "worktree": false}
	fails(t, old.tool("4", "delegate", brief, nil), service.Conflict)
	if n, _ := taskCount(t, dir, task.JoinedPrefix+h); n != 0 {
		t.Fatalf("a fenced write made %d tasks", n)
	}

	// The old relay reconnects to another daemon and still cannot use it.
	d2.stop()
	startRelayDaemon(t, dir, daemonOptions{})
	fails(t, old.tool("5", "tasks", map[string]any{"handle": h}, nil), service.Conflict)
	ok(t, fresh.tool("2", "delegate", brief, nil))

	// Leave is final, for both relays.
	ok(t, fresh.tool("3", "leave", map[string]any{"handle": h}, nil))
	fails(t, fresh.tool("4", "join", map[string]any{"handle": h}, nil), service.Conflict)
	fails(t, old.tool("6", "join", map[string]any{"handle": h}, nil), service.Conflict)
}

// gate holds a Service's Delegate at one point: before it reaches the
// service, or after the service committed and before the answer.
type gate struct {
	Service
	afterCommit bool
	entered     chan struct{}
}

func (g *gate) Delegate(ctx context.Context, in service.DelegateRequest) (service.Task, error) {
	if !g.afterCommit {
		g.entered <- struct{}{}
		<-ctx.Done() // the daemon stops while the call waits
		return service.Task{}, ctx.Err()
	}
	out, err := g.Service.Delegate(ctx, in)
	g.entered <- struct{}{}
	<-ctx.Done()
	return out, err
}

// 4. A daemon that stops before a call is sent, while it runs, or after it
// committed and before its answer never makes the relay create a second
// task or attempt. A lost answer is an unknown outcome, never repeated by
// the relay; the caller's retry with the same key, or the identical keyless
// call, returns the original.
func TestKilledDaemonNeverDuplicatesWork(t *testing.T) {
	dir := stateDir(t)
	work := repo(t)
	brief := func(key string) map[string]any {
		out := map[string]any{"profile": "fake", "cwd": work, "brief": "b " + key, "worktree": false}
		if key != "" {
			out["key"] = key
		}
		return out
	}
	unknown := func(r toolResult) {
		t.Helper()
		fails(t, r, service.Unavailable)
		if !strings.Contains(r.Text, "outcome is unknown") {
			t.Fatal(r.Text)
		}
	}

	// Before dispatch: the daemon is down; the call is never sent.
	d := startRelayDaemon(t, dir, daemonOptions{})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 300*time.Millisecond)
	c.initialize("probe", false)
	d.stop()
	r := c.tool("1", "delegate", brief("k1"), nil)
	fails(t, r, service.Unavailable)
	if !strings.Contains(r.Text, "was not sent") {
		t.Fatal(r.Text)
	}

	// During the operation.
	g := &gate{entered: make(chan struct{}, 1)}
	d = startRelayDaemon(t, dir, daemonOptions{wrap: func(s Service) Service { g.Service = s; return g }})
	c.sendJSON(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "delegate", "arguments": brief("k2")}})
	<-g.entered
	d.stop()
	unknown(toolOf(t, c.next()))

	// After the commit, before the answer: with a key, and without.
	g = &gate{afterCommit: true, entered: make(chan struct{}, 1)}
	d = startRelayDaemon(t, dir, daemonOptions{wrap: func(s Service) Service { g.Service = s; return g }})
	c.sendJSON(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "delegate", "arguments": brief("k3")}})
	<-g.entered
	d.stop()
	unknown(toolOf(t, c.next()))
	g = &gate{afterCommit: true, entered: make(chan struct{}, 1)}
	d = startRelayDaemon(t, dir, daemonOptions{wrap: func(s Service) Service { g.Service = s; return g }})
	c.sendJSON(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "delegate", "arguments": brief("")}})
	<-g.entered
	d.stop()
	unknown(toolOf(t, c.next()))

	if tasks, attempts := taskCount(t, dir, "orch"); tasks != 2 || attempts > 2 {
		t.Fatalf("%d tasks and %d attempts after the kills, want the 2 committed ones", tasks, attempts)
	}
	startRelayDaemon(t, dir, daemonOptions{})
	keyed, _, err := ledger(t, dir).List(context.Background(), task.TaskFilter{Originator: "orch"})
	if err != nil || keyed[0].Key != "k3" {
		t.Fatalf("first task: %v %v", keyed, err)
	}
	if got := ok(t, c.tool("5", "delegate", brief("k3"), nil)); got["taskId"] != keyed[0].ID {
		t.Fatalf("retry with the key: %v", got)
	}
	if got := ok(t, c.tool("6", "delegate", brief(""), nil)); got["deduplicated"] != true {
		t.Fatalf("identical keyless retry: %v", got)
	}
	if tasks, attempts := taskCount(t, dir, "orch"); tasks != 2 || attempts > 2 {
		t.Fatalf("%d tasks and %d attempts after the retries", tasks, attempts)
	}
}

// 5. After a reconnect to a daemon whose tools changed, a legacy client is
// told with notifications/tools/list_changed; a client that ignores it is
// still served by the new daemon. A change of the instructions alone is
// not announced as a tool change: it waits for the client's reconnect. A
// modern client is never sent a notification it did not ask for; its lists
// carry ttlMs 0 (TestSubscriptionTellsOfToolChanges has the subscriptions).
func TestCatalogChangeIsAnnounced(t *testing.T) {
	dir := stateDir(t)
	described := func(suffix string) func(string, []Tool) (string, []Tool) {
		return func(text string, tools []Tool) (string, []Tool) {
			out := append([]Tool(nil), tools...)
			out[0].Description += suffix
			return text, out
		}
	}
	d := startRelayDaemon(t, dir, daemonOptions{catalog: described(" (v1)")})
	listening := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	listening.initialize("probe", false)
	ignoring := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	ignoring.initialize("probe", false)
	modern := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	m := modern.request("1", "server/discover", map[string]any{"_meta": modernMeta("probe")})
	var discover struct {
		TTL          *int `json:"ttlMs"`
		Capabilities struct {
			Tools struct {
				ListChanged bool `json:"listChanged"`
			} `json:"tools"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(m["result"], &discover); err != nil || discover.TTL == nil || *discover.TTL != 0 || !discover.Capabilities.Tools.ListChanged {
		t.Fatalf("discover: %s", frame(m))
	}
	var list struct {
		Tools []Tool `json:"tools"`
	}
	_ = json.Unmarshal(listening.request("1", "tools/list", map[string]any{})["result"], &list)
	if !strings.HasSuffix(list.Tools[0].Description, " (v1)") {
		t.Fatal(list.Tools[0].Description)
	}

	d.stop()
	d = startRelayDaemon(t, dir, daemonOptions{})
	listening.listChanged()
	ignoring.listChanged()
	_ = json.Unmarshal(listening.request("2", "tools/list", map[string]any{})["result"], &list)
	if strings.HasSuffix(list.Tools[0].Description, " (v1)") {
		t.Fatal("the list did not change")
	}
	// The client that ignored it keeps its old list, and its calls are
	// served by the new daemon all the same.
	ok(t, ignoring.tool("2", "tasks", map[string]any{}, nil))
	m = modern.request("3", "tools/list", map[string]any{"_meta": modernMeta("probe")})
	if !strings.Contains(string(m["result"]), `"ttlMs":0`) {
		t.Fatalf("modern list: %s", frame(m))
	}
	modern.quiet(500 * time.Millisecond)

	// Only the instructions change: nothing is announced.
	d.stop()
	startRelayDaemon(t, dir, daemonOptions{catalog: func(text string, tools []Tool) (string, []Tool) { return text + " More.", tools }})
	ok(t, listening.tool("3", "tasks", map[string]any{}, nil))
	listening.quiet(500 * time.Millisecond)
	if !strings.Contains(listening.log.String(), "the instructions changed; the client sees them when it reconnects") {
		t.Fatal(listening.log.String())
	}
}

// unreadable fails the nested delegation setting.
type unreadable struct{ Service }

func (unreadable) Settings(context.Context) (service.Settings, error) {
	return service.Settings{}, &service.Error{Code: service.Internal, Message: "cannot read"}
}

// 6. The nested guards follow the relay's executor marker, not the daemon's
// environment: with the setting unreadable an executor's relay lists no
// tools and refuses calls; join mode stays closed to executors when nested
// delegation is on; and the executor bridge still reaches its host while
// the daemon is down.
func TestRelayNestedGuards(t *testing.T) {
	dir := stateDir(t)
	d := startRelayDaemon(t, dir, daemonOptions{wrap: func(s Service) Service { return unreadable{s} }})
	c := startRelay(t, dir, local.RelayDescriptor{Client: "codex", Executor: true}, 0)
	if init := c.initialize("codex", false); init["instructions"] != nil {
		t.Fatalf("instructions in an executor: %v", init)
	}
	if m := c.request("1", "tools/list", map[string]any{}); string(m["result"]) != `{"tools":[]}` {
		t.Fatalf("tools in an executor: %s", frame(m))
	}
	if e := rpcError(t, c.request("2", "tools/call", map[string]any{"name": "delegate", "arguments": map[string]any{}, "_meta": map[string]any{"threadId": "t1"}})); e.Code != acp.CodeInvalidParams {
		t.Fatalf("call in an executor: %+v", e)
	}
	d.stop()

	startRelayDaemon(t, dir, daemonOptions{})
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	on := true
	current, err := owner.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.UpdateSettings(context.Background(), service.SettingsPatch{Revision: &current.Revision, NestedDelegation: &on}); err != nil {
		t.Fatal(err)
	}
	j := startRelay(t, dir, local.RelayDescriptor{Join: true, Executor: true}, 0)
	j.initialize("probe", false)
	var list struct {
		Tools []Tool `json:"tools"`
	}
	_ = json.Unmarshal(j.request("1", "tools/list", map[string]any{})["result"], &list)
	for _, tool := range list.Tools {
		if tool.Name == "join" || tool.Name == "leave" {
			t.Fatalf("an executor lists %s", tool.Name)
		}
	}
	fails(t, j.tool("2", "tasks", map[string]any{"handle": "x"}, nil), service.PermissionDenied)
	inc, _ := executorSession(t, dir, "orch")
	allowed := startRelay(t, dir, local.RelayDescriptor{Client: "codex", Executor: true, Incarnation: inc}, 0)
	allowed.initialize("codex", false)
	ok(t, allowed.tool("1", "tasks", map[string]any{}, map[string]any{"threadId": "t1"}))
}

func TestBridgeWorksWhileTheDaemonIsDown(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	d := startRelayDaemon(t, dir, daemonOptions{})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 200*time.Millisecond)
	c.initialize("probe", false)
	d.stop()
	fails(t, c.tool("1", "tasks", map[string]any{}, nil), service.Unavailable)
	socket := socketPath(t)
	h := &fakeHost{answer: func(host.ReportParams) (any, *acp.RPCError) { return map[string]any{"status": "accepted"}, nil }}
	h.listen(t, socket)
	p := bridge(t, socket)
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-11-25"})
	if text, isErr := toolCall(t, p, report); isErr || len(h.reports()) != 1 {
		t.Fatalf("task_done during the outage: %s %v", text, isErr)
	}
}

// 7. The relay's connection takes waits beyond the agent socket's 10 s
// write deadline, bounds the requests in flight, ends calls in flight when
// the daemon stops without answering them late on a reused id, and refuses
// a daemon of another relay protocol or one without a relay, with no
// fallback.
func TestRelayDeadlinesBackpressureAndShutdown(t *testing.T) {
	dir := stateDir(t)
	d := startRelayDaemon(t, dir, daemonOptions{})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, time.Second)
	c.initialize("probe", false)
	start := time.Now()
	if r := ok(t, c.tool("1", "notices", map[string]any{"waitSeconds": 12}, nil)); len(r["notices"].([]any)) != 0 || time.Since(start) < 12*time.Second {
		t.Fatalf("a 12 s wait: %v after %s", r, time.Since(start))
	}

	// More requests in flight than a relay may have.
	for i := range maxRelayedInflight + 1 {
		c.sendJSON(map[string]any{"jsonrpc": "2.0", "id": 100 + i, "method": "tools/call",
			"params": map[string]any{"name": "notices", "arguments": map[string]any{"waitSeconds": 30}}})
	}
	if m := c.next(); string(m["id"]) != fmt.Sprint(100+maxRelayedInflight) || !strings.Contains(rpcError(t, m).Message, "too many requests in flight") {
		t.Fatalf("over the bound: %s", frame(m))
	}
	// The daemon stops: every wait ends at once with an unknown outcome.
	start = time.Now()
	d.stop()
	seen := map[string]bool{}
	for range maxRelayedInflight {
		m := c.next()
		fails(t, toolOf(t, m), service.Unavailable)
		seen[string(m["id"])] = true
	}
	if len(seen) != maxRelayedInflight || time.Since(start) > 5*time.Second {
		t.Fatalf("%d answers after %s", len(seen), time.Since(start))
	}
	// A reused id gets one answer, from the new daemon.
	startRelayDaemon(t, dir, daemonOptions{})
	if m := c.request("100", "tools/list", map[string]any{}); m["result"] == nil {
		t.Fatalf("reused id: %s", frame(m))
	}
	c.quiet(500 * time.Millisecond)

	// Another relay protocol is refused with what to do.
	other := startRelayWith(t, local.RelayOptions{Dir: dir, Descriptor: local.RelayDescriptor{Originator: "orch"}, Hold: time.Second, Protocol: 2})
	m := other.request("0", "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if e := rpcError(t, m); e.Code != local.RelayErrorCode || !strings.Contains(e.Message, "relay protocol 1") || !strings.Contains(e.Message, "Restart the MCP client") {
		t.Fatalf("protocol 2: %+v", e)
	}
	r := other.tool("1", "tasks", map[string]any{}, nil)
	fails(t, r, service.Unavailable)
	if !strings.Contains(r.Text, "Restart the MCP client") {
		t.Fatalf("protocol 2, a tool call: %s", r.Text)
	}
}

// A daemon from before the relay answers its route with 404: the relay
// says so and serves nothing in its place.
func TestRelayRefusesADaemonWithoutTheRelay(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	socket := local.SocketPath(dir, service.Agent)
	if err := mkdirPrivate(filepath.Dir(socket)); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.NotFoundHandler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 500*time.Millisecond)
	m := c.request("0", "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if e := rpcError(t, m); !strings.Contains(e.Message, "older than this cuejack") || !strings.Contains(e.Message, "was not sent") {
		t.Fatalf("old daemon: %+v", e)
	}
	r := c.tool("1", "delegate", map[string]any{}, nil)
	fails(t, r, service.Unavailable)
}

func mkdirPrivate(dir string) error { return os.MkdirAll(dir, 0o700) }

// held signals when a notices wait starts and when its context ends.
type held struct {
	Service
	entered, ended chan struct{}
}

func (h held) Notices(ctx context.Context, in service.NoticesRequest, wait time.Duration) (service.Notices, error) {
	h.entered <- struct{}{}
	<-ctx.Done()
	h.ended <- struct{}{}
	return service.Notices{}, ctx.Err()
}

// A relay that goes away has its requests cancelled in the daemon at once,
// not held until their waits end.
func TestGoneRelayEndsItsWaits(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	h := held{entered: make(chan struct{}, 1), ended: make(chan struct{}, 1)}
	startRelayDaemon(t, dir, daemonOptions{wrap: func(s Service) Service { h.Service = s; return h }})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	c.initialize("probe", false)
	c.sendJSON(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "notices", "arguments": map[string]any{"waitSeconds": 50}}})
	<-h.entered
	c.stop()
	select {
	case <-h.ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon still holds the wait of a relay that went away")
	}
}
