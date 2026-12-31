package mcp

import (
	"context"
	"io"
	"testing"

	"github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestPlanTaskTool(t *testing.T) {
	t.Parallel()
	store, svc, tk := taskReadAt(t)
	ctx := context.Background()
	c, _ := store.Context(ctx, tk.ContextID)
	if _, err := store.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	p := plan.Bound([]plan.Item{{Content: "Read storage", Status: "in_progress", Priority: "medium"}})
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, {Kind: task.ObsNote, Turn: 1, Seq: 2, Plan: &p}}); err != nil {
		t.Fatal(err)
	}
	peer := peerOf(t, AgentService(svc), Explicit("orig"), io.Discard, func(context.Context, service.MCPRequest) error { return nil })
	for _, full := range []bool{false, true} {
		v := ok(t, use(t, peer, "task", map[string]any{"taskId": tk.ID, "detail": full}, nil))
		latest, ok := v["latestPlan"].(map[string]any)
		if !ok || latest["total"] != float64(1) || latest["entries"].([]any)[0].(map[string]any)["content"] != "Read storage" {
			t.Fatal(v)
		}
	}
}
