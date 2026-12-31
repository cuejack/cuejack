package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/openai"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// relayDaemon is one daemon run on a state directory: a test stops it and
// starts another on the same directory, as a deploy replaces the daemon.
type relayDaemon struct {
	stop func()
}

// daemonOptions say how a test daemon serves relays.
type daemonOptions struct {
	// codex enables a configured Codex plugin against a synthetic app-server;
	// nil keeps the zero plugin, which starts no private app-server.
	codex *codex.Plugin
	// relay builds the daemon's MCP server; nil is the real one.
	relay func(svc *service.Service) local.MCPRelay
	// wrap wraps the real server's service.
	wrap func(Service) Service
	// catalog changes the real server's catalog (another version).
	catalog func(string, []Tool) (string, []Tool)
	// writeWait bounds the daemon's writes to a relay; zero is 30 s.
	writeWait time.Duration
	// remote serves the remote MCP endpoint on a free loopback port.
	remote bool
	// webhook offers MCP Events by webhook on the remote endpoint and
	// pushes them (with the OpenAI plugin's draft key), and push shapes its
	// pusher.
	webhook *events.Webhook
	push    delivery.PushOptions
	// ingress gives the daemon the ingress handler; the settings decide
	// whether it serves.
	ingress bool
}

func relayPlugins() *harness.Registry {
	plugins, _ := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	return plugins
}

// startRelayDaemon serves dir with the daemon's MCP server until the test
// ends or the returned daemon is stopped.
func startRelayDaemon(t *testing.T, dir string, o daemonOptions) *relayDaemon {
	t.Helper()
	plugins := relayPlugins()
	if o.webhook != nil || o.codex != nil {
		var cp harness.Plugin = codex.Plugin{}
		if o.codex != nil {
			cp = *o.codex
		}
		list := []harness.Plugin{claude.Plugin{}, cp}
		if o.webhook != nil {
			list = append(list, openai.New())
		}
		var err error
		plugins, err = harness.NewRegistry(list...)
		if err != nil {
			t.Fatal(err)
		}
	}
	mcpOf := o.relay
	if mcpOf == nil {
		mcpOf = func(svc *service.Service) local.MCPRelay {
			s := AgentService(svc)
			if o.wrap != nil {
				s = o.wrap(s)
			}
			r := NewRelayed(s, plugins, "test", io.Discard)
			r.catalog = o.catalog
			return r
		}
	}
	opts := local.Options{Config: host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}),
		Harnesses: plugins, MCP: mcpOf, RelayWriteWait: o.writeWait, Push: o.push, Webhook: o.webhook}
	if o.remote {
		opts.RemoteAddr = "127.0.0.1:0"
		opts.Remote = func(svc *service.Service, port int) http.Handler {
			s := AgentService(svc)
			if o.wrap != nil {
				s = o.wrap(s)
			}
			return NewRemote(s, ServiceTokens(svc), plugins, "test", io.Discard, port).WithWebhook(o.webhook)
		}
	}
	if o.ingress {
		opts.Ingress = func(svc *service.Service, base string) http.Handler {
			return NewIngress(AgentService(svc), ServiceTokens(svc), plugins, "test", io.Discard, base)
		}
	}
	end := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error { return local.ServeWithOptions(ctx, dir, ready, opts) })
	return &relayDaemon{stop: func() { _ = end() }}
}

// relayClient is a synthetic MCP client on a relay's stdio.
type relayClient struct {
	t     *testing.T
	in    io.WriteCloser
	out   *bufio.Reader
	lines chan map[string]json.RawMessage
	done  chan error
	log   *syncLog
	// stop ends the relay process.
	stop func()
}

// startRelay runs local.Relay for d over pipes; the client reads its frames.
func startRelay(t *testing.T, dir string, d local.RelayDescriptor, hold time.Duration) *relayClient {
	return startRelayWith(t, local.RelayOptions{Dir: dir, Descriptor: d, Hold: hold})
}

func startRelayWith(t *testing.T, o local.RelayOptions) *relayClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &relayClient{t: t, in: inW, lines: make(chan map[string]json.RawMessage, 64), done: make(chan error, 1), log: &syncLog{}}
	o.In, o.Out, o.Log = inR, outW, c.log
	ctx, cancel := context.WithCancel(context.Background())
	c.stop = cancel
	go func() {
		c.done <- local.Relay(ctx, o)
		outW.Close()
	}()
	go func() {
		br := bufio.NewReader(outR)
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				close(c.lines)
				return
			}
			var m map[string]json.RawMessage
			if json.Unmarshal(line, &m) != nil {
				t.Errorf("the relay wrote a line that is not JSON: %q", line)
				continue
			}
			c.lines <- m
		}
	}()
	t.Cleanup(func() { cancel(); inW.Close() })
	t.Cleanup(func() {
		if t.Failed() {
			t.Log("relay log:\n" + c.log.String())
		}
	})
	return c
}

// send writes one raw frame.
func (c *relayClient) send(frame string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, frame+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

// sendJSON writes one frame from v.
func (c *relayClient) sendJSON(v any) {
	c.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		c.t.Fatal(err)
	}
	c.send(string(b))
}

// next reads the relay's next frame.
func (c *relayClient) next() map[string]json.RawMessage {
	c.t.Helper()
	select {
	case m, ok := <-c.lines:
		if !ok {
			c.t.Fatal("the relay closed its output")
		}
		return m
	case <-time.After(20 * time.Second):
		c.t.Fatal("no frame from the relay")
	}
	return nil
}

// quiet checks that the relay writes nothing for a while.
func (c *relayClient) quiet(d time.Duration) {
	c.t.Helper()
	select {
	case m := <-c.lines:
		c.t.Fatalf("unexpected frame %s", frame(m))
	case <-time.After(d):
	}
}

func frame(m map[string]json.RawMessage) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// request sends a request with id (raw JSON) and reads its answer.
func (c *relayClient) request(id, method string, params any) map[string]json.RawMessage {
	c.t.Helper()
	p, _ := json.Marshal(params)
	c.send(`{"jsonrpc":"2.0","id":` + id + `,"method":"` + method + `","params":` + string(p) + `}`)
	m := c.next()
	if string(m["id"]) != id {
		c.t.Fatalf("answer to %s has id %s: %s", id, m["id"], frame(m))
	}
	return m
}

// initialize runs the legacy handshake.
func (c *relayClient) initialize(name string, roots bool) map[string]any {
	c.t.Helper()
	caps := map[string]any{}
	if roots {
		caps["roots"] = map[string]any{}
	}
	m := c.request("0", "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": caps,
		"clientInfo": map[string]any{"name": name, "version": "1"}})
	c.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	var out map[string]any
	if err := json.Unmarshal(m["result"], &out); err != nil {
		c.t.Fatalf("initialize: %s", frame(m))
	}
	return out
}

// tool calls a tool with id and returns the tool result.
func (c *relayClient) tool(id, name string, args, meta any) toolResult {
	c.t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	return toolOf(c.t, c.request(id, "tools/call", params))
}

func toolOf(t *testing.T, m map[string]json.RawMessage) toolResult {
	t.Helper()
	var out struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError    bool           `json:"isError"`
		Structured map[string]any `json:"structuredContent"`
	}
	if err := json.Unmarshal(m["result"], &out); err != nil || len(out.Content) == 0 {
		t.Fatalf("not a tool result: %s", frame(m))
	}
	return toolResult{Text: out.Content[0].Text, IsError: out.IsError, Structured: out.Structured}
}

// rpcError is the JSON-RPC error of an answer.
func rpcError(t *testing.T, m map[string]json.RawMessage) acp.RPCError {
	t.Helper()
	var e acp.RPCError
	if err := json.Unmarshal(m["error"], &e); err != nil || e.Message == "" {
		t.Fatalf("not an error: %s", frame(m))
	}
	return e
}

func TestRelayServesTheDaemonsTools(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	init := c.initialize("probe", false)
	caps := init["capabilities"].(map[string]any)["tools"].(map[string]any)
	if caps["listChanged"] != true || !strings.Contains(init["instructions"].(string), "Cuejack runs tasks") {
		t.Fatalf("initialize: %v", init)
	}
	var list struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(c.request("1", "tools/list", map[string]any{})["result"], &list); err != nil || len(list.Tools) != len(OriginatorToolNames()) {
		t.Fatalf("tools/list: %v %d", err, len(list.Tools))
	}
	out := ok(t, c.tool("2", "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b", "worktree": false}, nil))
	if out["taskId"] == "" {
		t.Fatalf("delegate: %v", out)
	}
	fails(t, c.tool("3", "delegate", map[string]any{"bogus": 1}, nil), service.InvalidArgument)
}

func TestAgentShowsTheRelay(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	c := startRelay(t, dir, local.RelayDescriptor{Client: "codex"}, 0)
	c.initialize("codex-mcp-client", false)
	list := ok(t, c.tool("1", "agents", map[string]any{"scope": "machine"}, map[string]any{"threadId": "thr-1"}))
	handle := list["agents"].([]any)[0].(map[string]any)["handle"].(string)
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	served := revision(func() (string, []Tool) {
		s := originatorServer(context.Background(), nil, &codex.Binder{}, "test", newOnceLog(nil), nil)
		return s.Instructions, s.Tools
	}())
	eraOf(t, owner, handle, func(m *service.MCPUse) bool {
		return m != nil && m.Era == EraLegacy && m.Relay == local.RelayProtocol && m.Catalog == served.Catalog && len(m.Catalog) == 16
	})
}

// A relay's home goes only to a binding that declares it takes one
// (harness.Binding.TakesHome); any other descriptor with a home is refused
// before a binder is built.
func TestRelayHomeOnlyForAHomeBinding(t *testing.T) {
	r := NewRelayed(nil, relayPlugins(), "test", nil)
	for _, d := range []local.RelayDescriptor{
		{Instance: "mcp-0123456789abcdef", Client: "claude", Home: "/h"},
		{Instance: "mcp-0123456789abcdef", Originator: "me", Home: "/h"},
		{Instance: "mcp-0123456789abcdef", Join: true, Home: "/h"},
		{Instance: "mcp-0123456789abcdef", Client: "unknown", Home: "/h"},
	} {
		_, err := r.Accept(context.Background(), d)
		var e *service.Error
		if !errors.As(err, &e) || e.Code != service.InvalidArgument || e.Message != "home needs a client whose binding takes a home" {
			t.Errorf("%+v: %v", d, err)
		}
	}
	for _, name := range relayPlugins().Names() {
		b, ok := relayPlugins().Binding(name)
		if ok && b.TakesHome() != (name == "codex") {
			t.Errorf("%s: takes a home %v", name, b.TakesHome())
		}
	}
}
