//go:build darwin

package appkit

import (
	"math"
	"runtime"
	"strconv"
	"time"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/ebitengine/purego/objc"
)

// earWanted is the ear that the newest read asks for: in Island mode what the
// icon counts, none in another mode.
func (n *native) earWanted() earLook {
	if n.gate().mode != task.MenuBarMotionIsland {
		return earLook{}
	}
	needs, fresh := n.model.Ear()
	if needs <= 0 {
		return earLook{}
	}
	return earLook{needs, fresh}
}

// earFree reports whether the ear may come, change or go: no play shows and
// none waits; in another mode, where it only goes, no play is on its stage.
func (n *native) earFree() bool {
	if n.gate().mode != task.MenuBarMotionIsland {
		return n.stage == nil || n.stage.sc == nil
	}
	return n.play.kind == "" && len(n.queue.pending) == 0
}

// earTick brings the ear to what the newest read asks for, while it may
// (earFree): a play that comes covers the ear, and leaves to it
// (leaveIsland). An ear that stands looks once a second for the display that
// has the focus; when that one is full screen, or the popover is open, it stays
// where it is. When
// something covers its own display (sentinel) it goes at once, and fades in
// after it if every read until then wants an ear (earCovered). On leaving
// Island mode it goes, whatever plays or waits then.
func (n *native) earTick(c tickClock) {
	// A play on the stage is motionStep's to end.
	if st := n.stage; st != nil && st.sc == nil && n.sentinel(st.s.display) != sentinelVisible {
		n.earCovered = st.ear.on() && n.earWanted().on()
		n.closeIsland()
		n.earBusy, n.earPlaced = time.Time{}, time.Time{}
	}
	if !n.earFree() || c.now.Before(n.earBusy) {
		return
	}
	st, want, shown := n.stage, n.earWanted(), earLook{}
	if st != nil {
		if shown = st.ear; !shown.on() { // it has settled away
			n.closeIsland()
			st = nil
		}
	}
	reduce := n.look.reduce
	var takes time.Duration
	switch {
	case !want.on() && !shown.on():
		return
	case !want.on():
		transaction(func() { takes = st.settleEar(c.layer, reduce) })
		n.earPlaced = time.Time{}
	case shown.on() && want != shown:
		transaction(func() { takes = st.changeEar(n, want, c.layer, reduce) })
	default:
		if c.now.Before(n.earPlaced.Add(time.Second)) {
			return
		}
		n.earPlaced = c.now
		d := n.where()
		if !d.open() || shown.on() && (st.s == d.screen || n.open.Load()) {
			return
		}
		how := earComes
		if shown.on() || n.earCovered {
			how = earMoves
		}
		n.earCovered = false
		takes = n.showEar(d.screen, want, how)
	}
	n.earBusy = c.now.Add(takes)
	n.sayIsland("") // the ear's button has its words
}

// showEar puts the ear on screen s and returns how long it takes to come.
func (n *native) showEar(s islandScreen, want earLook, how string) time.Duration {
	root, scale := n.islandWindow(s)
	var takes time.Duration
	transaction(func() {
		root.Send(sel("setSublayers:"), objc.ID(0))
		n.stage = newStage(root, s, scale)
		takes = n.stage.earComes(n, want, how, caNow(), n.look.reduce)
	})
	n.frontIsland(n.island)
	return takes
}

// earComes brings e onto the empty stage from at on: out of the notch, or, for
// the capsule, which comes out of nothing, in its place.
func (st *islandStage) earComes(n *native, e earLook, how string, at float64, reduce bool) time.Duration {
	closed := st.rest
	st.stand(n, e)
	switch {
	case how == earStands:
		return 0
	case how == earMoves || reduce:
		earFade(st.top, at, reducedFade, 0, 1)
		return reducedFade
	case closed.float:
		addFades(st.top, "ear", at, islandBlurIn.Seconds(), []float64{0, 1}, []float64{0, 1}, []float64{.8, 1}, "backwards", easeOut())
		return islandBlurIn
	}
	for _, layer := range st.outlines() {
		layer.Send(sel("addAnimation:forKey:"), islandSpring(islandOpen, cgPath(false, islandPath(closed)), cgPath(false, islandPath(st.rest)), at, "backwards"), str("open"))
	}
	after := earAfter(islandOpen)
	earFade(st.earOn, at+after.Seconds(), earIn, 0, 1)
	_, settle := islandOpen.times(1)
	return max(settle, after+earIn)
}

// stand sets the shape and e's content, at rest.
func (st *islandStage) stand(n *native, e earLook) {
	st.rest = st.s.home(e)
	for _, layer := range st.outlines() {
		layer.Send(sel("setPath:"), cgPath(false, islandPath(st.rest)))
	}
	st.showEar(n, e)
}

// showEar puts e's content on the stage, in the place of what the ear showed.
func (st *islandStage) showEar(n *native, e earLook) {
	if st.earOn != 0 {
		st.earOn.Send(sel("removeFromSuperlayer"))
	}
	st.ear, st.earOn = e, n.earLayer(st.s, e, st.scale)
	st.content.Send(sel("addSublayer:"), st.earOn)
	// What scales the stage scales it about the ear.
	b := objc.Send[rect](st.top, sel("bounds")).Size
	x, y := st.rest.cx/b.W, (st.rest.top+st.rest.h/2)/b.H
	if objc.Send[bool](st.top, sel("isGeometryFlipped")) {
		y = 1 - y
	}
	st.top.Send(sel("setAnchorPoint:"), point{X: x, Y: y})
	st.top.Send(sel("setPosition:"), point{X: x * b.W, Y: y * b.H})
}

// changeEar changes the ear in its place: what differs fades in where the old
// stood, and the shape makes room for another digit. The digits never roll.
func (st *islandStage) changeEar(n *native, e earLook, at float64, reduce bool) time.Duration {
	st.rests() // an earlier change of the shape has ended
	was, home := st.ear, st.s.home(e)
	st.showEar(n, e)
	takes := earChange
	if reduce {
		takes = reducedFade
	}
	what := st.earOn
	if was.fresh == e.fresh { // the hand stands still
		what = st.earOn.Send(sel("sublayers")).Send(sel("lastObject"))
	}
	earFade(what, at, takes, .3, 1)
	switch {
	case home == st.rest:
	case reduce:
		st.rest = home
		st.rests()
	default:
		st.goes(islandGrow, home, at)
		_, settle := islandGrow.times(1)
		takes = max(takes, settle)
	}
	return takes
}

// settleEar lets the ear go: its content lowers and fades, then the shape goes
// back into the notch; the capsule goes whole.
func (st *islandStage) settleEar(at float64, reduce bool) time.Duration {
	st.ear = earLook{}
	if reduce {
		earFade(st.top, at, reducedFade, 1, 0)
		return reducedFade
	}
	if st.rest.float {
		addFades(st.top, "ear", at, earSettle.Seconds(), []float64{0, 1}, []float64{1, 0}, []float64{1, .8}, "forwards", easeIn())
		return earSettle
	}
	st.rests()
	earFade(st.earOn, at, earOut, 1, 0)
	low := keyframes("transform.translation.y", numbers(0, earLower), []float64{0, 1}, earOut.Seconds(), 0, easeIn())
	low.Send(sel("setBeginTime:"), at)
	low.Send(sel("setFillMode:"), str("forwards"))
	low.Send(sel("setRemovedOnCompletion:"), false)
	st.earOn.Send(sel("addAnimation:forKey:"), low, str("lower"))
	st.goes(islandClose, st.s.home(earLook{}), at+earOut.Seconds())
	_, shut := islandClose.times(1)
	return earOut + shut
}

// earFade fades l from one opacity to another at at on the layer clock, and
// holds both ends.
func earFade(l objc.ID, at float64, d time.Duration, from, to float64) {
	curve := easeOut()
	if to < from {
		curve = easeIn()
	}
	a := keyframes("opacity", numbers(from, to), []float64{0, 1}, d.Seconds(), 0, curve)
	a.Send(sel("setBeginTime:"), at)
	a.Send(sel("setFillMode:"), str("both"))
	a.Send(sel("setRemovedOnCompletion:"), false)
	l.Send(sel("addAnimation:forKey:"), a, str("ear"))
}

// earLayer is e's content on screen s: the hand and the count, in gold; when
// no fresh read says so both in grey, and a dashed line along the ear. The
// count is the last sublayer.
func (n *native) earLayer(s islandScreen, e earLook, scale float64) objc.ID {
	p, g := paletteFor(true), s.home(e)
	layer := newLayer("CALayer", rect{Size: size{W: islandWindowW, H: islandWindowH(s)}})
	layer.Send(sel("setName:"), str("ear"))
	color := p.badge
	if !e.fresh {
		color = p.text3
		line := newLayer("CAShapeLayer", rect{Size: size{W: islandWindowW, H: islandWindowH(s)}})
		line.Send(sel("setPath:"), cgPath(false, s.earEdge(e)))
		line.Send(sel("setFillColor:"), objc.ID(0))
		line.Send(sel("setStrokeColor:"), cgColor(p.text3))
		line.Send(sel("setLineWidth:"), earLine)
		line.Send(sel("setLineDashPattern:"), numbers(earDash, earDashGap))
		line.Send(sel("setContentsScale:"), scale)
		layer.Send(sel("addSublayer:"), line)
	}
	x, countX, y := s.earPlaces(e, g)
	pixel := func(v float64) float64 { return math.Round(v*scale) / scale }
	hand := newLayer("CALayer", rect{Origin: point{X: pixel(x), Y: pixel(y - earHand/2)}, Size: size{W: earHand, H: earHand}})
	hand.Send(sel("setContentsScale:"), scale)
	hand.Send(sel("setContents:"), n.handPicture(color, scale))
	layer.Send(sel("addSublayer:"), hand)
	count := newLayer("CATextLayer", rect{Origin: point{X: pixel(countX), Y: pixel(y - earPt/2 - 1.5)}, Size: size{W: float64(len(e.count()))*earDigit + 4, H: earPt + 4}})
	count.Send(sel("setString:"), str(e.count()))
	count.Send(sel("setFont:"), cls("NSFont").Send(sel("monospacedSystemFontOfSize:weight:"), earPt, earWeight))
	count.Send(sel("setFontSize:"), earPt)
	count.Send(sel("setForegroundColor:"), cgColor(color))
	count.Send(sel("setContentsScale:"), scale)
	layer.Send(sel("addSublayer:"), count)
	return layer
}

// handPicture is the ear's hand in color, drawn once and kept.
func (n *native) handPicture(color string, scale float64) objc.ID {
	return n.cards.get("hand "+color+"@"+strconv.FormatFloat(scale, 'g', -1, 64), func() objc.ID {
		svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" width="16" height="16"><path fill="` + color + `" d="` + earPalm + `"/><path fill="none" stroke="` + color + `" stroke-width="` + earFingerLine + `" stroke-linecap="round" d="` + earFingers + `"/></svg>`)
		data := cls("NSData").Send(sel("dataWithBytes:length:"), svg, uint64(len(svg)))
		runtime.KeepAlive(svg)
		img := cls("NSImage").Send(sel("alloc")).Send(sel("initWithData:"), data)
		if img == 0 {
			return 0
		}
		defer img.Send(sel("release"))
		return bitmap(earHand, earHand, scale, func() {
			withTransform(func(t objc.ID) {
				t.Send(sel("translateXBy:yBy:"), 0.0, earHand)
				t.Send(sel("scaleXBy:yBy:"), 1.0, -1.0)
			}, func() {
				img.Send(sel("drawInRect:fromRect:operation:fraction:"), square(earHand), rect{}, uint64(2), 1.0)
			})
		})
	})
}
