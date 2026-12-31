package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
)

// fakeHost answers _cuejack/report on a unix socket.
type fakeHost struct {
	mu       sync.Mutex
	received []host.ReportParams
	answer   func(host.ReportParams) (any, *acp.RPCError)
	ln       net.Listener
}

func (f *fakeHost) listen(t *testing.T, socket string) {
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	f.ln = ln
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var peer *acp.Peer
			ready := make(chan struct{})
			peer = acp.NewPeer(conn, conn, func(fr acp.Frame) error {
				if fr.IsRequest() {
					<-ready
					var p host.ReportParams
					_ = json.Unmarshal(fr.Params, &p)
					f.mu.Lock()
					f.received = append(f.received, p)
					f.mu.Unlock()
					res, e := f.answer(p)
					if e != nil {
						_ = peer.RespondError(fr.ID, e)
					} else {
						_ = peer.Respond(fr.ID, res)
					}
				}
				return nil
			})
			close(ready)
		}
	}()
}

func (f *fakeHost) reports() []host.ReportParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]host.ReportParams(nil), f.received...)
}

func socketPath(t *testing.T) string {
	dir, err := os.MkdirTemp("/tmp", "cj-mcp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "host.sock")
}

// bridge starts ServeExecutor over pipes and returns an MCP client peer.
func bridge(t *testing.T, socket string) *acp.Peer {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	env := map[string]string{harness.EnvHostSocket: socket, harness.EnvIncarnation: "inc_test"}
	go func() {
		_ = ServeExecutor(context.Background(), inR, outW, func(k string) string { return env[k] })
		outW.Close()
	}()
	t.Cleanup(func() { inW.Close() })
	return acp.NewPeer(outR, inW, nil)
}

func call(t *testing.T, p *acp.Peer, method string, params any) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out map[string]any
	if err := p.Call(ctx, method, params, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func toolCall(t *testing.T, p *acp.Peer, args map[string]any) (string, bool) {
	t.Helper()
	out := call(t, p, "tools/call", map[string]any{"name": "task_done", "arguments": args})
	text := out["content"].([]any)[0].(map[string]any)["text"].(string)
	isErr, _ := out["isError"].(bool)
	return text, isErr
}

var report = map[string]any{"attemptId": "att-1", "outcome": "succeeded", "summary": "done", "commits": []string{"abc"}}

func TestTaskDoneReportsToHost(t *testing.T) {
	t.Parallel()
	socket := socketPath(t)
	f := &fakeHost{answer: func(host.ReportParams) (any, *acp.RPCError) { return host.ReportResult{Seq: 7}, nil }}
	f.listen(t, socket)
	p := bridge(t, socket)
	if v := call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})["protocolVersion"]; v != "2025-06-18" {
		t.Fatalf("negotiated %v", v)
	}
	if v := call(t, p, "initialize", map[string]any{"protocolVersion": "1999-01-01"})["protocolVersion"]; v != Versions[0] {
		t.Fatalf("unknown version answered with %v", v)
	}
	tools := call(t, p, "tools/list", nil)["tools"].([]any)
	schema := tools[0].(map[string]any)["inputSchema"].(map[string]any)
	if tools[0].(map[string]any)["name"] != "task_done" || !strings.Contains(strings.Join(toStrings(schema["required"]), ","), "attemptId") {
		t.Fatalf("tools = %v", tools)
	}
	// The typed fields are asked for only by the brief: a task that is not
	// code review is not told to give review fields.
	if d := tools[0].(map[string]any)["description"].(string); !strings.Contains(d, "Keep your turn until then, except to wait for an answer to ask: a turn that ends without task_done shows your originator that the task stopped.") ||
		strings.Contains(d, "foreground") || strings.Contains(d, "background job") ||
		strings.Contains(d, "keep watch") ||
		!strings.Contains(d, "Give the typed fields (head, run, notRun, verdict, findings) only when the brief asks for them.") ||
		strings.Contains(d, "a reviewer also gives") {
		t.Fatalf("task_done description = %q", d)
	}
	if h := schema["properties"].(map[string]any)["head"].(map[string]any)["description"].(string); !strings.HasPrefix(h, "Git work only:") {
		t.Fatalf("head = %q", h)
	}
	// A review without a merge decision leaves the verdict out.
	if v := schema["properties"].(map[string]any)["verdict"].(map[string]any)["description"].(string); !strings.HasSuffix(v,
		"Leave it out when the task asks for no merge decision.") {
		t.Fatalf("verdict = %q", v)
	}
	text, isErr := toolCall(t, p, report)
	if isErr || !strings.Contains(text, "Report recorded for attempt att-1") {
		t.Fatalf("result = %q %v", text, isErr)
	}
	got := f.reports()
	if len(got) != 1 || got[0].Incarnation != "inc_test" || got[0].Report.AttemptID != "att-1" || got[0].Report.Commits[0] != "abc" {
		t.Fatalf("host received %+v", got)
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// A missing attempt id never reaches the host; a host rejection and a
// duplicate are tool results the model sees.
func TestTaskDoneValidationAndHostAnswers(t *testing.T) {
	t.Parallel()
	socket := socketPath(t)
	answer := &acp.RPCError{Code: host.CodeRejected, Message: "attempt \"att-9\" was not prompted in this session"}
	f := &fakeHost{answer: func(p host.ReportParams) (any, *acp.RPCError) {
		if p.Report.AttemptID == "att-1" {
			return host.ReportResult{Seq: 3, Duplicate: true}, nil
		}
		return nil, answer
	}}
	f.listen(t, socket)
	p := bridge(t, socket)
	if text, isErr := toolCall(t, p, map[string]any{"outcome": "succeeded", "summary": "x"}); !isErr || !strings.Contains(text, "attemptId is required") {
		t.Fatalf("missing id: %q", text)
	}
	if len(f.reports()) != 0 {
		t.Fatal("a report without attemptId reached the host")
	}
	if text, isErr := toolCall(t, p, map[string]any{"attemptId": "att-9", "outcome": "succeeded", "summary": "x"}); !isErr || !strings.Contains(text, "rejected") {
		t.Fatalf("rejection: %q", text)
	}
	if text, isErr := toolCall(t, p, report); isErr || !strings.Contains(text, "already recorded") {
		t.Fatalf("duplicate: %q", text)
	}
}

// A report the host did not record because messages wait for the task
// returns the host's text as it is: the messages, then the next action.
func TestTaskDoneShowsWaitingMessages(t *testing.T) {
	t.Parallel()
	socket := socketPath(t)
	shown := "Not recorded: a message waits for this task. Read it, handle it, then call task_done again.\n\nMessage from the originator:\n~~~\nalso this\n~~~"
	f := &fakeHost{answer: func(host.ReportParams) (any, *acp.RPCError) {
		return nil, &acp.RPCError{Code: host.CodeFollowUp, Message: shown}
	}}
	f.listen(t, socket)
	p := bridge(t, socket)
	if text, isErr := toolCall(t, p, report); !isErr || text != shown {
		t.Fatalf("result %q %v", text, isErr)
	}
	if len(f.reports()) != 1 {
		t.Fatalf("the bridge retried an answered report: %+v", f.reports())
	}
}

// While the host is unreachable the bridge retries with the same identity.
func TestTaskDoneRetriesUntilHostReachable(t *testing.T) {
	t.Parallel()
	socket := socketPath(t)
	f := &fakeHost{answer: func(host.ReportParams) (any, *acp.RPCError) { return host.ReportResult{Seq: 1}, nil }}
	p := bridge(t, socket)
	go func() {
		time.Sleep(500 * time.Millisecond)
		f.listen(t, socket)
	}()
	text, isErr := toolCall(t, p, report)
	if isErr || len(f.reports()) != 1 || f.reports()[0].Report.AttemptID != "att-1" {
		t.Fatalf("result %q %v, received %+v", text, isErr, f.reports())
	}
}

func TestExecutorNeedsHostIdentity(t *testing.T) {
	t.Parallel()
	err := ServeExecutor(context.Background(), strings.NewReader(""), io.Discard, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), harness.EnvHostSocket) {
		t.Fatalf("err = %v", err)
	}
}

// A host that accepts the connection and never reads cannot hold a report:
// connect, the write of a 64 KiB summary and the wait for the answer share
// one deadline, and the bridge gives up within its window.
func TestTaskDoneWriteIsBounded(t *testing.T) {
	socket := socketPath(t)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var held []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c) // accepted, never read
			mu.Unlock()
		}
	}()
	defer func() {
		mu.Lock()
		for _, c := range held {
			c.Close()
		}
		mu.Unlock()
	}()
	savedCall, savedWindow := callTimeout, DeliveryWindow
	callTimeout, DeliveryWindow = 200*time.Millisecond, 600*time.Millisecond
	defer func() { callTimeout, DeliveryWindow = savedCall, savedWindow }()
	start := time.Now()
	var res host.ReportResult
	err = deliver(context.Background(), socket, host.MethodReport, host.ReportParams{Incarnation: "inc",
		Report: host.Report{AttemptID: "att-1", Outcome: "succeeded", Summary: strings.Repeat("x", 64<<10)}}, &res, "report")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("deliver to a host that never reads: %v after %v", err, time.Since(start))
	}
}

// The bridge offers task_done, ask, send and read-only task: every control
// originator tool stays out of an executor's reach.
func TestBridgeSendStoresForDelivery(t *testing.T) {
	t.Parallel()
	socket := socketPath(t)
	var raw []string
	var mu sync.Mutex
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var peer *acp.Peer
			ready := make(chan struct{})
			peer = acp.NewPeer(conn, conn, func(fr acp.Frame) error {
				if fr.IsRequest() {
					<-ready
					var p host.SendParams
					_ = json.Unmarshal(fr.Params, &p)
					mu.Lock()
					raw = append(raw, fr.Method+" "+p.SendID+" "+p.To+" "+p.Text)
					mu.Unlock()
					switch {
					case fr.Method == host.MethodAsk && p.Text == "old host?":
						_ = peer.RespondError(fr.ID, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "unknown method"})
					case p.To == "refuse-me":
						_ = peer.RespondError(fr.ID, &acp.RPCError{Code: host.CodeRejected, Message: "no turn is running in this session"})
					default:
						_ = peer.Respond(fr.ID, host.SendResult{Seq: 9, AttemptID: "att-1"})
					}
				}
				return nil
			})
			close(ready)
		}
	}()
	p := bridge(t, socket)
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	var names []string
	for _, x := range call(t, p, "tools/list", nil)["tools"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "task_done,ask,send,task" {
		t.Fatalf("bridge tools = %v", names)
	}
	// Send is delivered now; waiting for the originator ends the
	// turn, never a background sleep or loop.
	descriptions := map[string]string{}
	for _, x := range call(t, p, "tools/list", nil)["tools"].([]any) {
		descriptions[x.(map[string]any)["name"].(string)] = x.(map[string]any)["description"].(string)
	}
	if d := descriptions["send"]; !strings.Contains(d, "Your originator gets it now") || strings.Contains(d, "later") ||
		!strings.Contains(d, "else queued: it gets the message before its task_done is recorded or in its next turn, unless its task ends first.") ||
		!strings.Contains(d, "If Cuejack refuses the send, a message to your task tells you why; your originator is told instead when your task cannot receive it. "+
			"If the recipient task ends before taking a queued message, your originator gets a notice.") ||
		!strings.Contains(d, "Do not send progress or status") || !strings.Contains(d, "use ask, not send") {
		t.Fatalf("send description = %q", d)
	}
	if d := descriptions["ask"]; !strings.Contains(d, "end your turn") || !strings.Contains(d, "Do not wait with a background sleep or loop: Cuejack then shows the task as waiting for its own work.") {
		t.Fatalf("ask description = %q", d)
	}
	if d := descriptions["task_done"]; !strings.Contains(d, "except to wait for an answer to ask") {
		t.Fatalf("task_done description = %q", d)
	}
	tool := func(name string, args map[string]any) (string, bool) {
		out := call(t, p, "tools/call", map[string]any{"name": name, "arguments": args})
		isErr, _ := out["isError"].(bool)
		return out["content"].([]any)[0].(map[string]any)["text"].(string), isErr
	}
	use := func(args map[string]any) (string, bool) { return tool("send", args) }
	if text, isErr := use(map[string]any{"to": "sib-1", "text": "hi"}); isErr || text != "Stored for delivery to sib-1. If Cuejack refuses the send, a message to your task tells you why. "+
		"If the recipient task ends before taking a queued message, your originator gets a notice." {
		t.Fatal(text)
	}
	if text, isErr := tool("ask", map[string]any{"text": "A or B?"}); isErr ||
		text != "Asked. Cuejack delivers it to your originator at once; the answer comes as input to your task. If Cuejack refuses the ask, a message to your task tells you why." {
		t.Fatal(text)
	}
	// A host that does not know the ask method refuses it; it is
	// never stored as a plain send.
	if text, isErr := tool("ask", map[string]any{"text": "old host?"}); !isErr || text != "message refused: unknown method" {
		t.Fatal(text)
	}
	if _, isErr := tool("ask", map[string]any{}); !isErr {
		t.Fatal("text is required")
	}
	// An unknown argument is refused with the right name, never dropped.
	for name, args := range map[string]map[string]any{
		"send":      {"to": "sib-1", "text": "hi", "taskId": "t"},
		"task_done": {"attemptId": "a", "outcome": "succeeded", "summary": "s", "taskId": "t"},
	} {
		if text, isErr := tool(name, args); !isErr || !strings.Contains(text, `unknown argument "taskId"`) {
			t.Fatal(name, text)
		}
	}
	if text, isErr := use(map[string]any{"to": "refuse-me", "text": "hi"}); !isErr || !strings.Contains(text, "message refused: no turn is running") {
		t.Fatal(text)
	}
	if _, isErr := use(map[string]any{"to": "sib-1"}); !isErr {
		t.Fatal("text is required")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(raw) != 4 || !strings.HasPrefix(raw[0], host.MethodSend+" snd_") || !strings.HasSuffix(raw[0], " sib-1 hi") ||
		!strings.HasPrefix(raw[1], host.MethodAsk+" snd_") || !strings.HasSuffix(raw[1], "  A or B?") {
		t.Fatalf("host received %q", raw)
	}
}

// A send whose reply never comes may have been journaled: the tool says the
// result is unknown and that a retry of the same send is stored once, never
// that the message was not stored.
func TestBridgeSendLostReplyIsUnknown(t *testing.T) {
	socket := socketPath(t)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, conn) }() // reads, never answers
		}
	}()
	savedCall, savedWindow := callTimeout, DeliveryWindow
	callTimeout, DeliveryWindow = 200*time.Millisecond, 600*time.Millisecond
	defer func() { callTimeout, DeliveryWindow = savedCall, savedWindow }()
	p := bridge(t, socket)
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	out := call(t, p, "tools/call", map[string]any{"name": "send", "arguments": map[string]any{"to": "sib-1", "text": "hi"}})
	text := out["content"].([]any)[0].(map[string]any)["text"].(string)
	if out["isError"] != true || !strings.Contains(text, "The result is unknown") || !strings.Contains(text, "may have been stored") ||
		!strings.Contains(text, "within 10 minutes is stored once") || strings.Contains(text, "not stored") {
		t.Fatal(text)
	}
}
