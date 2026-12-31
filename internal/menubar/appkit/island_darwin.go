//go:build darwin

package appkit

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"structs"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/ebitengine/purego/objc"
)

// edgeInsets is NSEdgeInsets.
type edgeInsets struct {
	_                        structs.HostLayout
	Top, Left, Bottom, Right float64
}

// screenOf is a screen's geometry for the island: on a notch display the
// band is at least the notch's height.
func screenOf(screen objc.ID) islandScreen {
	s := islandScreen{display: displayOf(screen), frame: objc.Send[rect](screen, sel("frame")), scale: objc.Send[float64](screen, sel("backingScaleFactor"))}
	vis := objc.Send[rect](screen, sel("visibleFrame"))
	s.band = math.Max(0, s.frame.Origin.Y+s.frame.Size.H-(vis.Origin.Y+vis.Size.H))
	s.notchX, s.notch, s.notchH = notchOf(screen)
	if s.notch > 0 {
		s.band = math.Max(s.band, s.notchH)
	}
	return s
}

// displayOf is a screen's display identity (NSScreenNumber).
func displayOf(screen objc.ID) uint32 {
	number := screen.Send(sel("deviceDescription")).Send(sel("objectForKey:"), str("NSScreenNumber"))
	if number == 0 {
		return 0
	}
	return objc.Send[uint32](number, sel("unsignedIntValue"))
}

// notchOf is a screen's notch from its documented geometry: the safe area's
// top inset is its height, the gap between the auxiliary top areas its
// width. Zero without a notch.
func notchOf(screen objc.ID) (x, w, h float64) {
	if !objc.Send[bool](screen, sel("respondsToSelector:"), sel("auxiliaryTopLeftArea")) {
		return 0, 0, 0
	}
	inset := objc.Send[edgeInsets](screen, sel("safeAreaInsets"))
	left := objc.Send[rect](screen, sel("auxiliaryTopLeftArea"))
	right := objc.Send[rect](screen, sel("auxiliaryTopRightArea"))
	if inset.Top <= 0 || left.Size.W <= 0 || right.Size.W <= 0 {
		return 0, 0, 0
	}
	x = left.Origin.X + left.Size.W
	w = right.Origin.X - x
	if w <= 0 {
		return 0, 0, 0
	}
	return x, w, inset.Top
}

// notchRects are the notches of every screen, in screen coordinates (the
// band at the top of the screen between the auxiliary areas), for
// itemInBar.
func notchRects() []rect {
	list := cls("NSScreen").Send(sel("screens"))
	var out []rect
	for i := range objc.Send[uint64](list, sel("count")) {
		screen := list.Send(sel("objectAtIndex:"), i)
		x, w, h := notchOf(screen)
		if w <= 0 {
			continue
		}
		f := objc.Send[rect](screen, sel("frame"))
		out = append(out, rect{Origin: point{X: x, Y: f.Origin.Y + f.Size.H - h}, Size: size{W: w, H: h}})
	}
	return out
}

// where resolves the destination, fresh: the main screen (where the
// keyboard focus and the active menu bar are), its identity, geometry
// and full-screen state, by that display's sentinel.
func (n *native) where() islandDest {
	if n.destOf != nil {
		return n.destOf()
	}
	screen := cls("NSScreen").Send(sel("mainScreen"))
	if screen == 0 {
		return islandDest{}
	}
	s := screenOf(screen)
	d := islandDest{display: s.display, screen: s, known: true, sentinel: n.sentinel(s.display)}
	d.full = d.sentinel != sentinelVisible
	return d
}

// What a display's sentinel says.
const (
	sentinelVisible  = "visible"
	sentinelOccluded = "occluded"
	sentinelMissing  = "missing"
)

// sentinel is the evidence that something covers display: a clear 1 × 1 pt
// window in its lower left corner at the status level, with the island's
// collection behavior (all spaces, not over a full-screen app). The system
// keeps such a window off a full-screen space, also while the menu bar stays
// drawn; a screen saver (level 1000) is above its level, and covers it if its
// window is opaque (not tested with a real one). Occluded or missing counts as covered: absent evidence shows nothing.
func (n *native) sentinel(display uint32) string {
	if n.sentinelOf != nil {
		return n.sentinelOf(display)
	}
	switch w := n.sentinels[display]; {
	case w == 0:
		return sentinelMissing
	case uint64(w.Send(sel("occlusionState")))&2 == 0:
		return sentinelOccluded
	}
	return sentinelVisible
}

// syncSentinels keeps one sentinel on each screen while on (the setting is
// not Off), each in its screen's lower left corner; a sentinel whose
// screen went, and every sentinel while off, is ordered out (kept for a
// screen that comes back). Sampled with the icon.
func (n *native) syncSentinels(on bool) {
	if n.sentinels == nil {
		n.sentinels = map[uint32]objc.ID{}
	}
	live := map[uint32]bool{}
	if on {
		list := cls("NSScreen").Send(sel("screens"))
		for i := range objc.Send[uint64](list, sel("count")) {
			screen := list.Send(sel("objectAtIndex:"), i)
			id := displayOf(screen)
			live[id] = true
			w := n.sentinels[id]
			if w == 0 {
				w = n.newSentinel()
				n.sentinels[id] = w
			}
			if f := objc.Send[rect](screen, sel("frame")); objc.Send[rect](w, sel("frame")).Origin != f.Origin {
				w.Send(sel("setFrameOrigin:"), f.Origin)
			}
			if !objc.Send[bool](w, sel("isVisible")) {
				w.Send(sel("orderFrontRegardless"))
			}
		}
	}
	for id, w := range n.sentinels {
		if !live[id] && objc.Send[bool](w, sel("isVisible")) {
			w.Send(sel("orderOut:"), objc.ID(0))
		}
	}
}

// newSentinel is one screen's sentinel (sentinel).
func (n *native) newSentinel() objc.ID {
	w := n.newPanel(panelSentinel, rect{Size: size{W: 1, H: 1}}, islandStatusLevel)
	w.Send(sel("orderFrontRegardless"))
	return w
}

// panelUse is what a window of newPanel is for.
type panelUse string

const (
	panelSentinel panelUse = "sentinel"
	panelIsland   panelUse = "island"
	panelEar      panelUse = "ear"    // takes the click on the ear
	panelAnchor   panelUse = "anchor" // the popover hangs from it
	panelGuide    panelUse = "guide"  // stands at System Settings (guide)
)

// newPanel is a clear window at level, not shown yet: borderless and
// non-activating, without shadow or animation, on all spaces. It takes no mouse
// events, but the ear's takes them where it is drawn: AppKit's way for a clear
// window until ignoresMouseEvents is set, to true or to false, which then holds
// for the whole window (measured).
func (n *native) newPanel(use panelUse, frame rect, level int64) objc.ID {
	var w objc.ID
	if n.panelOf != nil {
		w = n.panelOf(use)
	} else {
		w = cls("NSPanel").Send(sel("alloc")).Send(sel("initWithContentRect:styleMask:backing:defer:"), frame, uint64(1<<7), uint64(2), false)
	}
	w.Send(sel("setReleasedWhenClosed:"), false)
	w.Send(sel("setLevel:"), level)
	w.Send(sel("setOpaque:"), false)
	w.Send(sel("setBackgroundColor:"), cls("NSColor").Send(sel("clearColor")))
	w.Send(sel("setHasShadow:"), false)
	if use != panelEar {
		w.Send(sel("setIgnoresMouseEvents:"), true)
	}
	w.Send(sel("setHidesOnDeactivate:"), false)
	w.Send(sel("setAnimationBehavior:"), int64(2)) // none
	w.Send(sel("setCollectionBehavior:"), uint64(islandSpaces))
	return w
}

// islandSpaces is the island's and the sentinels' collection behavior:
// canJoinAllSpaces | stationary | ignoresCycle, not over full-screen apps
// (no fullScreenAuxiliary).
const islandSpaces = 1 | 16 | 64

// The island's window (islandWindowW wide): tall enough for the open body, a failure's flare and the
// overshoot.
const (
	islandOvershoot  = 16.0
	islandBlurRadius = 8.0
)

// islandWindow puts the island's window at its place on screen s, made once,
// and returns its layer and scale. Its size fits every play, so plays can
// follow each other in it.
func (n *native) islandWindow(s islandScreen) (root objc.ID, scale float64) {
	if n.rootOf != nil {
		return n.rootOf(s)
	}
	frame := s.onScreen(rect{Size: size{W: islandWindowW, H: islandWindowH(s)}})
	if n.island == 0 {
		n.island = n.newPanel(panelIsland, frame, islandLevel(n.open.Load()))
		n.island.Send(sel("contentView")).Send(sel("setWantsLayer:"), true)
	}
	n.island.Send(sel("setFrame:display:"), frame, true)
	return n.island.Send(sel("contentView")).Send(sel("layer")), s.pixels()
}

// levelIsland sets the level of the island and of the ear's window
// (islandLevel).
func (n *native) levelIsland(popover bool) {
	for _, w := range []objc.ID{n.island, n.earWindow} {
		if w != 0 {
			w.Send(sel("setLevel:"), islandLevel(popover))
		}
	}
}

// frontIsland shows w, the island or the ear's window, in front of its level,
// but behind the open popover.
func (n *native) frontIsland(w objc.ID) {
	if n.open.Load() {
		if pop := n.web.Send(sel("window")); pop != 0 {
			w.Send(sel("orderWindow:relativeTo:"), int64(-1), int64(pop.Send(sel("windowNumber"))))
			return
		}
	}
	w.Send(sel("orderFrontRegardless"))
}

// islandWindowH is the window's height on screen s.
func islandWindowH(s islandScreen) float64 {
	_, open, _ := islandShapes(0, s.notch, s.notchH, s.band, false)
	return open.top + open.h + islandFlareGrow + islandOvershoot
}

// islandRowOf is e's row fitted once to layout l: the timing counts the
// play's own cards it shows (not the held cards nor those "+N" counts),
// and the same row is drawn.
func islandRowOf(e menubar.MotionEvent, l islandLayout) (row miniRow, cards []rowCard, own int) {
	row = islandRow.fit(e, l.w-2*l.rowX, miniRow.width)
	cards, _, _ = row.cards(e)
	for _, c := range cards {
		if !c.held {
			own++
		}
	}
	return row, cards, own
}

// islandContent is the content layer at body: the head (the tile and the
// lines) and the row with its play.
func (n *native) islandContent(sc *islandScene, body rect) objc.ID {
	sharp := newLayer("CALayer", body)
	head := newLayer("CALayer", rect{Size: body.Size})
	head.Send(sel("setName:"), str("head"))
	l, e := sc.l, sc.e
	if sc.one {
		n.islandHero(sc, sharp, head)
		n.islandText(sc, head)
		sharp.Send(sel("insertSublayer:atIndex:"), head, uint32(0))
		return sharp
	}
	from, to, harness := sc.tileArt.from, sc.tileArt.to, sc.tileArt.harness
	sc.tile = newLayer("CALayer", rect{Origin: point{X: l.tileX, Y: l.tileY}, Size: size{W: l.tile, H: l.tile}})
	sc.tile.Send(sel("setContentsScale:"), sc.scale)
	sc.tile.Send(sel("setContents:"), n.tilePicture(to, harness, l.tile, sc.scale))
	head.Send(sel("addSublayer:"), sc.tile)
	if b := badgeOf(e); b != "" {
		side := l.tile * islandBadge
		over := l.tile - side + islandBadgeOut
		badge := n.badgeLayer(b, side, point{X: l.tileX + over, Y: l.tileY + over}, sc.scale)
		head.Send(sel("addSublayer:"), badge)
		if sc.prev != nil && badgeOf(sc.prev.e) != b && !sc.reduce {
			// A caller that joined: its badge comes with its cards.
			in := keyframes("opacity", numbers(0, 1), []float64{0, 1}, islandWordIn.Seconds(), 0, easeOut())
			in.Send(sel("setBeginTime:"), sc.start)
			badge.Send(sel("addAnimation:forKey:"), in, str("in"))
		}
	}
	n.islandText(sc, head)
	sharp.Send(sel("addSublayer:"), head)
	n.islandRow(sc, sharp)
	if sc.tileArt.turns() && !sc.reduce {
		a := turnGroup(sc.at(sc.plan.tileTurn), n.tilePicture(from, harness, l.tile, sc.scale), n.tilePicture(to, harness, l.tile, sc.scale))
		sc.tile.Send(sel("addAnimation:forKey:"), a, str("turn"))
		show := func(art string) func() {
			return func() { sc.tile.Send(sel("setContents:"), n.tilePicture(art, harness, l.tile, sc.scale)) }
		}
		sc.shot(show(from), show(to))
		if to == tileGo {
			n.tileGlints(sc)
		}
	}
	if e.Kind == menubar.MotionDeal && !sc.reduce {
		for i, st := range sc.plan.starts {
			p := keyframes("transform.scale", numbers(.92, 1), []float64{0, 1}, islandTilePulse.Seconds(), 0, easeOut())
			p.Send(sel("setBeginTime:"), sc.at(st))
			sc.tile.Send(sel("addAnimation:forKey:"), p, str("pulse"+strconv.Itoa(i)))
		}
	}
	return sharp
}

// badgeLayer is a caller's badge of side side at at (its chip's top left;
// the black ring stands around it).
func (n *native) badgeLayer(harness string, side float64, at point, scale float64) objc.ID {
	b := newLayer("CALayer", rect{Origin: point{X: at.X - islandBadgeRing, Y: at.Y - islandBadgeRing}, Size: size{W: side + 2*islandBadgeRing, H: side + 2*islandBadgeRing}})
	b.Send(sel("setName:"), str("badge"))
	b.Send(sel("setContentsScale:"), scale)
	b.Send(sel("setContents:"), n.badgePicture(harness, side, scale))
	return b
}

// tileGlints lets the tile's star, once it has turned up for an all-GO
// batch, catch the light: the star in brand swells and fades over it and a
// sheen crosses the tile, once.
func (n *native) tileGlints(sc *islandScene) {
	side := sc.l.tile
	begin := sc.at(sc.plan.tileTurn + turnLength)
	glint := newLayer("CALayer", square(side))
	glint.Send(sel("setContentsScale:"), sc.scale)
	glint.Send(sel("setContents:"), n.tilePicture(tileGlint, "", side, sc.scale))
	glint.Send(sel("setOpacity:"), float32(0))
	show := keyframes("opacity", numbers(0, 1, 1, 0), []float64{0, .25, .55, 1}, glintTime.Seconds(), 0)
	swell := keyframes("transform.scale", numbers(1, glintSwell, 1, 1), []float64{0, .17, .55, 1}, glintTime.Seconds(), 0, easeOut(), easeOut(), linear())
	for key, a := range map[string]objc.ID{"glint-o": show, "glint-s": swell} {
		a.Send(sel("setBeginTime:"), begin)
		glint.Send(sel("addAnimation:forKey:"), a, str(key))
	}
	sc.tile.Send(sel("addSublayer:"), glint)
	sc.tile.Send(sel("addSublayer:"), sheen(miniRow{card: extent{W: side, H: side}, radius: side * tileRound}, begin, lightTime.Seconds()))
}

// islandWords is e's text in layout l, measured as it is drawn.
func islandWords(e menubar.MotionEvent, l islandLayout) islandText {
	return islandLines(e, l, nameWidth, subWidth)
}

func nameWidth(s string) float64 { return textWidth(s, islandNamePt, islandNameWeight) }
func subWidth(s string) float64  { return textWidth(s, islandSubPt, islandSubWeight) }

// islandText adds the words (sc.text) to head: the first line's runs
// beside the tile or the one card (on its middle when it is the only
// line), the second line, the count at the right. A first line wider than
// its room is set smaller. What tells a report's end comes in when the cards
// have landed (sc.plan.word): one card's word, or the counts of a row, in
// the place of the untold line. Only what differs changes: the runs that a
// line starts with as the one before it stand still.
func (n *native) islandText(sc *islandScene, head objc.ID) {
	l, p, t := sc.l, sc.p, sc.text
	add := func(parent objc.ID, s string, x, y, pt, weight float64, color string) (objc.ID, float64) {
		w := textWidth(s, pt, weight) + 2
		layer := newLayer("CATextLayer", rect{Origin: point{X: x, Y: y}, Size: size{W: w, H: pt + 4}})
		layer.Send(sel("setString:"), str(s))
		layer.Send(sel("setFont:"), cls("NSFont").Send(sel("monospacedSystemFontOfSize:weight:"), pt, weight))
		layer.Send(sel("setFontSize:"), pt)
		layer.Send(sel("setForegroundColor:"), cgColor(color))
		layer.Send(sel("setContentsScale:"), sc.scale)
		parent.Send(sel("addSublayer:"), layer)
		return layer, w - 2
	}
	fade := func(layer objc.ID, key string, from, to, begin float64, d time.Duration, curve objc.ID, fill string) {
		a := keyframes("opacity", numbers(from, to), []float64{0, 1}, d.Seconds(), 0, curve)
		a.Send(sel("setBeginTime:"), begin)
		a.Send(sel("setFillMode:"), str(fill))
		a.Send(sel("setRemovedOnCompletion:"), fill != "both")
		layer.Send(sel("addAnimation:forKey:"), a, str(key))
	}
	// Words that a join changes: new ones fade in, one in the place of
	// another starts dim, never blank.
	change := func(layer objc.ID, same, replaces bool) {
		if sc.prev == nil || sc.reduce || same {
			return
		}
		from := 0.
		if replaces {
			from = .3
		}
		fade(layer, "change", from, 1, sc.start, islandWordIn, easeOut(), "backwards")
	}
	y := l.line1Y
	switch {
	case t.l2 == "" && sc.one:
		y = l.card.Origin.Y + l.card.Size.H/2 - 8
	case t.l2 == "":
		y = math.Max(l.line1Y+2, l.tileY+l.tile/2-8)
	}
	tones := map[string]string{toneText: p.text, toneDim: p.text2, toneLive: p.live, toneFail: p.fail, toneNeed: p.badge}
	ptOf := func(t islandText) float64 {
		if room, w := l.w-l.lineX-math.Max(l.lineR, l.countR), nameWidth(t.line()); w > room {
			return islandNamePt * room / w
		}
		return islandNamePt
	}
	// same is how many runs b starts with as a: they stand at one place.
	same := func(a, b islandText) int {
		if ptOf(a) != ptOf(b) {
			return 0
		}
		return sameRuns(a.l1, b.l1)
	}
	// line draws t's runs, each on the layer that parent gives.
	line := func(t islandText, parent func(i int) objc.ID, each func(i int, layer objc.ID)) {
		x, pt := l.lineX, ptOf(t)
		for i, run := range t.l1 {
			on := parent(i)
			if on == 0 {
				x += textWidth(run.s, pt, islandNameWeight)
				continue
			}
			layer, w := add(on, run.s, x, y+islandNamePt-pt, pt, islandNameWeight, tones[run.tone])
			x += w
			each(i, layer)
		}
	}
	first, stays := t, len(t.l1)
	if sc.plan.word > 0 && !sc.one {
		first, stays = sc.untold, same(sc.untold, t)
	}
	kept, had, was := len(first.l1), 0, islandText{}
	if sc.prev != nil {
		was = sc.prev.text
		kept, had = same(was, first), len(was.l1)
	}
	// late is a word that takes another's place then.
	late := func(layer objc.ID) {
		fade(layer, "word", 0, 1, sc.at(sc.plan.word), islandWordIn, easeOut(), "backwards")
		sc.shot(func() { layer.Send(sel("setHidden:"), true) }, func() { layer.Send(sel("setHidden:"), false) })
	}
	line(t, func(int) objc.ID { return head }, func(i int, layer objc.ID) {
		if (i < stays && !t.l1[i].late) || sc.reduce {
			change(layer, i < kept, i < had)
			return
		}
		late(layer)
	})
	// small draws s, what of it needs the owner in gold.
	small := func(parent objc.ID, s, need string, x, y float64, color string) (out []objc.ID) {
		if s == "" {
			return nil
		}
		if rest, ok := strings.CutPrefix(s, need); ok && need != "" {
			layer, w := add(parent, need, x, y, islandSubPt, islandSubWeight, tones[toneNeed])
			if s, x, out = rest, x+w, append(out, layer); s == "" {
				return out
			}
		}
		layer, _ := add(parent, s, x, y, islandSubPt, islandSubWeight, color)
		return append(out, layer)
	}
	second := func(parent objc.ID, t islandText) (l2, count []objc.ID) {
		tone := t.tone2
		if tone == "" {
			tone = toneDim
		}
		l2 = small(parent, t.l2, t.need, l.lineX, l.line2Y, tones[tone])
		return l2, small(parent, t.count, t.need, l.w-l.countR-subWidth(t.count), l.countY, p.text3)
	}
	if stays < len(first.l1) {
		// The rest of the untold line on a layer of its own, gone when the
		// counts come.
		until := newLayer("CALayer", objc.Send[rect](head, sel("bounds")))
		until.Send(sel("setName:"), str("untold"))
		head.Send(sel("addSublayer:"), until)
		line(first, func(i int) objc.ID {
			if i < stays {
				return 0
			}
			return until
		}, func(i int, layer objc.ID) { change(layer, i < kept, i < had) })
		// It holds its end as long as the scene's layers live: a frame that
		// comes after the whole fade must not show its start again.
		fade(until, "word", 1, 0, sc.at(sc.plan.word-islandWordOut), islandWordOut, easeIn(), "both")
		show := func(o float32) func() { return func() { until.Send(sel("setOpacity:"), o) } }
		show(0)()
		sc.shot(show(1), show(0))
	}
	l2, count := second(head, t)
	for _, w := range []struct {
		layers   []objc.ID
		same, in bool
	}{{l2, was.l2 == t.l2 && was.tone2 == t.tone2, was.l2 != ""}, {count, was.count == t.count, was.count != ""}} {
		for _, layer := range w.layers {
			change(layer, w.same, w.in)
		}
	}
}

// turnGroup is a card's (or the tile's) turn beginning at begin on the
// layer clock: its width closes to edge-on (46 %, ease-in) and opens past
// full (ease-out), and its contents swap from one side to the other as a
// discrete keyframe in the same group at edge-on, never a timer (the
// canvas's bug: a timer drew the new side 31 % open).
func turnGroup(begin float64, from, to objc.ID) objc.ID {
	d := turnLength.Seconds()
	turn := keyframes("transform.scale.x", numbers(1, .05, 1.06, 1), []float64{0, .46, .46 + .54*.72, 1}, d, 0, easeIn(), easeOut(), easeOut())
	face := discrete("contents", []objc.ID{from, to}, []float64{0, .46, 1}, d, 0)
	g := cls("CAAnimationGroup").Send(sel("animation"))
	g.Send(sel("setAnimations:"), array([]objc.ID{turn, face}))
	g.Send(sel("setDuration:"), d)
	g.Send(sel("setBeginTime:"), begin)
	g.Send(sel("setFillMode:"), str("backwards"))
	return g
}

// islandRow adds the row's cards to parent with their play: a deal flies
// each card from the tile into a gentle fan; two or more reports turn
// from their backs to their faces as one wave (waveOf), a light running
// along the row when all are GO; a cancel burns each, its embers
// drifting down and settling as ash; a start lifts each from the waiting
// row on an arc into the hand, and the cards still waiting close up. In a
// row that others join, the cards that have played stand as they ended and
// glide to their new places; only the new ones play.
func (n *native) islandRow(sc *islandScene, parent objc.ID) {
	r, l, e := sc.row, sc.l, sc.e
	cw, ch := r.card.W, r.card.H
	var waiting []int // cards in the waiting row, in order
	for i, c := range sc.cards {
		if e.Kind == menubar.MotionStart && (c.waits(e.Kind) || !c.held) {
			waiting = append(waiting, i)
		}
	}
	spots := r.waitingSpots(len(waiting), l.w-2*l.rowX)
	spotOf := map[int]point{}
	for j, i := range waiting {
		spotOf[i] = spots[j]
	}
	stay := 0
	for _, i := range waiting {
		if sc.cards[i].held {
			stay++
		}
	}
	// New cards that join a row in place (not dealt from the tile) fade in
	// together, on a layer of their own: their own opacity is the flare's.
	fresh := parent
	if sc.prev != nil && !sc.reduce && e.Kind != menubar.MotionDeal {
		fresh = newLayer("CALayer", objc.Send[rect](parent, sel("bounds")))
		in := keyframes("opacity", numbers(0, 1), []float64{0, 1}, turnLift.Seconds(), 0, easeOut())
		in.Send(sel("setBeginTime:"), sc.start)
		fresh.Send(sel("addAnimation:forKey:"), in, str("in"))
		parent.Send(sel("addSublayer:"), fresh)
	}
	k := 0 // the play's own cards, for their starts
	stayed := 0
	tile := point{X: l.tileX + l.tile/2 - l.rowX, Y: l.tileY + l.tile/2 - l.rowY}
	for i, c := range sc.cards {
		from, to := sidesOf(e.Kind, c, cw, ch, sc.scale)
		at := sc.places[i]
		pivot := at.pivotOf()
		anchor := func(center point, s float64) point {
			return point{X: l.rowX + center.X, Y: l.rowY + center.Y + (pivot-.5)*ch*s}
		}
		home := point{X: at.x + cw/2, Y: at.y + ch/2}
		layer := newLayer("CALayer", rect{Size: size{W: cw, H: ch}})
		layer.Send(sel("setAnchorPoint:"), point{X: .5, Y: pivot})
		layer.Send(sel("setContentsScale:"), sc.scale)
		layer.Send(sel("setContents:"), n.cardPicture(to))
		sc.layers = append(sc.layers, layer)
		played := sc.played(c)
		approval, there := e.Kind == menubar.MotionApproval, false
		if approval && sc.prev != nil {
			// A card that stood here goes on; one that was dragged down comes
			// again.
			if i := slices.IndexFunc(sc.prev.cards, func(p rowCard) bool { return p.Task == c.Task }); i >= 0 {
				there = played || sc.prev.cards[i].Bond != menubar.BondRejected
			}
		}
		if c.held || played || there {
			parent.Send(sel("addSublayer:"), layer)
		} else {
			fresh.Send(sel("addSublayer:"), layer)
		}
		if !sc.inHand[i] {
			// A card that stays waiting: small, at its spot; after the
			// lifts it closes up to the right.
			spot := spotOf[i]
			final := spots[len(spots)-stay+stayed]
			stayed++
			layer.Send(sel("setPosition:"), anchor(final, islandWaitScale))
			setKey(layer, "transform.scale", islandWaitScale)
			if !sc.reduce && final != spot {
				a := keyframes("position", array([]objc.ID{pointValue(anchor(spot, islandWaitScale)), pointValue(anchor(final, islandWaitScale))}), []float64{0, 1}, islandPack.Seconds(), 0, easeOut())
				a.Send(sel("setBeginTime:"), sc.at(sc.plan.pack))
				a.Send(sel("setFillMode:"), str("backwards"))
				layer.Send(sel("addAnimation:forKey:"), a, str("pack"))
			}
			continue
		}
		layer.Send(sel("setPosition:"), anchor(home, 1))
		if at.rot != 0 {
			setKey(layer, "transform.rotation.z", at.rot)
		}
		sc.stood(c, anchor(home, 1), at.rot, k)
		if c.held || played || there {
			sc.glide(layer, c)
		}
		if approval {
			layer.Send(sel("setContents:"), objc.ID(0))
			kk := k
			if !played {
				k++
			}
			n.bond(sc, layer, c, kk)
			continue
		}
		if c.held {
			layer.Send(sel("setOpacity:"), float32(.55))
			continue
		}
		if e.Kind == menubar.MotionReport && sc.plan.light > 0 {
			layer.Send(sel("addSublayer:"), sheen(r, sc.at(sc.plan.light+time.Duration(at.x*float64(lightPt))), lightTime.Seconds()))
		}
		if played {
			switch e.Kind {
			case menubar.MotionReport:
				if sc.failed {
					n.islandFlareCard(sc, layer, c, sc.start)
				}
			case menubar.MotionCancel:
				layer.Send(sel("setHidden:"), true)
				parent.Send(sel("addSublayer:"), n.ashLayer(r, at, l.rowX, l.rowY, sc.p, 1, 0))
				if ash := sc.stands[c.Task].ash; ash > 0 {
					for _, em := range embersOf(ash - 1) {
						_, end := sc.emberWay(em, point{X: l.rowX + at.x, Y: l.rowY + at.y})
						parent.Send(sel("addSublayer:"), sc.speck(end))
					}
				}
			}
			continue
		}
		start := sc.start
		if k < len(sc.plan.starts) {
			start = sc.at(sc.plan.starts[k])
		}
		kk := k
		k++
		switch e.Kind {
		case menubar.MotionDeal:
			if sc.reduce {
				continue
			}
			t := []float64{0, .18, 1}
			pos := array([]objc.ID{pointValue(anchor(tile, .45)), pointValue(anchor(tile, .6)), pointValue(anchor(home, 1))})
			for key, a := range map[string]objc.ID{
				"deal-p": keyframes("position", pos, t, islandFly.Seconds(), 0),
				"deal-s": keyframes("transform.scale", numbers(.45, .6, 1), t, islandFly.Seconds(), 0),
				"deal-o": keyframes("opacity", numbers(0, 1, 1), t, islandFly.Seconds(), 0),
				"deal-r": keyframes("transform.rotation.z", numbers(0, 0, at.rot), t, islandFly.Seconds(), 0),
			} {
				a.Send(sel("setTimingFunction:"), easeOut())
				a.Send(sel("setBeginTime:"), start)
				a.Send(sel("setFillMode:"), str("backwards"))
				layer.Send(sel("addAnimation:forKey:"), a, str(key))
			}
		case menubar.MotionReport:
			wait := time.Duration(0)
			if kk < len(sc.plan.waits) {
				wait = sc.plan.waits[kk]
			}
			if sc.failed {
				n.islandFlareCard(sc, layer, c, start+(turnLift+wait+turnLength+landing(c.Failed())).Seconds())
			}
			if sc.reduce {
				continue
			}
			layer.Send(sel("addAnimation:forKey:"), cardTurn(start, wait, n.cardPicture(from), n.cardPicture(to), rowRise, rowOver, c.Failed()), str("turn"))
		case menubar.MotionNeed:
			if !sc.reduce {
				layer.Send(sel("addAnimation:forKey:"), hopOnce(start, needRise*ch/islandOne.card.Size.H), str("hop"))
			}
		case menubar.MotionCancel:
			if sc.reduce {
				layer.Send(sel("setHidden:"), true)
				parent.Send(sel("addSublayer:"), n.ashLayer(r, at, l.rowX, l.rowY, sc.p, 1, 0))
				continue
			}
			n.burnIslandCard(layer, r, sc, start)
			// ashLayer counts from now: the burn's end after the play's start.
			parent.Send(sel("addSublayer:"), n.ashLayer(r, at, l.rowX, l.rowY, sc.p, 0, start-caNow()+burnLength.Seconds()))
			n.embers(sc, parent, kk, point{X: l.rowX + at.x, Y: l.rowY + at.y}, start)
		case menubar.MotionStart:
			if sc.reduce {
				continue
			}
			spot := spotOf[i]
			mid := point{X: (spot.X + home.X) / 2, Y: ch/2 - 7}
			t := []float64{0, .5, 1}
			pos := array([]objc.ID{pointValue(anchor(spot, islandWaitScale)), pointValue(anchor(mid, .88)), pointValue(anchor(home, 1))})
			lift := []objc.ID{
				keyframes("position", pos, t, islandLift.Seconds(), 0),
				keyframes("transform.scale", numbers(islandWaitScale, .88, 1), t, islandLift.Seconds(), 0),
				keyframes("transform.rotation.z", numbers(0, 0, at.rot), t, islandLift.Seconds(), 0),
				discrete("contents", []objc.ID{n.cardPicture(from), n.cardPicture(to)}, []float64{0, islandFaceAt, 1}, islandLift.Seconds(), 0),
			}
			g := cls("CAAnimationGroup").Send(sel("animation"))
			g.Send(sel("setAnimations:"), array(lift))
			g.Send(sel("setDuration:"), islandLift.Seconds())
			g.Send(sel("setTimingFunction:"), easeOut())
			g.Send(sel("setBeginTime:"), start)
			g.Send(sel("setFillMode:"), str("backwards"))
			layer.Send(sel("addAnimation:forKey:"), g, str("lift"))
		}
	}
	if m := more(sc.hidden); m != "" {
		t := newLayer("CATextLayer", rect{Origin: point{X: l.rowX + sc.moreX, Y: l.rowY + (r.card.H-r.fontPt-3)/2}, Size: size{W: sc.moreW, H: r.fontPt + 3}})
		t.Send(sel("setString:"), str(m))
		t.Send(sel("setFont:"), cls("NSFont").Send(sel("monospacedSystemFontOfSize:weight:"), r.fontPt, moreWeight))
		t.Send(sel("setFontSize:"), r.fontPt)
		t.Send(sel("setForegroundColor:"), cgColor(sc.p.text3))
		t.Send(sel("setContentsScale:"), sc.scale)
		if sc.plan.more > 0 {
			a := keyframes("opacity", numbers(0, 1), []float64{0, 1}, islandMoreIn.Seconds(), 0, easeOut())
			a.Send(sel("setBeginTime:"), sc.at(sc.plan.more))
			a.Send(sel("setFillMode:"), str("backwards"))
			t.Send(sel("addAnimation:forKey:"), a, str("in"))
		}
		parent.Send(sel("addSublayer:"), t)
	}
}

// pointValue is p as an NSValue.
func pointValue(p point) objc.ID { return cls("NSValue").Send(sel("valueWithPoint:"), p) }

// sheen is the light that crosses a card once while it turns (d seconds
// from begin): a gradient band in a clip of the card's shape, moving
// across and fading in and out with the turn (opacity and position only).
func sheen(r miniRow, begin, d float64) objc.ID {
	clip := newLayer("CALayer", rect{Size: size{W: r.card.W, H: r.card.H}})
	clip.Send(sel("setCornerRadius:"), r.radius)
	clip.Send(sel("setMasksToBounds:"), true)
	band := newLayer("CAGradientLayer", rect{Origin: point{X: -.6 * r.card.W, Y: -.2 * r.card.H}, Size: size{W: .6 * r.card.W, H: 1.4 * r.card.H}})
	white := func(a float64) objc.ID { return nsColor("#ffffff", a).Send(sel("CGColor")) }
	band.Send(sel("setColors:"), array([]objc.ID{white(0), white(.55), white(0)}))
	band.Send(sel("setStartPoint:"), point{X: 0, Y: .41})
	band.Send(sel("setEndPoint:"), point{X: 1, Y: .59})
	band.Send(sel("setOpacity:"), float32(0))
	move := keyframes("transform.translation.x", numbers(0, 2.7*.6*r.card.W), []float64{0, 1}, d, 0, linear())
	fade := keyframes("opacity", numbers(0, 1, .8, 0), []float64{0, .4, .6, 1}, d, 0)
	for key, a := range map[string]objc.ID{"sheen-x": move, "sheen-o": fade} {
		a.Send(sel("setBeginTime:"), begin)
		band.Send(sel("addAnimation:forKey:"), a, str(key))
	}
	clip.Send(sel("addSublayer:"), band)
	return clip
}

// islandFlareCard is R5 on one card of a row with a failure: the failed
// cards rise 3 pt, unscaled, the others dim to 40 %. The rise takes over
// from the card's turn when that has landed, and waits for the flare. A
// card that stood through an earlier flare keeps its state.
func (n *native) islandFlareCard(sc *islandScene, layer objc.ID, c rowCard, landed float64) {
	begin := sc.at(sc.plan.flare)
	still := sc.reduce || (sc.flared() && sc.played(c))
	if !c.Failed() {
		layer.Send(sel("setOpacity:"), float32(islandFlareDim))
		if !still {
			a := keyframes("opacity", numbers(1, islandFlareDim), []float64{0, 1}, islandFlareFade.Seconds(), 0, easeOut())
			a.Send(sel("setBeginTime:"), begin)
			a.Send(sel("setFillMode:"), str("backwards"))
			layer.Send(sel("addAnimation:forKey:"), a, str("flare-o"))
		}
		return
	}
	setKey(layer, "transform.translation.y", -islandFlareRise)
	if !still {
		d := begin + islandFlareLift.Seconds() - landed
		a := keyframes("transform.translation.y", numbers(0, 0, -islandFlareRise), []float64{0, (begin - landed) / d, 1}, d, 0, linear(), easeOut())
		a.Send(sel("setBeginTime:"), landed)
		layer.Send(sel("addAnimation:forKey:"), a, str("flare-y"))
	}
}

// islandFlareEdge is R5's line in `fail` along the island's sides and
// foot below the menu bar band (the pill's whole outline), fading in and
// growing with the shape.
func (n *native) islandFlareEdge(sc *islandScene, open, grown islandGeo, band float64) objc.ID {
	outline := func(g islandGeo) objc.ID {
		if g.float {
			in := g
			in.top += .75
			in.bodyW -= 1.5
			in.h -= 1.5
			in.radius -= .75
			return cgPath(false, islandPath(in))
		}
		return cgPath(false, lowerEdge(g, band+3))
	}
	edge := newLayer("CAShapeLayer", rect{Size: size{W: islandWindowW, H: grown.top + grown.h + islandOvershoot}})
	edge.Send(sel("setFillColor:"), objc.ID(0))
	edge.Send(sel("setStrokeColor:"), cgColor(sc.p.fail))
	edge.Send(sel("setLineWidth:"), 1.5)
	edge.Send(sel("setPath:"), outline(grown))
	if sc.reduce || sc.flared() {
		return edge
	}
	begin := sc.at(sc.plan.flare)
	in := keyframes("opacity", numbers(0, 1), []float64{0, 1}, islandFlareFade.Seconds(), 0, easeOut())
	in.Send(sel("setBeginTime:"), begin)
	in.Send(sel("setFillMode:"), str("backwards"))
	edge.Send(sel("addAnimation:forKey:"), in, str("in"))
	if grown != open {
		edge.Send(sel("addAnimation:forKey:"), islandSpring(islandGrow, outline(open), outline(grown), begin, "backwards"), str("grow"))
	}
	return edge
}

// burnIslandCard burns an island card away: its mask steps through the
// simplified burn's frames and an ember layer through the glowing band;
// the card's image carries its own frame, so no edge layer.
func (n *native) burnIslandCard(l objc.ID, r miniRow, sc *islandScene, start float64) {
	w, h := int(math.Round(r.card.W*sc.scale)), int(math.Round(r.card.H*sc.scale))
	masks, embers := n.burnImages(w, h, sc.scale, r.radius, sc.p.glow)
	if masks == nil {
		return
	}
	bounds := rect{Size: size{W: r.card.W, H: r.card.H}}
	glow := newLayer("CALayer", bounds)
	glow.Send(sel("setContentsScale:"), sc.scale)
	l.Send(sel("addSublayer:"), glow)
	mask := newLayer("CALayer", bounds)
	mask.Send(sel("setContentsScale:"), sc.scale)
	mask.Send(sel("setContents:"), masks[0])
	l.Send(sel("setMask:"), mask)
	for _, x := range []struct {
		layer  objc.ID
		images []objc.ID
	}{{mask, masks}, {glow, embers}} {
		a := discrete("contents", x.images, burnTimes(), burnLength.Seconds(), 0)
		a.Send(sel("setBeginTime:"), start)
		a.Send(sel("setFillMode:"), str("both"))
		a.Send(sel("setRemovedOnCompletion:"), false)
		x.layer.Send(sel("addAnimation:forKey:"), a, str("burn"))
	}
}

// The embers' colours: the spark and its glow.
var (
	emberSpark = menubar.FixedDark.Ember
	emberGlow  = menubar.FixedDark.EmberGlow
)

// emberWay is where em starts on the card at top left card, and where on
// the island's floor its speck of ash lies.
func (sc *islandScene) emberWay(em ember, card point) (from, end point) {
	from = point{X: card.X + sc.row.card.W*em.u, Y: card.Y + sc.row.card.H*em.u}
	return from, point{X: from.X + em.dx, Y: sc.l.h - 6 - em.rest}
}

// speck is an ember's ash lying at at.
func (sc *islandScene) speck(at point) objc.ID {
	ash := newLayer("CALayer", rect{Size: size{W: 2, H: 2}})
	ash.Send(sel("setName:"), str("speck"))
	ash.Send(sel("setPosition:"), at)
	ash.Send(sel("setCornerRadius:"), .5)
	ash.Send(sel("setBackgroundColor:"), cgColor(sc.p.text3))
	ash.Send(sel("setOpacity:"), float32(.45))
	return ash
}

// embers are card k's four sparks (embersOf): from points along the card
// at top left (x, y) they rise a little, drift and fall to the island's
// floor, where each leaves a speck of ash.
func (n *native) embers(sc *islandScene, parent objc.ID, k int, card point, start float64) {
	for _, em := range embersOf(k) {
		p0, end := sc.emberWay(em, card)
		begin := start + em.delay.Seconds()
		color := emberSpark
		if em.glow {
			color = emberGlow
		}
		spark := newLayer("CALayer", rect{Size: size{W: 2, H: 2}})
		spark.Send(sel("setPosition:"), p0)
		spark.Send(sel("setCornerRadius:"), .5)
		spark.Send(sel("setBackgroundColor:"), cgColor(color))
		spark.Send(sel("setOpacity:"), float32(0))
		t := []float64{0, .08, .3, 1}
		pos := array([]objc.ID{pointValue(p0), pointValue(point{X: p0.X, Y: p0.Y - 2}), pointValue(point{X: p0.X + em.dx*.4, Y: p0.Y - 4}), pointValue(end)})
		for key, a := range map[string]objc.ID{
			"ember-p": keyframes("position", pos, t, em.fly.Seconds(), 0),
			"ember-o": keyframes("opacity", numbers(0, 1, .9, 0), t, em.fly.Seconds(), 0),
		} {
			a.Send(sel("setTimingFunction:"), timing(.35, .1, .55, 1))
			a.Send(sel("setBeginTime:"), begin)
			spark.Send(sel("addAnimation:forKey:"), a, str(key))
		}
		parent.Send(sel("addSublayer:"), spark)
		ash := sc.speck(end)
		show := keyframes("opacity", numbers(0, .45), []float64{0, 1}, emberAshIn.Seconds(), 0, easeOut())
		show.Send(sel("setBeginTime:"), start+em.ash().Seconds())
		show.Send(sel("setFillMode:"), str("backwards"))
		ash.Send(sel("addAnimation:forKey:"), show, str("ash"))
		parent.Send(sel("addSublayer:"), ash)
	}
}

// islandSpring is the shape's spring from one path to another, beginning
// at begin on the layer clock (fill holds the end or the start).
func islandSpring(s springSpec, from, to objc.ID, begin float64, fill string) objc.ID {
	k, c := s.constants()
	a := cls("CASpringAnimation").Send(sel("animationWithKeyPath:"), str("path"))
	a.Send(sel("setFromValue:"), from)
	a.Send(sel("setToValue:"), to)
	a.Send(sel("setMass:"), 1.0)
	a.Send(sel("setStiffness:"), k)
	a.Send(sel("setDamping:"), c)
	a.Send(sel("setInitialVelocity:"), 0.0)
	// One length: the play's (planIsland), not Core Animation's own
	// settling estimate, so the queue never ends a play before its shape.
	_, settle := s.times(1)
	a.Send(sel("setDuration:"), settle.Seconds())
	a.Send(sel("setBeginTime:"), begin)
	a.Send(sel("setFillMode:"), str(fill))
	a.Send(sel("setRemovedOnCompletion:"), false)
	return a
}

// sayIsland gives the island's words to a screen reader, as one element.
func (n *native) sayIsland(words string) {
	n.said = words
	if n.island != 0 {
		speak(n.island.Send(sel("contentView")), words)
	}
}

// speak makes view one accessible text that says words, nothing without any.
func speak(view objc.ID, words string) {
	view.Send(sel("setAccessibilityElement:"), words != "")
	view.Send(sel("setAccessibilityRole:"), str("AXStaticText"))
	view.Send(sel("setAccessibilityValue:"), str(words))
	view.Send(sel("setAccessibilityLabel:"), str(words))
}

// endIsland ends a play in the island. One that has left has gone back to the
// ear, when that shows; in place of one that is cut the ear stands at once, when
// it may (earFree). When something covers its display it counts as hidden there
// (earCovered) and never shows. Else the island goes.
func (n *native) endIsland(left bool) {
	st, want := n.stage, n.earWanted()
	covered := st != nil && !left && want.on() && n.sentinel(st.s.display) != sentinelVisible
	n.earCovered = n.earCovered || covered
	switch {
	case st != nil && left && st.ear.on():
		transaction(st.rests)
	case st != nil && !left && want.on() && n.earFree() && !covered:
		n.showEar(st.s, want, earStands)
	default:
		n.closeIsland()
		return
	}
	n.sayIsland("")
}

// closeIsland orders the island out and drops its layers and its words.
func (n *native) closeIsland() {
	n.stage = nil
	n.sayIsland("")
	if n.island == 0 {
		return
	}
	transaction(func() {
		n.island.Send(sel("contentView")).Send(sel("layer")).Send(sel("setSublayers:"), objc.ID(0))
	})
	n.island.Send(sel("orderOut:"), objc.ID(0))
}
