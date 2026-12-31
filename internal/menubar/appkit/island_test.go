package appkit

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/task"
)

// Where a play goes, for every mode, place and kind: Island plays every
// kind in the island, the item drawn or parked; Strip widens a drawn item
// and plays every kind in the island when the item is parked; an occluded
// item is parked; there is no Panel (a stored "panel" is Island); the
// open popover has none (full screen is the destination's:
// TestIslandDestinationAtStart, TestIslandOccludedItemPlays).
func TestIslandRoutes(t *testing.T) {
	m := menubar.Model{SettingsRead: true}
	gate := func(mode string, open bool, l look) motionGate {
		m.Settings.MenuBarMotion = mode
		return gateOf(m, open, l)
	}
	drawn, parked, occluded := look{inBar: true}, look{}, look{inBar: true, occluded: true}
	deal, report := menubar.MotionDeal, menubar.MotionReport
	type routeCase struct {
		mode string
		open bool
		l    look
		kind string
		want string
	}
	var cases []routeCase
	for _, kind := range []string{deal, report, menubar.MotionCancel, menubar.MotionStart} {
		cases = append(cases,
			routeCase{"island", false, drawn, kind, routeIsland},
			routeCase{"island", false, look{inBar: true, reduce: true}, kind, routeIsland},
			routeCase{"island", false, parked, kind, routeIsland},
			routeCase{"island", false, occluded, kind, routeIsland},
			routeCase{"island", true, drawn, kind, routeNone},
			routeCase{"strip", false, drawn, kind, routeStrip},
			routeCase{"strip", false, look{inBar: true, reduce: true}, kind, routeMark},
			routeCase{"strip", false, parked, kind, routeIsland},
			routeCase{"strip", false, look{reduce: true}, kind, routeIsland},
			routeCase{"strip", false, occluded, kind, routeIsland},
			routeCase{"panel", false, drawn, kind, routeIsland},
			routeCase{"panel", false, parked, kind, routeIsland},
			routeCase{"", false, drawn, kind, routeIsland},
			routeCase{"panel", false, occluded, kind, routeIsland},
			routeCase{"off", false, drawn, kind, routeNone},
			routeCase{"off", false, parked, kind, routeNone},
		)
	}
	for _, c := range cases {
		if got := gate(c.mode, c.open, c.l).route(c.kind); got != c.want {
			t.Errorf("%s open=%t %+v %s: %q, want %q", c.mode, c.open, c.l, c.kind, got, c.want)
		}
	}
	// A play whose route changes ends (it never jumps): a strip deal when
	// the item is parked.
	if !gate("strip", false, parked).moves(deal, routeStrip) || gate("strip", false, drawn).moves(deal, routeStrip) {
		t.Fatal("the strip's route change")
	}
}

// The destination: a play may run on a known display without a
// full-screen app; a running play leaves when its display enters full
// screen, is no longer known, or another display becomes the destination.
func TestIslandDestinationLeaves(t *testing.T) {
	one := islandDest{display: 1, known: true}
	if !one.open() || (islandDest{display: 1, known: true, full: true}).open() || (islandDest{}).open() {
		t.Fatal("open")
	}
	for _, c := range []struct {
		cur    islandDest
		leaves bool
	}{
		{one, false},
		{islandDest{display: 1, known: true, full: true}, true},
		{islandDest{display: 2, known: true}, true},
		{islandDest{}, true},
	} {
		if one.leaves(c.cur) != c.leaves {
			t.Errorf("%+v: leaves %t", c.cur, !c.leaves)
		}
	}
}

// A status item is in the bar in a menu bar strip with its mark clear of
// the notches, not off every strip or with its mark under a notch. The window's padding or a widened strip meeting the
// notch does not park a clear mark (the notch case follows NSScreen's
// documented auxiliary areas, unprobed).
func TestItemPlaceParksUnderTheNotch(t *testing.T) {
	r := func(x, y, w, h float64) rect { return rect{Origin: point{X: x, Y: y}, Size: size{W: w, H: h}} }
	screens := []rect{r(0, 0, 1512, 982)}
	notch := []rect{r(656, 945, 200, 37)}
	// The notch spans x 656 to 856; a mark is 18 pt, 9.5 pt into the
	// window's frame here.
	mark := func(item rect, x float64) rect { return r(item.Origin.X+x, item.Origin.Y+9.5, 18, 18) }
	for _, c := range []struct {
		name  string
		item  rect
		markX float64
		inBar bool
	}{
		{"drawn", r(1300, 945, 38, 37), 10, true},
		{"under the notch", r(700, 945, 38, 37), 10, false},
		{"window over the right edge, mark clear", r(855.5, 945, 38, 37), 10, true},
		{"mark over the right edge", r(830, 945, 38, 37), 10, false},
		{"window over the left edge, mark clear", r(630, 945, 38, 37), 2, true},
		{"mark over the left edge", r(630, 945, 38, 37), 10, false},
		{"widened strip over the notch, mark clear", r(700, 945, 200, 37), 179, true},
		{"widened strip, mark under the notch", r(600, 945, 200, 37), 179, false},
		{"parked below the screen", r(0, -30, 38, 30), 10, false},
	} {
		if got := itemInBar(c.item, mark(c.item, c.markX), screens, notch); got != c.inBar {
			t.Errorf("%s: in the bar %t", c.name, got)
		}
	}
	item := r(700, 945, 38, 37)
	if !itemInBar(item, mark(item, 10), screens, nil) {
		t.Fatal("no notch, no parking")
	}
}

// The island's outline keeps the same steps closed and open, so a path
// animation morphs it: on a notch display its top is flush with the
// screen's top, closed the notch itself, open the wide card (340 ×
// 112); without a notch a pill under the menu bar, 70 × 18 closed and 320
// × 92 open. The flare's edge runs from below the band around the foot.
func TestIslandPathKeepsItsSteps(t *testing.T) {
	ops := func(steps []pathStep) string {
		var s []byte
		for _, st := range steps {
			s = append(s, st.op)
		}
		return string(s)
	}
	box := func(steps []pathStep) (l, top, r, b float64) {
		l, top = math.Inf(1), math.Inf(1)
		for _, st := range steps {
			for i := 0; i+1 < len(st.p); i += 2 {
				l, r = math.Min(l, st.p[i]), math.Max(r, st.p[i])
				top, b = math.Min(top, st.p[i+1]), math.Max(b, st.p[i+1])
			}
		}
		return l, top, r, b
	}
	closed, open, lay := islandShapes(200, 190, 37, 37, false)
	c, o := islandPath(closed), islandPath(open)
	if ops(c) != ops(o) || len(c) == 0 || lay != islandWide {
		t.Fatalf("steps differ: %q %q", ops(c), ops(o))
	}
	if l, top, r, b := box(c); l != 105 || r != 295 || top != 0 || b != 37 {
		t.Fatalf("closed is not the notch: %v %v %v %v", l, top, r, b)
	}
	if l, top, r, b := box(o); l != 30 || r != 370 || top != 0 || b != 112 {
		t.Fatalf("open is not the wide card: %v %v %v %v", l, top, r, b)
	}
	pc, po, pl := islandShapes(200, 0, 0, 30, false)
	if !po.float || po.top != 30+islandPillGap || ops(islandPath(pc)) != ops(islandPath(po)) || pl != islandPill {
		t.Fatalf("pill: %+v", po)
	}
	if l, top, r, b := box(islandPath(po)); r-l != 320 || b-top != 92 {
		t.Fatalf("open pill %v × %v", r-l, b-top)
	}
	if l, top, r, b := box(islandPath(pc)); r-l != 70 || b-top != 18 {
		t.Fatalf("closed pill %v × %v", r-l, b-top)
	}
	if l, top, r, b := box(lowerEdge(open, 40)); top != 40 || b != 112-.75 || l != 30.75 || r != 369.25 {
		t.Fatalf("flare edge %v %v %v %v", l, top, r, b)
	}
}

// The springs: response and damping fraction to
// the mass-1 stiffness and damping. The plan: the content blurs in when
// the shape first reaches 60 %, the cards start 120 ms later 140 ms
// apart; each kind's last motion (a deal's 450 ms flight; a report's
// wave, the tile's turn after the cards and, with a failure, the flare; a
// cancel's burn and its last speck of ash; a start's lift and the waiting
// cards closing up); the hold of 2.5 s; the content leaves and the shape
// closes 60 ms later; Reduce Motion fades in and out around the hold.
func TestIslandSpringAndLength(t *testing.T) {
	near := func(a, b, tol float64) bool { return math.Abs(a-b) <= tol }
	for _, c := range []struct {
		s    springSpec
		k, d float64
	}{{islandOpen, 273.4, 27.1}, {islandClose, 438.6, 39.8}, {islandGrow, 385.5, 31.4}} {
		if k, d := c.s.constants(); !near(k, c.k, .1) || !near(d, c.d, .1) {
			t.Fatalf("%+v: %.1f %.1f", c.s, k, d)
		}
	}
	closed, open, l := islandShapes(200, 190, 37, 37, false)
	in, settle := islandOpen.times(holdsAt(closed, open, l))
	if in < 60*time.Millisecond || in > 260*time.Millisecond || settle <= in || settle > 1200*time.Millisecond {
		t.Fatalf("open: holds the content at %v, settled at %v", in, settle)
	}
	_, grow := islandGrow.times(1)
	ash := func(k int, start time.Duration) (end time.Duration) { // the last speck of card k's embers
		for _, em := range embersOf(k) {
			end = max(end, start+em.delay+em.fly+60*time.Millisecond)
		}
		return end
	}
	wave := in + islandSettle + 120*time.Millisecond + 90*time.Millisecond + 365*time.Millisecond // two cards, the second turned
	first := func(n int) time.Duration { return in + islandSettle + time.Duration(n-1)*cardStagger }
	for _, c := range []struct {
		name                 string
		kind                 string
		n                    int
		turns, failed, packs bool
		last                 time.Duration
	}{
		{"deal 1", menubar.MotionDeal, 1, false, false, false, first(1) + 450*time.Millisecond},
		{"deal 3", menubar.MotionDeal, 3, false, false, false, first(3) + 450*time.Millisecond},
		{"deal 0", menubar.MotionDeal, 0, false, false, false, first(1) + 450*time.Millisecond},
		{"report", menubar.MotionReport, 2, true, false, false, wave + 220*time.Millisecond + 200*time.Millisecond + turnLength + glintTime},
		{"report no verdict", menubar.MotionReport, 2, false, false, false, wave + 220*time.Millisecond},
		{"report failed", menubar.MotionReport, 2, true, true, false, wave + 260*time.Millisecond + 380*time.Millisecond + turnLength + max(islandFlareLift, grow)},
		{"cancel", menubar.MotionCancel, 2, false, false, false, max(ash(0, first(1)), ash(1, first(2)))},
		{"start", menubar.MotionStart, 1, false, false, false, first(1) + 450*time.Millisecond},
		{"start packs", menubar.MotionStart, 1, false, false, true, first(1) + 690*time.Millisecond},
	} {
		p := planIsland(playSpec{kind: c.kind, n: c.n, tileTurns: c.turns, failed: c.failed, packs: c.packs, in: in, fails: []bool{false, c.failed}[:min(c.n, 2)], passed: c.turns && !c.failed})
		if p.in != in || p.starts[0] != in+120*time.Millisecond || p.last != c.last {
			t.Errorf("%s: %+v, last want %v", c.name, p, c.last)
		}
		tile := time.Duration(0)
		if c.turns {
			tile = c.last - turnLength - glintTime
			if c.failed {
				tile = c.last - turnLength - max(islandFlareLift, grow)
			}
		}
		if c.kind == menubar.MotionReport && (p.tileTurn != tile || (p.flare != 0) != c.failed) {
			t.Errorf("%s: tile %v flare %v", c.name, p.tileTurn, p.flare)
		}
	}
	// One card: its word shows when it has landed, a failure later and with
	// the edge; a deal's badge when the card is there.
	land := first(1) + 485*time.Millisecond
	for _, c := range []struct {
		name          string
		kind          string
		failed, badge bool
		word, last    time.Duration
	}{
		{"one GO", menubar.MotionReport, false, false, land + 220*time.Millisecond, land + 400*time.Millisecond},
		{"one failure", menubar.MotionReport, true, false, land + 380*time.Millisecond, land + 600*time.Millisecond},
		{"one deal", menubar.MotionDeal, false, true, first(1) + 450*time.Millisecond, first(1) + 630*time.Millisecond},
		{"one deal, no caller", menubar.MotionDeal, false, false, 0, first(1) + 450*time.Millisecond},
		{"one cancel", menubar.MotionCancel, false, false, 0, ash(0, first(1))},
		{"one start", menubar.MotionStart, false, false, 0, land},
	} {
		p := planIsland(playSpec{kind: c.kind, n: 1, one: true, failed: c.failed, badge: c.badge, tileTurns: true, in: in})
		if p.word != c.word || p.last != c.last || p.tileTurn != 0 || (p.flare != 0) != c.failed {
			t.Errorf("%s: %+v, want word %v last %v", c.name, p, c.word, c.last)
		}
	}
	if d := planIsland(playSpec{kind: menubar.MotionDeal, n: 1, in: in}).last + playHold + islandLeave(false); d < 3300*time.Millisecond || d > 4000*time.Millisecond {
		t.Fatalf("a one-card deal lasts %v", d)
	}
	if p := planIsland(playSpec{kind: menubar.MotionReport, n: 3, tileTurns: true, failed: true, reduce: true}); p.last != reducedFade || islandLeave(true) != reducedFade {
		t.Fatalf("reduced: %+v", p)
	}
}

// The words of a row of cards (R228): a task-named executor's nickname on
// the first line and its title (typed, not parsed from the shown name) on
// the second; another name whole when it fits, else cut with an ellipsis on
// a separator in its last 40 %, the harness's label on the second line; a
// harness without a name its label alone; two or more callers "N callers"
// and their labels; a mixed play or nothing known "Dealt N", dim, without a
// count; "N dealt" (all the cards) at the right. A report says only the
// parts that are not zero, a failure in `fail`; a start's waiting cards in
// text2. The measurers are fake: 7 pt a character for the name, 6 pt for
// the rest.
func TestIslandNameRule(t *testing.T) {
	name := func(s string) float64 { return 7 * float64(utf8.RuneCountInString(s)) }
	sub := func(s string) float64 { return 6 * float64(utf8.RuneCountInString(s)) }
	room := islandWide.w - islandWide.lineX - islandWide.countR - sub("2 dealt") - 10
	named := func(c menubar.MotionCaller) menubar.MotionEvent {
		c.Key = "/s"
		return menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 2, CallerKey: "/s", Callers: []menubar.MotionCaller{c}}
	}
	for _, c := range []struct {
		who    menubar.MotionCaller
		l1, l2 string
	}{
		{menubar.MotionCaller{Harness: "claude", HarnessName: "Claude Code", Name: "cuejack-orchestrator", NameSource: task.NameOwner}, "cuejack-orchestrator", "Claude Code"},
		{menubar.MotionCaller{Harness: "codex", HarnessName: "Codex", Name: "Botein · Fix the release notes", NameSource: task.NameTask, Nick: "Botein", Title: "Fix the release notes"}, "Botein", "Fix the release notes"},
		{menubar.MotionCaller{Harness: "codex", HarnessName: "Codex", Name: "Botein · " + strings.Repeat("x", 60), NameSource: task.NameTask, Nick: "Botein", Title: strings.Repeat("x", 60)}, "Botein", strings.Repeat("x", 33) + "…"},
		{menubar.MotionCaller{Harness: "claude", HarnessName: "Claude Code", Name: "release-notes-reviewer-2026-12-for-the-week", NameSource: task.NameOwner}, "release-notes-reviewer-2026…", "Claude Code"},
		{menubar.MotionCaller{Harness: "claude", HarnessName: "Claude Code"}, "Claude Code", ""},
	} {
		got := islandLines(named(c.who), islandWide, name, sub)
		if got.line() != c.l1 || got.l2 != c.l2 || got.count != "2 dealt" || got.l1[0].tone != toneText {
			t.Errorf("%+v: %+v", c.who, got)
		}
		if name(got.line()) > room || sub(got.l2) > room {
			t.Errorf("%+v: does not fit %.0f pt", c.who, room)
		}
	}
	two := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 4, Callers: []menubar.MotionCaller{{Key: "/a", Harness: "claude", HarnessName: "Claude Code"}, {Key: "/b", Harness: "codex", HarnessName: "Codex"}, {Key: "/c", Harness: "claude", HarnessName: "Claude Code"}}}
	if got := islandLines(two, islandWide, name, sub); got.line() != "3 callers" || got.l2 != "Claude Code · Codex" || got.count != "4 dealt" {
		t.Fatalf("callers: %+v", got)
	}
	mixed := named(menubar.MotionCaller{Harness: "claude", HarnessName: "Claude Code", Name: "x"})
	mixed.CallerKey = ""
	if got := islandLines(mixed, islandWide, name, sub); got.line() != "Dealt 2" || got.l1[0].tone != toneDim || got.count != "" {
		t.Fatalf("mixed: %+v", got)
	}
	for _, c := range []struct {
		count, passed, rejected, broken int
		line, fails                     string
	}{
		{3, 2, 1, 0, "2 GO · 1 NOGO", "1 NOGO"},
		{2, 0, 0, 1, "1 reported · 1 failed", "1 failed"},
		{4, 4, 0, 0, "4 GO", ""},
		{2, 0, 2, 0, "2 NOGO", "2 NOGO"},
		{7, 1, 2, 1, "1 GO · 2 NOGO · 3 reported · 1 failed", "2 NOGO1 failed"},
	} {
		got := islandLines(menubar.MotionEvent{Kind: menubar.MotionReport, Count: c.count, Passed: c.passed, Rejected: c.rejected, Broken: c.broken}, islandWide, name, sub)
		fails := ""
		for _, r := range got.l1 {
			if r.tone == toneFail {
				fails += r.s
			}
		}
		if got.line() != c.line || fails != c.fails || got.count != "" || got.l2 != "" {
			t.Errorf("report %+v: %+v", c, got)
		}
	}
	start := menubar.MotionEvent{Kind: menubar.MotionStart, Count: 2, Held: []menubar.MotionCard{{Queued: true}, {}}}
	if got := islandLines(start, islandWide, name, sub); got.line() != "2 started · 1 waiting" || got.l1[1].tone != toneDim {
		t.Fatalf("start: %+v", got)
	}
	if got := islandLines(menubar.MotionEvent{Kind: menubar.MotionCancel, Count: 2}, islandWide, name, sub); got.line() != "2 canceled" {
		t.Fatalf("cancel: %+v", got)
	}
}

// The words of a play of one card: the executor's name and what happened,
// its task's title below. The name is cut, the word never; the title is cut
// too. A report's word comes late. A deal names its known caller, whose
// name is cut before the word.
func TestIslandOneCardWords(t *testing.T) {
	name := func(s string) float64 { return 7 * float64(utf8.RuneCountInString(s)) }
	sub := func(s string) float64 { return 6 * float64(utf8.RuneCountInString(s)) }
	room := islandOne.w - islandOne.lineX - islandOne.lineR
	caller := []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "cuejack-orchestrator"}}
	card := func(c menubar.MotionCard) menubar.MotionCard {
		c.Harness, c.Name, c.Title = "codex", "Botein", "Fix the release notes"
		return c
	}
	long := card(menubar.MotionCard{Verdict: ownerview.VerdictNogo})
	long.Name, long.Title = "release-notes-reviewer-2026-12-for-the-island", strings.Repeat("修", 60)
	for _, c := range []struct {
		kind     string
		card     menubar.MotionCard
		callers  []menubar.MotionCaller
		line, l2 string
		tone     string
		late     bool
	}{
		{menubar.MotionReport, card(menubar.MotionCard{Verdict: ownerview.VerdictGo}), caller, "Botein · GO", "Fix the release notes", toneLive, true},
		{menubar.MotionReport, card(menubar.MotionCard{Verdict: ownerview.VerdictNogo}), caller, "Botein · NOGO", "Fix the release notes", toneFail, true},
		{menubar.MotionReport, card(menubar.MotionCard{Verdict: ownerview.VerdictNogo, Broken: true}), caller, "Botein · NOGO", "Fix the release notes", toneFail, true},
		{menubar.MotionReport, card(menubar.MotionCard{}), caller, "Botein · reported", "Fix the release notes", toneDim, true},
		{menubar.MotionReport, card(menubar.MotionCard{Broken: true}), caller, "Botein · failed", "Fix the release notes", toneFail, true},
		{menubar.MotionCancel, card(menubar.MotionCard{}), caller, "Botein · canceled", "Fix the release notes", toneDim, false},
		{menubar.MotionStart, card(menubar.MotionCard{}), caller, "Botein · started", "Fix the release notes", toneDim, false},
		{menubar.MotionDeal, card(menubar.MotionCard{}), caller, "cuejack-orchestrator · dealt", "Fix the release notes", toneDim, false},
		{menubar.MotionDeal, card(menubar.MotionCard{}), []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "release-notes-orchestrator-for-the-island-2026"}}, "release-notes-orchestrator… · dealt", "Fix the release notes", toneDim, false},
		{menubar.MotionDeal, card(menubar.MotionCard{}), nil, "Botein · dealt", "Fix the release notes", toneDim, false},
		{menubar.MotionReport, menubar.MotionCard{Verdict: ownerview.VerdictGo}, nil, "GO", "", toneLive, true},
		{menubar.MotionReport, long, caller, "release-notes-reviewer-2026… · NOGO", strings.Repeat("修", 42) + "…", toneFail, true},
	} {
		got := islandLines(menubar.MotionEvent{Kind: c.kind, Count: 1, Cards: []menubar.MotionCard{c.card}, Callers: c.callers}, islandOne, name, sub)
		last := got.l1[len(got.l1)-1]
		if got.line() != c.line || got.l2 != c.l2 || last.tone != c.tone || last.late != c.late || got.count != "" {
			t.Errorf("%s %+v: %+v", c.kind, c.card, got)
		}
		if name(got.line()) > room || sub(got.l2) > room {
			t.Errorf("%s: does not fit %.0f pt", got.line(), room)
		}
	}
}

// One card alone plays on a notch 340 × 90 and as a pill 320 × 68;
// a caller's hand does not change that, a second card does. The content
// shows only while the shape holds it whole, corners too, from its first
// moment through the opening's end; the close starts when it is gone.
func TestIslandHoldsItsContent(t *testing.T) {
	c := menubar.MotionCard{Task: "a"}
	if !oneCard(menubar.MotionEvent{Count: 1, Cards: []menubar.MotionCard{c}, Held: []menubar.MotionCard{c, c}}) || oneCard(menubar.MotionEvent{Count: 2, Cards: []menubar.MotionCard{c, c}}) {
		t.Fatal("what one card is")
	}
	for _, d := range []struct {
		name                string
		notch, notchH, band float64
		one                 bool
		w, h                float64
	}{
		{"notch, one", 185, 37, 37, true, 340, 90},
		{"notch, row", 185, 37, 37, false, 340, 112},
		{"pill, one", 0, 0, 30, true, 320, 68},
		{"pill, row", 0, 0, 30, false, 320, 92},
	} {
		closed, open, l := islandShapes(200, d.notch, d.notchH, d.band, d.one)
		if open.bodyW != d.w || open.h != d.h {
			t.Errorf("%s: %v × %v", d.name, open.bodyW, open.h)
		}
		x := holdsAt(closed, open, l)
		if closed.holds(l, 200) || !open.holds(l, 200) || x <= 0 || x >= 1 {
			t.Fatalf("%s: holds at %.2f", d.name, x)
		}
		in, settle := islandOpen.times(x)
		if in > 260*time.Millisecond {
			t.Errorf("%s: the content waits %v", d.name, in)
		}
		// The spring, stepped as Core Animation runs it.
		follow := func(s springSpec, from, until time.Duration, a, b islandGeo) {
			k, c := s.constants()
			p, v := 0., 0.
			for i := time.Duration(0); i < until; i += time.Millisecond {
				if i >= from && !a.between(b, p).holds(l, 200) {
					t.Errorf("%s: at %v the shape (%.2f) cuts the content", d.name, i, p)
					return
				}
				for range 4 {
					v += (-k*(p-1) - c*v) * .00025
					p += v * .00025
				}
			}
		}
		follow(islandOpen, in+time.Millisecond, settle, closed, open)
	}
}

// A merge decides by the whole caller set: one caller's deals keep its key
// (its name and hand show); another caller's makes the play mixed (no
// key, no hand, both callers), also when a later deal of the first caller
// merges into it.
func TestMotionQueueMergesTheCallers(t *testing.T) {
	ev := func(task, key, name string) menubar.MotionEvent {
		return menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 1, Tasks: []string{task}, Cards: []menubar.MotionCard{{Task: task}}, Caller: "claude", CallerKey: key,
			Callers: []menubar.MotionCaller{{Key: key, Harness: "claude", HarnessName: "Claude Code", Name: name}}, Held: []menubar.MotionCard{{Task: "held" + key}}}
	}
	var q motionQueue
	now := time.Now()
	q.add(now, ev("a", "/orch", "Same"))
	q.add(now, ev("b", "/orch", "Same"))
	if p := q.pending[0]; p.CallerKey != "/orch" || len(p.Callers) != 1 || len(p.Held) != 1 {
		t.Fatalf("one caller: %+v", p)
	}
	q.add(now, ev("c", "/bot", "Same"))
	q.add(now, ev("d", "/orch", "Same"))
	p := q.pending[0]
	if p.CallerKey != "" || len(p.Held) != 0 || len(p.Callers) != 2 || p.Callers[1].Key != "/bot" {
		t.Fatalf("two callers: %+v", p)
	}
	if got := islandLines(p, islandWide, func(string) float64 { return 30 }, func(string) float64 { return 30 }); got.line() != "2 callers" {
		t.Fatalf("two callers' line: %+v", got)
	}
}

// The island's row fits its body: six swarm cards and "+494" would not
// fit 100 pt, so it shows fewer cards, the first ones, and "+N" counts the
// rest.
func TestIslandRowFits(t *testing.T) {
	e := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 500}
	for i := range 6 {
		e.Cards = append(e.Cards, menubar.MotionCard{Task: string(rune('a' + i)), Swarm: string(rune('a' + i))})
	}
	// A fake row width: 21 pt a card and 6 pt a "+N" character.
	width := func(r miniRow, e menubar.MotionEvent) float64 {
		cards, hidden, _ := r.cards(e)
		return 21*float64(len(cards)) + 6*float64(len(more(hidden)))
	}
	r := islandRow.fit(e, 100, width)
	cards, hidden, _ := r.cards(e)
	if width(r, e) > 100 || len(cards) != 3 || cards[0].Task != "a" || hidden != 497 {
		t.Fatalf("fit: %d cards, first %q, +%d, %.0f pt", len(cards), cards[0].Task, hidden, width(r, e))
	}
	if r := islandRow.fit(e, islandWide.w-2*islandWide.rowX, width); r.most != menubar.MotionCards {
		t.Fatalf("room for six: %d", r.most)
	}
}

// The one table of sides: a deal, a cancel and a start end on the agent's
// face; only a report starts on the back and turns to the face with its
// verdict (the plain face without one); a start lifts a waiting card; the caller's hand stands on its
// face, a queued card of it waiting. The image keys: harness × side ×
// verdict × finalizer × size × scale, one back for every harness, the
// verdict only on a report's face.
func TestIslandCardSides(t *testing.T) {
	card := func(c menubar.MotionCard, held bool) rowCard { return rowCard{c, held} }
	claude, codex := menubar.MotionCard{Harness: "claude"}, menubar.MotionCard{Harness: "codex", Verdict: ownerview.VerdictNogo, Finalizer: true}
	passed := menubar.MotionCard{Harness: "claude", Verdict: ownerview.VerdictGo}
	for _, c := range []struct {
		kind     string
		c        rowCard
		from, to cardImage
	}{
		{menubar.MotionDeal, card(claude, false), cardImage{side: sideFace, art: "claude"}, cardImage{side: sideFace, art: "claude"}},
		{menubar.MotionCancel, card(claude, false), cardImage{side: sideFace, art: "claude"}, cardImage{side: sideFace, art: "claude"}},
		{menubar.MotionStart, card(claude, false), cardImage{side: sideWaiting, art: "claude"}, cardImage{side: sideFace, art: "claude"}},
		{menubar.MotionReport, card(passed, false), cardImage{side: sideBack}, cardImage{side: sideFace, art: "claude", verdict: verdictGo}},
		// A report without a verdict: the plain face, no band.
		{menubar.MotionReport, card(claude, false), cardImage{side: sideBack}, cardImage{side: sideFace, art: "claude"}},
		{menubar.MotionReport, card(codex, false), cardImage{side: sideBack, finalizer: true}, cardImage{side: sideFace, art: "codex", verdict: verdictNogo, finalizer: true}},
		{menubar.MotionDeal, card(codex, true), cardImage{side: sideFace, art: "codex", finalizer: true}, cardImage{side: sideFace, art: "codex", finalizer: true}},
		{menubar.MotionStart, card(menubar.MotionCard{Harness: "codex", Queued: true, Finalizer: true}, true), cardImage{side: sideWaiting, art: "codex"}, cardImage{side: sideWaiting, art: "codex"}},
		{menubar.MotionDeal, card(menubar.MotionCard{Harness: "codex", Queued: true}, false), cardImage{side: sideWaiting, art: "codex"}, cardImage{side: sideWaiting, art: "codex"}},
	} {
		from, to := sidesOf(c.kind, c.c, 18, 24, 2)
		c.from.w, c.from.h, c.from.scale = 18, 24, 2
		c.to.w, c.to.h, c.to.scale = 18, 24, 2
		if from != c.from || to != c.to {
			t.Errorf("%s %+v: %+v → %+v", c.kind, c.c, from, to)
		}
	}
	// A failed task's report turns to the failed side, one for every
	// harness; a NOGO keeps its face, also when its task failed.
	if _, to := sidesOf(menubar.MotionReport, card(menubar.MotionCard{Harness: "codex", Broken: true}, false), 18, 24, 2); to != (cardImage{side: sideFailed, w: 18, h: 24, scale: 2}) {
		t.Errorf("failed: %+v", to)
	}
	if _, to := sidesOf(menubar.MotionReport, card(menubar.MotionCard{Harness: "codex", Broken: true, Verdict: ownerview.VerdictNogo}, false), 18, 24, 2); to.side != sideFace || to.verdict != verdictNogo {
		t.Errorf("a failed NOGO: %+v", to)
	}
	keys := map[string]cardImage{}
	for _, side := range []string{sideFace, sideBack, sideWaiting, sideFailed} {
		for _, h := range []string{"claude", "codex"} {
			for _, v := range []string{verdictNone, verdictGo, verdictNogo} {
				for _, fin := range []bool{false, true} {
					for _, scale := range []float64{1, 2} {
						k := cardImage{side: side, art: h, verdict: v, finalizer: fin, w: 18, h: 24, scale: scale}
						if old, dup := keys[k.key()]; dup {
							t.Fatalf("one key for %+v and %+v", old, k)
						}
						keys[k.key()] = k
					}
				}
			}
		}
	}
	if _, a := sidesOf(menubar.MotionReport, card(passed, false), 18, 24, 2); a.key() == (cardImage{side: sideFace, art: "claude", w: 18, h: 24, scale: 2}).key() {
		t.Fatal("the verdict is not in the key")
	}
	if b1, _ := sidesOf(menubar.MotionReport, card(claude, false), 18, 24, 2); b1.key() != func() string {
		b, _ := sidesOf(menubar.MotionReport, card(menubar.MotionCard{Harness: "codex"}, false), 18, 24, 2)
		return b.key()
	}() {
		t.Fatal("two backs for two harnesses")
	}
}

// The row's places: a deal without a swarm fans gently about the cards'
// feet (3° a card, at most 9°, the outer ones lower); a swarm keeps its
// hand's fan; in a start the waiting cards leave the hand, the waiting
// row stands at the right end and the cards that stay close up to its
// end.
func TestIslandRowPlaces(t *testing.T) {
	var five []rowCard
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		five = append(five, rowCard{MotionCard: menubar.MotionCard{Task: id}})
	}
	at, in, _, _ := islandRow.islandPlaces(menubar.MotionDeal, five, 0, false)
	if at[2].rot != 0 || at[0].rot != -6*math.Pi/180 || at[4].rot != 6*math.Pi/180 || at[0].y != 2 || at[0].pivot != 1 || !in[0] {
		t.Fatalf("gentle fan: %+v", at)
	}
	eight := append(append([]rowCard(nil), five...), five[:3]...)
	if at, _, _, _ := islandRow.islandPlaces(menubar.MotionDeal, eight, 0, false); at[0].rot != -islandFanMax || at[7].rot != islandFanMax {
		t.Fatalf("clamp: %+v", at)
	}
	if at, _, _, _ := islandRow.islandPlaces(menubar.MotionReport, five, 0, false); at[0].rot != 0 {
		t.Fatalf("a report fans: %+v", at[0])
	}
	swarm := []rowCard{{MotionCard: menubar.MotionCard{Task: "a", Swarm: "s"}}, {MotionCard: menubar.MotionCard{Task: "b", Swarm: "s"}}, {MotionCard: menubar.MotionCard{Task: "c", Swarm: "s"}}}
	if at, _, _, _ := islandRow.islandPlaces(menubar.MotionDeal, swarm, 0, false); at[0].pivot != 0 || at[0].rot != -fanStep {
		t.Fatalf("swarm fan: %+v", at)
	}
	start := []rowCard{{MotionCard: menubar.MotionCard{Task: "s"}}, {MotionCard: menubar.MotionCard{Task: "q", Queued: true}, held: true}, {MotionCard: menubar.MotionCard{Task: "h"}, held: true}}
	at, in, _, _ = islandRow.islandPlaces(menubar.MotionStart, start, 0, false)
	if !in[0] || in[1] || !in[2] || at[2].x <= at[0].x {
		t.Fatalf("start: %+v %v", at, in)
	}
	spots := islandRow.waitingSpots(2, 308)
	step := 18*islandWaitScale + islandWaitGap
	if math.Abs(spots[1].X-spots[0].X-step) > 1e-9 || math.Abs(spots[1].X+18*islandWaitScale/2-308) > 1e-9 {
		t.Fatalf("waiting row: %+v", spots)
	}
}

// Embers come from a fixed source per card: the same card gives the same
// sparks, another card others; each flies 1 to 1.35 s, 104 ms apart.
func TestIslandEmbersRepeat(t *testing.T) {
	a, b := embersOf(0), embersOf(1)
	if a != embersOf(0) || a == b {
		t.Fatal("not a fixed source per card")
	}
	for i, e := range a {
		if e.fly < time.Second || e.fly > 1350*time.Millisecond || e.delay != time.Duration(i)*104*time.Millisecond+60*time.Millisecond || e.rest < 0 || e.rest > 4 {
			t.Fatalf("spark %d: %+v", i, e)
		}
	}
}

// A deal of several callers shows the first caller's logo on the tile and
// the newest other caller's as its badge (the newest wins); one caller,
// none, and the other kinds have no badge.
func TestIslandTileBadge(t *testing.T) {
	callers := func(h ...string) []menubar.MotionCaller {
		var out []menubar.MotionCaller
		for i, x := range h {
			out = append(out, menubar.MotionCaller{Key: string(rune('a' + i)), Harness: x})
		}
		return out
	}
	for _, c := range []struct {
		kind    string
		callers []string
		logo    string
		badge   string
	}{
		{menubar.MotionDeal, []string{"claude", "codex"}, "claude", "codex"},
		{menubar.MotionDeal, []string{"claude", "codex", "gemini"}, "claude", "gemini"},
		{menubar.MotionDeal, []string{"claude"}, "claude", ""},
		{menubar.MotionDeal, nil, "", ""},
		{menubar.MotionStart, []string{"claude", "codex"}, "", ""},
	} {
		e := menubar.MotionEvent{Kind: c.kind, Callers: callers(c.callers...)}
		if logo := tileOf(e).harness; logo != c.logo || badgeOf(e) != c.badge {
			t.Errorf("%s %v: logo %q badge %q", c.kind, c.callers, logo, badgeOf(e))
		}
	}
}

// The tile turns to the batch's verdict only on explicit evidence: a NOGO
// anywhere in the batch (shown or not) is the crossed ring; GO for every
// card the check; a batch with a card without a verdict and no NOGO keeps
// the mark. A merged report adds both counts.
func TestIslandTileVerdict(t *testing.T) {
	for _, c := range []struct {
		name                  string
		count, passed, failed int
		to                    string
	}{
		{"all GO", 3, 3, 0, tileGo},
		{"one NOGO", 3, 2, 1, tileNogo},
		{"a NOGO past the shown cards", 7, 6, 1, tileNogo},
		{"all NOGO", 2, 0, 2, tileNogo},
		{"no verdicts", 2, 0, 0, tileMark},
		{"GO and none", 2, 1, 0, tileMark},
	} {
		e := menubar.MotionEvent{Kind: menubar.MotionReport, Count: c.count, Passed: c.passed, Rejected: c.failed}
		if tile := tileOf(e); tile.from != tileMark || tile.to != c.to || tile.turns() != (c.to != tileMark) {
			t.Errorf("%s: %+v", c.name, tile)
		}
	}
	var q motionQueue
	now := time.Now()
	q.add(now, menubar.MotionEvent{Kind: menubar.MotionReport, Count: 1, Passed: 1, Tasks: []string{"a"}, Cards: []menubar.MotionCard{{Task: "a", Verdict: ownerview.VerdictGo}}})
	q.add(now, menubar.MotionEvent{Kind: menubar.MotionReport, Count: 1, Tasks: []string{"b"}, Cards: []menubar.MotionCard{{Task: "b"}}})
	if p := q.pending[0]; p.Count != 2 || p.Passed != 1 || p.Failed() {
		t.Fatalf("merged: %+v", p)
	}
	if to := tileOf(q.pending[0]).to; to != tileMark {
		t.Fatalf("a merge with a card without a verdict shows %s", to)
	}
}

// A big card face's corner indexes: two small stars, each centred on the
// frame's corner (the line breaks around it), whole inside the card, at
// the same places on every face and symmetric about the centre, so the
// centred logo keeps the same clear space from each. A verdict's band
// over the foot hides the lower star wholly: no part of it peeks out.
func TestIslandCardCorners(t *testing.T) {
	const w, h = 18.0, 24.0
	inset, idx := cardCorners(w, h)
	for i, c := range idx {
		if (c.x != inset && c.x != w-inset) || (c.y != inset && c.y != h-inset) {
			t.Errorf("index %d: not on the frame's corner: %+v, inset %v", i, c, inset)
		}
		if c.x-indexStar < .4 || c.x+indexStar > w-.4 || c.y-indexStar < .4 || c.y+indexStar > h-.4 {
			t.Errorf("index %d: not whole in the card: %+v", i, c)
		}
	}
	if idx[0].x+idx[1].x != w || idx[0].y+idx[1].y != h {
		t.Errorf("not symmetric about the centre: %+v", idx)
	}
	if h-cardBand > idx[1].y-indexStar {
		t.Errorf("the band (top %.2f) does not cover the lower star (top %.2f)", h-cardBand, idx[1].y-indexStar)
	}
}

// The wave of two or more reports: turns 90 ms apart in row order, 260
// ms held before each failure; a card alone waits for nothing.
func TestIslandWave(t *testing.T) {
	const ms = time.Millisecond
	for _, c := range []struct {
		fails []bool
		want  []time.Duration
	}{
		{[]bool{true}, []time.Duration{0}},
		{[]bool{false, false, false}, []time.Duration{0, 90 * ms, 180 * ms}},
		{[]bool{false, true, false}, []time.Duration{0, 350 * ms, 440 * ms}},
		{[]bool{true, false, true}, []time.Duration{260 * ms, 350 * ms, 700 * ms}},
	} {
		if got := waveOf(c.fails); !slices.Equal(got, c.want) {
			t.Errorf("%v: %v, want %v", c.fails, got, c.want)
		}
	}
	p := planIsland(playSpec{kind: menubar.MotionReport, n: 3, fails: []bool{false, true, false}, tileTurns: true, failed: true})
	if p.starts[2] != p.starts[0] || p.light != 0 || p.tileTurn != p.landed(1, p.waits[1], true) {
		t.Fatalf("a failure: %+v", p)
	}
	p = planIsland(playSpec{kind: menubar.MotionReport, n: 4, fails: make([]bool, 4), tileTurns: true, passed: true})
	if p.light != p.landed(3, p.waits[3], false) || p.tileTurn != p.light+waveLight || p.last != p.tileTurn+turnLength+glintTime {
		t.Fatalf("all GO: %+v", p)
	}
	// A light that runs along a longer row ends after the star's glint.
	p = planIsland(playSpec{kind: menubar.MotionReport, n: 4, fails: make([]bool, 4), tileTurns: true, passed: true, reach: 180})
	if p.last != p.light+180*lightPt+lightTime {
		t.Fatalf("a long row: %+v", p)
	}
}

// Until its wave ends a row of reports says only how many there are; the
// reports it joins keep their verdicts.
func TestIslandWordsWaitForTheWave(t *testing.T) {
	w := func(string) float64 { return 30 }
	line := func(e menubar.MotionEvent) string { return islandLines(e, islandWide, w, w).line() }
	six := menubar.MotionEvent{Kind: menubar.MotionReport, Count: 6, Passed: 3, Rejected: 2, Broken: 1}
	if got := line(untold(six, nil)); got != "6 reported" || line(six) != "3 GO · 2 NOGO · 1 failed" {
		t.Fatalf("a row: %q, then %q", got, line(six))
	}
	before := menubar.MotionEvent{Kind: menubar.MotionReport, Count: 4, Passed: 3, Rejected: 1}
	if got := line(untold(six, &before)); got != "3 GO · 1 NOGO · 2 reported" {
		t.Fatalf("a join: %q", got)
	}
	// What was known stands still: "3 GO" and its dot, not the count of the
	// NOGOs.
	runs := func(e menubar.MotionEvent) []textRun { return islandLines(e, islandWide, w, w).l1 }
	if n := sameRuns(runs(untold(six, &before)), runs(six)); n != 2 {
		t.Fatalf("%d runs stand still", n)
	}
}

// A name or a title with a line break (the store takes the Unicode ones)
// stays on its one line: a space stands for the break, whole or cut.
func TestIslandTextStaysOnOneLine(t *testing.T) {
	wide := func(s string) float64 { return float64(len([]rune(s))) * 7 }
	for _, br := range []string{"\u2028", "\u2029", "\u0085", "\n", "\r\n", "\v", "\f"} {
		card := menubar.MotionCard{Harness: "codex", Name: "A" + br + "B", Title: "C" + br + "D"}
		got := islandLines(menubar.MotionEvent{Kind: menubar.MotionReport, Count: 1, Cards: []menubar.MotionCard{card}}, islandOne, wide, wide)
		if got.line() != "A B · reported" || got.l2 != "C D" {
			t.Errorf("one card, %q: %q, %q", br, got.line(), got.l2)
		}
		deal := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 2, CallerKey: "/o", Callers: []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "A" + br + "B"}}}
		if got := islandLines(deal, islandWide, wide, wide); got.line() != "A B" {
			t.Errorf("a caller, %q: %q", br, got.line())
		}
	}
}
