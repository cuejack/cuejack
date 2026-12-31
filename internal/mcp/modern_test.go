package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/host"
)

// modernMeta is the per-request metadata of a 2026-07-28 client.
func modernMeta(client string) map[string]any {
	return map[string]any{
		metaProtocolVersion:    "2026-07-28",
		metaClientCapabilities: map[string]any{},
		metaClientInfo:         map[string]string{"name": client, "version": "1"},
	}
}

// probeServer has one tool that says what its session knew, and one that
// waits until its request is cancelled.
func probeServer(cancelled chan<- string) Server {
	return Server{Info: acp.Implementation{Name: "t", Version: "0"}, Instructions: "use it",
		Tools: []Tool{
			{Name: "who", InputSchema: map[string]any{"type": "object"}, Call: func(_ context.Context, c Call) Result {
				return Result{Text: c.Session.Client().Name}
			}},
			{Name: "wait", InputSchema: map[string]any{"type": "object"}, Call: func(ctx context.Context, c Call) Result {
				select {
				case <-ctx.Done():
					cancelled <- string(c.Arguments)
				case <-time.After(20 * time.Second):
				}
				return Result{Text: "ended"}
			}},
		}}
}

func writeRequest(t *testing.T, w io.Writer, id any, method string, params any) {
	t.Helper()
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != nil {
		msg["id"] = id
	}
	if params != nil {
		msg["params"] = params
	}
	line, _ := json.Marshal(msg)
	if _, err := w.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
}

func object(t *testing.T, got reply) map[string]any {
	t.Helper()
	if got.Error != nil {
		t.Fatalf("error: %+v", got.Error)
	}
	m, _ := got.Result.(map[string]any)
	return m
}

// A dual-era client probes with server/discover, as Claude Code does: a
// DiscoverResult or -32022 means modern, any other error means legacy and a
// fallback to initialize. Against Cuejack it stays modern, and the modern
// requests are served statelessly with resultType, the cache hints and
// serverInfo. A legacy initialize on the same process still works, with the
// results it had before.
func TestDiscoverProbeAndBothEras(t *testing.T) {
	t.Parallel()
	w, r, _ := serveWith(t, probeServer(nil))

	writeRequest(t, w, 1, "server/discover", map[string]any{"_meta": modernMeta("Claude Code")})
	d := object(t, next(t, r))
	caps, _ := d["capabilities"].(map[string]any)
	info, _ := d["_meta"].(map[string]any)[metaServerInfo].(map[string]any)
	if d["resultType"] != "complete" || fmt.Sprint(d["supportedVersions"]) != "[2026-07-28]" || caps["tools"] == nil ||
		d["instructions"] != "use it" || d["ttlMs"] != float64(listTTLMillis) || d["cacheScope"] != "private" || info["name"] != "t" {
		t.Fatal(d)
	}

	// An unsupported version is a modern error with the versions to retry.
	old := modernMeta("x")
	old[metaProtocolVersion] = "2099-01-01"
	writeRequest(t, w, 2, "server/discover", map[string]any{"_meta": old})
	got := next(t, r)
	var data struct {
		Supported []string `json:"supported"`
		Requested string   `json:"requested"`
	}
	if got.Error == nil || got.Error.Code != CodeUnsupportedProtocolVersion || json.Unmarshal(got.Error.Data, &data) != nil ||
		fmt.Sprint(data.Supported) != "[2026-07-28]" || data.Requested != "2099-01-01" {
		t.Fatalf("unsupported version: %+v", got)
	}

	// A modern request without clientCapabilities is malformed.
	noCaps := modernMeta("x")
	delete(noCaps, metaClientCapabilities)
	writeRequest(t, w, 3, "tools/list", map[string]any{"_meta": noCaps})
	if got := next(t, r); got.Error == nil || got.Error.Code != acp.CodeInvalidParams || !strings.Contains(got.Error.Message, metaClientCapabilities) {
		t.Fatalf("no capabilities: %+v", got)
	}

	writeRequest(t, w, 4, "tools/list", map[string]any{"_meta": modernMeta("Claude Code")})
	l := object(t, next(t, r))
	if l["resultType"] != "complete" || l["ttlMs"] != float64(listTTLMillis) || l["cacheScope"] != "private" || len(l["tools"].([]any)) != 2 {
		t.Fatal(l)
	}
	writeRequest(t, w, 5, "tools/call", map[string]any{"name": "who", "arguments": map[string]any{}, "_meta": modernMeta("Claude Code")})
	c := object(t, next(t, r))
	if c["resultType"] != "complete" || c["content"].([]any)[0].(map[string]any)["text"] != "Claude Code" {
		t.Fatal(c)
	}
	// ping and initialize are not modern methods.
	writeRequest(t, w, 6, "ping", map[string]any{"_meta": modernMeta("x")})
	if got := next(t, r); got.Error == nil || got.Error.Code != acp.CodeMethodNotFound {
		t.Fatalf("modern ping: %+v", got)
	}

	// A legacy client on the same process: the handshake and results of
	// before, with no modern fields; its clientInfo is the connection's.
	writeRequest(t, w, 7, "initialize", map[string]any{"protocolVersion": "2025-11-25", "clientInfo": map[string]string{"name": "Old"}, "capabilities": map[string]any{}})
	h := object(t, next(t, r))
	if h["protocolVersion"] != "2025-11-25" || h["instructions"] != "use it" || h["resultType"] != nil {
		t.Fatal(h)
	}
	writeRequest(t, w, 8, "tools/list", nil)
	if l := object(t, next(t, r)); l["resultType"] != nil || l["ttlMs"] != nil || len(l["tools"].([]any)) != 2 {
		t.Fatal(l)
	}
	writeRequest(t, w, 9, "tools/call", map[string]any{"name": "who", "arguments": map[string]any{}})
	if c := object(t, next(t, r)); c["resultType"] != nil || c["content"].([]any)[0].(map[string]any)["text"] != "Old" {
		t.Fatal(c)
	}
	writeRequest(t, w, 10, "ping", nil)
	if got := object(t, next(t, r)); len(got) != 0 {
		t.Fatal(got)
	}
	// A modern request after initialize stays modern and does not see the
	// legacy client's identity.
	writeRequest(t, w, 11, "tools/call", map[string]any{"name": "who", "arguments": map[string]any{}, "_meta": modernMeta("New")})
	if c := object(t, next(t, r)); c["content"].([]any)[0].(map[string]any)["text"] != "New" {
		t.Fatal(c)
	}
}

// notifications/cancelled stops the request it names, in both eras, and
// the request gets no answer; an unknown id is ignored.
func TestCancelledRequestGetsNoAnswer(t *testing.T) {
	t.Parallel()
	cancelled := make(chan string, 2)
	w, r, _ := serveWith(t, probeServer(cancelled))
	for i, meta := range []any{nil, modernMeta("x")} {
		id := fmt.Sprintf("req-%d", i)
		params := map[string]any{"name": "wait", "arguments": map[string]any{}}
		if meta != nil {
			params["_meta"] = meta
		}
		writeRequest(t, w, id, "tools/call", params)
		time.Sleep(50 * time.Millisecond) // the cancel must find it running
		writeRequest(t, w, nil, "notifications/cancelled", map[string]any{"requestId": "unknown"})
		writeRequest(t, w, nil, "notifications/cancelled", map[string]any{"requestId": id, "reason": "test"})
		select {
		case <-cancelled:
		case <-time.After(10 * time.Second):
			t.Fatal("the tool did not see the cancellation")
		}
		writeRequest(t, w, 100+i, "tools/list", nil)
		if got := next(t, r); string(got.ID) != fmt.Sprint(100+i) {
			t.Fatalf("answer after cancel: %s", got.ID)
		}
	}
}

// Request ids keep their exact value: cancelling 2^53+1 leaves 2^53
// running, though both are the same float64. 7 and 7.0 are one id, a huge
// exponent costs nothing, and a requestId that is neither a string nor a number is no id.
func TestCancelKeepsLargeIDsApart(t *testing.T) {
	t.Parallel()
	cancelled := make(chan string, 2)
	w, r, _ := serveWith(t, probeServer(cancelled))
	low, high := json.RawMessage("9007199254740992"), json.RawMessage("9007199254740993")
	writeRequest(t, w, low, "tools/call", map[string]any{"name": "wait", "arguments": map[string]any{"n": "low"}})
	writeRequest(t, w, high, "tools/call", map[string]any{"name": "wait", "arguments": map[string]any{"n": "high"}})
	time.Sleep(50 * time.Millisecond)
	writeRequest(t, w, nil, "notifications/cancelled", map[string]any{"requestId": true})
	writeRequest(t, w, nil, "notifications/cancelled", map[string]any{"requestId": high})
	if got := <-cancelled; !strings.Contains(got, "high") {
		t.Fatalf("cancelled %s", got)
	}
	select {
	case got := <-cancelled:
		t.Fatalf("also cancelled %s", got)
	case <-time.After(300 * time.Millisecond):
	}
	writeRequest(t, w, nil, "notifications/cancelled", map[string]any{"requestId": low})
	if got := <-cancelled; !strings.Contains(got, "low") {
		t.Fatalf("cancelled %s", got)
	}
	writeRequest(t, w, 200, "tools/list", nil)
	if got := next(t, r); string(got.ID) != "200" {
		t.Fatalf("answer after cancel: %s", got.ID)
	}
	for _, c := range []struct {
		a, b string
		same bool
	}{{"7", "7.0", true}, {"7", "7e0", true}, {"-0", "0", true}, {"7", `"7"`, false}, {"1e999999999", "1e999999999", true}, {"9007199254740992", "9007199254740993", false}, {`"a"`, `"\u0061"`, true}} {
		ka, _ := requestKey(json.RawMessage(c.a))
		kb, _ := requestKey(json.RawMessage(c.b))
		if (ka == kb) != c.same {
			t.Errorf("%s and %s: %q %q", c.a, c.b, ka, kb)
		}
	}
	for _, bad := range []string{"true", "null", "{}", "[1]"} {
		if _, ok := requestKey(json.RawMessage(bad)); ok {
			t.Errorf("%s is an id", bad)
		}
	}
}

// A notices wait that the client cancels gets no answer, also after the
// time it would have ended.
func TestCancelledNoticesWaitStops(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	wait, err := p.Start("tools/call", map[string]any{"name": "notices", "arguments": map[string]any{"waitSeconds": 2}, "_meta": modernMeta("x")})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := p.Notify("notifications/cancelled", map[string]any{"requestId": json.RawMessage(wait.ID)}); err != nil {
		t.Fatal(err)
	}
	ok(t, use(t, p, "tasks", nil, modernMeta("x")))
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if f, err := wait.Wait(ctx); err == nil {
		t.Fatalf("cancelled wait answered: %s", f.Raw)
	}
}

// The executor bridge serves a modern task_done, and Codex's threadId sits
// beside the modern keys in `_meta`.
func TestBridgeServesModernRequests(t *testing.T) {
	t.Parallel()
	socket := socketPath(t)
	f := &fakeHost{answer: func(_ host.ReportParams) (any, *acp.RPCError) { return host.ReportResult{Seq: 1}, nil }}
	f.listen(t, socket)
	p := bridge(t, socket)
	meta := modernMeta("codex-acp")
	meta["threadId"] = "th-1"
	out := call(t, p, "tools/call", map[string]any{"name": "task_done", "arguments": report, "_meta": meta})
	if out["resultType"] != "complete" || out["isError"] != nil || !strings.Contains(out["content"].([]any)[0].(map[string]any)["text"].(string), "att-1") {
		t.Fatal(out)
	}
	if got := f.reports(); len(got) != 1 || got[0].Report.AttemptID != "att-1" {
		t.Fatal(got)
	}
	d := call(t, p, "server/discover", map[string]any{"_meta": modernMeta("codex-acp")})
	if d["resultType"] != "complete" || d["_meta"].(map[string]any)[metaServerInfo].(map[string]any)["name"] != "cuejack_executor" {
		t.Fatal(d)
	}
}
