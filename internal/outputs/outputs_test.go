package outputs_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/outputs"
)

const head = "0123456789abcdef0123456789abcdef01234567"

func TestTypedFieldsCheck(t *testing.T) {
	finding := func(f func(*outputs.Finding)) outputs.Typed {
		x := outputs.Finding{ID: "F1", Severity: "P1", Location: "a.go:1", Scenario: "empty input"}
		f(&x)
		return outputs.Typed{Verdict: outputs.NOGO, Head: head, Findings: []outputs.Finding{x}}
	}
	feedback := outputs.ToolFeedback{Tool: "make race", Problem: "no progress output", Suggestion: "print the package"}
	t300 := strings.Repeat("t", outputs.MaxFeedbackText)
	long := outputs.ToolFeedback{Tool: t300, Problem: t300, Suggestion: t300}
	for name, c := range map[string]struct {
		in   outputs.Typed
		want string
	}{
		"none":            {outputs.Typed{}, ""},
		"worker":          {outputs.Typed{Head: head, Run: []string{"make check: pass"}, NotRun: []outputs.NotRun{{Check: "make race", Reason: "docs only"}}}, ""},
		"reviewer":        {finding(func(*outputs.Finding) {}), ""},
		"sha256 head":     {outputs.Typed{Verdict: outputs.GO, Head: strings.Repeat("a", 64)}, ""},
		"lowercase go":    {outputs.Typed{Verdict: "go", Head: head}, "verdict must be GO or NOGO"},
		"short head":      {outputs.Typed{Head: head[:12]}, "head must be the full commit sha"},
		"upper head":      {outputs.Typed{Head: strings.ToUpper(head)}, "head must be the full commit sha"},
		"verdict no head": {outputs.Typed{Verdict: outputs.GO}, "a verdict needs head"},
		"no id":           {finding(func(f *outputs.Finding) { f.ID = "" }), "findings[0].id must be"},
		"spaced id":       {finding(func(f *outputs.Finding) { f.ID = "F 1" }), "findings[0].id must be"},
		"severity":        {finding(func(f *outputs.Finding) { f.Severity = "high" }), "findings[0].severity must be P1, P2 or P3"},
		"no location":     {finding(func(f *outputs.Finding) { f.Location = " " }), "findings[0].location must be"},
		"no scenario":     {finding(func(f *outputs.Finding) { f.Scenario = "" }), "findings[0].scenario must be"},
		"long cause":      {finding(func(f *outputs.Finding) { f.Cause = strings.Repeat("c", outputs.MaxItem+1) }), "findings[0].cause must be at most"},
		"fix":             {finding(func(f *outputs.Finding) { f.Fix = "treat unknown as unknown" }), ""},
		"long fix":        {finding(func(f *outputs.Finding) { f.Fix = strings.Repeat("f", outputs.MaxItem+1) }), "findings[0].fix must be at most"},
		"twice": {outputs.Typed{Findings: []outputs.Finding{{ID: "F1", Severity: "P1", Location: "a", Scenario: "s"},
			{ID: "F1", Severity: "P2", Location: "b", Scenario: "t"}}}, `findings[1].id "F1" is used twice`},
		"empty run":    {outputs.Typed{Run: []string{""}}, "run[0] must be"},
		"no reason":    {outputs.Typed{NotRun: []outputs.NotRun{{Check: "make race"}}}, "notRun[0].reason must be"},
		"many checks":  {outputs.Typed{Run: make([]string, outputs.MaxChecks+1)}, "at most 100 items"},
		"many finding": {outputs.Typed{Findings: make([]outputs.Finding, outputs.MaxFindings+1)}, "at most 50 findings"},
		"feedback":     {outputs.Typed{ToolFeedback: []outputs.ToolFeedback{feedback}}, ""},
		"feedback max": {outputs.Typed{ToolFeedback: slices.Repeat([]outputs.ToolFeedback{long}, outputs.MaxToolFeedback)}, ""},
		"many feedback": {outputs.Typed{ToolFeedback: slices.Repeat([]outputs.ToolFeedback{feedback}, outputs.MaxToolFeedback+1)},
			"toolFeedback holds at most 5 items"},
		"long problem": {outputs.Typed{ToolFeedback: []outputs.ToolFeedback{{Tool: "git", Problem: long.Problem + "x", Suggestion: "s"}}},
			"toolFeedback[0].problem must be 1 to 300 bytes"},
		"no suggestion": {outputs.Typed{ToolFeedback: []outputs.ToolFeedback{{Tool: "git", Problem: "p", Suggestion: " "}}},
			"toolFeedback[0].suggestion must be 1 to 300 bytes"},
	} {
		err := c.in.Check()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	// The whole set is bounded in encoded bytes.
	var big outputs.Typed
	for range outputs.MaxChecks {
		big.Run = append(big.Run, strings.Repeat("r", outputs.MaxItem))
		big.NotRun = append(big.NotRun, outputs.NotRun{Check: strings.Repeat("c", outputs.MaxItem), Reason: strings.Repeat("r", outputs.MaxItem)})
	}
	if err := big.Check(); err == nil || !strings.Contains(err.Error(), "bytes encoded") {
		t.Fatalf("big: %v", err)
	}
}

// Absent fields stay absent when encoded: an unknown verdict is never
// written as a value.
func TestEmptyTypedEncodesAsNothing(t *testing.T) {
	b, _ := json.Marshal(outputs.Typed{})
	if string(b) != "{}" {
		t.Fatalf("empty = %s", b)
	}
}

func TestHeadMarkIsBoundedApart(t *testing.T) {
	typed := outputs.Typed{Head: strings.Repeat("a", 40)}
	for len(typed.Run) < outputs.MaxChecks {
		typed.Run = append(typed.Run, strings.Repeat("x", outputs.MaxItem))
	}
	for i := 0; i < 14; i++ {
		typed.NotRun = append(typed.NotRun, outputs.NotRun{Check: strings.Repeat("x", outputs.MaxItem), Reason: strings.Repeat("x", outputs.MaxItem)})
	}
	raw, _ := json.Marshal(typed)
	last := &typed.NotRun[len(typed.NotRun)-1]
	last.Reason = last.Reason[:len(last.Reason)-(len(raw)-outputs.MaxBytes)]
	if raw, _ = json.Marshal(typed); len(raw) != outputs.MaxBytes || typed.Check() != nil {
		t.Fatalf("at the budget: %d bytes, %v", len(raw), typed.Check())
	}
	typed.HeadUnverified = strings.Repeat("m", outputs.MaxItem)
	if err := typed.Check(); err != nil {
		t.Fatalf("with the mark: %v", err)
	}
	typed.HeadUnverified += "m"
	if err := typed.Check(); err == nil {
		t.Fatal("a mark over MaxItem is valid")
	}
	if err := (outputs.Typed{HeadUnverified: "x"}).Check(); err == nil {
		t.Fatal("a mark without a head is valid")
	}
}
