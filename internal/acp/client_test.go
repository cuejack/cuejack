package acp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/acp/acptest"
)

// recorder is a sink that records frames and can be slowed down.
type recorder struct {
	mu     sync.Mutex
	frames []acp.Inbound
	delay  time.Duration
	perm   chan acp.PermissionRequest
}

func (r *recorder) sink(in acp.Inbound) error {
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
	r.mu.Lock()
	r.frames = append(r.frames, in)
	r.mu.Unlock()
	if in.Permission != nil && r.perm != nil {
		r.perm <- *in.Permission
	}
	return nil
}

func (r *recorder) snapshot() []acp.Inbound {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]acp.Inbound(nil), r.frames...)
}

func (r *recorder) updates(kind string) []acp.Update {
	var out []acp.Update
	for _, in := range r.snapshot() {
		if in.Update != nil && (kind == "" || in.Update.Kind == kind) {
			out = append(out, *in.Update)
		}
	}
	return out
}

// fakePair connects a client to the in-process fake agent.
func fakePair(t *testing.T, r *recorder) (*acp.Client, func()) {
	t.Helper()
	c2aR, c2aW := io.Pipe()
	a2cR, a2cW := io.Pipe()
	acptest.Serve(c2aR, a2cW, "", func(int) { c2aR.Close(); a2cW.Close() })
	c := acp.NewClient(a2cR, c2aW, r.sink)
	stop := func() { c2aW.Close(); a2cW.Close() }
	t.Cleanup(stop)
	return c, stop
}

func newSession(t *testing.T, c *acp.Client) string {
	t.Helper()
	ctx := context.Background()
	if _, err := c.Initialize(ctx, acp.Implementation{Name: "test", Version: "0"}); err != nil {
		t.Fatal(err)
	}
	s, err := c.NewSession(ctx, acp.NewSessionRequest{Cwd: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	return s.SessionID
}

func prompt(t *testing.T, c *acp.Client, id, text string) (acp.PromptResponse, error) {
	t.Helper()
	call, err := c.StartPrompt(acp.PromptRequest{SessionID: id, Prompt: []acp.ContentBlock{acp.TextBlock(text)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return call.Wait(ctx)
}

// rawAgent lets a test write exact frames and read what the client sends.
type rawAgent struct {
	toClient *io.PipeWriter
	fromCli  *bufio.Scanner
	lines    chan map[string]any
}

func newRaw(t *testing.T, sink acp.Sink) (*acp.Client, *rawAgent) {
	c2aR, c2aW := io.Pipe()
	a2cR, a2cW := io.Pipe()
	c := acp.NewClient(a2cR, c2aW, sink)
	ra := &rawAgent{toClient: a2cW, fromCli: bufio.NewScanner(c2aR), lines: make(chan map[string]any, 16)}
	go func() {
		for ra.fromCli.Scan() {
			var m map[string]any
			_ = json.Unmarshal(ra.fromCli.Bytes(), &m)
			ra.lines <- m
		}
		close(ra.lines)
	}()
	t.Cleanup(func() { a2cW.Close(); c2aW.Close() })
	return c, ra
}

func (ra *rawAgent) send(t *testing.T, frames ...string) {
	t.Helper()
	if _, err := io.WriteString(ra.toClient, strings.Join(frames, "\n")+"\n"); err != nil {
		t.Fatal(err)
	}
}

func (ra *rawAgent) next(t *testing.T, wait time.Duration) map[string]any {
	t.Helper()
	select {
	case m := <-ra.lines:
		return m
	case <-time.After(wait):
		return nil
	}
}

const (
	toolCall   = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"t1","title":"cmd","status":"pending"}}}`
	permission = `{"jsonrpc":"2.0","id":"p-1","method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"t1"},"options":[{"optionId":"a","name":"Allow","kind":"allow_once"}]}}`
	afterwards = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}}}`
)

// The sink sees frames in wire order, including requests after notifications,
// and sees a response before the waiting caller does.
func TestSinkSeesWireOrderBeforeActing(t *testing.T) {
	var order []string
	var mu sync.Mutex
	responded := make(chan struct{})
	sink := func(in acp.Inbound) error {
		time.Sleep(5 * time.Millisecond) // a journal write
		mu.Lock()
		defer mu.Unlock()
		switch {
		case in.Update != nil:
			order = append(order, "update:"+in.Update.Kind)
		case in.Permission != nil:
			order = append(order, "permission")
		case in.Frame.IsResponse():
			order = append(order, "response")
			select {
			case <-responded:
				t.Error("caller saw the response before the sink")
			default:
			}
		}
		return nil
	}
	c, ra := newRaw(t, sink)
	call, err := c.StartPrompt(acp.PromptRequest{SessionID: "s", Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ra.next(t, time.Second)
	ra.send(t, toolCall, permission, afterwards, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)
	resp, err := call.Wait(context.Background())
	close(responded)
	if err != nil || resp.StopReason != "end_turn" {
		t.Fatalf("prompt = %+v, %v", resp, err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"update:tool_call", "permission", "update:agent_message_chunk", "response"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

// A slow sink (journal fsync) slows the reader; the connection survives and
// every frame arrives.
func TestSlowSinkAppliesBackpressure(t *testing.T) {
	r := &recorder{delay: 200 * time.Microsecond}
	c, _ := fakePair(t, r)
	id := newSession(t, c)
	resp, err := prompt(t, c, id, "fake:flood=3000")
	if err != nil || resp.StopReason != "end_turn" {
		t.Fatalf("prompt = %+v, %v", resp, err)
	}
	if n := len(r.updates("agent_message_chunk")); n != 3001 {
		t.Fatalf("chunks = %d, want 3001", n)
	}
	select {
	case <-c.Done():
		t.Fatal("connection closed under backpressure")
	default:
	}
}

func TestDisconnectIsTyped(t *testing.T) {
	r := &recorder{}
	c, stop := fakePair(t, r)
	id := newSession(t, c)
	call, err := c.StartPrompt(acp.PromptRequest{SessionID: id, Prompt: []acp.ContentBlock{acp.TextBlock("fake:slow")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	_, err = call.Wait(context.Background())
	var d *acp.DisconnectError
	if !errors.Is(err, acp.ErrDisconnected) || !errors.As(err, &d) {
		t.Fatalf("err = %v, want typed disconnect", err)
	}
	if _, err := c.StartPrompt(acp.PromptRequest{SessionID: id}, nil); !errors.Is(err, acp.ErrDisconnected) {
		t.Fatalf("start after disconnect = %v", err)
	}
}

// Kinds this client does not know reach the sink with their exact bytes.
func TestUnknownKindsPassThroughVerbatim(t *testing.T) {
	r := &recorder{}
	c, _ := fakePair(t, r)
	id := newSession(t, c)
	if _, err := prompt(t, c, id, "fake:unknown"); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, u := range r.updates("") {
		kinds = append(kinds, u.Kind)
		var frame struct {
			Params struct {
				Update json.RawMessage `json:"update"`
			} `json:"params"`
		}
		for _, in := range r.snapshot() {
			if in.Update != nil && in.Update.Kind == u.Kind {
				_ = json.Unmarshal(in.Frame.Raw, &frame)
			}
		}
		if u.Kind == "future_kind" && !bytes.Equal(u.Raw, frame.Params.Update) {
			t.Fatalf("raw changed: %s vs %s", u.Raw, frame.Params.Update)
		}
	}
	got := strings.Join(kinds, ",")
	if !strings.Contains(got, "compaction_update,future_kind,agent_message_chunk") {
		t.Fatalf("kinds = %s", got)
	}
	for _, u := range r.updates("") {
		if u.Kind == "future_kind" && u.Known() {
			t.Fatal("future_kind reported as known")
		}
		if u.Kind == "agent_message_chunk" && strings.Contains(string(u.Raw), "future_block") {
			if _, ok := u.Text(); ok {
				t.Fatal("unknown content block decoded as text")
			}
		}
	}
}

// Ending a wait sends nothing; the response stays available.
func TestWaitEndingSendsNothing(t *testing.T) {
	c, ra := newRaw(t, nil)
	call, err := c.StartPrompt(acp.PromptRequest{SessionID: "s", Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ra.next(t, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := call.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait = %v", err)
	}
	if m := ra.next(t, 200*time.Millisecond); m != nil {
		t.Fatalf("client sent %v after the wait ended", m)
	}
	ra.send(t, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)
	resp, err := call.Wait(context.Background())
	if err != nil || resp.StopReason != "end_turn" {
		t.Fatalf("later wait = %+v, %v", resp, err)
	}
}

// Held permission requests carry their JSON-RPC id; a withdrawal names it.
func TestPermissionCarriesRequestID(t *testing.T) {
	r := &recorder{perm: make(chan acp.PermissionRequest, 1)}
	c, ra := newRaw(t, r.sink)
	ra.send(t, permission)
	p := <-r.perm
	if string(p.ID) != `"p-1"` || p.ToolCall.ToolCallID != "t1" {
		t.Fatalf("permission = %+v", p)
	}
	if m := ra.next(t, 100*time.Millisecond); m != nil {
		t.Fatalf("client answered on its own: %v", m)
	}
	if err := c.AnswerPermission(p.ID, acp.Selected("a")); err != nil {
		t.Fatal(err)
	}
	m := ra.next(t, time.Second)
	b, _ := json.Marshal(m)
	if string(b) != `{"id":"p-1","jsonrpc":"2.0","result":{"outcome":{"optionId":"a","outcome":"selected"}}}` {
		t.Fatalf("answer = %s", b)
	}
	ra.send(t, `{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":"p-1"}}`)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		for _, in := range r.snapshot() {
			if string(in.Withdrawn) == `"p-1"` {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("withdrawal not surfaced")
}

// Unsupported requests are answered, but only after the sink saw them.
func TestUnsupportedRequestAnsweredAfterSink(t *testing.T) {
	seen := make(chan struct{})
	sink := func(in acp.Inbound) error {
		if in.Frame.Method == "fs/read_text_file" {
			time.Sleep(50 * time.Millisecond)
			close(seen)
		}
		return nil
	}
	_, ra := newRaw(t, sink)
	ra.send(t, `{"jsonrpc":"2.0","id":9,"method":"fs/read_text_file","params":{"path":"/x"}}`)
	m := ra.next(t, time.Second)
	select {
	case <-seen:
	default:
		t.Fatal("answered before the sink returned")
	}
	if m == nil || m["error"].(map[string]any)["code"].(float64) != acp.CodeMethodNotFound {
		t.Fatalf("answer = %v", m)
	}
}

func TestOversizeFrameStopsWithTypedError(t *testing.T) {
	c, ra := newRaw(t, nil)
	go io.WriteString(ra.toClient, `{"jsonrpc":"2.0","method":"x","params":"`+strings.Repeat("a", acp.MaxFrame)+"\"}\n")
	select {
	case <-c.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("peer kept reading")
	}
	if err := c.Err(); !errors.Is(err, acp.ErrFrameTooLarge) || !errors.Is(err, acp.ErrDisconnected) {
		t.Fatalf("err = %v", err)
	}
}

// A decision names only an option's id: a request with two options under one id
// is refused as it comes in, so no client can choose one and send the other.
func TestPermissionWithARepeatedOptionIsRefused(t *testing.T) {
	r := &recorder{perm: make(chan acp.PermissionRequest, 1)}
	_, ra := newRaw(t, r.sink)
	ra.send(t, strings.Replace(permission, `"options":[`, `"options":[{"optionId":"a","name":"No","kind":"reject_once"},`, 1))
	m := ra.next(t, 5*time.Second)
	if b, _ := json.Marshal(m); !strings.Contains(string(b), "each with its own optionId") || !strings.Contains(string(b), `"p-1"`) {
		t.Fatalf("answered %s", b)
	}
	if len(r.perm) != 0 {
		t.Fatal("the request is held")
	}
}

func TestStdioServerEncodesArrays(t *testing.T) {
	b, _ := json.Marshal(acp.NewSessionRequest{Cwd: "/w", McpServers: []acp.StdioServer{{Name: "cuejack", Command: "/bin/cuejack"}}})
	if string(b) != `{"cwd":"/w","mcpServers":[{"name":"cuejack","command":"/bin/cuejack","args":[],"env":[]}]}` {
		t.Fatalf("encoded %s", b)
	}
}

// The fake agent covers permission allow/reject, cancel with a pending
// permission (answered cancelled), and load replay.
func TestFakeAgentScenarios(t *testing.T) {
	r := &recorder{perm: make(chan acp.PermissionRequest, 1)}
	c, _ := fakePair(t, r)
	id := newSession(t, c)
	for _, choice := range []string{"allow", "reject"} {
		done := make(chan acp.PromptResponse, 1)
		go func() { resp, _ := prompt(t, c, id, "fake:permit"); done <- resp }()
		p := <-r.perm
		time.Sleep(50 * time.Millisecond)
		if err := c.AnswerPermission(p.ID, acp.Selected(choice)); err != nil {
			t.Fatal(err)
		}
		if resp := <-done; resp.StopReason != "end_turn" {
			t.Fatalf("%s: %+v", choice, resp)
		}
	}
	done := make(chan acp.PromptResponse, 1)
	go func() { resp, _ := prompt(t, c, id, "fake:permit nonce-xyz"); done <- resp }()
	p := <-r.perm
	if err := c.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if err := c.AnswerPermission(p.ID, acp.Cancelled()); err != nil {
		t.Fatal(err)
	}
	if resp := <-done; resp.StopReason != "cancelled" {
		t.Fatalf("cancel: %+v", resp)
	}
	before := len(r.updates("user_message_chunk"))
	if _, err := c.LoadSession(context.Background(), acp.LoadSessionRequest{SessionID: id, Cwd: "/w"}); err != nil {
		t.Fatal(err)
	}
	var replayed strings.Builder
	for _, u := range r.updates("user_message_chunk")[before:] {
		text, _ := u.Text()
		replayed.WriteString(text)
	}
	if !strings.Contains(replayed.String(), "nonce-xyz") {
		t.Fatalf("replay = %q", replayed.String())
	}
}

// Frames are JSON without HTML escaping: raw values keep the size their
// sender measured (a journal page).
func TestFramesAreNotHTMLEscaped(t *testing.T) {
	r, _ := io.Pipe()
	defer r.Close()
	var out bytes.Buffer
	p := acp.NewPeer(r, &out, nil)
	if err := p.Notify("m", map[string]any{"text": "<&>", "raw": json.RawMessage(`{"x":"<"}`)}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, `"raw":{"x":"<"}`) || !strings.Contains(got, `"text":"<&>"`) {
		t.Fatalf("frame = %q", got)
	}
}

// A set_config_option's answer hook runs on the reader after the sink saw
// the answer and before the sink sees the next frame, also when both come
// in one write.
func TestAnswerHookRunsBeforeTheNextFrame(t *testing.T) {
	r, w := io.Pipe()
	reqr, reqw := io.Pipe()
	defer r.Close()
	defer reqr.Close()
	var mu sync.Mutex
	var order []string
	note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
	c := acp.NewClient(r, reqw, func(in acp.Inbound) error {
		switch {
		case in.Frame.IsResponse():
			note("answer")
		case in.Update != nil:
			note("update")
		}
		return nil
	})
	go func() {
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		if json.NewDecoder(reqr).Decode(&req) != nil {
			return
		}
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"configOptions": []any{}}})
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s",
			"update": map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{}}}})
		_, _ = w.Write(b.Bytes())
	}()
	if _, err := c.SetConfigOption(context.Background(), acp.SetConfigOptionRequest{SessionID: "s", ConfigID: "fast", Value: "on"}, func(json.RawMessage) { note("hook") }); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := strings.Join(order, " ")
		mu.Unlock()
		if got == "answer hook update" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("order %q", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
