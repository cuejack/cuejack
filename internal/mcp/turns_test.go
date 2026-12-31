package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestTaskViewNamesTheEndingTurn(t *testing.T) {
	t.Parallel()
	d := service.TaskDetail{Task: service.Task{ID: "task_1", State: task.Completed, Turn: task.TurnEnding},
		Attempts: []service.Attempt{{ID: "att_1", Phase: task.PhaseRunning, Note: task.TurnEnding}}}
	for _, full := range []bool{false, true} {
		b, err := json.Marshal(detail(d, false, full, false))
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Count(s, task.TurnEnding) != 1 || !strings.Contains(s, `"phase":"running","note":"`+task.TurnEnding+`"`) {
			t.Fatalf("detail %v: %s", full, s)
		}
	}
	if l := line(d.Task); l.Turn != task.TurnEnding {
		t.Fatalf("line = %+v", l)
	}
}
