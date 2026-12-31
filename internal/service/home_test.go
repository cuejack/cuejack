package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

// statusTasks indexes a snapshot's tasks and workspaces by task id.
func statusTasks(st Status) (map[string]StatusTask, map[string]StatusWorkspace) {
	tasks, places := map[string]StatusTask{}, map[string]StatusWorkspace{}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				for _, t := range a.Tasks {
					tasks[t.TaskID], places[t.TaskID] = t, w
				}
			}
		}
	}
	return tasks, places
}

func TestStatusNowLine(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	tk := delegate(t, svc, "pull:a", "k1")
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := statusTasks(st)
	if got := tasks[tk.ID]; got.Wait != WaitStarting || got.Now != nil {
		t.Fatalf("before the host acknowledges the attempt: %+v", got)
	}
	entry := func(seq int64, line string, e host.Entry) task.Observation {
		o := mustEntry(task.ObsActivity, line, e)
		o.Seq, o.AttemptID, o.At = seq, a.ID, fmt.Sprintf("2026-11-03T01:%02d:00Z", seq)
		return o
	}
	shell := entry(2, "tool: rm -rf /tmp/x (in_progress)", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c1", Kind: "execute", Title: "rm -rf /tmp/x"}})
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, shell}); err != nil {
		t.Fatal(err)
	}
	if st, err = svc.Status(ctx, Owner, StatusRequest{}); err != nil {
		t.Fatal(err)
	}
	tasks, _ = statusTasks(st)
	if got := tasks[tk.ID]; got.Wait != "" || got.Now == nil || got.Now.Text != "Running a command" {
		t.Fatalf("a tool call only: %+v %+v", got, got.Now)
	}
	first := entry(3, "message: Entry 2: the hook ...", host.Entry{Kind: "message", Text: "\n  Entry 2: the hook returns the role  \nMore detail."})
	cont := entry(4, "message: tail", host.Entry{Kind: "message", Text: "tail of the same message", Cont: true})
	later := entry(5, "tool: go test (in_progress)", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c2", Kind: "execute", Title: "go test"}})
	if err := store.Import(ctx, c.SessionID, 2, 5, []task.Observation{first, cont, later}); err != nil {
		t.Fatal(err)
	}
	next, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ = statusTasks(next)
	if got := tasks[tk.ID]; got.Now == nil || got.Now.Text != "Entry 2: the hook returns the role" || !strings.HasPrefix(got.Now.At, "2026-11-03T01:03:00") {
		t.Fatalf("the newest message's first line: %+v", got.Now)
	}
	if next.Revision != st.Revision {
		t.Fatal("a now line moved the revision")
	}
	// The page's read, owner only.
	lines, err := svc.TaskNow(ctx, Owner, tk.ID)
	if err != nil || len(lines) != 1 || lines[0].Text != "Entry 2: the hook returns the role" {
		t.Fatal("the page's Now", lines, err)
	}
	if _, err := svc.TaskNow(ctx, Agent, tk.ID); CodeOf(err) != PermissionDenied {
		t.Fatal("an agent read Now", err)
	}
	if _, err := svc.TaskNow(ctx, Owner, "task_none"); CodeOf(err) != NotFound {
		t.Fatal("an unknown task", err)
	}
}

// A review that starts once its workspace is idle waits for the worker's
// report, named by the holding task; a NOGO counts one round.
func TestStatusWaitsVerdictsAndChain(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	j := newJournal(t, store)
	repo := gitRepo(t)
	const who = "pull:orc"
	worker, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "w1", Profile: "fake", Brief: "Fix the parser", Cwd: repo, Name: "parser"})
	if err != nil {
		t.Fatal(err)
	}
	ws := worker.Workspace
	review, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "r1", Profile: "fake", Brief: "Review the parser", Cwd: repo,
		Workspace: ws.ID, Start: task.StartWorkspaceIdle, ReferenceTaskIDs: []string{worker.ID}})
	if err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	tasks, places := statusTasks(st)
	if r := tasks[review.ID]; r.Wait != WaitWorkspace || r.WaitKind != task.WaitReport || r.WaitOn != worker.ID {
		t.Fatalf("the review's wait: %+v", r)
	}
	if w := tasks[worker.ID]; w.Wait != WaitQueued {
		t.Fatalf("the worker's wait: %+v", w)
	}
	chain := places[worker.ID].Chain
	if len(chain) != 2 || chain[0].TaskID != worker.ID || chain[1].TaskID != review.ID || chain[0].Profile != "fake" || chain[0].Title != "parser" ||
		places[worker.ID].Rounds != 0 {
		t.Fatalf("chain before reports: %+v", places[worker.ID])
	}
	git(t, repo, "branch", ws.Branch)
	head := revParse(t, repo, ws.Branch)
	j.report(worker, outputs.Typed{Head: head})
	j.report(review, outputs.Typed{Verdict: outputs.NOGO, Head: head, Findings: []outputs.Finding{{ID: "F1", Severity: "P1", Location: "a.go:1", Scenario: "empty input"}}})
	if st, err = svc.Status(ctx, Owner, StatusRequest{}); err != nil {
		t.Fatal(err)
	}
	tasks, places = statusTasks(st)
	if r := tasks[review.ID]; r.Verdict != outputs.NOGO || r.State != task.Completed || r.Accepted {
		t.Fatalf("the review's report: %+v", r)
	}
	w := places[review.ID]
	if w.Rounds != 1 || len(w.Chain) != 2 || !w.Chain[0].Reported || w.Chain[0].Verdict != "" || w.Chain[1].Verdict != outputs.NOGO {
		t.Fatalf("chain after reports: %+v", w)
	}
}

func TestStatusChainCarriesCutVerdicts(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	j := newJournal(t, store)
	repo := gitRepo(t)
	const who = "pull:orc"
	worker, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "w0", Profile: "fake", Brief: "Work 0", Cwd: repo, Name: "cut"})
	if err != nil {
		t.Fatal(err)
	}
	ws := worker.Workspace
	git(t, repo, "branch", ws.Branch)
	head := revParse(t, repo, ws.Branch)
	finding := []outputs.Finding{{ID: "F1", Severity: "P2", Location: "a.go:1", Scenario: "x"}}
	var reviewCtx string
	add := func(i int, review bool) {
		t.Helper()
		in := DelegateRequest{Originator: who, Key: fmt.Sprintf("k%d-%v", i, review), Brief: fmt.Sprintf("Task %d", i), ContextID: worker.ContextID}
		if review && reviewCtx == "" {
			in = DelegateRequest{Originator: who, Key: "r0", Profile: "fake", Brief: "Review 0", Cwd: repo, Workspace: ws.ID}
		} else if review {
			in.ContextID = reviewCtx
		}
		tk := worker
		if i > 0 || review {
			if tk, err = svc.Delegate(ctx, Agent, in); err != nil {
				t.Fatal(err)
			}
		}
		if review {
			reviewCtx = tk.ContextID
			j.report(tk, outputs.Typed{Verdict: outputs.NOGO, Head: head, Findings: finding})
		} else {
			j.report(tk, outputs.Typed{Head: head})
		}
	}
	chainOf := func() StatusWorkspace {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				if w.ID == ws.ID {
					return w
				}
			}
		}
		t.Fatal("no workspace")
		return StatusWorkspace{}
	}
	// 25 tasks: worker, review, ... worker. The cut leaves out worker 0.
	for i := 0; i < 12; i++ {
		add(i, false)
		add(i, true)
	}
	add(12, false)
	if w := chainOf(); len(w.Chain) != task.ChainLimit || w.ChainMore != 1 || w.ChainVerdicts != 0 || w.Rounds != 12 || w.Chain[0].Verdict == "" {
		t.Fatalf("cut after a worker: %d more %d before %d rounds %d", len(w.Chain), w.ChainMore, w.ChainVerdicts, w.Rounds)
	}
	// 26: the cut leaves out worker 0 and its review with a verdict.
	add(12, true)
	if w := chainOf(); len(w.Chain) != task.ChainLimit || w.ChainMore != 2 || w.ChainVerdicts != 1 || w.Rounds != 13 || w.Chain[0].Verdict != "" {
		t.Fatalf("cut after a review: %d more %d before %d rounds %d", len(w.Chain), w.ChainMore, w.ChainVerdicts, w.Rounds)
	}
}

func TestDeliveryCursorCoversThoughtLiveness(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	tk := delegate(t, svc, "pull:a", "k1")
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	thought := func(seq int64, ago time.Duration) task.Observation {
		o := mustEntry(task.ObsActivity, "thought: thinking", host.Entry{Kind: "thought", Text: "thinking"})
		o.Seq, o.AttemptID, o.At = seq, a.ID, time.Now().Add(-ago).UTC().Format(time.RFC3339Nano)
		return o
	}
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, thought(2, 11*time.Minute)}); err != nil {
		t.Fatal(err)
	}
	read := func() (Status, string) {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		mark, err := store.StatusMark(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st, mark
	}
	before, mark := read()
	if err := store.Import(ctx, c.SessionID, 2, 3, []task.Observation{thought(3, 0)}); err != nil {
		t.Fatal(err)
	}
	after, mark2 := read()
	bt, _ := statusTasks(before)
	at, _ := statusTasks(after)
	if bt[tk.ID].Now != nil || at[tk.ID].Now != nil || at[tk.ID].Activity == nil || bt[tk.ID].Activity.At == at[tk.ID].Activity.At {
		t.Fatalf("thought activity: before %+v after %+v", bt[tk.ID], at[tk.ID])
	}
	if before.Revision != after.Revision || mark != mark2 {
		t.Fatal("thought activity moved the semantic revision or the ledger mark")
	}
	if DeliveryCursor(before) == DeliveryCursor(after) {
		t.Fatal("the delivery cursor misses the thought's activity minute")
	}
}

// An old open task outside the 24 newest keeps the workspace busy; once
// every task ended and its reports are accepted, the workspace is at rest.
func TestStatusAtRestCountsEveryTask(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	j := newJournal(t, store)
	repo := gitRepo(t)
	const who = "pull:orc"
	old, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "old", Profile: "fake", Brief: "Old work", Cwd: repo, Name: "rest"})
	if err != nil {
		t.Fatal(err)
	}
	ws := old.Workspace
	var review Task
	for i := 0; i < task.ChainLimit; i++ {
		in := DelegateRequest{Originator: who, Key: fmt.Sprintf("r%d", i), Brief: fmt.Sprintf("Review %d", i), ContextID: review.ContextID}
		if i == 0 {
			in = DelegateRequest{Originator: who, Key: "r0", Profile: "fake", Brief: "Review 0", Cwd: repo, Workspace: ws.ID}
		}
		if review, err = svc.Delegate(ctx, Agent, in); err != nil {
			t.Fatal(err)
		}
		j.report(review, outputs.Typed{})
		if _, err := svc.Accept(ctx, Agent, review.ID, OriginatorRequest{Originator: who}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() StatusWorkspace {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				if w.ID == ws.ID {
					return w
				}
			}
		}
		t.Fatal("no workspace")
		return StatusWorkspace{}
	}
	if w := read(); len(w.Chain) != task.ChainLimit || w.ChainMore != 1 || w.AtRest {
		t.Fatalf("old open task outside the chain: chain %d more %d atRest %v", len(w.Chain), w.ChainMore, w.AtRest)
	}
	j.report(old, outputs.Typed{})
	if w := read(); w.AtRest {
		t.Fatalf("a report not accepted is not rest: %+v", w.Agents)
	}
	if _, err := svc.Accept(ctx, Agent, old.ID, OriginatorRequest{Originator: who}); err != nil {
		t.Fatal(err)
	}
	if w := read(); !w.AtRest || len(w.Agents) != 2 {
		t.Fatalf("every task ended and accepted, its executors idle: atRest %v agents %+v", w.AtRest, w.Agents)
	}
}
