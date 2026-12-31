package codex

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// TestThreadStatusEdges: codex-acp's thread status gives cycle edges only;
// a flag change while active and other statuses are none.
func TestThreadStatusEdges(t *testing.T) {
	var _ harness.Waker = Plugin{} // compile check
	if (Plugin{}).SessionMeta(harness.Launch{}, nil) != nil {
		t.Fatal("Codex asks for session meta")
	}
	r := Plugin{}.WakeReader()
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	status := func(s string) bool {
		b, _ := json.Marshal(map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": "session_info_update",
			"_meta": map[string]any{"codex": map[string]any{"threadStatus": json.RawMessage(s)}}}})
		now = now.Add(time.Second)
		return r.Notify("session/update", b, now)
	}
	for i, c := range []struct {
		status string
		edge   bool
		cycle  string
	}{
		{`{"type":"active","activeFlags":[]}`, true, harness.CycleRunning},
		{`{"type":"active","activeFlags":["waitingOnApproval"]}`, false, harness.CycleRunning},
		{`{"type":"systemError"}`, false, harness.CycleRunning},
		{`{"type":"idle"}`, true, harness.CycleIdle},
		{`{"type":"notLoaded"}`, false, harness.CycleIdle},
		{`{"type":"active","activeFlags":[]}`, true, harness.CycleRunning},
	} {
		if got := status(c.status); got != c.edge || r.Wakes().Cycle != c.cycle || len(r.Wakes().Wakes) != 0 {
			t.Fatalf("step %d %s: edge %v, wakes %+v", i, c.status, got, r.Wakes())
		}
		if c.edge && !r.Wakes().CycleAt.Equal(now) {
			t.Fatalf("step %d: edge at %v, want %v", i, r.Wakes().CycleAt, now)
		}
	}
	if r.Notify("session/update", json.RawMessage(`{"update":{"sessionUpdate":"agent_message_chunk"}}`), now) {
		t.Fatal("a message chunk is an edge")
	}
}
