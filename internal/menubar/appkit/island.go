package appkit

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/task"
)

// pathStep is one step of a path in points, y down: M and L take x, y; C
// takes two control points and the end; Z closes.
type pathStep struct {
	op byte
	p  []float64
}

// Where a play goes.
const (
	routeNone   = ""
	routeMark   = "mark"   // the mark's one-shot only (Strip under Reduce Motion)
	routeStrip  = "strip"  // the item widened to a strip
	routeIsland = "island" // the island at the notch or top centre
)

// route is where a play goes now; every kind goes the same way, but that an
// approval has no strip (its bond needs the island's cards) and no mark, and a
// need plays in Island mode only, before the ear that stays. No play
// while the gate holds plays (Off, the popover open). Island plays in the
// island, the item drawn or parked (not drawn: hidden or folded by the
// system, or occluded); Strip widens a drawn
// item (the mark alone under Reduce Motion) and plays in the island when
// the item is parked.
func (g motionGate) route(kind string) string {
	switch {
	case g.holds() != "":
		return routeNone
	case kind == menubar.MotionNeed && g.mode != task.MenuBarMotionIsland:
		return routeNone
	case g.mode == task.MenuBarMotionIsland || !g.visible:
		return routeIsland
	case kind == menubar.MotionApproval:
		return routeNone
	case g.mode == task.MenuBarMotionStrip && g.reduce:
		return routeMark
	case g.mode == task.MenuBarMotionStrip:
		return routeStrip
	}
	return routeNone
}

// islandScreen is a display's geometry for the island: its frame, the
// menu bar's height and the notch's place in screen coordinates (zero
// width without a notch).
type islandScreen struct {
	display       uint32 // its identity (NSScreenNumber)
	frame         rect
	band          float64
	notchX, notch float64 // the notch's left edge and width
	notchH        float64
	scale         float64 // pixels a point, 0 when not known
}

// middle is where the island is centred on s: the notch, or the screen.
func (s islandScreen) middle() float64 {
	if s.notch > 0 {
		return s.notchX + s.notch/2
	}
	return s.frame.Origin.X + s.frame.Size.W/2
}

// onScreen is r, in the island's window from its top left, on the screen.
func (s islandScreen) onScreen(r rect) rect {
	r.Origin.X += s.middle() - islandWindowW/2
	r.Origin.Y = s.frame.Origin.Y + s.frame.Size.H - r.Origin.Y - r.Size.H
	return r
}

// topMiddle is the menu bar's middle on s, or the screen's upper edge without
// one: the popover hangs under it when nothing else of ours shows.
func (s islandScreen) topMiddle() rect {
	return s.onScreen(rect{Origin: point{X: islandWindowW/2 - 1}, Size: size{W: 2, H: max(s.band, 1)}})
}

// pixels is s's pixels a point: 2 when not known.
func (s islandScreen) pixels() float64 {
	if s.scale <= 0 {
		return 2
	}
	return s.scale
}

// islandDest is where a play goes, resolved once, fresh, when the play
// would start: the destination display (the main screen, where the
// keyboard focus and the active menu bar are) by its identity, its
// geometry, and whether it shows a full-screen app. known is false when
// no display could be read. The gate's start, the island's placement and
// the play's continuation all use this one value.
type islandDest struct {
	display uint32 // CGDirectDisplayID (NSScreenNumber)
	screen  islandScreen
	full    bool
	known   bool
	// sentinel is the evidence full comes from, for the play log
	// (native.sentinel).
	sentinel string
}

// The levels of the island's window and of the sentinels.
const (
	// islandTopLevel is kCGMaximumWindowLevel: other notch apps' windows are
	// at CGShieldingWindowLevel() (2147483628) and some above it, and nothing
	// below this one is surely over them all.
	islandTopLevel = math.MaxInt32 - 16
	// islandStatusLevel is NSStatusWindowLevel, over the menu bar's window
	// (24): the popover's level, and the sentinels', which work by being
	// covered.
	islandStatusLevel = 25
)

// islandLevel is the island's window level: the top, but beside the open
// popover its level, where the popover is in front of it.
func islandLevel(popover bool) int64 {
	if popover {
		return islandStatusLevel
	}
	return islandTopLevel
}

// open reports whether a play may run on d: a known display that does
// not show a full-screen app (absent evidence is no play).
func (d islandDest) open() bool { return d.known && !d.full }

// leaves reports whether a play running on d must end now that the
// destination resolves to cur: cur shows a full-screen app, is unknown,
// or is another display.
func (d islandDest) leaves(cur islandDest) bool {
	return !cur.open() || cur.display != d.display
}

// underNotch reports whether the mark (its rect on screen) meets a notch:
// the item sits in the menu bar strip but the hardware hides its mark.
// Unprobed: it follows NSScreen's documented auxiliary areas, not an
// observation.
func underNotch(mark rect, notches []rect) bool {
	for _, n := range notches {
		if n.Size.W <= 0 || n.Size.H <= 0 {
			continue
		}
		if mark.Origin.X < n.Origin.X+n.Size.W && mark.Origin.X+mark.Size.W > n.Origin.X &&
			mark.Origin.Y < n.Origin.Y+n.Size.H && mark.Origin.Y+mark.Size.H > n.Origin.Y {
			return true
		}
	}
	return false
}

// The mark in the item: markSide square, its left edge markInset from the
// item's right end (markPlace), centered vertically.
const (
	markSide  = 18.0
	markInset = 21.0
)

// itemInBar reports whether the status item has a place where a menu bar
// draws it: its window in a menu bar strip, its mark (its rect on screen)
// clear of every notch (the window's padding or a widened strip may meet
// a notch).
func itemInBar(item, mark rect, screens, notches []rect) bool {
	return onMenuBar(item, screens) && !underNotch(mark, notches)
}

// onMenuBar reports whether a status item window's frame lies in some
// screen's top menu bar strip: its top at the screen's top, inside the
// screen's x range. The system parks a hidden or folded item elsewhere
// (observed at (0,-30), below every screen).
func onMenuBar(item rect, screens []rect) bool {
	const slack = 0.5 // fractional points on scaled displays
	for _, s := range screens {
		if math.Abs(item.Origin.Y+item.Size.H-(s.Origin.Y+s.Size.H)) < slack &&
			item.Origin.X >= s.Origin.X-slack && item.Origin.X+item.Size.W <= s.Origin.X+s.Size.W+slack {
			return true
		}
	}
	return false
}

// The island's shape, in points, y down from the screen's top. On a notch
// display its top is flush with the screen's top (square top corners, as
// the notch's), bodyW wide and h tall: closed the notch itself, open the
// wide card. Without a notch it is a floating pill under the menu bar.
type islandGeo struct {
	cx, top  float64
	bodyW, h float64
	radius   float64
	float    bool
}

// islandWindowW is the width of the island's window: room for the wide card, a
// spring's overshoot and the ear.
const islandWindowW = 400.0

// The island's sizes: the pill's gap under the menu bar; the closed pill.
const (
	islandPillGap = 6.0
	islandPillW0  = 70.0
	islandPillH0  = 18.0
	islandRadius0 = 9.0
	// cornerReach is how far a continuous corner reaches along each side, in
	// radii; cornerPull how far its control points stay from the corner.
	cornerReach = 1.28
	cornerPull  = .16
	// roundPull is the pull of a quarter circle: a side with no room for the
	// reach ends in one, so a capsule's ends are round.
	roundPull = 1 - .5523
)

// corner is a continuous ("squircle") corner from (x0, y0) to (x1, y1)
// about the corner point (cx, cy), as one cubic.
func corner(x0, y0, x1, y1, cx, cy float64) pathStep {
	return cornerOf(cornerPull, x0, y0, x1, y1, cx, cy)
}

func cornerOf(pull, x0, y0, x1, y1, cx, cy float64) pathStep {
	k := 1 - pull
	return pathStep{'C', []float64{x0 + (cx-x0)*k, y0 + (cy-y0)*k, x1 + (cx-x1)*k, y1 + (cy-y1)*k, x1, y1}}
}

// islandPath is the island's outline. Every size of one form gives the
// same steps, so a path animation morphs one into another.
func islandPath(g islandGeo) []pathStep {
	bot := g.top + math.Max(g.h, 0)
	l, r := g.cx-g.bodyW/2, g.cx+g.bodyW/2
	if g.float {
		e := math.Max(0, math.Min(cornerReach*g.radius, math.Min(g.bodyW/2, g.h/2)))
		// 0 where the corner has its whole reach, 1 where it is a half circle's.
		short := math.Max(0, math.Min(1, (cornerReach-e/math.Max(g.radius, .001))/(cornerReach-1)))
		pull := cornerPull + (roundPull-cornerPull)*short
		return []pathStep{
			{'M', []float64{l + e, g.top}},
			{'L', []float64{r - e, g.top}},
			cornerOf(pull, r-e, g.top, r, g.top+e, r, g.top),
			{'L', []float64{r, bot - e}},
			cornerOf(pull, r, bot-e, r-e, bot, r, bot),
			{'L', []float64{l + e, bot}},
			cornerOf(pull, l+e, bot, l, bot-e, l, bot),
			{'L', []float64{l, g.top + e}},
			cornerOf(pull, l, g.top+e, l+e, g.top, l, g.top),
			{'Z', nil},
		}
	}
	e := math.Max(0, math.Min(cornerReach*g.radius, math.Min(g.bodyW/2, g.h/2)))
	return []pathStep{
		{'M', []float64{l, g.top}},
		{'L', []float64{r, g.top}},
		{'L', []float64{r, bot - e}},
		corner(r, bot-e, r-e, bot, r, bot),
		{'L', []float64{l + e, bot}},
		corner(l+e, bot, l, bot-e, l, bot),
		{'Z', nil},
	}
}

// lowerEdge is the flare's line along g's sides and foot, 0.75 pt
// inside, from from (y) down and around: the island's open outline below
// the menu bar band.
func lowerEdge(g islandGeo, from float64) []pathStep {
	l, r, b := g.cx-g.bodyW/2+.75, g.cx+g.bodyW/2-.75, g.top+g.h-.75
	e := math.Max(0, math.Min(cornerReach*g.radius, math.Min(g.bodyW/2, (b-from)/1.2)))
	return []pathStep{
		{'M', []float64{l, from}},
		{'L', []float64{l, b - e}},
		corner(l, b-e, l+e, b, l, b),
		{'L', []float64{r - e, b}},
		corner(r-e, b, r, b-e, r, b),
		{'L', []float64{r, from}},
	}
}

// islandLayout is the open island's content, in points from the open
// shape's top left (the wide card): the caller's logo tile, the
// name and the second line beside it, the count at the right, the row of
// cards left-aligned below.
type islandLayout struct {
	w, h, radius          float64
	tileX, tileY, tile    float64
	lineX, line1Y, line2Y float64
	countR, countY        float64
	rowX, rowY            float64
	// lineR is the text's room at the right in a play of one card; card is
	// that card's place, in place of the tile and the row (empty: a row).
	lineR float64
	card  rect
	// sink is how far down a card goes that is rejected: its foot passes the
	// island's lower edge.
	sink float64
}

// box is the content's left edge and foot, from the shape's top left.
func (l islandLayout) box() (left, foot float64) {
	if l.card.Size.W > 0 {
		return l.card.Origin.X, l.card.Origin.Y + l.card.Size.H
	}
	return math.Min(l.tileX, l.rowX), l.rowY + islandRow.card.H
}

var (
	// islandWide is the wide card on a notch display: 340 × 112, flush with the
	// screen's top.
	islandWide = islandLayout{w: 340, h: 112, radius: 20, tileX: 16, tileY: 24, tile: 38, lineX: 64, line1Y: 37, line2Y: 53, countR: 16, countY: 38, rowX: 16, rowY: 76, sink: 14}
	// islandPill is the wide card without a notch: a 320 × 92 pill.
	islandPill = islandLayout{w: 320, h: 92, radius: 22, tileX: 14, tileY: 12, tile: 34, lineX: 58, line1Y: 13, line2Y: 29, countR: 14, countY: 14, rowX: 14, rowY: 58, sink: 12}
	// islandOne and islandOnePill are a play of one card: the card,
	// twice the row's size (the pill a little less), stands in the tile's
	// place beside its two lines.
	islandOne     = islandLayout{w: 340, h: 90, radius: 20, lineX: 64, line1Y: 38, line2Y: 57, lineR: 16, card: rect{Origin: point{X: 16, Y: 28}, Size: size{W: 36, H: 48}}, sink: 22}
	islandOnePill = islandLayout{w: 320, h: 68, radius: 22, lineX: 57, line1Y: 15, line2Y: 33, lineR: 14, card: rect{Origin: point{X: 14, Y: 11}, Size: size{W: 33, H: 44}}, sink: 16}
)

// oneCard reports whether e has exactly one card: it plays as islandOne.
// The caller's hand does not show then.
func oneCard(e menubar.MotionEvent) bool { return e.Count == 1 && len(e.Cards) == 1 }

// islandShapes are the closed and the open island and the open layout for
// a notch display (notch: its width and height) or, with no notch, for a
// flat one (the pill under a band-high menu bar); one is a play of one card.
func islandShapes(cx, notchW, notchH, band float64, one bool) (closed, open islandGeo, l islandLayout) {
	if notchW <= 0 {
		l = islandPill
		if one {
			l = islandOnePill
		}
		top := band + islandPillGap
		closed = islandGeo{cx: cx, top: top, bodyW: islandPillW0, h: islandPillH0, radius: islandRadius0, float: true}
		open = islandGeo{cx: cx, top: top, bodyW: l.w, h: l.h, radius: l.radius, float: true}
		return closed, open, l
	}
	l = islandWide
	if one {
		l = islandOne
	}
	closed = islandGeo{cx: cx, bodyW: notchW, h: notchH, radius: islandRadius0}
	open = islandGeo{cx: cx, bodyW: l.w, h: l.h, radius: l.radius}
	return closed, open, l
}

// between is the shape x of the way from a to b (a path animation's frame).
func (a islandGeo) between(b islandGeo, x float64) islandGeo {
	mix := func(p, q float64) float64 { return p + (q-p)*x }
	return islandGeo{cx: mix(a.cx, b.cx), top: mix(a.top, b.top), bodyW: mix(a.bodyW, b.bodyW), h: mix(a.h, b.h), radius: mix(a.radius, b.radius), float: b.float}
}

// holds reports whether the shape holds l's content whole, its corners
// too, where the open shape that l lies in is centred on cx.
func (g islandGeo) holds(l islandLayout, cx float64) bool {
	left, foot := l.box()
	// From the shape's nearer side: the content is as far from both sides of
	// the open shape.
	in := left - (l.w-g.bodyW)/2 - math.Abs(g.cx-cx)
	up := g.h - foot
	if in < 0 || up < 0 {
		return false
	}
	r := math.Min(cornerReach*g.radius, math.Min(g.bodyW/2, g.h/2))
	return in >= r || up >= r || math.Hypot(r-in, r-up) <= r
}

// holdsAt is how far from a to b the shape first holds l's content for
// good: the content shows only from there on, so no card and no word is
// ever cut by the shape's side.
func holdsAt(a, b islandGeo, l islandLayout) float64 {
	const steps = 200
	for i := steps; i > 0; i-- {
		if !a.between(b, float64(i-1)/steps).holds(l, b.cx) {
			return float64(i) / steps
		}
	}
	return 0
}

// A spring as SwiftUI's (response, damping fraction), mass 1.
type springSpec struct{ response, fraction float64 }

// The island opens with a slight overshoot (a small one, as a wide
// shape that overshoots sideways looks unsteady) and closes almost without
// one; a report's failure grows it 8 pt on its own spring.
var (
	islandOpen  = springSpec{.38, .82}
	islandClose = springSpec{.30, .95}
	islandGrow  = springSpec{.32, .80}
)

// islandFlareGrow is how much taller a failure's flare makes the island.
const islandFlareGrow = 8.0

// constants are the spring's stiffness and damping for mass 1:
// (2π/response)² and 2ζ·2π/response.
func (s springSpec) constants() (stiffness, damping float64) {
	w := 2 * math.Pi / s.response
	return w * w, 2 * s.fraction * w
}

// times are when the spring, from 0 toward 1 at rest, first reaches
// reach, and when it settles (within 0.002 of 1, moving under 0.02 a
// second).
func (s springSpec) times(reach float64) (first, settle time.Duration) {
	k, c := s.constants()
	x, v := 0., 0.
	const dt = .0005
	first = -1
	for t := 0.; t < 5; t += dt {
		a := -k*(x-1) - c*v
		v += a * dt
		x += v * dt
		if first < 0 && x >= reach {
			first = time.Duration((t + dt) * float64(time.Second))
		}
		if math.Abs(x-1) < .002 && math.Abs(v) < .02 {
			return first, time.Duration((t + dt) * float64(time.Second))
		}
	}
	return first, 5 * time.Second
}

// The island's timing: the content blurs in when the shape first holds it
// whole (holdsAt; islandBlurIn long), the cards start islandSettle after it;
// a deal's card flies from the tile, a report's turn as a wave (waveOf)
// and the tile turns after them, a cancel's burns and its embers settle, a start's lifts from
// the waiting row and the cards still waiting close up; when everything has
// ended the island holds playHold; the content blurs out, and the shape springs closed when it is
// gone (islandCloseLag), so its side never cuts a word.
const (
	islandBlurIn    = 240 * time.Millisecond
	islandSettle    = 120 * time.Millisecond
	islandBlurOut   = 160 * time.Millisecond
	islandCloseLag  = islandBlurOut
	islandFly       = 450 * time.Millisecond
	islandLift      = 450 * time.Millisecond
	islandFaceAt    = 200.0 / 450 // a lifting card shows its face from here on
	islandPack      = 240 * time.Millisecond
	islandTilePulse = 180 * time.Millisecond
	islandFlareFade = 220 * time.Millisecond
	islandFlareLift = 320 * time.Millisecond
	islandFlareRise = 3.0 // a failed card rises in its row
	islandFlareDim  = .4
	islandWordIn    = 180 * time.Millisecond // a verdict's words, a badge
	islandWordOut   = 90 * time.Millisecond  // the words they take the place of
	islandMoreIn    = 200 * time.Millisecond // a deal's "+N"
	islandAshIn     = 200 * time.Millisecond // a burnt card's ash outline
	needHop         = 420 * time.Millisecond // a need's card hops once
	needRise        = 4.0
)

// A report card's motion (cardTurn): it lifts, turns from its back to its
// face and lands, a failure heavier. The one card lifts higher and opens
// less past full than a row's.
const (
	turnLift    = 120 * time.Millisecond
	turnLand    = 220 * time.Millisecond
	turnThud    = 380 * time.Millisecond
	oneRise     = 4.0
	oneOver     = 1.02
	turnEdge    = .46 // of turnLength: edge-on, where the side swaps
	turnPast    = .46 + .54*.72
	oneFlyScale = .5
)

// Two or more reports settle as one wave together: the cards lift
// together and turn waveStep apart, and the wave holds waveHold before each
// failure. When every card is GO one light runs along the row, waveLight
// after its start the tile turns to the star, and the star glints once.
const (
	rowRise    = 3.0
	rowOver    = 1.06
	waveStep   = 90 * time.Millisecond
	waveHold   = 260 * time.Millisecond
	waveLight  = 200 * time.Millisecond
	lightPt    = 6 * time.Millisecond // the light's way along the row, a point
	lightTime  = 520 * time.Millisecond
	glintTime  = 900 * time.Millisecond
	glintSwell = 1.14
)

// waveOf is when each card of a wave turns after they have lifted, in row
// order; fails tells the failures. One card alone waits for nothing.
func waveOf(fails []bool) []time.Duration {
	var out []time.Duration
	at := time.Duration(0)
	for _, f := range fails {
		if f && len(fails) > 1 {
			at += waveHold
		}
		out = append(out, at)
		at += waveStep
	}
	return out
}

// landing is how long a turned card takes to come to rest.
func landing(failed bool) time.Duration {
	if failed {
		return turnThud
	}
	return turnLand
}

// islandPlan is a play's timeline from the moment it comes on the stage:
// when its content comes in, each own card's start, a wave's waits and its
// light, the words (or a deal's badge) that come in after the cards, a
// report's tile turn and failure flare, a deal's "+N", the closing up of a
// start's waiting cards (each 0 without). last is the end of everything the
// play shows: the shape's spring, both fades of a change under Reduce Motion,
// every card, light, glint, spark and word, and the menu bar mark's one-shot
// that plays with it. It is the one moment that when it leaves, the earliest
// join and the next play count from (motionQueue, follow).
type islandPlan struct {
	in       time.Duration
	starts   []time.Duration
	waits    []time.Duration
	light    time.Duration
	word     time.Duration
	tileTurn time.Duration
	flare    time.Duration
	more     time.Duration
	pack     time.Duration
	last     time.Duration
}

// islandLeave is how long the island takes to leave.
func islandLeave(reduce bool) time.Duration {
	if reduce {
		return reducedFade
	}
	_, shut := islandClose.times(1)
	return islandCloseLag + shut
}

// playSpec is what a play's timeline depends on: its kind, how many of its
// own cards it shows (deals, turns, burns or lifts), one a play of one
// card, tileTurns the tile's decision (islandTile.turns), failed a report
// with a failure in its batch, flared the same of the row it joins (the
// shape has grown), packs a start that leaves cards waiting,
// badge a deal of one card with its caller's badge, more a deal with a
// "+N", words a row of reports whose words change when its wave ends, join
// a row that goes on with n new cards (none when they are all past "+N");
// in is when the content comes in, rest when the shape stands still, mark
// when the menu bar mark's one-shot ends (not above 0 without one). fails
// are the n report cards of a row, a failure each; passed says the whole
// batch is GO; reach is how far along the row its last card stands.
type playSpec struct {
	kind                              string
	n                                 int
	one, tileTurns, failed, flared    bool
	packs, badge, more, words, passed bool
	join, reduce                      bool
	in, rest, mark                    time.Duration
	fails                             []bool
	reach                             float64
	// An approval play: how long each of the n cards that change moves, and
	// whether a bond was there before (it is seen first).
	bonds []time.Duration
	bound bool
}

// planIsland is s's timeline. Under Reduce Motion the content only fades
// in, holds and fades out.
func planIsland(s playSpec) islandPlan {
	p := islandPlan{in: s.in, last: max(s.rest, s.mark)}
	until := func(at time.Duration) { p.last = max(p.last, at) }
	if s.reduce {
		until(p.in + reducedFade)
		return p
	}
	settle := islandSettle
	if s.join {
		settle = 0
		until(islandPack) // the places and the words change
	} else {
		until(p.in + islandBlurIn)
		if s.bound {
			settle = islandBlurIn + bondSeen
		}
	}
	n := max(s.n, 1)
	for k := range n {
		p.starts = append(p.starts, p.in+settle+time.Duration(k)*cardStagger)
	}
	at := p.starts[n-1]
	switch {
	case s.kind == menubar.MotionApproval:
		for k, d := range s.bonds {
			until(p.starts[k] + d)
		}
	case s.kind == menubar.MotionNeed:
		until(at + needHop)
	case s.join && s.n == 0 && !s.tileTurns && !s.failed:
	case s.one && s.kind == menubar.MotionReport:
		// The card lands, then its word shows and a failure's edge.
		p.word = at + turnLift + turnLength + landing(s.failed)
		until(p.word + islandWordIn)
		if s.failed {
			p.flare = p.word
			until(p.flare + islandFlareFade)
		}
	case s.one && s.kind == menubar.MotionStart:
		until(at + turnLift + turnLength)
	case s.kind == menubar.MotionReport:
		for k := range p.starts {
			p.starts[k] = p.starts[0]
		}
		p.waits = waveOf(s.fails)
		at = p.starts[0]
		for k, w := range p.waits {
			at = max(at, p.landed(k, w, s.fails[k]))
		}
		if s.passed && s.tileTurns {
			p.light = at
			until(p.light + time.Duration(s.reach*float64(lightPt)) + lightTime)
			at += waveLight
		}
		if s.words {
			p.word = at + islandWordOut
			until(p.word + islandWordIn)
		}
		// The tile turns after the cards only when it has a verdict to
		// show (islandTile.turns).
		if s.tileTurns {
			p.tileTurn = at
			at += turnLength
			if s.passed {
				until(at + glintTime)
			}
		}
		if s.failed {
			p.flare = at
			until(p.flare + islandFlareLift)
			if !s.flared {
				_, grow := islandGrow.times(1)
				until(p.flare + grow)
			}
		}
		until(at)
	case s.kind == menubar.MotionCancel:
		for k, start := range p.starts {
			until(start + burnLength + islandAshIn)
			for _, em := range embersOf(k) {
				until(start + em.end())
			}
		}
	case s.kind == menubar.MotionStart:
		at += islandLift
		if s.packs {
			p.pack = at
			at += islandPack
		}
		until(at)
	default:
		at += islandFly
		until(at)
		if s.badge && s.one {
			p.word = at
			until(p.word + islandWordIn)
		}
		if s.more {
			p.more = at
			until(p.more + islandMoreIn)
		}
	}
	return p
}

// landed is when the k-th card of a wave, turning after wait, has landed.
func (p islandPlan) landed(k int, wait time.Duration, failed bool) time.Duration {
	return p.starts[k] + turnLift + wait + turnLength + landing(failed)
}

// Card sides in the island. The face is the agent's (paper, a hairline
// frame, small brand stars in the corners, the harness logo; on a verdict
// the foot is one colour band: `live` upright for GO, `fail` with the
// card reversed and its frame rose for NOGO). The back is the inverse of
// the app icon: the brand card with a white star, one for every harness.
// The waiting side is a dashed outline with the logo in text3 (a card not
// started yet). The failed side is a failed task's report: the card in
// `fail` with a cross and no logo, one for every harness (a NOGO is a
// review's word and keeps its face).
const (
	sideFace    = "face"
	sideBack    = "back"
	sideWaiting = "waiting"
	sideFailed  = "failed"
	// The gold cards of a need play: ? and the cut card with its dots.
	sideQuestion = "question"
	sideUnsure   = "uncertain"
)

// islandSides is the one table of the sides a play's own cards show before
// and after their motion: only a report starts face
// down and turns face up to its verdict; a deal fans faces, a start lifts
// a waiting card that becomes a face, a cancel burns a face. Each play
// stands alone.
var islandSides = map[string][2]string{
	menubar.MotionDeal:   {sideFace, sideFace},
	menubar.MotionReport: {sideBack, sideFace},
	menubar.MotionCancel: {sideFace, sideFace},
	menubar.MotionStart:  {sideWaiting, sideFace},
	// An approval binds a face (bond.go).
	menubar.MotionApproval: {sideFace, sideFace},
}

// Verdicts on a face.
const (
	verdictNone = ""
	verdictGo   = "go"
	verdictNogo = "nogo"
)

// cardImage is one cached card image: the side, whose logo it bears (the
// harness, which cardPicture makes its artOf: the face and the waiting side;
// "" for the back, the same for every harness),
// the verdict (a report's face), the finalizer's rim (face and back), the
// size in points and the scale.
type cardImage struct {
	side, art, verdict string
	finalizer          bool
	w, h, scale        float64
}

// key is the image's cache key: art × side × verdict × finalizer × size
// × scale.
func (k cardImage) key() string {
	fin := ""
	if k.finalizer {
		fin = " fin"
	}
	return k.side + " " + k.art + " " + k.verdict + fin + " " + strconv.FormatFloat(k.w, 'g', -1, 64) + "x" + strconv.FormatFloat(k.h, 'g', -1, 64) + "@" + strconv.FormatFloat(k.scale, 'g', -1, 64)
}

// sidesOf are the images a card of a play of kind shows before and after
// its motion: a held card (the caller's hand, not moved) and a queued one
// stand as they are; the play's own cards turn by islandSides, a report's
// face carrying the card's verdict.
func sidesOf(kind string, c rowCard, w, h, scale float64) (from, to cardImage) {
	img := func(side string) cardImage {
		k := cardImage{side: side, art: c.Harness, finalizer: c.Finalizer, w: w, h: h, scale: scale}
		switch side {
		case sideBack, sideFailed:
			k.art = ""
		case sideWaiting:
			k.finalizer = false
		case sideFace:
			// The band and the reversal only for an actual verdict: a
			// report without one turns to the plain face.
			if kind == menubar.MotionReport && !c.held {
				switch c.ResultFace() {
				case ownerview.FaceGo:
					k.verdict = verdictGo
				case ownerview.FaceNogo:
					k.verdict = verdictNogo
				}
			}
		}
		return k
	}
	if kind == menubar.MotionNeed {
		side := cardImage{side: sideQuestion, w: w, h: h, scale: scale}
		if c.Need == attention.FaceUncertain {
			side.side = sideUnsure
		}
		return side, side
	}
	if c.held {
		side := sideFace
		if c.Queued {
			side = sideWaiting
		}
		return img(side), img(side)
	}
	s := islandSides[kind]
	if c.Queued && kind != menubar.MotionStart && kind != menubar.MotionReport {
		s = [2]string{sideWaiting, sideWaiting}
	}
	if kind == menubar.MotionReport && c.ResultFace() == ownerview.FaceFail {
		s[1] = sideFailed
	}
	return img(s[0]), img(s[1])
}

// The island's cards: 18 × 24 pt, 5 pt apart.
var islandRow = miniRow{card: extent{W: 18, H: 24}, gap: 5, edge: 1, radius: 2.5, fontPt: 10}

// waits reports whether c stands in a start's waiting row and stays there.
func (c rowCard) waits(kind string) bool {
	return kind == menubar.MotionStart && c.held && c.Queued
}

// islandPlaces are where the island's row puts cards (rowCards order) for
// a play of kind, from the row's left edge: a swarm's hand fans as in the
// strip; a deal without a swarm fans gently (islandFanStep each, at most
// islandFanMax, the outer cards lower, about the card's foot); in a start
// the cards that stay waiting have no place in the hand (inHand false).
func (r miniRow) islandPlaces(kind string, cards []rowCard, moreW float64, front bool) (places []cardPlace, inHand []bool, moreX, width float64) {
	var hand []rowCard
	for _, c := range cards {
		if !c.waits(kind) {
			hand = append(hand, c)
		}
	}
	at, moreX, width := r.layout(hand, false, moreW, front)
	swarm := slices.ContainsFunc(hand, func(c rowCard) bool { return c.Swarm != "" })
	if kind == menubar.MotionDeal && !swarm {
		mid := float64(len(at)-1) / 2
		for k := range at {
			if len(at) < 2 {
				break
			}
			off := float64(k) - mid
			at[k].rot = math.Max(-islandFanMax, math.Min(islandFanMax, off*islandFanStep))
			at[k].y = .5 * off * off
			at[k].pivot = 1
		}
	}
	k := 0
	for _, c := range cards {
		if c.waits(kind) {
			places, inHand = append(places, cardPlace{}), append(inHand, false)
			continue
		}
		places, inHand = append(places, at[k]), append(inHand, true)
		k++
	}
	return places, inHand, moreX, width
}

// The gentle fan of a dealt hand.
const (
	islandFanStep = 3 * math.Pi / 180
	islandFanMax  = 9 * math.Pi / 180
)

// The waiting row of a start: cards at islandWaitScale, islandWaitGap
// apart, at the right end of the row's room.
const (
	islandWaitScale = .7
	islandWaitGap   = 3.0
)

// waitingSpots are the centres of n waiting cards (r.card at
// islandWaitScale) at the right end of room points from the row's left
// edge, in order; the cards still waiting after a start close up to the
// right (the last spots).
func (r miniRow) waitingSpots(n int, room float64) []point {
	step := r.card.W*islandWaitScale + islandWaitGap
	x0 := room - float64(n)*step + islandWaitGap
	out := make([]point, n)
	for i := range out {
		out[i] = point{X: x0 + float64(i)*step + r.card.W*islandWaitScale/2, Y: r.card.H*.65 + 2}
	}
	return out
}

// ember is one spark of a burning card (the canvas's rich cancel): where
// along the card's diagonal it starts (u, from the foot's corner), how far
// it drifts sideways, how far above the floor it settles, how long it
// flies and when it starts after the card's burn.
type ember struct {
	u, dx, rest float64
	fly, delay  time.Duration
	glow        bool
}

// A spark's speck of ash fades in emberAshIn long, from emberAshLead before
// it lands.
const (
	emberAshIn   = 220 * time.Millisecond
	emberAshLead = 160 * time.Millisecond
)

// ash is when the spark's ash starts to show and end when that is over,
// after its card's start.
func (e ember) ash() time.Duration { return e.delay + e.fly - emberAshLead }
func (e ember) end() time.Duration { return e.ash() + emberAshIn }

// embersOf are the card k's four sparks, from a fixed random source per
// card (a Park-Miller sequence, as the canvas), so every play of one case
// looks the same.
func embersOf(k int) [4]ember {
	seed := int64(97 + k*13)
	rnd := func() float64 {
		seed = seed * 16807 % 2147483647
		return float64(seed) / 2147483647
	}
	var out [4]ember
	for i := range out {
		e := ember{u: 1 - float64(i)*.24, glow: i%2 == 1}
		e.dx = (rnd() - .35) * 18
		e.rest = rnd() * 4
		e.fly = time.Duration((1000 + rnd()*350) * float64(time.Millisecond))
		e.delay = time.Duration(i)*104*time.Millisecond + 60*time.Millisecond
		out[i] = e
	}
	return out
}

// Tones of the island's text.
const (
	toneText = "text"
	toneDim  = "dim"  // text2
	toneLive = "live" // a GO
	toneFail = "fail" // a NOGO, a failed task
	toneNeed = "need" // it waits for the owner
)

// textRun is a part of the first line in one tone; late is a report's word
// in a play of one card: it shows when the card has landed
// (islandPlan.word), as a row's counts do.
type textRun struct {
	s, tone string
	late    bool
}

// islandText is the island's text: the first line's runs, the second line,
// the count at the right.
type islandText struct {
	l1        []textRun
	l2, count string
	tone2     string // the second line's, dim when empty
	// need is what of the count needs the owner, in gold: the count starts
	// with it, or the second line when the count is there.
	need string
}

// line is the first line as one string.
func (t islandText) line() string {
	var b strings.Builder
	for _, r := range t.l1 {
		b.WriteString(r.s)
	}
	return b.String()
}

// spoken is the text for a screen reader.
func (t islandText) spoken() string {
	parts := slices.DeleteFunc([]string{t.line(), t.count, t.l2}, func(s string) bool { return s == "" })
	return strings.Join(parts, ", ")
}

// sameRuns is how many runs b starts with as a does.
func sameRuns(a, b []textRun) int {
	n := 0
	for n < len(a) && n < len(b) && a[n].s == b[n].s && a[n].tone == b[n].tone {
		n++
	}
	return n
}

// The island's fonts: the name mono 12 semibold, the second line and the
// count mono 10 medium.
const (
	islandNamePt     = 12.0
	islandNameWeight = 0.3
	islandSubPt      = 10.0
	islandSubWeight  = 0.23
)

// islandLines is e's text in layout l (R228), measured with name (12 pt)
// and sub (10 pt): a play of one card has its own words (oneLines). A row
// of cards dealt: one caller's name (cutName) and, for a task-named
// executor, its nickname on the first line and its title on the second,
// else the harness's label on the second; without a name the label alone;
// two or more known callers "N callers" and their labels; anything else
// "Dealt N", dim; "N dealt" at the right except when dim. Another kind has
// one line and no count: a report the parts that are not zero ("2 GO · 1
// NOGO"), then "2 canceled", "2 started · 1 waiting".
func islandLines(e menubar.MotionEvent, l islandLayout, name, sub func(string) float64) islandText {
	if e.Kind == menubar.MotionApproval {
		return bondLines(e, l, name, sub)
	}
	if oneCard(e) {
		return oneLines(e, l, name, sub)
	}
	if e.Kind == menubar.MotionNeed {
		room := l.w - l.lineX - l.lineR
		return islandText{l1: []textRun{{s: strconv.Itoa(e.Count) + " need you", tone: toneNeed}}, l2: bondNames(e, room-l.countR, sub)}
	}
	plain := func(s string) islandText { return islandText{l1: []textRun{{s: s, tone: toneText}}} }
	switch e.Kind {
	case menubar.MotionReport:
		var t islandText
		for _, p := range []struct {
			n          int
			word, tone string
		}{
			{e.Passed, "GO", toneText},
			{e.Rejected, "NOGO", toneFail},
			{e.Count - e.Passed - e.Rejected - e.Broken, "reported", toneText},
			{e.Broken, "failed", toneFail},
		} {
			if p.n <= 0 {
				continue
			}
			if len(t.l1) > 0 {
				t.l1 = append(t.l1, textRun{s: " · ", tone: toneText})
			}
			t.l1 = append(t.l1, textRun{s: strconv.Itoa(p.n) + " " + p.word, tone: p.tone})
		}
		return t
	case menubar.MotionCancel:
		return plain(strconv.Itoa(e.Count) + " canceled")
	case menubar.MotionStart:
		t := plain(strconv.Itoa(e.Count) + " started")
		waiting := 0
		for _, h := range e.Held {
			if h.Queued {
				waiting++
			}
		}
		if waiting > 0 {
			t.l1 = append(t.l1, textRun{s: " · " + strconv.Itoa(waiting) + " waiting", tone: toneDim})
		}
		return t
	}
	count := strconv.Itoa(e.Count) + " dealt"
	room := l.w - l.lineX - l.countR - sub(count) - 10
	if n := len(e.Callers); n > 1 {
		var labels []string
		for _, c := range e.Callers {
			if lb := c.HarnessLabel(); lb != "" && !slices.Contains(labels, lb) {
				labels = append(labels, lb)
			}
		}
		t := plain(strconv.Itoa(n) + " callers")
		t.l2, t.count = cutText(strings.Join(labels, " · "), room, sub), count
		return t
	}
	if e.CallerKey != "" && len(e.Callers) == 1 && e.Callers[0].Short() != "" {
		c := e.Callers[0]
		t := plain(cutText(c.Short(), room, name))
		t.count = count
		switch {
		case c.NameSource == task.NameTask && c.Nick != "" && c.Title != "":
			t.l2 = cutText(c.Title, room, sub)
		case c.Name != "":
			t.l2 = cutText(c.HarnessLabel(), room, sub)
		}
		return t
	}
	return islandText{l1: []textRun{{s: "Dealt " + strconv.Itoa(e.Count), tone: toneDim}}}
}

// untold is e, a row of reports, as its words may tell it while its wave
// still runs: the reports of before (the row they join, nil for none) by
// their verdicts, the new ones only as reported.
func untold(e menubar.MotionEvent, before *menubar.MotionEvent) menubar.MotionEvent {
	e.Passed, e.Rejected, e.Broken = 0, 0, 0
	if before != nil {
		e.Passed, e.Rejected, e.Broken = before.Passed, before.Rejected, before.Broken
	}
	return e
}

// oneLines is the text of a play of one card: the executor's name and what
// happened on the first line (the name is cut, the word never), the task's
// title on the second. A deal names its caller, whose logo is the card's
// badge, when it is known.
func oneLines(e menubar.MotionEvent, l islandLayout, name, sub func(string) float64) islandText {
	c := e.Cards[0]
	room := l.w - l.lineX - l.lineR
	t := islandText{l2: cutText(c.Title, room, sub)}
	who, word, tone := c.Name, "", toneDim
	switch e.Kind {
	case menubar.MotionReport:
		switch c.ResultFace() {
		case ownerview.FaceNogo:
			word, tone = "NOGO", toneFail
		case ownerview.FaceFail:
			word, tone = "failed", toneFail
		case ownerview.FaceGo:
			word, tone = "GO", toneLive
		default:
			word = "reported"
		}
	case menubar.MotionCancel:
		word = "canceled"
	case menubar.MotionStart:
		word = "started"
	case menubar.MotionNeed:
		word, tone = ownerview.NeedWords(c.Need), toneNeed
	default:
		word = "dealt"
		if len(e.Callers) == 1 && e.Callers[0].Short() != "" {
			who = e.Callers[0].Short()
		}
	}
	late := e.Kind == menubar.MotionReport
	switch {
	case who == "":
		t.l1 = []textRun{{s: word, tone: tone, late: late}}
	default:
		word = " · " + word
		t.l1 = []textRun{{s: cutText(who, room-name(word), name), tone: toneText}, {s: word, tone: tone, late: late}}
	}
	return t
}

// lineBreaks are the characters that a text layer starts a new line at.
var lineBreaks = strings.NewReplacer("\r\n", " ", "\n", " ", "\v", " ", "\f", " ", "\r", " ", "\u0085", " ", "\u2028", " ", "\u2029", " ")

// cutText fits s, a name or a title, into room on one line (no fade): its
// line breaks become spaces; then whole when it fits, else cut with
// an ellipsis, on a separator (-, _, space) when one lies in the last 40 %
// of what stays.
func cutText(s string, room float64, measure func(string) float64) string {
	s = lineBreaks.Replace(s)
	if measure(s) <= room {
		return s
	}
	cut := s
	for utf8.RuneCountInString(cut) > 1 && measure(cut+"…") > room {
		_, size := utf8.DecodeLastRuneInString(cut)
		cut = cut[:len(cut)-size]
	}
	if j := strings.LastIndexAny(cut, "-_ "); j > 0 && float64(utf8.RuneCountInString(cut[:j])) >= .6*float64(utf8.RuneCountInString(cut)) {
		cut = cut[:j]
	}
	return cut + "…"
}

// Tile arts: the caller's logo (a deal), no caller known, the Cuejack mark
// (another kind), a report's verdict after the tile turns: Cuejack's star
// when every card is GO, which glints (tileGlint, the star alone in brand),
// or the crossed ring.
const (
	tileLogo    = "logo"
	tileUnknown = "unknown"
	tileMark    = "mark"
	tileGo      = "go"
	tileNogo    = "nogo"
	tileGlint   = "glint"
)

// islandTile is the tile's one decision for a play: its art before its
// motion and after, and the harness of a logo. The drawing and the
// timeline both read it.
type islandTile struct{ from, to, harness string }

// turns reports whether the tile turns (a report's batch verdict).
func (t islandTile) turns() bool { return t.from != t.to }

// tileOf is the tile for e: a deal's first caller's logo; a report turns
// from the mark to the batch's verdict when it has one; else the mark.
func tileOf(e menubar.MotionEvent) islandTile {
	switch e.Kind {
	case menubar.MotionDeal, menubar.MotionApproval:
		if len(e.Callers) == 0 {
			return islandTile{tileUnknown, tileUnknown, ""}
		}
		return islandTile{tileLogo, tileLogo, e.Callers[0].Harness}
	case menubar.MotionReport:
		// The verdict of the whole batch, from explicit verdicts only: a
		// NOGO or a failed task anywhere, or GO for every card; else no
		// verdict to show.
		switch {
		case e.Failed():
			return islandTile{tileMark, tileNogo, ""}
		case e.Count > 0 && e.Passed == e.Count:
			return islandTile{tileMark, tileGo, ""}
		}
	}
	return islandTile{tileMark, tileMark, ""}
}

// The badge on a deal's tile: islandBadge of the tile's side, its logo
// islandBadgeLogo of the badge, overhanging the tile's lower right corner
// by islandBadgeOut, with a black ring islandBadgeRing wide.
const (
	islandBadge     = .58
	islandBadgeLogo = .6
	islandBadgeOut  = 6.0
	islandBadgeRing = 2.0
)

// badgeOf is the harness of the badge on a deal's tile: with two or more
// callers the tile shows the first one's logo and the badge the newest
// other caller's (the newest wins, as the cut keeps the newest); "" with
// one caller or none, and for the other kinds. A play of one card has no
// tile: the badge on the card is its caller.
func badgeOf(e menubar.MotionEvent) string {
	if e.Kind == menubar.MotionApproval && oneCard(e) {
		// The agent that decided it; the owner has no badge.
		return e.Cards[0].Decider.Harness
	}
	if (e.Kind != menubar.MotionDeal && e.Kind != menubar.MotionApproval) || len(e.Callers) == 0 || (len(e.Callers) == 1 && !oneCard(e)) {
		return ""
	}
	return e.Callers[len(e.Callers)-1].Harness
}

// cornerIndex is one corner index's centre and its star's radius.
type cornerIndex struct{ x, y, r float64 }

// cardCorners are a big card face's frame inset and its two corner
// indexes (top left, bottom right), each centred on the frame's corner,
// the same on every face. A verdict's band lies over the face's foot and
// covers the lower index whole; under it the frame is not broken either,
// so no part of the gap shows above the band.
func cardCorners(w, h float64) (inset float64, idx [2]cornerIndex) {
	return frameInset, cornersAt(w, h, frameInset, indexStar)
}

// cornersAt are the two indexes of radius r on a frame inset from the edge.
func cornersAt(w, h, inset, r float64) [2]cornerIndex {
	return [2]cornerIndex{{inset, inset, r}, {w - inset, h - inset, r}}
}
