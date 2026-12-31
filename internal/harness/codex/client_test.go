package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// appServer is a scripted Codex app-server on the control socket of a
// temporary CODEX_HOME. It hosts one thread; turn/start records the input's
// client id in the thread's history unless told otherwise.
type appServer struct {
	home string
	mu   sync.Mutex
	// thread answers thread/read: its id, status and flags.
	thread, status string
	flags          []string
	itemsView      string
	history        []string // client ids of user items
	// record: turn/start adds its client id to history.
	record bool
	// startError: turn/start answers with this JSON-RPC error code.
	startError int
	starts     []map[string]any
	frames     [][]byte // turn/start requests as they arrived
	controls   []string // turn/steer and turn/interrupt calls accepted
	// interruptSilent: turn/interrupt is never answered; interruptError
	// answers it with this JSON-RPC error code.
	interruptSilent bool
	interruptError  int
	// cwd and name are the thread's in thread/read; turn and items answer
	// thread/turns/list and thread/items/list; loaded answers
	// thread/loaded/list (default: the thread); others are other threads
	// thread/read answers as given; calls counts each method.
	cwd, name, preview string
	// originator is the thread's in thread/read.
	originator string
	turn       map[string]any
	turnsError bool
	// turnsReply and inputReply, when set, answer thread/turns/list and
	// turn/start or turn/steer as given (malformed shapes).
	turnsReply, inputReply any
	readError              bool
	readFailure            any // JSON-RPC error returned by thread/read.
	readDisconnect         bool
	// readCloseReason, when set, closes the connection on thread/read
	// with code 1008 and this reason.
	readCloseReason string
	items           []any
	// stored, when set, is the thread's item history, oldest first, as
	// thread/items/list pages it (conversation_test.go): desc from the end,
	// cursor "c<index>" before that index, turnId filtering. legacy
	// refuses the method as a legacy thread's store does.
	stored      []map[string]any
	legacy      bool
	itemsParams []map[string]any
	loaded      []string
	// listReplyLoaded, when set, answers thread/loaded/list as given.
	listReplyLoaded any
	others          map[string]map[string]any
	calls           map[string]int
	// conns counts connections; sequence is each request as
	// "<connection> <method>", in order.
	conns    int
	sequence []string
	// rateLimits answers account/rateLimits/read, rateLimitsParams are
	// its params; notifications precede every reply (usage_test.go).
	rateLimits       any
	rateLimitsParams []map[string]any
	notifications    []any
	// inits are initialize params; queueAdds are thread/queue/add params,
	// and queued is the thread's queue the adds fill and thread/queue/list
	// answers; queueError answers the add with this JSON-RPC error code,
	// queueSilent queues it and never answers, consumeAdds empties the queue
	// before the add's answer (its turn ran), listError fails the list
	// (doorbell_test.go).
	inits       []map[string]any
	queueAdds   []map[string]any
	queued      []map[string]any
	queueError  int
	queueSilent bool
	// queueStartBusy starts a human turn at the atomic start boundary.
	// queueStartError and queueStartReply override that start response;
	// queueReply, when set, answers the add as given.
	queueStartBusy  bool
	queueStartError int
	queueStartReply any
	queueReply      any
	consumeAdds     bool
	// addStarts starts an added item at once on an idle thread, as Codex
	// 0.180 did in 14 of 14 real runs; its turn shows the user message from
	// the itemAfter-th turn list on.
	addStarts bool
	itemAfter int
	listError bool
	// deletes are thread/queue/delete params; deleteError fails each one.
	deletes     []map[string]any
	deleteError bool
	// listHold, when set, keeps each thread/queue/list in flight until it is
	// closed, and listed is closed when the first one arrives; listReply,
	// when set, answers the list as given.
	listHold chan struct{}
	// readHold keeps the first thread/read of the thread, answered as of its
	// arrival, in flight until released; it closes held when it arrives.
	readHold struct {
		thread         string
		held, released chan struct{}
	}
	listed    chan struct{}
	listReply any
	// lifetime overrides the default connection lifetime for live-read tests.
	lifetime time.Duration
}

func newAppServer(t *testing.T, thread string) *appServer {
	t.Helper()
	// Unix socket paths are short; the test temp dir may be too long.
	home, err := os.MkdirTemp("/tmp", "cj-codex-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	s := &appServer{home: home, thread: thread, status: "idle", record: true}
	path := SocketPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(s.serve)}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return s
}

func (s *appServer) set(f func(s *appServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func (s *appServer) startCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.starts)
}

func (s *appServer) serve(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	s.mu.Lock()
	s.conns++
	conn := s.conns
	lifetime := s.lifetime
	s.mu.Unlock()
	if lifetime == 0 {
		lifetime = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), lifetime)
	defer cancel()
	for {
		var req struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_, frame, err := c.Read(ctx)
		if err != nil || json.Unmarshal(frame, &req) != nil {
			return
		}
		s.mu.Lock()
		s.sequence = append(s.sequence, fmt.Sprintf("%d %s", conn, req.Method))
		if req.Method == "turn/start" {
			s.frames = append(s.frames, frame)
		}
		s.mu.Unlock()
		if req.Method == "initialized" {
			continue
		}
		s.mu.Lock()
		hold, listed := s.listHold, s.listed
		s.mu.Unlock()
		if req.Method == "thread/queue/list" && hold != nil {
			if listed != nil {
				select {
				case <-listed:
				default:
					close(listed)
				}
			}
			<-hold
		}
		result, failure := s.answer(req.Method, req.Params)
		s.mu.Lock()
		if h := s.readHold; h.thread != "" && req.Method == "thread/read" && strings.Contains(string(req.Params), `"`+h.thread+`"`) {
			s.readHold.thread = ""
			s.mu.Unlock()
			close(h.held)
			<-h.released
			s.mu.Lock()
		}
		disconnect := req.Method == "thread/read" && s.readDisconnect
		closeReason := ""
		if req.Method == "thread/read" {
			closeReason = s.readCloseReason
		}
		silent := (req.Method == "turn/interrupt" && s.interruptSilent) || (req.Method == "thread/queue/add" && s.queueSilent)
		s.mu.Unlock()
		if disconnect {
			return
		}
		if closeReason != "" {
			c.Close(websocket.StatusPolicyViolation, closeReason)
			return
		}
		if silent {
			continue
		}
		// An unrelated notification precedes every reply.
		_ = wsjson.Write(ctx, c, map[string]any{"method": "thread/status/changed"})
		s.mu.Lock()
		pushes := s.notifications
		s.mu.Unlock()
		for _, n := range pushes {
			_ = wsjson.Write(ctx, c, n)
		}
		reply := map[string]any{"id": req.ID, "result": result}
		if failure != nil {
			reply = map[string]any{"id": req.ID, "error": failure}
		}
		if err := wsjson.Write(ctx, c, reply); err != nil {
			return
		}
	}
}

func (s *appServer) answer(method string, raw json.RawMessage) (any, any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	if s.calls == nil {
		s.calls = map[string]int{}
	}
	s.calls[method]++
	if method == "thread/read" && p["includeTurns"] == true {
		s.calls["thread/read with turns"]++
	}
	if method == "thread/read" && s.readFailure != nil {
		return nil, s.readFailure
	}
	if method == "thread/read" && s.readError {
		return nil, map[string]any{"code": -32603, "message": "fixture read failed. The app-server cannot provide thread data."}
	}
	if other, ok := s.others[fmt.Sprint(p["threadId"])]; ok && method == "thread/read" {
		return map[string]any{"thread": other}, nil
	}
	switch method {
	case "initialize":
		s.inits = append(s.inits, p)
		return map[string]string{"userAgent": "codex_cli_rs/0.162.1 (Mac OS 26.0.0; arm64) fixture"}, nil
	case "thread/queue/add":
		s.queueAdds = append(s.queueAdds, p)
		if s.queueError != 0 {
			return nil, map[string]any{"code": s.queueError, "message": "fixture refused the add"}
		}
		if s.queueReply != nil {
			return s.queueReply, nil
		}
		if s.addStarts && (s.turn == nil || s.turn["status"] != "inProgress") {
			s.starts = append(s.starts, p)
			s.turn = map[string]any{"id": "queue-turn", "status": "inProgress", "itemsView": "summary",
				"items": []any{map[string]any{"type": "userMessage", "clientId": p["clientUserMessageId"]}}}
		} else if !s.consumeAdds {
			s.queued = append(s.queued, map[string]any{"id": fmt.Sprintf("q%d", len(s.queueAdds)), "input": p["input"],
				"clientUserMessageId": p["clientUserMessageId"]})
		}
		return map[string]any{"queuedSubmission": map[string]any{"id": fmt.Sprintf("q%d", len(s.queueAdds))}}, nil
	case "thread/queue/start":
		if s.queueStartError != 0 {
			return nil, map[string]any{"code": s.queueStartError, "message": "fixture could not confirm start"}
		}
		if s.queueStartReply != nil {
			return s.queueStartReply, nil
		}
		if s.queueStartBusy {
			s.turn = map[string]any{"id": "concurrent", "status": "inProgress"}
		}
		// The item first, then the idle gate.
		for i, q := range s.queued {
			if q["id"] == p["queuedSubmissionId"] {
				if s.turn != nil && s.turn["status"] == "inProgress" {
					return nil, map[string]any{"code": -32600, "message": "thread already has an active or pending turn"}
				}
				s.starts = append(s.starts, q)
				s.queued = append(s.queued[:i], s.queued[i+1:]...)
				return map[string]any{"turn": map[string]string{"id": "queued-turn"}}, nil
			}
		}
		return nil, map[string]any{"code": -32600, "message": fmt.Sprintf("queued submission not found: %v", p["queuedSubmissionId"])}
	case "thread/queue/delete":
		s.deletes = append(s.deletes, p)
		if s.deleteError {
			return nil, map[string]any{"code": -32603, "message": "fixture could not delete"}
		}
		kept := s.queued[:0:0]
		for _, q := range s.queued {
			if q["id"] != p["queuedSubmissionId"] {
				kept = append(kept, q)
			}
		}
		deleted := len(kept) != len(s.queued)
		s.queued = kept
		return map[string]any{"deleted": deleted}, nil
	case "thread/queue/list":
		if s.listReply != nil {
			return s.listReply, nil
		}
		if s.listError {
			return nil, map[string]any{"code": -32603, "message": "fixture could not read the queue"}
		}
		return map[string]any{"data": append([]map[string]any{}, s.queued...), "nextCursor": nil}, nil
	case "thread/read":
		status := map[string]any{"type": s.status}
		if s.status == "active" {
			status["activeFlags"] = append([]string{}, s.flags...)
		}
		thread := map[string]any{"id": s.thread, "status": status}
		if s.cwd != "" {
			thread["cwd"] = s.cwd
		}
		if s.name != "" {
			thread["name"] = s.name
		}
		if s.preview != "" {
			thread["preview"] = s.preview
		}
		if s.originator != "" {
			thread["originator"] = s.originator
		}
		if p["includeTurns"] == true {
			items := []map[string]string{{"type": "agentMessage"}}
			for _, id := range s.history {
				items = append(items, map[string]string{"type": "userMessage", "clientId": id})
			}
			view := s.itemsView
			if view == "" {
				view = "full"
			}
			thread["turns"] = []any{map[string]any{"id": "turn-1", "itemsView": view, "items": items}}
		}
		return map[string]any{"thread": thread}, nil
	case "account/rateLimits/read":
		s.rateLimitsParams = append(s.rateLimitsParams, p)
		if s.rateLimits == nil {
			return nil, map[string]any{"code": -32600, "message": "chatgpt authentication required to read rate limits"}
		}
		return s.rateLimits, nil
	case "thread/turns/list":
		if s.turnsReply != nil {
			return s.turnsReply, nil
		}
		if s.turnsError {
			return nil, map[string]any{"code": -32603, "message": "fixture history read failed"}
		}
		if s.turn == nil {
			return map[string]any{"data": []any{}}, nil
		}
		if s.addStarts && s.itemAfter > 0 {
			s.itemAfter--
			return map[string]any{"data": []any{map[string]any{"id": s.turn["id"], "status": s.turn["status"], "items": []any{}}}}, nil
		}
		return map[string]any{"data": []any{s.turn}}, nil
	case "thread/items/list":
		if s.legacy {
			return nil, map[string]any{"code": -32601, "message": "thread/items/list is not supported yet"}
		}
		if s.stored != nil {
			s.itemsParams = append(s.itemsParams, p)
			return s.storedPage(p), nil
		}
		// As Codex 0.160.1 answers (evidence/codex-roster.json): each
		// entry wraps its item with the turn id and item times.
		entries := []any{}
		for _, it := range s.items {
			entries = append(entries, map[string]any{"turnId": s.turn["id"], "item": it, "startedAtMs": 1791348107839, "completedAtMs": nil})
		}
		return map[string]any{"data": entries, "nextCursor": nil, "backwardsCursor": nil}, nil
	case "thread/loaded/list":
		if s.listReplyLoaded != nil {
			return s.listReplyLoaded, nil
		}
		if s.loaded == nil {
			return map[string]any{"data": []string{s.thread}}, nil
		}
		return map[string]any{"data": s.loaded}, nil
	case "turn/start":
		s.starts = append(s.starts, p)
		if s.inputReply != nil {
			return s.inputReply, nil
		}
		if s.startError != 0 {
			return nil, map[string]any{"code": s.startError, "message": "fixture"}
		}
		if s.record {
			s.history = append(s.history, p["clientUserMessageId"].(string))
		}
		return map[string]any{"turn": map[string]string{"id": "turn-1"}}, nil
	case "turn/steer", "turn/interrupt":
		// As Codex 0.160.1 answers (phase-c probes 3): only the active turn.
		key := "expectedTurnId"
		if method == "turn/interrupt" {
			key = "turnId"
		}
		active, _ := s.turn["id"].(string)
		if s.turn == nil || s.turn["status"] != "inProgress" || p[key] != active {
			return nil, map[string]any{"code": -32600, "message": "expected active turn id " + fmt.Sprint(p[key]) + " but found " + active}
		}
		s.controls = append(s.controls, method)
		if method == "turn/interrupt" && s.interruptError != 0 {
			return nil, map[string]any{"code": s.interruptError, "message": "fixture interrupt failed"}
		}
		if method == "turn/steer" && s.inputReply != nil {
			return s.inputReply, nil
		}
		if method == "turn/interrupt" {
			s.turn["status"], s.status = "interrupted", "idle"
			return map[string]any{}, nil
		}
		return map[string]any{"turnId": active}, nil
	}
	return nil, map[string]any{"code": -32601, "message": "unknown method"}
}

// storedPage pages stored as the app-server does, newest first.
func (s *appServer) storedPage(p map[string]any) map[string]any {
	end := len(s.stored)
	if c, ok := p["cursor"].(string); ok {
		fmt.Sscanf(c, "c%d", &end)
	}
	limit := 25
	if n, ok := p["limit"].(float64); ok {
		limit = int(n)
	}
	data := []any{}
	i := end - 1
	for ; i >= 0 && len(data) < limit; i-- {
		e := s.stored[i]
		if turn, ok := p["turnId"].(string); ok && e["turnId"] != turn {
			continue
		}
		data = append(data, e)
	}
	var next any
	if i >= 0 {
		next = fmt.Sprintf("c%d", i+1)
	}
	return map[string]any{"data": data, "nextCursor": next, "backwardsCursor": nil}
}

func target(home, thread string) harness.Target {
	addr, _ := json.Marshal(Address{CodexHome: home})
	return harness.Target{Originator: "codex:" + thread, Native: thread, Address: addr}
}

func TestProbeNamesWhyPushCannotReach(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	if err := Probe(ctx, s.home, "thr-1"); err != nil {
		t.Fatal(err)
	}
	s.set(func(s *appServer) { s.status, s.flags = "active", []string{"waitingOnApproval"} })
	if err := Probe(ctx, s.home, "thr-1"); err != nil {
		t.Fatalf("a thread waiting on its user: %v", err)
	}
	s.set(func(s *appServer) { s.status, s.flags = "notLoaded", nil })
	err := Probe(ctx, s.home, "thr-1")
	if err == nil || !strings.Contains(err.Error(), "has not loaded the thread") || !strings.Contains(err.Error(), "notices tool") ||
		!strings.Contains(err.Error(), "give your user this command: cuejack integrate codex; it installs the Cuejack hooks") || !strings.Contains(err.Error(), "wait for the next prompt") {
		t.Fatalf("not loaded: %v", err)
	}
	empty, _ := os.MkdirTemp("/tmp", "cj-none-")
	defer os.RemoveAll(empty)
	err = Probe(ctx, empty, "thr-1")
	if err == nil || !strings.Contains(err.Error(), "no Codex app-server control socket") || !strings.Contains(err.Error(), "wake-up message") || !strings.Contains(err.Error(), "This check verifies neither route") {
		t.Fatalf("no socket: %v", err)
	}
}

func TestReadyConfirmsTheThread(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	open := func(thread string) harness.Session {
		t.Helper()
		sess, err := Plugin{}.Open(ctx, target(s.home, thread))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sess.Close)
		return sess
	}
	if idle, err := open("thr-1").Ready(ctx); err != nil || !idle {
		t.Fatal(idle, err)
	}
	// A running thread is ready but not idle: queue digests wait for idle.
	s.set(func(s *appServer) { s.status = "active" })
	if idle, err := open("thr-1").Ready(ctx); err != nil || idle {
		t.Fatal(idle, err)
	}
	cases := []struct {
		want string
		edit func(s *appServer)
	}{
		{"has not loaded the thread", func(s *appServer) { s.status = "notLoaded" }},
		{"waits on its user", func(s *appServer) { s.status, s.flags = "active", []string{"waitingOnApproval"} }},
		{"cannot take a turn (a system error)", func(s *appServer) { s.status = "systemError" }},
		{"another thread", func(s *appServer) { s.thread = "thr-other" }},
	}
	for _, c := range cases {
		s.set(func(s *appServer) { s.thread, s.status, s.flags = "thr-1", "idle", nil })
		s.set(c.edit)
		if _, err := open("thr-1").Ready(ctx); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", c.want, err)
		}
	}
	// No socket: the notices wait; nothing is guessed.
	empty, _ := os.MkdirTemp("/tmp", "cj-none-")
	defer os.RemoveAll(empty)
	if _, err := (Plugin{}).Open(ctx, target(empty, "thr-1")); err == nil || !strings.Contains(err.Error(), "no Codex app-server control socket") {
		t.Fatal(err)
	}
	for _, bad := range []string{`{}`, `{"codexHome":"relative"}`, `{"codexHome":"/a/../b"}`, `{"codexHome":"/a","x":1}`} {
		if err := (Plugin{}).CheckAddress(json.RawMessage(bad)); err == nil {
			t.Fatalf("address %s accepted", bad)
		}
	}
}

func TestDigestReceiptNeedsExactClientID(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	sess, err := Plugin{}.Open(ctx, target(s.home, "thr-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if got, err := sess.Received(ctx, "dgt_1"); err != nil || got {
		t.Fatalf("receipt before send: %v %v", got, err)
	}
	if err := sess.Send(ctx, harness.Delivery{ID: "dgt_1", Text: "digest <b> & c"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	start, frame := s.starts[0], string(s.frames[0])
	s.mu.Unlock()
	// The frame is encoded as the daemon encodes (delivery.Marshal): no
	// HTML escaping, so the digest's byte budget holds on this wire too.
	if !strings.Contains(frame, `"digest <b> & c"`) {
		t.Fatalf("frame = %s", frame)
	}
	if start["threadId"] != "thr-1" || start["clientUserMessageId"] != "dgt_1" {
		t.Fatalf("turn/start = %v", start)
	}
	if got, err := sess.Received(ctx, "dgt_1"); err != nil || !got {
		t.Fatalf("receipt after send: %v %v", got, err)
	}
	if got, _ := sess.Received(ctx, "dgt_2"); got {
		t.Fatal("another id counted as receipt")
	}
	s.set(func(s *appServer) { s.history = append(s.history, "dgt_1") })
	if _, err := sess.Received(ctx, "dgt_1"); err == nil {
		t.Fatal("ambiguous history counted as receipt")
	}
	s.set(func(s *appServer) { s.itemsView = "summary" })
	if _, err := sess.Received(ctx, "dgt_1"); err == nil {
		t.Fatal("incomplete history counted")
	}
}

func TestRejectionIsDistinctFromUnknownOutcome(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	sess, err := Plugin{}.Open(ctx, target(s.home, "thr-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	s.set(func(s *appServer) { s.startError = -32602 })
	if err := sess.Send(ctx, harness.Delivery{ID: "d", Text: "x"}); !errors.Is(err, harness.ErrRejected) {
		t.Fatalf("invalid params is a rejection: %v", err)
	}
	s.set(func(s *appServer) { s.startError = -32603 })
	if err := sess.Send(ctx, harness.Delivery{ID: "d", Text: "x"}); err == nil || errors.Is(err, harness.ErrRejected) {
		t.Fatalf("an internal error leaves the outcome unknown: %v", err)
	}
	for _, endpoint := range []string{"ws://localhost:1", "unix://relative", "unix:///tmp/../socket"} {
		if _, err := Dial(ctx, endpoint); err == nil {
			t.Fatal("unsafe endpoint accepted", endpoint)
		}
	}
}

// The dispatcher drives the Codex plugin end to end: a not-loaded thread
// waits with a visible status, then one digest is sent and its receipt
// acknowledges the notices; a send whose outcome is unknown is never repeated.
func TestDispatcherPushesIntoCodex(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.status = "notLoaded" })
	ctx, cancel := context.WithCancel(context.Background())
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := harness.NewRegistry(Plugin{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		delivery.Run(ctx, store, reg, delivery.Options{Interval: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond})
	}()
	defer func() { cancel(); <-done; store.Close() }()

	me := "codex:thr-1"
	addr, _ := json.Marshal(Address{CodexHome: s.home})
	if _, err := store.RegisterOriginator(ctx, me, addr); err != nil {
		t.Fatal(err)
	}
	finish := func(key string) {
		t.Helper()
		tk, _, err := store.Delegate(ctx, task.Delegate{Originator: me, Key: key, Profile: "p", Brief: "b " + key, Cwd: "/w"})
		if err != nil {
			t.Fatal(err)
		}
		c, _ := store.Context(ctx, tk.ContextID)
		store.SetIncarnation(ctx, c.SessionID, "inc")
		a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "go" })
		if err != nil || a == nil {
			t.Fatal(a, err)
		}
		err = store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
			{Seq: 2, Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	pending := func() int {
		n, err := store.Notices(ctx, me, nil)
		if err != nil {
			t.Fatal(err)
		}
		return len(n)
	}
	until := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	status := func() string { o, _ := store.OriginatorByID(ctx, me); return o.Status }

	finish("k1")
	finish("k2")
	until("not-loaded status", func() bool { return strings.Contains(status(), "has not loaded the thread") })
	if s.startCount() != 0 {
		t.Fatal("sent to a thread the app-server does not host")
	}
	// A running turn holds the digest (queue delivery): nothing
	// steers into it.
	s.set(func(s *appServer) { s.status = "active" })
	until("idle wait status", func() bool { return strings.Contains(status(), "idle") })
	time.Sleep(50 * time.Millisecond)
	if s.startCount() != 0 {
		t.Fatal("a digest went into a running turn")
	}
	s.set(func(s *appServer) { s.status = "idle" })
	until("delivery", func() bool { return pending() == 0 })
	if s.startCount() != 1 {
		t.Fatalf("starts = %d", s.startCount())
	}
	s.mu.Lock()
	text := s.starts[0]["input"].([]any)[0].(map[string]any)["text"].(string)
	s.mu.Unlock()
	if strings.Count(text, "\n- result") != 2 || strings.Contains(text, "thr-1") {
		t.Fatalf("digest text = %q", text)
	}

	// An unknown outcome with no receipt: never sent again.
	s.set(func(s *appServer) { s.startError, s.record = -32603, false })
	finish("k3")
	until("unknown send", func() bool { return s.startCount() == 2 })
	s.set(func(s *appServer) { s.startError = 0 })
	time.Sleep(100 * time.Millisecond)
	if s.startCount() != 2 || pending() != 1 {
		t.Fatalf("starts = %d, pending = %d", s.startCount(), pending())
	}
}

// turn/steer and turn/interrupt name their turn: the app-server refuses any
// turn but the active one, which is a proven rejection (no newer turn is
// touched); TurnStatus reads a turn among the last ones.
func TestTurnControlsNameTheirTurn(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	s.set(func(s *appServer) {
		s.status, s.turn = "active", map[string]any{"id": "turn-2", "status": "inProgress", "startedAt": 1}
	})
	sess, err := Plugin{}.Open(ctx, target(s.home, "thr-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	turns := sess.(harness.Turns)
	if err := turns.Steer(ctx, "turn-1", harness.Delivery{ID: "dgt_s", Text: "x"}); !errors.Is(err, harness.ErrRejected) {
		t.Fatal("a stale steer", err)
	}
	if err := turns.Interrupt(ctx, "turn-1"); !errors.Is(err, harness.ErrRejected) {
		t.Fatal("a stale interrupt", err)
	}
	if err := turns.Steer(ctx, "turn-2", harness.Delivery{ID: "dgt_s", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if st, err := turns.TurnStatus(ctx, "turn-2"); err != nil || st != "inProgress" {
		t.Fatal(st, err)
	}
	if err := turns.Interrupt(ctx, "turn-2"); err != nil {
		t.Fatal(err)
	}
	if st, _ := turns.TurnStatus(ctx, "turn-2"); st != "interrupted" {
		t.Fatal(st)
	}
	if st, _ := turns.TurnStatus(ctx, "turn-9"); st != "" {
		t.Fatal(st)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.Join(s.controls, ",") != "turn/steer,turn/interrupt" {
		t.Fatal(s.controls)
	}
}

// An owner input (inputs.md) goes into the running turn with turn/steer
// on that turn's id, else starts a turn; its client id is the input id.
// Ready refuses a thread that waits on its user, before anything is given.
func TestOwnerInputStartsOrSteers(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	sess, err := Plugin{}.Open(ctx, target(s.home, "thr-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	in := sess.(harness.Inputter)
	if err := in.Input(ctx, "inp_1", harness.UserInput{Text: "hello", Images: []string{"/f/p.png"}}); err != nil {
		t.Fatal(err)
	}
	s.set(func(s *appServer) {
		s.status, s.turn = "active", map[string]any{"id": "turn-2", "status": "inProgress", "startedAt": 1}
	})
	if err := in.Input(ctx, "inp_2", harness.UserInput{Text: "more"}); err != nil {
		t.Fatal(err)
	}
	s.set(func(s *appServer) { s.flags = []string{"waitingOnApproval"} })
	if _, err := sess.Ready(ctx); err == nil || !strings.Contains(err.Error(), "waits on its user (an approval)") {
		t.Fatal("a thread waiting on its user is ready", err)
	}
	s.set(func(s *appServer) { s.turnsError = true })
	if err := in.Input(ctx, "inp_3", harness.UserInput{Text: "x"}); !errors.Is(err, harness.ErrRejected) {
		t.Fatal("an unread turn list gave the input", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.starts) != 1 || s.starts[0]["clientUserMessageId"] != "inp_1" || strings.Join(s.controls, ",") != "turn/steer" {
		t.Fatal(s.starts, s.controls)
	}
	// A picture goes beside the text, by its path: Codex reads it.
	want := []any{map[string]any{"type": "text", "text": "hello", "text_elements": []any{}}, map[string]any{"type": "localImage", "path": "/f/p.png"}}
	if !reflect.DeepEqual(s.starts[0]["input"], want) {
		t.Fatal(s.starts[0]["input"])
	}
}

// Only a well-formed answer counts for an owner input: a history
// that is not a turn list starts nothing, and an acceptance that names no
// turn is an error that is not a rejection (the outcome is unknown).
func TestOwnerInputNeedsWellFormedAnswers(t *testing.T) {
	ctx := context.Background()
	input := func(set func(*appServer)) (*appServer, error) {
		s := newAppServer(t, "thr-1")
		s.set(set)
		sess, err := Plugin{}.Open(ctx, target(s.home, "thr-1"))
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		return s, sess.(harness.Inputter).Input(ctx, "inp_1", harness.UserInput{Text: "hello"})
	}
	for _, reply := range []any{map[string]any{}, []any{}, "ok", map[string]any{"data": nil}, map[string]any{"data": []any{map[string]any{"id": ""}}}} {
		s, err := input(func(s *appServer) { s.turnsReply = reply })
		s.mu.Lock()
		starts := len(s.starts)
		s.mu.Unlock()
		if err == nil || errors.Is(err, harness.ErrRejected) || starts != 0 {
			t.Errorf("turns %#v: %v, %d starts", reply, err, starts)
		}
	}
	for _, reply := range []any{map[string]any{}, []any{}, "ok", map[string]any{"turn": nil}, map[string]any{"turn": map[string]any{"id": ""}}} {
		if _, err := input(func(s *appServer) { s.inputReply = reply }); err == nil || errors.Is(err, harness.ErrRejected) {
			t.Errorf("start %#v: %v", reply, err)
		}
		active := func(s *appServer) {
			s.status, s.turn, s.inputReply = "active", map[string]any{"id": "turn-2", "status": "inProgress", "startedAt": 1}, reply
		}
		if _, err := input(active); err == nil || errors.Is(err, harness.ErrRejected) {
			t.Errorf("steer %#v: %v", reply, err)
		}
	}
	if _, err := input(func(s *appServer) {
		s.status, s.turn, s.inputReply = "active", map[string]any{"id": "turn-2", "status": "inProgress", "startedAt": 1}, map[string]any{"turnId": "turn-9"}
	}); err == nil || errors.Is(err, harness.ErrRejected) {
		t.Error("a steer answer for another turn counted", err)
	}
}

func TestOwnerStopNamesItsTurn(t *testing.T) {
	ctx := context.Background()
	stop := func(set func(*appServer), turnID string, timeout time.Duration) (*appServer, error) {
		s := newAppServer(t, "thr-1")
		s.set(func(s *appServer) {
			s.status, s.turn = "active", map[string]any{"id": "turn-2", "status": "inProgress", "startedAt": 1}
		})
		s.set(set)
		sess, err := Plugin{}.Open(ctx, target(s.home, "thr-1"))
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		cctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return s, sess.(harness.Stopper).Stop(cctx, turnID)
	}
	interrupts := func(s *appServer) int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.calls["turn/interrupt"]
	}
	s, err := stop(func(*appServer) {}, "turn-2", 5*time.Second)
	if err != nil || interrupts(s) != 1 {
		t.Fatal("the running turn", err, interrupts(s))
	}
	for name, c := range map[string]struct {
		set  func(*appServer)
		turn string
	}{
		"another turn": {func(*appServer) {}, "turn-1"},
		"not running":  {func(s *appServer) { s.turn["status"] = "completed" }, "turn-2"},
		"no turn":      {func(s *appServer) { s.turn = nil }, "turn-2"},
		"turns unread": {func(s *appServer) { s.turnsError = true }, "turn-2"},
		"no turn list": {func(s *appServer) { s.turnsReply = map[string]any{} }, "turn-2"},
	} {
		s, err := stop(c.set, c.turn, 5*time.Second)
		if !errors.Is(err, harness.ErrRejected) || interrupts(s) != 0 {
			t.Errorf("%s: %v, %d interrupts", name, err, interrupts(s))
		}
		if name == "another turn" || name == "not running" || name == "no turn" {
			if !errors.Is(err, harness.ErrTurnMovedOn) {
				t.Errorf("%s: %v is not the moved-on refusal", name, err)
			}
		}
	}
	// The turn ends between the read and the interrupt: -32600.
	s, err = stop(func(s *appServer) {
		s.turnsReply = map[string]any{"data": []any{map[string]any{"id": "turn-1", "status": "inProgress"}}}
	}, "turn-1", 5*time.Second)
	if !errors.Is(err, harness.ErrRejected) || interrupts(s) != 1 {
		t.Fatal("a -32600 interrupt", err, interrupts(s))
	}
	s, err = stop(func(s *appServer) { s.interruptError = -32603 }, "turn-2", 5*time.Second)
	if err == nil || errors.Is(err, harness.ErrRejected) || interrupts(s) != 1 {
		t.Fatal("an internal error", err, interrupts(s))
	}
	s, err = stop(func(s *appServer) { s.interruptSilent = true }, "turn-2", 2*time.Second)
	if err == nil || errors.Is(err, harness.ErrRejected) || interrupts(s) != 1 {
		t.Fatal("a timeout", err, interrupts(s))
	}
}

func TestOwnerInputStopAndSendNamesOneTurn(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ctx := context.Background()
	s.set(func(s *appServer) {
		s.status = "active"
		s.turn = map[string]any{"id": "turn-1", "status": "inProgress"}
	})
	sess, err := (Plugin{}).Open(ctx, target(s.home, "thr-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	in := sess.(harness.TimedInputter)
	if err := in.InputAt(ctx, "inp-stale", harness.UserInput{Text: "do not steer"}, "steer", "old"); !errors.Is(err, harness.ErrTurnMovedOn) {
		t.Fatal(err)
	}
	if err := in.InputAt(ctx, "inp-stale", harness.UserInput{Text: "do not stop"}, "interrupt", "old"); !errors.Is(err, harness.ErrTurnMovedOn) {
		t.Fatal(err)
	}
	if err := in.InputAt(ctx, "inp-new", harness.UserInput{Text: "owner words"}, "interrupt", "turn-1"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.starts) != 1 || s.starts[0]["clientUserMessageId"] != "inp-new" || strings.Join(s.controls, ",") != "turn/interrupt" {
		t.Fatal(s.starts, s.controls)
	}
}

func TestOwnerInputStopAndSendCannotSteerAConcurrentTurn(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.status = "active"
		s.turn = map[string]any{"id": "turn-1", "status": "inProgress"}
		s.queueStartBusy = true
	})
	ctx := context.Background()
	sess, err := (Plugin{}).Open(ctx, target(s.home, "thr-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	err = sess.(harness.TimedInputter).InputAt(ctx, "inp-new", harness.UserInput{Text: "owner words"}, "interrupt", "turn-1")
	if !errors.Is(err, harness.ErrRejected) {
		t.Fatal("a proven removed queue item must be refused", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.starts) != 0 || strings.Join(s.controls, ",") != "turn/interrupt" || s.turn["id"] != "concurrent" || len(s.queued) != 0 {
		t.Fatal(s.starts, s.controls, s.turn, s.queued)
	}
}

func TestOwnerInputTimingsAtIdleStartWithoutStopping(t *testing.T) {
	for _, timing := range []string{"queue", "steer", "interrupt"} {
		t.Run(timing, func(t *testing.T) {
			s := newAppServer(t, "thr-1")
			ctx := context.Background()
			sess, err := (Plugin{}).Open(ctx, target(s.home, "thr-1"))
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			if err := sess.(harness.TimedInputter).InputAt(ctx, "idle-input", harness.UserInput{Text: "owner words"}, timing, "ended-turn"); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.starts) != 1 || len(s.controls) != 0 || len(s.queued) != 0 {
				t.Fatal(s.starts, s.controls, s.queued)
			}
		})
	}
}

// Explicit Now is distinct from legacy Input even without a turn id.
// Both wire forms emitted by idle clients must use the atomic idle gate.
func TestOwnerInputIdleNowUsesAtomicStart(t *testing.T) {
	for _, request := range []string{`{"timing":"steer"}`, `{"timing":"steer","turnId":""}`} {
		t.Run(request, func(t *testing.T) {
			var input struct {
				Timing string `json:"timing"`
				TurnID string `json:"turnId"`
			}
			if err := json.Unmarshal([]byte(request), &input); err != nil {
				t.Fatal(err)
			}
			s := newAppServer(t, "thr-1")
			sess, err := (Plugin{}).Open(context.Background(), target(s.home, "thr-1"))
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			if err := sess.(harness.TimedInputter).InputAt(context.Background(), "idle-now", harness.UserInput{Text: "owner words"}, input.Timing, input.TurnID); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.starts) != 1 || s.starts[0]["clientUserMessageId"] != "idle-now" || s.calls["thread/queue/start"] != 1 || s.calls["turn/start"] != 0 || len(s.controls) != 0 || len(s.queued) != 0 {
				t.Fatal(s.calls, s.starts, s.controls, s.queued)
			}
		})
	}
}

func TestOwnerInputIdleNowCannotSteerAConcurrentHumanTurn(t *testing.T) {
	for _, boundary := range []string{"before read", "at atomic start"} {
		t.Run(boundary, func(t *testing.T) {
			s := newAppServer(t, "thr-1")
			s.set(func(s *appServer) {
				// Unrelated queued work must survive the refused owner input.
				s.queued = []map[string]any{{"id": "peer", "clientUserMessageId": "peer-work"}}
				if boundary == "before read" {
					s.status, s.turn = "active", map[string]any{"id": "concurrent", "status": "inProgress"}
				} else {
					s.queueStartBusy = true
				}
			})
			sess, err := (Plugin{}).Open(context.Background(), target(s.home, "thr-1"))
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			err = sess.(harness.TimedInputter).InputAt(context.Background(), "idle-now", harness.UserInput{Text: "owner words"}, "steer", "")
			if !errors.Is(err, harness.ErrRejected) {
				t.Fatal("must prove refusal and removal", err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.starts) != 0 || len(s.controls) != 0 || s.calls["turn/start"] != 0 || s.turn["id"] != "concurrent" || len(s.queued) != 1 || s.queued[0]["id"] != "peer" || len(s.deletes) != 1 || s.deletes[0]["queuedSubmissionId"] != "q1" {
				t.Fatal(s.calls, s.starts, s.controls, s.turn, s.queued, s.deletes)
			}
		})
	}
}

// Codex starts an item added at idle before it answers the add, so the start
// and the delete find no item. The turn that holds the input's id proves the
// delivery, also when Codex records the message a moment later.
func TestOwnerInputThatTheQueueStartedIsDelivered(t *testing.T) {
	for _, timing := range []string{"queue", "steer", "interrupt"} {
		t.Run(timing, func(t *testing.T) {
			s := newAppServer(t, "thr-1")
			s.set(func(s *appServer) { s.addStarts, s.itemAfter = true, 3 })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sess, err := (Plugin{}).Open(ctx, target(s.home, "thr-1"))
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			if err := sess.(harness.TimedInputter).InputAt(ctx, "idle-now", harness.UserInput{Text: "owner words"}, timing, ""); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.starts) != 1 || s.calls["thread/queue/add"] != 1 || s.calls["thread/queue/start"] != 1 || s.calls["turn/start"] != 0 || len(s.controls) != 0 {
				t.Fatal(s.calls, s.starts, s.controls)
			}
			if timing != "queue" && s.itemAfter != 0 {
				t.Fatal("delivered without the turn's message", s.itemAfter)
			}
		})
	}
}

func TestOwnerInputIdleNowUnconfirmedStartStaysUnknown(t *testing.T) {
	for name, set := range map[string]func(*appServer){
		"internal error":       func(s *appServer) { s.queueStartError = -32603 },
		"malformed acceptance": func(s *appServer) { s.queueStartReply = map[string]any{} },
		"removal failed":       func(s *appServer) { s.queueStartBusy, s.deleteError = true, true },
		"removal unproved":     func(s *appServer) { s.consumeAdds = true },
		"another input's turn": func(s *appServer) {
			s.consumeAdds = true
			s.turn = map[string]any{"id": "human", "status": "completed", "items": []any{map[string]any{"type": "userMessage", "clientId": "other"}}}
		},
		"unreadable history": func(s *appServer) { s.consumeAdds, s.turnsError = true, true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newAppServer(t, "thr-1")
			s.set(func(s *appServer) { s.lifetime = time.Minute; set(s) })
			sess, err := (Plugin{}).Open(context.Background(), target(s.home, "thr-1"))
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			err = sess.(harness.TimedInputter).InputAt(ctx, "idle-now", harness.UserInput{Text: "owner words"}, "steer", "")
			if err == nil || errors.Is(err, harness.ErrRejected) || !strings.Contains(err.Error(), "Codex queued the message") {
				t.Fatal("unproved outcomes must stay unknown", err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.calls["thread/queue/add"] != 1 || s.calls["thread/queue/start"] != 1 || s.calls["turn/start"] != 0 || len(s.controls) != 0 {
				t.Fatal(s.calls, s.controls)
			}
			if (name == "internal error" || name == "malformed acceptance") && len(s.deletes) != 0 {
				t.Fatal("must not delete after an unproved start", s.deletes)
			}
		})
	}
}

func TestOwnerInputAfterTurnOnlyQueuesWhileWorking(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.status = "active"
		s.turn = map[string]any{"id": "turn-1", "status": "inProgress"}
	})
	ctx := context.Background()
	sess, err := (Plugin{}).Open(ctx, target(s.home, "thr-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.(harness.TimedInputter).InputAt(ctx, "queued-owner", harness.UserInput{Text: "wait"}, "queue", "turn-1"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.starts) != 0 || len(s.controls) != 0 || len(s.queued) != 1 {
		t.Fatal(s.starts, s.controls, s.queued)
	}
}
