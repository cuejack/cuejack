package rc_test

import (
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/task"
)

func TestPlanTaskView(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	phone, _ := r.device("phone")
	tk, session, _ := r.work("plan")
	items := make([]plan.Item, 12)
	for i := range items {
		items[i] = plan.Item{Content: "Review storage", Status: "in_progress", Priority: "medium"}
	}
	p := plan.Bound(items)
	r.observe(session, task.Observation{Kind: task.ObsNote, Turn: 1, Seq: r.journal[session] + 1, Plan: &p})
	var got rc.TaskView
	body := phone.expect("read plan", "task.read", `{"id":"`+tk.ID+`"}`, 200)
	if err := json.Unmarshal([]byte(body), &got); err != nil || got.LatestPlan == nil || got.LatestPlan.Entries[0].Content != "Review storage" || got.State != task.Working {
		t.Fatal(got, err)
	}
	var status rc.View
	body = phone.expect("read status plan", "status.read", ``, 200)
	if err := json.Unmarshal([]byte(body), &status); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, repo := range status.Repos {
		for _, workspace := range repo.Workspaces {
			for _, agent := range workspace.Agents {
				for _, tk := range agent.Tasks {
					if tk.TaskID == got.TaskID {
						found = true
						if tk.Plan == nil || tk.Plan.Total != 12 || len(tk.Plan.Statuses) != 8 {
							t.Fatal(tk)
						}
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("task missing from RC status")
	}

}
