package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestAnswerToAnEndedQuestionSaysHow(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "ask me", "worktree": false}, nil))
	ctx := context.Background()
	c, _ := store.Context(ctx, d["contextId"].(string))
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	form := json.RawMessage(`{"mode":"form","requestedSchema":{"type":"object","properties":{"ok":{"type":"boolean"}}}}`)
	ask := func(host string) task.Observation {
		return task.Observation{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: host, Mode: "form", Message: "OK?", Request: form}}
	}
	withdraw := func(host string) task.Observation {
		return task.Observation{Kind: task.ObsQuestionWithdrawn, Turn: 1, Question: &task.ObservedQuestion{HostID: host, By: "adapter"}}
	}
	if err := store.Import(ctx, c.SessionID, 0, 4, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, ask("que_1"), ask("que_2"), ask("que_3")}); err != nil {
		t.Fatal(err)
	}
	qs, _, err := store.Questions(ctx, "", 0, false)
	if err != nil || len(qs) != 3 {
		t.Fatalf("questions = %+v %v", qs, err)
	}
	answer := map[string]any{"questionId": qs[1].ID, "content": map[string]any{"ok": true}, "reason": "yes"}
	ok(t, use(t, p, "respond", answer, nil))
	escalate := map[string]any{"questionId": qs[2].ID, "escalate": true, "reason": "the owner knows"}
	ok(t, use(t, p, "respond", escalate, nil))
	if err := store.Import(ctx, c.SessionID, 4, 7, []task.Observation{withdraw("que_1"), withdraw("que_2"), withdraw("que_3")}); err != nil {
		t.Fatal(err)
	}
	late := use(t, p, "respond", map[string]any{"questionId": qs[0].ID, "content": map[string]any{"ok": true}, "reason": "yes"}, nil)
	fails(t, late, service.Conflict)
	if !strings.Contains(late.Text, "ended without an answer (the executor withdrew it)") {
		t.Fatal(late.Text)
	}
	if got := ok(t, use(t, p, "respond", answer, nil)); got["action"] != "accept" || got["state"] != "withdrawn" {
		t.Fatalf("repeat of the recorded answer = %v", got)
	}
	if got := ok(t, use(t, p, "respond", escalate, nil)); got["escalated"] != true || got["state"] != "withdrawn" {
		t.Fatalf("repeat of the recorded escalation = %v", got)
	}
	changed := use(t, p, "respond", map[string]any{"questionId": qs[2].ID, "escalate": true, "reason": "another reason"}, nil)
	fails(t, changed, service.Conflict)
	if !strings.Contains(changed.Text, "ended without an answer (the executor withdrew it)") {
		t.Fatal(changed.Text)
	}
}
