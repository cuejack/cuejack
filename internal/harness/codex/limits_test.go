package codex

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCodexResetAt(t *testing.T) {
	for _, zone := range []string{"Asia/Shanghai", "America/New_York", "UTC"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 10, 9, 10, 0, 0, 0, loc)
		for _, v := range []struct{ text, want string }{
			{"3:05 PM", time.Date(2026, 10, 9, 15, 5, 0, 0, loc).UTC().Format(time.RFC3339)},
			{"Oct 8th, 2026 3:05 PM", time.Date(2026, 10, 8, 15, 5, 0, 0, loc).UTC().Format(time.RFC3339)},
			{"Oct 10th, 3:05 PM", ""},
		} {
			if got := resetAt("You’ve hit your usage limit. Try again at "+v.text+".", now); got != v.want {
				t.Errorf("%s %s: %q, want %q", zone, v.text, got, v.want)
			}
		}
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct {
		now  time.Time
		text string
		want string
	}{
		// 1:30 AM happens twice on 2026-11-01 in New York.
		{time.Date(2026, 11, 1, 6, 15, 0, 0, time.UTC), "1:30 AM", ""},
		{time.Date(2026, 10, 30, 6, 15, 0, 0, time.UTC), "Nov 1st, 2026 1:30 AM", ""},
		// 2:30 AM does not happen on 2026-03-08.
		{time.Date(2026, 3, 8, 6, 0, 0, 0, time.UTC), "2:30 AM", ""},
		{time.Date(2026, 11, 1, 6, 15, 0, 0, time.UTC), "3:30 AM", "2026-11-01T08:30:00Z"},
	} {
		if got := resetAt("You’ve hit your usage limit. Try again at "+v.text+".", v.now.In(ny)); got != v.want {
			t.Errorf("%s at %s: %q, want %q", v.text, v.now, got, v.want)
		}
	}
	// Antarctica/Troll moves back two hours: 2026-10-25 01:30 is both
	// 23:30Z (+02) the day before and 01:30Z (+00).
	troll, err := time.LoadLocation("Antarctica/Troll")
	if err != nil {
		t.Fatal(err)
	}
	a := time.Date(2026, 10, 24, 23, 30, 0, 0, time.UTC).In(troll)
	b := time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC).In(troll)
	if a.Format("2006-01-02 15:04") != b.Format("2006-01-02 15:04") {
		t.Fatalf("the fixture is not ambiguous: %v %v", a, b)
	}
	now := time.Date(2026, 10, 25, 1, 15, 0, 0, time.UTC).In(troll)
	if got := resetAt("You’ve hit your usage limit. Try again at 1:30 AM.", now); got != "" {
		t.Errorf("a wall time shown twice by a two-hour change: %q", got)
	}
	if got := resetAt("You’ve hit your usage limit. Try again at 4:30 AM.", now); got != "2026-10-25T04:30:00Z" {
		t.Errorf("an unambiguous Troll time: %q", got)
	}
}

// Only -32603 with one codexErrorInfo field, spelled exactly, whose value
// is the string cyberPolicy, in one JSON object, is a refusal.
func TestRefusalReadsOneExactField(t *testing.T) {
	for data, want := range map[string]bool{
		`{"codexErrorInfo":"cyberPolicy"}`:                                       true,
		`{"message":"Codex turn failed.","codexErrorInfo":"cyberPolicy","x":{}}`: true,
		`{"codexErrorInfo":"serverOverloaded","codexErrorInfo":"cyberPolicy"}`:   false,
		`{"codexErrorInfo":"cyberPolicy","codexErrorInfo":"serverOverloaded"}`:   false,
		`{"CodexErrorInfo":"cyberPolicy"}`:                                       false,
		`{"codexerrorinfo":"cyberPolicy"}`:                                       false,
		`{"codexErrorInfo":"cyberPolicy","codexerrorInfo":null}`:                 false,
		`{"codexErrorInfo":null}`:                                                false,
		`{"codexErrorInfo":{"cyberPolicy":{}}}`:                                  false,
		`{"codexErrorInfo":"misalignmentPolicyViolation"}`:                       false,
		`{"codexErrorInfo":"cyberPolicy"} {}`:                                    false,
		`["codexErrorInfo","cyberPolicy"]`:                                       false,
		`{"message":"Codex turn failed."}`:                                       false,
		``:                                                                       false,
	} {
		if got := (Plugin{}).Refusal(-32603, json.RawMessage(data)); got != want {
			t.Errorf("%q: %v, want %v", data, got, want)
		}
	}
	if (Plugin{}).Refusal(-32003, json.RawMessage(`{"codexErrorInfo":"cyberPolicy"}`)) {
		t.Error("-32003 is a refusal")
	}
}
