// Package outputs holds the typed fields of an executor's task_done report
// (a reviewer's verdict and findings, the head it saw, the checks it ran and
// did not run, its feedback on the tools) and their one validator. The host checks them before it
// journals a report; the ledger keeps them with the result; views show them.
// An absent field is unknown: nothing here defaults a verdict.
package outputs

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Verdicts.
const (
	GO   = "GO"
	NOGO = "NOGO"
)

// Bounds of one report's typed fields.
const (
	MaxFindings = 50
	MaxChecks   = 100
	MaxItem     = 2 << 10
	MaxID       = 64
	// MaxToolFeedback and MaxFeedbackText bound the toolFeedback list.
	MaxToolFeedback = 5
	MaxFeedbackText = 300
	// MaxBytes bounds the executor's typed fields as JSON encodes them;
	// the host's headUnverified is bounded apart, by MaxItem.
	MaxBytes = 256 << 10
)

// Typed are the optional typed fields of a report. A worker gives Head, Run
// and NotRun; a reviewer also gives Verdict and Findings. Any executor may
// give ToolFeedback.
type Typed struct {
	Verdict string `json:"verdict,omitempty"`
	Head    string `json:"head,omitempty"`
	// HeadUnverified says why Head was not found to be a commit of the
	// session's repository. Only the host sets it.
	HeadUnverified string         `json:"headUnverified,omitempty"`
	Findings       []Finding      `json:"findings,omitempty"`
	Run            []string       `json:"run,omitempty"`
	NotRun         []NotRun       `json:"notRun,omitempty"`
	ToolFeedback   []ToolFeedback `json:"toolFeedback,omitempty"`
}

// Finding is one reviewer finding. ID stays the same for the same finding
// in a later round; Cause names the rule behind it; Fix is a suggested
// fix, which the worker weighs against the cause.
type Finding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Location string `json:"location"`
	Scenario string `json:"scenario"`
	Evidence string `json:"evidence,omitempty"`
	Cause    string `json:"cause,omitempty"`
	Fix      string `json:"fix,omitempty"`
}

// NotRun is a check that was not run, with the reason.
type NotRun struct {
	Check  string `json:"check"`
	Reason string `json:"reason"`
}

// ToolFeedback is a tool or step that got in the executor's way: the tool
// or command, the problem, and a suggestion.
type ToolFeedback struct {
	Tool       string `json:"tool"`
	Problem    string `json:"problem"`
	Suggestion string `json:"suggestion"`
}

var sha = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// IDs are the findings' ids in order.
func (t Typed) IDs() []string {
	out := make([]string, 0, len(t.Findings))
	for _, f := range t.Findings {
		out = append(out, f.ID)
	}
	return out
}

// Check returns the first invalid field, named so the executor can fix it.
func (t Typed) Check() error {
	switch t.Verdict {
	case "", GO, NOGO:
	default:
		return fmt.Errorf("verdict must be GO or NOGO")
	}
	if t.Head != "" && !sha.MatchString(t.Head) {
		return fmt.Errorf("head must be the full commit sha (git rev-parse HEAD), 40 or 64 lowercase hex digits")
	}
	if t.HeadUnverified != "" && (t.Head == "" || len(t.HeadUnverified) > MaxItem) {
		return fmt.Errorf("headUnverified needs a head and at most %d bytes", MaxItem)
	}
	if t.Verdict != "" && t.Head == "" {
		return fmt.Errorf("a verdict needs head: the full sha of the commit you reviewed")
	}
	if len(t.Findings) > MaxFindings {
		return fmt.Errorf("at most %d findings", MaxFindings)
	}
	seen := map[string]bool{}
	for i, f := range t.Findings {
		at := fmt.Sprintf("findings[%d]", i)
		switch {
		case f.ID == "" || len(f.ID) > MaxID || strings.ContainsAny(f.ID, " \t\r\n"):
			return fmt.Errorf("%s.id must be 1 to %d bytes without spaces", at, MaxID)
		case seen[f.ID]:
			return fmt.Errorf("%s.id %q is used twice", at, f.ID)
		case f.Severity != "P1" && f.Severity != "P2" && f.Severity != "P3":
			return fmt.Errorf("%s.severity must be P1, P2 or P3", at)
		}
		seen[f.ID] = true
		for _, s := range []struct {
			name, value string
			required    bool
		}{{"location", f.Location, true}, {"scenario", f.Scenario, true}, {"evidence", f.Evidence, false}, {"cause", f.Cause, false}, {"fix", f.Fix, false}} {
			if err := item(at+"."+s.name, s.value, s.required); err != nil {
				return err
			}
		}
	}
	if len(t.Run) > MaxChecks || len(t.NotRun) > MaxChecks {
		return fmt.Errorf("run and notRun hold at most %d items each", MaxChecks)
	}
	for i, s := range t.Run {
		if err := item(fmt.Sprintf("run[%d]", i), s, true); err != nil {
			return err
		}
	}
	for i, n := range t.NotRun {
		if err := item(fmt.Sprintf("notRun[%d].check", i), n.Check, true); err != nil {
			return err
		}
		if err := item(fmt.Sprintf("notRun[%d].reason", i), n.Reason, true); err != nil {
			return err
		}
	}
	if len(t.ToolFeedback) > MaxToolFeedback {
		return fmt.Errorf("toolFeedback holds at most %d items", MaxToolFeedback)
	}
	for i, f := range t.ToolFeedback {
		for _, s := range []struct{ name, value string }{{"tool", f.Tool}, {"problem", f.Problem}, {"suggestion", f.Suggestion}} {
			if strings.TrimSpace(s.value) == "" || len(s.value) > MaxFeedbackText {
				return fmt.Errorf("toolFeedback[%d].%s must be 1 to %d bytes", i, s.name, MaxFeedbackText)
			}
		}
	}
	// The host's mark has its own bound (MaxItem, above), so it never
	// pushes valid executor fields over theirs.
	own := t
	own.HeadUnverified = ""
	if b, _ := json.Marshal(own); len(b) > MaxBytes {
		return fmt.Errorf("the typed fields are %d bytes encoded; at most %d", len(b), MaxBytes)
	}
	return nil
}

func item(name, value string, required bool) error {
	if (required && strings.TrimSpace(value) == "") || len(value) > MaxItem {
		if required {
			return fmt.Errorf("%s must be 1 byte to %d KiB", name, MaxItem>>10)
		}
		return fmt.Errorf("%s must be at most %d KiB", name, MaxItem>>10)
	}
	return nil
}
