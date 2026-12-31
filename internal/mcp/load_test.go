package mcp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// codexRows reads the owner's status until ok holds for its Codex session
// rows, by handle.
func codexRows(t *testing.T, owner *local.Client, ok func(map[string]service.StatusAgent) bool) map[string]service.StatusAgent {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := owner.Status(context.Background(), service.StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		rows := map[string]service.StatusAgent{}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					if a.Harness == "codex" {
						rows[a.Handle] = a
					}
				}
			}
		}
		if ok(rows) {
			return rows
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never held: %+v", rows)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// A Codex child's relay is its thread's load.
func TestTheCodexRelayIsTheThreadsLoad(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	ctx := context.Background()
	cwd := t.TempDir()
	start, _ := harness.ProcessStart(ctx, os.Getpid())
	c := startRelay(t, dir, local.RelayDescriptor{Client: "codex", Home: "/codex/home",
		Process: &harness.LoadProcess{Pid: os.Getpid(), Start: start, Host: os.Getppid(), Cwd: cwd}}, 0)
	c.initialize("codex-mcp-client", false)
	rows := codexRows(t, owner, func(rows map[string]service.StatusAgent) bool { return len(rows) == 1 })
	for h, a := range rows {
		if !strings.HasPrefix(h, "codex-load-") || a.Name != "Codex session" || a.Cwd != cwd || a.Status != task.StatusUnverifiable ||
			!strings.Contains(a.Why, "it cannot receive messages yet. Say one word in it") || strings.Contains(a.Why, service.MayStillRun) {
			t.Fatalf("unbound row = %+v", a)
		}
	}
	meta := map[string]any{"threadId": "thr-1"}
	hook := func(id string, args map[string]any) {
		t.Helper()
		if r := c.tool(id, HookToolName, args, meta); r.IsError || r.Text != "" {
			t.Fatalf("%v = %+v", args, r)
		}
	}
	hook("1", map[string]any{"event": "SessionStart", "session_id": "thr-1", "cwd": cwd, "transcript_path": "/r.jsonl", "source": "startup"})
	state := func(status string) service.StatusAgent {
		t.Helper()
		var row service.StatusAgent
		codexRows(t, owner, func(rows map[string]service.StatusAgent) bool {
			for h, a := range rows {
				if !strings.HasPrefix(h, "codex-cli-") || len(rows) != 1 {
					return false
				}
				row = a
			}
			return row.Status == status
		})
		return row
	}
	if row := state(task.StatusIdle); row.Cwd != cwd {
		t.Fatalf("bound row = %+v", row)
	}
	hook("2", map[string]any{"event": "UserPromptSubmit", "turn_id": "u1"})
	state(task.StatusWorking)
	hook("3", map[string]any{"event": "PermissionRequest", "turn_id": "u1", "session_id": "thr-1", "tool_name": "x"})
	if row := state(task.StatusWaitingOnUser); row.Why != "It may wait for an approval." {
		t.Fatalf("%+v", row)
	}
	hook("4", map[string]any{"event": "Stop", "turn_id": "u1"})
	state(task.StatusIdle)

	// The child ends: its relay closes the connection, and the thread is
	// stopped until it registers again (kept for 24 hours).
	c.in.Close()
	state(task.StatusStopped)
	gone, err := owner.Agents(ctx, service.AgentsRequest{Scope: service.ScopeMachine, Gone: true})
	if err != nil || len(gone.Agents) != 1 || gone.Agents[0].Status != task.StatusStopped {
		t.Fatalf("%+v %v", gone, err)
	}
}

// A resumed Codex session's child is a load like a new one's: nothing
// tells them apart before the bind, so its row is "Codex session", never
// "new". Its SessionStart (source resume) binds it.
func TestAResumedCodexLoadIsACodexSession(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	cwd := t.TempDir()
	start, _ := harness.ProcessStart(context.Background(), os.Getpid())
	c := startRelay(t, dir, local.RelayDescriptor{Client: "codex", Home: "/codex/home",
		Process: &harness.LoadProcess{Pid: os.Getpid(), Start: start, Host: os.Getppid(), Cwd: cwd}}, 0)
	c.initialize("codex-mcp-client", false)
	for h, a := range codexRows(t, owner, func(rows map[string]service.StatusAgent) bool { return len(rows) == 1 }) {
		if !strings.HasPrefix(h, "codex-load-") || a.Name != "Codex session" || !a.Unbound {
			t.Fatalf("unbound row = %+v", a)
		}
	}
	c.tool("1", HookToolName, map[string]any{"event": "SessionStart", "session_id": "thr-r", "cwd": cwd, "transcript_path": "/r.jsonl", "source": "resume"},
		map[string]any{"threadId": "thr-r"})
	codexRows(t, owner, func(rows map[string]service.StatusAgent) bool {
		for h, a := range rows {
			return len(rows) == 1 && strings.HasPrefix(h, "codex-cli-") && !a.Unbound && a.Status == task.StatusIdle
		}
		return false
	})
}

// An executor's relay and one that says nothing of its process hold no
// load.
func TestOnlyASessionsChildHoldsALoad(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	process := &harness.LoadProcess{Pid: os.Getpid(), Host: os.Getppid(), Cwd: t.TempDir()}
	for _, d := range []local.RelayDescriptor{{Client: "codex", Executor: true, Process: process}, {Client: "codex"}} {
		c := startRelay(t, dir, d, 0)
		c.initialize("codex-mcp-client", false)
		c.tool("1", HookToolName, map[string]any{"event": "SessionStart", "session_id": "thr-x", "transcript_path": "/r.jsonl"}, map[string]any{"threadId": "thr-x"})
	}
	time.Sleep(100 * time.Millisecond)
	st, err := owner.Status(context.Background(), service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if strings.Contains(a.Handle, "-load-") {
					t.Fatalf("a load: %+v", a)
				}
			}
		}
	}
}

// A thread bound only by its hooks registers its push delivery address, so
// a message another session queues for it goes the push path: the
// dispatcher opens the thread and, outside the shared app-server, takes
// the doorbell path, instead of waiting for an address.
func TestAHookOnlyThreadTakesQueuedMessages(t *testing.T) {
	t.Parallel()
	home, queued := hookQueueServer(t)
	plugin := codex.New(os.Environ)
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{codex: &plugin})
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c := startRelay(t, dir, local.RelayDescriptor{Client: "codex", Home: home,
		Process: &harness.LoadProcess{Pid: os.Getpid(), Host: os.Getppid(), Cwd: t.TempDir()}}, 0)
	c.initialize("codex-mcp-client", false)
	if r := c.tool("1", HookToolName, map[string]any{"event": "SessionStart", "session_id": "thr-h", "cwd": "/", "transcript_path": "/r.jsonl", "source": "startup"},
		map[string]any{"threadId": "thr-h"}); r.IsError {
		t.Fatalf("%+v", r)
	}
	var handle string
	deadline := time.Now().Add(10 * time.Second)
	for handle == "" {
		page, err := owner.Originators(ctx, "codex", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range page.Originators {
			var address codex.Address
			if o.Originator == "codex:thr-h" && json.Unmarshal(o.Address, &address) == nil && address.CodexHome == home {
				list, err := owner.Agents(ctx, service.AgentsRequest{Scope: service.ScopeMachine})
				if err != nil {
					t.Fatal(err)
				}
				for _, a := range list.Agents {
					if a.Harness == "codex" && a.NativeKey == "thr-h" {
						handle = a.Handle
					}
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no push address for a hook-only thread: %+v", page)
		}
		time.Sleep(25 * time.Millisecond)
	}
	// Another Codex thread, on the roster through its own call, sends.
	sender := startRelay(t, dir, local.RelayDescriptor{Client: "codex", Home: home}, 0)
	sender.initialize("codex-mcp-client", false)
	ok(t, sender.tool("2", "send", map[string]any{"to": handle, "text": "hello"}, map[string]any{"threadId": "thr-s"}))
	listed := false
	for {
		select {
		case call := <-queued:
			if call.ThreadID != "thr-h" {
				t.Fatalf("queue call for another thread: %+v", call)
			}
			switch call.Method {
			case "thread/queue/list":
				listed = true
			case "thread/queue/add":
				if !listed || !strings.HasPrefix(call.ClientID, "cjbell_") || len(call.Input) != 1 ||
					call.Input[0].Type != "text" || call.Input[0].Text != codex.Doorbell {
					t.Fatalf("doorbell add without a list or fixed payload: %+v", call)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("registered hook-only thread did not receive a doorbell queue add")
		case <-time.After(25 * time.Millisecond):
		}
		page, err := owner.Originators(ctx, "codex", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range page.Originators {
			if o.Originator == "codex:thr-h" && len(o.Address) == 0 {
				t.Fatal("the message waits for an address: registered delivery address is absent")
			}
		}
	}
}

// hookQueueCall is the actual queue RPC and its typed input, not a status
// inferred from the dispatcher's rendered text.
type hookQueueCall struct {
	Method   string
	ThreadID string `json:"threadId"`
	ClientID string `json:"clientUserMessageId"`
	Input    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"input"`
}

// hookQueueServer is a temporary shared app-server that has not loaded the
// thread. The real Codex plugin must therefore use its queue doorbell path.
func hookQueueServer(t *testing.T) (string, <-chan hookQueueCall) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "cj-hook-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	path := codex.SocketPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	queue := make(chan hookQueueCall, 8)
	server := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		for {
			var req struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if wsjson.Read(ctx, c, &req) != nil {
				return
			}
			if req.ID == nil {
				continue
			}
			var call hookQueueCall
			if len(req.Params) != 0 && json.Unmarshal(req.Params, &call) != nil {
				return
			}
			call.Method = req.Method
			var result any
			switch req.Method {
			case "initialize":
				result = map[string]any{}
			case "thread/read":
				result = map[string]any{"thread": map[string]any{"id": call.ThreadID, "status": map[string]string{"type": "notLoaded"}}}
			case "thread/loaded/list", "thread/queue/list":
				result = map[string]any{"data": []any{}, "nextCursor": nil}
			case "thread/queue/add":
				result = map[string]any{"queuedSubmission": map[string]string{"id": "bell"}}
			default:
				if wsjson.Write(ctx, c, map[string]any{"id": *req.ID, "error": map[string]any{"code": -32601, "message": "unsupported fixture method"}}) != nil {
					return
				}
				continue
			}
			if wsjson.Write(ctx, c, map[string]any{"id": *req.ID, "result": result}) != nil {
				return
			}
			if req.Method == "thread/queue/list" || req.Method == "thread/queue/add" {
				select {
				case queue <- call:
				case <-ctx.Done():
					return
				}
			}
		}
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() { server.Close(); <-done })
	return home, queue
}
