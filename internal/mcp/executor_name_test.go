package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

func TestTaskOutputsCarryTheExecutorNickname(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	ctx := context.Background()
	p := originatorPeer(t, dir, Explicit("me"))
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "first task"}, nil))
	taskID, contextID := d["taskId"].(string), d["contextId"].(string)
	agents, _, err := store.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var handle string
	for _, a := range agents {
		if a.Kind == task.KindExecutor && a.NativeKey == contextID {
			handle = a.Handle
		}
	}
	if handle == "" {
		t.Fatalf("no executor of %s in %+v", contextID, agents)
	}
	nick := task.Nickname(handle)
	// A fix round in the same context goes to the same executor.
	fix := ok(t, use(t, p, "delegate", map[string]any{"contextId": contextID, "brief": "fix round"}, nil))
	r := use(t, p, "tasks", map[string]any{}, nil)
	list := ok(t, r)["tasks"].([]any)
	if len(list) != 2 {
		t.Fatalf("tasks = %v", list)
	}
	for _, v := range list {
		if l := v.(map[string]any); l["executor"] != nick || l["profile"] != "fake" {
			t.Fatalf("task line = %v, want executor %q", l, nick)
		}
	}
	if strings.Contains(r.Text, handle) {
		t.Fatalf("tasks shows the handle: %s", r.Text)
	}
	for _, id := range []string{taskID, fix["taskId"].(string)} {
		if detail := ok(t, use(t, p, "task", map[string]any{"taskId": id}, nil)); detail["executor"] != nick || detail["profile"] != "fake" {
			t.Fatalf("task = %v, want executor %q", detail, nick)
		}
	}
	// A notice about the task: an approval the executor asks for.
	c, _ := store.Context(ctx, contextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	notices := ok(t, use(t, p, "notices", map[string]any{"waitSeconds": 1}, nil))["notices"].([]any)
	if len(notices) != 1 {
		t.Fatalf("notices = %v", notices)
	}
	if n := notices[0].(map[string]any); n["kind"] != "approval" || n["taskId"] != taskID || n["executor"] != nick || n["profile"] != "fake" {
		t.Fatalf("notice = %v, want executor %q", n, nick)
	}
	// The nickname is no address: nothing resolves by it.
	if r := use(t, p, "send", map[string]any{"to": nick, "text": "hello"}, nil); !r.IsError {
		t.Fatalf("send to a nickname = %s", r.Text)
	}
}
