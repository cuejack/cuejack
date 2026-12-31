package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// embeddedServer is a fake app-server for a CODEX_HOME without a shared
// one: its socket is moved off the control socket's path, and the plugin's
// private app-server dials it instead of starting codex.
func embeddedServer(t *testing.T, thread string, idle time.Duration) (*appServer, Plugin) {
	t.Helper()
	s := newAppServer(t, thread)
	alt := filepath.Join(s.home, "private.sock")
	if err := os.Rename(SocketPath(s.home), alt); err != nil {
		t.Fatal(err)
	}
	b := newBells(noCodex, os.Environ)
	b.private.idle = idle
	b.private.start = func(ctx context.Context, home string) (*Client, error) {
		if home != s.home {
			return nil, fmt.Errorf("started for %s", home)
		}
		return dial(ctx, "unix://"+alt, experimental)
	}
	s.set(func(s *appServer) { s.status = "notLoaded" })
	return s, Plugin{bells: b}
}

func withReport(tg harness.Target, r report) harness.Target {
	tg.Report, _ = json.Marshal(r)
	return tg
}

func TestConversationOfAnEmbeddedThread(t *testing.T) {
	s, p := embeddedServer(t, "thr-1", time.Minute)
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-2", "status": "interrupted", "completedAt": nil}
		s.stored = []map[string]any{
			storedItem("turn-1", map[string]any{"type": "userMessage", "id": "u1", "clientId": "in_1",
				"content": []any{map[string]any{"type": "text", "text": "hello"}}}),
			storedItem("turn-2", agentItem("a1", "answer")),
		}
	})
	tg := target(s.home, "thr-1")
	q := harness.ConversationQuery{Limit: 60}
	ctx := context.Background()
	page, err := p.Tail(ctx, tg, q)
	if err != nil || page.Unavailable != "" {
		t.Fatalf("tail: %v %q", err, page.Unavailable)
	}
	if got := fmt.Sprint(shown(page.Items)); got != "[user:hello agent:answer]" || page.Items[0].Input != nil {
		t.Fatalf("items = %s", got)
	}
	if page.Queue == nil || *page.Queue != embeddedQueue || page.WaitingOnUser {
		t.Fatalf("queue = %+v, waiting %v", page.Queue, page.WaitingOnUser)
	}
	if page.Turn != nil || page.Poll != conversationPoll {
		t.Fatalf("a turn without an end or a hook: turn %+v, poll %v", page.Turn, page.Poll)
	}
	cases := []struct {
		turn map[string]any
		rep  *report
		want *harness.Turn
	}{
		{map[string]any{"id": "turn-2", "status": "interrupted", "completedAt": 1793332807}, nil, &harness.Turn{ID: "turn-2"}},
		{map[string]any{"id": "turn-2", "status": "completed", "completedAt": 1793332807}, &report{Thread: "thr-1", State: stateWorking, Turn: "turn-2"},
			&harness.Turn{ID: "turn-2"}},
		{map[string]any{"id": "turn-2", "status": "interrupted"}, &report{Thread: "thr-1", State: stateWorking, Turn: "turn-2"},
			&harness.Turn{ID: "turn-2", Running: true}},
		{map[string]any{"id": "turn-2", "status": "interrupted"}, &report{Thread: "thr-1", State: stateWaiting, Turn: "turn-2"},
			&harness.Turn{ID: "turn-2", Running: true}},
		{map[string]any{"id": "turn-2", "status": "interrupted"}, &report{Thread: "thr-1", State: stateIdle, Turn: "turn-2"},
			&harness.Turn{ID: "turn-2"}},
		// A report of an older turn, or of another thread, says nothing.
		{map[string]any{"id": "turn-2", "status": "interrupted"}, &report{Thread: "thr-1", State: stateIdle, Turn: "turn-1"}, nil},
		{map[string]any{"id": "turn-2", "status": "interrupted"}, &report{Thread: "thr-9", State: stateWorking, Turn: "turn-2"}, nil},
	}
	for i, c := range cases {
		s.set(func(s *appServer) { s.turn = c.turn })
		ct := tg
		if c.rep != nil {
			ct = withReport(tg, *c.rep)
		}
		page, err := p.After(ctx, ct, harness.ConversationQuery{Cursor: page.After, Limit: 60})
		if err != nil || page.Unavailable != "" {
			t.Fatalf("case %d: %v %q", i, err, page.Unavailable)
		}
		if fmt.Sprint(page.Turn) != fmt.Sprint(c.want) || page.Poll != conversationPoll {
			t.Errorf("case %d: turn %+v poll %v, want %+v poll %v", i, page.Turn, page.Poll, c.want, conversationPoll)
		}
	}
	// One private app-server served every read; nothing loaded the thread.
	s.mu.Lock()
	conns, resumes := s.conns, s.calls["thread/resume"]
	s.mu.Unlock()
	if conns != 1 || resumes != 0 {
		t.Fatalf("connections %d, resumes %d", conns, resumes)
	}
	// Without codex there is no reader, and the page says so in short words.
	if page, _ := (Plugin{bells: newBells(noCodex, os.Environ)}).Tail(ctx, tg, q); page.Unavailable != noReader {
		t.Fatalf("without codex: %q", page.Unavailable)
	}
}

func TestConversationOfAThreadTheSharedServerHasNotLoaded(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.status = "notLoaded"
		s.turn = map[string]any{"id": "turn-1", "status": "completed", "completedAt": 1793332807}
		s.stored = []map[string]any{storedItem("turn-1", agentItem("a1", "answer"))}
	})
	page, err := Plugin{}.Tail(context.Background(), target(s.home, "thr-1"), harness.ConversationQuery{Limit: 60})
	if err != nil || page.Unavailable != "" || page.Queue == nil || len(page.Items) != 1 || page.Turn == nil || page.Turn.Running {
		t.Fatalf("page = %+v, %v", page, err)
	}
}

func TestThePrivateAppServerLivesWhileUsed(t *testing.T) {
	s, p := embeddedServer(t, "thr-1", time.Minute)
	ended := make(chan struct{}, 1)
	start := p.bells.private.start
	p.bells.private.start = func(ctx context.Context, home string) (*Client, error) {
		c, err := start(ctx, home)
		if err != nil {
			return nil, err
		}
		end := c.closeFn
		c.closeFn = func() {
			end()
			select {
			case ended <- struct{}{}:
			default: // the test reads the first end only
			}
		}
		return c, nil
	}
	s.set(func(s *appServer) { s.turn = map[string]any{"id": "turn-1", "status": "completed", "completedAt": 1} })
	ctx := context.Background()
	tg := target(s.home, "thr-1")
	conns := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.conns
	}
	read := func() {
		t.Helper()
		if page, err := p.Tail(ctx, tg, harness.ConversationQuery{Limit: 5}); err != nil || page.Unavailable != "" {
			t.Fatalf("read: %v %q", err, page.Unavailable)
		}
	}
	read()
	read()
	if conns() != 1 {
		t.Fatalf("two reads: %d connections", conns())
	}
	held, err := p.bells.private.lease(ctx, s.home)
	if err != nil {
		t.Fatal(err)
	}
	waiting, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := p.bells.private.lease(waiting, s.home); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a second lease while one is held: %v", err)
	}
	// Only this release arms a short idle time.
	p.bells.private.idle = 10 * time.Millisecond
	held.Close()
	held.Close() // a second Close gives nothing back again
	p.bells.private.idle = time.Minute
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Fatal("the idle server did not end")
	}
	read()
	if conns() != 2 {
		t.Fatalf("after the idle time: %d connections", conns())
	}
	// A call cut by its context ends the server.
	s.set(func(s *appServer) { s.queueSilent = true })
	short, cancel2 := context.WithCancel(ctx)
	go cancelAtAdd(s, 1, cancel2)
	if err := p.QueueInput(short, tg, "in_1", harness.UserInput{Text: "hi"}); err == nil || errors.Is(err, harness.ErrRejected) {
		t.Fatalf("a silent add: %v", err)
	}
	read()
	if conns() != 3 {
		t.Fatalf("after a cut call: %d connections", conns())
	}
}

func TestOwnerInputQueuesIntoAnEmbeddedThread(t *testing.T) {
	s, p := embeddedServer(t, "thr-1", time.Minute)
	ctx := context.Background()
	tg := target(s.home, "thr-1")
	if err := p.QueueInput(ctx, tg, "in_1", harness.UserInput{Text: "[From the user, through Cuejack]\n\nhello", Images: []string{"/f/p.png"}}); err != nil {
		t.Fatal(err)
	}
	adds := s.adds()
	if len(adds) != 1 || adds[0]["threadId"] != "thr-1" || adds[0]["clientUserMessageId"] != "in_1" {
		t.Fatalf("adds = %v", adds)
	}
	input := adds[0]["input"].([]any)
	if len(input) != 2 || input[1].(map[string]any)["type"] != "localImage" || input[1].(map[string]any)["path"] != "/f/p.png" || input[0].(map[string]any)["type"] != "text" || input[0].(map[string]any)["text"] != "[From the user, through Cuejack]\n\nhello" {
		t.Fatalf("input = %v", input)
	}
	s.set(func(s *appServer) { s.queueError = -32600 })
	if err := p.QueueInput(ctx, tg, "in_2", harness.UserInput{Text: "x"}); !errors.Is(err, harness.ErrRejected) {
		t.Fatalf("a refused add: %v", err)
	}
	s.set(func(s *appServer) { s.queueError = 0; s.queueReply = map[string]any{} })
	if err := p.QueueInput(ctx, tg, "in_3", harness.UserInput{Text: "x"}); err == nil || errors.Is(err, harness.ErrRejected) {
		t.Fatalf("an add without a submission: %v", err)
	}
	if err := (Plugin{bells: newBells(noCodex, os.Environ)}).QueueInput(ctx, tg, "in_4", harness.UserInput{Text: "x"}); !errors.Is(err, harness.ErrRejected) {
		t.Fatalf("without codex: %v", err)
	}
	// With a shared app-server the add goes through its control socket.
	shared := newAppServer(t, "thr-2")
	shared.set(func(s *appServer) { s.status = "notLoaded" })
	if err := p.QueueInput(ctx, target(shared.home, "thr-2"), "in_5", harness.UserInput{Text: "x"}); err != nil || len(shared.adds()) != 1 {
		t.Fatalf("shared: %v, adds %d", err, len(shared.adds()))
	}
	// The thread's out-of-reach error says so for the core.
	if err := Probe(ctx, shared.home, "thr-2"); !errors.Is(err, harness.ErrOutOfReach) {
		t.Fatalf("probe: %v", err)
	}
}

// Codex reads a running turn as interrupted without an end time.
func TestQueueDetailOnlyAfterAnInterruptedTurn(t *testing.T) {
	s, p := embeddedServer(t, "thr-1", time.Minute)
	tg := target(s.home, "thr-1")
	cases := []struct {
		turn   map[string]any
		detail string
	}{
		{map[string]any{"id": "turn-1", "status": "interrupted", "completedAt": 1793332807}, afterInterrupt},
		{map[string]any{"id": "turn-1", "status": "completed", "completedAt": 1793332807}, ""},
		{map[string]any{"id": "turn-1", "status": "interrupted"}, ""},
		{nil, ""},
	}
	for i, c := range cases {
		s.set(func(s *appServer) { s.turn = c.turn })
		page, err := p.Tail(context.Background(), tg, harness.ConversationQuery{Limit: 5})
		if err != nil || page.Queue == nil {
			t.Fatalf("case %d: %v %+v", i, err, page)
		}
		if page.Queue.Detail != c.detail || page.Queue.Pending != embeddedQueue.Pending || page.Queue.Note != embeddedQueue.Note {
			t.Errorf("case %d: queue = %+v, want detail %q", i, page.Queue, c.detail)
		}
	}
	if embeddedQueue.Detail != "" {
		t.Fatal("the shared words carry a detail")
	}
}
