package claude

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// The state the Mod reports decides working or idle; activity comes back
// only when asked for. Without a report from the current waiter, or with a
// report whose Mod saw no turn start or end since it loaded (a rebuilt ring),
// there is no trusted current state: the session is unverifiable, never
// idle, and a rebuilt ring has no time.
func TestObserveReadsTheModsRing(t *testing.T) {
	ctx := context.Background()
	working := json.RawMessage(`{"state":"working","turnId":"t1","running":true,"prompt":"go","steps":[{"tool":"Bash","result":"ok"},{"tool":"Edit","result":"no","error":true}],"name":"api work","at":"2026-10-07T04:00:00Z"}`)
	rebuilt := json.RawMessage(`{"turnId":"","prompt":"old","steps":[],"text":"done","rebuilt":true,"name":null}`)
	idle := json.RawMessage(`{"state":"idle","name":null}`)
	targets := []harness.Target{{Native: "s1", Report: working}, {Native: "s2"}, {Native: "s3", Report: rebuilt}, {Native: "s4", Report: idle}}
	got := Plugin{}.Observe(ctx, nil, targets, true)
	if got["s1"].Status != task.StatusWorking || got["s1"].Activity == nil || got["s1"].Activity.Prompt != "go" ||
		len(got["s1"].Activity.Steps) != 2 || got["s1"].Activity.Steps[1] != "Edit (error): no" {
		t.Fatalf("%+v", got["s1"])
	}
	if got["s2"].Status != task.StatusUnverifiable || !strings.Contains(got["s2"].Why, "not reported") || got["s2"].Activity != nil {
		t.Fatalf("no report must not read as idle: %+v", got["s2"])
	}
	if o := got["s3"]; o.Status != task.StatusUnverifiable || !o.LastActive.IsZero() || o.Activity == nil || o.Activity.Running ||
		!strings.Contains(o.Activity.Ended, "unknown") {
		t.Fatalf("a rebuilt ring must not imply idle nor carry a time: %+v %+v", o, o.Activity)
	}
	if got["s4"].Status != task.StatusIdle {
		t.Fatalf("%+v", got["s4"])
	}
	if o := (Plugin{}).Observe(ctx, nil, targets[:1], false)["s1"]; o.Activity != nil {
		t.Fatal("activity without asking", o)
	}
	if got["s1"].LastActive.Format("15:04") != "04:00" {
		t.Fatal("the ring's time is the last activity", got)
	}
	// The name is the reported one with its source: a custom title (or a
	// name from a Mod that reports no source) is the user's, Claude Code's
	// own title is auto; none before either.
	if name, _ := (Plugin{}).SessionName(ctx, nil, targets[0]); name != (harness.Name{Text: "api work", Source: harness.NameUser}) {
		t.Fatal(name)
	}
	if name, _ := (Plugin{}).SessionName(ctx, nil, targets[1]); name != (harness.Name{}) {
		t.Fatal(name)
	}
	auto := harness.Target{Native: "s5", Report: json.RawMessage(`{"state":"idle","name":"Fix the parser","nameSource":"auto"}`)}
	if name, _ := (Plugin{}).SessionName(ctx, nil, auto); name != (harness.Name{Text: "Fix the parser", Source: harness.NameAuto}) {
		t.Fatal(name)
	}
	user := harness.Target{Native: "s6", Report: json.RawMessage(`{"state":"idle","name":"api work","nameSource":"user"}`)}
	if name, _ := (Plugin{}).SessionName(ctx, nil, user); name != (harness.Name{Text: "api work", Source: harness.NameUser}) {
		t.Fatal(name)
	}
}

// A stopped session is idle with the reason why messages do not wake it, also
// when Claude Code's own newer record says idle; a record that says more wins.
func TestObserveSaysThatAStopHoldsMessages(t *testing.T) {
	stopped := harness.Target{Native: "s1", Report: json.RawMessage(`{"state":"idle","stopped":true,"at":"2026-10-07T04:00:00Z"}`)}
	at := func(status string) nativeView {
		return nativeView{live: &record{Status: status, StatusUpdatedAt: time.Date(2026, 10, 7, 4, 0, 1, 0, time.UTC).UnixMilli()}}
	}
	for status, want := range map[string]harness.Observation{
		"":        {Status: task.StatusIdle, Why: stoppedByHand},
		"idle":    {Status: task.StatusIdle, Why: stoppedByHand},
		"busy":    {Status: task.StatusWorking},
		"waiting": {Status: task.StatusWaitingOnUser, Why: "It waits for the user."},
	} {
		if o := observe(stopped, at(status), false); o.Status != want.Status || o.Why != want.Why {
			t.Errorf("record %q: %+v", status, o)
		}
	}
	// A Mod that loaded after the Stop has no state; the record says idle.
	reloaded := harness.Target{Native: "s1", Report: json.RawMessage(`{"rebuilt":true,"stopped":true}`)}
	if o := observe(reloaded, at("idle"), false); o.Status != task.StatusIdle || o.Why != stoppedByHand {
		t.Error(o)
	}
	reloaded.Silent = true
	if o := observe(reloaded, at("idle"), false); o.Why == stoppedByHand {
		t.Error("a silent Mod's stop is not known to hold", o)
	}
	working := harness.Target{Native: "s1", Report: json.RawMessage(`{"state":"working","stopped":true}`)}
	if o := observe(working, nativeView{}, false); o.Why != "" {
		t.Fatal(o)
	}
}

// The ended turn's answer is in the Mod's report; a running or interrupted turn
// has none, and a rebuilt ring does not say when or in which turn.
func TestObserveReplyIsTheRingsAnswer(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	for report, want := range map[string]harness.Reply{
		`{"state":"idle","turnId":"t1","ended":"end_turn","text":"It is ready.","at":"2026-12-24T09:00:00Z"}`: {ID: "t1", At: at, Text: "It is ready."},
		`{"state":"idle","turnId":"t1","ended":"aborted","text":"","at":"2026-12-24T09:00:00Z"}`:              {},
		`{"state":"working","turnId":"t2","running":true,"at":"2026-12-24T09:00:00Z"}`:                        {},
		`{"turnId":"","prompt":"old","text":"done","rebuilt":true}`:                                           {Text: "done"},
	} {
		target := harness.Target{Native: "s", Report: json.RawMessage(report)}
		if got := (Plugin{}).Observe(t.Context(), nil, []harness.Target{target}, false)["s"].Reply; got != want {
			t.Errorf("%s: %+v, want %+v", report, got, want)
		}
		if _, got := (Plugin{}).Turned(target.Report); got != want {
			t.Errorf("%s: reported %+v, want %+v", report, got, want)
		}
		if turn := turnOf(target); want.ID != "" && (turn == nil || turn.ID != want.ID || turn.Running) {
			t.Errorf("%s: the conversation's turn is %+v", report, turn)
		}
	}
}

func TestObserveStepIsTheRingsLatestTool(t *testing.T) {
	ctx := context.Background()
	working := json.RawMessage(`{"state":"working","turnId":"t1","running":true,"steps":[{"tool":"Bash","result":"ok"},{"tool":"Edit","result":"no","error":true}]}`)
	rebuilt := json.RawMessage(`{"turnId":"","prompt":"old","steps":[{"tool":"Read"}],"rebuilt":true}`)
	ended := json.RawMessage(`{"state":"idle","turnId":"t1","running":false,"steps":[{"tool":"Bash"}]}`)
	targets := []harness.Target{{Native: "s1", Report: working}, {Native: "s2", Report: rebuilt}, {Native: "s3", Report: ended},
		{Native: "s4", Report: working, Silent: true}}
	for _, activity := range []bool{false, true} {
		got := Plugin{}.Observe(ctx, nil, targets, activity)
		if got["s1"].Step.Line != "Edit (error): no" || got["s1"].Step.Label != "" || got["s2"].Step.Line != "" || got["s3"].Step.Line != "" || got["s4"].Step.Line != "" {
			t.Fatalf("activity %v: %+v", activity, got)
		}
	}
}

func TestOwnerInputTimingsNeedTheCurrentMod(t *testing.T) {
	p := Plugin{}
	for _, tc := range []struct {
		report string
		silent bool
		count  int
	}{
		{`{}`, false, 1}, {`{"timedInputs":true}`, false, 3}, {`{"timedInputs":true}`, true, 1},
	} {
		if got := p.InputTimings(harness.Target{Report: json.RawMessage(tc.report), Silent: tc.silent}); len(got) != tc.count {
			t.Fatal(got, tc)
		}
	}
}

func TestTurnedReadsTheModsRing(t *testing.T) {
	for _, c := range []struct {
		report string
		want   bool
	}{
		{`{"state":"idle","at":"2026-11-18T04:16:15Z"}`, false},
		{`{}`, false},
		{`not json`, false},
		{`{"state":"working","turnId":"t1","running":true}`, true},
		{`{"state":"idle","turnId":"t1","ended":"end_turn"}`, true},
		{`{"prompt":"work","rebuilt":true}`, true},
		{`{"turnId":"","rebuilt":true}`, true},
		{`{"state":"working"}`, true},
		{`{"state":"idle","name":"api work","nameSource":"user"}`, true},
		{`{"state":"idle","name":"Fix the parser","nameSource":"auto"}`, false},
		{`{"state":"idle","name":"a preview","nameSource":"preview"}`, false},
		{`{"state":"idle","name":"no source"}`, false},
		{`{"state":"idle","name":"","nameSource":"user"}`, false},
	} {
		if got, _ := (Plugin{}).Turned(json.RawMessage(c.report)); got != c.want {
			t.Errorf("Turned(%s) = %v, want %v", c.report, got, c.want)
		}
	}
	var _ harness.TurnGate = Plugin{}
}
