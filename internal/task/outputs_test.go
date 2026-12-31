package task

import (
	"reflect"
	"testing"

	"github.com/cuejack/cuejack/internal/outputs"
)

// A journal from another version has typed fields that do not check.
func TestResultKeepsTypedOutputs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const head = "0123456789abcdef0123456789abcdef01234567"
	typed := outputs.Typed{Verdict: outputs.NOGO, Head: head, Run: []string{"make check: pass"},
		Findings: []outputs.Finding{{ID: "F1", Severity: "P2", Location: "a.go:1", Scenario: "empty input", Cause: "unknown is not no"}},
		NotRun:   []outputs.NotRun{{Check: "make race", Reason: "no shared state"}}}
	review := f.delegate("k1", "review")
	ses := f.session(review)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsReport, AttemptID: a.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "two findings", Outputs: typed}},
		Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a)})
	got := f.get(review.ID).Result
	if got == nil || got.Outputs.Verdict != outputs.NOGO || got.Outputs.Head != head || len(got.Outputs.Findings) != 1 ||
		got.Outputs.Findings[0] != typed.Findings[0] || got.Outputs.Run[0] != "make check: pass" || got.Outputs.NotRun[0] != typed.NotRun[0] {
		t.Fatalf("result = %+v", got)
	}
	if n := f.notices(); len(n) != 1 || n[0].Verdict != outputs.NOGO || n[0].Head != head ||
		!reflect.DeepEqual(n[0].ReportParts, ReportParts{Findings: []outputs.Finding{{ID: "F1", Severity: "P2", Location: "a.go:1", Scenario: "empty input"}}, NotRun: 1}) {
		t.Fatalf("notices = %+v", n)
	}

	bad := f.delegate("k2", "review again", func(d *Delegate) { d.ContextID, d.Profile, d.Cwd = review.ContextID, "", "" })
	b := f.start(ses)
	if b == nil || b.TaskID != bad.ID {
		t.Fatalf("attempt = %+v", b)
	}
	f.observe(ses, Observation{Kind: ObsReport, AttemptID: b.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "looks fine",
		Outputs: outputs.Typed{Verdict: "go", Head: head}}})
	if got := f.get(bad.ID); got.State != Completed || got.Result == nil || got.Result.Summary != "looks fine" || !reflect.DeepEqual(got.Result.Outputs, outputs.Typed{}) {
		t.Fatalf("invalid typed fields = %+v", got.Result)
	}
	// The event says why they are unknown.
	events, err := f.s.Events(f.ctx, bad.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		found = found || (e.Kind == "report.recorded" && e.Detail == "succeeded; typed fields unknown: verdict must be GO or NOGO")
	}
	if !found {
		t.Fatalf("events = %+v", events)
	}
}
