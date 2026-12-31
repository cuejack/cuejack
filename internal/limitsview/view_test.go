package limitsview

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/service"
)

// The canvas's clock: Saturday
// 2026-11-14 15:30 UTC.
func at(d, h, m int) time.Time { return time.Date(2026, 11, d, h, m, 0, 0, time.UTC) }

var now = at(14, 15, 30)

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func five(used int, reset time.Time) harness.UsageWindow {
	return harness.UsageWindow{ID: "five_hour", Label: "5 h", WindowMinutes: 300, UsedPercent: used, ResetsAt: stamp(reset)}
}

func week(used int) harness.UsageWindow {
	return harness.UsageWindow{ID: "seven_day", Label: "week", WindowMinutes: 10080, UsedPercent: used, ResetsAt: stamp(at(17, 9, 0))}
}

func reading(obs time.Time, windows ...harness.UsageWindow) service.Reading {
	return service.Reading{Provider: "claude", Account: "", Source: "mod", Arrival: harness.UsagePushed, Plan: "Max", ObservedAt: stamp(obs), Windows: windows}
}

func part(id, name string, readings []service.Reading, reached ...service.Reached) service.ReadingsPart {
	if readings == nil {
		readings = []service.Reading{}
	}
	if reached == nil {
		reached = []service.Reached{}
	}
	return service.ReadingsPart{Machine: service.UsageMachine{ID: id, Name: name, State: service.UsageAnswered},
		Readings: &service.Readings{Readings: readings, Reached: reached}}
}

func mini(r ...service.Reading) service.ReadingsPart { return part("m_mini", "Mac mini", r) }

func only(t *testing.T, v View) Account {
	t.Helper()
	if len(v.Accounts) != 1 {
		t.Fatalf("cards = %+v, want one", v.Accounts)
	}
	return v.Accounts[0]
}

// The one rule on a fixed clock. Every row of the design is a case
// here (a row that is a card's state, not a window's, names its test).
func TestProjectionStates(t *testing.T) {
	obs := at(14, 15, 27)
	// Section 3, row 2: a week that began 1.5 days ago, at 30 %.
	farWeek := harness.UsageWindow{ID: "seven_day", Label: "week", WindowMinutes: 10080, UsedPercent: 30, ResetsAt: stamp(now.Add(132 * time.Hour))}
	// Section 4, row 4: a week that began on Friday 09:00, at 24 %.
	far := week(24)
	far.ResetsAt = stamp(at(20, 9, 0))
	for _, c := range []struct {
		name  string
		w     harness.UsageWindow
		obs   time.Time
		clock time.Time
		want  *Projection
		// words are what a screen says at the document's clock (FullIn).
		words string
	}{
		// 5 h window 13:00-18:00, 49 % passed, 34 % used: on pace, the
		// green segment, no words.
		{"on pace", five(34, at(14, 18, 0)), obs, now, &Projection{To: 69}, ""},
		// 68 %: the line crosses 100 at 16:37:47; 67.8 min from now
		// rounds to 70 at the 10 min step. Section 4, row 8: within 2
		// hours, the Home line.
		{"full within 2 hours", five(68, at(14, 18, 0)), obs, now, &Projection{To: 100, Full: true, FullAt: stamp(at(14, 16, 40)), remind: true}, "full in 1 h 10 min"},
		// The week: 61 % passed, 52 % used, the line ends at 85.
		{"week on pace", week(52), obs, now, &Projection{To: 85}, ""},
		// The week at 70 %: full on Monday 12:24:36; 44 h 54.6 min from
		// now rounds up to 45 h at the hour step (section 4, row 10);
		// beyond 2 hours: no Home line.
		{"week full", week(70), obs, now, &Projection{To: 100, Full: true, FullAt: stamp(at(16, 12, 30))}, "full in 1 d 21 h"},
		// Section 4, rows 4 and 7: full in 4 d 4 h, beyond half the
		// week: amber always has its words.
		{"words beyond half the window", far, obs, now, &Projection{To: 100, Full: true, FullAt: stamp(at(18, 19, 30))}, "full in 4 d 4 h"},
		// Section 3, row 2: full 3 d 14 h 2 min from now.
		{"week at 30 % after 1.5 days", farWeek, now, now, &Projection{To: 100, Full: true, FullAt: stamp(at(18, 6, 30))}, "full in 3 d 15 h"},
		// Over 90 %: the same rule; 15:40:39 is 10.7 min from now, 15 at
		// the 5 min step rounded up.
		{"hot", five(92, at(14, 18, 0)), obs, now, &Projection{To: 100, Full: true, FullAt: stamp(at(14, 15, 45)), remind: true}, "full in 15 min"},
		// Section 3, row 1, and section 4, row 1: 8 % after 20 minutes
		// (under 10 points, under a tenth of the window): full at
		// 19:33:40, 243.7 min from now.
		{"8 % after 20 minutes", five(8, at(14, 20, 7)), obs, now, &Projection{To: 100, Full: true, FullAt: stamp(at(14, 19, 40))}, "full in 4 h 10 min"},
		// Section 4, row 2: 3 % of 5 hours is 9 minutes; at 9 minutes
		// the window has a projection (1 % used: the line ends at 33).
		{"3 % of the window passed", five(1, at(14, 20, 18)), obs, now, &Projection{To: 33}, ""},
		// Section 4, row 3: full at 15:35:43, 14 min before the reset
		// (under a tenth of 5 h): amber.
		{"in the last tenth", five(95, at(14, 15, 50)), at(14, 15, 20), now, &Projection{To: 100, Full: true, FullAt: stamp(at(14, 15, 40)), remind: true}, "full in 10 min"},
		// Section 3, row 3: 65 % after 188 minutes: full 8.5 min before
		// the reset, 103.5 min from now. Its time rounds at 10 minutes,
		// which could reach the reset: not full yet. 50 minutes later
		// the same reading rounds at 5 minutes: full, and it stays so.
		{"within a step of the reset", five(65, now.Add(112*time.Minute)), now, now, &Projection{To: 100}, ""},
		{"within a step of the reset, later", five(65, now.Add(112*time.Minute)), now, now.Add(50 * time.Minute), &Projection{To: 100, Full: true, FullAt: stamp(now.Add(105 * time.Minute)), remind: true}, "full in 55 min"},
		// Full 2.7 min before the reset: under the smallest step, never
		// full.
		{"at the reset", five(93, at(14, 15, 50)), at(14, 15, 25), now, &Projection{To: 100}, ""},
		// Section 4, row 5: a reading whose clock is 5 hours ahead has
		// its projection, from its own time.
		{"reading ahead of the clock", five(95, at(14, 22, 0)), at(14, 20, 30), now, &Projection{To: 100, Full: true, FullAt: stamp(at(14, 20, 50))}, "full in 5 h 20 min"},
		// Section 4, row 9: the pace crossed the limit at 15:18:04,
		// before now: full, no time, no words.
		{"full time passed", five(99, at(14, 18, 0)), at(14, 15, 16), now, &Projection{To: 100, Full: true}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := project(c.w, c.obs, c.clock)
			if fmt.Sprint(got) != fmt.Sprint(c.want) || (got != nil && *got != *c.want) {
				t.Fatalf("project = %+v, want %+v", got, c.want)
			}
			if said := FullIn(got.FullAt, c.w.ResetsAt, c.clock); said != c.words {
				t.Fatalf("words = %q, want %q", said, c.words)
			}
		})
	}
}

// project is the published projection of one window, or nil.
func project(w harness.UsageWindow, observed, now time.Time) *Projection {
	e, ok := pace(w, observed)
	if !ok {
		return nil
	}
	return publish(e, now)
}

// Each case is a window or reading that must carry no projection.
func TestProjectionNeverClaimsMoreThanTheData(t *testing.T) {
	obs := at(14, 15, 27)
	noLen := five(68, at(14, 18, 0))
	noLen.WindowMinutes = 0
	noReset := five(68, at(14, 18, 0))
	noReset.ResetsAt = ""
	for _, c := range []struct {
		name string
		obs  time.Time
		w    harness.UsageWindow
	}{
		// Too early: under 3 % of the window (9 minutes of 5 hours).
		// Canvas section 3, row 4: 2 % after 6 minutes.
		{"2 % after 6 minutes", at(14, 15, 28), five(2, at(14, 20, 22))},
		{"a second under 3 %", at(14, 15, 28), five(40, at(14, 20, 19).Add(time.Second))},
		{"stale", at(14, 14, 48), five(68, at(14, 18, 0))},
		{"reset", obs, five(40, at(14, 14, 55))},
		{"unknown length", obs, noLen},
		{"unknown reset", obs, noReset},
		{"100 %", obs, five(100, at(14, 18, 0))},
		{"above 100 %", obs, five(104, at(14, 18, 0))},
		// A reading from before the window began.
		{"before the window", at(14, 12, 50), five(40, at(14, 18, 0))},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := reading(c.obs, c.w)
			if c.name == "stale" {
				// Cuejack's own read failed: a pushed reading of this
				// age is old and keeps its projection.
				r.Arrival = harness.UsagePulled
			}
			v := Shape([]service.ReadingsPart{mini(r)}, 1, now, nil)
			w := only(t, v).Windows[0]
			if w.Project != nil {
				t.Fatalf("project = %+v, want none", w.Project)
			}
			if v.Soon != nil {
				t.Fatalf("soon = %+v, want none", v.Soon)
			}
		})
	}
}

func TestWindowStrings(t *testing.T) {
	v := Shape([]service.ReadingsPart{mini(reading(at(14, 15, 27), five(104, at(14, 18, 0)), five(92, at(14, 15, 0))))}, 7, now, nil)
	a := only(t, v)
	if v.Seq != 7 || v.AsOf != stamp(now) || a.StaleAt != stamp(at(14, 15, 42)) || a.Freshness != Fresh || a.Machine.Name != "Mac mini" || a.Plan != "Max" {
		t.Fatalf("view = %+v", v)
	}
	over, reset := a.Windows[0], a.Windows[1]
	if over.Text != "104%" || over.Fill != 100 || !over.Hot || over.Reset {
		t.Fatalf("over = %+v", over)
	}
	// A reset window's percent is void: not hot.
	if !reset.Reset || reset.Hot || reset.Project != nil {
		t.Fatalf("reset = %+v", reset)
	}
}

func TestMergeTakesTheNewestWhole(t *testing.T) {
	opus := week(30)
	opus.ID = "seven_day_opus"
	old := reading(at(14, 14, 52), five(60, at(14, 18, 0)), week(50), opus)
	old.Plan = "Pro"
	newer := reading(at(14, 15, 28), five(68, at(14, 18, 0)), week(52))
	v := Shape([]service.ReadingsPart{mini(old), part("m_mbp", "MacBook Pro", []service.Reading{newer})}, 1, now, nil)
	a := only(t, v)
	// Whole: the newer one's windows and plan only, no Opus week from
	// the older one.
	if a.Machine.ID != "m_mbp" || a.Plan != "Max" || len(a.Windows) != 2 || a.Windows[0].Percent != 68 || a.Freshness != Fresh {
		t.Fatalf("card = %+v", a)
	}
	// Both old: the newest is taken; a pushed reading is old and keeps
	// its projection.
	v = Shape([]service.ReadingsPart{mini(reading(at(14, 14, 40), five(68, at(14, 18, 0)), week(50))),
		part("m_mbp", "MacBook Pro", []service.Reading{reading(at(14, 14, 48), five(70, at(14, 18, 0)), week(50))})}, 1, now, nil)

	a = only(t, v)
	if a.Machine.ID != "m_mbp" || a.Freshness != Old || a.Windows[0].Percent != 70 || a.Windows[0].Project == nil {
		t.Fatalf("old card = %+v", a)
	}
}

func TestMergeNamesTheAbsentMachines(t *testing.T) {
	slow := service.ReadingsPart{Machine: service.UsageMachine{ID: "m_mbp", Name: "MacBook Pro", State: service.UsageSlow, Reason: "No answer within 8 seconds."}}
	old := service.ReadingsPart{Machine: service.UsageMachine{ID: "m_old", Name: "Old Mac", State: service.UsageNotSupported}}
	v := Shape([]service.ReadingsPart{mini(reading(at(14, 15, 27), five(68, at(14, 18, 0)))), slow, old}, 1, now, nil)
	if len(v.Machines) != 3 || len(v.Away) != 2 || v.Away[0].Line != "MacBook Pro was slow to answer" || v.Away[1].Line != "Old Mac needs a newer Cuejack" {
		t.Fatalf("machines = %+v, away = %+v", v.Machines, v.Away)
	}
}

// Each account key has its own cards; a refusal of a key no machine has a
// reading of is a card of limits only.
func TestKeysHaveTheirOwnCards(t *testing.T) {
	work := reading(at(14, 15, 10), five(10, at(14, 19, 0)), week(5))
	work.Account = "/Users/x/.claude-work"
	cx := service.Reached{Provider: "codex", ResetsAt: stamp(at(15, 9, 0)), SeenAt: stamp(at(14, 15, 20))}
	v := Shape([]service.ReadingsPart{
		part("m_mini", "Mac mini", []service.Reading{reading(at(14, 15, 20), five(18, at(14, 18, 0)), week(40)), work}),
		part("m_mbp", "MacBook Pro", []service.Reading{reading(at(14, 15, 28), five(20, at(14, 18, 0)), week(41))}, cx),
	}, 1, now, nil)
	if len(v.Accounts) != 3 {
		t.Fatalf("cards = %+v, want 3", v.Accounts)
	}
	def, other, codex := v.Accounts[0], v.Accounts[1], v.Accounts[2]
	if def.Account != "" || def.Machine.ID != "m_mbp" || def.ObservedAt != stamp(at(14, 15, 28)) || def.Windows[0].Percent != 20 {
		t.Fatalf("the default key's card = %+v", def)
	}
	if other.Account != work.Account || other.Machine.ID != "m_mini" || len(other.Reached) != 0 {
		t.Fatalf("the other key's card = %+v", other)
	}
	if codex.Provider != "codex" || codex.ObservedAt != "" || len(codex.Windows) != 0 || len(codex.Reached) != 1 || codex.Machine.ID != "m_mbp" {
		t.Fatalf("the card of limits only = %+v", codex)
	}
}

func TestReachedLimitsOnTheCards(t *testing.T) {
	limit := service.Reached{Provider: "claude", Account: "", Name: "five_hour", ResetsAt: stamp(at(14, 16, 50)), SeenAt: stamp(at(14, 15, 10))}
	passed := limit
	passed.ResetsAt = stamp(at(14, 15, 0))
	codex := service.Reached{Provider: "codex", Account: "/Users/x/.codex-work", ResetsAt: stamp(at(15, 9, 0)), SeenAt: stamp(at(14, 15, 20))}
	v := Shape([]service.ReadingsPart{
		part("m_mini", "Mac mini", []service.Reading{reading(at(14, 15, 27), five(100, at(14, 18, 0)))}, limit, passed),

		part("m_mbp", "MacBook Pro", []service.Reading{reading(at(14, 15, 20), five(99, at(14, 18, 0)))}, limit),

		part("m_air", "MacBook Air", nil, limit, codex),
	}, 1, now, nil)

	// The Mac mini and the MacBook Pro read one account (their 5 h
	// windows match): one card, with the limit both saw once. The
	// MacBook Air read none: its limit is its own card.
	if len(v.Accounts) != 3 {
		t.Fatalf("cards = %+v", v.Accounts)
	}
	claude, air, cx := v.Accounts[0], v.Accounts[1], v.Accounts[2]
	// The limit named five_hour is of the card's five_hour window; one
	// with no such window is of none.
	if claude.Machine.ID != "m_mini" || len(claude.Reached) != 1 || claude.Reached[0].ResetsAt != limit.ResetsAt || claude.Reached[0].Window != "five_hour" {
		t.Fatalf("claude = %+v", claude)
	}
	if air.Machine.ID != "m_air" || air.ObservedAt != "" || len(air.Reached) != 1 || air.Reached[0].Window != "" {
		t.Fatalf("the MacBook Air's card = %+v", air)
	}
	if cx.Provider != "codex" || cx.ObservedAt != "" || len(cx.Reached) != 1 || cx.Machine.ID != "m_air" {
		t.Fatalf("codex = %+v", cx)
	}
	// A limit that outlives its window, or whose window reset, or
	// whose reset time is not known, is of no window: a line of the card.
	for name, c := range map[string]struct{ window, limit string }{
		"window reset before the refusal": {stamp(at(14, 15, 29)), stamp(at(14, 20, 30))},
		"refusal outlives the window":     {stamp(at(14, 18, 0)), stamp(at(14, 20, 30))},
		"refusal without a reset time":    {stamp(at(14, 18, 0)), ""},
	} {
		w := five(100, at(14, 18, 0))
		w.ResetsAt = c.window
		l := service.Reached{Provider: "claude", Name: "five_hour", ResetsAt: c.limit, SeenAt: stamp(at(14, 15, 29))}
		got := Shape([]service.ReadingsPart{part("m_mini", "Mac mini", []service.Reading{reading(at(14, 15, 27), w)}, l)}, 1, now, nil)
		if r := got.Accounts[0].Reached; len(r) != 1 || r[0].Window != "" {
			t.Fatalf("%s: reached = %+v", name, r)
		}
	}
	// A reached limit is the Home line before a full window; the newest
	// seen.
	if v.Soon == nil || v.Soon.Kind != SoonReached || v.Soon.Provider != "codex" || v.Soon.At != codex.ResetsAt {
		t.Fatalf("soon = %+v", v.Soon)
	}
}

func TestSoonIsTheNearestFullWindow(t *testing.T) {
	cx := reading(at(14, 15, 27), five(80, at(14, 18, 0)))
	cx.Provider = "codex"
	v := Shape([]service.ReadingsPart{mini(reading(at(14, 15, 27), five(68, at(14, 18, 0)), week(70)), cx)}, 1, now, nil)
	if v.Soon == nil || v.Soon.Kind != SoonFull || v.Soon.Provider != "codex" || v.Soon.Window != "5 h" || FullIn(v.Soon.At, stamp(at(14, 18, 0)), now) == "" {
		t.Fatalf("soon = %+v", v.Soon)
	}
	// The line carries its card's reading time, for an old card's age.
	if a := v.Accounts[1]; v.Soon.ObservedAt != a.ObservedAt || a.Provider != "codex" {
		t.Fatalf("soon = %+v, card = %+v", v.Soon, a)
	}
	// The week full in 1 d 21 h: words on the card, no Home line.
	v = Shape([]service.ReadingsPart{mini(reading(at(14, 15, 27), five(34, at(14, 18, 0)), week(70)))}, 1, now, nil)
	if p := only(t, v).Windows[1].Project; v.Soon != nil || p == nil || FullIn(p.FullAt, week(70).ResetsAt, now) != "full in 1 d 21 h" {
		t.Fatalf("soon = %+v, project = %+v; want words and no Home line", v.Soon, p)
	}
	// An old pushed card (42 minutes) keeps its Home line, with its
	// reading time; a stale pulled one has none.
	old := reading(at(14, 14, 48), five(60, at(14, 18, 0)))
	v = Shape([]service.ReadingsPart{mini(old)}, 1, now, nil)
	if a := only(t, v); a.Freshness != Old || v.Soon == nil || v.Soon.Kind != SoonFull || v.Soon.ObservedAt != stamp(at(14, 14, 48)) {
		t.Fatalf("old: soon = %+v, card = %+v", v.Soon, a)
	}
	old.Arrival = harness.UsagePulled
	if v = Shape([]service.ReadingsPart{mini(old)}, 1, now, nil); only(t, v).Freshness != Stale || v.Soon != nil {
		t.Fatalf("stale: soon = %+v", v.Soon)
	}
}

// The words' forms, from minutes to days.
func TestDurationWords(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Minute: "45 min", 70 * time.Minute: "1 h 10 min", 3 * time.Hour: "3 h", 24 * time.Hour: "1 d",
		53 * time.Hour: "2 d 5 h", 15 * 24 * time.Hour: "15 d",
	} {
		if got := duration(d); got != want {
			t.Errorf("duration(%s) = %q, want %q", d, got, want)
		}
	}
}

// largest is a machine's largest readings: every bound at its largest.
func largest(id string, base time.Time) service.ReadingsPart {
	var rs []service.Reading
	var reached []service.Reached
	for i := range service.ReadingAccounts {
		var ws []harness.UsageWindow
		for j := range service.ReadingWindows {
			ws = append(ws, harness.UsageWindow{ID: fmt.Sprintf("%02d", j) + strings.Repeat("w", 78), Label: strings.Repeat("l", 80), Group: strings.Repeat("g", 80),
				WindowMinutes: 10080, UsedPercent: 1000, ResetsAt: stamp(at(17, 9, 0))})
		}
		// The first account is on every machine with the same windows:
		// the merge makes it one card, which gets every machine's limits.
		owner := id
		if i == 0 {
			owner = "m2"
		}
		rs = append(rs, service.Reading{Provider: "provider-" + strings.Repeat("p", 30), Account: fmt.Sprintf("/Users/%s/%02d/%s", owner, i, strings.Repeat("a", 200)),
			Source: strings.Repeat("s", 40), Plan: strings.Repeat("p", 40), ObservedAt: stamp(base.Add(-time.Duration(i) * time.Second)), Windows: ws, WindowsCut: 3, WindowsUnread: 1 << 20})
	}
	for i := range service.ReachedRows {
		reached = append(reached, service.Reached{Provider: "provider-" + strings.Repeat("p", 30), Account: fmt.Sprintf("/Users/%s/%02d/%s", "m2", 0, strings.Repeat("a", 200)),
			Model: fmt.Sprintf("%s-%02d", id, i) + strings.Repeat("m", 74), Name: strings.Repeat("n", 80), ResetsAt: stamp(at(17, 9, 0)), SeenAt: stamp(base)})
	}
	p := part(id, strings.Repeat("N", 64), rs, reached...)
	p.Readings.Cut = 5
	return p
}

// The largest document is stated.
func TestBounds(t *testing.T) {
	var parts []service.ReadingsPart
	for i := range 3 {
		parts = append(parts, largest(fmt.Sprintf("m%d", i), at(14, 15, 20+i)))
	}
	v := Shape(parts, 1<<53, now, nil)
	size := Size(v)
	t.Logf("largest document: %d bytes, %d cards, cut %d", size, len(v.Accounts), v.Cut)
	if size > Max || len(v.Accounts) > service.ReadingAccounts || v.Cut < 15 || v.CutLine == "" {
		t.Fatalf("size %d, cards %d, cut %d %q", size, len(v.Accounts), v.Cut, v.CutLine)
	}
	// The limits of every machine on one card: the newest 16 stay.
	top := v.Accounts[0]
	for _, a := range v.Accounts {
		if len(a.Reached) > 0 {
			top = a
		}
	}
	if len(top.Reached) != service.ReachedRows || top.ReachedCut != 2*service.ReachedRows || top.Reached[0].Machine.ID != "m2" {
		t.Fatalf("reached %d, cut %d", len(top.Reached), top.ReachedCut)
	}
	// The newest machine's cards stay.
	for _, a := range v.Accounts {
		if a.Machine.ID != "m2" {
			t.Fatalf("an older card stayed: %+v", a.Machine)
		}
	}
	// 16 small readings: no cut.
	var rs []service.Reading
	for i := range service.ReadingAccounts {
		r := reading(at(14, 15, 27), five(40, at(14, 18, 0)))
		r.Account = fmt.Sprint(i)
		rs = append(rs, r)
	}
	if v := Shape([]service.ReadingsPart{mini(rs...)}, 1, now, nil); v.Cut != 0 || len(v.Accounts) != 16 || v.CutLine != "" {
		t.Fatalf("cut %d of %d", v.Cut, len(v.Accounts))
	}
}

type reader struct {
	parts []service.ReadingsPart
	err   error
	stale map[string]time.Duration // a provider's stale age, else UsageStale
}

func (r reader) LimitReadings(context.Context) ([]service.ReadingsPart, error) { return r.parts, r.err }

func (r reader) UsageStaleAfter(provider string) time.Duration {
	return cmp.Or(r.stale[provider], service.UsageStale)
}

func (r reader) ProviderName(p string) string { return p }

func (r reader) UsageLongestWindow(string) int { return 0 }

// Read takes the ages from its reader (this build's plugins).
func TestStaleAfterReadersLeastAge(t *testing.T) {
	obs := now.Add(-20 * time.Minute)
	agy := reading(obs, five(10, now.Add(time.Hour)))
	agy.Provider, agy.Arrival = "agy", harness.UsagePulled
	codex := agy
	codex.Provider = "codex"
	r := reader{parts: []service.ReadingsPart{mini(agy, codex)}, stale: map[string]time.Duration{"agy": 30 * time.Minute}}
	v, err := Read(context.Background(), r, 1, now)
	if err != nil || len(v.Accounts) != 2 {
		t.Fatalf("view = %+v, %v", v, err)
	}
	want := map[string]struct {
		staleAt time.Time
		state   Freshness
	}{"agy": {obs.Add(30 * time.Minute), Fresh}, "codex": {obs.Add(service.UsageStale), Stale}}
	for _, a := range v.Accounts {
		w := want[a.Provider]
		if a.StaleAt != stamp(w.staleAt) || a.Freshness != w.state {
			t.Fatalf("%s: staleAt %s, %q; want %s, %q", a.Provider, a.StaleAt, a.Freshness, stamp(w.staleAt), w.state)
		}
	}
}

// Read is one read and the shape; an error is the read's.
func TestReadIsOneRead(t *testing.T) {
	v, err := Read(context.Background(), reader{parts: []service.ReadingsPart{mini(reading(at(14, 15, 27), five(68, at(14, 18, 0))))}}, 3, now)
	if err != nil || v.Seq != 3 || len(v.Accounts) != 1 {
		t.Fatalf("view = %+v, %v", v, err)
	}
	want := &service.Error{Code: service.PermissionDenied}
	if _, err := Read(context.Background(), reader{err: want}, 3, now); !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
}

// A limit with no reset time that a machine still sends (an older build).
func TestUnknownResetLimitOnTheCards(t *testing.T) {
	old := service.Reached{Provider: "claude", Model: "fable", SeenAt: stamp(now.Add(-service.UnknownReset))}
	v := Shape([]service.ReadingsPart{part("m_mini", "Mac mini", nil, old)}, 1, now, nil)
	if len(v.Accounts) != 0 || v.Soon != nil {
		t.Fatalf("a limit past the bound is shown: %+v %+v", v.Accounts, v.Soon)
	}
	seen := stamp(now.Add(-2 * 24 * time.Hour))
	young := service.Reached{Provider: "claude", Model: "fable", SeenAt: seen}
	v = Shape([]service.ReadingsPart{part("m_mini", "Mac mini", nil, young)}, 1, now, nil)
	if len(v.Accounts) != 1 || len(v.Accounts[0].Reached) != 1 {
		t.Fatalf("cards = %+v", v.Accounts)
	}
	if v.Soon == nil || v.Soon.Kind != SoonReached || v.Soon.At != "" || v.Soon.SeenAt != seen {
		t.Fatalf("soon = %+v", v.Soon)
	}
	// The end by the one rule goes with it, for a screen
	// that keeps the document; resetsAt stays the typed reset only.
	until := stamp(now.Add(-2*24*time.Hour + service.UnknownReset))
	if r := v.Accounts[0].Reached[0]; r.Until != until || r.ResetsAt != "" || v.Soon.Until != until {
		t.Fatalf("until = %+v %+v, want %s", r, v.Soon, until)
	}
	typed := young
	typed.ResetsAt = stamp(now.Add(time.Hour))
	v = Shape([]service.ReadingsPart{part("m_mini", "Mac mini", nil, typed)}, 1, now, nil)
	if r := v.Accounts[0].Reached[0]; r.Until != typed.ResetsAt || v.Soon.Until != typed.ResetsAt {
		t.Fatalf("typed until = %+v %+v", r, v.Soon)
	}
}

// The same limit with no reset time seen by two machines, in either machine
// order.
func TestDuplicateRefusalKeepsTheNewest(t *testing.T) {
	older := service.Reached{Provider: "claude", Model: "fable", SeenAt: stamp(now.Add(-service.UnknownReset + time.Minute))}
	newer := service.Reached{Provider: "claude", Model: "fable", SeenAt: stamp(now.Add(-time.Hour))}
	olderEnd := now.Add(time.Minute)
	newerEnd := stamp(now.Add(-time.Hour + service.UnknownReset))
	local := part("m_mini", "Mac mini", []service.Reading{reading(at(14, 15, 20), five(20, at(14, 19, 30)))}, older)
	peer := part("m_mbp", "MacBook Pro", []service.Reading{reading(at(14, 15, 28), five(20, at(14, 19, 30)))}, newer)
	for name, parts := range map[string][]service.ReadingsPart{"older first": {local, peer}, "newer first": {peer, local}} {
		t.Run(name, func(t *testing.T) {
			v := Shape(parts, 1, now, nil)
			a := only(t, v)
			if len(a.Reached) != 1 {
				t.Fatalf("reached = %+v", a.Reached)
			}
			r := a.Reached[0]
			if r.SeenAt != newer.SeenAt || r.Until != newerEnd || r.Machine.ID != "m_mbp" {
				t.Fatalf("kept row = %+v, want the newest whole", r)
			}
			if v.Soon == nil || v.Soon.SeenAt != newer.SeenAt || v.Soon.Until != newerEnd {
				t.Fatalf("soon = %+v", v.Soon)
			}
			// The kept document at the older refusal's end.
			until, err := time.Parse(time.RFC3339, r.Until)
			if err != nil || !olderEnd.Before(until) {
				t.Fatalf("at the older end %s the row ends at %s", olderEnd, r.Until)
			}
		})
	}
}

func TestTierTag(t *testing.T) {
	for in, want := range map[string]string{"max": "Max", "pro": "Pro", "Max": "Max", "": "", "ébène": "Ébène"} {
		r := reading(at(14, 15, 27), five(34, at(14, 18, 0)))
		r.Plan = in
		if got := only(t, Shape([]service.ReadingsPart{mini(r)}, 1, now, nil)).Plan; got != want {
			t.Errorf("plan %q = %q, want %q", in, got, want)
		}
	}
}

func TestGroupsAndUnread(t *testing.T) {
	r := service.Reading{Provider: "antigravity", Source: "agy-usage", ObservedAt: stamp(at(14, 15, 26)), WindowsUnread: 2,
		Windows: []harness.UsageWindow{
			{ID: "g/five_hour", Group: "Gemini Models", Label: "5h", WindowMinutes: 300, UsedPercent: 3, ResetsAt: stamp(at(14, 20, 0))},
			{ID: "w", Label: "week", WindowMinutes: 10080, UsedPercent: 5, ResetsAt: stamp(at(17, 9, 0))},
		}}
	a := only(t, Shape([]service.ReadingsPart{mini(r)}, 1, now, nil))
	g, w := a.Windows[0], a.Windows[1]
	if g.Label != "Gemini Models · 5h" || g.Group != "Gemini Models" || g.Name != "5h" || w.Label != "week" || w.Group != "" || w.Name != "week" {
		t.Fatalf("windows = %+v", a.Windows)
	}
	if a.WindowsUnread != 2 || a.Plan != "" {
		t.Fatalf("card = %+v", a)
	}
}

func TestNotStartedWindows(t *testing.T) {
	obs := at(14, 15, 26)
	win := func(minutes, used int, reset time.Time, unused bool) harness.UsageWindow {
		return harness.UsageWindow{ID: "a", Label: "w", WindowMinutes: minutes, UsedPercent: used, ResetsAt: stamp(reset), Unused: unused}
	}
	for _, c := range []struct {
		name  string
		w     harness.UsageWindow
		start bool
	}{
		{"1970", win(10080, 0, time.Unix(0, 0), true), true},
		{"1970, an older build", win(10080, 0, time.Unix(0, 0), false), true},
		{"at the read", win(300, 0, obs, true), true},
		{"read plus length", win(300, 0, obs.Add(5*time.Hour), true), true},
		{"read plus length, a little early", win(300, 0, obs.Add(5*time.Hour-30*time.Second), true), true},
		{"read plus length, clocks 2 min apart", win(300, 0, obs.Add(5*time.Hour+2*time.Minute), true), true},
		{"read plus length, no evidence", win(300, 0, obs.Add(5*time.Hour), false), false},
		{"at the read, no evidence", win(300, 0, obs, false), false},
		{"inside its span", win(300, 0, obs.Add(4*time.Hour), true), false},
		{"no length, ahead", harness.UsageWindow{ID: "a", Label: "x", ResetsAt: stamp(obs.Add(5 * time.Hour)), Unused: true}, false},
		{"used, epoch", win(300, 4, time.Unix(0, 0), false), false},
		{"no reset time", harness.UsageWindow{ID: "a", Label: "5h", WindowMinutes: 300, Unused: true}, false},
	} {
		r := service.Reading{Provider: "antigravity", ObservedAt: stamp(obs), Windows: []harness.UsageWindow{c.w}}
		w := only(t, Shape([]service.ReadingsPart{mini(r)}, 1, now, nil)).Windows[0]
		if w.NotStarted != c.start {
			t.Errorf("%s: notStarted = %v", c.name, w.NotStarted)
		}
		if c.start && (w.ResetsAt != "" || w.StartsAt != "" || w.Reset || w.Hot || w.Project != nil || w.Text != "0%") {
			t.Errorf("%s: a window not started = %+v", c.name, w)
		}
	}
}

// A Claude 5 h window at 0.4 % read through the executor's parser is a
// rounded 0 %, not a window that no use started: its reset stays, at the
// read's time plus the length, at the read, and with clocks 2 minutes apart.
// An exact 0 is.
func TestRoundedClaudeUse(t *testing.T) {
	obs := at(14, 15, 29)
	for name, reset := range map[string]time.Time{
		"read plus length": obs.Add(5*time.Hour - 30*time.Second),
		"at the read":      obs,
		"clocks apart":     obs.Add(5*time.Hour + 2*time.Minute),
		"a live reset":     at(14, 17, 29),
	} {
		for _, used := range []string{"0.004", "0"} {
			raw := fmt.Sprintf(`[{"rateLimitType":"five_hour","utilization":%s,"resetsAt":%d}]`, used, reset.Unix())
			u, ok := claude.Plugin{}.ExecutorUsage(json.RawMessage(raw))
			if !ok {
				t.Fatalf("%s: no reading", raw)
			}
			r := service.Reading{Provider: "claude", Source: u.Source, ObservedAt: stamp(obs), Windows: u.Windows}
			w := only(t, Shape([]service.ReadingsPart{mini(r)}, 1, now, nil)).Windows[0]
			want := used == "0" && name != "a live reset"
			if w.Percent != 0 || w.NotStarted != want || !want && w.ResetsAt != stamp(reset) {
				t.Errorf("%s at %s: %+v, want notStarted %v", name, used, w, want)
			}
		}
	}
}

func TestTimeStateData(t *testing.T) {
	a := only(t, Shape([]service.ReadingsPart{mini(reading(at(14, 15, 27), five(68, at(14, 18, 0)),
		harness.UsageWindow{ID: "x", Label: "x", UsedPercent: 20, ResetsAt: stamp(at(17, 9, 0))}, harness.UsageWindow{ID: "y", Label: "y", WindowMinutes: 60, UsedPercent: 20}))}, 1, now, nil))
	if a.Windows[0].StartsAt != stamp(at(14, 13, 0)) || a.Windows[1].StartsAt != "" || a.Windows[2].StartsAt != "" {
		t.Fatalf("starts = %q %q %q", a.Windows[0].StartsAt, a.Windows[1].StartsAt, a.Windows[2].StartsAt)
	}
	if p := a.Windows[0].Project; p == nil || p.FullAt != stamp(at(14, 16, 40)) || FullIn(p.FullAt, a.Windows[0].ResetsAt, now) != "full in 1 h 10 min" {
		t.Fatalf("projection = %+v", a.Windows[0].Project)
	}
}

// At gives the state of a kept document at a later clock; a card with no
// reading has none.
func TestFreshnessIsTyped(t *testing.T) {
	pushed := reading(at(14, 15, 27), five(68, at(14, 18, 0)))
	pulled := pushed
	pulled.Provider, pulled.Arrival = "codex", harness.UsagePulled
	unknown := pushed
	unknown.Provider, unknown.Arrival = "agy", ""
	v := Shape([]service.ReadingsPart{mini(pushed, pulled, unknown)}, 1, now, nil)
	if len(v.Accounts) != 3 {
		t.Fatalf("cards = %+v", v.Accounts)
	}
	want := map[string]Freshness{"claude": Old, "codex": Stale, "agy": Stale}
	for _, a := range v.Accounts {
		if a.Freshness != Fresh || a.Aged != want[a.Provider] || a.Windows[0].Project == nil {
			t.Fatalf("fresh %s = %+v", a.Provider, a)
		}
		staleAt, _ := time.Parse(time.RFC3339, a.StaleAt)
		if a.At(staleAt) != Fresh || a.At(staleAt.Add(time.Second)) != want[a.Provider] {
			t.Fatalf("%s at its staleAt: %q", a.Provider, a.At(staleAt))
		}
	}
	// The same readings 42 minutes old: the old one keeps its
	// projection, a stale one has none.
	aged := []service.Reading{pushed, pulled, unknown}
	for i := range aged {
		aged[i].ObservedAt = stamp(at(14, 14, 48))
	}
	v = Shape([]service.ReadingsPart{mini(aged...)}, 1, now, nil)
	for _, a := range v.Accounts {
		if p := a.Windows[0].Project; a.Freshness != want[a.Provider] || (p != nil) != (a.Freshness == Old) || p != nil && p.FullAt == "" {
			t.Fatalf("aged %s = %+v", a.Provider, a)
		}
	}
	// A card of refusals only has no reading and no freshness.
	none := Account{Provider: "claude"}
	if none.At(now) != "" {
		t.Fatalf("no reading = %q", none.At(now))
	}
}
