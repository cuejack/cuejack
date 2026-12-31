package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The remote MCP endpoint (remote.md): synthetic HTTP clients against a
// temporary daemon that serves it on a free loopback port.

// remoteURL is the endpoint the daemon of dir serves, from its health.
func remoteURL(t *testing.T, dir string) string {
	t.Helper()
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	h, err := c.Health(context.Background())
	if err != nil || h["remoteMCP"] == "" {
		t.Fatalf("no remote MCP endpoint: %v %v", h, err)
	}
	return h["remoteMCP"]
}

// newGrant creates a grant through the owner socket and returns its id and
// token.
func newGrant(t *testing.T, dir, name string) (string, string) {
	t.Helper()
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	g, err := c.CreateGrant(context.Background(), service.GrantRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return g.ID, g.Token
}

func revoke(t *testing.T, dir, id string) service.RemoteGrant {
	t.Helper()
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	g, err := c.RevokeGrant(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// remoteClient is a synthetic cloud MCP client: one POST per request.
type remoteClient struct {
	t      *testing.T
	url    string
	token  string
	client string
	mu     sync.Mutex
	n      int
}

func newRemote(t *testing.T, url, token, client string) *remoteClient {
	return &remoteClient{t: t, url: url, token: token, client: client}
}

// raw posts body with the standard headers, which edit may change, and
// returns the status and the decoded body (nil when it is not JSON).
func (c *remoteClient) raw(body []byte, edit func(http.Header)) (int, map[string]json.RawMessage) {
	c.t.Helper()
	req, err := http.NewRequest("POST", c.url, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	var m struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	_ = json.Unmarshal(body, &m)
	req.Header.Set("Mcp-Method", m.Method)
	if m.Params.Name != "" {
		req.Header.Set("Mcp-Name", m.Params.Name)
	}
	if edit != nil {
		edit(req.Header)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var out map[string]json.RawMessage
	if json.Unmarshal(b, &out) != nil {
		out = nil
	}
	return res.StatusCode, out
}

// request posts one modern request and returns the status and answer.
func (c *remoteClient) request(method string, params map[string]any, edit func(http.Header)) (int, map[string]json.RawMessage) {
	c.t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	if _, set := params["_meta"]; !set {
		params["_meta"] = modernMeta(c.client)
	}
	c.mu.Lock()
	c.n++
	id := c.n
	c.mu.Unlock()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return c.raw(body, edit)
}

func (c *remoteClient) tool(name string, args map[string]any) toolResult {
	c.t.Helper()
	status, m := c.request("tools/call", map[string]any{"name": name, "arguments": args}, nil)
	if status != http.StatusOK {
		c.t.Fatalf("tools/call %s: status %d %s", name, status, frame(m))
	}
	return toolOf(c.t, m)
}

// join joins a conversation with key and returns its handle.
func (c *remoteClient) join(key string) string {
	c.t.Helper()
	return ok(c.t, c.tool("join", map[string]any{"key": key, "name": c.client + "-" + key}))["handle"].(string)
}

func startRemoteDaemon(t *testing.T) (dir string, url string) {
	t.Helper()
	dir = stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true})
	return dir, remoteURL(t, dir)
}

// The endpoint is off unless the owner turns it on, and then it is
// loopback only. Every request needs a valid token; Host, Origin, method,
// content type, body shape and the request metadata headers are checked
// before any tool runs, with the spec's status codes. A legacy initialize
// is told the modern version. No owner route exists on it.
func TestRemoteEndpointChecks(t *testing.T) {
	t.Parallel()
	off := stateDir(t)
	startRelayDaemon(t, off, daemonOptions{})
	c := local.NewClient(off, service.Owner)
	defer c.Close()
	if h, err := c.Health(context.Background()); err != nil || h["remoteMCP"] != "" {
		t.Fatalf("the endpoint must be off by default: %v %v", h, err)
	}

	dir, url := startRemoteDaemon(t)
	if !strings.HasPrefix(url, "http://127.0.0.1:") || !strings.HasSuffix(url, "/mcp") {
		t.Fatal(url)
	}
	_, token := newGrant(t, dir, "probe")
	good := newRemote(t, url, token, "probe")
	list := map[string]any{}

	for name, tc := range map[string]struct {
		client *remoteClient
		edit   func(http.Header)
		status int
		code   int
	}{
		"no token":         {newRemote(t, url, "", "probe"), nil, 401, 0},
		"unknown token":    {newRemote(t, url, service.TokenPrefix+"nope", "probe"), nil, 401, 0},
		"basic auth":       {good, func(h http.Header) { h.Set("Authorization", "Basic "+token) }, 401, 0},
		"browser origin":   {good, func(h http.Header) { h.Set("Origin", "http://127.0.0.1") }, 403, 0},
		"null origin":      {good, func(h http.Header) { h.Set("Origin", "null") }, 403, 0},
		"text body":        {good, func(h http.Header) { h.Set("Content-Type", "text/plain") }, 415, 0},
		"no version":       {good, func(h http.Header) { h.Del("MCP-Protocol-Version") }, 400, CodeHeaderMismatch},
		"other version":    {good, func(h http.Header) { h.Set("MCP-Protocol-Version", "2025-06-18") }, 400, CodeUnsupportedProtocolVersion},
		"no method header": {good, func(h http.Header) { h.Del("Mcp-Method") }, 400, CodeHeaderMismatch},
		"method mismatch":  {good, func(h http.Header) { h.Set("Mcp-Method", "tools/call") }, 400, CodeHeaderMismatch},
	} {
		status, m := tc.client.request("tools/list", list, tc.edit)
		if status != tc.status {
			t.Errorf("%s: status %d, want %d: %s", name, status, tc.status, frame(m))
			continue
		}
		if tc.code != 0 {
			if e := rpcError(t, m); e.Code != tc.code {
				t.Errorf("%s: code %d, want %d", name, e.Code, tc.code)
			}
		}
	}
	// A tools/call's Mcp-Name must match its body, plain or in the Base64
	// sentinel form.
	args := map[string]any{"name": "providers", "arguments": map[string]any{}}
	if status, _ := good.request("tools/call", args, func(h http.Header) { h.Set("Mcp-Name", "tasks") }); status != 400 {
		t.Errorf("Mcp-Name mismatch: %d", status)
	}
	if status, _ := good.request("tools/call", args, func(h http.Header) { h.Set("Mcp-Name", "=?base64?cHJvdmlkZXJz?=") }); status != 200 {
		t.Errorf("Mcp-Name in Base64: %d", status)
	}
	// A legacy client's initialize names the version to use.
	status, m := good.raw([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"old","version":"1"}}}`),
		func(h http.Header) { h.Set("MCP-Protocol-Version", "2025-06-18") })
	if e := rpcError(t, m); status != 400 || e.Code != CodeUnsupportedProtocolVersion || !strings.Contains(string(e.Data), `"supported":["2026-07-28"]`) {
		t.Errorf("initialize: %d %s", status, frame(m))
	}
	// Unknown methods are 404 with -32601; subscriptions are not served.
	for _, method := range []string{"prompts/list", "subscriptions/listen", "ping"} {
		if status, m := good.request(method, map[string]any{"notifications": map[string]any{}}, nil); status != 404 || rpcError(t, m).Code != -32601 {
			t.Errorf("%s: %d %s", method, status, frame(m))
		}
	}
	// A notification is accepted and ignored; a batch, a response and
	// a body that is not JSON are refused.
	if status, _ := good.raw([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`), nil); status != 202 {
		t.Errorf("notification: %d", status)
	}
	for _, body := range []string{`[{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}]`, `{"jsonrpc":"2.0","id":1,"result":{}}`, `{`} {
		if status, _ := good.raw([]byte(body), nil); status != 400 {
			t.Errorf("%s: %d", body, status)
		}
	}
	// Host must be the loopback authority; GET is not served; no other
	// path, an owner route included, exists.
	for _, tc := range []struct {
		method, path, host string
		status             int
	}{
		{"POST", "/mcp", "evil.example:80", 403},
		{"GET", "/mcp", "", 405},
		{"DELETE", "/mcp", "", 405},
		{"POST", "/v1/grants", "", 404},
		{"GET", "/v1/status", "", 404},
	} {
		req, _ := http.NewRequest(tc.method, strings.TrimSuffix(url, "/mcp")+tc.path, strings.NewReader(`{"name":"x"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if tc.host != "" {
			req.Host = tc.host
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Errorf("%s %s host %q: %d, want %d", tc.method, tc.path, tc.host, res.StatusCode, tc.status)
		}
	}
	// A valid request is served.
	status, m = good.request("tools/list", list, nil)
	if status != 200 || m["result"] == nil {
		t.Fatalf("tools/list: %d %s", status, frame(m))
	}
	var tools struct{ Tools []struct{ Name string } }
	if err := json.Unmarshal(m["result"], &tools); err != nil || len(tools.Tools) == 0 {
		t.Fatalf("tools/list: %s %v", m["result"], err)
	}
}

// One catalog and one result shape: the endpoint serves what a relay in the
// join mode serves to a modern client, tool for tool, with the same
// instructions, and a call's result has the same shape on both.
func TestRemoteCatalogParity(t *testing.T) {
	t.Parallel()
	dir, url := startRemoteDaemon(t)
	_, token := newGrant(t, dir, "parity")
	remote := newRemote(t, url, token, "parity")
	relay := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)

	meta := modernMeta("parity")
	viaRelay := func(method string, params map[string]any) json.RawMessage {
		params["_meta"] = meta
		m := relay.request(fmt.Sprint(time.Now().UnixNano()), method, params)
		if m["result"] == nil {
			t.Fatalf("relay %s: %s", method, frame(m))
		}
		return m["result"]
	}
	viaRemote := func(method string, params map[string]any) json.RawMessage {
		status, m := remote.request(method, params, nil)
		if status != 200 || m["result"] == nil {
			t.Fatalf("remote %s: %d %s", method, status, frame(m))
		}
		return m["result"]
	}
	for _, method := range []string{"tools/list", "server/discover"} {
		a, b := canonical(t, viaRelay(method, map[string]any{})), canonical(t, viaRemote(method, map[string]any{}))
		if method == "server/discover" {
			// The one difference: a relay delivers tool list changes, and
			// the endpoint has no subscription to deliver them on.
			for v, want := range map[*any]bool{&a: true, &b: false} {
				caps := (*v).(map[string]any)["capabilities"].(map[string]any)
				if caps["tools"].(map[string]any)["listChanged"] != want {
					t.Errorf("listChanged: %v", caps)
				}
				delete(caps, "tools")
			}
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s differs:\nrelay  %v\nremote %v", method, a, b)
		}
	}
	// Each joins one conversation; then the same read has the same shape.
	call := func(via func(string, map[string]any) json.RawMessage, name string, args map[string]any) map[string]any {
		var out struct {
			Structured map[string]any `json:"structuredContent"`
			IsError    bool           `json:"isError"`
		}
		if err := json.Unmarshal(via("tools/call", map[string]any{"name": name, "arguments": args}), &out); err != nil || out.IsError {
			t.Fatalf("%s: %v %v", name, out, err)
		}
		return out.Structured
	}
	hRelay := call(viaRelay, "join", map[string]any{"key": "k"})["handle"].(string)
	hRemote := call(viaRemote, "join", map[string]any{"key": "k"})["handle"].(string)
	if hRelay == hRemote {
		t.Fatal("one handle for two callers")
	}
	for _, name := range []string{"providers", "tasks", "notices"} {
		a := call(viaRelay, name, map[string]any{"handle": hRelay})
		b := call(viaRemote, name, map[string]any{"handle": hRemote})
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s differs:\nrelay  %v\nremote %v", name, a, b)
		}
	}
}

// A grant's handles and tasks are its own. A leaked handle or task id of
// another grant cannot be used, rebound, read, claimed or acknowledged,
// from another grant or from a local relay. On the roster a connected
// agent is a local caller's peer (remote-oauth.md): it sees and reaches
// every agent of this Mac, other grants' too, and delegates to executors
// by profile. Join keys are per grant.
func TestRemoteGrantIsolation(t *testing.T) {
	t.Parallel()
	dir, url := startRemoteDaemon(t)
	_, tokenA := newGrant(t, dir, "a")
	_, tokenB := newGrant(t, dir, "b")
	a, b := newRemote(t, url, tokenA, "cloud-a"), newRemote(t, url, tokenB, "cloud-b")
	hA, hB := a.join("chat-1"), b.join("chat-1")
	if hA == hB {
		t.Fatal("two grants share a join key's handle")
	}
	if again := a.join("chat-1"); again != hA {
		t.Fatalf("a keyed join repeated gave %s, not %s", again, hA)
	}
	// A local orchestrator gives A a task: A's notice and task id.
	orch := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	meta := modernMeta("orch")
	hO := ok(t, orch.tool("1", "join", map[string]any{"key": "orch"}, meta))["handle"].(string)
	d := ok(t, orch.tool("2", "delegate", map[string]any{"handle": hO, "to": hA, "brief": "check"}, meta))
	taskID := d["taskId"].(string)
	notices := ok(t, a.tool("notices", map[string]any{"handle": hA}))["notices"].([]any)
	if len(notices) != 1 {
		t.Fatal(notices)
	}
	noticeID := notices[0].(map[string]any)["id"].(string)

	// B with A's handle: every call and a rebind are not found.
	for _, name := range []string{"tasks", "notices", "agents"} {
		fails(t, b.tool(name, map[string]any{"handle": hA}), service.NotFound)
	}
	fails(t, b.tool("join", map[string]any{"handle": hA}), service.NotFound)
	fails(t, b.tool("leave", map[string]any{"handle": hA}), service.NotFound)
	// B with its own handle and A's ids: not found, and nothing moves.
	fails(t, b.tool("task", map[string]any{"handle": hB, "taskId": taskID}), service.NotFound)
	fails(t, b.tool("claim", map[string]any{"handle": hB, "taskIds": []string{taskID}}), service.NotFound)
	fails(t, b.tool("notices", map[string]any{"handle": hB, "ack": []string{noticeID}}), service.NotFound)
	fails(t, b.tool("report", map[string]any{"handle": hB, "taskId": taskID, "attemptId": notices[0].(map[string]any)["attemptId"],
		"outcome": "succeeded", "summary": "stolen"}), service.NotFound)
	// B sees and reaches every agent of this Mac: its own, A's and the
	// local ones.
	hB2 := b.join("chat-2")
	var listed []string
	for _, x := range ok(t, b.tool("agents", map[string]any{"handle": hB, "scope": "machine"}))["agents"].([]any) {
		listed = append(listed, x.(map[string]any)["handle"].(string))
	}
	for _, h := range []string{hA, hB, hB2, hO} {
		if !slices.Contains(listed, h) {
			t.Fatalf("B's roster: %v, without %s", listed, h)
		}
	}
	for _, h := range []string{hA, hO, hB2} {
		ok(t, b.tool("agents", map[string]any{"handle": hB, "agent": h, "scope": "machine"}))
		ok(t, b.tool("send", map[string]any{"handle": hB, "to": h, "text": "hi " + h}))
	}
	// It still delegates to an executor through a profile.
	ok(t, b.tool("delegate", map[string]any{"handle": hB, "profile": "fake", "cwd": repo(t), "brief": "run the tests"}))
	// A local relay cannot take a grant's handle either, nor claim its task.
	fails(t, orch.tool("3", "join", map[string]any{"handle": hA}, meta), service.NotFound)
	fails(t, orch.tool("4", "notices", map[string]any{"handle": hA}, meta), service.NotFound)
	// A still has its notice and its task, and now B's message.
	got := ok(t, a.tool("notices", map[string]any{"handle": hA}))["notices"].([]any)
	if len(got) != 2 || got[0].(map[string]any)["id"] != noticeID || got[1].(map[string]any)["kind"] != "message" {
		t.Fatalf("A's notice moved: %v", got)
	}
	if l := ok(t, a.tool("tasks", map[string]any{"handle": hA, "assigned": true}))["tasks"].([]any); len(l) != 1 {
		t.Fatal(l)
	}
	// The local orchestrator sees the cloud handle, which it delegated to.
	seen := false
	for _, x := range ok(t, orch.tool("5", "agents", map[string]any{"handle": hO, "scope": "machine"}, meta))["agents"].([]any) {
		seen = seen || x.(map[string]any)["handle"] == hA
	}
	if !seen {
		t.Fatal("a local caller does not see the cloud handle")
	}
	// The owner sees which grant a handle belongs to.
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	if v, err := owner.Agent(context.Background(), service.AgentRequest{Agent: hA}); err != nil || v.Grant == "" {
		t.Fatalf("owner view: %v %v", v.Grant, err)
	}
}

// Revoking a grant stops it at once: a notices wait in flight ends with
// permission_denied, the next request is 401, and its conversations leave,
// so senders are told; another grant goes on.
func TestRemoteRevocation(t *testing.T) {
	dir, url := startRemoteDaemon(t)
	idA, tokenA := newGrant(t, dir, "a")
	_, tokenB := newGrant(t, dir, "b")
	a, b := newRemote(t, url, tokenA, "cloud-a"), newRemote(t, url, tokenB, "cloud-b")
	hA, hB := a.join("c"), b.join("c")
	// A local agent's message waits for A.
	orch := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	meta := modernMeta("orch")
	hO := ok(t, orch.tool("1", "join", map[string]any{"key": "orch"}, meta))["handle"].(string)
	ok(t, orch.tool("2", "send", map[string]any{"handle": hO, "to": hA, "text": "are you there"}, meta))

	// hA has B's message waiting; a second conversation waits for nothing.
	hA2 := a.join("d")
	waiting := make(chan toolResult, 1)
	go func() { waiting <- a.tool("notices", map[string]any{"handle": hA2, "waitSeconds": 30}) }()
	time.Sleep(600 * time.Millisecond)

	start := time.Now()
	g := revoke(t, dir, idA)
	if g.RevokedAt == "" || g.Left != 2 {
		t.Fatalf("revoke: %+v", g)
	}
	select {
	case r := <-waiting:
		fails(t, r, service.PermissionDenied)
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("the wait ended %v after the revocation", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a waiting read outlived the revocation")
	}
	if status, _ := a.request("tools/list", map[string]any{}, nil); status != 401 {
		t.Fatalf("a revoked token: %d", status)
	}
	// The message to A is undeliverable now, and its sender is told.
	sent := ok(t, orch.tool("3", "notices", map[string]any{"handle": hO}, meta))["notices"].([]any)
	if len(sent) != 1 || sent[0].(map[string]any)["kind"] != "undeliverable" {
		t.Fatalf("the sender was not told: %v", sent)
	}
	// B goes on.
	ok(t, b.tool("notices", map[string]any{"handle": hB}))
	// Revoking again changes nothing.
	if again := revoke(t, dir, idA); again.RevokedAt != g.RevokedAt || again.Left != 0 {
		t.Fatalf("second revoke: %+v", again)
	}
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	list, err := owner.Grants(context.Background())
	if err != nil || len(list.Grants) != 2 || list.Grants[0].RevokedAt == "" || list.Grants[1].RevokedAt != "" {
		t.Fatalf("grants: %+v %v", list, err)
	}
	if strings.Contains(fmt.Sprint(list), tokenA) {
		t.Fatal("a listing shows a token")
	}
}

// The cloud peer flow, both ways, with failure semantics as today: a local
// orchestrator delegates to a cloud conversation with to; the task appears
// in its notices; it reports; the orchestrator accepts. The cloud client
// delegates to an executor with a key; a repeat after a lost reply returns
// the same task and makes no second attempt.
func TestRemoteCloudPeerFlow(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	held := &holdOnce{entered: make(chan struct{}, 1)}
	startRelayDaemon(t, dir, daemonOptions{remote: true, wrap: func(s Service) Service { held.Service = s; return held }})
	url := remoteURL(t, dir)
	_, token := newGrant(t, dir, "dot")
	cloud := newRemote(t, url, token, "dot")
	hC := cloud.join("work-chat")

	orch := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	meta := modernMeta("orch")
	hO := ok(t, orch.tool("1", "join", map[string]any{"key": "orch"}, meta))["handle"].(string)

	// Orchestrator -> cloud peer.
	args := map[string]any{"handle": hO, "to": hC, "brief": "summarize the release notes", "key": "rel-1"}
	d := ok(t, orch.tool("2", "delegate", args, meta))
	if d["assignee"] != hC || d["state"] != task.Submitted {
		t.Fatal(d)
	}
	if again := ok(t, orch.tool("3", "delegate", args, meta)); again["taskId"] != d["taskId"] {
		t.Fatalf("a keyed repeat made another task: %v", again)
	}
	n := ok(t, cloud.tool("notices", map[string]any{"handle": hC}))["notices"].([]any)
	if len(n) != 1 || n[0].(map[string]any)["kind"] != task.NoticeAssigned || n[0].(map[string]any)["taskId"] != d["taskId"] {
		t.Fatal(n)
	}
	assigned := n[0].(map[string]any)
	ok(t, cloud.tool("notices", map[string]any{"handle": hC, "ack": []string{assigned["id"].(string)}}))
	rep := map[string]any{"handle": hC, "taskId": assigned["taskId"], "attemptId": assigned["attemptId"], "outcome": "succeeded", "summary": "three items"}
	if r := ok(t, cloud.tool("report", rep)); r["state"] != task.Completed || r["recorded"] != true {
		t.Fatal(r)
	}
	// A repeated report keeps the original.
	if r := ok(t, cloud.tool("report", rep)); r["recorded"] != false {
		t.Fatal(r)
	}
	var result map[string]any
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		for _, x := range ok(t, orch.tool(fmt.Sprint(time.Now().UnixNano()), "notices", map[string]any{"handle": hO}, meta))["notices"].([]any) {
			if x.(map[string]any)["taskId"] == d["taskId"] && x.(map[string]any)["kind"] == task.NoticeResult {
				result = x.(map[string]any)
			}
		}
		if result != nil || time.Now().After(deadline) {
			break
		}
	}
	if result == nil || result["outcome"] != "succeeded" {
		t.Fatalf("the orchestrator got no result: %v", result)
	}
	if a := ok(t, orch.tool("4", "accept", map[string]any{"handle": hO, "taskIds": []any{d["taskId"]}}, meta)); a["tasks"].([]any)[0].(map[string]any)["outcome"] != service.Accepted {
		t.Fatal(a)
	}

	// Cloud -> executor, with a key. The first reply is lost: the client
	// gives up on its request after the daemon committed the task. The
	// endpoint writes nothing for it and never repeats it; the client's
	// repeat with the key returns the task, with no second task or attempt.
	work := repo(t)
	del := map[string]any{"handle": hC, "profile": "fake", "cwd": work, "brief": "run the tests", "key": "tests-1"}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 99, "method": "tools/call",
		"params": map[string]any{"name": "delegate", "arguments": del, "_meta": modernMeta("dot")}})
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	for k, v := range map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json",
		"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call", "Mcp-Name": "delegate"} {
		req.Header.Set(k, v)
	}
	lost := make(chan error, 1)
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			res.Body.Close()
		}
		lost <- err
	}()
	<-held.entered
	cancel()
	if err := <-lost; err == nil {
		t.Fatal("the held reply arrived")
	}
	if tasks, _ := taskCount(t, dir, task.JoinedPrefix+hC); tasks != 1 {
		t.Fatalf("%d tasks committed before the lost reply", tasks)
	}
	first := ok(t, cloud.tool("delegate", del))
	if tasks, attempts := taskCount(t, dir, task.JoinedPrefix+hC); tasks != 1 || attempts > 1 {
		t.Fatalf("%d tasks, %d attempts", tasks, attempts)
	}
	// A local caller cannot claim it by its id: it stays with its grant.
	fails(t, orch.tool("5", "claim", map[string]any{"handle": hO, "taskIds": []string{first["taskId"].(string)}}, meta), service.NotFound)
	// The cloud conversation holds its delegation and reads it.
	if v := ok(t, cloud.tool("task", map[string]any{"handle": hC, "taskId": first["taskId"]})); v["taskId"] != first["taskId"] {
		t.Fatal(v)
	}
}

// A request whose client goes away is cancelled: a notices wait ends, and
// the endpoint writes nothing for it.
func TestRemoteClientDisconnectCancels(t *testing.T) {
	t.Parallel()
	dir, url := startRemoteDaemon(t)
	_, token := newGrant(t, dir, "x")
	c := newRemote(t, url, token, "x")
	h := c.join("k")
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "notices", "arguments": map[string]any{"handle": h, "waitSeconds": 30}, "_meta": modernMeta("x")}})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	for k, v := range map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json",
		"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call", "Mcp-Name": "notices"} {
		req.Header.Set(k, v)
	}
	if _, err := http.DefaultClient.Do(req); err == nil {
		t.Fatal("the wait answered before its client left")
	}
	// The endpoint keeps serving.
	if r := ok(t, c.tool("notices", map[string]any{"handle": h})); r["notices"] == nil {
		t.Fatal(r)
	}
}

// holdOnce holds the endpoint's first executor delegation after the service
// committed it, until its client gives up: a lost reply.
type holdOnce struct {
	Service
	once    sync.Once
	entered chan struct{}
}

func (h *holdOnce) Delegate(ctx context.Context, in service.DelegateRequest) (service.Task, error) {
	out, err := h.Service.Delegate(ctx, in)
	if in.Profile == "" {
		return out, err
	}
	hold := false
	h.once.Do(func() { hold = true })
	if hold {
		h.entered <- struct{}{}
		<-ctx.Done()
	}
	return out, err
}

// A remote join is identified by its grant and key, never by the
// self-reported clientInfo. The same join through a client whose name
// changed returns the same handle, so a keyed delegation repeated through
// it commits one task; changed join arguments still conflict.
func TestRemoteJoinKeyIgnoresClientInfo(t *testing.T) {
	t.Parallel()
	dir, url := startRemoteDaemon(t)
	_, token := newGrant(t, dir, "app")
	a, b := newRemote(t, url, token, "app-v1"), newRemote(t, url, token, "app-v2")
	args := map[string]any{"key": "stable-chat", "name": "same chat"}
	x := ok(t, a.tool("join", args))["handle"]
	y := ok(t, b.tool("join", args))
	if y["handle"] != x {
		t.Fatalf("same grant and join arguments, changed clientInfo.name: %v -> %v", x, y["handle"])
	}
	fails(t, b.tool("join", map[string]any{"key": "stable-chat", "name": "another chat"}), service.Conflict)
	cwd := repo(t)
	da := map[string]any{"handle": x, "profile": "fake", "cwd": cwd, "brief": "same operation", "key": "same-op"}
	first := ok(t, a.tool("delegate", da))
	second := ok(t, b.tool("delegate", da))
	if first["taskId"] != second["taskId"] {
		t.Fatalf("the same operation key made two tasks: %v -> %v", first["taskId"], second["taskId"])
	}
	if tasks, _ := taskCount(t, dir, task.JoinedPrefix+x.(string)); tasks != 1 {
		t.Fatalf("%d tasks", tasks)
	}
	// Another grant with the same key is another conversation.
	_, other := newGrant(t, dir, "other")
	if z := ok(t, newRemote(t, url, other, "app-v1").tool("join", args))["handle"]; z == x {
		t.Fatal("two grants share a join key's handle")
	}
}

// Required request metadata headers are checked before
// dispatch, whatever the body holds: a missing MCP-Protocol-Version and a
// body version or mirrored name that differs are 400 HeaderMismatch, for
// resources/read (params.uri) and prompts/get (params.name) too, even
// though neither method is served.
func TestRemoteHeadersCheckedBeforeDispatch(t *testing.T) {
	t.Parallel()
	dir, url := startRemoteDaemon(t)
	_, token := newGrant(t, dir, "app")
	c := newRemote(t, url, token, "app")
	mismatch := func(name string, status int, m map[string]json.RawMessage) {
		t.Helper()
		if status != 400 || rpcError(t, m).Code != CodeHeaderMismatch {
			t.Errorf("%s: got %d %s, want 400/-32020", name, status, frame(m))
		}
	}
	status, m := c.raw([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`), func(h http.Header) { h.Del("MCP-Protocol-Version") })
	mismatch("missing version, no _meta", status, m)
	// A request without its version is malformed, not mismatched.
	noVersion := modernMeta("app")
	delete(noVersion, metaProtocolVersion)
	for name, params := range map[string]map[string]any{"no _meta": {}, "_meta without a version": {"_meta": noVersion}} {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": params})
		if status, m := c.raw(body, nil); status != 400 || rpcError(t, m).Code != -32602 {
			t.Errorf("%s: got %d %s, want 400/-32602", name, status, frame(m))
		}
	}
	other := modernMeta("app")
	other[metaProtocolVersion] = "2025-06-18"
	status, m = c.request("tools/list", map[string]any{"_meta": other}, nil)
	mismatch("a body version other than the header's", status, m)
	status, m = c.request("resources/read", map[string]any{"uri": "file:///one"}, func(h http.Header) { h.Set("Mcp-Name", "file:///two") })
	mismatch("resources/read uri mismatch", status, m)
	status, m = c.request("resources/read", map[string]any{"uri": "file:///one"}, nil)
	mismatch("resources/read without Mcp-Name", status, m)
	status, m = c.request("prompts/get", map[string]any{"name": "one"}, func(h http.Header) { h.Set("Mcp-Name", "two") })
	mismatch("prompts/get name mismatch", status, m)
	status, m = c.request("tools/call", map[string]any{"name": "providers", "arguments": map[string]any{}}, func(h http.Header) { h.Set("Mcp-Name", "provid\xe9rs") })
	mismatch("invalid header value", status, m)
	// With matching headers the request is dispatched: a resource the
	// server does not serve is -32602, an unserved method 404
	// with -32601.
	status, m = c.request("resources/read", map[string]any{"uri": "file:///one"}, func(h http.Header) { h.Set("Mcp-Name", "file:///one") })
	if rpcError(t, m).Code != -32602 {
		t.Errorf("resources/read with matching headers: %d %s", status, frame(m))
	}
	status, m = c.request("prompts/get", map[string]any{"name": "one"}, func(h http.Header) { h.Set("Mcp-Name", "one") })
	if status != 404 || rpcError(t, m).Code != -32601 {
		t.Errorf("prompts/get with matching headers: %d %s", status, frame(m))
	}
}

// mirroredAliases sends params with a case variant of a mirrored member
// or of `_meta` beside or in place of it, raw, and wants each refused
// before dispatch with 400: -32020 for the name, -32602 for `_meta`.
func mirroredAliases(t *testing.T, c *remoteClient) {
	t.Helper()
	meta, _ := json.Marshal(modernMeta(c.client))
	noCaps := modernMeta(c.client)
	delete(noCaps, metaClientCapabilities)
	partial, _ := json.Marshal(noCaps)
	call := func(params string) []byte {
		return []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + params + `}`)
	}
	nameNope := func(h http.Header) { h.Set("Mcp-Name", "nope") }
	nameProviders := func(h http.Header) { h.Set("Mcp-Name", "providers") }
	for _, tc := range []struct {
		name   string
		body   []byte
		edit   func(http.Header)
		status int
		code   int
	}{
		{"name and Name, Mcp-Name differs from name", call(`{"name":"providers","Name":"nope","arguments":{},"_meta":` + string(meta) + `}`), nameNope, 400, CodeHeaderMismatch},
		{"Name only", call(`{"Name":"providers","arguments":{},"_meta":` + string(meta) + `}`), nameProviders, 400, CodeHeaderMismatch},
		{"_Meta only", call(`{"name":"providers","arguments":{},"_Meta":` + string(meta) + `}`), nameProviders, 400, -32602},
		{"_meta without capabilities, _Meta with them", call(`{"name":"providers","arguments":{},"_meta":` + string(partial) + `,"_Meta":` + string(meta) + `}`), nameProviders, 400, -32602},
		{"_Meta only on a poll", []byte(`{"jsonrpc":"2.0","id":1,"method":"events/poll","params":{"name":"` + events.EventName + `","cursor":null,"_Meta":` + string(meta) + `}}`), nil, 400, -32602},
	} {
		status, m := c.raw(tc.body, tc.edit)
		if status != tc.status || m == nil || rpcError(t, m).Code != tc.code {
			t.Errorf("%s: got %d %s, want %d/%d", tc.name, status, frame(m), tc.status, tc.code)
		}
	}
	// The exact members alone are served.
	if status, m := c.raw(call(`{"name":"providers","arguments":{},"_meta":`+string(meta)+`}`), nameProviders); status != 200 || m["result"] == nil {
		t.Errorf("exact members: %d %s", status, frame(m))
	}
}

// A case variant of a mirrored member or of `_meta` is refused with 400
// before dispatch, so a handler never reads a value the checks did not.
func TestRemoteMirroredAliases(t *testing.T) {
	t.Parallel()
	dir, url := startRemoteDaemon(t)
	_, token := newGrant(t, dir, "probe")
	mirroredAliases(t, newRemote(t, url, token, "probe"))

	// The relay socket reads the same members: a variant is -32602 there.
	r := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	meta, _ := json.Marshal(modernMeta("probe"))
	for id, params := range map[string]string{
		"name": `{"name":"providers","Name":"nope","arguments":{},"_meta":` + string(meta) + `}`,
		"meta": `{"name":"providers","arguments":{},"_Meta":` + string(meta) + `}`,
	} {
		r.send(`{"jsonrpc":"2.0","id":"` + id + `","method":"tools/call","params":` + params + `}`)
		if m := r.next(); string(m["id"]) != `"`+id+`"` || m["error"] == nil || rpcError(t, m).Code != -32602 {
			t.Errorf("relay %s: %s", id, frame(m))
		}
	}
}
