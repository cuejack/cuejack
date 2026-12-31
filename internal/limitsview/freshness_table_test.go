package limitsview

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// freshnessTable is the table that Go and Swift share: the iPhone's
// LimitsModelTests.freshnessTable reads it and must give each case's want on
// its document clock.
var freshnessTable = filepath.Join("..", "..", "apps", "ios", "CuejackKit", "Tests", "CuejackKitTests", "Fixtures", "limits-freshness.json")

// FreshnessCase is one row: a document as the Mac made it, the seconds
// that passed on the phone since it arrived, the phone's wall clock skew
// against the Mac (which must change nothing), and the card's freshness.
type FreshnessCase struct {
	Name     string    `json:"name"`
	Document View      `json:"document"`
	Elapsed  int       `json:"elapsed"`
	Skew     int       `json:"skew"`
	Want     Freshness `json:"want"`
}

// tableRow is a moment on the phone after a document arrived.
type tableRow struct {
	name    string
	elapsed int
	want    Freshness
}

// freshnessCases: a reading observed at 15:00 (staleAt 15:15) in a
// document made at 15:10 (fresh) or at 15:20 (aged); the phone one second
// before the cutoff, at it, one second after it, and later; for a pushed
// and a pulled reading, with the phone's clock an hour behind, right and
// an hour ahead.
func freshnessCases() []FreshnessCase {
	observed := at(14, 15, 0)
	var out []FreshnessCase
	for _, arrival := range []harness.UsageArrival{harness.UsagePushed, harness.UsagePulled} {
		r := service.Reading{Provider: "claude", Source: "mod", Arrival: arrival, ObservedAt: stamp(observed), Windows: []harness.UsageWindow{five(40, at(14, 18, 0))}}
		aged := aged(arrival)
		for _, doc := range []struct {
			name string
			asOf time.Time
			rows []tableRow
		}{
			{"fresh document", at(14, 15, 10), []tableRow{{"at arrival", 0, Fresh}, {"a second before the cutoff", 299, Fresh}, {"at the cutoff", 300, Fresh}, {"a second after the cutoff", 301, aged}}},
			{"aged document", at(14, 15, 20), []tableRow{{"at arrival", 0, aged}, {"a second later", 1, aged}, {"an hour later", 3600, aged}}},
		} {
			v := Shape([]service.ReadingsPart{mini(r)}, 1, doc.asOf, nil)
			for _, row := range doc.rows {
				for _, skew := range []int{-3600, 0, 3600} {
					out = append(out, FreshnessCase{Name: string(arrival) + ", " + doc.name + ", " + row.name, Document: v, Elapsed: row.elapsed, Skew: skew, Want: row.want})
				}
			}
		}
	}
	return out
}

// The table is the iPhone's too; it is written again with
// CUEJACK_LIMITS_FIXTURE=write and otherwise must match byte for byte.
func TestFreshnessTable(t *testing.T) {
	cases := freshnessCases()
	for _, c := range cases {
		asOf, err := time.Parse(time.RFC3339, c.Document.AsOf)
		if err != nil {
			t.Fatal(err)
		}
		a := c.Document.Accounts[0]
		if got := a.At(asOf.Add(time.Duration(c.Elapsed) * time.Second)); got != c.Want {
			t.Errorf("%s: %q, want %q", c.Name, got, c.Want)
		}
		if a.At(asOf) != a.Freshness {
			t.Errorf("%s: the document's freshness %q is not At(asOf)", c.Name, a.Freshness)
		}
	}
	raw, err := json.MarshalIndent(cases, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	testenv.PhoneApp(t, freshnessTable)
	if os.Getenv("CUEJACK_LIMITS_FIXTURE") == "write" {
		if err := os.WriteFile(freshnessTable, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(freshnessTable)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("%s is not this table (%v): write it again with CUEJACK_LIMITS_FIXTURE=write", freshnessTable, err)
	}
}

// wordsTable is the iPhone's copy of the cases of FullIn.
const wordsTable = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/limits-words.json"

// WordsCase is one row: a published full time, the window's reset, a
// screen's clock (Unix milliseconds), the words the screen says ("" for
// none) and, for a row that pairs them, the reset's words
// at that clock in UTC ("resets in 9 min"), which the menu bar and the
// iPhone check with their own reset wording.
type WordsCase struct {
	FullAt    string `json:"fullAt"`
	ResetsAt  string `json:"resetsAt"`
	NowMs     int64  `json:"nowMs"`
	Want      string `json:"want"`
	WantReset string `json:"wantReset,omitempty"`
}

// The table has each rounding step on both sides of its edges (with a reset
// far away), a clock between two seconds, a passed time and no time, and the
// full and reset words paired near a reset: the words say a full time only
// strictly before the reset as it is worded. Go's FullIn is checked against
// values written here by hand, and the table is the iPhone's too
// (LimitsModelTests.fullInTable) and the menu bar's reset words'
// (TestFullWordsBeforeTheReset): it is written again with
// CUEJACK_LIMITS_FIXTURE=write and otherwise must match byte for byte, so the
// implementations cannot drift.
func TestFullInTable(t *testing.T) {
	full := at(16, 12, 0)
	far := stamp(full.Add(40 * 24 * time.Hour))
	left := func(d time.Duration, want string) WordsCase {
		return WordsCase{FullAt: stamp(full), ResetsAt: far, NowMs: full.Add(-d).UnixMilli(), Want: want}
	}
	// A near window: full at 15:40, reset at 15:41:30.
	near, reset := at(14, 15, 40), at(14, 15, 41).Add(30*time.Second)
	pair := func(clock time.Time, want, wantReset string) WordsCase {
		return WordsCase{FullAt: stamp(near), ResetsAt: stamp(reset), NowMs: clock.UnixMilli(), Want: want, WantReset: wantReset}
	}
	const m, h, d = time.Minute, time.Hour, 24 * time.Hour
	cases := []WordsCase{
		// Passed, or now: nothing is said.
		left(-time.Second, ""), left(0, ""),
		// Under an hour: up to 5 minutes.
		left(time.Millisecond, "full in 5 min"), left(time.Second, "full in 5 min"), left(5*m, "full in 5 min"), left(5*m+time.Second, "full in 10 min"),
		left(9*m+59*time.Second+500*time.Millisecond, "full in 10 min"), left(10*m, "full in 10 min"), left(45*m, "full in 45 min"),
		left(55*m, "full in 55 min"), left(55*m+time.Second, "full in 1 h"), left(h-time.Second, "full in 1 h"),
		// From an hour: up to 10 minutes.
		left(h, "full in 1 h"), left(h+time.Second, "full in 1 h 10 min"), left(h+10*m, "full in 1 h 10 min"), left(2*h, "full in 2 h"),
		left(23*h+50*m, "full in 23 h 50 min"), left(23*h+50*m+time.Second, "full in 1 d"), left(d-time.Second, "full in 1 d"),
		// From a day: up to an hour.
		left(d, "full in 1 d"), left(d+time.Second, "full in 1 d 1 h"), left(2*d+5*h, "full in 2 d 5 h"), left(2*d+4*h+time.Minute, "full in 2 d 5 h"),
		left(3*d, "full in 3 d"),
		// No time.
		{FullAt: "", ResetsAt: far, NowMs: full.UnixMilli(), Want: ""}, {FullAt: "soon", ResetsAt: far, NowMs: full.UnixMilli(), Want: ""},
		// Near the reset, paired: 10 before 12; at 15:33 the full time
		// rounds to 10 minutes and the reset to 9: no words; 5 before 7;
		// 5 and 5 are not "before": no words; a millisecond earlier the
		// reset rounds to 6.
		pair(at(14, 15, 30), "full in 10 min", "resets in 12 min"),
		pair(at(14, 15, 33), "", "resets in 9 min"),
		pair(at(14, 15, 35), "full in 5 min", "resets in 7 min"),
		pair(at(14, 15, 36).Add(30*time.Second), "", "resets in 5 min"),
		pair(at(14, 15, 36).Add(30*time.Second-time.Millisecond), "full in 5 min", "resets in 6 min"),
		// A reset that passed, or no reset: no words.
		{FullAt: stamp(at(14, 16, 0)), ResetsAt: stamp(at(14, 15, 50)), NowMs: at(14, 15, 55).UnixMilli(), Want: "", WantReset: "reset time passed"},
		{FullAt: stamp(near), ResetsAt: "", NowMs: at(14, 15, 30).UnixMilli(), Want: "", WantReset: "reset time unknown"},
	}
	for _, c := range cases {
		if got := FullIn(c.FullAt, c.ResetsAt, time.UnixMilli(c.NowMs)); got != c.Want {
			t.Errorf("FullIn(%q, %q, %s) = %q, want %q", c.FullAt, c.ResetsAt, time.UnixMilli(c.NowMs).UTC().Format(time.RFC3339Nano), got, c.Want)
		}
	}
	// A kept document: the old card's 5h window is full
	// at 15:40 and resets at 18:00; at 15:30 a screen says 10 minutes, at
	// 15:35 five.
	w := only(t, Shape([]service.ReadingsPart{mini(reading(at(14, 14, 48), five(68, at(14, 18, 0))))}, 1, now, nil)).Windows[0]
	p := w.Project
	if p == nil || p.FullAt != stamp(at(14, 15, 40)) || FullIn(p.FullAt, w.ResetsAt, now) != "full in 10 min" || FullIn(p.FullAt, w.ResetsAt, at(14, 15, 35)) != "full in 5 min" ||
		FullIn(p.FullAt, w.ResetsAt, at(14, 15, 40)) != "" {
		t.Fatalf("kept document: %+v", p)
	}
	raw, err := json.MarshalIndent(cases, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	testenv.PhoneApp(t, wordsTable)
	if os.Getenv("CUEJACK_LIMITS_FIXTURE") == "write" {
		if err := os.WriteFile(wordsTable, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile(wordsTable); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("%s is not this table (%v): write it again with CUEJACK_LIMITS_FIXTURE=write", wordsTable, err)
	}
}
