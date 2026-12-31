package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

// streamNote is one stream notification's params.
type streamNote struct {
	Method    string
	Cursor    string `json:"cursor"`
	Truncated bool   `json:"truncated"`
	Heartbeat int64  `json:"heartbeatMs"`
	EventID   string `json:"eventId"`
	Data      struct {
		Handle string `json:"handle"`
		Text   string `json:"text"`
	} `json:"data"`
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Meta map[string]json.RawMessage `json:"_meta"`
}

// streamed reads a relay's frames: answers by id, notifications in order.
type streamed struct {
	t     *testing.T
	c     *relayClient
	notes []streamNote
	other map[string]map[string]json.RawMessage
}

func newStreamed(t *testing.T, c *relayClient) *streamed {
	return &streamed{t: t, c: c, other: map[string]map[string]json.RawMessage{}}
}

func (s *streamed) read() {
	s.t.Helper()
	m := s.c.next()
	if id, ok := m["id"]; ok {
		s.other[string(id)] = m
		return
	}
	var n streamNote
	_ = json.Unmarshal(m["method"], &n.Method)
	if err := json.Unmarshal(m["params"], &n); err != nil {
		s.t.Fatalf("a notification: %s", frame(m))
	}
	s.notes = append(s.notes, n)
}

// answer is the answer to request id (raw JSON).
func (s *streamed) answer(id string) map[string]json.RawMessage {
	s.t.Helper()
	for {
		if m, ok := s.other[id]; ok {
			delete(s.other, id)
			return m
		}
		s.read()
	}
}

// note is the next notification, which must be method.
func (s *streamed) note(method string) streamNote {
	s.t.Helper()
	for len(s.notes) == 0 {
		s.read()
	}
	n := s.notes[0]
	s.notes = s.notes[1:]
	if n.Method != method {
		s.t.Fatalf("got %s %+v, want %s", n.Method, n, method)
	}
	return n
}

func (s *streamed) request(id, method string, params any) map[string]json.RawMessage {
	s.t.Helper()
	p, _ := json.Marshal(params)
	s.c.send(`{"jsonrpc":"2.0","id":` + id + `,"method":"` + method + `","params":` + string(p) + `}`)
	return s.answer(id)
}

func (s *streamed) tool(id, name string, args any) toolResult {
	s.t.Helper()
	return toolOf(s.t, s.request(id, "tools/call", map[string]any{"name": name, "arguments": args, "_meta": modernMeta("probe")}))
}

// open sends events/stream with id and params, and reads its active.
func (s *streamed) open(id string, params map[string]any) streamNote {
	s.t.Helper()
	p, _ := json.Marshal(params)
	s.c.send(`{"jsonrpc":"2.0","id":` + id + `,"method":"events/stream","params":` + string(p) + `}`)
	// The stream's active; other notifications (a replaced stream's end)
	// stay in order.
	for {
		for i, n := range s.notes {
			if n.Method == events.NotifyActive && string(n.Meta[events.MetaSubscriptionID]) == id {
				s.notes = append(s.notes[:i:i], s.notes[i+1:]...)
				return n
			}
		}
		if m, ok := s.other[id]; ok {
			s.t.Fatalf("events/stream answered: %s", frame(m))
		}
		s.read()
	}
}

// Push over stdio: active comes first with the request id as the
// subscription id and the granted heartbeat; a message comes as an event
// with its cursor; a poll is refused while the stream is open; a cancel
// ends it without an answer; a written event is no receipt, so a poll from
// active's cursor sends it again, and the event's cursor delivers it; a
// new stream from active's cursor sends it again under the same id; a
// foreign cursor is a gap; a newer stream replaces an open one, which is
// terminated; the handle's end terminates a stream (Forbidden) and the
// stream's final answer follows.
func TestLocalEventsStream(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	ra := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	b := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	ha, hb := joinedOver(t, ra, "1"), joinedOver(t, b, "1")
	a := newStreamed(t, ra)
	send := func(id, text string) {
		t.Helper()
		if r := b.tool(id, "send", map[string]any{"handle": hb, "to": ha, "text": text}, modernMeta("probe")); r.IsError {
			t.Fatal(r)
		}
	}

	active := a.open(`"s1"`, pollArgs(ha, nil))
	if active.Truncated || active.Heartbeat != events.DefaultHeartbeat.Milliseconds() || active.Cursor == "" {
		t.Fatalf("active: %+v", active)
	}
	send("2", "hello")
	ev := a.note(events.NotifyEvent)
	if string(ev.Meta[events.MetaSubscriptionID]) != `"s1"` || ev.EventID == "" || ev.Data.Handle != ha || !strings.Contains(ev.Data.Text, "hello") || ev.Cursor == "" {
		t.Fatalf("event: %+v", ev)
	}
	if code, _ := eventError(t, a.request("3", "events/poll", pollArgs(ha, active.Cursor))); code != events.CodeForbidden {
		t.Fatal("a poll beside an open stream was served")
	}
	a.c.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"s1"}}`)
	// The cancelled stream gets no answer; the poll after it is served
	// once the stream ended.
	var again pollResult
	for i := 0; ; i++ {
		m := a.request(fmt.Sprint(10+i), "events/poll", pollArgs(ha, active.Cursor))
		if m["error"] == nil {
			again = pollOf(t, m)
			break
		}
		if i > 50 {
			t.Fatalf("the stream did not end: %s", frame(m))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, ok := a.other[`"s1"`]; ok {
		t.Fatal("a cancelled stream was answered")
	}
	if len(again.Events) != 1 || again.Events[0].EventID != ev.EventID {
		t.Fatalf("a written event was taken as received: %+v", again)
	}
	resumed := a.open(`"s2"`, pollArgs(ha, active.Cursor))
	if resumed.Truncated || resumed.Cursor != active.Cursor {
		t.Fatalf("resume: %+v", resumed)
	}
	if r := a.note(events.NotifyEvent); r.EventID != ev.EventID || r.Cursor != ev.Cursor {
		t.Fatalf("resume sends the open event again: %+v", r)
	}
	// A newer stream from the event's cursor replaces this one; its cursor
	// is the receipt of the event.
	newer := a.open(`"s3"`, pollArgs(ha, ev.Cursor))
	if newer.Truncated {
		t.Fatalf("newer: %+v", newer)
	}
	if n := a.note(events.NotifyTerminated); string(n.Meta[events.MetaSubscriptionID]) != `"s2"` || n.Error.Code != events.CodeForbidden {
		t.Fatalf("the replaced stream: %+v", n)
	}
	if m := a.answer(`"s2"`); m["result"] == nil {
		t.Fatalf("the replaced stream's answer: %s", frame(m))
	}
	if n := a.tool("20", "notices", map[string]any{"handle": ha}); len(n.Structured["notices"].([]any)) != 0 {
		t.Fatalf("the event's cursor did not deliver it: %+v", n)
	}
	// A cursor of another caller is a gap: a new active says truncated.
	gap := a.open(`"s4"`, pollArgs(ha, "x.y.1"))
	if !gap.Truncated {
		t.Fatalf("gap: %+v", gap)
	}
	if n := a.note(events.NotifyTerminated); string(n.Meta[events.MetaSubscriptionID]) != `"s3"` {
		t.Fatalf("the replaced stream: %+v", n)
	}
	a.answer(`"s3"`)
	if r := a.tool("21", "leave", map[string]any{"handle": ha}); r.IsError {
		t.Fatal(r)
	}
	if n := a.note(events.NotifyTerminated); string(n.Meta[events.MetaSubscriptionID]) != `"s4"` || n.Error.Code != events.CodeForbidden {
		t.Fatalf("a stream of a handle that left: %+v", n)
	}
	var done struct {
		ResultType string                     `json:"resultType"`
		Meta       map[string]json.RawMessage `json:"_meta"`
	}
	if m := a.answer(`"s4"`); json.Unmarshal(m["result"], &done) != nil || done.ResultType != "complete" || string(done.Meta[events.MetaSubscriptionID]) != `"s4"` {
		t.Fatalf("the ended stream's answer: %s", frame(m))
	}
}

// A stream is refused before it opens: an unknown event, a bad heartbeat,
// a member it does not know; the answer is the error and no active comes.
func TestStreamRefusals(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	ra := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	ha := joinedOver(t, ra, "1")
	a := newStreamed(t, ra)
	for i, c := range []struct {
		edit func(map[string]any)
		code int
	}{
		{func(p map[string]any) { p["name"] = "x.y" }, events.CodeNotFound},
		{func(p map[string]any) { p["heartbeatMs"] = -1 }, events.CodeInvalidParams},
		{func(p map[string]any) { p["maxEvents"] = 1 }, events.CodeInvalidParams},
		{func(p map[string]any) { p["arguments"] = map[string]any{"handle": "nobody"} }, events.CodeForbidden},
	} {
		p := pollArgs(ha, nil)
		c.edit(p)
		if code, _ := eventError(t, a.request(fmt.Sprint(i+2), "events/stream", p)); code != c.code {
			t.Errorf("%d: code %d, want %d", i, code, c.code)
		}
	}
	if len(a.notes) != 0 {
		t.Fatalf("a refused stream sent %+v", a.notes)
	}
}

// The service's stream: a heartbeat with the position checked when
// nothing happens; one stream per originator (a newer one replaces it, a
// poll is refused beside it); at most MaxStreams open, MaxGroupStreams per
// group (a Limit refusal).
func TestStreamService(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	svc := service.New(s, host.Config{}, relayPlugins())
	ok := func(context.Context) error { return nil }
	type run struct {
		items chan service.StreamItem
		done  chan error
		stop  context.CancelFunc
	}
	open := func(originator, group string, heartbeat time.Duration) run {
		t.Helper()
		ctx, stop := context.WithCancel(ctx)
		r := run{items: make(chan service.StreamItem, 64), done: make(chan error, 1), stop: stop}
		// A send is bounded, as a stream's notification is: here by the
		// stream's context.
		send := func(_ context.Context, i service.StreamItem) error {
			select {
			case r.items <- i:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		go func() {
			r.done <- svc.StreamEvents(ctx, service.Agent, service.EventsStreamRequest{Originator: originator, FromNow: true,
				Heartbeat: heartbeat, Group: group, Check: ok}, send)
		}()
		return r
	}
	first := func(r run) service.StreamItem {
		t.Helper()
		select {
		case i := <-r.items:
			return i
		case err := <-r.done:
			t.Fatalf("the stream ended: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("no stream item")
		}
		return service.StreamItem{}
	}
	one := open("plain", "", 50*time.Millisecond)
	active := first(one)
	if active.Kind != service.StreamActive {
		t.Fatalf("first: %+v", active)
	}
	if beat := first(one); beat.Kind != service.StreamHeartbeat || beat.Cursor != active.Cursor {
		t.Fatalf("heartbeat: %+v", beat)
	}
	if _, err := svc.PollEvents(ctx, service.Agent, service.EventsPollRequest{Originator: "plain", Max: 4, FromNow: true}); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("a poll beside a stream: %v", err)
	}
	two := open("plain", "", time.Hour)
	first(two)
	if err := <-one.done; service.CodeOf(err) != service.PermissionDenied || !strings.Contains(err.Error(), "replaced") {
		t.Fatalf("the replaced stream: %v", err)
	}
	two.stop()
	if err := <-two.done; err == nil {
		t.Fatal("a cancelled stream ended without its context's error")
	}
	if _, err := svc.PollEvents(ctx, service.Agent, service.EventsPollRequest{Originator: "plain", Max: 4, FromNow: true}); err != nil {
		t.Fatalf("a poll after the stream: %v", err)
	}
	var runs []run
	for i := 0; i < service.MaxStreams; i++ {
		group := ""
		if i < service.MaxGroupStreams {
			group = "g"
		}
		r := open(fmt.Sprint("o", i), group, time.Hour)
		first(r)
		runs = append(runs, r)
	}
	limit := func(originator, group string) {
		t.Helper()
		err := svc.StreamEvents(ctx, service.Agent, service.EventsStreamRequest{Originator: originator, FromNow: true, Heartbeat: time.Second,
			Group: group, Check: ok}, func(context.Context, service.StreamItem) error { t.Fatal("an item"); return nil })
		var e *service.Error
		if !asServiceError(err, &e) || e.Limit != "streams" {
			t.Fatalf("%s/%s past the bound: %v", originator, group, err)
		}
	}
	limit("extra", "")
	runs[service.MaxGroupStreams].stop()
	<-runs[service.MaxGroupStreams].done
	limit("extra", "g")
	for _, r := range runs {
		r.stop()
	}
}

func asServiceError(err error, e **service.Error) bool {
	x, ok := err.(*service.Error)
	*e = x
	return ok
}

// sseReader reads an events stream's Server-Sent Events.
type sseReader struct {
	t *testing.T
	r *bufio.Reader
}

func (s sseReader) next() map[string]json.RawMessage {
	s.t.Helper()
	var data []byte
	for {
		line, err := s.r.ReadBytes('\n')
		if err != nil {
			s.t.Fatalf("the stream ended: %v", err)
		}
		line = bytes.TrimRight(line, "\r\n")
		switch {
		case len(line) == 0 && data != nil:
			var m map[string]json.RawMessage
			if err := json.Unmarshal(data, &m); err != nil {
				s.t.Fatalf("an SSE message: %s", data)
			}
			return m
		case bytes.HasPrefix(line, []byte("data: ")):
			data = append(data, line[len("data: "):]...)
		}
	}
}

// Push on the remote endpoint: events/stream answers with an SSE stream
// that starts with active and carries the events; a poll and a webhook
// subscription are refused beside it; the client's abort ends it.
func TestRemoteEventsStream(t *testing.T) {
	cb := newCallback(t)
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true, webhook: cb.webhook()})
	url := remoteURL(t, dir)
	_, token := newGrant(t, dir, "dot")
	a := newRemote(t, url, token, "dot")
	_, token2 := newGrant(t, dir, "other")
	b := newRemote(t, url, token2, "other")
	h, h2 := a.join("chat"), b.join("chat")

	ctx, abort := context.WithCancel(context.Background())
	defer abort()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "events/stream", "params": pollArgs(h, nil)})
	req, _ := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Method", "events/stream")
	req.Header.Set("Mcp-Name", events.EventName)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("events/stream: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	sse := sseReader{t: t, r: bufio.NewReader(res.Body)}
	var active streamNote
	m := sse.next()
	if string(m["method"]) != `"`+events.NotifyActive+`"` || json.Unmarshal(m["params"], &active) != nil ||
		string(active.Meta[events.MetaSubscriptionID]) != "7" || active.Heartbeat != events.DefaultHeartbeat.Milliseconds() {
		t.Fatalf("active: %s", frame(m))
	}
	// Beside the open stream, before any event: no poll, no webhook.
	if _, m := a.request("events/poll", pollArgs(h, nil), nil); func() int { c, _ := eventError(t, m); return c }() != events.CodeForbidden {
		t.Fatalf("a poll beside an idle stream: %s", frame(m))
	}
	if _, m := a.request("events/subscribe", subscription(h, "https://example.com/cb", testSecret), nil); func() int { c, _ := eventError(t, m); return c }() != events.CodeForbidden {
		t.Fatalf("a webhook beside an idle stream: %s", frame(m))
	}
	ok(t, b.tool("send", map[string]any{"handle": h2, "to": h, "text": "over sse"}))
	var ev streamNote
	if m := sse.next(); string(m["method"]) != `"`+events.NotifyEvent+`"` || json.Unmarshal(m["params"], &ev) != nil || !strings.Contains(ev.Data.Text, "over sse") {
		t.Fatalf("event: %s", frame(m))
	}
	if _, m := a.request("events/poll", pollArgs(h, nil), nil); m["error"] == nil {
		t.Fatalf("a poll beside the stream: %s", frame(m))
	}
	if _, m := a.request("events/subscribe", subscription(h, "https://example.com/cb", testSecret), nil); m["error"] == nil {
		t.Fatalf("a webhook beside the stream: %s", frame(m))
	}
	abort()
	for i := 0; ; i++ {
		_, m := a.request("events/poll", pollArgs(h, active.Cursor), nil)
		if m["error"] == nil {
			if p := pollOf(t, m); len(p.Events) != 1 || p.Events[0].EventID != ev.EventID {
				t.Fatalf("a written event was taken as received: %+v", p)
			}
			break
		}
		if i > 100 {
			t.Fatalf("the aborted stream did not end: %s", frame(m))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A relay whose client's input ends while a stream is open cancels the
// stream, as the client's own cancellation would, and ends: a stream's
// final result is owed to no one. The handle can then poll.
func TestRelayEndsWithAnOpenStream(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	ra := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	ha := joinedOver(t, ra, "1")
	a := newStreamed(t, ra)
	a.open(`"s1"`, pollArgs(ha, nil))
	ra.in.Close()
	select {
	case err := <-ra.done:
		if err != nil {
			t.Fatalf("the relay: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the relay waited for the stream's answer at the end of its input")
	}
}
