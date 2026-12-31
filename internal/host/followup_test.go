package host_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/host"
)

func (e *env) followUp(task, attempt, message, text string) (host.FollowUpView, error) {
	var v host.FollowUpView
	err := e.call(host.MethodFollowUp, host.FollowUpParams{Control: ctl(task, attempt), MessageID: message, Text: text}, &v)
	return v, err
}

func (e *env) report(attempt, summary string) (host.ReportResult, error) {
	var r host.ReportResult
	err := e.call(host.MethodReport, host.ReportParams{Incarnation: "inc_test",
		Report: host.Report{AttemptID: attempt, Outcome: "succeeded", Summary: summary}}, &r)
	return r, err
}

// A followUp held for a running turn is shown in place of its first
// report, once: the refusal carries every held message, the next report
// is recorded, and a followUp after the report is not held. A restarted
// host still knows what it showed.
func TestFollowUpShownInPlaceOfTheReport(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-follow-1", "fake:slow")
	e.phase(host.PhaseRunning)
	if err := e.call(host.MethodFollowUp, host.FollowUpParams{Control: host.Control{Incarnation: "inc_old", TaskID: "task-1", AttemptID: "att-1"},
		MessageID: "msg_1", Text: "x"}, nil); rpcCode(err) != host.CodeStale {
		t.Fatalf("stale incarnation = %v", err)
	}
	if v, err := e.followUp("task-1", "att-0", "msg_0", "not this turn"); err != nil || v.Held || !strings.Contains(v.Reason, "did not run") {
		t.Fatalf("other attempt = %+v %v", v, err)
	}
	for _, m := range []string{"msg_1", "msg_2"} {
		if v, err := e.followUp("task-1", "att-1", m, "Message "+m+": also check the docs"); err != nil || !v.Held || v.Shown {
			t.Fatalf("hold %s = %+v %v", m, v, err)
		}
	}
	if v, err := e.followUp("task-1", "att-1", "msg_1", "Message msg_1: also check the docs"); err != nil || !v.Held {
		t.Fatalf("repeat = %+v %v", v, err)
	}
	if _, err := e.followUp("task-1", "att-2", "msg_1", "x"); rpcCode(err) != host.CodeConflict {
		t.Fatalf("held for another attempt = %v", err)
	}
	if n := e.count(host.RecFollowUpHeld); n != 2 {
		t.Fatalf("%d held records\n%s", n, e.dump())
	}
	_, err := e.report("att-1", "done")
	var rpc *acp.RPCError
	if rpcCode(err) != host.CodeFollowUp || !errors.As(err, &rpc) ||
		!strings.HasPrefix(rpc.Message, "Not recorded: 2 messages wait for this task. Read them, handle them, then call task_done again.") ||
		!strings.Contains(rpc.Message, "Message msg_1:") || !strings.Contains(rpc.Message, "Message msg_2:") ||
		strings.Index(rpc.Message, "msg_1") > strings.Index(rpc.Message, "msg_2") {
		t.Fatalf("first report = %v", err)
	}
	if e.count(host.RecReport) != 0 || e.count(host.RecFollowUpShown) != 1 {
		t.Fatalf("the refused report was recorded\n%s", e.dump())
	}
	if v, err := e.followUp("task-1", "att-1", "msg_1", "Message msg_1: also check the docs"); err != nil || !v.Held || !v.Shown {
		t.Fatalf("after it was shown = %+v %v", v, err)
	}
	if r, err := e.report("att-1", "done, docs checked"); err != nil || r.Seq == 0 || r.Duplicate {
		t.Fatalf("second report = %+v %v", r, err)
	}
	if v, err := e.followUp("task-1", "att-1", "msg_3", "too late"); err != nil || v.Held || v.Reason != "the turn reported first" {
		t.Fatalf("after the report = %+v %v", v, err)
	}
	if e.count(host.RecFollowUpHeld) != 2 || e.count(host.RecFollowUpShown) != 1 {
		t.Fatalf("records after the report\n%s", e.dump())
	}
	e.killHost()
	e.start()
	if v, err := e.followUp("task-1", "att-1", "msg_2", "Message msg_2: also check the docs"); err != nil || !v.Held || !v.Shown {
		t.Fatalf("after a restart = %+v %v", v, err)
	}
}

// With nothing held a report is recorded at once; a cancel keeps its
// priority over a held followUp, which is then never shown.
func TestFollowUpYieldsToCancel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-follow-1", "fake:slow")
	e.phase(host.PhaseRunning)
	if v, err := e.followUp("task-1", "att-1", "msg_1", "wait for me"); err != nil || !v.Held {
		t.Fatalf("hold = %+v %v", v, err)
	}
	if _, err := e.call2(host.MethodCancel, host.CancelParams{Control: ctl("task-1", "att-1"), Nonce: "nonce-follow-1"}); err != nil {
		t.Fatal(err)
	}
	if v, err := e.followUp("task-1", "att-1", "msg_2", "after the cancel"); err != nil || v.Held {
		t.Fatalf("hold after the cancel = %+v %v", v, err)
	}
	if r, err := e.report("att-1", "stopped"); err != nil || r.Seq == 0 {
		t.Fatalf("report after the cancel = %+v %v", r, err)
	}
	if e.count(host.RecFollowUpShown) != 0 {
		t.Fatalf("a followUp was shown after a cancel\n%s", e.dump())
	}
	e.phase(host.PhaseCancelled)
	e.mustPrompt("task-2", "att-2", "nonce-follow-2", "fake:slow")
	e.phase(host.PhaseRunning)
	if r, err := e.report("att-2", "nothing waits"); err != nil || r.Seq == 0 {
		t.Fatalf("report with nothing held = %+v %v", r, err)
	}
}

// Held followUps whose refusal would not fit the link are shown in
// batches, oldest first: each refusal stays far below acp.MaxFrame, only
// what it carries is marked shown, and the report is recorded after the
// last batch. Text that escapes to six bytes per byte counts as such.
func TestFollowUpsShownInBatchesThatFit(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-batch-1", "fake:slow")
	e.phase(host.PhaseRunning)
	if _, err := e.followUp("task-1", "att-1", "msg_big", strings.Repeat("x", host.MaxFollowUpText+1)); rpcCode(err) != acp.CodeInvalidParams {
		t.Fatalf("text over the bound = %v", err)
	}
	const n = 65
	for i := range n {
		text := fmt.Sprintf("<%02d>", i) + strings.Repeat("x", 256<<10)
		if i == 0 {
			text = "<00>" + strings.Repeat("\x01", 256<<10) // six bytes each in JSON
		}
		if v, err := e.followUp("task-1", "att-1", fmt.Sprintf("msg_%02d", i), text); err != nil || !v.Held {
			t.Fatalf("hold %d = %+v %v", i, v, err)
		}
	}
	next := 0
	for refusals := 0; ; refusals++ {
		_, err := e.report("att-1", "done")
		if err == nil {
			break
		}
		var rpc *acp.RPCError
		if !errors.As(err, &rpc) || rpc.Code != host.CodeFollowUp || refusals > n {
			t.Fatalf("report %d = %v", refusals, err)
		}
		b, _ := json.Marshal(rpc.Message)
		if len(b) > acp.MaxFrame/4 {
			t.Fatalf("refusal of %d encoded bytes", len(b))
		}
		for strings.Contains(rpc.Message, fmt.Sprintf("<%02d>", next)) {
			next++
		}
		if refusals == 0 && (next != 1 || strings.Contains(rpc.Message, "<01>")) {
			t.Fatalf("the escaped text did not go alone: first batch ends at %d", next)
		}
		if next < n && !strings.Contains(rpc.Message, "more wait: the next call shows them.") {
			t.Fatalf("refusal %d does not say more wait", refusals)
		}
	}
	if next != n || e.count(host.RecReport) != 1 || e.count(host.RecFollowUpShown) < 3 {
		t.Fatalf("shown %d of %d in %d batches", next, n, e.count(host.RecFollowUpShown))
	}
}

// Held texts over one refusal come in two batches, each shown once, also
// after the host restarts.
func TestFollowUpBatchesSurviveARestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-batch-1", "fake:slow")
	e.phase(host.PhaseRunning)
	for i := range 5 {
		if v, err := e.followUp("task-1", "att-1", fmt.Sprint("msg_", i), fmt.Sprint("part", i, " ")+strings.Repeat("x", 240<<10)); err != nil || !v.Held {
			t.Fatal(i, v, err)
		}
	}
	if _, err := e.report("att-1", "done"); rpcCode(err) != host.CodeFollowUp || !strings.Contains(err.Error(), "part0") || strings.Contains(err.Error(), "part4") {
		t.Fatalf("the first batch: %.200v", err)
	}
	if _, err := e.report("att-1", "again"); rpcCode(err) != host.CodeFollowUp || strings.Contains(err.Error(), "part0") || !strings.Contains(err.Error(), "part4") {
		t.Fatalf("the second batch: %.200v", err)
	}
	e.killHost()
	e.start()
	if v, err := e.followUp("task-1", "att-1", "msg_4", "repeat"); err != nil || !v.Shown {
		t.Fatalf("after the restart: %+v %v", v, err)
	}
}
