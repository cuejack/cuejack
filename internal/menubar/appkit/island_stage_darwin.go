//go:build darwin

package appkit

import (
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/ebitengine/purego/objc"
)

// islandStage is the island while it shows: its one black shape and the
// content clipped to it. Plays follow each other on one stage: each is a
// scene. Between them the ear stands on it, when something needs the owner.
type islandStage struct {
	s                               islandScreen
	scale                           float64
	root, top, shape, mask, content objc.ID
	rest                            islandGeo    // the shape when all that moves it is over
	sc                              *islandScene // the play that shows, nil at rest
	gone                            []objc.ID    // the last scene's layers, faded out
	// ear is what the ear shows and earOn its layer; none while a play covers
	// it (island_ear_darwin.go).
	ear   earLook
	earOn objc.ID
}

// newStage puts a stage with the closed shape in root, behind what is there.
func newStage(root objc.ID, s islandScreen, scale float64) *islandStage {
	st := &islandStage{s: s, scale: scale, root: root}
	st.rest = s.home(earLook{})
	bounds := rect{Size: size{W: islandWindowW, H: islandWindowH(s)}}
	st.top = newLayer("CALayer", bounds)
	st.top.Send(sel("setGeometryFlipped:"), !objc.Send[bool](root, sel("contentsAreFlipped")))
	st.shape, st.mask = newLayer("CAShapeLayer", bounds), newLayer("CAShapeLayer", bounds)
	for _, layer := range st.outlines() {
		layer.Send(sel("setFillColor:"), cgColor("#000000"))
		layer.Send(sel("setPath:"), cgPath(false, islandPath(st.rest)))
	}
	st.top.Send(sel("addSublayer:"), st.shape)
	// The content is clipped to the shape as it is at every moment: a mask
	// with the same path and springs.
	st.content = newLayer("CALayer", bounds)
	st.content.Send(sel("setMask:"), st.mask)
	st.top.Send(sel("addSublayer:"), st.content)
	root.Send(sel("insertSublayer:atIndex:"), st.top, uint32(0))
	return st
}

// outlines are the shape and its mask: what moves one moves the other.
func (st *islandStage) outlines() []objc.ID { return []objc.ID{st.shape, st.mask} }

// goes springs the shape from its size to g, from begin on the layer clock.
func (st *islandStage) goes(s springSpec, g islandGeo, begin float64) {
	for _, layer := range st.outlines() {
		layer.Send(sel("addAnimation:forKey:"), islandSpring(s, cgPath(false, islandPath(st.rest)), cgPath(false, islandPath(g)), begin, "forwards"), str("close"))
	}
	st.rest = g
}

// rests takes what a play has left off the stage: the shape stands.
func (st *islandStage) rests() {
	st.sweep()
	if st.sc != nil {
		for _, l := range st.sc.stuff() {
			l.Send(sel("removeFromSuperlayer"))
		}
		st.sc = nil
	}
	for _, layer := range st.outlines() {
		layer.Send(sel("setPath:"), cgPath(false, islandPath(st.rest)))
		layer.Send(sel("removeAllAnimations"))
	}
}

// How a play comes on the stage.
const (
	stageOpen = "open" // the island opens for it
	stageNext = "next" // it follows a play in the open island
	stageJoin = "join" // its cards join the row that shows
)

// stand is where a card stands: its layer's position and turn, and the
// seed + 1 of the specks its embers left (0: none).
type stand struct {
	at  point
	rot float64
	ash int
}

// islandScene is one play's layers, for its plays' parts. It begins on what
// the scene before left: that has ended (islandPlan.last), and once this one
// is set up nothing of it is kept but its layers that still fade
// (islandStage.gone).
type islandScene struct {
	e      menubar.MotionEvent
	l      islandLayout
	p      palette
	scale  float64
	reduce bool // Reduce Motion when this play came on
	// prev is the row this one continues when cards join it, else nil; only
	// while the scene is set up.
	prev *islandScene
	// tileArt is the tile's one decision: the drawing and the plan read it.
	tileArt islandTile
	one     bool // a play of one card
	failed  bool // a report with a failure in its batch: the flare
	plan    islandPlan
	start   float64 // the layer clock when the play comes on the stage
	sharp   objc.ID // the content
	blurIn  objc.ID // the content's blurred image as it comes in
	blurOut objc.ID // and as it leaves
	edge    objc.ID // the flare's edge
	tile    objc.ID
	text    islandText // the words
	untold  islandText // a row of reports' words until its wave ends
	row     miniRow
	cards   []rowCard
	places  []cardPlace
	inHand  []bool
	moreX   float64 // the "+N", its width and how many it counts
	moreW   float64
	hidden  int
	layers  []objc.ID // the cards' layers, in cards order
	stands  map[string]stand
	// before and after set the head as it looks when the content comes in
	// and when it leaves, for the two blurred snapshots; none when both
	// are the same.
	before, after []func()
	// settle puts the head's model back after the snapshots, when that is
	// not how it leaves.
	settle func()
}

// stuff are the scene's layers on the stage.
func (sc *islandScene) stuff() []objc.ID {
	return slices.DeleteFunc([]objc.ID{sc.sharp, sc.blurIn, sc.blurOut, sc.edge}, func(l objc.ID) bool { return l == 0 })
}

// at is the layer clock d after the play's start.
func (sc *islandScene) at(d time.Duration) float64 { return sc.start + d.Seconds() }

// shot adds what the head shows before and after its motion.
func (sc *islandScene) shot(before, after func()) {
	sc.before, sc.after = append(sc.before, before), append(sc.after, after)
}

// lay fits e's row to the layout and places its cards.
func (sc *islandScene) lay() {
	sc.row, sc.cards, _ = islandRowOf(sc.e, sc.l)
	front := false
	sc.moreW = sc.row.moreWidth(sc.e)
	_, sc.hidden, front = sc.row.cards(sc.e)
	sc.places, sc.inHand, sc.moreX, _ = sc.row.islandPlaces(sc.e.Kind, sc.cards, sc.moreW, front)
}

// spec is what the scene's timeline depends on, its shape's times apart.
func (sc *islandScene) spec() playSpec {
	e := sc.e
	s := playSpec{kind: e.Kind, one: sc.one, tileTurns: sc.tileArt.turns(), failed: sc.failed, flared: sc.flared(), badge: badgeOf(e) != "", join: sc.prev != nil, reduce: sc.reduce, passed: sc.tileArt.to == tileGo}
	for i, c := range sc.cards {
		s.packs = s.packs || c.waits(e.Kind)
		if !c.held && !sc.played(c) {
			if e.Kind == menubar.MotionApproval {
				s.bound = s.bound || c.Was.Waits()
				s.bonds = append(s.bonds, bondLength(c.Was, c.Bond))
			}
			s.n++
			s.fails = append(s.fails, c.Failed())
		}
		if !sc.one {
			s.reach = max(s.reach, sc.places[i].x)
		}
	}
	// A "+N" that a joined row had stands there.
	s.more = e.Kind == menubar.MotionDeal && sc.hidden > 0 && sc.prev == nil
	s.words = e.Kind == menubar.MotionReport && !sc.one && (s.n > 0 || s.tileTurns) && sc.untold.line() != sc.text.line()
	return s
}

// flared reports whether the row this one continues had flared.
func (sc *islandScene) flared() bool { return sc.prev != nil && sc.prev.failed }

// played reports whether c, a card of the play, had its motion in the row
// this one continues; of an approval play, whether its bond stands.
func (sc *islandScene) played(c rowCard) bool {
	if sc.e.Kind == menubar.MotionApproval {
		return c.Was == c.Bond
	}
	return sc.prev != nil && !c.held && c.Task != "" &&
		slices.ContainsFunc(sc.prev.cards, func(p rowCard) bool { return !p.held && p.Task == c.Task })
}

// stood records where c's layer stands. A card burnt before keeps its
// specks; one that burns now, the play's k-th, leaves its own.
func (sc *islandScene) stood(c rowCard, at point, rot float64, k int) {
	if sc.stands == nil {
		sc.stands = map[string]stand{}
	}
	ash := 0
	switch {
	case sc.e.Kind == menubar.MotionApproval:
	case sc.played(c):
		ash = sc.prev.stands[c.Task].ash
	case sc.e.Kind == menubar.MotionCancel && !sc.reduce:
		ash = k + 1
	}
	if c.Task != "" {
		sc.stands[c.Task] = stand{at, rot, ash}
	}
}

// glide moves a card that stood in the row this one continues from its old
// place to its new one.
func (sc *islandScene) glide(layer objc.ID, c rowCard) {
	if sc.prev == nil || sc.reduce {
		return
	}
	from, ok := sc.prev.stands[c.Task]
	to := sc.stands[c.Task]
	if !ok || from == to {
		return
	}
	for key, a := range map[string]objc.ID{
		"glide-p": keyframes("position", array([]objc.ID{pointValue(from.at), pointValue(to.at)}), []float64{0, 1}, islandPack.Seconds(), 0, easeOut()),
		"glide-r": keyframes("transform.rotation.z", numbers(from.rot, to.rot), []float64{0, 1}, islandPack.Seconds(), 0, easeOut()),
	} {
		a.Send(sel("setBeginTime:"), sc.start)
		layer.Send(sel("addAnimation:forKey:"), a, str(key))
	}
}

// playIsland plays e in the island on the destination d: the shape
// springs open out of the notch (or as a pill under a flat display's menu
// bar), the content blurs in, the play's cards move, the end holds, the
// content blurs out and the shape springs closed. Core Animation runs
// every part; the Go side sets it up once and orders the window out at
// the end.
func (n *native) playIsland(e menubar.MotionEvent, d islandDest, reduce bool) {
	root, scale := n.islandWindow(d.screen)
	n.islandLayers(root, e, d.screen, scale, reduce)
	n.frontIsland(n.island)
}

// islandLayers opens the island for e on screen s in root (the window's
// layer), out of the ear when that stands there, and returns its timeline.
func (n *native) islandLayers(root objc.ID, e menubar.MotionEvent, s islandScreen, scale float64, reduce bool) islandPlan {
	st := n.stage
	transaction(func() {
		var under objc.ID
		switch {
		case st == nil || st.sc != nil || !st.ear.on() || st.root != root || st.s != s || st.scale != scale:
			root.Send(sel("setSublayers:"), objc.ID(0))
			st = newStage(root, s, scale)
		case reduce:
			// Nothing moves: the play fades in over the ear.
			under = st.top
			st = newStage(root, s, scale)
			root.Send(sel("addSublayer:"), st.top)
		}
		n.stage = st
		n.islandScene(st, e, stageOpen, reduce)
		if under != 0 {
			st.gone = append(st.gone, under)
		}
	})
	return st.sc.plan
}

// followIsland puts e on the open stage (stageNext or stageJoin; for a join e
// is the whole row, the new cards merged in) and returns its timeline.
// reduce is Reduce Motion now: it may have gone off since the island opened.
func (n *native) followIsland(e menubar.MotionEvent, how string, reduce bool) islandPlan {
	st := n.stage
	transaction(func() { n.islandScene(st, e, how, reduce) })
	return st.sc.plan
}

// leaveIsland lets the play that shows leave from at on (the layer clock) and
// returns how long that takes: its content goes, then the shape springs
// closed, or to the ear that the needs ask for now. Nothing of it is scheduled before: the tick decides (follow).
func (n *native) leaveIsland(at float64) time.Duration {
	st, want := n.stage, n.earWanted()
	reduce := st.sc.reduce
	transaction(func() {
		if reduce {
			st.sweep()
			reducedLeave(st.top, at)
			if want.on() {
				// The ear stands beneath: every play covers it whole.
				ear := newStage(st.root, st.s, st.scale)
				ear.stand(n, want)
				ear.gone = []objc.ID{st.top}
				n.stage = ear
			}
			return
		}
		st.sc.leave(at)
		begin := at + islandCloseLag.Seconds()
		st.goes(islandClose, st.s.home(want), begin)
		if want.on() {
			st.showEar(n, want)
			earFade(st.earOn, begin+earAfter(islandClose).Seconds(), earIn, 0, 1)
		}
	})
	return islandLeave(reduce)
}

// islandScene draws e on stage st as how says, all from its one timeline. The scene before has ended; its content leaves as that
// scene came (its own reduce). A play that follows waits until it has left;
// then the shape springs from its size to the new one, and the new content
// comes in when that holds it. A join keeps the content and only plays its
// new cards; under Reduce Motion the new row fades in as the old one fades
// out.
func (n *native) islandScene(st *islandStage, e menubar.MotionEvent, how string, reduce bool) {
	s, cx := st.s, islandWindowW/2
	one := oneCard(e)
	_, open, l := islandShapes(cx, s.notch, s.notchH, s.band, one)
	old := st.sc
	sc := &islandScene{e: e, l: l, p: paletteFor(true), scale: st.scale, reduce: reduce, one: one, tileArt: tileOf(e), start: caNow()}
	var before *menubar.MotionEvent
	if how == stageJoin {
		sc.prev, before = old, &old.e
		sc.tileArt.from = old.tileArt.to
	}
	if one {
		sc.row, sc.cards = heroRow(l), []rowCard{{MotionCard: e.Cards[0]}}
	} else {
		sc.lay()
	}
	sc.text, sc.untold = islandWords(e, l), islandWords(untold(e, before), l)
	// R5 is the play's: any failure of the batch, shown or counted by "+N".
	sc.failed = e.Kind == menubar.MotionReport && e.Failed()
	spec := sc.spec()
	switch {
	case reduce && how == stageNext:
		spec.in = reducedFade // the old content's
	case reduce:
	case how == stageOpen:
		spec.in, spec.rest = islandOpen.times(holdsAt(st.rest, open, l))
		if st.ear.on() {
			spec.in = max(spec.in, earOut) // the ear's content goes first
		}
	case how == stageNext:
		spec.in = islandBlurOut
		if st.rest != open {
			spec.in, spec.rest = islandGrow.times(holdsAt(st.rest, open, l))
			spec.in, spec.rest = spec.in+islandBlurOut, spec.rest+islandBlurOut
		}
	}
	// The mark's one-shot of this play has begun just before (markEvent).
	spec.mark = time.Duration((n.mark.until - sc.start) * float64(time.Second))
	sc.plan = planIsland(spec)
	// One card's failure is the card and the edge: nothing grows.
	grown := open
	if !one {
		grown.h += islandFlareGrow
	}
	end := open
	if sc.failed {
		end = grown
	}
	n.islandShape(st, sc, how, open, end)
	body := rect{Origin: point{X: cx - l.w/2, Y: open.top}, Size: size{W: l.w, H: l.h}}
	sc.sharp = n.islandContent(sc, body)
	st.content.Send(sel("addSublayer:"), sc.sharp)
	if sc.failed {
		sc.edge = n.islandFlareEdge(sc, open, grown, s.band)
		st.top.Send(sel("addSublayer:"), sc.edge)
	}
	if reduce {
		if how == stageOpen {
			reducedEnter(st.top, sc.at(sc.plan.in))
		} else {
			for _, l := range []objc.ID{sc.sharp, sc.edge} {
				if l != 0 {
					reducedEnter(l, sc.at(sc.plan.in))
				}
			}
		}
	} else {
		n.islandBlur(sc, st.content, body, how != stageJoin)
	}
	st.sweep()
	if st.ear.on() {
		earFade(st.earOn, sc.start, earOut, 1, 0)
		st.gone, st.ear, st.earOn = append(st.gone, st.earOn), earLook{}, 0
	}
	if old != nil {
		st.gone = append(st.gone, old.stuff()...)
		if how == stageJoin && !reduce {
			// The new row stands on the old one's pixels: it replaces it now.
			st.sweep()
		} else {
			old.leave(sc.start)
		}
	}
	// Set up: the scene lets go of the one before and of its set-up steps.
	sc.prev, sc.before, sc.after, sc.settle = nil, nil, nil, nil
	st.sc, st.rest = sc, end
}

// sweep takes the layers that have left off the stage.
func (st *islandStage) sweep() {
	for _, l := range st.gone {
		l.Send(sel("removeFromSuperlayer"))
	}
	st.gone = nil
}

// islandShape moves the shape and its mask for sc: open out of the closed
// shape or the ear's, or from the last play's size, then a failure's growth when it
// flares. One spring at a time holds the path: two would hide each other.
func (n *native) islandShape(st *islandStage, sc *islandScene, how string, open, end islandGeo) {
	path := func(g islandGeo) objc.ID { return cgPath(false, islandPath(g)) }
	grows := end != open && !sc.flared()
	for _, layer := range st.outlines() {
		layer.Send(sel("setPath:"), path(end))
		layer.Send(sel("removeAllAnimations"))
		if sc.reduce {
			if how == stageNext && st.rest != end {
				// The old size stands until the old content has faded.
				a := discrete("path", []objc.ID{path(st.rest), path(st.rest)}, []float64{0, .5, 1}, reducedFade.Seconds(), 0)
				a.Send(sel("setBeginTime:"), sc.start)
				layer.Send(sel("addAnimation:forKey:"), a, str("open"))
			}
			continue
		}
		var opening objc.ID
		begin := sc.start
		switch {
		case how == stageOpen:
			opening = islandSpring(islandOpen, path(st.rest), path(open), begin, "backwards")
		case how == stageNext && st.rest != open:
			begin = sc.at(islandBlurOut)
			opening = islandSpring(islandGrow, path(st.rest), path(open), begin, "backwards")
		}
		fill := "backwards"
		if opening != 0 && grows {
			opening.Send(sel("setDuration:"), sc.at(sc.plan.flare)-begin)
			fill = "removed"
		}
		if grows {
			layer.Send(sel("addAnimation:forKey:"), islandSpring(islandGrow, path(open), path(end), sc.at(sc.plan.flare), fill), str("grow"))
		}
		if opening != 0 {
			layer.Send(sel("addAnimation:forKey:"), opening, str("open"))
		}
	}
}

// addFades adds an opacity and a scale animation to l under key. The scale is
// x's and y's: transform.scale scales z too, and Core Animation then draws
// what l holds at one pixel a point.
func addFades(l objc.ID, key string, begin, d float64, times []float64, opacity, scale []float64, fill string, curve objc.ID) {
	for k, a := range map[string]objc.ID{
		key + "-o": keyframes("opacity", numbers(opacity...), times, d, 0),
		key + "-x": keyframes("transform.scale.x", numbers(scale...), times, d, 0),
		key + "-y": keyframes("transform.scale.y", numbers(scale...), times, d, 0),
	} {
		a.Send(sel("setTimingFunction:"), curve)
		a.Send(sel("setBeginTime:"), begin)
		a.Send(sel("setFillMode:"), str(fill))
		if fill == "forwards" {
			a.Send(sel("setRemovedOnCompletion:"), false)
		}
		l.Send(sel("addAnimation:forKey:"), a, str(k))
	}
}

// islandBlur adds the content's blur in (not for a join) and the image it
// blurs out with (leave): the head (the tile or the one card, and the
// lines) is rendered once and blurred once, as it stands at the start and,
// when it changes, at the end; each blurred image cross-fades with the
// sharp content (opacity and scale only). Without a snapshot the content
// fades.
func (n *native) islandBlur(sc *islandScene, content objc.ID, body rect, blurIn bool) {
	head := sc.sharp.Send(sel("sublayers")).Send(sel("objectAtIndex:"), uint64(0))
	shot := func() objc.ID { return n.snapshot(head, body.Size.W, body.Size.H, sc.scale, islandBlurRadius) }
	var in, out objc.ID
	if blurIn {
		for _, f := range sc.before {
			f()
		}
		in = shot()
	}
	if !blurIn || len(sc.before) > 0 {
		for _, f := range sc.after {
			f()
		}
		out = shot()
		if sc.settle != nil {
			sc.settle()
		}
	} else {
		out = in
	}
	// The snapshots are this play's: once the layers below hold them, the
	// one reference each was made with goes (one when in and out share it).
	defer func() {
		for _, img := range []objc.ID{in, out} {
			if img != 0 {
				cfRelease(img)
			}
			if out == in {
				break
			}
		}
	}()
	top := func(l objc.ID) {
		l.Send(sel("setAnchorPoint:"), point{X: .5, Y: 0})
		l.Send(sel("setPosition:"), point{X: body.Origin.X + body.Size.W/2, Y: body.Origin.Y})
	}
	top(sc.sharp)
	blurred := func(image objc.ID) objc.ID {
		blur := newLayer("CALayer", rect{Size: body.Size})
		top(blur)
		blur.Send(sel("setContents:"), image)
		blur.Send(sel("setContentsScale:"), sc.scale)
		blur.Send(sel("setOpacity:"), float32(0))
		content.Send(sel("addSublayer:"), blur)
		return blur
	}
	if blurIn {
		at, d := sc.at(sc.plan.in), islandBlurIn.Seconds()
		addFades(sc.sharp, "in", at, d, []float64{0, .3, 1}, []float64{0, 0, 1}, []float64{.96, .975, 1}, "backwards", easeOut())
		if in != 0 {
			sc.blurIn = blurred(in)
			addFades(sc.blurIn, "in", at, d, []float64{0, .35, 1}, []float64{0, 1, 0}, []float64{.96, .98, 1}, "removed", easeOut())
		}
	}
	if out != 0 {
		sc.blurOut = blurred(out)
	}
}

// leave takes the content off the stage at at (the layer clock): it blurs
// out, a flare's edge fades; under Reduce Motion both fade.
func (sc *islandScene) leave(at float64) {
	if sc.reduce {
		for _, l := range []objc.ID{sc.sharp, sc.edge} {
			if l != 0 {
				reducedLeave(l, at)
			}
		}
		return
	}
	d := islandBlurOut.Seconds()
	addFades(sc.sharp, "out", at, d, []float64{0, .5, 1}, []float64{1, 0, 0}, []float64{1, .98, .96}, "forwards", easeIn())
	if sc.blurOut != 0 {
		addFades(sc.blurOut, "out", at, d, []float64{0, .45, 1}, []float64{0, 1, 0}, []float64{1, .98, .96}, "removed", easeIn())
	}
	if sc.edge != 0 {
		a := keyframes("opacity", numbers(1, 0), []float64{0, 1}, d, 0, easeIn())
		a.Send(sel("setBeginTime:"), at)
		a.Send(sel("setFillMode:"), str("forwards"))
		a.Send(sel("setRemovedOnCompletion:"), false)
		sc.edge.Send(sel("addAnimation:forKey:"), a, str("out"))
	}
}
