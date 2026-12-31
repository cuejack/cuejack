package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/task"
)

// A refused prompt whose session still held a wake: the task works until
// the host clears the wake, then waits no-report. The one idle notice, its
// digest entry and the task read keep the refusal with its message; the
// task read, its list line, its branch row and a paired machine's snapshot
// of it carry refused.
func TestRefusedWaitEndKeepsTheRefusal(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, store, tk)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	wake := task.Wake{Kind: "shell", Label: "make test", Since: stamp}
	ses.add(task.Observation{Kind: task.ObsWakes, Wakes: &task.ObservedWakes{Cycle: task.CycleRunning, CycleAt: stamp}},
		task.Observation{Kind: task.ObsWakes, Wakes: &task.ObservedWakes{Wakes: []task.Wake{wake}, Cycle: task.CycleRunning, CycleAt: stamp}},
		task.Observation{Kind: task.ObsTurnEnd, StopReason: "refusal"},
		task.Observation{Kind: task.ObsIdle, AttemptID: ses.att, Refused: true, HarnessError: "Flagged."})
	if d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "o"}); err != nil || d.State != task.Working {
		t.Fatalf("held: %+v %v", d.Task, err)
	}
	ses.add(task.Observation{Kind: task.ObsWakes, Wakes: &task.ObservedWakes{Reason: "the adapter exited"}})
	want := "The provider refused the turn, and the turn ended without a report. Provider message: Flagged. " +
		"Its background work cannot wake it: the adapter exited. " + task.IdleMessage
	ns, err := store.Notices(ctx, "o", nil)
	if err != nil {
		t.Fatal(err)
	}
	var idle []task.Notice
	for _, n := range ns {
		if n.Kind == task.NoticeIdle && n.TaskID == tk.ID {
			idle = append(idle, n)
		}
	}
	if len(idle) != 1 || idle[0].Detail != want {
		t.Fatalf("idle notices = %+v", idle)
	}
	if text := delivery.Tools(nil).Text(task.Digest{Notices: idle}); !strings.Contains(text, want) {
		t.Fatalf("digest:\n%s", text)
	}
	d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "o"})
	if err != nil || d.Reason != task.ReasonNoReport || !d.Refused || d.ReasonDetail != want {
		t.Fatalf("read: %v %q %v %q", err, d.Reason, d.Refused, d.ReasonDetail)
	}
	page, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "o"})
	if err != nil || len(page.Tasks) != 1 || !page.Tasks[0].Refused {
		t.Fatalf("list: %+v %v", page.Tasks, err)
	}
	if bt := taskIn(branchesOf(t, svc, "o"), tk.ID); !bt.Refused || bt.Reason != task.ReasonNoReport {
		t.Fatalf("branch row = %+v", bt)
	}
	raw, err := json.Marshal(snapshot(d))
	if err != nil {
		t.Fatal(err)
	}
	if r := remoteDetail(task.RemoteTask{Detail: raw}, "b", nil); !r.Refused || r.Reason != task.ReasonNoReport {
		t.Fatalf("remote = %+v", r.Task)
	}
}
