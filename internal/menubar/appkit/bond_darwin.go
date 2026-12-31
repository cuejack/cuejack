//go:build darwin

package appkit

import (
	"fmt"
	"maps"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"time"
	"unsafe"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/ebitengine/purego/objc"
)

// bondSheet is one image with every part of a winding in every state it needs
// (its standing parts, or the pieces it falls in), and where each lies in it.
// A layer shows its part by contentsRect, so a bond's images are one per
// colour and nothing is drawn while it moves.
type bondSheet struct {
	w, h  int // pixels
	k     float64
	cells [][]rect // by part and state, in pixels from the top left
	boxes []rect   // by part, in points on the card
}

// sheetOf lays parts out at k times their size and scale pixels a point, in
// rows.
func sheetOf(parts []bondPart, k, scale float64) *bondSheet {
	const gap = 2
	wide := int(160 * scale) // about as high as it is wide
	s := &bondSheet{k: k}
	x, y, row := gap, gap, 0
	for _, p := range parts {
		// Whole pixels, so an image stands on the screen's own.
		x0, y0 := math.Floor(p.box[0]*k*scale), math.Floor(p.box[1]*k*scale)
		w, h := int(math.Ceil((p.box[0]+p.box[2])*k*scale)-x0), int(math.Ceil((p.box[1]+p.box[3])*k*scale)-y0)
		s.boxes = append(s.boxes, rect{Origin: point{X: x0 / scale, Y: y0 / scale}, Size: size{W: float64(w) / scale, H: float64(h) / scale}})
		var cells []rect
		for range p.states() {
			if x+w+gap > wide {
				x, y, row = gap, y+row+gap, 0
			}
			cells = append(cells, rect{Origin: point{X: float64(x), Y: float64(y)}, Size: size{W: float64(w), H: float64(h)}})
			x, row = x+w+gap, max(row, h)
			s.w = max(s.w, x)
		}
		s.cells = append(s.cells, cells)
	}
	s.h = y + row + gap
	return s
}

// unit is the part's cell in state st as a contentsRect.
func (s *bondSheet) unit(part, st int) objc.ID {
	c := s.cells[part][st]
	r := rect{Origin: point{X: c.Origin.X / float64(s.w), Y: c.Origin.Y / float64(s.h)}, Size: size{W: c.Size.W / float64(s.w), H: c.Size.H / float64(s.h)}}
	return cls("NSValue").Send(sel("valueWithRect:"), r)
}

// bondImagesMost bounds the bonds' images: the three windings at two sizes, in
// the three images that each needs, for one scale fit.
const bondImagesMost = 18

// bondKit is a winding at one size and scale: its form, the sheets of the parts
// it stands in and the pieces it falls in.
type bondKit struct {
	form         *bondForm
	stand, falls *bondSheet
}

// bondImage names one image of a bond: its winding on a card of a size at a
// scale, the standing parts or the pieces, in one colour.
type bondImage struct {
	winding int
	card    extent
	scale   float64
	falls   bool
	tones   bondTones
}

func (b bondImage) kit() string {
	return strconv.Itoa(b.winding) + " " + strconv.FormatFloat(b.card.W, 'g', -1, 64) + "@" + strconv.FormatFloat(b.scale, 'g', -1, 64)
}

func (b bondImage) key() string {
	if b.falls {
		return "falls " + b.tones.name + " " + b.kit()
	}
	return "stand " + b.tones.name + " " + b.kit()
}

// bondImagesOf are the images that a card of size c needs for its bond; none
// when it shows none.
func bondImagesOf(card menubar.MotionCard, c extent, scale float64, reduce bool) (out []bondImage) {
	was, to := card.Was, card.Bond
	switch {
	case to.Waits(), to == menubar.BondRejected:
	case reduce, was == to, to == menubar.BondEnded && !was.Waits():
		return nil
	}
	add := func(falls bool, t bondTones) { out = append(out, bondImage{windingOf(card.Task), c, scale, falls, t}) }
	add(false, bondIron)
	if to == menubar.BondAllowed {
		add(true, bondIron)
		add(true, bondAsh)
	}
	return out
}

// bondsDrawn is what one drawing of bonds made: the kits and the images (each
// one reference), 0 for one that could not be made.
type bondsDrawn struct {
	kits   map[string]*bondKit
	images map[string]objc.ID
}

// onBondDraw, when set, is called for each image as it is drawn (a test's).
var onBondDraw func()

// drawBonds draws list on a thread of its own and sends it to done: the first
// drawing of a winding takes a tenth of a second, and seconds on a busy Mac,
// for which the menu bar must not stand still. It touches nothing of the
// native: only its own bitmaps.
func drawBonds(list []bondImage, done chan<- bondsDrawn) {
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pool := newObject("NSAutoreleasePool")
		out := bondsDrawn{map[string]*bondKit{}, map[string]objc.ID{}}
		for _, b := range list {
			kit := out.kits[b.kit()]
			if kit == nil {
				f := newBondForm(b.card.W >= 30, b.winding)
				k := b.card.W / f.card.W
				kit = &bondKit{form: f, stand: sheetOf(f.parts, k, b.scale), falls: sheetOf(f.pieces, k, b.scale)}
				out.kits[b.kit()] = kit
			}
			out.images[b.key()] = kit.draw(b)
		}
		pool.Send(sel("drain"))
		done <- out
	}()
}

// draw is b, one of kit's images.
func (kit *bondKit) draw(b bondImage) objc.ID {
	if onBondDraw != nil {
		onBondDraw()
	}
	sheet, parts := kit.stand, kit.form.parts
	if b.falls {
		sheet, parts = kit.falls, kit.form.pieces
	}
	return bitmap(float64(sheet.w)/b.scale, float64(sheet.h)/b.scale, b.scale, func() {
		for i, p := range parts {
			for j, st := range p.states() {
				cell := sheet.cells[i][j]
				withTransform(func(objc.ID) {}, func() {
					x, y := cell.Origin.X/b.scale, cell.Origin.Y/b.scale
					cls("NSBezierPath").Send(sel("clipRect:"), rect{Origin: point{X: x, Y: y}, Size: size{W: cell.Size.W / b.scale, H: cell.Size.H / b.scale}})
					t := cls("NSAffineTransform").Send(sel("transform"))
					t.Send(sel("translateXBy:yBy:"), x-sheet.boxes[i].Origin.X, y-sheet.boxes[i].Origin.Y)
					t.Send(sel("scaleBy:"), sheet.k)
					t.Send(sel("concat"))
					drawInk(kit.form.ink(p, st, b.tones))
				})
			}
		}
	})
}

// bondPicture is an image that was drawn (takeBonds), 0 when it is not there.
// Nothing here draws one.
func (n *native) bondPicture(b bondImage) objc.ID {
	return n.bonds.get(b.key(), func() objc.ID { return 0 })
}

// bondsMissing are the images of list, each once, that are not there.
func (n *native) bondsMissing(list []bondImage) (out []bondImage) {
	for _, b := range list {
		if n.bondPicture(b) == 0 && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// takeBonds keeps what a drawing has made, once it is done.
func (n *native) takeBonds() {
	select {
	case d := <-n.bondsDone:
		n.bondsDone = nil
		n.keepBonds(d)
	default:
	}
}

func (n *native) keepBonds(d bondsDrawn) {
	n.bonds.most = bondImagesMost
	if n.bondKits == nil {
		n.bondKits, n.bondsFailed = map[string]*bondKit{}, map[string]bool{}
	}
	maps.Copy(n.bondKits, d.kits)
	for key, img := range d.images {
		if img == 0 {
			// It is not tried again; the others are not touched.
			n.bondsFailed[key] = true
			fmt.Fprintf(os.Stderr, "menubar: the bond %q could not be drawn; approvals show their cards without it\n", key)
			continue
		}
		n.bonds.get(key, func() objc.ID { return img })
	}
}

// bondsWait asks for the images that the waiting approval play needs, as it
// will show on d, and reports whether it waits for them: at most bondDrawMost
// from when they were first asked for (motionQueue.asked, which goes with the
// play), and not for one that cannot be drawn. After that it shows its cards
// and words without the bond (undrawn); what is drawn later is there for the
// next play.
func (n *native) bondsWait(now time.Time, d islandDest, reduce bool) (waits, undrawn bool) {
	n.takeBonds()
	i := n.queue.approval()
	if i < 0 {
		return false, false
	}
	e := n.queue.pending[i]
	if p := n.play; p.route == routeIsland {
		if row, ok := n.queue.joined(p.event); ok {
			e = row
		}
	}
	need := islandBonds(e, d.screen, d.screen.pixels(), reduce)
	open := func() []bondImage {
		return slices.DeleteFunc(n.bondsMissing(need), func(b bondImage) bool { return n.bondsFailed[b.key()] })
	}
	if missing := open(); len(missing) > 0 {
		if n.queue.asked.IsZero() {
			n.queue.asked = now
		}
		if n.bondsDone == nil {
			draw := n.drawBonds
			if draw == nil {
				draw = drawBonds
			}
			n.bondsDone = make(chan bondsDrawn, 1)
			draw(missing, n.bondsDone)
			n.takeBonds() // a test's are there at once
		}
	}
	return len(open()) > 0 && now.Sub(n.queue.asked) < bondDrawMost, len(n.bondsMissing(need)) > 0
}

// islandBonds are the images that e, an approval play, needs on screen s.
func islandBonds(e menubar.MotionEvent, s islandScreen, scale float64, reduce bool) (out []bondImage) {
	one := oneCard(e)
	_, _, l := islandShapes(0, s.notch, s.notchH, s.band, one)
	c := islandRow.card
	if one {
		c = heroRow(l).card
	}
	for _, card := range e.Cards {
		out = append(out, bondImagesOf(card, c, scale, reduce)...)
	}
	return out
}

// drawInk draws a bond's strokes and fills.
func drawInk(list []bondInk) {
	for _, k := range list {
		b := cls("NSBezierPath").Send(sel("bezierPath"))
		// All points in one call: a sheet has tens of thousands.
		b.Send(sel("appendBezierPathWithPoints:count:"), unsafe.Pointer(&k.path[0]), int64(len(k.path)))
		if k.erase {
			ctx := cls("NSGraphicsContext").Send(sel("currentContext"))
			b.Send(sel("closePath"))
			ctx.Send(sel("setCompositingOperation:"), uint64(0)) // clear
			b.Send(sel("fill"))
			ctx.Send(sel("setCompositingOperation:"), uint64(2)) // source over
			continue
		}
		if k.fill != "" {
			b.Send(sel("closePath"))
			setColor(k.fill, k.alpha)
			b.Send(sel("fill"))
		}
		if k.stroke != "" {
			b.Send(sel("setLineCapStyle:"), uint64(1))
			b.Send(sel("setLineJoinStyle:"), uint64(1))
			setColor(k.stroke, k.alpha)
			strokePath(b, k.width)
		}
	}
}

// boundCard is an approval's card on its layers: a group that moves as one (it
// narrows and sinks) with the strands under the card, the card, its darkening
// and the strands over it, those clipped to the card's shape together.
type boundCard struct {
	n            *native
	kit          *bondKit  // nil when its images are not there: no bond shows
	image        bondImage // its size and winding, for picture
	scale, begin float64
	pace         float64 // how much of their time its motions take
	still        bool    // Reduce Motion, or a card that stands: the end alone
	card, clip   objc.ID
	under, over  objc.ID
	inner        objc.ID // over's strands, which draw in
	first, last  []func()
}

// set gives layer its value at the end, and what it was at the start for the
// head's snapshot.
func (b *boundCard) set(layer objc.ID, path string, first, last objc.ID) {
	put := func(v objc.ID) func() {
		return func() { layer.Send(sel("setValue:forKeyPath:"), v, str(path)) }
	}
	b.first, b.last = append(b.first, put(first)), append(b.last, put(last))
	put(last)()
}

// moves runs path on layer through values at times (from the card's start)
// and leaves it at the last one.
func (b *boundCard) moves(layer objc.ID, path string, at []time.Duration, values []objc.ID, steps bool) {
	b.set(layer, path, values[0], values[len(values)-1])
	if b.still {
		return
	}
	d := at[len(at)-1]
	times := make([]float64, len(at))
	for i, t := range at {
		times[i] = t.Seconds() / d.Seconds()
	}
	var a objc.ID
	if steps {
		// A discrete animation has one time more than values.
		times[0], times[len(times)-1] = 0, 1
		a = discrete(path, values[:len(values)-1], times, d.Seconds()*b.pace, 0)
	} else {
		a = keyframes(path, array(values), times, d.Seconds()*b.pace, 0)
	}
	a.Send(sel("setBeginTime:"), b.begin)
	a.Send(sel("setFillMode:"), str("backwards"))
	layer.Send(sel("addAnimation:forKey:"), a, str("bond "+path))
}

// curve runs path from from on for d along f (seconds in, a value out), its
// start held before.
func (b *boundCard) curve(layer objc.ID, path string, from, d time.Duration, f func(time.Duration) float64) {
	const steps = 14
	at, values := []time.Duration{0}, []objc.ID{number(f(0))}
	if from == 0 {
		at, values = nil, nil
	}
	for i := range steps + 1 {
		t := d * time.Duration(i) / steps
		at, values = append(at, from+t), append(values, number(f(t)))
	}
	b.moves(layer, path, at, values, false)
}

// swaps shows image first and, from each of at on, the next of values.
func (b *boundCard) swaps(layer objc.ID, path string, at []time.Duration, values []objc.ID) {
	if len(at) == 0 {
		b.set(layer, path, values[0], values[0])
		return
	}
	times := append([]time.Duration{0}, at...)
	b.moves(layer, path, append(times, at[len(at)-1]+20*time.Millisecond), append(values, values[len(values)-1]), true)
}

// bindCard fills group (the card's place, size c) with the card's face and
// what its approval does to it from start on, and returns it. sink is how far
// a rejected card goes down.
func (n *native) bindCard(group, face objc.ID, card menubar.MotionCard, c extent, round, scale, sink, start float64, reduce bool) *boundCard {
	b := &boundCard{n: n, scale: scale, begin: start, pace: 1}
	was, to := card.Was, card.Bond
	b.still = reduce || was == to
	comes := !was.Waits()
	bounds := rect{Size: size{W: c.W, H: c.H}}
	// about is a layer of the card's size that turns or scales about y (of its
	// height).
	about := func(parent objc.ID, y float64) objc.ID {
		l := newLayer("CALayer", bounds)
		l.Send(sel("setAnchorPoint:"), point{X: .5, Y: y})
		l.Send(sel("setPosition:"), point{X: c.W / 2, Y: c.H * y})
		parent.Send(sel("addSublayer:"), l)
		return l
	}
	const cardMiddle = .6
	b.under = about(group, bondMiddle)
	b.card = about(group, cardMiddle)
	b.card.Send(sel("setContentsScale:"), scale)
	b.card.Send(sel("setContents:"), face)
	images := bondImagesOf(card, c, scale, reduce)
	if len(images) == 0 {
		return b
	}
	b.image = images[0]
	if len(n.bondsMissing(images)) == 0 {
		b.kit = n.bondKits[b.image.kit()]
	}
	b.over = about(group, .5)
	b.inner = about(b.over, bondMiddle)
	// The clip is a hair wider than the card, so a strand's two drawings
	// overlap at its edge, and takes them composited, so it leaves no seam.
	const hair = .4
	b.clip = newLayer("CALayer", rect{Size: size{W: c.W + 2*hair, H: c.H + 2*hair}})
	b.clip.Send(sel("setAnchorPoint:"), point{X: .5, Y: (c.H*cardMiddle + hair) / (c.H + 2*hair)})
	b.clip.Send(sel("setPosition:"), point{X: c.W / 2, Y: c.H * cardMiddle})
	b.clip.Send(sel("setCornerRadius:"), round+hair)
	b.clip.Send(sel("setBackgroundColor:"), cgColor("#000000"))
	b.over.Send(sel("setMask:"), b.clip)

	k := c.W / bondCard(c.W >= 30).W
	scaled := func(from, d time.Duration, f func(time.Duration) float64) {
		// Not transform.scale: that scales z too, and Core Animation then
		// draws all that the layer holds at one pixel a point.
		for _, l := range []objc.ID{b.under, b.inner} {
			b.curve(l, "transform.scale.x", from, d, f)
			b.curve(l, "transform.scale.y", from, d, f)
		}
	}
	frac := func(t, from, d time.Duration) float64 { return clamp01((t - from).Seconds() / d.Seconds()) }
	const pulled = .03 // how much a rejection pulls
	drawIn := func() {
		for _, l := range []objc.ID{b.under, b.inner} {
			setKey(l, "transform.scale.x", 1-bondDrawn)
			setKey(l, "transform.scale.y", 1-bondDrawn)
		}
	}

	binds := func() {
		scaled(bondGrow-10*time.Millisecond, bondBind-bondGrow+10*time.Millisecond, func(t time.Duration) float64 {
			return 1 - bondDrawn*cubicInOut(frac(t, 0, bondBind-bondGrow+10*time.Millisecond))
		})
	}

	if to == menubar.BondAllowed {
		if comes {
			// Its wait was never told: it binds, and lets go at once. The bond
			// that stands and the one that falls each have their layers.
			under, inner := b.under, b.inner
			shown := func(from, to float64) {
				b.under, b.inner = about(under, bondMiddle), about(inner, bondMiddle)
				for _, l := range []objc.ID{b.under, b.inner} {
					b.swaps(l, "opacity", []time.Duration{bondBind}, []objc.ID{number(from), number(to)})
				}
			}
			shown(1, 0)
			if b.kit != nil {
				b.stand(was, to, k)
			}
			binds()
			shown(0, 1)
			// The release alone starts later and runs faster, not what the
			// caller adds.
			defer func(begin float64) { b.begin, b.pace = begin, 1 }(b.begin)
			b.begin, b.pace = b.begin+bondBind.Seconds(), bondQuick.Seconds()/bondAllow.Seconds()
		}
		if b.kit != nil {
			b.fall(k)
		}
		scaled(0, 120*time.Millisecond, func(t time.Duration) float64 {
			return 1 - bondDrawn*(1-cubicOut(frac(t, 0, 120*time.Millisecond)))
		})
		b.curve(b.card, "transform.translation.y", bondSettles, 220*time.Millisecond, func(t time.Duration) float64 {
			return -k * math.Sin(math.Pi*frac(t, 0, 220*time.Millisecond))
		})
		return b
	}
	if b.kit != nil {
		b.stand(was, to, k)
	}
	switch to {
	case menubar.BondEnded:
		for _, l := range []objc.ID{b.under, b.over} {
			b.curve(l, "opacity", 0, bondFade, func(t time.Duration) float64 { return 1 - cubicOut(frac(t, 0, bondFade)) })
		}
		drawIn()
	case menubar.BondRejected:
		at, had := time.Duration(0), 1-bondDrawn
		if comes {
			at, had = bondGrow, 1
		}
		pull := func(t time.Duration) float64 {
			return .5*cubicIn(frac(t, 260*time.Millisecond, 140*time.Millisecond)) + .5*cubicIn(frac(t, 520*time.Millisecond, 140*time.Millisecond))
		}
		over := 660 * time.Millisecond
		scaled(at, over, func(t time.Duration) float64 { return had + (1-bondDrawn-pulled-had)*pull(t) })
		b.curve(group, "transform.scale.x", at, over, func(t time.Duration) float64 { return 1 - .05*pull(t) })
		dark := newLayer("CALayer", bounds)
		dark.Send(sel("setCornerRadius:"), round)
		dark.Send(sel("setBackgroundColor:"), cgColor("#0b0d0c"))
		b.card.Send(sel("addSublayer:"), dark)
		b.curve(dark, "opacity", at+300*time.Millisecond, 500*time.Millisecond, func(t time.Duration) float64 {
			return .42 * cubicOut(frac(t, 0, 500*time.Millisecond))
		})
		b.curve(group, "transform.translation.y", at+bondSinks, bondReject-bondSinks, func(t time.Duration) float64 {
			return sink * cubicIn(frac(t, 0, bondReject-bondSinks))
		})
	default:
		if comes {
			binds()
		} else {
			drawIn()
		}
		if to == menubar.BondOwner && !comes && !b.still {
			// The card stirs against the bond, which holds; the clip goes with
			// the card.
			for _, l := range []objc.ID{b.card, b.clip} {
				b.curve(l, "transform.rotation.z", 0, bondStir, func(t time.Duration) float64 {
					s := frac(t, 0, bondStir)
					return -4 * deg * math.Sin(s*math.Pi*2.2) * (1 - s)
				})
				b.curve(l, "transform.translation.y", 0, bondStir, func(t time.Duration) float64 {
					return -1.4 * k * math.Sin(math.Pi*frac(t, 0, bondStir))
				})
			}
		}
	}
	return b
}

// picture is the card's bond in one colour, standing or as its pieces.
func (b *boundCard) picture(falls bool, t bondTones) objc.ID {
	b.image.falls, b.image.tones = falls, t
	return b.n.bondPicture(b.image)
}

// layer is a part's layer on the card, showing sheet's picture.
func (b *boundCard) layer(parent objc.ID, sheet *bondSheet, part int) objc.ID {
	l := newLayer("CALayer", sheet.boxes[part])
	l.Send(sel("setContentsScale:"), b.scale)
	parent.Send(sel("addSublayer:"), l)
	return l
}

// stand adds the standing parts: they grow along their way when the bond
// comes, a rejection's more strands after it.
func (b *boundCard) stand(was, to menubar.Bond, k float64) {
	f, sheet := b.kit.form, b.kit.stand
	iron := b.picture(false, bondIron)
	comes, rejected := !was.Waits() && was != to, to == menubar.BondRejected
	moreAt := time.Duration(0)
	if comes {
		moreAt = bondGrow
	}
	// grownAt is when the bond's growth (or a rejection's) has come to g.
	grownAt := func(g float64, more bool) time.Duration {
		d := bondGrow
		if more {
			d = 360 * time.Millisecond
		}
		at := time.Duration((1 - math.Cbrt(1-clamp01(g))) * float64(d))
		if more {
			at += moreAt
		}
		return at
	}
	for i, p := range f.parts {
		if p.more && !rejected {
			continue
		}
		parent := b.under
		if p.over {
			parent = b.inner
		}
		l := b.layer(parent, sheet, i)
		b.set(l, "contents", iron, iron)
		// Its gaps: each comes with the pass over it.
		first, show := 0, []objc.ID{}
		var at []time.Duration
		for j, c := range p.cuts {
			switch {
			case c.more && !rejected:
			case c.more == p.more && comes || c.more && !b.still:
				at = append(at, max(grownAt(c.at, c.more), time.Duration(len(at)+1)*time.Millisecond))
				show = append(show, sheet.unit(i, p.state(j+1, false)))
			default:
				first = j + 1
			}
		}
		if len(show) > 0 {
			first = min(first, len(p.cuts)-len(show))
		}
		b.swaps(l, "contentsRect", at, append([]objc.ID{sheet.unit(i, p.state(first, false))}, show...))
		if b.still || !(comes || p.more) {
			continue
		}
		// It grows: a stroke along its centre line uncovers it.
		from, d := time.Duration(0), bondGrow
		if p.more {
			from, d = moreAt, 360*time.Millisecond
		}
		begins, ends := grownAt(p.grows[0], p.more), grownAt(p.grows[1], p.more)
		mask := newLayer("CAShapeLayer", rect{Size: sheet.boxes[i].Size})
		mask.Send(sel("setPath:"), b.wayOf(p, sheet.boxes[i], k))
		mask.Send(sel("setFillColor:"), objc.ID(0))
		mask.Send(sel("setStrokeColor:"), cgColor("#000000"))
		reach := growReach
		if p.shadow {
			reach = shadowReach
		}
		mask.Send(sel("setLineWidth:"), 2*reach*k)
		mask.Send(sel("setLineJoin:"), str("round"))
		l.Send(sel("setMask:"), mask)
		b.curve(mask, "strokeEnd", begins, max(ends-begins, 20*time.Millisecond), func(t time.Duration) float64 {
			if t >= ends-begins {
				return 1
			}
			g := cubicOut((begins + t - from).Seconds() / d.Seconds())
			return clamp01((g - p.grows[0]) / (p.grows[1] - p.grows[0]))
		})
		// The head's snapshot draws no masks: nothing of it is there before.
		b.first = append(b.first, func() { l.Send(sel("setOpacity:"), float32(0)) })
		b.last = append(b.last, func() { l.Send(sel("setOpacity:"), float32(1)) })
	}
}

// growReach is how far to each side the stroke that uncovers a strand
// reaches: past its longest thorn; a shadow has none.
const growReach, shadowReach = 3.8, 2.4

// wayOf is the centre line of a part in its box, going on a little past its
// ends so that a thorn there is uncovered too.
func (b *boundCard) wayOf(p bondPart, box rect, k float64) objc.ID {
	const past = 2.5
	list := b.kit.form.strands[p.on].p[p.from : p.to+1]
	a, z := list[0], list[len(list)-1]
	at := func(op byte, x, y float64) pathStep {
		return pathStep{op, []float64{x*k - box.Origin.X, y*k - box.Origin.Y}}
	}
	steps := []pathStep{at('M', a.x-a.tx*past, a.y-a.ty*past)}
	for i := 0; i < len(list); i += 3 {
		steps = append(steps, at('L', list[i].x, list[i].y))
	}
	return cgPath(false, append(steps, at('L', z.x, z.y), at('L', z.x+z.tx*past, z.y+z.ty*past)))
}

// fall lets the bond go: its pieces, the tip's first, loosen, fall, turn to
// ash and are gone; what is left always ends in a point.
func (b *boundCard) fall(k float64) {
	f, sheet := b.kit.form, b.kit.falls
	stands, iron, ash := b.picture(false, bondIron), b.picture(true, bondIron), b.picture(true, bondAsh)
	for i, p := range f.parts {
		if !p.shadow || p.more {
			continue
		}
		l := b.layer(b.inner, b.kit.stand, i)
		b.set(l, "contents", stands, stands)
		b.set(l, "contentsRect", b.kit.stand.unit(i, 0), b.kit.stand.unit(i, 0))
		// The shadow goes with the first strand's end, and then all of it.
		b.curve(l, "opacity", bondLetsGo, bondUncoil, func(t time.Duration) float64 { return 1 - t.Seconds()/bondUncoil.Seconds() })
	}
	for i, p := range f.pieces {
		parent := b.under
		if p.over {
			parent = b.inner
		}
		l := b.layer(parent, sheet, i)
		at, before, x, y := f.released(p)
		// Its image: a gap closes when the pass over it has faded, its tip
		// shows when the piece before it goes.
		left := len(p.cuts)
		state := func(tip bool) objc.ID { return sheet.unit(i, p.state(left, tip)) }
		show, times := []objc.ID{state(false)}, []time.Duration{}
		step := func(t time.Duration) {
			if n := len(times); n > 0 && t <= times[n-1] {
				t = times[n-1] + time.Millisecond
			}
			times = append(times, t)
		}
		gone := func(c bondCut) time.Duration {
			return bondLetsGo + time.Duration((1-c.along)*float64(bondUncoil)) + 170*time.Millisecond
		}
		tip := p.tail == 0
		for left > 0 || !tip {
			if !tip && (left == 0 || before <= gone(p.cuts[left-1])) {
				tip = true
				step(before)
			} else {
				step(gone(p.cuts[left-1]))
				left--
			}
			show = append(show, state(tip))
		}
		b.swaps(l, "contentsRect", times, show)
		const ashen, thin = 200 * time.Millisecond, 100 * time.Millisecond
		b.moves(l, "contents", []time.Duration{0, at, at + ashen, bondAllow}, []objc.ID{iron, iron, ash, ash}, false)
		b.moves(l, "opacity", []time.Duration{0, at + thin, at + bondFalls, bondAllow}, []objc.ID{number(1), number(1), number(0), number(0)}, false)
		var ages []time.Duration
		var dx, dy []objc.ID
		add := func(t, age time.Duration) {
			x, y := f.drift(x, y, age)
			ages, dx, dy = append(ages, t), append(dx, number(x*k)), append(dy, number(y*k))
		}
		add(0, 0)
		for age := time.Duration(0); age < bondFalls; age += 40 * time.Millisecond {
			add(at+age, age)
		}
		add(at+bondFalls, bondFalls)
		add(bondAllow, bondFalls)
		b.moves(l, "transform.translation.x", ages, dx, false)
		b.moves(l, "transform.translation.y", ages, dy, false)
	}
}

// shots are the group's look before and after for the head's snapshots, which
// draw no masks, and how its layers are set again after them.
func (b *boundCard) shots() (before, after, settle func()) {
	run := func(list []func(), masked bool) func() {
		return func() {
			if b.over != 0 {
				m := objc.ID(0)
				if masked {
					m = b.clip
				}
				b.over.Send(sel("setMask:"), m)
			}
			for _, f := range list {
				f()
			}
		}
	}
	return run(b.first, false), run(b.last, false), run(b.last, true)
}
