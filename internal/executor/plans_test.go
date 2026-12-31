package executor

import (
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	planview "github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/task"
)

func TestPlanJournalObservation(t *testing.T) {
	p := planview.Bound([]planview.Item{{Content: "Check the task", Status: "pending", Priority: "medium"}})
	for _, v := range []any{
		map[string]any{"kind": "plan", "plan": p},
		map[string]any{"kind": "plan", "raw": json.RawMessage(`{"entries":[{"content":"Check the task","status":"pending","priority":"medium"}]}`)},
	} {
		data, _ := json.Marshal(v)
		o, ok, err := observe(plugins, host.Record{Type: host.RecActivity, Turn: 4, Seq: 22, At: "2026-10-31T00:00:00Z", Data: data})
		if err != nil || !ok || o.Plan == nil || !planview.Same(*o.Plan, p) || o.Kind != task.ObsNote || o.Turn != 4 || o.Seq != 22 || len(o.Entry) == 0 {
			t.Fatal(o, ok, err)
		}
	}
}
