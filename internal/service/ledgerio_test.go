package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// owners runs fn and names the b-tree of each page it wrote to the log.
func owners(t *testing.T, m *testenv.WALMeter, fn func()) string {
	t.Helper()
	m.Take()
	from := len(m.Pages)
	fn()
	m.Take()
	if from > len(m.Pages) {
		from = 0 // the log restarted
	}
	db, err := testenv.OpenLedgerReadOnly(m.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var out []string
	for _, p := range m.Pages[from:] {
		var name, kind string
		if err := db.QueryRow(`SELECT name,pagetype FROM dbstat WHERE pageno=?`, p).Scan(&name, &kind); err != nil {
			name, kind = "a page freed since", "no table"
		}
		out = append(out, name+" ("+kind+")")
	}
	return strings.Join(out, ", ")
}

// The budgets of TestLedgerWriteBudget's fixed workload: the bytes it may
// write to the ledger (log frames and checkpointed pages) and the syncs it
// may ask for (each costs about 16 KiB more on APFS). They are the values measured
// with the timeline pages of the eight sessions in one
// transaction a tick (31.5 MB, 328 syncs; runs differ by 1 %; before, a
// page a transaction, the same lines were 56.1 MB and 1175 syncs), with a
// margin of a tenth. A change that makes the ledger write less lowers them.
const (
	ledgerIOBudget   = 34_700_000
	ledgerSyncBudget = 361
)

// The ledger's writes for a fixed synthetic workload stay within a budget:
// eight sessions, each with a delegate, a prompt, 20 records without a
// line, 20 timeline lines alone, 75 pages of 4 lines and 10 of 20, all in
// shared transactions of the eight sessions, 5 pages of 4 lines imported
// alone, lines with an 8 KiB and a 60 KiB entry, a report, reads, and an
// accept that closes. The test logs the cost of each kind of operation;
// LEDGER_IO_OUT=<file> also writes the table as JSON.
func TestLedgerWriteBudget(t *testing.T) {
	t.Parallel()
	if testenv.Race {
		// The count is of bytes; a -race build writes the same and needs 40 s.
		t.Skip("the write budget is measured without -race")
	}
	path := freshPath(t, filepath.Join(t.TempDir(), "tasks.db"))
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	plugins, err := newRegistry(stubPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), plugins)
	ctx := context.Background()
	m := testenv.NewWALMeter(t, path)

	type row struct {
		Name string `json:"name"`
		N    int    `json:"n"`
		testenv.WALCost
		Bytes int64 `json:"bytes"`
		Syncs int   `json:"syncs"`
	}
	var rows []row
	var total testenv.WALCost
	span := func(name string, n int, fn func(i int)) {
		t.Helper()
		var c testenv.WALCost
		for i := range n {
			fn(i)
			c.Add(m.Take())
		}
		total.Add(c)
		rows = append(rows, row{name, n, c, c.Bytes(), c.Syncs()})
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	const sessions = 8
	tasks := make([]Task, sessions)
	ids := make([]string, sessions)
	attempts := make([]string, sessions)
	cursor := make([]int64, sessions)
	var sharedTime time.Duration
	cwd := t.TempDir()
	span("delegate", sessions, func(i int) {
		out, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: fmt.Sprint("k", i), Profile: "fake",
			Brief: strings.Repeat("Do the work. ", 150), Cwd: cwd, Worktree: new(bool)})
		must(err)
		tasks[i] = out
	})
	span("attempt start (prompt sent and imported)", sessions, func(i int) {
		c, err := s.Context(ctx, tasks[i].ContextID)
		must(err)
		ids[i] = c.SessionID
		_, err = s.SetIncarnation(ctx, c.SessionID, "inc_test")
		must(err)
		a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
		if err != nil || a == nil {
			t.Fatal("next attempt", a, err)
		}
		attempts[i] = a.ID
		must(s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1, Line: "prompt sent"}}))
		cursor[i] = 1
	})
	line := func(i, size int) task.Observation {
		entry, err := json.Marshal(host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "call_1", Kind: "read", Title: "Read a file",
			Status: "completed", Output: strings.Repeat("x", size)}})
		must(err)
		return task.Observation{Kind: task.ObsActivity, AttemptID: attempts[i], Turn: 1, Line: "tool: Read a file (completed)",
			Entry: entry, At: time.Now().UTC().Format(time.RFC3339Nano)}
	}
	page := func(i, lines, size int) {
		obs := make([]task.Observation, lines)
		for k := range obs {
			obs[k] = line(i, size)
		}
		must(s.Import(ctx, ids[i], cursor[i], cursor[i]+int64(lines), obs))
		cursor[i] += int64(lines)
	}
	// Timeline lines reach the ledger a page for each sync tick of their
	// host, and the pages of all sessions of one tick in one
	// transaction: a line alone, 4 lines (a second of tool
	// calls) and 20 (a second of streamed text) for each of the eight
	// sessions. The first pages are under the 200-line bound of an attempt,
	// where a line is appended only; after it each line also deletes the
	// attempt's oldest. A page whose records have no line (usage, titles,
	// raw updates) still moves the session's cursor. A session that steps
	// beside the tick imports its page alone.
	shared := func(lines, size int) {
		pages := make([]task.SessionPage, sessions)
		for i := range pages {
			pages[i] = task.SessionPage{SessionID: ids[i], From: cursor[i], Next: cursor[i] + int64(max(lines, 1)), Obs: make([]task.Observation, max(lines, 1))}
			for k := range pages[i].Obs {
				pages[i].Obs[k] = task.Observation{Kind: task.ObsActivity, AttemptID: attempts[i], Turn: 1}
				if lines > 0 {
					pages[i].Obs[k] = line(i, size)
				}
			}
			cursor[i] = pages[i].Next
		}
		began := time.Now()
		errs, err := s.ImportShared(ctx, pages)
		must(err)
		sharedTime += time.Since(began)
		for _, err := range errs {
			must(err)
		}
	}
	span("shared import: 8 sessions, 1 record without a line each", 20, func(int) { shared(0, 0) })
	span("shared import: 8 sessions, 1 line each, 600 B entry", 20, func(int) { shared(1, 600) })
	span("shared import: 8 sessions, 4 lines each, 600 B entries", 45, func(int) { shared(4, 600) })
	span("shared import: the same, attempts over 200 lines", 30, func(int) { shared(4, 600) })
	t.Log("the pages one more such transaction writes: ", owners(t, m, func() { shared(4, 600) }))
	span("shared import: 8 sessions, 20 lines each, attempts over 200 lines", 10, func(int) { shared(20, 600) })
	t.Logf("a shared transaction took %s on average", sharedTime/126)
	span("import: 4 lines alone, 600 B entries, attempt over 200 lines", sessions*5, func(i int) { page(i%sessions, 4, 600) })
	span("import: 1 line, 8 KiB entry", sessions*10, func(i int) { page(i%sessions, 1, 8<<10) })
	span("import: 1 line, 60 KiB entry", sessions, func(i int) { page(i%sessions, 1, 60<<10) })
	span("report and turn end (result, event, notice)", sessions, func(i int) {
		obs := []task.Observation{{Kind: task.ObsReport, AttemptID: attempts[i], Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
			{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"}}
		must(s.Import(ctx, ids[i], cursor[i], cursor[i]+2, obs))
		cursor[i] += 2
	})
	span("read: notices", 20, func(int) {
		_, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "me"})
		must(err)
	})
	span("read: status", 20, func(int) {
		_, err := svc.Status(ctx, Owner, StatusRequest{})
		must(err)
	})
	span("read: watch snapshot, full", 20, func(i int) {
		_, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "me", TaskID: tasks[i%sessions].ID, Full: true})
		must(err)
	})
	span("read: usage", 20, func(int) {
		_, err := svc.Usage(ctx, Owner, UsageQuery{})
		must(err)
	})
	span("accept and close", sessions, func(i int) {
		_, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{tasks[i].ID}, Close: true})
		must(err)
	})
	// The retention: a run within the budget (one sum of the kept bytes)
	// and the daemon's look at the free pages for a start compact write
	// nothing; a run one byte over the budget deletes the lines of the
	// closed context that closed first in one commit (the contexts closed
	// above hold about 250 lines each).
	var kept task.ActivityKept
	span("retention: a run within the budget", 5, func(int) {
		var err error
		_, kept, _, err = s.TrimActivity(ctx, math.MaxInt64)
		must(err)
	})
	span("start compact: read the free pages", 5, func(int) {
		_, err := s.Space(ctx)
		must(err)
	})
	span("retention: a batch (a closed context's lines)", sessions, func(int) {
		cut, now, _, err := s.TrimActivity(ctx, kept.Bytes-1)
		must(err)
		if cut.Lines == 0 {
			t.Fatalf("a retention batch deleted %+v", cut)
		}
		kept = now
	})

	workload := total.Bytes()
	t.Logf("%-52s %5s %7s %7s %6s %9s %9s %7s", "operation", "n", "frames", "commits", "ckpts", "ckpt pg", "bytes/op", "sync/op")
	for _, r := range rows {
		t.Logf("%-52s %5d %7d %7d %6d %9d %9d %7.2f", r.Name, r.N, r.Frames, r.Commits, r.Checkpoints, r.CheckpointPages,
			r.Bytes/int64(r.N), float64(r.Syncs)/float64(r.N))
	}
	t.Logf("workload: %d frames, %d commits, %d checkpoints of %d pages: %d bytes, %d syncs",
		total.Frames, total.Commits, total.Checkpoints, total.CheckpointPages, workload, total.Syncs())
	if out := os.Getenv("LEDGER_IO_OUT"); out != "" {
		b, err := json.MarshalIndent(map[string]any{"rows": rows, "bytes": workload, "syncs": total.Syncs(), "pageSize": testenv.WALPage}, "", " ")
		must(err)
		must(os.WriteFile(out, b, 0o600))
	}
	if workload > ledgerIOBudget || total.Syncs() > ledgerSyncBudget {
		t.Fatalf("the workload wrote %d bytes to the ledger with %d syncs, over the budget of %d bytes and %d syncs: find what the change added in the table above before raising a budget",
			workload, total.Syncs(), ledgerIOBudget, ledgerSyncBudget)
	}
}

// A status read writes nothing to the ledger. Each read is
// measured alone, so one frame fails it: no margin hides it.
func TestStatusReadWritesNothing(t *testing.T) {
	t.Parallel()
	path := freshPath(t, filepath.Join(t.TempDir(), "tasks.db"))
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	plugins, err := newRegistry(stubPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), plugins)
	ctx := context.Background()
	delegate(t, svc, "me", "k1")
	delegate(t, svc, "me", "k2")
	m := testenv.NewWALMeter(t, path)
	for i, in := range []StatusRequest{{}, {}, {Closed: true}, {Usage: true}} {
		if _, err := svc.Status(ctx, Owner, in); err != nil {
			t.Fatal(err)
		}
		if c := m.Take(); c.Frames != 0 {
			t.Fatalf("status read %d (%+v) wrote %d frames", i, in, c.Frames)
		}
	}
}
