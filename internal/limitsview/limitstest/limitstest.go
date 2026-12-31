// Package limitstest holds the synthetic readings of the limit cards'
// canvases as the
// machines' parts of an owner read, for the tests, the phone's route and
// its fixture. Every reading is made up; nothing is read.
package limitstest

import (
	"context"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// Now is the canvases' clock: Saturday 2026-11-14 15:30 UTC.
var Now = At(14, 15, 30)

// At is a time of November 2026, UTC.
func At(d, h, m int) time.Time { return time.Date(2026, 11, d, h, m, 0, 0, time.UTC) }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// The machines of the canvases.
const (
	Mini = "m_4f2a9c1e"
	MBP  = "m_b81d07aa"
)

func five(used int, reset time.Time) harness.UsageWindow {
	return harness.UsageWindow{ID: "five_hour", Label: "5h", WindowMinutes: 300, UsedPercent: used, ResetsAt: stamp(reset)}
}

func week(used int) harness.UsageWindow {
	return harness.UsageWindow{ID: "seven_day", Label: "week", WindowMinutes: 10080, UsedPercent: used, ResetsAt: stamp(At(17, 9, 0))}
}

func claude(obs time.Time, w ...harness.UsageWindow) service.Reading {
	// The tier as the Claude adapter's account notice gives it. Claude's
	// readings are pushed: its Mod and its turns.
	return service.Reading{Provider: "claude", Source: "mod", Arrival: harness.UsagePushed, Plan: "max", ObservedAt: stamp(obs), Windows: w}
}

var codex = service.Reading{Provider: "codex", Source: "app-server", Arrival: harness.UsagePulled, Plan: "pro", ObservedAt: stamp(At(14, 15, 29)),
	Windows: []harness.UsageWindow{{ID: "weekly", Label: "week", WindowMinutes: 10080, UsedPercent: 17, ResetsAt: stamp(At(18, 6, 0))}}}

// agyObs is when the Antigravity reading was observed.
var agyObs = At(14, 15, 26)

// agyWindow is a window of agy's reading; used 0 is no use at all (agy's
// fraction 1: Unused).
func agyWindow(group, id, label string, minutes, used int, reset time.Time) harness.UsageWindow {
	return harness.UsageWindow{ID: group + "/" + id, Group: group, Label: label, WindowMinutes: minutes, UsedPercent: used, ResetsAt: stamp(reset), Unused: used == 0}
}

// agy is an Antigravity reading as agy's usage source gives it: no tier; groups of
// windows; a group no use started, whose resets are 1970-01-01 and the read's
// time plus the length.
var agy = service.Reading{Provider: "antigravity", Source: "agy-usage", Arrival: harness.UsagePulled, ObservedAt: stamp(agyObs),
	Windows: []harness.UsageWindow{
		agyWindow("Claude and GPT models", "five_hour", "5h", 300, 92, At(14, 16, 55)),
		agyWindow("Claude and GPT models", "weekly", "week", 10080, 61, At(16, 12, 40)),
		agyWindow("Gemini Models", "five_hour", "5h", 300, 3, At(14, 20, 21)),
		agyWindow("Gemini Models", "weekly", "week", 10080, 47, At(15, 8, 0)),
		agyWindow("Gemini 4 Argon", "five_hour", "5h", 300, 0, agyObs.Add(5*time.Hour)),
		agyWindow("Gemini 4 Argon", "weekly", "week", 10080, 0, time.Unix(0, 0)),
	}}

var obs = At(14, 15, 27)

func answered(id, name string, r []service.Reading, reached ...service.Reached) service.ReadingsPart {
	if r == nil {
		r = []service.Reading{}
	}
	if reached == nil {
		reached = []service.Reached{}
	}
	return service.ReadingsPart{Machine: service.UsageMachine{ID: id, Name: name, State: service.UsageAnswered},
		Readings: &service.Readings{Readings: r, Reached: reached}}
}

func mini(r ...service.Reading) service.ReadingsPart { return answered(Mini, "Mac mini", r) }
func mbp(r ...service.Reading) service.ReadingsPart  { return answered(MBP, "MacBook Pro", r) }

var slow = service.ReadingsPart{Machine: service.UsageMachine{ID: MBP, Name: "MacBook Pro", State: service.UsageSlow, Reason: "No answer within 8 seconds."}}

// State is one canvas state: its name and the machines' parts.
type State struct {
	Name  string
	Parts []service.ReadingsPart
}

// States are the canvases' states in their order.
func States() []State {
	nolen := five(68, At(14, 18, 0))
	nolen.ID, nolen.Label, nolen.WindowMinutes = "seven_day_oauth_apps", "seven_day_oauth_apps", 0
	// A week that began on Friday 09:00, at 24 %: full in 4 d 4 h, days
	// ahead: amber with its words.
	far := week(24)
	far.ResetsAt = stamp(At(20, 9, 0))
	reached := service.Reached{Provider: "claude", Name: "five_hour", ResetsAt: stamp(At(14, 16, 50)), SeenAt: stamp(At(14, 15, 12))}
	return []State{
		{"on", []service.ReadingsPart{mini(claude(obs, five(34, At(14, 18, 0)), week(52)), codex), mbp()}},
		{"over", []service.ReadingsPart{mini(claude(obs, five(68, At(14, 18, 0)), week(52)), codex), mbp()}},
		{"two", []service.ReadingsPart{mini(claude(obs, five(34, At(14, 18, 0)), week(70))), mbp()}},
		// The 5h window began 8 minutes ago, under 3 % of it: no projection
		// yet.
		{"early", []service.ReadingsPart{mini(claude(At(14, 15, 28), five(9, At(14, 20, 20)), week(52))), mbp()}},
		{"hot", []service.ReadingsPart{mini(claude(obs, five(92, At(14, 18, 0)), week(52))), mbp()}},
		// A pushed reading of 42 minutes ago: old, with its projection.
		{"old", []service.ReadingsPart{mini(claude(At(14, 14, 48), five(68, At(14, 18, 0)), week(52))), mbp()}},
		// A pulled reading of 42 minutes ago: Cuejack's read failed, stale.
		{"stale", []service.ReadingsPart{mini(oldCodex), mbp()}},
		// The 5h window reset at 15:29, after the reading: its percent is
		// void until a new reading.
		{"reset", []service.ReadingsPart{mini(claude(obs, five(68, At(14, 15, 29)), week(52))), mbp()}},
		{"nolen", []service.ReadingsPart{mini(claude(obs, five(34, At(14, 18, 0)), nolen)), mbp()}},
		{"out", []service.ReadingsPart{answered(Mini, "Mac mini", []service.Reading{claude(obs, five(100, At(14, 16, 50)), week(60))}, reached), mbp()}},
		// The MacBook Pro's reading of the same account (its resets
		// match) is newer: it is taken whole.
		{"newer", []service.ReadingsPart{mini(claude(At(14, 14, 52), five(60, At(14, 18, 0)), week(50)), codex), mbp(claude(At(14, 15, 28), five(68, At(14, 18, 0)), week(52)))}},
		{"away", []service.ReadingsPart{mini(claude(obs, five(68, At(14, 18, 0)), week(52)), codex), slow}},
		// Two account keys of one provider, one on each Mac: two cards.
		{"accounts", []service.ReadingsPart{mini(claude(obs, five(34, At(14, 18, 0)))), mbp(func() service.Reading {
			r := claude(At(14, 15, 28), five(71, At(14, 19, 20)))
			r.Account = "/Users/x/.claude-work"
			return r
		}())}},
		{"none", []service.ReadingsPart{mini(), slow}},
		// The cached reading's 5h window reset at 15:29; a refusal
		// seen at 15:30 resets at 20:30. It outlives that window: a line
		// of the card with its own reset, never hidden by the reading's.
		{"outlived", []service.ReadingsPart{answered(Mini, "Mac mini", []service.Reading{claude(obs, five(100, At(14, 15, 29)), week(60))},
			service.Reached{Provider: "claude", Name: "five_hour", ResetsAt: stamp(At(14, 20, 30)), SeenAt: stamp(At(14, 15, 30))}), mbp()}},
		{"far", []service.ReadingsPart{mini(claude(obs, five(34, At(14, 18, 0)), far)), mbp()}},
		// Three providers: the Antigravity card shows its mark and name
		// beside Claude's and Codex's.
		{"agy", []service.ReadingsPart{mini(claude(obs, five(34, At(14, 18, 0)), week(52)), codex, agy), mbp()}},
		// The chosen design's readings:
		// Claude full before its reset, Codex stale on the MacBook Pro,
		// Antigravity's groups.
		{"compact", []service.ReadingsPart{mini(claude(obs, five(68, At(14, 18, 0)), week(52)), agy), mbp(staleCodex)}},
		// agy left one bucket unread.
		{"unread", []service.ReadingsPart{mini(unread), mbp()}},
		// Four rows, each with another freshness: Claude old,
		// Codex fresh; the two Macs' Antigravity readings of one key show
		// two accounts (their Gemini weeks reset at other times): two
		// cards, each naming its Mac, the Mac mini's stale.
		{"morning", []service.ReadingsPart{mini(claude(At(14, 9, 30), five(26, At(14, 18, 0)), week(37)), codex, agyMini), mbp(agyMBP)}},
		// A stale reading of a Mac with a 40-character CJK name: the
		// icon and the age stay whole, the name gives way.
		{"longname", []service.ReadingsPart{answered(Mini, LongName, []service.Reading{oldCodex}), mbp()}},
	}
}

// LongName is a valid display name of 40 CJK characters.
const LongName = "工作室里的苹果迷你主机工作室里的苹果迷你主机工作室里的苹果迷你主机工作室里的苹果"

// oldCodex is a Codex reading of 42 minutes ago.
var oldCodex = func() service.Reading {
	r := codex
	r.ObservedAt = stamp(At(14, 14, 48))
	return r
}()

// agyMBP is a fresh Antigravity reading of the MacBook Pro, Gemini
// Models only.
var agyMBP = service.Reading{Provider: "antigravity", Source: "agy-usage", Arrival: harness.UsagePulled, ObservedAt: stamp(agyObs),
	Windows: []harness.UsageWindow{
		agyWindow("Gemini Models", "five_hour", "5h", 300, 3, At(14, 20, 21)),
		agyWindow("Gemini Models", "weekly", "week", 10080, 47, At(15, 8, 0)),
	}}

// agyMini is the Mac mini's Antigravity reading of 19 hours ago, whose
// Gemini week resets at another time than agyMBP's: another account.
var agyMini = service.Reading{Provider: "antigravity", Source: "agy-usage", Arrival: harness.UsagePulled, ObservedAt: stamp(At(13, 20, 30)),
	Windows: []harness.UsageWindow{
		agyWindow("Claude and GPT models", "five_hour", "5h", 300, 64, At(14, 18, 30)),
		agyWindow("Claude and GPT models", "weekly", "week", 10080, 35, At(16, 12, 40)),
		agyWindow("Gemini Models", "weekly", "week", 10080, 43, At(15, 20, 0)),
	}}

// staleCodex is a Codex reading of 2 hours ago.
var staleCodex = func() service.Reading {
	r := codex
	r.ObservedAt = stamp(At(14, 13, 30))
	return r
}()

// unread is agy's reading with one bucket it could not read.
var unread = func() service.Reading {
	r := agy
	r.Windows, r.WindowsUnread = r.Windows[:4], 1
	return r
}()

// Reader is a limitsview.Reader over a state's parts. Names are the plugins
// that name the providers, nil for none.
type Reader struct {
	Parts []service.ReadingsPart
	Names *harness.Registry
}

func (r *Reader) ProviderName(provider string) string { return r.Names.ShortName(provider) }

func (r *Reader) LimitReadings(context.Context) ([]service.ReadingsPart, error) { return r.Parts, nil }

func (*Reader) UsageStaleAfter(string) time.Duration { return service.UsageStale }

func (*Reader) UsageLongestWindow(string) int { return 0 }
