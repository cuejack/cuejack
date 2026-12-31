package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// An executor's question reaches its originator as a notice; task shows
// it with its form, respond checks content against the form, a URL
// question's accept is the owner's, and the tool text says so.
func TestQuestionTools(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	descs := map[string]string{}
	for _, v := range call(t, p, "tools/list", nil)["tools"].([]any) {
		tool := v.(map[string]any)
		descs[tool["name"].(string)] = tool["description"].(string)
	}
	if desc := fmt.Sprint(call(t, p, "tools/list", nil)); !strings.Contains(desc, "Only the owner accepts a question to open a link.") ||
		!strings.Contains(descs["respond"], "task shows the request ids, options and form fields.") ||
		!strings.Contains(desc, "The executor gets no reason; to steer it, accept with a note.") {
		t.Fatal(descs["respond"])
	}
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "ask me", "worktree": false}, nil))
	taskID, contextID := d["taskId"].(string), d["contextId"].(string)
	c, _ := store.Context(context.Background(), contextID)
	store.SetIncarnation(context.Background(), c.SessionID, "inc_test")
	a, err := store.NextAttempt(context.Background(), c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	form, _ := json.Marshal(map[string]any{"mode": "form", "requestedSchema": map[string]any{"type": "object", "required": []string{"color"},
		"properties": map[string]any{"color": map[string]any{"type": "string", "title": "Color", "enum": []string{"red", "blue"}}}}})
	if err := store.Import(context.Background(), c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?", Request: form}},
		{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_2", Mode: "url", Message: "Sign in", URL: "https://example.invalid/"}},
	}); err != nil {
		t.Fatal(err)
	}
	digest := ok(t, use(t, p, "notices", map[string]any{"waitSeconds": 1}, nil))["notices"].([]any)
	if len(digest) != 2 {
		t.Fatalf("notices = %v", digest)
	}
	n := digest[0].(map[string]any)
	formID := n["questionId"].(string)
	if n["kind"] != "question" || n["summary"] != "Which color?" || n["next"] != delivery.Next(task.NoticeQuestion) {
		t.Fatalf("notice = %v", n)
	}
	url := digest[1].(map[string]any)
	if !strings.Contains(url["detail"].(string), "open a link") || url["next"] != nil {
		t.Fatalf("url notice = %v", url)
	}
	if l := ok(t, use(t, p, "tasks", nil, nil))["tasks"].([]any)[0].(map[string]any); l["taskId"] != taskID || l["reason"] != task.ReasonQuestion || l["questionId"] != formID {
		t.Fatalf("tasks line = %v", l)
	}
	// tasks with reason question finds it; task shows the first one with
	// its form, without the executor's raw request.
	if l := ok(t, use(t, p, "tasks", map[string]any{"reason": task.ReasonQuestion}, nil))["tasks"].([]any); len(l) != 1 ||
		l[0].(map[string]any)["questionId"] != formID {
		t.Fatalf("tasks by reason = %v", l)
	}
	read := ok(t, use(t, p, "task", map[string]any{"taskId": taskID}, nil))
	full, _ := read["question"].(map[string]any)
	if read["questionId"] != formID || full["questionId"] != formID {
		t.Fatalf("task question = %v", read)
	}
	fields, _ := full["fields"].([]any)
	if len(fields) != 1 || fields[0].(map[string]any)["hint"] != `one of: "red", "blue"` || full["request"] != nil {
		t.Fatalf("question = %v", full)
	}
	bad := use(t, p, "respond", map[string]any{"questionId": formID, "content": map[string]any{"color": "green"}, "reason": "x"}, nil)
	fails(t, bad, service.InvalidArgument)
	if !strings.Contains(bad.Text, `"green" is not a choice`) {
		t.Fatal(bad.Text)
	}
	// A recorded answer the host has not taken reads as delivering, never
	// pending.
	if got := ok(t, use(t, p, "respond", map[string]any{"questionId": formID, "content": map[string]any{"color": "red"}, "reason": "the brief says red"}, nil)); got["action"] != "accept" ||
		got["state"] == "pending" || got["state"] != service.QuestionDelivering && got["state"] != "answered" {
		t.Fatalf("answer = %v", got)
	}
	fails(t, use(t, p, "respond", map[string]any{"questionId": formID, "optionId": "allow", "reason": "an approval's"}, nil), service.InvalidArgument)
	// The answered form leaves the URL question as the one task shows.
	urlID := url["questionId"].(string)
	if read := ok(t, use(t, p, "task", map[string]any{"taskId": taskID}, nil)); read["question"].(map[string]any)["questionId"] != urlID {
		t.Fatalf("task after respond = %v", read)
	}
	refused := use(t, p, "respond", map[string]any{"questionId": urlID, "reason": "go"}, nil)
	fails(t, refused, service.PermissionDenied)
	if got := ok(t, use(t, p, "respond", map[string]any{"questionId": urlID, "escalate": true, "reason": "needs the owner's browser"}, nil)); got["escalated"] != true {
		t.Fatalf("escalate = %v", got)
	}
}

// The tasks result names the question of a no-report task, a form of its
// ended turn, with what to do.
func TestNoReportTaskLineNamesItsQuestion(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "ask me", "worktree": false}, nil))
	c, _ := store.Context(context.Background(), d["contextId"].(string))
	store.SetIncarnation(context.Background(), c.SessionID, "inc_test")
	a, err := store.NextAttempt(context.Background(), c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if err := store.Import(context.Background(), c.SessionID, 0, 4, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which?", Request: json.RawMessage(`{}`)}},
		{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"}, {Kind: task.ObsIdle, Turn: 1, AttemptID: a.ID}}); err != nil {
		t.Fatal(err)
	}
	l := ok(t, use(t, p, "tasks", nil, nil))["tasks"].([]any)[0].(map[string]any)
	if l["reason"] != task.ReasonNoReport || l["questionId"] == nil || !strings.Contains(l["next"].(string), "A question of the task waits") {
		t.Fatalf("tasks line = %v", l)
	}
}

// A form question can outlive its task: after the executor reported, task
// still shows the question with its form, and tasks finds the task by reason
// question and in the open list, with what to do.
func TestCompletedTaskShowsItsPendingQuestion(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "ask me", "worktree": false}, nil))
	taskID := d["taskId"].(string)
	c, _ := store.Context(context.Background(), d["contextId"].(string))
	store.SetIncarnation(context.Background(), c.SessionID, "inc_test")
	a, err := store.NextAttempt(context.Background(), c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	form, _ := json.Marshal(map[string]any{"mode": "form", "requestedSchema": map[string]any{"type": "object",
		"properties": map[string]any{"color": map[string]any{"type": "string"}}}})
	if err := store.Import(context.Background(), c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?", Request: form}},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}}); err != nil {
		t.Fatal(err)
	}
	read := ok(t, use(t, p, "task", map[string]any{"taskId": taskID}, nil))
	q, _ := read["question"].(map[string]any)
	if read["state"] != task.Completed || q == nil || read["questionId"] != q["questionId"] || q["fields"] == nil {
		t.Fatalf("task = %v", read)
	}
	// accept with close keeps the context while the form waits, and says why.
	kept := ok(t, use(t, p, "accept", map[string]any{"taskIds": []string{taskID}, "close": true}, nil))
	if cs := kept["contexts"].([]any); len(cs) != 1 || cs[0].(map[string]any)["closed"] != false ||
		fmt.Sprint(cs[0].(map[string]any)["openTaskIds"]) != "["+taskID+"]" || !strings.Contains(fmt.Sprint(cs[0].(map[string]any)["next"]), "a request that waits for you") {
		t.Fatalf("accept with close while a form waits = %v", kept)
	}
	if c, _ := store.Context(context.Background(), d["contextId"].(string)); c.Closed {
		t.Fatal("the context closed while its form waits")
	}
	for _, args := range []map[string]any{{"reason": task.ReasonQuestion}, nil} {
		l := ok(t, use(t, p, "tasks", args, nil))["tasks"].([]any)
		if len(l) != 1 || l[0].(map[string]any)["questionId"] != q["questionId"] || l[0].(map[string]any)["next"] != delivery.Next(task.NoticeQuestion) {
			t.Fatalf("tasks %v = %v", args, l)
		}
	}
	if got := ok(t, use(t, p, "respond", map[string]any{"questionId": q["questionId"], "content": map[string]any{"color": "red"}, "reason": "brief"}, nil)); got["action"] != "accept" {
		t.Fatalf("respond = %v", got)
	}
	if l := ok(t, use(t, p, "tasks", nil, nil))["tasks"].([]any); len(l) != 0 {
		t.Fatalf("tasks after respond = %v", l)
	}
	// Answered, it closes.
	done := ok(t, use(t, p, "accept", map[string]any{"taskIds": []string{taskID}, "close": true}, nil))
	if cs := done["contexts"].([]any); len(cs) != 1 || cs[0].(map[string]any)["closed"] != true {
		t.Fatalf("accept with close after the answer = %v", done)
	}
}
