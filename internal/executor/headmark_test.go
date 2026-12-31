package executor_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

func TestTranscriptEntryKeepsTheHeadMark(t *testing.T) {
	why := "not a commit in the repository of the work tree"
	raw, _ := json.Marshal(map[string]any{"taskId": "task_x", "attemptId": "att_x", "report": map[string]any{"attemptId": "att_x", "outcome": "succeeded", "summary": "done", "verdict": "GO", "head": strings.Repeat("a", 40), "headUnverified": why}})
	rec := host.Record{Seq: 1, Turn: 1, Type: host.RecReport, Data: raw}
	for i := 0; i < 2; i++ {
		o, ok, err := executor.Observe(plugins, rec)
		if err != nil || !ok || o.Report == nil {
			t.Fatal(o, ok, err)
		}
		if o.Report.Outputs.HeadUnverified != why {
			t.Fatalf("outputs=%+v", o.Report.Outputs)
		}
		var entry struct {
			Report struct{ Head, HeadUnverified string }
		}
		if err := json.Unmarshal(o.Entry, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Report.HeadUnverified != why {
			t.Errorf("replay=%d: transcript head=%q mark=%q", i, entry.Report.Head, entry.Report.HeadUnverified)
		}
	}
}

// Valid typed fields fill the 256 KiB budget.
func TestHeadMarkIsBudgetedApart(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:idle")
	d := e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	dir := e.hostDir(tk)
	h, err := hello(dir)
	if err != nil {
		t.Fatal(err)
	}
	l, err := host.Dial(filepath.Join(dir, host.SocketFile))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	typed := outputs.Typed{Verdict: outputs.GO, Head: strings.Repeat("a", 40)}
	for i := 0; i < 100; i++ {
		typed.Run = append(typed.Run, strings.Repeat("x", 2048))
	}
	for i := 0; i < 14; i++ {
		typed.NotRun = append(typed.NotRun, outputs.NotRun{Check: strings.Repeat("x", 2048), Reason: strings.Repeat("x", 2048)})
	}
	raw, _ := json.Marshal(typed)
	trim := len(raw) - (outputs.MaxBytes - 1)
	typed.NotRun[13].Reason = typed.NotRun[13].Reason[:2048-trim]
	raw, _ = json.Marshal(typed)
	if err := typed.Check(); err != nil {
		t.Fatalf("before host %d bytes: %v", len(raw), err)
	}
	r := host.Report{AttemptID: d.AttemptID, Outcome: "succeeded", Summary: "valid report at byte bound", Typed: typed}
	var result host.ReportResult
	err = l.Call(e.ctx, host.MethodReport, host.ReportParams{Incarnation: h.Incarnation, Report: r}, &result)
	if err == nil {
		t.Fatal("expected one refusal")
	}
	if err = l.Call(e.ctx, host.MethodReport, host.ReportParams{Incarnation: h.Incarnation, Report: r}, &result); err != nil {
		t.Fatal(err)
	}
	t.Logf("valid executor typed JSON=%d bytes; host reply=%+v", len(raw), result)
	got := e.wait(tk, "completed", state(task.Completed))
	if got.Report == nil || got.Report.Head != typed.Head || got.Report.HeadUnverified == "" || len(got.Report.Run) != 100 {
		t.Fatalf("host-added mark lost typed report: %+v", got.Report)
	}
}
