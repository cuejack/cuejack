package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func storedItem(turn string, item map[string]any) map[string]any {
	return map[string]any{"turnId": turn, "item": item, "startedAtMs": 1791348107839, "completedAtMs": 1791348108839}
}

func agentItem(id, text string) map[string]any {
	return map[string]any{"type": "agentMessage", "id": id, "text": text}
}

func shown(items []harness.ConversationItem) []string {
	var out []string
	for _, it := range items {
		if it.Tool != nil {
			out = append(out, fmt.Sprintf("tool:%s:%s:%s:%v", it.Tool.Name, it.Tool.Summary, it.Tool.Status, it.Tool.Error))
			continue
		}
		out = append(out, it.Kind+":"+it.Text)
	}
	return out
}

func TestConversationReadsStoredItems(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-2", "status": "inProgress"}
		s.status, s.flags = "active", nil
		s.stored = []map[string]any{
			storedItem("turn-1", map[string]any{"type": "userMessage", "id": "u1", "clientId": "in_1",
				"content": []any{map[string]any{"type": "text", "text": "hello"}, map[string]any{"type": "image", "url": "x"}}}),
			storedItem("turn-1", map[string]any{"type": "reasoning", "id": "r1", "summary": []string{"thinking"}}),
			storedItem("turn-1", map[string]any{"type": "commandExecution", "id": "c1", "command": "ls", "cwd": "/w", "status": "failed",
				"aggregatedOutput": "nope", "exitCode": 2, "commandActions": []any{}}),
			storedItem("turn-1", map[string]any{"type": "mcpToolCall", "id": "m1", "server": "cuejack", "tool": "task", "status": "completed",
				"arguments": map[string]any{"id": "t1"}, "result": map[string]any{"content": []any{}}}),
			storedItem("turn-1", map[string]any{"type": "contextCompaction", "id": "k1"}),
			storedItem("turn-2", agentItem("a1", "answer")),
		}
	})
	tg := target(s.home, "thr-1")
	q := harness.ConversationQuery{Limit: 60}
	p, err := Plugin{}.Tail(context.Background(), tg, q)
	if err != nil || p.Unavailable != "" {
		t.Fatalf("tail: %v %q", err, p.Unavailable)
	}
	want := "[user:hello\n[image] thinking:thinking tool:command:ls:failed:true tool:cuejack · task:{\"id\":\"t1\"}:completed:false note:The context was compacted. agent:answer]"
	if got := fmt.Sprint(shown(p.Items)); got != want {
		t.Fatalf("items\n got %s\nwant %s", got, want)
	}
	if p.Items[0].Input != nil || p.Turn == nil || p.Turn.ID != "turn-2" || !p.Turn.Running || p.Poll != conversationPoll || p.Before != "" {
		t.Fatalf("page = %+v", p)
	}
	for i := 1; i < len(p.Items); i++ {
		if p.Items[i].Order <= p.Items[i-1].Order {
			t.Fatalf("orders do not grow: %v", p.Items)
		}
	}
	d, ok, err := Plugin{}.Item(context.Background(), tg, q, p.Items[2].ID)
	if err != nil || !ok || d.Input != "ls\n(in /w)" || string(d.Args) != `{"command":"ls","cwd":"/w"}` || d.Output != "nope\n(exit code 2)" {
		t.Fatalf("detail = %+v %v %v", d, ok, err)
	}
	if _, ok, _ := (Plugin{}).Item(context.Background(), tg, q, p.Items[0].ID); ok {
		t.Error("a user item has detail")
	}
	// A command as a list stays one: its words joined are not the command.
	list := codexItem{Type: "commandExecution", ID: "c", Command: json.RawMessage(`["echo","a b"]`), Cwd: "/w"}
	if d := convert(itemEntry{decoded: list, decodedOK: true}, 0).Tool; string(d.Args) != `{"command":["echo","a b"],"cwd":"/w"}` || d.Input != "echo a b\n(in /w)" {
		t.Errorf("list = %s, %q", d.Args, d.Input)
	}
	// Waiting on its user.
	s.set(func(s *appServer) { s.flags = []string{"waitingOnApproval"} })
	if p, _ := (Plugin{}).Tail(context.Background(), tg, q); !p.WaitingOnUser {
		t.Error("active flags are not waiting on the user")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, params := range s.itemsParams {
		if params["sortDirection"] != "desc" {
			t.Errorf("items/list params %v", params)
		}
	}
	if n := s.calls["thread/read with turns"]; n != 0 {
		t.Errorf("thread/read with turns %d times", n)
	}
}

func TestConversationPagesOlderItems(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-1", "status": "completed"}
		for i := range 130 {
			s.stored = append(s.stored, storedItem("turn-1", agentItem("a"+strconv.Itoa(i), "m"+strconv.Itoa(i))))
		}
	})
	tg := target(s.home, "thr-1")
	q := harness.ConversationQuery{Limit: 60}
	p, err := Plugin{}.Tail(context.Background(), tg, q)
	if err != nil || len(p.Items) != 60 || p.Items[59].Text != "m129" || p.Before == "" || p.Poll != conversationPoll {
		t.Fatalf("tail: %v %d %q", err, len(p.Items), p.Before)
	}
	all := p.Items
	for p.Before != "" {
		q.Cursor = p.Before
		p, err = Plugin{}.Before(context.Background(), tg, q)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Items) > 0 && p.Items[len(p.Items)-1].Order >= all[0].Order {
			t.Fatalf("an older page is not older: %d >= %d", p.Items[len(p.Items)-1].Order, all[0].Order)
		}
		all = append(p.Items, all...)
	}
	if len(all) != 130 {
		t.Fatalf("all = %d", len(all))
	}
	for i, it := range all {
		if it.Text != "m"+strconv.Itoa(i) {
			t.Fatalf("item %d = %q", i, it.Text)
		}
	}
}

func TestConversationLiveUpsertsAndGaps(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-1", "status": "completed"}
		s.stored = []map[string]any{storedItem("turn-1", agentItem("a0", "first"))}
	})
	tg := target(s.home, "thr-1")
	q := harness.ConversationQuery{Limit: 60}
	p, _ := Plugin{}.Tail(context.Background(), tg, q)
	q.Cursor = p.After
	live, err := Plugin{}.After(context.Background(), tg, q)
	if err != nil || len(live.Items) != 0 || live.Reset || live.After != p.After {
		t.Fatalf("nothing new = %v %v %+v", err, shown(live.Items), live)
	}
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-2", "status": "inProgress"}
		s.stored = append(s.stored, storedItem("turn-2", map[string]any{"type": "userMessage", "id": "u1", "clientId": "inp_00000000000000000000000000000009",
			"content": []any{map[string]any{"type": "text", "text": "[From the user, through Cuejack]\n\nhi"}}}),
			storedItem("turn-2", agentItem("a1", "second")))
	})
	live, err = Plugin{}.After(context.Background(), tg, q)
	if err != nil || fmt.Sprint(shown(live.Items)) != "[user:hi agent:second]" || live.Reset {
		t.Fatalf("live = %v %v", err, shown(live.Items))
	}
	if live.Items[0].Order <= p.Items[0].Order || live.Items[0].Input == nil || live.Items[0].Input.ID != "inp_00000000000000000000000000000009" || !live.Turn.Running {
		t.Fatalf("live items = %+v", live.Items)
	}
	// More than a live read holds: the known item is not among the newest,
	// so the page is a fresh tail.
	q.Cursor = live.After
	s.set(func(s *appServer) {
		for i := range 25 {
			s.stored = append(s.stored, storedItem("turn-2", agentItem("b"+strconv.Itoa(i), "n"+strconv.Itoa(i))))
		}
	})
	gap, err := Plugin{}.After(context.Background(), tg, q)
	if err != nil || !gap.Reset || len(gap.Items) != 28 || gap.Items[27].Text != "n24" {
		t.Fatalf("gap = %v %v %d", err, gap.Reset, len(gap.Items))
	}
}

func TestConversationUnavailableThreads(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.legacy = true })
	tg := target(s.home, "thr-1")
	q := harness.ConversationQuery{Limit: 60}
	p, err := Plugin{}.Tail(context.Background(), tg, q)
	if err != nil || p.Unavailable != legacyThread || len(p.Items) != 0 {
		t.Fatalf("legacy = %v %q", err, p.Unavailable)
	}
	// No itemsView: full fallback: no thread/read asks for turns.
	s.mu.Lock()
	reads, full := s.calls["thread/items/list"], s.calls["thread/read with turns"]
	s.mu.Unlock()
	if reads != 1 || full != 0 {
		t.Errorf("items/list read %d times, thread/read with turns %d times", reads, full)
	}
	// Without a shared app-server and without codex nothing reads it.
	if p, _ := (Plugin{}).Tail(context.Background(), target("/tmp/cj-no-such-home", "thr-1"), q); p.Unavailable != noReader {
		t.Fatalf("a home without an app-server: %q", p.Unavailable)
	}
}

// Codex keeps no item for request_user_input (a server request only).
func TestConversationToolNames(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-1", "status": "completed"}
		s.status, s.flags = "idle", nil
		s.stored = []map[string]any{
			storedItem("turn-1", map[string]any{"type": "mcpToolCall", "id": "m1", "server": "chrome-devtools", "tool": "take_snapshot",
				"status": "completed", "arguments": map[string]any{}, "result": map[string]any{"content": []any{}}}),
			storedItem("turn-1", map[string]any{"type": "dynamicToolCall", "id": "d1", "tool": "request_user_input", "status": "completed",
				"arguments": map[string]any{"questions": []any{map[string]any{"id": "q", "question": "Go?"}}}, "success": true}),
		}
	})
	p, err := Plugin{}.Tail(context.Background(), target(s.home, "thr-1"), harness.ConversationQuery{Limit: 60})
	if err != nil || len(p.Items) != 2 {
		t.Fatalf("tail: %v %+v", err, p)
	}
	if got := p.Items[0].Tool.Name + "|" + p.Items[1].Tool.Name; got != "chrome-devtools · take_snapshot|request_user_input" {
		t.Fatalf("names %s", got)
	}
	for _, it := range p.Items {
		if it.Tool.Questions != nil {
			t.Fatalf("questions on %+v", it.Tool)
		}
	}
}
