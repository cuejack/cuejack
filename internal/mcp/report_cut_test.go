package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// typicalReview is a Codex review task as the orchestrator reads it: the
// size of a real review (summary, findings, run,
// notRun, toolFeedback), two attempts, two messages and three sends.
func typicalReview() service.TaskDetail {
	para := "The branch subscribes pull polls to an originator wake before reading; a 250 ms wake-mark check publishes writes outside inTx. "
	findings := []outputs.Finding{}
	for i := range 3 {
		findings = append(findings, outputs.Finding{ID: fmt.Sprintf("F%d", i+1), Severity: "P2", Location: "internal/task/wake.go:120",
			Scenario: strings.Repeat("A write on another connection while the poll waits. ", 4),
			Evidence: strings.Repeat("TestReviewPollServiceChanges returned after 207 ms; removing the mark check made it wait 20 s. ", 3),
			Cause:    "task.R227: every write that makes work eligible wakes its originator.", Fix: "Publish the key after the commit."})
	}
	run := []string{}
	for i := range 8 {
		run = append(run, fmt.Sprintf("make test PKGS=./internal/task RUN='^TestReviewPoll%d$' (passed, fresh, 4.%d s)", i, i))
	}
	r := &service.Report{AttemptID: "att_00000000000000000000000000000003", Source: "executor", Outcome: "succeeded",
		Summary: strings.Repeat(para, 10), Branch: "cuejack/index-scan", Commits: []string{}, Checks: []string{}, Questions: []string{},
		Typed: outputs.Typed{Verdict: "GO", Head: strings.Repeat("0123abcd", 5), Findings: findings, Run: run,
			NotRun:       []outputs.NotRun{{Check: "make gate", Reason: "orchestrator runs it on the candidate"}, {Check: "live daemon", Reason: "outside the brief"}},
			ToolFeedback: []outputs.ToolFeedback{{Tool: "make test", Problem: "the slot queue waited 9 minutes", Suggestion: "say the queue position"}}},
		CreatedAt: "2026-11-16T10:00:00.123456789Z"}
	att := func(id string, gen int64) service.Attempt {
		return service.Attempt{ID: id, Generation: gen, MessageID: "msg_0f3c1d2e4b5a69788796a5b4c3d2e1f0", Phase: task.PhaseEnded, StopReason: "end_turn",
			CreatedAt: "2026-11-16T09:00:00.123456789Z", EndedAt: "2026-11-16T10:00:00.123456789Z"}
	}
	msgs := []service.Message{{ID: "msg_1a2b3c4d5e6f708192a3b4c5d6e7f809", State: "delivered", Delivery: "steer", Steer: "steered"},
		{ID: "msg_9a8b7c6d5e4f302192a3b4c5d6e7f809", State: "delivered", Delivery: "queue"}}
	sends := []service.Send{}
	for i := range 3 {
		sends = append(sends, service.Send{MessageID: fmt.Sprintf("msg_%032d", i), AttemptID: "att_00000000000000000000000000000003", To: "claude-cli-000474",
			Text: strings.Repeat("Interim finding: the mark check ", 5), State: "delivered", At: "2026-11-16T09:30:00.123456789Z"})
	}
	return service.TaskDetail{Task: service.Task{ID: "task_00000000000000000000000000000002", ContextID: "ctx_00000000000000000000000000000001",
		Key: "review-index-scan", Profile: "codex-reviewer", Provider: "codex", Cwd: "/Users/me/.cuejack/worktrees/cuejack/index-scan",
		Title: "review index-scan", ReferenceTaskIDs: []string{"task_0123456789abcdef0123456789abcdef"}, State: task.Completed,
		Generation: 2, AttemptID: "att_00000000000000000000000000000003", Report: r, Executor: "Tarf",
		CreatedAt: "2026-11-16T09:00:00.123456789Z", UpdatedAt: "2026-11-16T10:00:00.123456789Z"},
		Attempts: []service.Attempt{att("att_1111", 1), att("att_00000000000000000000000000000003", 2)}, Messages: msgs, Sends: sends, SendCount: 3}
}

// The bytes of a typical review's task read. Before this change the same read
// was 6929 bytes (the whole report, every attempt and send); now the first
// read (5636) cuts the report to ReportShownMax and keeps every run and notRun
// item, a repeat shows its state and summary line, and wholeReport shows it
// whole.
func TestTypicalReviewReadSizes(t *testing.T) {
	t.Parallel()
	d := typicalReview()
	shown := newShownReports()
	read := func(whole bool) []byte {
		v := detail(d, false, false, false)
		r, cut := shown.show("me", d.ID, *d.Report, whole, time.Now())
		v.Report, v.ReportCut = &r, cut
		b, _ := json.Marshal(v)
		return b
	}
	rb, _ := json.Marshal(d.Report)
	first, again, whole := read(false), read(false), read(true)
	t.Logf("report %d bytes; read: first %d, again %d, wholeReport %d", len(rb), len(first), len(again), len(whole))
	if len(rb) != 4603 || len(first) != 5636 || len(again) != 2081 || len(whole) != 6013 || !strings.Contains(string(whole), `"run":[`) ||
		strings.Count(string(first), "(passed, fresh") != 8 {
		t.Fatalf("sizes: report %d, first %d, again %d, whole %d", len(rb), len(first), len(again), len(whole))
	}
}

func TestTaskReadCutsALargeReport(t *testing.T) {
	t.Parallel()
	r := *typicalReview().Report
	got, cut := cutReport(r, ReportShownMax)
	// The evidence stays: every run and notRun item, with every text cut.
	if cut == nil || reportSize(got) > ReportShownMax || cut.Bytes != reportSize(r) || cut.TextMax < minReportText || cut.Next != reportNext ||
		len(cut.Left) != 1 || cut.Left["toolFeedback"] != 1 || len(got.Run) != 8 || len(got.NotRun) != 2 || got.NotRun[0] != r.NotRun[0] ||
		got.Verdict != "GO" || len(got.Findings) != 3 || got.Findings[0].ID != "F1" || !strings.HasSuffix(got.Summary, "…") ||
		len(got.Summary) > cut.TextMax || got.Questions == nil {
		t.Fatalf("typical review: %+v %+v", cut, got)
	}
	if len(r.Run) != 8 || len(r.ToolFeedback) != 1 {
		t.Fatal("the cut changed the caller's report")
	}
	small := service.Report{AttemptID: "att_1", Outcome: "succeeded", Summary: "Done.", Commits: []string{"abc"}, Checks: []string{}, Questions: []string{}}
	if got, cut := cutReport(small, ReportShownMax); cut != nil || got.Summary != "Done." || len(got.Commits) != 1 {
		t.Fatalf("small report: %+v %+v", cut, got)
	}
	// A long summary: every text is cut to the longest length that fits.
	long := r
	long.Summary = strings.Repeat("é long summary ", 800)
	got, cut = cutReport(long, ReportShownMax)
	if cut == nil || reportSize(got) > ReportShownMax || cut.TextMax < minReportText || !strings.HasSuffix(got.Summary, "…") ||
		len(got.Summary) > cut.TextMax || len(got.Findings) != 3 || cut.Left["findings"] != 0 || got.Verdict != "GO" {
		t.Fatalf("long summary: %+v %d", cut, len(got.Summary))
	}
	// Many findings: at the shortest texts the lists are trimmed round by
	// round to their first items; each count is exact.
	many := r
	many.Findings = nil
	for i := range 60 {
		many.Findings = append(many.Findings, outputs.Finding{ID: fmt.Sprintf("F%d", i+1), Severity: "P3", Location: "a.go:1", Scenario: strings.Repeat("s", 300), Evidence: strings.Repeat("e", 900)})
	}
	got, cut = cutReport(many, ReportShownMax)
	if cut == nil || reportSize(got) > ReportShownMax || cut.TextMax != minReportText || cut.Left["findings"] == 0 ||
		len(got.Run) != 1 || cut.Left["run"] != 7 || len(got.NotRun) != 1 || cut.Left["notRun"] != 1 ||
		len(got.Findings)+cut.Left["findings"] != 60 || got.Findings[0].ID != "F1" || got.Run[0] != clipText(r.Run[0], minReportText) ||
		got.NotRun[0].Check != r.NotRun[0].Check || len(got.Findings[0].Evidence) > minReportText {
		t.Fatalf("many findings: %+v %d", cut, len(got.Findings))
	}
	// Many checks run: the long list is trimmed, the first items of every
	// list stay. 50,000 items are counted without encoding the report for
	// each one.
	runs := r
	runs.Findings, runs.Run = r.Findings[:1], nil
	for i := range 50000 {
		runs.Run = append(runs.Run, fmt.Sprintf("check %d passed", i))
	}
	start := time.Now()
	got, cut = cutReport(runs, ReportShownMax)
	if cut == nil || reportSize(got) > ReportShownMax || len(got.Run)+cut.Left["run"] != 50000 || got.Run[0] != "check 0 passed" ||
		len(got.NotRun) != 1 || cut.Left["notRun"] != 1 || len(got.Findings) != 1 || cut.Left["findings"] != 0 || time.Since(start) > 10*time.Second {
		t.Fatalf("many runs: %+v %d %v", cut, len(got.Run), time.Since(start))
	}
	// A report that cannot fit even at its floors loses them too, run
	// first and notRun last, and says so.
	tight, cut := cutReport(r, 700)
	runGone, findingKeepsNotRun := len(tight.Run) == 0, len(tight.Findings) == 0 || len(tight.NotRun) == 1
	if cut == nil || !runGone || !findingKeepsNotRun ||
		len(tight.Run)+cut.Left["run"] != 8 || len(tight.Findings)+cut.Left["findings"] != 3 || len(tight.NotRun)+cut.Left["notRun"] != 2 {
		t.Fatalf("tight: %+v %d %+v", cut, reportSize(tight), tight)
	}
}

func TestTaskReadRepeatsAReportOnce(t *testing.T) {
	t.Parallel()
	s := newShownReports()
	r := *typicalReview().Report
	t0 := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	if _, cut := s.show("me", "task_1", r, false, t0); cut == nil || cut.ShownAt != "" {
		t.Fatalf("first read: %+v", cut)
	}
	got, cut := s.show("me", "task_1", r, false, t0.Add(time.Minute))
	if cut == nil || cut.ShownAt != "2026-11-16T10:00:00Z" || cut.Left["findings"] != 3 || cut.Left["run"] != 8 || cut.Left["notRun"] != 2 ||
		got.Findings != nil || got.Run != nil || got.Verdict != "GO" || got.Head != r.Head || got.Outcome != "succeeded" ||
		!strings.HasSuffix(got.Summary, "…") || len(got.Summary) > 210 || got.Questions == nil {
		t.Fatalf("repeat: %+v %+v", cut, got)
	}
	if got, cut := s.show("me", "task_1", r, true, t0.Add(2*time.Minute)); cut != nil || len(got.Run) != 8 {
		t.Fatalf("wholeReport: %+v", cut)
	}
	if _, cut := s.show("me", "task_1", r, false, t0.Add(3*time.Minute)); cut == nil || cut.ShownAt != "2026-11-16T10:02:00Z" {
		t.Fatalf("repeat after wholeReport: %+v", cut)
	}
	if _, cut := s.show("other", "task_1", r, false, t0); cut == nil || cut.ShownAt != "" {
		t.Fatalf("another caller: %+v", cut)
	}
	next := r
	next.AttemptID = "att_new"
	if _, cut := s.show("me", "task_1", next, false, t0); cut == nil || cut.ShownAt != "" {
		t.Fatalf("a new report: %+v", cut)
	}
	// The memory is bounded: the oldest caller is forgotten.
	for i := range maxShownReports {
		s.show(fmt.Sprintf("w%d", i), "task_1", r, false, t0)
	}
	if len(s.seen) != maxShownReports || len(s.order) != maxShownReports {
		t.Fatalf("memory %d %d", len(s.seen), len(s.order))
	}
}

func TestTaskViewKeepsTellingAttempts(t *testing.T) {
	t.Parallel()
	d := typicalReview()
	failed := d.Attempts[0]
	failed.ID, failed.Error = "att_failed", "adapter exited"
	d.Attempts = append([]service.Attempt{failed}, d.Attempts...)
	v := detail(d, false, false, false)
	if len(v.Attempts) != 2 || v.Attempts[0].ID != "att_failed" || v.Attempts[1].ID != d.AttemptID || v.AttemptCount != 3 ||
		len(v.Sends) != 1 || v.Sends[0].MessageID != d.Sends[2].MessageID || v.SendCount != 3 {
		t.Fatalf("compact: %+v", v)
	}
	full := detail(d, false, true, true)
	if len(full.Attempts) != 3 || full.AttemptCount != 0 || len(full.Sends) != 3 {
		t.Fatalf("detail: %+v", full)
	}
}

// The probes below are cases that an earlier cut lost.

func TestReportCutKeepsFirstItems(t *testing.T) {
	r := *typicalReview().Report
	r.Findings = r.Findings[:1]
	r.NotRun = nil
	for i := 0; i < 40; i++ {
		r.NotRun = append(r.NotRun, outputs.NotRun{Check: fmt.Sprintf("check-%02d", i), Reason: strings.Repeat("r", 80)})
	}
	if err := r.Typed.Check(); err != nil {
		t.Fatal(err)
	}
	got, cut := cutReport(r, ReportShownMax)
	t.Logf("valid report: whole=%d shown=%d findings=%d run=%d notRun=%d cut=%+v", reportSize(r), reportSize(got), len(got.Findings), len(got.Run), len(got.NotRun), cut)
	if len(got.Findings) == 0 || len(got.Run) == 0 || len(got.NotRun) == 0 {
		t.Fatal("mcp.R108 lost the first finding or evidence item")
	}
}

type reviewTaskService struct {
	Service
	d service.TaskDetail
}

func (s reviewTaskService) Resolve(_ context.Context, who string) (string, error) { return who, nil }
func (s reviewTaskService) ReportRead(context.Context, string, string, service.Report) error {
	return nil
}
func (s reviewTaskService) Task(_ context.Context, _ string, _ service.TaskQuery) (service.TaskDetail, error) {
	return s.d, nil
}

func TestRefusedReadShowsNoReport(t *testing.T) {
	d := typicalReview()
	d.Approval = &service.Approval{ID: "ap_1", Request: json.RawMessage(`{"toolCall":{"rawInput":{"command":"true"}}}`)}
	var tool Tool
	for _, x := range OriginatorTools(reviewTaskService{d: d}, Explicit("me")) {
		if x.Name == "task" {
			tool = x
		}
	}
	call := func(args string) Result {
		return tool.Call(context.Background(), Call{Arguments: json.RawMessage(args)})
	}
	bad := call(`{"taskId":"task_1","approvalId":"ap_1","inputFrom":1000}`)
	if !bad.IsError {
		t.Fatalf("wanted refused read: %+v", bad)
	}
	good := call(`{"taskId":"task_1"}`)
	var v struct {
		Report service.Report `json:"report"`
		Cut    *reportCut     `json:"reportCut"`
	}
	if err := json.Unmarshal([]byte(good.Text), &v); err != nil {
		t.Fatal(err)
	}
	t.Logf("refusal=%s; next read findings=%d run=%d cut=%+v", bad.Text, len(v.Report.Findings), len(v.Report.Run), v.Cut)
	if v.Cut != nil && v.Cut.ShownAt != "" {
		t.Fatal("mcp.R109 treated an unseen report as a repeat after a refused read")
	}
}

// The same refusal through a real temporary daemon and MCP connection.
func TestRefusedReadShowsNoReportOverMCP(t *testing.T) {
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	id, ids := waitingTask(t, p, store, `{"command":"true"}`)
	ctx := context.Background()
	tk, err := store.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	r := typicalReview().Report
	obs := []task.Observation{{Kind: task.ObsReport, AttemptID: tk.AttemptID, Report: &task.ObservedReport{Outcome: r.Outcome, Summary: r.Summary, Branch: r.Branch, Outputs: r.Typed}}}
	if err := store.Import(ctx, c.SessionID, 2, 3, obs); err != nil {
		t.Fatal(err)
	}
	fails(t, use(t, p, "task", map[string]any{"taskId": id, "approvalId": ids[0], "inputFrom": 1000}, nil), service.InvalidArgument)
	got := ok(t, use(t, p, "task", map[string]any{"taskId": id}, nil))
	if cut, _ := got["reportCut"].(map[string]any); cut != nil && cut["shownAt"] != nil {
		t.Fatalf("first successful read was marked already shown: %v", cut)
	}
}

// Cuts account for every missing list item; a changed report time on the
// same attempt, another caller, and eviction each show a first read.
func TestReportCutBoundaries(t *testing.T) {
	r := *typicalReview().Report
	r.Summary = strings.Repeat("<>&\"\\\n中文", 1000)
	original, _ := json.Marshal(r)
	got, cut := cutReport(r, ReportShownMax)
	b, _ := json.Marshal(got)
	if len(b) > ReportShownMax || cut.Bytes != len(original) || cut.Next != reportNext {
		t.Fatalf("wire size/cut: %d %+v", len(b), cut)
	}
	for name, pair := range map[string][2]int{"findings": {len(r.Findings), len(got.Findings)}, "run": {len(r.Run), len(got.Run)}, "notRun": {len(r.NotRun), len(got.NotRun)}, "toolFeedback": {len(r.ToolFeedback), len(got.ToolFeedback)}} {
		if pair[0]-pair[1] != cut.Left[name] {
			t.Fatalf("silent omission %s", name)
		}
	}
	after, _ := json.Marshal(r)
	if !reflect.DeepEqual(original, after) {
		t.Fatal("report mutated")
	}
	s := newShownReports()
	now := time.Now()
	s.show("me", "task_1", r, false, now)
	newer := r
	newer.CreatedAt = "2026-11-16T10:00:00.123456790Z"
	for _, tc := range []struct {
		who string
		r   service.Report
	}{{"me", newer}, {"other", r}} {
		_, c := s.show(tc.who, "task_1", tc.r, false, now)
		if c == nil || c.ShownAt != "" {
			t.Fatalf("hidden new report/caller: %+v", c)
		}
	}
	for i := 0; i < maxShownReports; i++ {
		s.show(fmt.Sprintf("caller%d", i), "task_1", r, false, now)
	}
	if len(s.seen) != maxShownReports || len(s.order) != maxShownReports {
		t.Fatal("unbounded memory")
	}
	if _, c := s.show("me", "task_1", r, false, now); c == nil || c.ShownAt != "" {
		t.Fatal("evicted report hidden")
	}
	full := detail(typicalReview(), false, true, true)
	if !reflect.DeepEqual(full.Report, typicalReview().Report) || full.ReportCut != nil {
		t.Fatal("executor report changed")
	}
}

// A report's files count in the cut: eight long names fit the bound after
// the cut, which leaves out whole file entries from the end and counts
// them; the whole report keeps them all.
func TestReportCutCountsFiles(t *testing.T) {
	var items []service.File
	for i := range 8 {
		name := fmt.Sprintf("%d", i) + strings.Repeat("&", 127)
		items = append(items, service.File{Name: name, Type: "text/plain", Size: 1, Path: "/state/files/in/fu_" + strings.Repeat("0", 24) + "/" + name})
	}
	r := service.Report{Outcome: "succeeded", Summary: "Done.", Files: &service.FileList{Note: "They go when this task's context closes.", Items: items}}
	got, cut := cutReport(r, ReportShownMax)
	if cut == nil || reportSize(got) > ReportShownMax || cut.Left["files"] == 0 || len(got.Files.Items)+cut.Left["files"] != 8 {
		t.Fatalf("cut = %+v, size %d", cut, reportSize(got))
	}
	if got.Files.Items[0].Name != items[0].Name || len(r.Files.Items) != 8 {
		t.Fatal("the cut did not keep the first file, or changed the whole report")
	}
}

// A repeated read of a report with files omits them all and counts them,
// as it does every list: it is never larger than the first read.
func TestRepeatReadCountsFiles(t *testing.T) {
	var items []service.File
	for i := range 8 {
		name := fmt.Sprintf("%d", i) + strings.Repeat("&", 127)
		items = append(items, service.File{Name: name, Type: "text/plain", Size: 1, Path: "/state/files/in/fu_" + strings.Repeat("0", 24) + "/" + name})
	}
	r := service.Report{AttemptID: "att_1", CreatedAt: "t", Outcome: "succeeded", Summary: "Done.", Files: &service.FileList{Note: "They go when this task's context closes.", Items: items}}
	shown := newShownReports()
	now := time.Now()
	first, _ := shown.show("who", "task_1", r, false, now)
	again, cut := shown.show("who", "task_1", r, false, now.Add(time.Minute))
	if cut == nil || again.Files != nil || cut.Left["files"] != 8 {
		t.Fatalf("repeat = files %+v, cut %+v", again.Files, cut)
	}
	if reportSize(again) > reportSize(first) {
		t.Fatalf("the repeat is %d bytes, the first read %d", reportSize(again), reportSize(first))
	}
}
