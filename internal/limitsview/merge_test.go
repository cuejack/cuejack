package limitsview

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// provider is one provider's windows as its source gives them: a short and a
// long window with their resets, and the long reset of another account.
type provider struct {
	name                 string
	short, long          string
	shortReset           time.Time
	longReset, otherLong time.Time
	arrival              harness.UsageArrival
}

// providers are the three sources. Claude's resets fall on whole hours, with
// sub-second noise; another Claude account differs by an hour of the week.
// Codex's and agy's are to the second; another account differs by 3 seconds.
var providers = []provider{
	{"claude", "five_hour", "seven_day", at(14, 18, 0), at(17, 9, 0), at(17, 10, 0), harness.UsagePushed},
	{"codex", "codex.primary", "codex.secondary", at(14, 18, 4).Add(5 * time.Second), at(18, 6, 13).Add(27 * time.Second), at(18, 6, 13).Add(30 * time.Second), harness.UsagePulled},
	{"antigravity", "Gemini Models/five_hour", "Gemini Models/weekly", at(14, 20, 21).Add(7 * time.Second), at(15, 8, 0).Add(42 * time.Second), at(15, 8, 0).Add(45 * time.Second), harness.UsagePulled},
}

func (p provider) window(id string, minutes, used int, reset time.Time) harness.UsageWindow {
	return harness.UsageWindow{ID: id, Label: id, WindowMinutes: minutes, UsedPercent: used, ResetsAt: reset.UTC().Format(time.RFC3339Nano), Unused: used == 0}
}

func (p provider) shortW(used int) harness.UsageWindow {
	return p.window(p.short, 300, used, p.shortReset)
}

func (p provider) longW(used int, reset time.Time) harness.UsageWindow {
	return p.window(p.long, 10080, used, reset)
}

func (p provider) reading(obs time.Time, w ...harness.UsageWindow) service.Reading {
	return service.Reading{Provider: p.name, Source: "s", Arrival: p.arrival, ObservedAt: stamp(obs), Windows: w}
}

// cards says each card as "machine[members]" in the document's order, of
// one provider.
func cards(v View, provider string) string {
	var out []string
	for _, a := range v.Accounts {
		if a.Provider == provider {
			m := slices.Clone(a.members)
			slices.Sort(m)
			out = append(out, a.Machine.ID+fmt.Sprint(m))
		}
	}
	return strings.Join(out, " ")
}

func mbp(r ...service.Reading) service.ReadingsPart { return part("m_mbp", "MacBook Pro", r) }
func air(r ...service.Reading) service.ReadingsPart { return part("m_air", "MacBook Air", r) }

func TestSameAccountMergesOnMatchingResets(t *testing.T) {
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			// Sub-second noise on one side: within the 2 s reset tolerance.
			noisy := p.longW(40, p.longReset.Add(250000*time.Microsecond))
			v := Shape([]service.ReadingsPart{mini(p.reading(at(14, 15, 20), p.shortW(30), noisy)), mbp(p.reading(at(14, 15, 28), p.shortW(34), p.longW(41, p.longReset)))}, 1, now, nil)
			if got := cards(v, p.name); got != "m_mbp[m_mbp m_mini]" {
				t.Fatalf("cards = %s, want one, the newer reading", got)
			}
			// One Mac idle: its short window passed, its long one runs and
			// matches.
			idle := p.reading(at(14, 9, 0), p.window(p.short, 300, 80, at(14, 12, 0)), p.longW(35, p.longReset))
			v = Shape([]service.ReadingsPart{mini(idle), mbp(p.reading(at(14, 15, 28), p.shortW(34), p.longW(41, p.longReset)))}, 1, now, nil)
			if got := cards(v, p.name); got != "m_mbp[m_mbp m_mini]" {
				t.Fatalf("idle Mac: cards = %s, want one", got)
			}
			// The idle Mac's long window passed too: no evidence is left,
			// and the readings split until it reads again.
			gone := p.reading(at(7, 9, 0), p.window(p.short, 300, 80, at(7, 12, 0)), p.longW(35, p.longReset.Add(-7*24*time.Hour)))
			v = Shape([]service.ReadingsPart{mini(gone), mbp(p.reading(at(14, 15, 28), p.shortW(34), p.longW(41, p.longReset)))}, 1, now, nil)
			if got := cards(v, p.name); got != "m_mbp[m_mbp] m_mini[m_mini]" {
				t.Fatalf("evidence gone: cards = %s, want two", got)
			}
		})
	}
}

// Two resets of one window id match when they differ by at most 2 seconds,
// and conflict when they differ by more.
func TestResetsMatchWithinTwoSeconds(t *testing.T) {
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			pair := func(shortOff, longOff time.Duration) string {
				return cards(Shape([]service.ReadingsPart{
					mini(p.reading(at(14, 15, 20), p.window(p.short, 300, 30, p.shortReset.Add(shortOff)), p.longW(40, p.longReset.Add(longOff)))),
					mbp(p.reading(at(14, 15, 28), p.shortW(34), p.longW(41, p.longReset))),
				}, 1, now, nil), p.name)
			}
			for _, off := range []time.Duration{time.Second, -time.Second, 2 * time.Second, -2 * time.Second} {
				if got := pair(0, off); got != "m_mbp[m_mbp m_mini]" {
					t.Errorf("long reset off by %s: cards = %s, want one", off, got)
				}
			}
			for _, off := range []time.Duration{2*time.Second + time.Millisecond, 2*time.Second + 900*time.Millisecond, 3 * time.Second, -3 * time.Second} {
				if got := pair(0, off); got != "m_mbp[m_mbp] m_mini[m_mini]" {
					t.Errorf("long reset off by %s: cards = %s, want two", off, got)
				}
			}
			// A non-matching reset on a shorter evidence window is a conflict
			// even when the longest window matches.
			if got := pair(3*time.Second, 0); got != "m_mbp[m_mbp] m_mini[m_mini]" {
				t.Errorf("short reset off by 3 s: cards = %s, want two", got)
			}
			// Three Macs: A-B differ by 2 s and B-C by 1 s (both merge), while
			// A-C differ by 3 s (conflict), so the component splits in every order.
			a := mini(p.reading(at(14, 15, 0), p.shortW(5), p.longW(40, p.longReset)))
			b := mbp(p.reading(at(14, 15, 10), p.shortW(5), p.longW(40, p.longReset.Add(2*time.Second))))
			c := air(p.reading(at(14, 15, 20), p.shortW(5), p.longW(40, p.longReset.Add(3*time.Second))))
			for _, order := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
				parts := []service.ReadingsPart{a, b, c}
				ordered := []service.ReadingsPart{parts[order[0]], parts[order[1]], parts[order[2]]}
				if got := cards(Shape(ordered, 1, now, nil), p.name); got != "m_air[m_air] m_mbp[m_mbp] m_mini[m_mini]" {
					t.Errorf("3-Mac 3 s conflict order %v: cards = %s, want three", order, got)
				}
			}
		})
	}
}

func TestTwoAccountsStayApart(t *testing.T) {
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			// The short windows match (Claude: first used in the same
			// hour); the long ones do not.
			v := Shape([]service.ReadingsPart{mini(p.reading(at(14, 15, 20), p.shortW(30), p.longW(40, p.longReset))),
				mbp(p.reading(at(14, 15, 28), p.shortW(34), p.longW(41, p.otherLong)))}, 1, now, nil)
			if got := cards(v, p.name); got != "m_mbp[m_mbp] m_mini[m_mini]" {
				t.Fatalf("cards = %s, want two", got)
			}
		})
	}
}

func TestDecreaseOnTheNewerReadingSplits(t *testing.T) {
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			shape := func(oldAt, newAt time.Time, oldUsed, newUsed int) string {
				// The newer reading is the Mac mini's: the order of the
				// parts is not the order of the readings.
				return cards(Shape([]service.ReadingsPart{mini(p.reading(newAt, p.shortW(5), p.longW(newUsed, p.longReset))),
					mbp(p.reading(oldAt, p.shortW(5), p.longW(oldUsed, p.longReset)))}, 1, now, nil), p.name)
			}
			if got := shape(at(14, 15, 0), at(14, 15, 28), 40, 38); got != "m_mini[m_mini] m_mbp[m_mbp]" {
				t.Fatalf("a drop of 2 points: cards = %s, want two", got)
			}
			if got := shape(at(14, 15, 0), at(14, 15, 28), 40, 39); got != "m_mini[m_mbp m_mini]" {
				t.Fatalf("a drop of 1 point (rounding): cards = %s, want one", got)
			}
			// Under 2 minutes apart the readings are unordered: no drop.
			if got := shape(at(14, 15, 27), at(14, 15, 28), 40, 30); got != "m_mini[m_mbp m_mini]" {
				t.Fatalf("readings a minute apart: cards = %s, want one", got)
			}
		})
	}
}

// Three Macs: A and B a minute apart (unordered), C newer and 2 points
// under A. A-B and B-C merge, A-C conflict: the component falls apart in
// every order of the machines' parts.
func TestThreeMacsDoNotDependOnOrder(t *testing.T) {
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			a := mini(p.reading(at(14, 15, 0), p.shortW(5), p.longW(40, p.longReset)))
			b := mbp(p.reading(at(14, 15, 1), p.shortW(5), p.longW(30, p.longReset)))
			c := air(p.reading(at(14, 15, 20), p.shortW(5), p.longW(38, p.longReset)))
			// Without the conflict: A-B merge, C is another account.
			d := air(p.reading(at(14, 15, 20), p.shortW(5), p.longW(38, p.otherLong)))
			for _, tc := range []struct {
				parts []service.ReadingsPart
				want  string
			}{
				{[]service.ReadingsPart{a, b, c}, "m_air[m_air] m_mbp[m_mbp] m_mini[m_mini]"},
				{[]service.ReadingsPart{a, b, d}, "m_air[m_air] m_mbp[m_mbp m_mini]"},
			} {
				for _, order := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
					parts := []service.ReadingsPart{tc.parts[order[0]], tc.parts[order[1]], tc.parts[order[2]]}
					if got := cards(Shape(parts, 1, now, nil), p.name); got != tc.want {
						t.Fatalf("order %v: cards = %s, want %s", order, got, tc.want)
					}
				}
			}
		})
	}
}

// No use on both Macs: windows whose reset is the read's time plus the
// length, or the epoch, are no evidence; two 0 % cards until the first use.
// Claude's week at 0 % after its reset keeps its fixed anchor: evidence.
func TestUnusedOnBothMacsStaysApart(t *testing.T) {
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			unused := func(obs time.Time) service.Reading {
				return p.reading(obs, p.window(p.short, 300, 0, obs.Add(5*time.Hour)), p.window(p.long, 10080, 0, time.Unix(0, 0)))
			}
			v := Shape([]service.ReadingsPart{mini(unused(at(14, 15, 20))), mbp(unused(at(14, 15, 28)))}, 1, now, nil)
			if got := cards(v, p.name); got != "m_mbp[m_mbp] m_mini[m_mini]" {
				t.Fatalf("cards = %s, want two", got)
			}
		})
	}
	p := providers[0]
	v := Shape([]service.ReadingsPart{mini(p.reading(at(14, 15, 20), p.longW(0, p.longReset))), mbp(p.reading(at(14, 15, 28), p.longW(0, p.longReset)))}, 1, now, nil)
	if got := cards(v, "claude"); got != "m_mbp[m_mbp m_mini]" {
		t.Fatalf("Claude's week at 0 %% after its reset: cards = %s, want one", got)
	}
}

// A refusal is on the card that holds its own Mac's reading of the key; a
// Mac with no reading of the key has its own card of refusals.
func TestRefusalOnItsOwnMacsCard(t *testing.T) {
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			refusal := func(seen int) service.Reached {
				return service.Reached{Provider: p.name, Name: p.long, ResetsAt: stamp(at(14, 23, 0)), SeenAt: stamp(at(14, 15, seen))}
			}
			v := Shape([]service.ReadingsPart{
				part("m_mini", "Mac mini", []service.Reading{p.reading(at(14, 15, 20), p.shortW(30), p.longW(40, p.longReset))}, refusal(21)),
				part("m_mbp", "MacBook Pro", []service.Reading{p.reading(at(14, 15, 28), p.shortW(34), p.longW(41, p.otherLong))}, refusal(22)),
				part("m_air", "MacBook Air", nil, refusal(23)),
			}, 1, now, nil)
			if got := cards(v, p.name); got != "m_mbp[m_mbp] m_air[m_air] m_mini[m_mini]" {
				t.Fatalf("cards = %s", got)
			}
			for _, a := range v.Accounts {
				if len(a.Reached) != 1 || a.Reached[0].Machine.ID != a.Machine.ID {
					t.Fatalf("card of %s has the refusals %+v", a.Machine.ID, a.Reached)
				}
			}
			// Merged: the older Mac's refusal is on the group's card.
			v = Shape([]service.ReadingsPart{
				part("m_mini", "Mac mini", []service.Reading{p.reading(at(14, 15, 20), p.shortW(30), p.longW(40, p.longReset))}, refusal(21)),
				mbp(p.reading(at(14, 15, 28), p.shortW(34), p.longW(41, p.longReset))),
			}, 1, now, nil)
			if a := only(t, v); a.Machine.ID != "m_mbp" || len(a.Reached) != 1 || a.Reached[0].Machine.ID != "m_mini" {
				t.Fatalf("merged card = %+v", a)
			}
		})
	}
}

// A match of Claude's 5 h window alone never merges: the week must be
// evidence on both, read on both and running.
func TestClaudeFiveHourMatchAloneDoesNotMerge(t *testing.T) {
	p := providers[0]
	full := mini(p.reading(at(14, 15, 20), p.shortW(30), p.longW(40, p.longReset)))
	unread := p.reading(at(14, 15, 28), p.shortW(34))
	unread.WindowsUnread = 1
	// The week at 0 % with its reset at the read's time plus a week: the
	// unstarted shape, no evidence.
	shaped := p.reading(at(14, 15, 28), p.shortW(34), p.longW(0, at(14, 15, 28).Add(7*24*time.Hour)))
	for name, r := range map[string]service.Reading{"week unread": unread, "week unstarted": shaped} {
		if got := cards(Shape([]service.ReadingsPart{full, mbp(r)}, 1, now, nil), "claude"); got != "m_mbp[m_mbp] m_mini[m_mini]" {
			t.Fatalf("%s: cards = %s, want two", name, got)
		}
	}
}

// With two cards of one key, the Home line names its card's machine.
func TestHomeLineNamesItsCard(t *testing.T) {
	p := providers[0]
	limit := service.Reached{Provider: "claude", Name: "five_hour", ResetsAt: stamp(at(14, 18, 0)), SeenAt: stamp(at(14, 15, 21))}
	v := Shape([]service.ReadingsPart{
		part("m_mini", "Mac mini", []service.Reading{p.reading(at(14, 15, 20), p.shortW(100), p.longW(40, p.longReset))}, limit),
		mbp(p.reading(at(14, 15, 28), p.shortW(34), p.longW(41, p.otherLong))),
	}, 1, now, nil)
	if v.Soon == nil || v.Soon.Machine != "m_mini" || v.Soon.Provider != "claude" {
		t.Fatalf("soon = %+v", v.Soon)
	}
}

// declared is a plugin set whose providers declare their longest window.
type declared map[string]int

func (declared) UsageStaleAfter(string) time.Duration { return service.UsageStale }
func (declared) ProviderName(p string) string         { return p }
func (d declared) UsageLongestWindow(p string) int    { return d[p] }

// A provider that declares its longest window (Claude's week) merges two
// readings only on a match of that window: two readings with only their 5 h
// windows, or with a week whose reset is not readable, stay apart.
func TestDeclaredLongestWindowMustMatch(t *testing.T) {
	p := providers[0]
	plugins := declared{"claude": 10080}
	unreadable := func(obs time.Time, used int) service.Reading {
		w := p.longW(40, p.longReset)
		w.ResetsAt = ""
		return p.reading(obs, p.shortW(used), w)
	}
	for name, parts := range map[string][]service.ReadingsPart{
		"5 h only":            {mini(p.reading(at(14, 15, 20), p.shortW(20))), mbp(p.reading(at(14, 15, 28), p.shortW(92)))},
		"week with no reset":  {mini(unreadable(at(14, 15, 20), 20)), mbp(unreadable(at(14, 15, 28), 92))},
		"one week unreadable": {mini(p.reading(at(14, 15, 20), p.shortW(20), p.longW(40, p.longReset))), mbp(unreadable(at(14, 15, 28), 92))},
	} {
		if got := cards(Shape(parts, 1, now, plugins), "claude"); got != "m_mbp[m_mbp] m_mini[m_mini]" {
			t.Errorf("%s: cards = %s, want two", name, got)
		}
	}
	match := []service.ReadingsPart{mini(p.reading(at(14, 15, 20), p.shortW(20), p.longW(40, p.longReset))), mbp(p.reading(at(14, 15, 28), p.shortW(92), p.longW(41, p.longReset)))}
	if got := cards(Shape(match, 1, now, plugins), "claude"); got != "m_mbp[m_mbp m_mini]" {
		t.Errorf("a week match: cards = %s, want one", got)
	}
	// A provider that declares none keeps the longest running window of
	// each reading: two 5 h only readings that match merge.
	if got := cards(Shape([]service.ReadingsPart{mini(p.reading(at(14, 15, 20), p.shortW(20))), mbp(p.reading(at(14, 15, 28), p.shortW(92)))}, 1, now, nil), "claude"); got != "m_mbp[m_mbp m_mini]" {
		t.Errorf("no declaration: cards = %s, want one", got)
	}
}

// The declared length holds on both readings: a shared window id and reset
// that one Mac reads as the declared length and the other as a shorter one
// is no proof, in either machine order.
func TestDeclaredLengthOnBothReadings(t *testing.T) {
	plugins := declared{"p": 10080}
	reset := at(16, 9, 0)
	reading := func(minutes, used int, obs time.Time) service.Reading {
		return service.Reading{Provider: "p", Source: "s", Arrival: harness.UsagePulled, ObservedAt: stamp(obs),
			Windows: []harness.UsageWindow{{ID: "w", Label: "w", WindowMinutes: minutes, UsedPercent: used, ResetsAt: stamp(reset)}}}
	}
	for _, order := range []struct{ long, short service.ReadingsPart }{
		{mini(reading(10080, 40, at(14, 15, 20))), mbp(reading(300, 41, at(14, 15, 28)))},
		{mbp(reading(10080, 40, at(14, 15, 20))), mini(reading(300, 41, at(14, 15, 28)))},
	} {
		for _, parts := range [][]service.ReadingsPart{{order.long, order.short}, {order.short, order.long}} {
			if got := cards(Shape(parts, 1, now, plugins), "p"); strings.Count(got, "[") != 2 {
				t.Fatalf("cards = %s, want two", got)
			}
		}
	}
	// Both at the declared length: one card.
	if got := cards(Shape([]service.ReadingsPart{mini(reading(10080, 40, at(14, 15, 20))), mbp(reading(10080, 41, at(14, 15, 28)))}, 1, now, plugins), "p"); got != "m_mbp[m_mbp m_mini]" {
		t.Fatalf("cards = %s, want one", got)
	}
}
