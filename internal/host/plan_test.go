package host

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/plan"
)

func TestPlanBoundsBeforeRaw(t *testing.T) {
	for _, text := range []string{strings.Repeat("中", 200), strings.Repeat("\x00<>&\"\\", 150)} {
		entries := make([]plan.Item, 75)
		for i := range entries {
			entries[i] = plan.Item{Content: text, Status: "pending", Priority: "medium"}
			if i%3 == 0 {
				entries[i].Status = "completed"
			}
			if i%3 == 1 {
				entries[i].Status = "in_progress"
			}
		}
		raw, _ := json.Marshal(map[string]any{"entries": entries, "sessionUpdate": "plan", "_meta": strings.Repeat("x", 3000)})
		var c compactor
		out := c.add(1, acp.Update{Kind: "plan", Raw: raw})
		if len(out) != 1 || out[0].Plan == nil || len(out[0].Raw) > 0 || out[0].Truncated {
			t.Fatal(out)
		}
		p := out[0].Plan
		b, _ := json.Marshal(p)
		if len(b) > plan.MaxBytes-plan.BindingReserve || p.Total != 75 || p.Completed != 25 || p.InProgress != 25 || len(p.Entries) > 50 || len(p.Entries) == 0 || p.Omitted != 75-len(p.Entries) {
			t.Fatalf("%d %+v", len(b), p)
		}
		for _, e := range p.Entries {
			if len(e.Content) > 300 || !utf8.ValidString(e.Content) || e.TextCut != len(text)-len(e.Content) {
				t.Fatal(e)
			}
		}
		// Typed journal and old raw records read through the same bounded path.
		for _, a := range []activity{out[0], {Kind: "plan", Raw: raw}} {
			data, _ := json.Marshal(a)
			r := Record{Type: RecActivity, Data: data}
			got, err := ActivityPlan(r)
			if err != nil || got == nil || !plan.Same(*got, *p) {
				t.Fatal(got, err)
			}
			e, ok, err := TranscriptEntry(r)
			if err != nil || !ok || e.Kind != "plan" || len(e.Plan) != len(p.Entries) {
				t.Fatal(e, ok, err)
			}
		}
	}
}

func TestPlanEmptyAndUnavailable(t *testing.T) {
	for _, tc := range []struct {
		a           activity
		unavailable bool
	}{
		{activity{Kind: "plan", Raw: json.RawMessage(`{"entries":[]}`)}, false},
		{activity{Kind: "plan", Raw: json.RawMessage(`{"entries":[{}]}`)}, true},
		{activity{Kind: "plan", Bytes: 4000, Truncated: true}, true},
	} {
		data, _ := json.Marshal(tc.a)
		p, err := ActivityPlan(Record{Type: RecActivity, Data: data})
		if err != nil || p == nil || p.Unavailable != tc.unavailable || p.Entries == nil || len(p.Entries) != 0 {
			t.Fatal(p, err)
		}
	}
	var c compactor
	a := c.add(1, acp.Update{Kind: "plan", Raw: json.RawMessage(`{"entries":[{}]}`)})
	if a[0].Plan == nil || !a[0].Plan.Unavailable {
		t.Fatal(a)
	}
}
