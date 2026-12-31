package executor_test

import (
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Two reads of a task at rest must show the same progress. The task's usage
// answer carries its read time; when progress kept it, a task that left
// the work the driver steps (a final state other than the one waited for)
// never failed its wait and the package timed out instead (as
// TestPurgeRefusesWhatTheListWouldNotOffer did in a full run).
//
// The reads are made only at rest, an event and not a time: the task is
// completed, every attempt has ended (a report ends the task before its
// turn ends, and the turn's end is real progress), and the ledger has
// imported the host's journal to its head, so no record waits to change
// the view.
func TestProgressIsStableWithoutAStep(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report please")
	dir := e.hostDir(tk)
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "the task at rest", func(d service.TaskDetail) bool {
		if d.State != task.Completed || len(d.Attempts) == 0 {
			return false
		}
		for _, a := range d.Attempts {
			if a.Phase != task.PhaseEnded {
				return false
			}
		}
		rs := records(dir)
		s, err := e.store.Session(e.ctx, c.SessionID)
		return err == nil && len(rs) > 0 && s.JournalCursor == rs[len(rs)-1].Seq
	})
	first, second := e.task(tk.ID), e.task(tk.ID)
	if first.Usage == nil {
		t.Fatal("the task view has no usage answer: this test no longer covers its read time")
	}
	if a, b := e.taskState(first), e.taskState(second); a != b {
		t.Fatalf("two reads of a task at rest differ:\n%s\n%s", a, b)
	}
}
