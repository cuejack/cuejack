package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// pollResult is an events/poll result.
type pollResult struct {
	Events []struct {
		EventID string            `json:"eventId"`
		Name    string            `json:"name"`
		Data    map[string]string `json:"data"`
	} `json:"events"`
	Cursor     string `json:"cursor"`
	Truncated  bool   `json:"truncated"`
	HasMore    bool   `json:"hasMore"`
	NextPollMs int64  `json:"nextPollMs"`
}

func pollOf(t *testing.T, m map[string]json.RawMessage) pollResult {
	t.Helper()
	var p pollResult
	if m["error"] != nil || json.Unmarshal(m["result"], &p) != nil || p.Cursor == "" {
		t.Fatalf("events/poll: %s", frame(m))
	}
	return p
}

func pollArgs(handle string, cursor any) map[string]any {
	p := map[string]any{"name": events.EventName, "cursor": cursor, "_meta": modernMeta("probe")}
	if handle != "" {
		p["arguments"] = map[string]any{"handle": handle}
	}
	return p
}

// joinedOver joins one conversation on a local relay in the join mode.
func joinedOver(t *testing.T, c *relayClient, id string) string {
	t.Helper()
	r := c.tool(id, "join", map[string]any{}, modernMeta("probe"))
	h, _ := r.Structured["handle"].(string)
	if r.IsError || h == "" {
		t.Fatalf("join: %+v", r)
	}
	return h
}

// The local stdio server offers events to a joined conversation
// : the capability, the list (poll only), a poll from now,
// a message as one event with the handle and the digest's text, the
// cursor past it as its receipt (the notices pull no longer returns it), a
// cursor of another caller as a gap, another connection's handle and bad
// requests refused.
func TestLocalEventsPoll(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	a := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	b := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	ha, hb := joinedOver(t, a, "1"), joinedOver(t, b, "1")

	var discover struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	m := a.request("2", "server/discover", map[string]any{"_meta": modernMeta("probe")})
	if json.Unmarshal(m["result"], &discover) != nil || !strings.Contains(string(discover.Capabilities["extensions"]), events.ExtensionID) ||
		discover.Capabilities["events"] != nil {
		t.Fatalf("server/discover: %s", frame(m))
	}
	var list struct {
		Events []struct {
			Delivery    []string       `json:"delivery"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"events"`
	}
	m = a.request("3", "events/list", map[string]any{"_meta": modernMeta("probe")})
	if json.Unmarshal(m["result"], &list) != nil || len(list.Events) != 1 || strings.Join(list.Events[0].Delivery, ",") != "poll,push" {
		t.Fatalf("events/list: %s", frame(m))
	}

	start := pollOf(t, a.request("4", "events/poll", pollArgs(ha, nil)))
	if len(start.Events) != 0 || start.Truncated || start.NextPollMs != nextPollLocal.Milliseconds() {
		t.Fatalf("from now: %+v", start)
	}
	if r := b.tool("5", "send", map[string]any{"handle": hb, "to": ha, "text": "hello over events"}, modernMeta("probe")); r.IsError {
		t.Fatalf("send: %+v", r)
	}
	got := pollOf(t, a.request("6", "events/poll", pollArgs(ha, start.Cursor)))
	if len(got.Events) != 1 || got.Events[0].Name != events.EventName || got.Events[0].Data["handle"] != ha ||
		got.Events[0].Data["digestId"] != got.Events[0].EventID || !strings.Contains(got.Events[0].Data["text"], "hello over events") {
		t.Fatalf("the message: %+v", got)
	}
	again := pollOf(t, a.request("7", "events/poll", pollArgs(ha, start.Cursor)))
	if len(again.Events) != 1 || again.Events[0].EventID != got.Events[0].EventID {
		t.Fatalf("not taken, so sent again: %+v", again)
	}
	taken := pollOf(t, a.request("8", "events/poll", pollArgs(ha, got.Cursor)))
	if len(taken.Events) != 0 || taken.Cursor != got.Cursor {
		t.Fatalf("after the receipt: %+v", taken)
	}
	r := a.tool("9", "notices", map[string]any{"handle": ha}, modernMeta("probe"))
	if list, _ := r.Structured["notices"].([]any); r.IsError || len(list) != 0 {
		t.Fatalf("a delivered event's notice is still pending: %+v", r)
	}

	other := pollOf(t, b.request("10", "events/poll", pollArgs(hb, got.Cursor)))
	if !other.Truncated || len(other.Events) != 0 {
		t.Fatalf("another caller's cursor: %+v", other)
	}
	for _, c := range []struct {
		params map[string]any
		code   int
	}{
		{pollArgs(hb, nil), events.CodeForbidden},
		{map[string]any{"name": "x.y", "arguments": map[string]any{"handle": ha}, "_meta": modernMeta("probe")}, events.CodeNotFound},
		{map[string]any{"name": events.EventName, "_meta": modernMeta("probe")}, events.CodeInvalidParams},
		{map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": ha, "x": 1}, "_meta": modernMeta("probe")}, events.CodeInvalidParams},
		{map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": ha}, "cursor": 3, "_meta": modernMeta("probe")}, events.CodeInvalidParams},
		{map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": ha}, "maxEvents": 0, "_meta": modernMeta("probe")}, events.CodeInvalidParams},
		{map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": ha}, "maxAgeMs": -1, "_meta": modernMeta("probe")}, events.CodeInvalidParams},
	} {
		if code, _ := eventError(t, a.request("11", "events/poll", c.params)); code != c.code {
			t.Errorf("%v: code %d, want %d", c.params, code, c.code)
		}
	}
}

// A connection whose sessions have their own route (a harness binder: the
// Claude Code Mod, Codex's push) or an executor's offers no events: no
// capability, and events/* is not a method.
func TestHarnessConnectionsOfferNoEvents(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	for _, d := range []local.RelayDescriptor{{Client: "claude"}, {Client: "codex", Home: "/codex/home"}, {Originator: "child", Executor: true}} {
		c := startRelay(t, dir, d, 0)
		m := c.request("1", "server/discover", map[string]any{"_meta": modernMeta("probe")})
		if strings.Contains(string(m["result"]), events.ExtensionID) {
			t.Errorf("%+v offers events: %s", d, frame(m))
		}
		for _, method := range []string{"events/list", "events/poll"} {
			if code, _ := eventError(t, c.request("2", method, pollArgs("", nil))); code != -32601 {
				t.Errorf("%+v %s: code %d", d, method, code)
			}
		}
	}
	// An explicit originator has no other route: it polls, with no
	// arguments.
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	p := pollOf(t, c.request("1", "events/poll", pollArgs("", nil)))
	if p.Truncated || len(p.Events) != 0 {
		t.Fatalf("explicit: %+v", p)
	}
}

// The remote endpoint lists webhook and poll; a poll carries Mcp-Name; a
// handle with a webhook subscription is refused a poll, one route per
// originator.
func TestRemoteEventsPoll(t *testing.T) {
	cb := newCallback(t)
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true, webhook: cb.webhook()})
	url := remoteURL(t, dir)
	_, token := newGrant(t, dir, "dot")
	cloud := newRemote(t, url, token, "dot")
	h := cloud.join("chat")
	_, m := cloud.request("events/list", nil, nil)
	if !strings.Contains(string(m["result"]), `"delivery":["webhook","push","poll"]`) {
		t.Fatalf("events/list: %s", frame(m))
	}
	status, m := cloud.request("events/poll", pollArgs(h, nil), func(h http.Header) { h.Del("Mcp-Name") })
	if code, _ := eventError(t, m); status != http.StatusBadRequest || code != -32020 {
		t.Fatalf("no Mcp-Name: %d %s", status, frame(m))
	}
	_, m = cloud.request("events/poll", pollArgs(h, nil), nil)
	if p := pollOf(t, m); p.NextPollMs != nextPollRemote.Milliseconds() {
		t.Fatalf("remote poll: %+v", p)
	}
	if _, m := cloud.request("events/subscribe", subscription(h, "https://example.com/mcp-events/cb_1", testSecret), nil); m["result"] == nil {
		t.Fatal(frame(m))
	}
	_, m = cloud.request("events/poll", pollArgs(h, nil), nil)
	if code, _ := eventError(t, m); code != events.CodeForbidden {
		t.Fatalf("a poll beside the webhook: %s", frame(m))
	}
}

// pollRaw sends one events/poll frame as written and returns the answer.
func pollRaw(t *testing.T, c *relayClient, id, params string) map[string]json.RawMessage {
	t.Helper()
	c.send(`{"jsonrpc":"2.0","id":"` + id + `","method":"events/poll","params":` + params + `}`)
	m := c.next()
	if string(m["id"]) != `"`+id+`"` {
		t.Fatalf("answer to %s: %s", id, frame(m))
	}
	return m
}

// An ambiguous poll changes nothing: a cursor or a handle given twice, or
// a member the request does not have, is invalid params before any
// binding, and the open digest stays open (the next poll from the old
// position sends it again). An explicit maxAgeMs of 0 with a cursor means
// now: the earlier event is withdrawn and the answer says truncated; with
// a null cursor it is not read.
func TestPollAmbiguousAndAge(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	a := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	b := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	ha, hb := joinedOver(t, a, "1"), joinedOver(t, b, "1")
	start := pollOf(t, a.request("2", "events/poll", pollArgs(ha, nil)))
	if r := b.tool("3", "send", map[string]any{"handle": hb, "to": ha, "text": "hello"}, modernMeta("probe")); r.IsError {
		t.Fatal(r)
	}
	got := pollOf(t, a.request("4", "events/poll", pollArgs(ha, start.Cursor)))
	if len(got.Events) != 1 {
		t.Fatalf("%+v", got)
	}
	var raw struct {
		Events []map[string]json.RawMessage `json:"events"`
	}
	if m := a.request("40", "events/poll", pollArgs(ha, start.Cursor)); json.Unmarshal(m["result"], &raw) != nil ||
		len(raw.Events) != 1 || string(raw.Events[0]["cursor"]) != "null" {
		t.Fatalf("a poll's event without an explicit null cursor: %s", frame(m))
	}
	meta, _ := json.Marshal(modernMeta("probe"))
	for i, params := range []string{
		fmt.Sprintf(`{"name":"notices.new","arguments":{"handle":%q},"cursor":null,"cursor":%q,"_meta":%s}`, ha, got.Cursor, meta),
		fmt.Sprintf(`{"name":"notices.new","arguments":{"handle":%q,"handle":%q},"cursor":%q,"_meta":%s}`, hb, ha, got.Cursor, meta),
		fmt.Sprintf(`{"name":"notices.new","arguments":{"handle":%q},"cursor":%q,"heartbeatMs":1,"_meta":%s}`, ha, got.Cursor, meta),
	} {
		if code, _ := eventError(t, pollRaw(t, a, fmt.Sprint("dup", i), params)); code != events.CodeInvalidParams {
			t.Errorf("%s: code %d", params, code)
		}
	}
	again := pollOf(t, a.request("5", "events/poll", pollArgs(ha, start.Cursor)))
	if len(again.Events) != 1 || again.Events[0].EventID != got.Events[0].EventID {
		t.Fatalf("an ambiguous poll took the digest: %+v", again)
	}
	fromNow := pollArgs(ha, nil)
	fromNow["maxAgeMs"] = 0
	if p := pollOf(t, a.request("6", "events/poll", fromNow)); p.Truncated || len(p.Events) != 0 {
		t.Fatalf("maxAgeMs with a null cursor: %+v", p)
	}
	zero := pollArgs(ha, start.Cursor)
	zero["maxAgeMs"] = 0
	if p := pollOf(t, a.request("7", "events/poll", zero)); !p.Truncated || len(p.Events) != 0 {
		t.Fatalf("maxAgeMs 0: %+v", p)
	}
}

// ambiguousPolls are events/poll frames, each with id 1, that a decoder
// matching names without case or keeping the last of two could read as
// a receipt of cursor: a repeated cursor, a case variant of cursor beside
// it or alone, two params, a case variant of params beside them, and a
// case variant of method that picks events/poll or hides it.
// handler marks a poll whose params the poll handler refuses; the others
// fail the frame check before dispatch.
func ambiguousPolls(handle, cursor string) []struct {
	name, frame string
	handler     bool
} {
	meta, _ := json.Marshal(modernMeta("probe"))
	params := func(fields string) string {
		return fmt.Sprintf(`{"name":"notices.new","arguments":{"handle":%q},%s,"_meta":%s}`, handle, fields, meta)
	}
	poll := func(rest string) string { return `{"jsonrpc":"2.0","id":1,"method":"events/poll",` + rest + `}` }
	last := fmt.Sprintf(`"cursor":%q`, cursor)
	none := params(`"cursor":null`)
	return []struct {
		name, frame string
		handler     bool
	}{
		{"exact", poll(`"params":` + params(`"cursor":null,`+last)), false},
		{"alias", poll(`"params":` + params(fmt.Sprintf(`"cursor":null,"Cursor":%q`, cursor))), true},
		{"aliasOnly", poll(`"params":` + params(fmt.Sprintf(`"Cursor":%q`, cursor))), true},
		{"twoParams", poll(`"params":` + none + `,"params":` + params(last)), false},
		{"paramsAlias", poll(`"params":` + none + `,"Params":` + params(last)), false},
		{"methodAlias", `{"jsonrpc":"2.0","id":1,"method":"tools/list","Method":"events/poll","params":` + params(last) + `}`, false},
		{"methodHidden", poll(`"Method":"tools/list","params":` + params(last)), false},
	}
}

// A receipt comes only from an unambiguous frame, checked before any
// decoder keeps one of two values or folds a name's case (ambiguousPolls):
// each is -32602, and the open digest stays open: the next poll from the
// old position sends it again and its notice is still pending. tools/call,
// outside the events methods, is served as before.
func TestPollAmbiguousFrame(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	a := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	b := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	ha, hb := joinedOver(t, a, "1"), joinedOver(t, b, "1")
	start := pollOf(t, a.request("2", "events/poll", pollArgs(ha, nil)))
	if r := b.tool("3", "send", map[string]any{"handle": hb, "to": ha, "text": "hello"}, modernMeta("probe")); r.IsError {
		t.Fatal(r)
	}
	got := pollOf(t, a.request("4", "events/poll", pollArgs(ha, start.Cursor)))
	if len(got.Events) != 1 {
		t.Fatalf("%+v", got)
	}
	for i, c := range ambiguousPolls(ha, got.Cursor) {
		a.send(c.frame)
		m := a.next()
		if code, _ := eventError(t, m); code != events.CodeInvalidParams || string(m["id"]) != "1" {
			t.Errorf("%s: %s", c.name, frame(m))
		}
		again := pollOf(t, a.request(fmt.Sprint(10+i), "events/poll", pollArgs(ha, start.Cursor)))
		if len(again.Events) != 1 || again.Events[0].EventID != got.Events[0].EventID {
			t.Fatalf("%s: an ambiguous poll took the digest: %+v", c.name, again)
		}
		r := a.tool(fmt.Sprint(30+i), "notices", map[string]any{"handle": ha}, modernMeta("probe"))
		if pending, ok := r.Structured["notices"].([]any); !ok || r.IsError || len(pending) != 1 {
			t.Fatalf("%s: the notice must stay pending: %+v", c.name, r)
		}
	}
	// tools/call keeps its decoding: a repeated member is not refused.
	meta, _ := json.Marshal(modernMeta("probe"))
	a.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":"call","method":"tools/call","params":{"name":"notices","name":"notices","arguments":{"handle":%q},"_meta":%s}}`, ha, meta))
	if m := a.next(); string(m["id"]) != `"call"` || m["result"] == nil {
		t.Fatalf("tools/call with a repeated member: %s", frame(m))
	}
}

// The remote endpoint refuses the same ambiguous polls with -32602: 400
// when the frame check refuses it, 200 when the poll handler refuses its
// params; the open digest stays open.
func TestRemotePollAmbiguousFrame(t *testing.T) {
	cb := newCallback(t)
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true, webhook: cb.webhook()})
	url := remoteURL(t, dir)
	_, token := newGrant(t, dir, "dot")
	a := newRemote(t, url, token, "dot")
	_, token2 := newGrant(t, dir, "other")
	b := newRemote(t, url, token2, "other")
	h, h2 := a.join("chat"), b.join("chat")
	pollFrom := func(cursor any) pollResult {
		_, m := a.request("events/poll", pollArgs(h, cursor), nil)
		return pollOf(t, m)
	}
	start := pollFrom(nil)
	ok(t, b.tool("send", map[string]any{"handle": h2, "to": h, "text": "hello"}))
	got := pollFrom(start.Cursor)
	if len(got.Events) != 1 {
		t.Fatalf("%+v", got)
	}
	for _, c := range ambiguousPolls(h, got.Cursor) {
		status, m := a.raw([]byte(c.frame), nil)
		want := http.StatusBadRequest
		if c.handler {
			want = http.StatusOK
		}
		if code, _ := eventError(t, m); status != want || code != events.CodeInvalidParams {
			t.Errorf("%s: %d %s", c.name, status, frame(m))
		}
		again := pollFrom(start.Cursor)
		if len(again.Events) != 1 || again.Events[0].EventID != got.Events[0].EventID {
			t.Fatalf("%s: an ambiguous poll took the digest: %+v", c.name, again)
		}
		if n := len(ok(t, a.tool("notices", map[string]any{"handle": h}))["notices"].([]any)); n != 1 {
			t.Fatalf("%s: %d notices pending, want 1", c.name, n)
		}
	}
}

// A cursor of the ledger's history before a declared restore is a gap:
// it is no receipt of the digest the restored ledger made at the same
// position, which stays open.
func TestPollRestoreIsAGap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "original")
	s, err := task.Open(freshPath(t, path))
	if err != nil {
		t.Fatal(err)
	}
	join := func(k string) task.Agent {
		a, _, err := s.JoinAgent(ctx, task.JoinIn{Client: "test", Surface: "generic", Connection: "con_1", Key: k})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a, b := join("a"), join("b")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved, oldID string
	for _, restored := range []bool{false, true} {
		p := filepath.Join(t.TempDir(), "ledger")
		if err := os.WriteFile(p, backup, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := task.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if restored {
			if _, err := s.DeclareRestored(ctx, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ReleaseRestored(ctx); err != nil {
				t.Fatal(err)
			}
		}
		c := AgentService(service.New(s, host.Config{}, relayPlugins()))
		j := &Joined{Connection: "con_1", Check: c.BindJoined}
		get := func(cur any) map[string]any {
			t.Helper()
			args, _ := json.Marshal(pollArgs(a.Handle, cur))
			r, e := poll(ctx, c, j, events.Shape{Handle: true}, args, nextPollLocal)
			if e != nil {
				t.Fatal(e)
			}
			return r
		}
		start := get(nil)
		key := fmt.Sprint(restored)
		if _, _, err := s.Send(ctx, task.SendIn{Sender: b.Handle, Recipient: a.Handle, To: a.Handle, Key: key, Body: key}); err != nil {
			t.Fatal(err)
		}
		reply := get(start["cursor"])
		id := reply["events"].([]map[string]any)[0]["eventId"].(string)
		if !restored {
			saved, oldID = reply["cursor"].(string), id
			continue
		}
		if id == oldID || reply["cursor"] == saved {
			t.Fatalf("the restored history gave the same event or cursor: %s %v", id, reply["cursor"])
		}
		// The restored reply was lost: the client resumes from the cursor
		// it saved before the restore.
		got := get(saved)
		dg, err := s.DigestByID(ctx, id)
		if err != nil || dg.Phase != task.DigestSending || got["truncated"] != true {
			t.Fatalf("an old history's cursor: truncated %v, the new digest %s %v", got["truncated"], dg.Phase, err)
		}
	}
}

// The service's own checks of a poll: a harness plugin's originator has
// its own route; at most four events a poll.
func TestPollServiceChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	svc := service.New(s, host.Config{}, relayPlugins())
	for _, name := range []string{"claude:synthetic", "codex:synthetic", "plain"} {
		_, err := svc.PollEvents(ctx, service.Agent, service.EventsPollRequest{Originator: name, Max: 4, FromNow: true})
		if name == "plain" && err != nil || name != "plain" && service.CodeOf(err) != service.PermissionDenied {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := svc.PollEvents(ctx, service.Agent, service.EventsPollRequest{Originator: "plain", Max: 5, FromNow: true}); service.CodeOf(err) != service.InvalidArgument {
		t.Errorf("five events: %v", err)
	}
}

// One route per originator in the subscribe too: while a poll's digest
// waits for its confirming cursor, the handle's first webhook subscription
// is refused (Forbidden); after that poll it is taken, and the callback
// never gets the poll's digest.
func TestSubscribeWaitsForPollReceipt(t *testing.T) {
	cb := newCallback(t)
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true, webhook: cb.webhook()})
	url := remoteURL(t, dir)
	_, token := newGrant(t, dir, "dot")
	a := newRemote(t, url, token, "dot")
	_, token2 := newGrant(t, dir, "other")
	b := newRemote(t, url, token2, "other")
	h, h2 := a.join("chat"), b.join("chat")
	_, m := a.request("events/poll", pollArgs(h, nil), nil)
	start := pollOf(t, m)
	ok(t, b.tool("send", map[string]any{"handle": h2, "to": h, "text": "a"}))
	_, m = a.request("events/poll", pollArgs(h, start.Cursor), nil)
	got := pollOf(t, m)
	if len(got.Events) != 1 {
		t.Fatalf("%+v", got)
	}
	_, m = a.request("events/subscribe", subscription(h, "https://example.com/cb", testSecret), nil)
	if code, _ := eventError(t, m); code != events.CodeForbidden {
		t.Fatalf("a switch over an unconfirmed poll: %s", frame(m))
	}
	_, m = a.request("events/poll", pollArgs(h, got.Cursor), nil)
	pollOf(t, m)
	if _, m = a.request("events/subscribe", subscription(h, "https://example.com/cb", testSecret), nil); m["result"] == nil {
		t.Fatal(frame(m))
	}
	time.Sleep(300 * time.Millisecond)
	if _, posts := cb.snapshot(); len(posts) != 0 {
		t.Fatalf("the callback got the poll's digest: %v", posts)
	}
}

// The failure's stage, not its code, sets the status: an error a handler
// returns (an unknown tool, a poll's bad cursor) is 200 with its JSON-RPC
// error, while the same code from the frame check (an ambiguous poll) or
// the `_meta` check (no client capabilities) stays 400, and an unknown
// method stays 404.
func TestRemoteHandlerErrorIs200(t *testing.T) {
	cb := newCallback(t)
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true, webhook: cb.webhook()})
	url := remoteURL(t, dir)
	_, token := newGrant(t, dir, "dot")
	c := newRemote(t, url, token, "dot")
	h := c.join("chat")
	want := func(name string, status, code int, gotStatus int, m map[string]json.RawMessage) {
		t.Helper()
		if gotCode, _ := eventError(t, m); gotStatus != status || gotCode != code {
			t.Errorf("%s: got %d %s, want %d/%d", name, gotStatus, frame(m), status, code)
		}
	}
	status, m := c.request("tools/call", map[string]any{"name": "nope", "arguments": map[string]any{}}, nil)
	want("unknown tool", http.StatusOK, -32602, status, m)
	status, m = c.request("events/poll", pollArgs(h, 7), nil)
	want("poll with a number cursor", http.StatusOK, events.CodeInvalidParams, status, m)
	status, m = c.raw([]byte(`{"jsonrpc":"2.0","id":1,"method":"events/poll","extra":1,"params":{"name":"`+events.EventName+`"}}`), nil)
	want("poll frame with an unknown member", http.StatusBadRequest, events.CodeInvalidParams, status, m)
	meta := modernMeta("dot")
	delete(meta, metaClientCapabilities)
	status, m = c.request("tools/list", map[string]any{"_meta": meta}, nil)
	want("_meta without client capabilities", http.StatusBadRequest, -32602, status, m)
	status, m = c.request("ping", nil, nil)
	want("unknown method", http.StatusNotFound, -32601, status, m)
}
