package acp_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
)

func toolFrame(kind, id, status string) json.RawMessage {
	u := map[string]any{"sessionUpdate": kind, "toolCallId": id, "title": "cmd " + id, "kind": "execute"}
	if status != "" {
		u["status"] = status
	}
	b, _ := json.Marshal(map[string]any{"sessionId": "s", "update": u})
	return b
}

func items(o *acp.OpenCalls) string {
	s := ""
	for _, it := range o.Background() {
		s += it.ID
		if it.Ended {
			s += "(ended)"
		}
		s += " "
	}
	return s
}

func TestOpenToolCallsAtTheTurnEnd(t *testing.T) {
	o := acp.NewOpenCalls(64)
	now := time.Unix(100, 0)
	n := func(kind, id, status string) bool {
		return o.Notify(acp.MethodSessionUpdate, toolFrame(kind, id, status), now)
	}
	n("tool_call", "a", "in_progress")
	n("tool_call", "b", "") // no status: pending
	n("tool_call", "early", "pending")
	n("tool_call_update", "early", "completed")
	n("tool_call", "stale", "in_progress")
	n("tool_call_update", "b", "") // no status keeps it open
	if got := items(o); got != "" {
		t.Fatalf("before the turn end: %q", got)
	}
	if !o.TurnEnded() {
		t.Fatal("the turn end did not change the items")
	}
	if got := items(o); got != "a b stale " {
		t.Fatalf("items = %q", got)
	}
	if bg := o.Background(); bg[0].Title != "cmd a" || bg[0].Kind != "execute" || !bg[0].Since.Equal(now) {
		t.Fatalf("item = %+v", bg[0])
	}
	if !n("tool_call_update", "a", "completed") || !n("tool_call_update", "b", "cancelled") {
		t.Fatal("a final status did not end the items")
	}
	if n("tool_call_update", "a", "failed") {
		t.Fatal("a second final status changed the items")
	}
	if got := items(o); got != "a(ended) b(ended) stale " {
		t.Fatalf("after the ends: %q", got)
	}
	if !o.TurnEnded() || items(o) != "stale " {
		t.Fatalf("the next turn end: %q", items(o))
	}
	if o.TurnEnded() {
		t.Fatal("an unchanged turn end changed the items")
	}
	if o.Notify("session/request_permission", toolFrame("tool_call", "x", "in_progress"), now) {
		t.Fatal("another method changed the items")
	}
}

// An update of an id never created, an update after a call's final status,
// and an unknown status.
func TestOpenToolCallsFoldValidTransitions(t *testing.T) {
	o := acp.NewOpenCalls(64)
	now := time.Unix(100, 0)
	n := func(kind, id, status string) {
		o.Notify(acp.MethodSessionUpdate, toolFrame(kind, id, status), now)
	}
	n("tool_call_update", "orphan", "in_progress") // unknown id
	n("tool_call", "done", "in_progress")
	n("tool_call_update", "done", "completed")
	n("tool_call_update", "done", "in_progress") // out of order, after the end
	n("tool_call", "done", "in_progress")        // a second creation of an ended id
	n("tool_call", "live", "in_progress")
	n("tool_call_update", "live", "paused") // unknown status
	n("tool_call", "odd", "paused")         // a creation with an unknown status
	o.TurnEnded()
	if got := items(o); got != "live " {
		t.Fatalf("items = %q", got)
	}
	n("tool_call_update", "live", "weird")
	if got := items(o); got != "live " {
		t.Fatalf("an unknown status after the turn: %q", got)
	}
}

func TestOpenToolCallsCutIsKept(t *testing.T) {
	o := acp.NewOpenCalls(4)
	now := time.Unix(100, 0)
	for i := range 6 {
		o.Notify(acp.MethodSessionUpdate, toolFrame("tool_call", fmt.Sprint(i), "in_progress"), now)
	}
	o.TurnEnded()
	if got := items(o); got != "2 3 4 5 " || o.Cut() != 2 {
		t.Fatalf("items %q, cut %d", got, o.Cut())
	}
	for i := 2; i < 6; i++ {
		o.Notify(acp.MethodSessionUpdate, toolFrame("tool_call_update", fmt.Sprint(i), "completed"), now)
	}
	o.Notify(acp.MethodSessionUpdate, toolFrame("tool_call_update", "0", "completed"), now) // a cut call's end: unknown id
	o.TurnEnded()
	if o.Background() != nil || o.Cut() != 2 {
		t.Fatalf("items %q, cut %d", items(o), o.Cut())
	}
	// A cut of a call that is an item takes it out of the items.
	o = acp.NewOpenCalls(1)
	o.Notify(acp.MethodSessionUpdate, toolFrame("tool_call", "a", "in_progress"), now)
	o.TurnEnded()
	if !o.Notify(acp.MethodSessionUpdate, toolFrame("tool_call", "b", "in_progress"), now) || o.Background() != nil || o.Cut() != 1 {
		t.Fatalf("items %q, cut %d", items(o), o.Cut())
	}
}
