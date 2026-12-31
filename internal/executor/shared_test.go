package executor_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// journalLines are the timeline lines of the task's host journal, in the
// journal's order.
func (e *env) journalLines(tk service.Task) []string {
	e.t.Helper()
	var out []string
	for _, r := range records(e.hostDir(tk)) {
		line, ok, err := host.TimelineLine(r)
		if err != nil {
			e.t.Fatal(err)
		}
		if ok {
			out = append(out, line)
		}
	}
	return out
}

// ledgerLines are the task's timeline lines in the ledger, in its order.
func (e *env) ledgerLines(tk service.Task) []string {
	e.t.Helper()
	lines, err := e.store.ActivityAfter(e.ctx, task.Scope{TaskID: tk.ID}, 0, 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return out
}

func TestStreamingSessionsShareOneImport(t *testing.T) {
	if testenv.Race {
		t.Skip("the commits are counted on a quiet build; the race build runs the same path in TestStateRecordDoesNotWaitForTheTick")
	}
	e := newEnv(t)
	const sessions, window = 6, 4 * time.Second
	// 150 calls, one every 50 ms: each host syncs its lines once a second
	// for 7.5 s.
	tasks := make([]service.Task, sessions)
	for i := range tasks {
		tasks[i] = e.delegate("fake:calls=150 fake:pace=50", func(d *service.DelegateRequest) { d.Worktree = new(bool) })
	}
	cursors := func() []int64 {
		out := make([]int64, sessions)
		for i, tk := range tasks {
			c, err := e.store.Context(e.ctx, tk.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			s, err := e.store.Session(e.ctx, c.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			out[i] = s.JournalCursor
		}
		return out
	}
	e.eventually("every session streams", func() bool { return slices.Min(cursors()) >= 10 })
	before := cursors()
	m := testenv.NewWALMeter(t, filepath.Join(e.root, "tasks.db"))
	var cost testenv.WALCost
	for end := time.Now().Add(window); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		cost.Add(m.Take())
	}
	after := cursors()
	for i := range tasks {
		if after[i] <= before[i] {
			t.Errorf("session %d imported nothing in %s: cursor %d", i, window, after[i])
		}
	}
	// Each session for itself is one commit a second: 24 here. Shared, a
	// tick is one commit; the bound leaves room for a session that steps
	// beside a tick and imports for itself.
	if limit := sessions * int(window/time.Second) / 2; cost.Commits > limit || cost.Commits == 0 {
		t.Errorf("%d commits in %s for %d streaming sessions, want at most %d", cost.Commits, window, sessions, limit)
	}
	t.Logf("%d commits, %d frames in %s for %d sessions; cursors %v to %v", cost.Commits, cost.Frames, window, sessions, before, after)
	for i, tk := range tasks {
		e.wait(tk, "the turn ended", func(d service.TaskDetail) bool { return d.State == task.InputRequired })
		if got, want := e.ledgerLines(tk), e.journalLines(tk); !slices.Equal(got, want) || len(got) < 150 {
			t.Errorf("session %d: the ledger has %d lines, the journal %d, or their order differs", i, len(got), len(want))
		}
	}
}

func TestStateRecordDoesNotWaitForTheTick(t *testing.T) {
	e := newEnv(t)
	e.sharedTick = time.Hour
	e.shutdown()
	e.daemon()
	began := time.Now()
	// 3 s of calls: the host syncs timeline pages alone, which wait for
	// the tick; then the turn ends.
	tk := e.delegate("fake:calls=60 fake:pace=50")
	e.wait(tk, "the turn ended", func(d service.TaskDetail) bool { return d.State == task.InputRequired })
	if took := time.Since(began); took > testenv.Scale(20*time.Second) {
		t.Fatalf("the turn's end took %s", took)
	}
	got, want := e.ledgerLines(tk), e.journalLines(tk)
	if !slices.Equal(got, want) || len(got) < 60 {
		t.Fatalf("the ledger has %d lines, the journal %d, or their order differs:\n%v\n%v", len(got), len(want), got, want)
	}
}
