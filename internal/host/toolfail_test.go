package host

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
)

func toolUpdate(t *testing.T, kind, id, status, text string) acp.Update {
	t.Helper()
	m := map[string]any{"sessionUpdate": kind, "toolCallId": id, "status": status}
	if text != "" {
		m["content"] = []any{map[string]any{"type": "content", "content": acp.TextBlock(text)}}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return acp.Update{Kind: kind, Raw: raw}
}

func TestToolFailureCounts(t *testing.T) {
	t.Parallel()
	var c compactor
	c.add(1, toolUpdate(t, "tool_call", "a", "pending", ""))
	c.add(1, toolUpdate(t, "tool_call_update", "a", "failed", "\n spawn\x07 failed\nmore"))
	c.add(1, toolUpdate(t, "tool_call", "b", "in_progress", ""))
	if n := c.toolFailure(1); n != 0 {
		t.Fatalf("a running call counted as failed: %d", n)
	}
	c.add(1, toolUpdate(t, "tool_call_update", "b", "failed", "other"))
	if n := c.toolFailure(1); n != 2 {
		t.Fatalf("toolFailure = %d", n)
	}
	if n := c.toolFailure(2); n != 0 {
		t.Fatal("another turn's calls counted")
	}
	c.add(2, toolUpdate(t, "tool_call", "c", "failed", ""))
	c.add(2, toolUpdate(t, "tool_call", "d", "completed", ""))
	if n := c.toolFailure(2); n != 0 {
		t.Fatal("a turn with a successful call counted as failed")
	}
	c.add(3, toolUpdate(t, "agent_message_chunk", "", "", ""))
	if n := c.toolFailure(3); n != 0 {
		t.Fatal("a turn with no call counted as failed")
	}
	for i := range titleMemory + 1 {
		c.add(4, toolUpdate(t, "tool_call", fmt.Sprint(i), "failed", "x"))
	}
	if n := c.toolFailure(4); n != 0 {
		t.Fatal("calls past the turn's memory counted as all failed")
	}
}

func TestIdleRequiresCompleteCurrentTurnToolEvidence(t *testing.T) {
	t.Parallel()
	var c compactor
	c.add(1, toolUpdate(t, "tool_call", "a", "failed", ""))
	c.add(1, acp.Update{Kind: "tool_call", Raw: json.RawMessage(`{"sessionUpdate":"tool_call","status":"pending"}`)})
	if n := c.toolFailure(1); n != 0 {
		t.Fatalf("an id-less tool_call left the claim: %d", n)
	}
	c.add(2, toolUpdate(t, "tool_call", "b", "failed", ""))
	c.add(2, acp.Update{Kind: "tool_call_update", Raw: json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":`)})
	if n := c.toolFailure(2); n != 0 {
		t.Fatalf("an unreadable tool update left the claim: %d", n)
	}
	c.add(3, toolUpdate(t, "tool_call", "p", "pending", ""))
	c.add(4, toolUpdate(t, "tool_call_update", "p", "failed", ""))
	if n := c.toolFailure(4); n != 0 {
		t.Fatalf("an earlier turn's call counted: %d", n)
	}
	c.add(4, toolUpdate(t, "tool_call", "q", "failed", ""))
	if n := c.toolFailure(4); n != 1 {
		t.Fatalf("the turn's own failed call: %d", n)
	}
}
