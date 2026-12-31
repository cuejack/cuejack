package appkit

import (
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func deals(harnesses ...string) menubar.MotionEvent {
	e := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: len(harnesses), Caller: "claude"}
	for _, h := range harnesses {
		e.Cards = append(e.Cards, menubar.MotionCard{Harness: h})
	}
	return e
}

// The first event waits 400 ms for others; events that arrive while a
// play runs or during the 3 s after it merge into the next play; a play
// draws at most six cards, each with its own verdict.
func TestMotionQueueMergesAndSpaces(t *testing.T) {
	var q motionQueue
	t0 := time.Unix(1000, 0)
	q.add(t0, deals("a", "b", "c", "d"))
	q.add(t0.Add(100*time.Millisecond), deals("e", "f", "g"))
	report := menubar.MotionEvent{Kind: menubar.MotionReport, Cards: []menubar.MotionCard{{Harness: "a", Verdict: ownerview.VerdictNogo}}, Count: 1, Rejected: 1}
	q.add(t0.Add(200*time.Millisecond), report)
	if _, ok := q.next(t0.Add(399*time.Millisecond), playGap); ok {
		t.Fatal("a play started inside the merge window")
	}
	e, ok := q.next(t0.Add(400*time.Millisecond), playGap)
	if !ok || e.Kind != menubar.MotionDeal || len(e.Cards) != menubar.MotionCards || e.Count != 7 || e.Caller != "claude" {
		t.Fatalf("merged deal: %+v %v", e, ok)
	}
	if _, ok := q.next(t0.Add(10*time.Second), playGap); ok {
		t.Fatal("a play started while one runs")
	}
	end := t0.Add(2 * time.Second)
	q.ended(end)
	// A second report arrives during the gap and merges with the first.
	q.add(end.Add(2500*time.Millisecond), menubar.MotionEvent{Kind: menubar.MotionReport, Cards: []menubar.MotionCard{{Harness: "b"}}, Count: 1})
	if _, ok := q.next(end.Add(2999*time.Millisecond), playGap); ok {
		t.Fatal("a play started inside the 3 s gap")
	}
	e, ok = q.next(end.Add(3*time.Second), playGap)
	want := []menubar.MotionCard{{Harness: "a", Verdict: ownerview.VerdictNogo}, {Harness: "b"}}
	if !ok || e.Kind != menubar.MotionReport || e.Count != 2 || e.Rejected != 1 || !slices.Equal(e.Cards, want) {
		t.Fatalf("report: %+v %v", e, ok)
	}
	q.ended(end.Add(4 * time.Second))
	q.add(end.Add(5*time.Second), deals("x"))
	q.drop(nil)
	if _, ok := q.next(end.Add(time.Minute), playGap); ok {
		t.Fatal("a dropped play started")
	}
}

func motionModel(mode string, settingsRead bool) menubar.Model {
	return menubar.Model{StatusRead: true, Online: true, SettingsRead: settingsRead, Settings: service.Settings{MenuBarMotion: mode}}
}

// Repeating motion needs a fresh, online status read: an outage stops the
// turn and the hop at once, a good read again starts them.
func TestMotionGateRepeatNeedsAFreshRead(t *testing.T) {
	seen := look{inBar: true}
	good := motionModel("", true)
	if g := gateOf(good, false, seen); !g.repeat || g.holds() != "" || g.mode != task.MenuBarMotionIsland {
		t.Fatalf("good read: %+v", g)
	}
	for name, out := range map[string]func(*menubar.Model){
		"failed":  func(m *menubar.Model) { m.StatusRead = false },
		"stale":   func(m *menubar.Model) { m.Stale = true },
		"offline": func(m *menubar.Model) { m.Online = false },
	} {
		m := good
		out(&m)
		if g := gateOf(m, false, seen); g.repeat {
			t.Fatalf("%s: the turn and the hop go on: %+v", name, g)
		}
	}
	if g := gateOf(good, false, look{inBar: true, reduce: true}); g.repeat {
		t.Fatal("Reduce Motion: repeat")
	}
	for _, l := range []look{{}, {inBar: true, occluded: true}, {occluded: true}} {
		if g := gateOf(good, false, l); g.repeat || g.holds() != "" {
			t.Fatalf("an item that is not drawn %+v: %+v", l, g)
		}
	}
}

// The star turns while an executor works on a fresh source; a need hops
// only while one comes from a fresh source (NeedsFresh), else it stays
// lifted, still; nothing repeats without the gate's repeat.
func TestMarkLoopsFollowFreshSources(t *testing.T) {
	on, off := motionGate{repeat: true}, motionGate{}
	m := motionModel("", true)
	m.ExecutorsWorking = 2
	if spin, hop, lifted := loops(m, "working", on); !spin || hop || lifted {
		t.Fatal("working: no turn")
	}
	if spin, _, _ := loops(m, "working", off); spin {
		t.Fatal("working without repeat: turn")
	}
	m.ExecutorsWorking = 0
	if spin, _, _ := loops(m, "working", on); spin {
		t.Fatal("no executor works: turn")
	}
	m.NeedsFresh = true
	if _, hop, lifted := loops(m, "needs-you", on); !hop || lifted {
		t.Fatal("a fresh need: no hop")
	}
	if _, hop, lifted := loops(m, "needs-you", off); hop || !lifted {
		t.Fatal("a fresh need without repeat: not still")
	}
	m.NeedsFresh = false
	if _, hop, lifted := loops(m, "needs-you", on); hop || !lifted {
		t.Fatal("needs only from stale sources: the need hops")
	}
}

// Until the first good settings read the mark is the still image and no
// play starts; a good read with no value is Island; a stored Off holds.
func TestMotionGateWaitsForTheSettingsRead(t *testing.T) {
	seen := look{inBar: true}
	if g := gateOf(motionModel("strip", false), false, seen); g.mode != task.MenuBarMotionOff || g.holds() != "off" || g.repeat {
		t.Fatalf("settings not read: %+v", g)
	}
	if g := gateOf(motionModel("", true), false, seen); g.mode != task.MenuBarMotionIsland {
		t.Fatalf("absent value: %+v", g)
	}
	if g := gateOf(motionModel("off", true), false, seen); g.mode != task.MenuBarMotionOff || g.holds() != "off" {
		t.Fatalf("stored Off: %+v", g)
	}
}

// A play in progress ends on the one cancel path when the
// setting changes or goes Off, the popover opens or Reduce Motion comes on;
// a play started reduced may finish.
func TestMotionGateCancelsAPlay(t *testing.T) {
	seen := look{inBar: true}
	m := motionModel("strip", true)
	playing := gateOf(m, false, seen)
	off := motionModel("off", true)
	island := motionModel("island", true)
	for name, g := range map[string]motionGate{
		"off":     gateOf(off, false, seen),
		"mode":    gateOf(island, false, seen),
		"popover": gateOf(m, true, seen),
		"reduce":  gateOf(m, false, look{inBar: true, reduce: true}),
	} {
		if g.cancels(playing) == "" {
			t.Fatalf("%s did not end the play", name)
		}
	}
	if gateOf(m, false, seen).cancels(playing) != "" {
		t.Fatal("no change ended the play")
	}
	reduced := gateOf(m, false, look{inBar: true, reduce: true})
	if reduced.cancels(reduced) != "" {
		t.Fatal("a reduced play was ended by staying reduced")
	}
}

// A strip play holds long enough to be seen whole: each kind ends one
// card length after its last card starts, then holds 2.5 s and 300 ms
// (the strip's lengths are unchanged by the panel's removal).
func TestStripLengthHoldsTheEnd(t *testing.T) {
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	for _, c := range []struct {
		kind string
		n    int
		want time.Duration
	}{
		{menubar.MotionDeal, 1, ms(450 + 2500 + 300)},
		{menubar.MotionDeal, 3, ms(2*140 + 450 + 2500 + 300)},
		{menubar.MotionDeal, 0, ms(450 + 2500 + 300)},
		{menubar.MotionReport, 2, ms(140 + 365 + 2500 + 300)},
		{menubar.MotionCancel, 1, ms(730 + 2500 + 300)},
		{menubar.MotionStart, 1, ms(840 + 2500 + 300)},
	} {
		if got := stripLength(c.kind, c.n); got != c.want {
			t.Errorf("%s ×%d: %v, want %v", c.kind, c.n, got, c.want)
		}
	}
}

// A need is told once while the menu bar runs: not one that was there from the
// start, not again when it goes back to its caller or a read fails and it
// returns, nor one that was let go by; one not told yet waits until it is.
func TestNeedsAreToldOnce(t *testing.T) {
	now := time.Unix(500, 0)
	fact := func(id string, waits, quiet bool) menubar.NeedFact {
		return menubar.NeedFact{ID: id, Card: menubar.MotionCard{Task: "/" + id}, Waits: waits, Quiet: quiet}
	}
	var q motionQueue
	hear := func(want int, facts ...menubar.NeedFact) {
		t.Helper()
		q.hearNeeds(now, facts)
		got := 0
		for _, e := range q.pending {
			got += e.Count
		}
		if got != want || len(q.pending) > 1 {
			t.Fatalf("%d wait, want %d: %+v", got, want, q.pending)
		}
	}
	hear(0, fact("old", true, true))
	hear(1, fact("old", true, false), fact("a", true, false))
	hear(0, fact("old", false, false), fact("a", false, false)) // a failed read
	hear(1, fact("old", true, false), fact("a", true, false))
	if e := q.pop(now); e.Count != 1 || e.Cards[0].Task != "/a" {
		t.Fatalf("told %+v", e)
	}
	hear(0, fact("a", true, false))
	hear(0, fact("a", false, false))
	hear(0, fact("a", true, false))
	hear(1, fact("a", true, false), fact("b", true, false))
	q.drop(nil)
	hear(0, fact("a", true, false), fact("b", true, false))
}
