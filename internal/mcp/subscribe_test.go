package mcp

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// Subscriptions of modern clients behind a relay (spec 2026-07-28,
// basic/patterns/subscriptions and server/tools).

// listen sends subscriptions/listen with id (raw JSON) and filter.
func (c *relayClient) listen(id string, filter any) {
	c.t.Helper()
	p, _ := json.Marshal(map[string]any{"_meta": modernMeta("probe"), "notifications": filter})
	c.send(`{"jsonrpc":"2.0","id":` + id + `,"method":"subscriptions/listen","params":` + string(p) + `}`)
}

// acknowledged reads the acknowledgment of subscription id and returns the
// filter the server agreed to.
func (c *relayClient) acknowledged(id string) map[string]any {
	c.t.Helper()
	m := c.next()
	var p struct {
		Meta          map[string]json.RawMessage `json:"_meta"`
		Notifications map[string]any             `json:"notifications"`
	}
	if string(m["method"]) != `"notifications/subscriptions/acknowledged"` || m["id"] != nil ||
		json.Unmarshal(m["params"], &p) != nil || string(p.Meta[metaSubscriptionID]) != id || p.Notifications == nil {
		c.t.Fatalf("want the acknowledgment of %s, got %s", id, frame(m))
	}
	return p.Notifications
}

// toolsChanged reads a notifications/tools/list_changed on subscription id.
func (c *relayClient) toolsChanged(id string) {
	c.t.Helper()
	m := c.next()
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if string(m["method"]) != `"notifications/tools/list_changed"` || m["id"] != nil ||
		json.Unmarshal(m["params"], &p) != nil || string(p.Meta[metaSubscriptionID]) != id {
		c.t.Fatalf("want notifications/tools/list_changed on %s, got %s", id, frame(m))
	}
}

func described(suffix string) func(string, []Tool) (string, []Tool) {
	return func(text string, tools []Tool) (string, []Tool) {
		out := append([]Tool(nil), tools...)
		out[0].Description += suffix
		return text, out
	}
}

// A modern client subscribes to tool list changes: it is acknowledged with
// the filter the server honors, and after the relay reconnects to a daemon
// with other tools it is told on that subscription, once, with no second
// acknowledgment. A subscription without the tools filter, and one the
// client cancelled, get nothing; neither does a change of the instructions
// alone. Ids above 2^53 stay exact.
func TestSubscriptionTellsOfToolChanges(t *testing.T) {
	dir := stateDir(t)
	d := startRelayDaemon(t, dir, daemonOptions{catalog: described(" (v1)")})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)

	c.listen(`"tools"`, map[string]any{"toolsListChanged": true, "promptsListChanged": true})
	if got := c.acknowledged(`"tools"`); !reflect.DeepEqual(got, map[string]any{"toolsListChanged": true}) {
		t.Fatalf("agreed %v", got)
	}
	// Only types the server does not offer: acknowledged with none of them.
	c.listen("7", map[string]any{"resourcesListChanged": true, "resourceSubscriptions": []string{"file:///x"}, "toolsListChanged": false})
	if got := c.acknowledged("7"); len(got) != 0 {
		t.Fatalf("agreed %v", got)
	}
	big := "9007199254740993"
	c.listen(big, map[string]any{"toolsListChanged": true})
	c.acknowledged(big)
	c.listen(`"gone"`, map[string]any{"toolsListChanged": true})
	c.acknowledged(`"gone"`)
	c.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"gone"}}`)
	// A subscription is answered only when it ends; requests go on.
	ok(t, c.tool("1", "tasks", map[string]any{}, nil))
	c.quiet(300 * time.Millisecond)

	d.stop()
	d = startRelayDaemon(t, dir, daemonOptions{})
	got := map[string]bool{}
	for range 2 {
		m := c.next()
		if string(m["method"]) != `"notifications/tools/list_changed"` {
			t.Fatalf("want a list change, got %s", frame(m))
		}
		var p struct {
			Meta map[string]json.RawMessage `json:"_meta"`
		}
		_ = json.Unmarshal(m["params"], &p)
		got[string(p.Meta[metaSubscriptionID])] = true
	}
	if !got[`"tools"`] || !got[big] {
		t.Fatalf("told %v", got)
	}
	c.quiet(500 * time.Millisecond) // nothing for 7 or the cancelled one, no second acknowledgment
	m := c.request("2", "tools/list", map[string]any{"_meta": modernMeta("probe")})
	var list struct {
		Tools []Tool `json:"tools"`
		TTL   *int   `json:"ttlMs"`
	}
	if json.Unmarshal(m["result"], &list) != nil || strings.HasSuffix(list.Tools[0].Description, " (v1)") || list.TTL == nil || *list.TTL != 0 {
		t.Fatalf("list after the change: %s", frame(m))
	}

	// Only the instructions change: nothing is sent.
	d.stop()
	d = startRelayDaemon(t, dir, daemonOptions{catalog: func(text string, tools []Tool) (string, []Tool) { return text + " More.", tools }})
	ok(t, c.tool("3", "tasks", map[string]any{}, nil))
	c.quiet(500 * time.Millisecond)

	// The client ends a subscription while the daemon is down: it is not
	// restored.
	d.stop()
	c.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":` + big + `}}`)
	startRelayDaemon(t, dir, daemonOptions{catalog: described(" (v3)")})
	c.toolsChanged(`"tools"`)
	c.quiet(500 * time.Millisecond)
	if !strings.Contains(c.log.String(), "the client was told on subscription") {
		t.Fatal(c.log.String())
	}
	// An open subscription is owed no answer: the end of input stops the
	// relay at once.
	c.in.Close()
	select {
	case err := <-c.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an open subscription holds the relay after the end of its input")
	}
}

// A subscription the daemon ends is not restored: a daemon that cannot
// serve it after a reconnect answers it, the client gets that answer, and
// later changes are not sent on it.
func TestEndedSubscriptionIsNotRestored(t *testing.T) {
	dir := stateDir(t)
	d := startRelayDaemon(t, dir, daemonOptions{catalog: described(" (v1)")})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	c.listen("1", map[string]any{"toolsListChanged": true})
	c.acknowledged("1")
	d.stop()
	old := startRelayDaemon(t, dir, rawDaemon(rawRelay{catalog: local.RelayCatalog{Catalog: "c1", Tools: "t1"}, answer: v1Answer}))
	if m := c.next(); string(m["id"]) != "1" || rpcError(t, m).Code != acp.CodeMethodNotFound {
		t.Fatalf("want the old daemon's answer to the subscription, got %s", frame(m))
	}
	old.stop()
	startRelayDaemon(t, dir, daemonOptions{})
	ok(t, c.tool("2", "tasks", map[string]any{}, nil))
	c.quiet(500 * time.Millisecond)
}

// subscriptions/listen needs a filter object; outside a relay, and in the
// legacy era, it is not served, and listChanged stays false.
func TestListenNeedsAFilterAndARelay(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	for i, params := range []map[string]any{
		{"_meta": modernMeta("probe")},
		{"_meta": modernMeta("probe"), "notifications": []any{}},
		{"_meta": modernMeta("probe"), "notifications": map[string]any{"toolsListChanged": "yes"}},
	} {
		if e := rpcError(t, c.request(string(rune('1'+i)), "subscriptions/listen", params)); e.Code != acp.CodeInvalidParams {
			t.Fatalf("params %v: %+v", params, e)
		}
	}
	c.initialize("probe", false)
	if e := rpcError(t, c.request("5", "subscriptions/listen", map[string]any{"notifications": map[string]any{"toolsListChanged": true}})); e.Code != acp.CodeMethodNotFound {
		t.Fatalf("legacy listen: %+v", e)
	}

	w, r, _ := serveWith(t, probeServer(nil))
	writeRequest(t, w, 1, "server/discover", map[string]any{"_meta": modernMeta("probe")})
	if d := object(t, next(t, r)); d["capabilities"].(map[string]any)["tools"].(map[string]any)["listChanged"] != false {
		t.Fatalf("discover outside a relay: %v", d)
	}
	writeRequest(t, w, 2, "subscriptions/listen", map[string]any{"_meta": modernMeta("probe"), "notifications": map[string]any{"toolsListChanged": true}})
	if got := next(t, r); got.Error == nil || got.Error.Code != acp.CodeMethodNotFound {
		t.Fatalf("listen outside a relay: %+v", got)
	}
}

// cancellingRelay is a daemon that acknowledges a subscription and then
// ends it with notifications/cancelled, as the cancellation pattern lets a
// server do.
type cancellingRelay struct{}

func (cancellingRelay) Accept(context.Context, local.RelayDescriptor) (local.RelaySession, error) {
	return cancellingRelay{}, nil
}
func (cancellingRelay) Catalog() local.RelayCatalog {
	return local.RelayCatalog{Catalog: "c0", Tools: "t0"}
}
func (cancellingRelay) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var peer *acp.Peer
	ready := make(chan struct{})
	peer = acp.NewPeer(in, out, func(f acp.Frame) error {
		<-ready
		if f.IsRequest() && f.Method == "subscriptions/listen" {
			_ = peer.Notify("notifications/subscriptions/acknowledged", map[string]any{
				"_meta": map[string]any{metaSubscriptionID: f.ID}, "notifications": map[string]any{"toolsListChanged": true}})
			_ = peer.Notify("notifications/cancelled", map[string]any{"requestId": f.ID, "reason": "shutting down"})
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

// A subscription the daemon cancels has ended: the client gets the
// cancellation, and the relay does not restore it on the next daemon.
func TestServerCancelledSubscriptionIsNotRestored(t *testing.T) {
	dir := stateDir(t)
	d := startRelayDaemon(t, dir, daemonOptions{relay: func(*service.Service) local.MCPRelay { return cancellingRelay{} }})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	c.listen("1", map[string]any{"toolsListChanged": true})
	c.acknowledged("1")
	if m := c.next(); string(m["method"]) != `"notifications/cancelled"` || !strings.Contains(string(m["params"]), `"requestId":1`) {
		t.Fatalf("want the daemon's cancellation, got %s", frame(m))
	}
	d.stop()
	startRelayDaemon(t, dir, daemonOptions{})
	ok(t, c.tool("2", "tasks", map[string]any{}, nil))
	c.quiet(500 * time.Millisecond)
}
