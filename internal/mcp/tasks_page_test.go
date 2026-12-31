package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// pageService answers tasks with a full page of long, realistic lines:
// as many as the query asks for (100 when it names no limit), each
// waiting with a question, with a report whose summary is cut at its
// longest, the options of a high-permission session and the longest ages.
// working gives working lines, which carry the age of
// their last activity, instead of lines that wait.
type pageService struct {
	Service
	limit   atomic.Int64
	working bool
}

func (s *pageService) Tasks(_ context.Context, q service.TasksQuery) (service.TaskPage, error) {
	s.limit.Store(int64(q.Limit))
	n := q.Limit
	if n == 0 {
		n = 100
	}
	hex := strings.Repeat("0123456789abcdef", 2)
	page := service.TaskPage{NextCursor: "c_" + strings.Repeat("A", 40)}
	for range n {
		page.Tasks = append(page.Tasks, service.Task{ID: "task_" + hex, ContextID: "ctx_" + hex, AttemptID: "att_" + hex,
			Profile: "claude-impl", Provider: "claude", State: task.InputRequired, Reason: task.ReasonNoReport,
			QuestionID: "q_" + hex, ApprovalID: "apr_" + hex, Waiting: "the owner's approval",
			AskedAt: "2026-11-05T12:34:56.789Z", AskedAgo: "123d ago", ApprovalAgo: "123d ago", QuestionAgo: "123d ago", Turn: "ended", UpdatedAt: "2026-11-05T12:34:56.789Z", HighPermission: true,
			Options: &service.TaskOptions{HighPermission: true,
				Requested: map[string]string{"mode": "bypassPermissions", "model": "us.anthropic.claude-opus-5-5-20261115-v1:0", "effort": "medium", "speed": "fast"},
				Ran:       &service.TurnSettings{Effective: map[string]string{"mode": "bypassPermissions", "model": "us.anthropic.claude-opus-5-5-20261115-v1:0", "effort": "medium", "speed": "fast"}}},
			Report: &service.Report{Outcome: "completed", Summary: strings.Repeat("Implemented the change and ran the checks. ", 6)}})
		if s.working {
			l := &page.Tasks[len(page.Tasks)-1]
			// A working task has no report (task.Reported).
			l.State, l.Reason, l.Turn, l.LastActivityAgo, l.Report = task.Working, "", "", "123d ago", nil
		}
	}
	return page, nil
}

func (*pageService) Resolve(_ context.Context, originator string) (string, error) {
	return originator, nil
}

func (*pageService) CheckCaller(context.Context, string) error { return nil }

// tasksText is the text a tasks call returns from svc.
func tasksText(t *testing.T, svc Service, args map[string]any) string {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- serveOriginator(ctx, inR, outW, svc, &codex.Binder{}, "test", io.Discard,
			func(context.Context, service.MCPRequest) error { return nil })
		outW.Close()
	}()
	p := acp.NewPeer(outR, inW, nil)
	r := use(t, p, "tasks", args, map[string]any{"threadId": "thr-1"})
	ok(t, r)
	stop()
	inW.Close()
	testenv.Await(t, "the originator server", 30*time.Second, served, "cuejack/internal/mcp.")
	return r.Text
}

// A full page of the tasks tool, in each view that pages, stays under
// 20 KB of text, below a harness's tool output limit; the service's own
// page of 100 lines did not.
func TestTasksPageStaysSmall(t *testing.T) {
	t.Parallel()
	views := []map[string]any{{}, {"all": true}, {"assigned": true}, {"reason": task.ReasonNoReport}}
	for i, args := range append(views, map[string]any{}) {
		// The last page has working lines.
		svc := &pageService{working: i == len(views)}
		text := tasksText(t, svc, args)
		if svc.limit.Load() != tasksPage {
			t.Fatalf("%v: limit %d, want %d", args, svc.limit.Load(), tasksPage)
		}
		if len(text) >= 20_000 {
			t.Fatalf("%v: a full page is %d bytes: %.1200s", args, len(text), text)
		}
		t.Logf("%v: %d lines, %d bytes", args, tasksPage, len(text))
	}
}

// A task line carries the service's ages: the last activity's and the
// open ask's as they are, an approval's and a question's only beside the
// id the line names. Each costs under 30 bytes of a line.
func TestTaskLineCarriesAges(t *testing.T) {
	t.Parallel()
	tk := service.Task{ID: "task_1", State: task.InputRequired, Reason: task.ReasonNoReport, QuestionID: "q_1", ApprovalID: "apr_1",
		AskedAt: "2026-12-09T10:00:00Z", AskedAgo: "12m ago", ApprovalAgo: "3m ago", QuestionAgo: "5m ago"}
	// A no-report line names the question, not the approval.
	if l := nextStep(line(tk), tk, false); l.AskedAgo != "12m ago" || l.QuestionID != "q_1" || l.QuestionAgo != "5m ago" || l.ApprovalID != "" || l.ApprovalAgo != "" {
		t.Errorf("no-report line: %+v", l)
	}
	tk.Reason = task.ReasonApproval
	if l := nextStep(line(tk), tk, false); l.ApprovalAgo != "3m ago" || l.QuestionAgo != "5m ago" {
		t.Errorf("approval line: %+v", l)
	}
	// A task-changing call's line names no request and shows no request age.
	if l := line(tk); l.ApprovalAgo != "" || l.QuestionAgo != "" {
		t.Errorf("changed task line: %+v", l)
	}
	w := service.Task{ID: "task_1", State: task.Working}
	plain, _ := json.Marshal(line(w))
	w.LastActivityAgo = "12m ago"
	aged, _ := json.Marshal(line(w))
	if n := len(aged) - len(plain); n != 28 {
		t.Errorf("lastActivityAgo adds %d bytes: %s", n, aged)
	}
}

// A tasks page of real ledger rows stays within tasksPageBytes of text:
// twenty-one completed tasks whose forms wait, each with a 528-byte UTF-8
// summary and requested options with a long model id, list in pages that end where the next row would cross the bound,
// and the cursors reach every task once.
func TestTasksPageEndsAtItsByteBound(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	ctx := context.Background()
	cwd := repo(t)
	want := map[string]bool{}
	for i := range tasksPage + 1 {
		d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": cwd, "brief": fmt.Sprint("form ", i), "worktree": false,
			"model": "us.anthropic.claude-opus-5-5-20261115-v1:0", "effort": "medium", "mode": "bypassPermissions"}, nil))
		want[d["taskId"].(string)] = true
		c, _ := store.Context(ctx, d["contextId"].(string))
		store.SetIncarnation(ctx, c.SessionID, "inc_test")
		a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
		if err != nil || a == nil {
			t.Fatal(err)
		}
		if err := store.Import(ctx, c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
			{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which?", Request: json.RawMessage(`{}`)}},
			{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: strings.Repeat("é", 264)}}}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	args := map[string]any{}
	for pages := 0; ; pages++ {
		r := use(t, p, "tasks", args, nil)
		if len(r.Text) >= tasksPageBytes {
			t.Fatalf("page %d is %d bytes", pages, len(r.Text))
		}
		got := ok(t, r)
		for _, l := range got["tasks"].([]any) {
			id := l.(map[string]any)["taskId"].(string)
			if seen[id] || !want[id] {
				t.Fatalf("page %d: task %s again or unknown", pages, id)
			}
			seen[id] = true
		}
		next, _ := got["nextCursor"].(string)
		if next == "" {
			break
		}
		if pages > tasksPage {
			t.Fatal("the cursors do not end")
		}
		args = map[string]any{"cursor": next}
	}
	if len(seen) != len(want) {
		t.Fatalf("listed %d of %d tasks", len(seen), len(want))
	}
}

// remoteRefs gives originator "me" n committed references to tasks of a
// paired machine b, each with a long report summary and its settings: twenty
// take more than half a page.
func remoteRefs(t *testing.T, store *task.Store, n int) {
	t.Helper()
	ctx := context.Background()
	epoch := "hep_" + strings.Repeat("e", 32)
	m, _, err := store.AddMachine(ctx, task.Machine{PairingID: "pai_bbb1", Name: "b", MachineID: "mch_" + strings.Repeat("b", 32), Address: "127.0.0.1:1",
		Pin: strings.Repeat("1", 64), Fingerprint: strings.Repeat("2", 64)}, strings.Repeat("3", 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MachinePaired(ctx, m.PairingID, "grant_b", epoch, task.Scopes{}); err != nil {
		t.Fatal(err)
	}
	settings := map[string]string{"model": "us.anthropic.claude-opus-5-5-20261115-v1:0", "effort": "medium", "mode": "bypassPermissions"}
	for i := range n {
		fw, _, err := store.CreateForward(ctx, m.PairingID, "me", fmt.Sprint("remote-", i), "delegate", strings.Repeat("d", 64), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("task_%032d", i)
		raw, _ := json.Marshal(service.TaskDetail{Task: service.Task{ID: id, ContextID: "ctx_" + id[5:], Profile: "claude-impl", State: task.Completed,
			UpdatedAt: "2026-12-09T10:00:00Z", Report: &service.Report{Outcome: "succeeded", Summary: strings.Repeat("Implemented the change and ran the checks. ", 6)},
			Options: &service.TaskOptions{Requested: settings, Ran: &service.TurnSettings{Effective: settings}}}})
		if _, err := store.CommitControl(ctx, fw.ID, task.Confirmed{TaskID: id, ContextID: "ctx_" + id[5:], Epoch: epoch, Version: 1, Detail: raw}, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// pages lists every page of the tasks tool from the first: the task ids of
// each, and each page's text size and note.
func pages(t *testing.T, p *acp.Peer) (ids [][]string, sizes []int, notes []string) {
	t.Helper()
	args := map[string]any{}
	for range 10 {
		r := use(t, p, "tasks", args, nil)
		got := ok(t, r)
		var page []string
		for _, l := range got["tasks"].([]any) {
			page = append(page, l.(map[string]any)["taskId"].(string))
		}
		note, _ := got["pageNote"].(string)
		ids, sizes, notes = append(ids, page), append(sizes, len(r.Text)), append(notes, note)
		next, _ := got["nextCursor"].(string)
		if next == "" {
			return ids, sizes, notes
		}
		args = map[string]any{"cursor": next}
	}
	t.Fatal("the cursors do not end")
	return nil, nil, nil
}

// Other machines' tasks are listed on the first page only, so the byte
// bound never leaves one out: twenty references and no task here come back
// whole; with long rows of this machine too, the references stay on the
// first page and this machine's rows go on through the cursor, each once,
// and the page says that it ends at its bound.
func TestTasksPageKeepsOtherMachinesTasks(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	remoteRefs(t, store, tasksPage)
	ids, sizes, notes := pages(t, p)
	if len(ids) != 1 || len(ids[0]) != tasksPage || notes[0] != "" || sizes[0] >= tasksPageBytes || sizes[0] <= tasksPageBytes/2 {
		t.Fatalf("remote only: %d pages, %d rows, %d bytes, note %q", len(ids), len(ids[0]), sizes[0], notes[0])
	}
	remote := map[string]bool{}
	for _, id := range ids[0] {
		remote[id] = true
	}
	ctx := context.Background()
	cwd := repo(t)
	local := map[string]bool{}
	for i := range tasksPage {
		d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": cwd, "brief": fmt.Sprint("local ", i), "worktree": false,
			"model": "us.anthropic.claude-opus-5-5-20261115-v1:0", "effort": "medium", "mode": "bypassPermissions"}, nil))
		local[d["taskId"].(string)] = true
		c, _ := store.Context(ctx, d["contextId"].(string))
		store.SetIncarnation(ctx, c.SessionID, "inc_test")
		a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
		if err != nil || a == nil {
			t.Fatal(err)
		}
		if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
			{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: strings.Repeat("é", 264)}}}); err != nil {
			t.Fatal(err)
		}
	}
	ids, sizes, notes = pages(t, p)
	seen := map[string]int{}
	for i, page := range ids {
		for _, id := range page {
			seen[id]++
			if remote[id] && i > 0 {
				t.Fatalf("page %d lists remote task %s", i, id)
			}
		}
		if sizes[i] >= tasksPageBytes || (i < len(ids)-1) != (notes[i] == pageCut) {
			t.Fatalf("page %d: %d bytes, note %q", i, sizes[i], notes[i])
		}
	}
	for id := range remote {
		local[id] = true
	}
	if len(ids) < 2 || len(seen) != len(local) {
		t.Fatalf("%d pages list %d of %d tasks", len(ids), len(seen), len(local))
	}
	for id, n := range seen {
		if n != 1 || !local[id] {
			t.Fatalf("task %s listed %d times", id, n)
		}
	}
}

// When other machines' lines alone pass the byte bound, the page keeps
// them all, as no later page lists them, says so, and this machine's rows
// start on the next page from the service's LocalStart.
func TestTasksPageOverItsBoundKeepsOtherMachines(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("Implemented the change and ran the checks. ", 6)
	row := func(id, machine, cursor string) service.Task {
		return service.Task{ID: id, ContextID: "ctx_" + id, Profile: "claude-impl", State: task.Completed, Machine: machine, Cursor: cursor,
			UpdatedAt: "2026-12-09T10:00:00Z", Report: &service.Report{Outcome: "completed", Summary: long},
			Options: &service.TaskOptions{Requested: map[string]string{"model": strings.Repeat("m", 600)}}}
	}
	page := service.TaskPage{NextCursor: "t20", LocalStart: "t0"}
	for i := range tasksPage {
		page.Tasks = append(page.Tasks, row(fmt.Sprint("task_l", i), "", fmt.Sprint("t", i+1)))
	}
	for i := range tasksPage {
		page.Tasks = append(page.Tasks, row(fmt.Sprint("task_r", i), "b", ""))
	}
	got := fitTasks(page, false)
	lines := got.items.([]taskLine)
	if len(lines) != tasksPage || lines[0].TaskID != "task_r0" || got.cursor != "t0" || got.note != pageOver+" "+pageCut ||
		len(structured(got).Text) <= tasksPageBytes {
		t.Fatalf("%d lines, first %s, cursor %q, note %q", len(lines), lines[0].TaskID, got.cursor, got.note)
	}
	// One row of this machine larger than the bound comes alone, and says so.
	page = service.TaskPage{NextCursor: "t2", LocalStart: "t0", Tasks: []service.Task{row("task_big", "", "t1"), row("task_next", "", "t2")}}
	page.Tasks[0].Options.Requested["model"] = strings.Repeat("m", tasksPageBytes)
	if got := fitTasks(page, false); len(got.items.([]taskLine)) != 1 || got.cursor != "t1" || got.note != rowOver+" "+pageCut {
		t.Fatalf("an oversized row: %d lines, cursor %q, note %q", len(got.items.([]taskLine)), got.cursor, got.note)
	}
}
