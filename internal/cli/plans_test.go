package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestPlanTaskShow(t *testing.T) {
	t.Parallel()
	p := plan.Bound([]plan.Item{{Content: "Check\n\x1b[31mstorage", Status: "pending", Priority: "high"}})
	p.Omitted = 1
	p.Total = 2
	p.Entries[0].TextCut = 20
	p.Unavailable = true
	p.Diagnostic = "Plan update is invalid."
	var b bytes.Buffer
	showTask(&b, service.TaskDetail{Task: service.Task{ID: "task_plan", State: task.Completed, LatestPlan: &p}})
	s := b.String()
	for _, want := range []string{"last reported plan", "0/2 steps completed", "pending [high]", "20 bytes cut", "1 entries omitted", "Unavailable:"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in %s", want, s)
		}
	}
	if strings.Contains(s, "\x1b") {
		t.Fatalf("untrusted escape in %q", s)
	}
	for _, p := range []plan.Snapshot{plan.Invalid(), plan.Bound(nil)} {
		b.Reset()
		showTask(&b, service.TaskDetail{Task: service.Task{ID: "task_plan", State: task.Working, LatestPlan: &p}})
		if strings.Contains(b.String(), "0/0") {
			t.Fatal("empty or unavailable plan shown as completion", b.String())
		}
		want := "No steps."
		if p.Unavailable {
			want = "Unavailable:"
		}
		if !strings.Contains(b.String(), want) {
			t.Fatal(b.String())
		}
	}

}
