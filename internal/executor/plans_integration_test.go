package executor_test

import (
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Synthetic ACP over the real detached host and driver: >2 KiB survives
// compaction, import and activity eviction. Two copies make one revision;
// terminal success leaves the reported statuses alone. Only the result pushes.
func TestHostedPlanEndToEnd(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:plan-bounded fake:report")
	d := e.wait(tk, "completed with plan", func(d service.TaskDetail) bool {
		// The report comes through MCP, independently of ACP updates. The
		// imported turn end fences all of those updates, including eviction.
		return d.State == task.Completed && d.LatestPlan != nil && len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
	})
	p := d.LatestPlan
	b, err := json.Marshal(p)
	if err != nil || len(b) > 16<<10 || p.Total != 75 || p.Completed != 25 || p.InProgress != 25 || p.Revision != 1 || p.Omitted != 75-len(p.Entries) || p.Entries[1].Status != "in_progress" {
		t.Fatalf("plan (%d bytes): %+v %v", len(b), p, err)
	}
	if kinds(e.notices()) != "result" {
		t.Fatal(e.notices())
	}
	// Check the retained ledger ring, not just the detail's 20-line tail.
	lines, err := e.store.AttemptLines(e.ctx, d.Attempts[0].ID, 0)
	if err != nil || len(lines) != task.ActivityRetention {
		t.Fatalf("retained activity: %d lines, %v", len(lines), err)
	}
	for _, line := range lines {
		if line.Text == "plan updated" {
			t.Fatal("plan fixture did not leave the activity ring")
		}
	}
}
