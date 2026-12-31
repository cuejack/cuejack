//go:build darwin

package appkit

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// islandTest loads the frameworks and fixes the layer clock for a test
// of real layers off screen; it returns the clock's value and a cleanup.
// A subtest that draws calls it itself: it is a goroutine of its own, and one
// that is not locked can begin a transaction on one thread and commit it on
// another. The first thread's transaction then stays open, and nothing that a
// later test draws on that thread is ever shown.
func islandTest(t *testing.T) (float64, func()) {
	t.Helper()
	runtime.LockOSThread()
	for _, f := range []string{"AppKit", "QuartzCore"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+f+".framework/"+f, purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
			t.Fatal(err)
		}
	}
	if err := loadQuartzCore(); err != nil {
		t.Fatal(err)
	}
	saved := caNow
	base := saved()
	caNow = func() float64 { return base }
	pool := newObject("NSAutoreleasePool")
	return base, func() {
		pool.Send(sel("drain"))
		caNow = saved
		runtime.UnlockOSThread()
	}
}

// openedAndLeft opens the island for e and lets it leave as the tick does with
// nothing waiting, playHold after the play's end; it returns the whole length.
func (n *native) openedAndLeft(root objc.ID, e menubar.MotionEvent, s islandScreen, scale float64, reduce bool) time.Duration {
	hold := n.islandLayers(root, e, s, scale, reduce).last + playHold
	return hold + n.leaveIsland(n.stage.sc.at(hold))
}

// islandParts are a drawn island's layers: the shape, the content (masked)
// and its sharp layer, the cards (the row's image layers) and the text.
type islandParts struct {
	top, shape, mask, content, sharp objc.ID
	cards                            []objc.ID
	text                             []string
}

func partsOf(root objc.ID) islandParts {
	sub := func(l objc.ID, i uint64) objc.ID { return l.Send(sel("sublayers")).Send(sel("objectAtIndex:"), i) }
	count := func(l objc.ID) uint64 { return uint64(l.Send(sel("sublayers")).Send(sel("count"))) }
	var p islandParts
	p.top = sub(root, 0)
	p.shape, p.content = sub(p.top, 0), sub(p.top, 1)
	p.mask = p.content.Send(sel("mask"))
	p.sharp = sub(p.content, 0)
	head := sub(p.sharp, 0)
	for i := range count(head) {
		if l := sub(head, i); objc.Send[bool](l, sel("isKindOfClass:"), cls("CATextLayer")) {
			p.text = append(p.text, goString(l.Send(sel("string"))))
		}
	}
	for i := uint64(1); i < count(p.sharp); i++ {
		l := sub(p.sharp, i)
		if objc.Send[rect](l, sel("bounds")).Size.W == islandRow.card.W && l.Send(sel("contents")) != 0 {
			p.cards = append(p.cards, l)
		}
	}
	return p
}

// A deal's cards fly from the logo tile into a gentle fan (position from
// the tile's centre, scale up, fade in, turn to their place); the shape's
// springs are CASpringAnimations with the canvas's constants, the mask has
// the same ones, and the close lasts what the plan counts for it.
func TestIslandDealsFromTheTile(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	e := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 3, Tasks: []string{"a", "b", "c"}, Callers: []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "orch"}}, CallerKey: "/o",
		Cards: []menubar.MotionCard{{Harness: "claude", Task: "a"}, {Harness: "codex", Task: "b"}, {Harness: "claude", Task: "c"}}}
	root := newLayer("CALayer", square(400))
	length := n.openedAndLeft(root, e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, false)
	p := partsOf(root)
	if len(p.cards) != 3 {
		t.Fatalf("%d cards", len(p.cards))
	}
	tile := point{X: islandWide.tileX + islandWide.tile/2, Y: islandWide.tileY + islandWide.tile/2}
	plan := planIsland(playSpec{kind: e.Kind, n: 3, in: holdsIn(false)})
	for i, c := range p.cards {
		a := c.Send(sel("animationForKey:"), str("deal-p"))
		if a == 0 {
			t.Fatalf("card %d: no flight", i)
		}
		from := objc.Send[point](a.Send(sel("values")).Send(sel("objectAtIndex:"), uint64(0)), sel("pointValue"))
		if math.Abs(from.X-tile.X) > 1e-9 || math.Abs(from.Y-tile.Y-.5*islandRow.card.H*.45) > 1e-9 {
			t.Errorf("card %d flies from %+v, the tile is at %+v", i, from, tile)
		}
		if begin := objc.Send[float64](a, sel("beginTime")); math.Abs(begin-base-plan.starts[i].Seconds()) > 1e-9 {
			t.Errorf("card %d starts at %.3f", i, begin-base)
		}
		if c.Send(sel("animationForKey:"), str("deal-s")) == 0 || c.Send(sel("animationForKey:"), str("deal-o")) == 0 {
			t.Errorf("card %d does not grow or fade in", i)
		}
	}
	if r0, r2 := objc.Send[float64](p.cards[0].Send(sel("valueForKeyPath:"), str("transform.rotation.z")), sel("doubleValue")), objc.Send[float64](p.cards[2].Send(sel("valueForKeyPath:"), str("transform.rotation.z")), sel("doubleValue")); math.Abs(r0+r2) > 1e-9 || r0 >= 0 {
		t.Fatalf("not a fan: %.3f %.3f", r0, r2)
	}
	for _, l := range []objc.ID{p.shape, p.mask} {
		o := l.Send(sel("animationForKey:"), str("open"))
		k, d := islandOpen.constants()
		if o == 0 || !objc.Send[bool](o, sel("isKindOfClass:"), cls("CASpringAnimation")) || objc.Send[float64](o, sel("stiffness")) != k || objc.Send[float64](o, sel("damping")) != d {
			t.Fatal("the open spring's constants")
		}
		c := l.Send(sel("animationForKey:"), str("close"))
		if end := objc.Send[float64](c, sel("beginTime")) - base + objc.Send[float64](c, sel("duration")); math.Abs(end-length.Seconds()) > 1e-6 {
			t.Fatalf("the shape ends at %.4f, the play at %.4f", end, length.Seconds())
		}
	}
	if !slices.Contains(p.text, "orch") || !slices.Contains(p.text, "3 dealt") {
		t.Fatalf("text %q", p.text)
	}
	// The tile's badge: only with a second caller, the newest one's logo,
	// over the tile's lower right corner, part of the head (so it blurs).
	badge := func(e menubar.MotionEvent) objc.ID {
		root := newLayer("CALayer", square(400))
		n.islandLayers(root, e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, false)
		head := partsOf(root).sharp.Send(sel("sublayers")).Send(sel("objectAtIndex:"), uint64(0))
		for i := range objc.Send[uint64](head.Send(sel("sublayers")), sel("count")) {
			if l := head.Send(sel("sublayers")).Send(sel("objectAtIndex:"), i); goString(l.Send(sel("name"))) == "badge" {
				return l
			}
		}
		return 0
	}
	if badge(e) != 0 {
		t.Fatal("a badge with one caller")
	}
	e.CallerKey = ""
	e.Callers = append(e.Callers, menubar.MotionCaller{Key: "/b", Harness: "gemini"}, menubar.MotionCaller{Key: "/c", Harness: "codex", HarnessName: "Codex"})
	b := badge(e)
	if b == 0 || b.Send(sel("contents")) != n.badgePicture("codex", islandWide.tile*islandBadge, 2) {
		t.Fatal("no badge of the newest caller")
	}
	if f := objc.Send[rect](b, sel("frame")); f.Origin.X+f.Size.W <= islandWide.tileX+islandWide.tile || f.Origin.Y+f.Size.H <= islandWide.tileY+islandWide.tile {
		t.Fatalf("the badge does not overhang the tile: %+v", f)
	}
}

// holdsIn is when the opening shape first holds the content on the test's
// notch display.
func holdsIn(one bool) time.Duration {
	closed, open, l := islandShapes(200, 185, 37, 37, one)
	in, _ := islandOpen.times(holdsAt(closed, open, l))
	return in
}

// displays is a test's two displays: the destination is the one with the
// focus, each with its full-screen state; a desktop on display 1 and
// display 2 per full.
type displays struct {
	focus uint32
	full  map[uint32]bool
}

func (ds *displays) where() islandDest {
	return islandDest{display: ds.focus, full: ds.full[ds.focus], known: ds.focus != 0}
}

// sentinelsOf are the sentinels of displays that are covered per full.
func sentinelsOf(full map[uint32]bool) func(uint32) string {
	return func(display uint32) string {
		if full[display] {
			return sentinelOccluded
		}
		return sentinelVisible
	}
}

// islandNative is a native in Island mode with an item parked, its
// destination read from ds.
func islandNative(ds *displays) *native {
	n := &native{destOf: ds.where, sentinelOf: sentinelsOf(ds.full)}
	n.model.SettingsRead = true
	n.model.Settings.MenuBarMotion = "island"
	n.look = look{reduce: true}
	return n
}

var oneDeal = menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 1, Tasks: []string{"a"}, Cards: []menubar.MotionCard{{Task: "a"}}}

// The destination is resolved when a play would start, fresh: with
// display 2 already in full screen, a focus switch from display 1 to 2
// alone (no icon sample, no item move) gives no play, and the pending
// plays drop; on display 1 the play starts there and keeps that display.
func TestIslandDestinationAtStart(t *testing.T) {
	t0 := time.Unix(500, 0)
	ds := &displays{focus: 1, full: map[uint32]bool{2: true}}
	n := islandNative(ds)
	n.queue.add(t0, oneDeal)
	if n.motionStep(t0).ok {
		t.Fatal("started inside the merge window")
	}
	ds.focus = 2 // focus only: nothing else changes
	if s := n.motionStep(t0.Add(500 * time.Millisecond)); s.ok || len(n.queue.pending) != 0 {
		t.Fatalf("played on the full-screen display %+v, pending %d", s.d, len(n.queue.pending))
	}
	ds.focus = 1
	n.queue.add(t0.Add(time.Second), oneDeal)
	s := n.motionStep(t0.Add(2 * time.Second))
	e, route, d, ok := s.e, s.route, s.d, s.ok
	if !ok || route != routeIsland || e.Kind != menubar.MotionDeal || d.display != 1 || !d.open() {
		t.Fatalf("desktop: ok %t route %q dest %+v", ok, route, d)
	}
	// The play keeps that display: it goes on while the display stays the
	// open destination, and ends when the focus moves.
	if n.play.dest != d || n.play.route != routeIsland || n.play.kind != menubar.MotionDeal {
		t.Fatalf("the play keeps %+v", n.play)
	}
	n.play.last = t0.Add(10 * time.Second)
	if n.motionStep(t0.Add(3 * time.Second)).end {
		t.Fatal("ended on its own display")
	}
	ds.focus = 2
	ds.full[2] = false
	if !n.motionStep(t0.Add(4 * time.Second)).end {
		t.Fatal("went on after the focus moved")
	}
	// No display known: no play.
	n = islandNative(&displays{})
	n.queue.add(t0, oneDeal)
	if n.motionStep(t0.Add(time.Second)).ok {
		t.Fatal("played without a known display")
	}
}

// A running play ends once on the cancel path when its display enters
// full screen, or when the destination moves to another display; it goes
// on while its display stays the open destination. A play pending beside
// it drops on a full-screen or unknown destination; on another open display
// it plays there next.
func TestIslandDestinationEndsThePlay(t *testing.T) {
	t0 := time.Unix(500, 0)
	for _, c := range []struct {
		name    string
		change  func(ds *displays)
		pending int
	}{
		{"full screen", func(ds *displays) { ds.full[1] = true }, 0},
		{"focus to another display", func(ds *displays) { ds.focus = 2 }, 1},
		{"no display", func(ds *displays) { ds.focus = 0 }, 0},
	} {
		ds := &displays{focus: 1, full: map[uint32]bool{}}
		n := islandNative(ds)
		n.played = n.gate()
		n.queue.playing = true
		n.play = motionPlay{last: t0.Add(4 * time.Second), kind: menubar.MotionDeal, route: routeIsland, dest: ds.where()}
		n.motionTick(tickClock{now: t0})
		if !n.queue.playing {
			t.Fatalf("%s: ended early", c.name)
		}
		n.queue.add(t0, menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 1, Tasks: []string{"b"}, Cards: []menubar.MotionCard{{Task: "b"}}})
		c.change(ds)
		n.motionTick(tickClock{now: t0.Add(time.Second)})
		if n.queue.playing || n.play.kind != "" || n.queue.lastEnd != t0.Add(time.Second) || len(n.queue.pending) != c.pending {
			t.Fatalf("%s: playing %t, play %q, end %v, pending %d", c.name, n.queue.playing, n.play.kind, n.queue.lastEnd, len(n.queue.pending))
		}
		if s := n.motionStep(t0.Add(2 * time.Second)); s.ok != (c.pending > 0) || s.ok && (s.how != stageOpen || s.d.display != 2) {
			t.Fatalf("%s: next: ok %t %q on %d", c.name, s.ok, s.how, s.d.display)
		}
	}
}

// Full screen drops what waits: a deal pending beside a running play
// when its display goes full screen, and a deal that arrives
// after a play while the display is in full screen, never play when the
// desktop comes back.
func TestIslandFullScreenDropsThePending(t *testing.T) {
	t0 := time.Unix(500, 0)
	ds := &displays{focus: 1, full: map[uint32]bool{}}
	n := islandNative(ds)
	n.look = look{inBar: true, reduce: true}
	n.played = n.gate()
	n.queue.playing = true
	n.play = motionPlay{until: t0.Add(5 * time.Second), kind: menubar.MotionDeal, route: routeIsland, dest: ds.where()}
	n.motionTick(tickClock{now: t0})
	n.queue.add(t0, menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 1, Tasks: []string{"b"}, Cards: []menubar.MotionCard{{Task: "b"}}})
	ds.full[1] = true
	n.motionTick(tickClock{now: t0.Add(time.Second)})
	n.motionTick(tickClock{now: t0.Add(2 * time.Second)})
	if n.queue.playing || n.queue.lastEnd != t0.Add(time.Second) || len(n.queue.pending) != 0 {
		t.Fatalf("beside a play: playing %t, end %v, pending %d", n.queue.playing, n.queue.lastEnd, len(n.queue.pending))
	}
	ds.full[1] = false
	if s := n.motionStep(t0.Add(4 * time.Second)); s.ok {
		t.Fatalf("replays %v on return", s.e.Tasks)
	}
	// After a play.
	ds = &displays{focus: 1, full: map[uint32]bool{}}
	n = islandNative(ds)
	n.queue.ended(t0)
	n.queue.add(t0.Add(time.Second), oneDeal)
	ds.full[1] = true
	n.motionTick(tickClock{now: t0.Add(time.Second)})
	n.motionTick(tickClock{now: t0.Add(2 * time.Second)})
	ds.full[1] = false
	if s := n.motionStep(t0.Add(3 * time.Second)); s.ok || len(n.queue.pending) != 0 {
		t.Fatalf("replays %v on return after full screen", s.e.Tasks)
	}
}

// The island's row is fitted once and the timing counts the play's own
// cards it shows: six cards and "+494" keep six; held cards stand in the
// row (dim) but are not dealt and add no time. The shape closes 2.5 s
// and 160 ms after the last dealt card lands and ends at the play's length.
func TestIslandFittedRowTiming(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	get := func(a objc.ID, key string) float64 { return objc.Send[float64](a, sel(key)) }
	for _, c := range []struct {
		swarms                       bool
		own, held, count, want, more int
	}{
		{false, 6, 0, 500, 6, 494},
		{true, 6, 0, 500, 6, 494},
		{false, 2, 4, 2, 2, 0},
		{true, 3, 6, 3, 3, 3},
		{false, 2, 3, 2, 2, 0},
	} {
		e := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: c.count}
		for i := range c.own + c.held {
			x := menubar.MotionCard{Harness: "codex", Task: fmt.Sprint(i)}
			if c.swarms {
				x.Swarm = "s"
			}
			if i < c.own {
				e.Cards = append(e.Cards, x)
			} else {
				e.Held = append(e.Held, x)
			}
		}
		root := newLayer("CALayer", square(400))
		n := &native{plugins: plugins}
		length := n.openedAndLeft(root, e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, false)
		p := partsOf(root)
		closing := p.shape.Send(sel("animationForKey:"), str("close"))
		var last float64
		dealt := 0
		for _, l := range p.cards {
			if a := l.Send(sel("animationForKey:"), str("deal-p")); a != 0 {
				dealt++
				last = math.Max(last, get(a, "beginTime")+get(a, "duration"))
			} else if objc.Send[float32](l, sel("opacity")) != .55 {
				t.Errorf("%+v: a held card is not dim", c)
			}
		}
		_, _, own := islandRowOf(e, islandWide)
		row, _, _ := islandRowOf(e, islandWide)
		_, hidden, _ := row.cards(e)
		if dealt != c.want || own != c.want || hidden != c.more {
			t.Errorf("%+v: %d dealt, +%d", c, dealt, hidden)
		}
		if c.more > 0 {
			last += islandMoreIn.Seconds() // its "+N" shows after the cards
		}
		if hold := get(closing, "beginTime") - last; math.Abs(hold-(playHold+islandCloseLag).Seconds()) > 1e-6 {
			t.Errorf("%+v: closes %.6f s after the last dealt card", c, hold)
		}
		if end := get(closing, "beginTime") - base + get(closing, "duration"); math.Abs(end-length.Seconds()) > 1e-6 {
			t.Errorf("%+v: shape ends at %.6f, the play at %.6f", c, end, length.Seconds())
		}
	}
}

// Every kind plays its rich motion in the island (real layers, off
// screen, a fixed layer clock): a report lifts its cards together and turns
// each from its back to its face, in one animation group
// whose contents swap as a discrete keyframe at edge-on (the width's
// 5 %), never a timer; the tile turns after the cards to the verdict; a failure dims the
// others, lifts the failed card (no scale), grows the shape 8 pt and draws
// the edge. A cancel burns each face and drops four embers per card; a
// start lifts each card out of the waiting row and swaps it to its face
// in the lift's group. The text is each kind's verb line. The shape
// closes 2.5 s and 160 ms after the last motion; Reduce Motion shows the
// end at once (no turn, lift or burn) and fades.
func TestIslandPlaysEveryKind(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	get := func(a objc.ID, key string) float64 { return objc.Send[float64](a, sel(key)) }
	cards := []menubar.MotionCard{{Harness: "claude", Task: "a"}, {Harness: "codex", Task: "b", Verdict: ownerview.VerdictNogo}}
	for _, c := range []struct {
		kind  string
		text  []string
		key   string
		check func(t *testing.T, n *native, l objc.ID, card rowCard)
	}{
		{menubar.MotionReport, []string{"1 NOGO", " · ", "1 reported"}, "turn", func(t *testing.T, n *native, l objc.ID, card rowCard) {
			g := l.Send(sel("animationForKey:"), str("turn"))
			if !objc.Send[bool](g, sel("isKindOfClass:"), cls("CAAnimationGroup")) {
				t.Fatal("the turn is not one group")
			}
			parts := g.Send(sel("animations"))
			width, face := parts.Send(sel("objectAtIndex:"), uint64(0)), parts.Send(sel("objectAtIndex:"), uint64(1))
			at := func(a objc.ID, key string, i uint64) float64 {
				return objc.Send[float64](a.Send(sel(key)).Send(sel("objectAtIndex:"), i), sel("doubleValue"))
			}
			if goString(face.Send(sel("keyPath"))) != "contents" || goString(face.Send(sel("calculationMode"))) != "discrete" || at(face, "keyTimes", 1) != at(width, "keyTimes", 2) || at(width, "values", 2) != .05 {
				t.Fatal("the side does not swap edge-on")
			}
			from, to := sidesOf(menubar.MotionReport, card, 18, 24, 2)
			if face.Send(sel("values")).Send(sel("objectAtIndex:"), uint64(0)) != n.cardPicture(from) || face.Send(sel("values")).Send(sel("objectAtIndex:"), uint64(1)) != n.cardPicture(to) || l.Send(sel("contents")) != n.cardPicture(to) {
				t.Fatal("the turn does not go from the back to the face")
			}
			if from.side != sideBack || to.side != sideFace || (to.verdict == verdictNogo) != card.Failed() {
				t.Fatalf("sides %+v → %+v", from, to)
			}
			flare := "flare-o"
			if card.Failed() {
				flare = "flare-y"
			}
			if l.Send(sel("animationForKey:"), str(flare)) == 0 {
				t.Fatalf("no %s", flare)
			}
		}},
		{menubar.MotionCancel, []string{"2 canceled"}, "", func(t *testing.T, n *native, l objc.ID, card rowCard) {
			if l.Send(sel("mask")).Send(sel("animationForKey:"), str("burn")) == 0 {
				t.Fatal("no burn")
			}
		}},
		{menubar.MotionStart, []string{"2 started"}, "lift", func(t *testing.T, n *native, l objc.ID, card rowCard) {
			g := l.Send(sel("animationForKey:"), str("lift"))
			parts := g.Send(sel("animations"))
			face := parts.Send(sel("objectAtIndex:"), uint64(3))
			from, to := sidesOf(menubar.MotionStart, card, 18, 24, 2)
			if goString(face.Send(sel("keyPath"))) != "contents" || face.Send(sel("values")).Send(sel("objectAtIndex:"), uint64(0)) != n.cardPicture(from) || face.Send(sel("values")).Send(sel("objectAtIndex:"), uint64(1)) != n.cardPicture(to) {
				t.Fatal("the lift does not turn the waiting card to its face")
			}
		}},
	} {
		e := menubar.MotionEvent{Kind: c.kind, Count: 2, Tasks: []string{"a", "b"}, Cards: cards}
		if c.kind == menubar.MotionReport {
			e.Rejected = 1
		}
		root := newLayer("CALayer", square(400))
		n := &native{plugins: plugins}
		length := n.openedAndLeft(root, e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, false)
		p := partsOf(root)
		if len(p.cards) != 2 || !slices.Equal(p.text[:len(c.text)], c.text) {
			t.Fatalf("%s: %d cards, text %q", c.kind, len(p.cards), p.text)
		}
		row, shown, _ := islandRowOf(e, islandWide)
		_ = row
		plan := planIsland(playSpec{kind: c.kind, n: 2, tileTurns: c.kind == menubar.MotionReport, failed: c.kind == menubar.MotionReport, fails: []bool{false, true}, in: holdsIn(false)})
		for i, l := range p.cards {
			c.check(t, n, l, shown[i])
		}
		closing := p.shape.Send(sel("animationForKey:"), str("close"))
		if hold := get(closing, "beginTime") - base - plan.last.Seconds(); math.Abs(hold-(playHold+islandCloseLag).Seconds()) > 1e-6 {
			t.Errorf("%s: closes %.6f s after the last motion", c.kind, hold)
		}
		if end := get(closing, "beginTime") - base + get(closing, "duration"); math.Abs(end-length.Seconds()) > 1e-6 {
			t.Errorf("%s: shape ends at %.6f, the play at %.6f", c.kind, end, length.Seconds())
		}
		switch c.kind {
		case menubar.MotionReport:
			if p.shape.Send(sel("animationForKey:"), str("grow")) == 0 || p.mask.Send(sel("animationForKey:"), str("grow")) == 0 {
				t.Error("the failure does not grow the shape")
			}
			if objc.Send[uint64](p.top.Send(sel("sublayers")), sel("count")) != 3 {
				t.Error("no flare edge")
			}
		case menubar.MotionCancel:
			sparks := 0
			for i := range objc.Send[uint64](p.sharp.Send(sel("sublayers")), sel("count")) {
				if p.sharp.Send(sel("sublayers")).Send(sel("objectAtIndex:"), i).Send(sel("animationForKey:"), str("ember-p")) != 0 {
					sparks++
				}
			}
			if sparks != 8 {
				t.Errorf("cancel: %d sparks", sparks)
			}
			// Each card's ash outline shows when its burn ends.
			var ash []float64
			for i := range objc.Send[uint64](p.sharp.Send(sel("sublayers")), sel("count")) {
				if a := p.sharp.Send(sel("sublayers")).Send(sel("objectAtIndex:"), i).Send(sel("animationForKey:"), str("ash")); a != 0 && objc.Send[float64](a, sel("duration")) == .2 {
					ash = append(ash, get(a, "beginTime")-base)
				}
			}
			if len(ash) != 2 || math.Abs(ash[1]-(plan.starts[1]+burnLength).Seconds()) > 1e-6 {
				t.Errorf("cancel: ash outlines at %v", ash)
			}
		}
		// Reduce Motion: the end side at once, no turn, lift or burn.
		root = newLayer("CALayer", square(400))
		n.islandLayers(root, e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, true)
		p = partsOf(root)
		for i, l := range p.cards {
			_, to := sidesOf(c.kind, shown[i], 18, 24, 2)
			if l.Send(sel("animationKeys")) != 0 || l.Send(sel("contents")) != n.cardPicture(to) {
				t.Errorf("%s reduced: card %d moves or shows another side", c.kind, i)
			}
		}
		if p.shape.Send(sel("animationKeys")) != 0 || p.top.Send(sel("animationForKey:"), str("in")) == 0 {
			t.Errorf("%s reduced: the shape moves or the island does not fade", c.kind)
		}
	}
}

// A play of one card (O2) of every kind: one card of 36 × 48 pt (33 × 44 in
// the pill) in the head, no tile, no row, the island 90 (68) pt tall and
// never grown. A report turns in one group whose side swaps edge-on, ends
// unscaled at its place, its word shows when it has landed; a failure lands
// heavier and lights the edge. A deal flies in from inside the shape and its
// caller's badge follows; a cancel burns with four embers; a start swaps the
// waiting side for the face. Reduce Motion shows the end at once.
func TestIslandOneCard(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	get := func(a objc.ID, key string) float64 { return objc.Send[float64](a, sel(key)) }
	list := func(l objc.ID, key string) []objc.ID {
		var out []objc.ID
		a := l.Send(sel(key))
		for i := range objc.Send[uint64](a, sel("count")) {
			out = append(out, a.Send(sel("objectAtIndex:"), i))
		}
		return out
	}
	named := func(ls []objc.ID, name string) objc.ID {
		for _, l := range ls {
			if x := l.Send(sel("name")); x != 0 && goString(x) == name {
				return l
			}
		}
		return 0
	}
	caller := []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "orch"}}
	for _, c := range []struct {
		kind  string
		card  menubar.MotionCard
		word  string
		side  string
		heavy bool
	}{
		{menubar.MotionReport, menubar.MotionCard{Verdict: ownerview.VerdictGo}, " · GO", sideFace, false},
		{menubar.MotionReport, menubar.MotionCard{Verdict: ownerview.VerdictNogo}, " · NOGO", sideFace, true},
		{menubar.MotionReport, menubar.MotionCard{}, " · reported", sideFace, false},
		{menubar.MotionReport, menubar.MotionCard{Broken: true}, " · failed", sideFailed, true},
		{menubar.MotionDeal, menubar.MotionCard{}, "", sideFace, false},
		{menubar.MotionCancel, menubar.MotionCard{}, " · canceled", sideFace, false},
		{menubar.MotionStart, menubar.MotionCard{}, " · started", sideFace, false},
	} {
		c.card.Harness, c.card.Name, c.card.Title, c.card.Task = "codex", "Botein", "Fix the release notes", "a"
		e := menubar.MotionEvent{Kind: c.kind, Count: 1, Cards: []menubar.MotionCard{c.card}, Tasks: []string{"a"}, CallerKey: "/o", Callers: caller, Held: []menubar.MotionCard{{Harness: "codex", Task: "h"}}}
		if c.heavy {
			e.Rejected = 1
		}
		for _, pill := range []bool{false, true} {
			for _, reduce := range []bool{false, true} {
				name := fmt.Sprintf("%s%s pill %t reduce %t", c.kind, c.word, pill, reduce)
				s, l := islandScreen{band: 37, notch: 185, notchH: 37}, islandOne
				if pill {
					s, l = islandScreen{band: 30}, islandOnePill
				}
				n := &native{plugins: plugins}
				root := newLayer("CALayer", square(400))
				length := n.openedAndLeft(root, e, s, 2, reduce)
				p := partsOf(root)
				head := list(p.sharp, "sublayers")[0]
				in := list(head, "sublayers")
				card := named(in, "card")
				if card == 0 || objc.Send[rect](card, sel("frame")) != l.card || len(p.cards) != 0 {
					t.Fatalf("%s: the card's place", name)
				}
				_, to := sidesOf(c.kind, rowCard{MotionCard: c.card}, l.card.Size.W, l.card.Size.H, 2)
				if to.side != c.side || card.Send(sel("contents")) != n.cardPicture(to) {
					t.Errorf("%s: ends on %+v", name, to)
				}
				if top := list(p.top, "sublayers"); (len(top) == 3) != c.heavy {
					t.Errorf("%s: the edge", name)
				}
				if p.shape.Send(sel("animationForKey:"), str("grow")) != 0 {
					t.Errorf("%s: the island grows", name)
				}
				if (named(in, "badge") != 0) != (c.kind == menubar.MotionDeal) {
					t.Errorf("%s: the badge", name)
				}
				if c.word != "" && !slices.Contains(p.text, c.word) || !slices.Contains(p.text, c.card.Title) {
					t.Errorf("%s: text %q", name, p.text)
				}
				if hidden := objc.Send[bool](card, sel("isHidden")); hidden != (reduce && c.kind == menubar.MotionCancel) {
					t.Errorf("%s: hidden %t", name, hidden)
				}
				if reduce {
					for _, x := range in {
						if x.Send(sel("animationKeys")) != 0 {
							t.Errorf("%s: a layer moves", name)
						}
					}
					continue
				}
				if end := get(p.shape.Send(sel("animationForKey:"), str("close")), "beginTime") + get(p.shape.Send(sel("animationForKey:"), str("close")), "duration") - base; math.Abs(end-length.Seconds()) > 1e-6 {
					t.Errorf("%s: the shape ends at %.3f, the play at %.3f", name, end, length.Seconds())
				}
				key := map[string]string{menubar.MotionReport: "turn", menubar.MotionDeal: "deal", menubar.MotionStart: "lift"}[c.kind]
				if key == "" {
					if card.Send(sel("mask")).Send(sel("animationForKey:"), str("burn")) == 0 {
						t.Errorf("%s: no burn", name)
					}
					continue
				}
				a := card.Send(sel("animationForKey:"), str(key))
				if a == 0 {
					t.Fatalf("%s: does not move", name)
				}
				landed := get(a, "beginTime") + get(a, "duration")
				for _, part := range list(a, "animations") {
					values := list(part, "values")
					last := values[len(values)-1]
					switch goString(part.Send(sel("keyPath"))) {
					case "transform.scale.x", "transform.scale":
						if get(last, "doubleValue") != 1 {
							t.Errorf("%s: ends scaled", name)
						}
					case "transform.translation.y":
						if get(last, "doubleValue") != 0 {
							t.Errorf("%s: ends off its place", name)
						}
					case "position":
						if y := objc.Send[point](values[0], sel("pointValue")).Y - l.card.Size.H*oneFlyScale/2; y < 0 {
							t.Errorf("%s: flies in from outside the shape (%.1f)", name, y)
						}
					case "contents":
						if goString(part.Send(sel("calculationMode"))) != "discrete" {
							t.Errorf("%s: the side does not swap at once", name)
						}
					}
				}
				if c.kind == menubar.MotionReport {
					var word objc.ID
					for _, x := range in {
						if x.Send(sel("animationForKey:"), str("word")) != 0 {
							word = x.Send(sel("animationForKey:"), str("word"))
						}
					}
					if word == 0 || math.Abs(get(word, "beginTime")-landed) > 1e-6 {
						t.Errorf("%s: the word does not come with the landing", name)
					}
				}
			}
		}
	}
}

// R5 is the play's: with a NOGO in the sixth shown position or in the
// seventh (counted by "+1", not shown) the shape grows, the edge is drawn
// and the shown cards that passed dim; only a shown failed card rises. The
// same under Reduce Motion (the end at once).
func TestIslandFlareFromTheWholeBatch(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		t.Fatal(err)
	}
	var box func(objc.ID) rect
	purego.RegisterLibFunc(&box, cg, "CGPathGetBoundingBox")
	pathBox := func(p objc.ID) rect { return box(p) }
	for _, at := range []int{5, 6} {
		for _, reduce := range []bool{false, true} {
			e := menubar.MotionEvent{Kind: menubar.MotionReport, Count: 7, Rejected: 1, Passed: 6}
			for i := range 7 {
				c := menubar.MotionCard{Harness: "claude", Task: fmt.Sprint(i), Verdict: ownerview.VerdictGo}
				if i == at {
					c.Verdict = ownerview.VerdictNogo
				}
				e.Tasks = append(e.Tasks, c.Task)
				if i < menubar.MotionCards {
					e.Cards = append(e.Cards, c)
				}
			}
			n := &native{plugins: plugins}
			root := newLayer("CALayer", square(400))
			n.islandLayers(root, e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, reduce)
			p := partsOf(root)
			name := fmt.Sprintf("NOGO at %d, reduce %t", at+1, reduce)
			if objc.Send[uint64](p.top.Send(sel("sublayers")), sel("count")) != 3 {
				t.Errorf("%s: no edge", name)
			}
			if b := pathBox(p.shape.Send(sel("path"))); math.Abs(b.Size.H-(islandWide.h+islandFlareGrow)) > 1e-6 {
				t.Errorf("%s: the island is %.1f pt tall, not grown", name, b.Size.H)
			}
			if len(p.cards) != 6 {
				t.Fatalf("%s: %d cards", name, len(p.cards))
			}
			for i, l := range p.cards {
				o := objc.Send[float32](l, sel("opacity"))
				at3 := func(key string) float64 {
					return objc.Send[float64](l.Send(sel("valueForKeyPath:"), str(key)), sel("doubleValue"))
				}
				s, y := at3("transform.scale.y"), at3("transform.translation.y")
				failed := i == at
				if s != 1 || failed && (o != 1 || y != -3) || !failed && (math.Abs(float64(o)-islandFlareDim) > 1e-6 || y != 0) {
					t.Errorf("%s: card %d opacity %.2f scale %.2f rise %.2f", name, i, o, s, -y)
				}
			}
		}
	}
}

// A deal that arrives while the destination is
// full screen or unknown drops at the first tick, inside the merge
// window, so focus returning to a desktop 100 ms later plays nothing at
// 400 ms; the drop is logged with its reason.
func TestIslandBlockedInTheMergeWindow(t *testing.T) {
	t0 := time.Unix(500, 0)
	for _, c := range []struct {
		name, why string
		ds        *displays
	}{
		{"full screen", "full", &displays{focus: 1, full: map[uint32]bool{1: true}}},
		{"unknown", "unknown", &displays{focus: 0, full: map[uint32]bool{}}},
	} {
		n := islandNative(c.ds)
		n.queue.add(t0, oneDeal)
		s := n.motionStep(t0)
		if s.ok || len(n.queue.pending) != 0 {
			t.Fatalf("%s: first tick: ok %t, pending %d", c.name, s.ok, len(n.queue.pending))
		}
		if len(s.notes) != 1 || s.notes[0].outcome != outDrop || s.notes[0].reason != c.why {
			t.Fatalf("%s: notes %+v", c.name, s.notes)
		}
		c.ds.focus = 1
		c.ds.full[1] = false
		if n.motionStep(t0.Add(100*time.Millisecond)).ok || n.motionStep(t0.Add(400*time.Millisecond)).ok {
			t.Fatalf("%s: played after focus came back", c.name)
		}
	}
}

// footprint is this process's physical footprint (proc_pid_rusage).
func footprint(t *testing.T) uint64 {
	t.Helper()
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		t.Fatal(err)
	}
	var rusage func(pid int32, flavor int32, buf *[64]uint64) int32
	purego.RegisterLibFunc(&rusage, lib, "proc_pid_rusage")
	var info [64]uint64 // rusage_info_v0: a 16-byte uuid, then 64-bit counters
	if rusage(int32(os.Getpid()), 0, &info) != 0 {
		t.Fatal("proc_pid_rusage")
	}
	return info[2+7] // ri_phys_footprint
}

// Each full-motion play makes its snapshots (a report two) and gives them
// to its layers; when the layers go, the images go: over 120 plays with
// drained autorelease pools the footprint stays flat (a kept snapshot pair
// is about 1.2 MB a play, 120 MB in all).
func TestIslandSnapshotsDoNotStay(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	cards := []menubar.MotionCard{{Harness: "claude", Task: "a", Verdict: ownerview.VerdictGo}, {Harness: "codex", Task: "b", Verdict: ownerview.VerdictNogo}}
	report := menubar.MotionEvent{Kind: menubar.MotionReport, Count: 2, Rejected: 1, Passed: 1, Cards: cards}
	deal := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 2, Cards: cards, CallerKey: "/o", Callers: []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "orch"}}}
	play := func(times int) {
		for i := range times {
			pool := newObject("NSAutoreleasePool")
			root := newLayer("CALayer", square(400))
			e := deal
			if i%2 == 1 {
				e = report
			}
			n.islandLayers(root, e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, false)
			transaction(func() { root.Send(sel("setSublayers:"), objc.ID(0)) })
			// No run loop here: flush the implicit transaction as the event
			// loop does.
			cls("CATransaction").Send(sel("flush"))
			pool.Send(sel("drain"))
		}
	}
	play(20)
	before := footprint(t)
	play(120)
	if grew := int64(footprint(t)) - int64(before); grew > 24<<20 {
		t.Fatalf("120 plays kept %d MiB", grew>>20)
	}
}

// The island's images are keyed by what they draw: generic clients with
// open-ended names and one initial share one tile, one badge and one card
// side; the cache is bounded and releases what it drops (a layer keeps
// its own reference).
func TestIslandImagesBounded(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	if n.artOf("generic-1") != n.artOf("generic-2") || n.artOf("claude") != "claude" || n.artOf("") != n.artOf("?x") {
		t.Fatal("art keys")
	}
	for i := range 128 {
		h := fmt.Sprintf("generic-%d", i)
		n.tilePicture(tileLogo, h, 38, 2)
		n.badgePicture(h, 22, 2)
		face, _ := sidesOf(menubar.MotionDeal, rowCard{MotionCard: menubar.MotionCard{Harness: h}}, 18, 24, 2)
		n.cardPicture(face)
	}
	if n.cards.size() != 3 {
		t.Fatalf("%d images for one initial", n.cards.size())
	}
	released := 0
	c := imageCache{most: 4, release: func(objc.ID) { released++ }}
	for i := range 10 {
		c.get(fmt.Sprint(i), func() objc.ID { return objc.ID(i + 1) })
	}
	c.get("9", func() objc.ID { t.Fatal("the newest was drawn again"); return 0 })
	if c.size() != 4 || released != 6 {
		t.Fatalf("kept %d, released %d", c.size(), released)
	}
	redrawn := false
	c.get("0", func() objc.ID { redrawn = true; return 100 })
	if !redrawn || released != 7 {
		t.Fatal("an evicted image is not drawn again")
	}
	// Least recently used, not first in: a use keeps an image (A, B, A, C
	// at two keeps A and C).
	var gone []objc.ID
	lru := imageCache{most: 2, release: func(id objc.ID) { gone = append(gone, id) }}
	for i, k := range []string{"A", "B", "A", "C"} {
		lru.get(k, func() objc.ID { return objc.ID(i + 1) })
	}
	if !slices.Equal(gone, []objc.ID{2}) {
		t.Fatalf("released %v, want B only", gone)
	}
}

// A report's hold (R226) counts from its actual last motion: the cards'
// turns and, only when the tile's art changes, the tile's turn. A report
// whose tile stays still (no verdict, or a merge with a card without one)
// adds no tile turn, and its island holds the same 2.5 s after the cards.
func TestIslandReportHoldsFromTheLastMotion(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	report := func(task, v string) menubar.MotionEvent {
		e := menubar.MotionEvent{Kind: menubar.MotionReport, Count: 1, Tasks: []string{task}, CallerKey: "/o",
			Callers: []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "orch"}},
			Cards:   []menubar.MotionCard{{Harness: "codex", Task: task, Verdict: v}}}
		if v == ownerview.VerdictGo {
			e.Passed = 1
		}
		return e
	}
	merged := func(a, b menubar.MotionEvent) menubar.MotionEvent {
		var q motionQueue
		now := time.Now()
		q.add(now, a)
		q.add(now, b)
		if len(q.pending) != 1 {
			t.Fatalf("not merged: %d plays", len(q.pending))
		}
		return q.pending[0]
	}
	end := func(a objc.ID) float64 {
		return objc.Send[float64](a, sel("beginTime")) - base + objc.Send[float64](a, sel("duration"))
	}
	for _, c := range []struct {
		name  string
		e     menubar.MotionEvent
		cards int
		tile  bool
	}{
		{"GO and none merged", merged(report("a", ownerview.VerdictGo), report("b", ownerview.VerdictNone)), 2, false},
		{"no verdict merged", merged(report("a", ownerview.VerdictNone), report("b", ownerview.VerdictNone)), 2, false},
		{"two GOs merged", merged(report("a", ownerview.VerdictGo), report("b", ownerview.VerdictGo)), 2, true},
	} {
		root := newLayer("CALayer", square(400))
		n.openedAndLeft(root, c.e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, false)
		p := partsOf(root)
		if len(p.cards) != c.cards {
			t.Fatalf("%s: %d cards", c.name, len(p.cards))
		}
		last := 0.0
		for i, l := range p.cards {
			a := l.Send(sel("animationForKey:"), str("turn"))
			if a == 0 {
				t.Fatalf("%s: card %d does not turn", c.name, i)
			}
			last = max(last, end(a))
		}
		var tile objc.ID
		head := p.sharp.Send(sel("sublayers")).Send(sel("objectAtIndex:"), uint64(0))
		for i := range uint64(head.Send(sel("sublayers")).Send(sel("count"))) {
			if l := head.Send(sel("sublayers")).Send(sel("objectAtIndex:"), i); l.Send(sel("animationForKey:"), str("turn")) != 0 {
				tile = l
			}
		}
		if (tile != 0) != c.tile {
			t.Fatalf("%s: tile turns %v, want %v", c.name, tile != 0, c.tile)
		}
		if tile != 0 {
			last = max(last, end(tile.Send(sel("animationForKey:"), str("turn"))))
		}
		switch {
		case c.tile: // the star glints when it has turned up
			last += glintTime.Seconds()
		case c.e.Passed > 0: // no turn: the counts come after the cards
			last += (islandWordOut + islandWordIn).Seconds()
		}
		out := p.sharp.Send(sel("animationForKey:"), str("out-o"))
		if hold := objc.Send[float64](out, sel("beginTime")) - base - last; math.Abs(hold-playHold.Seconds()) > 1e-6 {
			t.Errorf("%s: holds %.3f s after the last motion", c.name, hold)
		}
	}
}

// The big card's marks, read back from renders at 8x at a few points away
// from antialiased edges (not a whole-image golden). Each colour is
// compared with a swatch drawn through the same bitmap path. A
// finalizer's rim is brand on the face and paper on the back, one point
// wide; the waiting side has none. The back's corners show the plain
// brand fill and an unbroken white frame (no star); its middle is the
// white star. A verdict band covers the lower star; the logo does not move.
func TestIslandCardRender(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	const scale = 8.0
	W, H := islandRow.card.W, islandRow.card.H
	type rgba [4]uint64
	pixels := func(img objc.ID, x0, y0, x1, y1 int) []rgba {
		rep := cls("NSBitmapImageRep").Send(sel("alloc")).Send(sel("initWithCGImage:"), img)
		defer rep.Send(sel("release"))
		var out []rgba
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				var p [5]uint64
				rep.Send(sel("getPixel:atX:y:"), unsafe.Pointer(&p[0]), int64(x), int64(y))
				out = append(out, rgba(p[:4]))
			}
		}
		return out
	}
	at := func(img objc.ID, x, y float64) rgba {
		return pixels(img, int(x*scale), int(y*scale), int(x*scale)+1, int(y*scale)+1)[0]
	}
	swatch := func(hex string, alpha float64) rgba {
		img := bitmap(1, 1, scale, func() {
			setColor(cardBrand, 1)
			cls("NSBezierPath").Send(sel("fillRect:"), rect{Size: size{W: 1, H: 1}})
			setColor(hex, alpha)
			cls("NSBezierPath").Send(sel("fillRect:"), rect{Size: size{W: 1, H: 1}})
		})
		defer cfRelease(img)
		return at(img, .5, .5)
	}
	near := func(a, b rgba) bool {
		for i := range a {
			if d := int(a[i]) - int(b[i]); d < -2 || d > 2 {
				return false
			}
		}
		return true
	}
	// The one card is the same drawing at its own size, never a scaled
	// bitmap: at half the scale it has the row card's very pixels.
	for _, k := range []cardImage{{side: sideFace, art: "codex", verdict: verdictNogo, finalizer: true}, {side: sideBack}, {side: sideWaiting, art: "claude"}, {side: sideFailed}} {
		small, large := k, k
		small.w, small.h, small.scale = W, H, scale
		large.w, large.h, large.scale = 2*W, 2*H, scale/2
		if !slices.Equal(pixels(n.cardPicture(small), 0, 0, int(W*scale), int(H*scale)), pixels(n.cardPicture(large), 0, 0, int(W*scale), int(H*scale))) {
			t.Errorf("%s: the large card is another drawing", k.side)
		}
	}
	card := func(side, verdict string, finalizer bool) objc.ID {
		return n.cardPicture(cardImage{side: side, art: n.artOf("claude"), verdict: verdict, finalizer: finalizer, w: W, h: H, scale: scale})
	}
	paper, brand, white := swatch(cardPaper, 1), swatch(cardBrand, 1), swatch("#ffffff", 1)
	frame := swatch("#ffffff", .6)
	check := func(name string, img objc.ID, x, y float64, want rgba) {
		if got := at(img, x, y); !near(got, want) {
			t.Errorf("%s at (%.2f, %.2f): %v, want %v", name, x, y, got, want)
		}
	}
	// The rim: one point wide, in the outer edge's middle.
	check("finalizer face rim", card(sideFace, verdictNone, true), .5, H/2, brand)
	check("plain face edge", card(sideFace, verdictNone, false), .5, H/2, paper)
	check("finalizer face inside the rim", card(sideFace, verdictNone, true), 1.5, H/2, paper)
	check("finalizer back rim", card(sideBack, verdictNone, true), .5, H/2, paper)
	check("plain back edge", card(sideBack, verdictNone, false), .5, H/2, brand)
	all := func(img objc.ID) []rgba { return pixels(img, 0, 0, int(W*scale), int(H*scale)) }
	if !slices.Equal(all(card(sideWaiting, verdictNone, true)), all(card(sideWaiting, verdictNone, false))) {
		t.Error("the waiting side of a finalizer differs from a plain one")
	}
	// The back's corners: a star bar's middle would be 1 pt from the
	// corner point; the frame runs on through where an index gap would be.
	for _, b := range []objc.ID{card(sideBack, verdictNone, false), card(sideBack, verdictNone, true)} {
		check("back corner", b, frameInset-.92, frameInset-.38, brand)
		check("back corner", b, W-frameInset+.92, H-frameInset+.38, brand)
		for _, p := range [][2]float64{{4.5, frameInset}, {frameInset, 4.5}, {W - 4.5, H - frameInset}, {W - frameInset, H - 4.5}, {W / 2, frameInset}} {
			check("back frame", b, p[0], p[1], frame)
		}
		check("back star", b, W/2, H/2, white)
	}
	// The failed side: `fail` with a cross in ink, no star, no logo.
	fail, ink := swatch(cardNogo, 1), swatch(cardInk, 1)
	broken := card(sideFailed, verdictNone, false)
	check("failed ground", broken, W/2, 5, fail)
	check("failed corner", broken, frameInset-.92, frameInset-.38, fail)
	for _, p := range [][2]float64{{W / 2, H / 2}, {W/2 - 3, H/2 - 3}, {W/2 + 3, H/2 - 3}, {W/2 - 3, H/2 + 3}, {W/2 + 3, H/2 + 3}} {
		check("failed cross", broken, p[0], p[1], ink)
	}
	check("failed finalizer rim", card(sideFailed, verdictNone, true), .5, H/2, paper)
	// The band covers the lower star (the upper one when reversed).
	check("GO band over the star", card(sideFace, verdictGo, false), W-frameInset, H-frameInset, swatch(cardGo, 1))
	check("NOGO band over the star", card(sideFace, verdictNogo, false), frameInset, frameInset, swatch(cardNogo, 1))
	// The logo's box is the same on a plain and a GO face.
	box := func(img objc.ID) []rgba {
		lg := math.Min(W, H) * .5 * scale
		cx, cy := W/2*scale, H/2*scale
		return pixels(img, int(cx-lg/2), int(cy-lg/2), int(cx+lg/2), int(cy+lg/2))
	}
	if !slices.Equal(box(card(sideFace, verdictNone, false)), box(card(sideFace, verdictGo, false))) {
		t.Error("the logo moves on a verdict face")
	}
}

// An occluded item is no full-screen signal (macOS can occlude it while
// nothing is full screen): with an open
// destination its play runs in the island, in Island and in Strip mode;
// on a full-screen or unknown destination it drops with the
// destination's reason.
func TestIslandOccludedItemPlays(t *testing.T) {
	t0 := time.Unix(500, 0)
	for _, mode := range []string{"island", "strip"} {
		for _, c := range []struct {
			why string
			ds  *displays
		}{
			{"", &displays{focus: 1}},
			{"full", &displays{focus: 1, full: map[uint32]bool{1: true}}},
			{"unknown", &displays{}},
		} {
			n := islandNative(c.ds)
			n.model.Settings.MenuBarMotion = mode
			n.look = look{inBar: true, occluded: true}
			n.queue.add(t0, oneDeal)
			s := n.motionStep(t0.Add(500 * time.Millisecond))
			if c.why == "" {
				if !s.ok || s.route != routeIsland || len(s.notes) != 0 {
					t.Errorf("%s, open: ok %t route %q notes %+v", mode, s.ok, s.route, s.notes)
				}
				continue
			}
			if s.ok || len(n.queue.pending) != 0 || len(s.notes) != 1 || s.notes[0].outcome != outDrop || s.notes[0].reason != c.why {
				t.Errorf("%s, %s: ok %t pending %d notes %+v", mode, c.why, s.ok, len(n.queue.pending), s.notes)
			}
		}
	}
}

// A play running in the island goes on when the item becomes occluded: in
// Island from a drawn or a parked item, in Strip from a parked one (a
// strip itself ends: its item is no longer drawn, so its route changed).
func TestIslandPlayOutlivesOcclusion(t *testing.T) {
	t0 := time.Unix(500, 0)
	for _, c := range []struct {
		mode, route string
		before      look
		ends        bool
	}{
		{"island", routeIsland, look{inBar: true}, false},
		{"island", routeIsland, look{}, false},
		{"strip", routeIsland, look{}, false},
		{"strip", routeStrip, look{inBar: true}, true},
	} {
		ds := &displays{focus: 1}
		n := islandNative(ds)
		n.model.Settings.MenuBarMotion = c.mode
		n.look = c.before
		n.played = n.gate()
		n.queue.playing = true
		n.play = motionPlay{until: t0.Add(5 * time.Second), kind: menubar.MotionDeal, route: c.route, strip: c.route == routeStrip, dest: ds.where(), event: oneDeal}
		n.look.occluded = true
		s := n.motionStep(t0.Add(time.Second))
		if s.end != c.ends || (c.ends && s.notes[0].reason != "route") {
			t.Errorf("%s %s from %+v: end %t notes %+v", c.mode, c.route, c.before, s.end, s.notes)
		}
	}
}

// size is how many images are kept.
func (c *imageCache) size() int { return len(c.images) }
