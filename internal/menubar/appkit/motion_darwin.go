//go:build darwin

package appkit

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"runtime"
	"strconv"
	"structs"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The menu bar icon's motion: the mark drawn
// as Core Animation layers in the status button, the packet pop at a deal,
// the turn at a report, the hop while a need waits, the star turning while
// an executor works; every play also plays in the island at the top of
// the screen (island_darwin.go) or as a strip in the widened item. The render server runs every
// animation: the app adds them and sleeps (no frame timer).

// The paths of assets/brand/menubar-working.svg, 18×18, y down.
var markCard = []pathStep{
	{'M', []float64{3.528, 2.496}},
	{'L', []float64{11.353, 0.832}},
	{'C', []float64{12.164, 0.66, 12.96, 1.177, 13.132, 1.988}},
	{'L', []float64{15.627, 13.725}},
	{'C', []float64{15.8, 14.536, 15.282, 15.332, 14.472, 15.504}},
	{'L', []float64{6.647, 17.168}},
	{'C', []float64{5.836, 17.34, 5.04, 16.823, 4.868, 16.012}},
	{'L', []float64{2.373, 4.275}},
	{'C', []float64{2.2, 3.464, 2.718, 2.668, 3.528, 2.496}},
	{'Z', nil},
}
var markStar = []pathStep{
	{'M', []float64{10.33, 11.529}},
	{'L', []float64{8.814, 11.851}},
	{'L', []float64{8.459, 10.181}},
	{'L', []float64{7.19, 11.323}},
	{'L', []float64{6.152, 10.171}},
	{'L', []float64{7.421, 9.029}},
	{'L', []float64{5.797, 8.501}},
	{'L', []float64{6.276, 7.027}},
	{'L', []float64{7.9, 7.555}},
	{'L', []float64{7.545, 5.884}},
	{'L', []float64{9.062, 5.562}},
	{'L', []float64{9.417, 7.232}},
	{'L', []float64{10.686, 6.09}},
	{'L', []float64{11.723, 7.242}},
	{'L', []float64{10.454, 8.384}},
	{'L', []float64{12.078, 8.912}},
	{'L', []float64{11.599, 10.386}},
	{'L', []float64{9.975, 9.858}},
	{'Z', nil},
}

// starCenter is the mean of the star's vertices: the star is symmetric, so
// it is the center it turns about.
func starCenter() (x, y float64) {
	n := 0.
	for _, s := range markStar {
		if len(s.p) == 2 {
			x, y, n = x+s.p[0], y+s.p[1], n+1
		}
	}
	return x / n, y / n
}

// rotated returns steps turned by deg degrees (clockwise on screen, y
// down) about (cx, cy).
func rotated(steps []pathStep, deg, cx, cy float64) []pathStep {
	s, c := math.Sincos(deg * math.Pi / 180)
	out := make([]pathStep, len(steps))
	for i, st := range steps {
		p := make([]float64, len(st.p))
		for j := 0; j+1 < len(st.p); j += 2 {
			x, y := st.p[j]-cx, st.p[j+1]-cy
			p[j], p[j+1] = cx+x*c-y*s, cy+x*s+y*c
		}
		out[i] = pathStep{st.op, p}
	}
	return out
}

// Palette:
// the badge as assets/brand/menubar-needs-you*.
type palette struct {
	tint, badge, badgeMark, raised, text, text2, text3, live, fail, chip string
	// glow is the burn's ember, during the
	// burn only.
	glow string
	// surface is what a mini card sits on: the raised surface, or the
	// menu bar (its opposite of tint).
	surface string
}

var (
	darkPalette  = paletteOf("#ffffff", menubar.DefaultTheme().Colors, menubar.FixedDark)
	lightPalette = paletteOf("#000000", menubar.Light, menubar.FixedLight)
)

func paletteOf(tint string, c menubar.Colors, f menubar.FixedColors) palette {
	return palette{tint: tint, badge: c.Needs, badgeMark: c.OnNeeds, raised: c.Raised, text: c.Text, text2: c.Text2, text3: c.Text3, live: c.Live, fail: c.Fail, chip: c.Chip, surface: c.Raised, glow: f.EmberGlow}
}

func paletteFor(dark bool) palette {
	if dark {
		return darkPalette
	}
	return lightPalette
}

// Core Animation's clock, for begin times.
var caNow func() float64

// cfRetain and cfRelease take and give back one reference to a Core
// Foundation object (a CGImage the island owns).
var cfRetain, cfRelease func(objc.ID)

type frameRange struct {
	_                   structs.HostLayout
	Min, Max, Preferred float32
}

func loadQuartzCore() error {
	lib, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		return fmt.Errorf("menubar: load QuartzCore: %w", err)
	}
	purego.RegisterLibFunc(&caNow, lib, "CACurrentMediaTime")
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		return fmt.Errorf("menubar: load CoreFoundation: %w", err)
	}
	purego.RegisterLibFunc(&cfRetain, cf, "CFRetain")
	purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
	// The island blurs its snapshots with Core Image.
	if _, err := purego.Dlopen("/System/Library/Frameworks/CoreImage.framework/CoreImage", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		return fmt.Errorf("menubar: load CoreImage: %w", err)
	}
	return nil
}

func number(v float64) objc.ID { return cls("NSNumber").Send(sel("numberWithDouble:"), v) }
func array(ids []objc.ID) objc.ID {
	a := cls("NSArray").Send(sel("arrayWithObjects:count:"), ids, uint64(len(ids)))
	runtime.KeepAlive(ids)
	return a
}
func numbers(vs ...float64) objc.ID {
	ids := make([]objc.ID, len(vs))
	for i, v := range vs {
		ids[i] = number(v)
	}
	return array(ids)
}

func nsColor(hex string, alpha float64) objc.ID {
	v, _ := strconv.ParseUint(hex[1:], 16, 32)
	return cls("NSColor").Send(sel("colorWithSRGBRed:green:blue:alpha:"), float64(v>>16&255)/255, float64(v>>8&255)/255, float64(v&255)/255, alpha)
}
func cgColor(hex string) objc.ID { return nsColor(hex, 1).Send(sel("CGColor")) }

// cgPath draws subpaths into one CGPath, even-odd when asked. The path
// object is autoreleased with its NSBezierPath; layers and arrays retain it.
func cgPath(evenOdd bool, subpaths ...[]pathStep) objc.ID {
	b := cls("NSBezierPath").Send(sel("bezierPath"))
	for _, steps := range subpaths {
		for _, s := range steps {
			switch s.op {
			case 'M':
				b.Send(sel("moveToPoint:"), point{X: s.p[0], Y: s.p[1]})
			case 'L':
				b.Send(sel("lineToPoint:"), point{X: s.p[0], Y: s.p[1]})
			case 'C':
				b.Send(sel("curveToPoint:controlPoint1:controlPoint2:"), point{X: s.p[4], Y: s.p[5]}, point{X: s.p[0], Y: s.p[1]}, point{X: s.p[2], Y: s.p[3]})
			case 'Z':
				b.Send(sel("closePath"))
			}
		}
	}
	if evenOdd {
		b.Send(sel("setWindingRule:"), uint64(1))
	}
	return b.Send(sel("CGPath"))
}

func roundedPath(x, y, w, h, r float64) objc.ID {
	return cls("NSBezierPath").Send(sel("bezierPathWithRoundedRect:xRadius:yRadius:"), rect{Origin: point{X: x, Y: y}, Size: size{W: w, H: h}}, r, r)
}

func newLayer(class string, frame rect) objc.ID {
	l := cls(class).Send(sel("layer"))
	l.Send(sel("setFrame:"), frame)
	return l
}
func square(s float64) rect { return rect{Size: size{W: s, H: s}} }

func timing(x1, y1, x2, y2 float32) objc.ID {
	return cls("CAMediaTimingFunction").Send(sel("functionWithControlPoints::::"), x1, y1, x2, y2)
}

var (
	easeOut = func() objc.ID { return timing(.2, .8, .2, 1) }
	easeIn  = func() objc.ID { return timing(.4, 0, 1, 1) }
	spring  = func() objc.ID { return timing(.34, 1.56, .64, 1) }
	linear  = func() objc.ID { return timing(0, 0, 1, 1) }
)

// keyframes is one keyframe animation; delay starts it later on the
// layer's clock, holding its first value until then.
func keyframes(path string, values objc.ID, times []float64, seconds, delay float64, timings ...objc.ID) objc.ID {
	a := cls("CAKeyframeAnimation").Send(sel("animationWithKeyPath:"), str(path))
	a.Send(sel("setValues:"), values)
	a.Send(sel("setKeyTimes:"), numbers(times...))
	a.Send(sel("setDuration:"), seconds)
	if len(timings) > 0 {
		a.Send(sel("setTimingFunctions:"), array(timings))
	}
	if delay > 0 {
		a.Send(sel("setBeginTime:"), caNow()+delay)
		a.Send(sel("setFillMode:"), str("backwards"))
	}
	return a
}

// transaction applies f without implicit animations.
func transaction(f func()) {
	ca := cls("CATransaction")
	ca.Send(sel("begin"))
	ca.Send(sel("setDisableActions:"), true)
	f()
	ca.Send(sel("commit"))
}

func setKey(layer objc.ID, path string, v float64) {
	layer.Send(sel("setValue:forKeyPath:"), number(v), str(path))
}

const deg = math.Pi / 180

// The mark's layers: lift (the hop) holds turn (the report turn), which
// holds the pop's ghost cards, the swarm's fan of three and the body
// (card, star, badge).
type markLayers struct {
	root, lift, turn, body, ghost1, ghost2 objc.ID
	fan                                    [3]objc.ID
	fill, line, star                       objc.ID
	badgeRim, badgeFill, badgeMark         objc.ID
	built                                  bool
	state                                  string
	dark, spin, hop, lifted                bool
	x                                      float64
	// turnAt is when the star's turn began (Core Animation's clock), so
	// a kick starts where the turn is.
	turnAt float64
	// until is when the one-shot that plays ends (the same clock).
	until float64
}

func (n *native) buildMark() {
	m := &n.mark
	host := n.button.Send(sel("layer"))
	m.root = newLayer("CALayer", square(18))
	m.root.Send(sel("retain"))
	// Paths are y down; flip when the button's layer is not.
	m.root.Send(sel("setGeometryFlipped:"), !objc.Send[bool](host, sel("contentsAreFlipped")))
	m.lift = newLayer("CALayer", square(18))
	m.turn = newLayer("CALayer", square(18))
	m.body = newLayer("CALayer", square(18))
	m.ghost1 = newLayer("CAShapeLayer", square(18))
	m.ghost2 = newLayer("CAShapeLayer", square(18))
	m.fill = newLayer("CAShapeLayer", square(18))
	m.line = newLayer("CAShapeLayer", square(18))
	m.star = newLayer("CAShapeLayer", square(18))
	m.badgeRim = newLayer("CAShapeLayer", square(18))
	m.badgeFill = newLayer("CAShapeLayer", square(18))
	m.badgeMark = newLayer("CAShapeLayer", square(18))
	card := cgPath(false, markCard)
	for i := range m.fan {
		// The fan turns about the card's foot.
		f := newLayer("CAShapeLayer", square(18))
		f.Send(sel("setAnchorPoint:"), point{X: .5, Y: 17.0 / 18})
		f.Send(sel("setPosition:"), point{X: 9, Y: 17})
		f.Send(sel("setPath:"), card)
		f.Send(sel("setOpacity:"), float32(0))
		m.fan[i] = f
	}
	m.ghost1.Send(sel("setPath:"), card)
	m.ghost1.Send(sel("setOpacity:"), float32(0))
	m.ghost2.Send(sel("setPath:"), card)
	m.ghost2.Send(sel("setFillColor:"), objc.ID(0))
	m.ghost2.Send(sel("setLineWidth:"), 1.2)
	m.ghost2.Send(sel("setOpacity:"), float32(0))
	setKey(m.ghost2, "transform.translation.x", 1.2)
	setKey(m.ghost2, "transform.translation.y", -1.2)
	m.fill.Send(sel("setPath:"), cgPath(true, markCard, markStar))
	m.fill.Send(sel("setFillRule:"), str("even-odd"))
	m.line.Send(sel("setPath:"), card)
	m.line.Send(sel("setFillColor:"), objc.ID(0))
	m.line.Send(sel("setLineWidth:"), 1.4)
	m.line.Send(sel("setLineJoin:"), str("round"))
	m.star.Send(sel("setPath:"), cgPath(false, markStar))
	m.badgeRim.Send(sel("setPath:"), roundedPath(10, 10, 8, 8, 4).Send(sel("CGPath")))
	m.badgeRim.Send(sel("setFillColor:"), cgColor("#ffffff"))
	m.badgeFill.Send(sel("setPath:"), roundedPath(10.8, 10.8, 6.4, 6.4, 3.2).Send(sel("CGPath")))
	bang := roundedPath(13.5, 12, 1, 2.5, .25)
	bang.Send(sel("appendBezierPath:"), roundedPath(13.5, 15.1, 1, 1, .25))
	m.badgeMark.Send(sel("setPath:"), bang.Send(sel("CGPath")))
	for _, l := range []objc.ID{m.fill, m.line, m.star} {
		m.body.Send(sel("addSublayer:"), l)
	}
	for _, l := range []objc.ID{m.fan[0], m.fan[1], m.fan[2], m.ghost2, m.ghost1, m.body} {
		m.turn.Send(sel("addSublayer:"), l)
	}
	m.lift.Send(sel("addSublayer:"), m.turn)
	for _, l := range []objc.ID{m.badgeRim, m.badgeFill, m.badgeMark} {
		m.lift.Send(sel("addSublayer:"), l)
	}
	m.root.Send(sel("addSublayer:"), m.lift)
	host.Send(sel("addSublayer:"), m.root)
	m.built = true
}

// markPlace puts the mark at the item's right end, centered vertically.
func (n *native) markPlace(length float64) {
	bounds := objc.Send[rect](n.button.Send(sel("layer")), sel("bounds"))
	h := bounds.Size.H
	if h <= 0 {
		h = 22
	}
	n.mark.x = length - markInset
	n.mark.root.Send(sel("setFrame:"), rect{Origin: point{X: n.mark.x, Y: math.Round((h - markSide) / 2)}, Size: size{W: markSide, H: markSide}})
}

// applyMark draws the mark's state. spin turns the star; hop makes a need
// hop, lifted holds it lifted and tilted (Reduce Motion); settle is how
// the card leaves a need that ended (settleOf).
func (n *native) applyMark(state string, dark, spin, hop, lifted bool, settle string) {
	m := &n.mark
	if !m.built {
		n.buildMark()
		m.state = ""
	}
	if m.state == state && m.dark == dark && m.spin == spin && m.hop == hop && m.lifted == lifted {
		return
	}
	p := paletteFor(dark)
	transaction(func() {
		m.root.Send(sel("setHidden:"), false)
		tint := cgColor(p.tint)
		for _, l := range []objc.ID{m.fill, m.star, m.ghost1, m.fan[0], m.fan[1], m.fan[2]} {
			l.Send(sel("setFillColor:"), tint)
		}
		m.line.Send(sel("setStrokeColor:"), tint)
		m.ghost2.Send(sel("setStrokeColor:"), tint)
		m.badgeFill.Send(sel("setFillColor:"), cgColor(p.badge))
		m.badgeMark.Send(sel("setFillColor:"), cgColor(p.badgeMark))
		idle := state == "idle"
		m.fill.Send(sel("setHidden:"), idle)
		m.line.Send(sel("setHidden:"), !idle)
		m.star.Send(sel("setHidden:"), !idle)
		for _, l := range []objc.ID{m.badgeRim, m.badgeFill, m.badgeMark} {
			l.Send(sel("setHidden:"), state != "needs-you")
		}
		if spin != m.spin {
			if spin {
				m.fill.Send(sel("addAnimation:forKey:"), starTurn(), str("turn"))
				m.turnAt = caNow()
			} else {
				m.fill.Send(sel("removeAnimationForKey:"), str("turn"))
			}
		}
		up := hop || lifted
		setKey(m.lift, "transform.translation.y", map[bool]float64{true: -2}[up])
		setKey(m.lift, "transform.rotation.z", map[bool]float64{true: -6 * deg}[up])
		switch settle {
		case settleMove:
			// The card lowers from its lift and tilt to its place.
			s := settleLength.Seconds()
			m.lift.Send(sel("addAnimation:forKey:"), keyframes("transform.translation.y", numbers(-2, 0), []float64{0, 1}, s, 0, easeOut()), str("settle-y"))
			m.lift.Send(sel("addAnimation:forKey:"), keyframes("transform.rotation.z", numbers(-6*deg, 0), []float64{0, 1}, s, 0, easeOut()), str("settle-r"))
		case settleFade:
			m.body.Send(sel("addAnimation:forKey:"), keyframes("opacity", numbers(.35, 1), []float64{0, 1}, reducedFade.Seconds(), 0, linear()), str("fade"))
		}
		if hop != m.hop {
			if hop {
				a := keyframes("transform.translation.y", numbers(-2, -5, -2, -3, -2, -2), []float64{0, .12, .24, .31, .38, 1}, 1.4, 0, easeOut(), easeOut(), easeOut(), easeOut(), linear())
				a.Send(sel("setRepeatCount:"), float32(math.Inf(1)))
				m.lift.Send(sel("addAnimation:forKey:"), a, str("hop"))
			} else {
				m.lift.Send(sel("removeAnimationForKey:"), str("hop"))
			}
		}
	})
	m.state, m.dark, m.spin, m.hop, m.lifted = state, dark, spin, hop, lifted
}

// starTurn turns the star hole one sixth of a turn per 2 s (a turn in 12
// s; the star repeats every 60°) at most 15 frames a second.
func starTurn() objc.ID {
	cx, cy := starCenter()
	var paths []objc.ID
	var times []float64
	for a := 0; a <= 60; a += 5 {
		paths = append(paths, cgPath(true, markCard, rotated(markStar, float64(a), cx, cy)))
		times = append(times, float64(a)/60)
	}
	anim := keyframes("path", array(paths), times, 2, 0)
	anim.Send(sel("setRepeatCount:"), float32(math.Inf(1)))
	if objc.Send[bool](anim, sel("respondsToSelector:"), sel("setPreferredFrameRateRange:")) {
		anim.Send(sel("setPreferredFrameRateRange:"), frameRange{Min: 8, Max: 15, Preferred: 15})
	}
	return anim
}

// shoot adds a one-shot's animation to the mark's layer l. It begins now
// (else Core Animation would start it at the next commit), so until is when
// the mark's one-shot ends.
func (m *markLayers) shoot(l, a objc.ID, key string) {
	begin := objc.Send[float64](a, sel("beginTime"))
	if begin == 0 {
		begin = caNow()
		a.Send(sel("setBeginTime:"), begin)
	}
	m.until = max(m.until, begin+objc.Send[float64](a, sel("duration")))
	l.Send(sel("addAnimation:forKey:"), a, str(key))
}

// markEvent plays the mark's one-shot: the packet pop at a deal (a fan of
// three when it deals a swarm), the turn at a report, a ghost that lifts
// and burns at a cancel, the star's kick at a start; under Reduce Motion a
// 120 ms fade. It starts from the still mark: in the island a play follows
// another without an end between them, and a burnt ghost keeps its mask.
func (n *native) markEvent(e menubar.MotionEvent, reduce bool) {
	m := &n.mark
	if !m.built {
		return
	}
	n.stopShots()
	if e.Kind == menubar.MotionApproval || e.Kind == menubar.MotionNeed {
		return // the mark has no motion for it; a need hops
	}
	if reduce {
		m.shoot(m.body, keyframes("opacity", numbers(.35, 1), []float64{0, 1}, reducedFade.Seconds(), 0, linear()), "fade")
		return
	}
	switch e.Kind {
	case menubar.MotionDeal:
		if len(e.Swarms) > 0 {
			n.fanPop()
			return
		}
		t := []float64{0, .12, .36, 1}
		m.shoot(m.ghost1, keyframes("opacity", numbers(0, .85, .85, 0), t, cardPop.Seconds(), 0), "pop-o")
		m.shoot(m.ghost1, keyframes("transform.translation.x", numbers(0, 0, 3.4, 7), t, cardPop.Seconds(), 0, linear(), spring(), easeOut()), "pop-x")
		m.shoot(m.ghost1, keyframes("transform.translation.y", numbers(0, 0, -3.4, -6), t, cardPop.Seconds(), 0, linear(), spring(), easeOut()), "pop-y")
		m.shoot(m.ghost1, keyframes("transform.rotation.z", numbers(0, 0, 10*deg, 16*deg), t, cardPop.Seconds(), 0, linear(), spring(), easeOut()), "pop-r")
		m.shoot(m.ghost2, keyframes("opacity", numbers(0, .45, .45, 0), []float64{0, .12, .6, 1}, cardPop.Seconds(), 0), "pop-o")
		m.shoot(m.body, keyframes("transform.scale", numbers(.9, 1.05, 1), []float64{0, .36, 1}, cardPop.Seconds(), 0, spring(), easeOut()), "pop")
	case menubar.MotionCancel:
		n.ghostBurn()
	case menubar.MotionStart:
		n.starKick()
	default:
		m.shoot(m.turn, keyframes("transform.scale.x", numbers(1, .02, 1.06, 1), []float64{0, .46, .85, 1}, turnLength.Seconds(), 0, easeIn(), easeOut(), easeOut()), "turn")
	}
}

// fanPop is a swarm's deal on the mark: three ghost cards fan out from the
// card's foot, fanStagger apart, and fade (fanLength).
func (n *native) fanPop() {
	m := &n.mark
	for i, r := range []float64{-18, 0, 18} {
		t := []float64{0, .25, .6, 1}
		at := float64(i) * fanStagger.Seconds()
		f := m.fan[i]
		m.shoot(f, keyframes("opacity", numbers(0, .8, .8, 0), t, fanLength.Seconds(), at), "fan-o")
		m.shoot(f, keyframes("transform.rotation.z", numbers(0, r*.4*deg, r*deg, r*1.15*deg), t, fanLength.Seconds(), at, easeOut(), easeOut(), easeOut()), "fan-r")
		m.shoot(f, keyframes("transform.translation.y", numbers(0, -2, -4, -5), t, fanLength.Seconds(), at, easeOut(), easeOut(), easeOut()), "fan-y")
	}
	m.shoot(m.body, keyframes("transform.scale", numbers(.92, 1.04, 1), []float64{0, .4, 1}, fanLength.Seconds(), 0, easeOut(), easeOut()), "pop")
}

// ghostBurn is a cancel on the mark: a ghost card lifts as at a deal
// (ghostLift), then burns away in the mark's one color (the burn's frames as
// its mask).
func (n *native) ghostBurn() {
	m := &n.mark
	lift, burn := ghostLift.Seconds(), burnLength.Seconds()
	total := lift + burn
	t := []float64{0, lift / total, 1}
	m.shoot(m.ghost1, keyframes("opacity", numbers(0, .85, .85), t, total, 0), "pop-o")
	m.shoot(m.ghost1, keyframes("transform.translation.x", numbers(0, 3.4, 3.4), t, total, 0, easeOut(), linear()), "pop-x")
	m.shoot(m.ghost1, keyframes("transform.translation.y", numbers(0, -3.4, -3.4), t, total, 0, easeOut(), linear()), "pop-y")
	m.shoot(m.ghost1, keyframes("transform.rotation.z", numbers(0, 10*deg, 10*deg), t, total, 0, easeOut(), linear()), "pop-r")
	scale := n.scale()
	side := int(math.Round(18 * scale))
	masks, _ := n.burnImages(side, side, scale, 0, "#ffffff")
	if masks == nil {
		return
	}
	mask := newLayer("CALayer", square(18))
	mask.Send(sel("setContentsScale:"), scale)
	mask.Send(sel("setContents:"), masks[0])
	times := burnTimes()
	a := discrete("contents", masks, times, burn, lift)
	a.Send(sel("setFillMode:"), str("both"))
	a.Send(sel("setRemovedOnCompletion:"), false)
	m.shoot(mask, a, "burn")
	m.ghost1.Send(sel("setMask:"), mask)
}

// starKick is a start on the mark: the star turns one sixth of a turn
// (kickLength, ease-out) from where its slow turn is, and lands where the turn
// will be, so the turn goes on without a jump (the star repeats every
// 60°).
func (n *native) starKick() {
	m := &n.mark
	layer, card := m.fill, true
	if m.state == "idle" {
		layer, card = m.star, false
	}
	from, gain := 0., 60.
	if m.spin && layer == m.fill {
		from = math.Mod(caNow()-m.turnAt, 2) / 2 * 60
		gain += kickLength.Seconds() * 30 // the turn's 30° a second
	}
	cx, cy := starCenter()
	var paths []objc.ID
	var times []float64
	for a := 0.; ; a += 5 {
		if a > gain {
			a = gain
		}
		star := rotated(markStar, from+a, cx, cy)
		if card {
			paths = append(paths, cgPath(true, markCard, star))
		} else {
			paths = append(paths, cgPath(false, star))
		}
		times = append(times, a/gain)
		if a == gain {
			break
		}
	}
	k := keyframes("path", array(paths), times, kickLength.Seconds(), 0)
	k.Send(sel("setTimingFunction:"), easeOut())
	m.shoot(layer, k, "kick")
}

// logoImage is a harness logo as an NSImage: in one color when mono is
// set, else in its maker's color, text for "currentColor". It is kept for
// the process lifetime; 0 for an unknown harness.
func (n *native) logoImage(harness, mono, text string) objc.ID {
	l, ok := n.plugins.Logo(harness)
	if !ok {
		return 0
	}
	fill := l.Fill
	switch {
	case mono != "":
		fill = mono
	case fill == "currentColor":
		fill = text
	}
	key := harness + fill
	if img, ok := n.logos[key]; ok {
		return img
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24"><path fill="` + fill + `" fill-rule="evenodd" d="` + l.D + `"/></svg>`)
	data := cls("NSData").Send(sel("dataWithBytes:length:"), svg, uint64(len(svg)))
	runtime.KeepAlive(svg)
	img := cls("NSImage").Send(sel("alloc")).Send(sel("initWithData:"), data)
	if img == 0 && !n.logoMissing {
		n.logoMissing = true
		fmt.Fprintln(os.Stderr, "menubar: a harness logo could not be drawn; mini cards show its initial")
	}
	if n.logos == nil {
		n.logos = map[string]objc.ID{}
	}
	n.logos[key] = img
	return img
}

// logoLayer is a harness logo of side s at (x, y), or its initial.
func (n *native) logoLayer(harness, color string, x, y, s float64, p palette, scale float64) objc.ID {
	if img := n.logoImage(harness, color, p.text); img != 0 {
		l := newLayer("CALayer", rect{Origin: point{X: x, Y: y}, Size: size{W: s, H: s}})
		l.Send(sel("setContents:"), img)
		l.Send(sel("setContentsGravity:"), str("resizeAspect"))
		l.Send(sel("setContentsScale:"), scale)
		return l
	}
	t := newLayer("CATextLayer", rect{Origin: point{X: x, Y: y - 1}, Size: size{W: s, H: s + 2}})
	initial := "?"
	if harness != "" {
		initial = string([]rune(harness)[:1])
	}
	t.Send(sel("setString:"), str(initial))
	t.Send(sel("setFontSize:"), s*.8)
	t.Send(sel("setAlignmentMode:"), str("center"))
	t.Send(sel("setForegroundColor:"), cgColor(p.text2))
	t.Send(sel("setContentsScale:"), scale)
	return t
}

// The "+N" of the hidden cards: its weight, and its width measured with
// its font (2 pt to spare) so any count fits.
const moreWeight = 0.3

func (r miniRow) moreWidth(e menubar.MotionEvent) float64 {
	_, hidden, _ := r.cards(e)
	m := more(hidden)
	if m == "" {
		return 0
	}
	return textWidth(m, r.fontPt, moreWeight) + 2
}

func (r miniRow) width(e menubar.MotionEvent) float64 {
	cards, _, front := r.cards(e)
	_, _, w := r.layout(cards, r.decked(e.Kind), r.moreWidth(e), front)
	return w
}

// textWidth is the width of s in the monospaced system font of size pt.
func textWidth(s string, pt, weight float64) float64 {
	font := cls("NSFont").Send(sel("monospacedSystemFontOfSize:weight:"), pt, weight)
	key, err := exportedString("NSFontAttributeName")
	if err != nil || font == 0 {
		return math.Ceil(float64(len([]rune(s))) * pt * .65)
	}
	attrs := cls("NSDictionary").Send(sel("dictionaryWithObject:forKey:"), font, key)
	return math.Ceil(objc.Send[size](str(s), sel("sizeWithAttributes:"), attrs).W)
}

// cardLayer is one mini card at its place: the anchor below the card so a
// hand's turn fans it, its chip, edge and harness logo.
func (n *native) cardLayer(r miniRow, c rowCard, at cardPlace, x, y float64, edge objc.ID, p palette, scale float64) objc.ID {
	l := newLayer("CALayer", rect{Size: size{W: r.card.W, H: r.card.H}})
	l.Send(sel("setAnchorPoint:"), point{X: .5, Y: at.pivotOf()})
	l.Send(sel("setPosition:"), point{X: x + at.x + r.card.W/2, Y: y + at.y + r.card.H*at.pivotOf()})
	if at.rot != 0 {
		setKey(l, "transform.rotation.z", at.rot)
	}
	l.Send(sel("setCornerRadius:"), r.radius)
	l.Send(sel("setBorderWidth:"), r.edge)
	l.Send(sel("setBorderColor:"), edge)
	if r.mono == "" {
		l.Send(sel("setBackgroundColor:"), cgColor(p.chip))
	}
	l.Send(sel("addSublayer:"), n.logoLayer(c.Harness, r.mono, (r.card.W-r.logo)/2, (r.card.H-r.logo)/2, r.logo, p, scale))
	return l
}

// edges of a mini card: working (live, or the strip's one color), queued
// (text3, or the one color faint), done and failed.
func (r miniRow) edges(p palette) (live, queued, done, failed objc.ID) {
	if r.mono != "" {
		one := cgColor(r.mono)
		return one, nsColor(r.mono, .35).Send(sel("CGColor")), one, cgColor(p.fail)
	}
	return cgColor(p.live), cgColor(p.text3), cgColor(p.text), cgColor(p.fail)
}

// fillRow adds the strip's row layers to parent at (x, y) and their
// animations: the hand on the table stands dim; a deal pops each new card
// out of the deck, cardStagger apart; a report turns each face up, its
// edge becoming done, or the whole card failed, edge-on; a cancel burns each card to its
// ash outline; a start gives each card its working face with one breath.
// (The strip has no Reduce Motion form: it routes to the mark.)
func (n *native) fillRow(parent objc.ID, r miniRow, e menubar.MotionEvent, x, y float64, p palette, scale float64, delay float64) {
	cards, hidden, front := r.cards(e)
	moreW := r.moreWidth(e)
	places, moreX, _ := r.layout(cards, r.decked(e.Kind), moreW, front)
	if r.decked(e.Kind) {
		parent.Send(sel("addSublayer:"), n.logoLayer(e.Caller, r.mono, x, y+(r.card.H-r.deck)/2, r.deck, p, scale))
	}
	live, queued, done, failedEdge := r.edges(p)
	k := 0 // the play's own cards, for the stagger
	for i, c := range cards {
		at := places[i]
		// Each card keeps its own queued edge; a started card is no
		// longer queued and takes the working face.
		edge := live
		if c.Queued {
			edge = queued
		}
		failed := e.Kind == menubar.MotionReport && c.Failed() && !c.held
		if e.Kind == menubar.MotionReport && !c.held {
			edge = done
			if failed {
				edge = failedEdge
			}
		}
		l := n.cardLayer(r, c, at, x, y, edge, p, scale)
		var rose objc.ID
		if failed {
			rose = n.failFace(r, c, p, scale)
			l.Send(sel("addSublayer:"), rose)
		}
		parent.Send(sel("addSublayer:"), l)
		if c.held {
			l.Send(sel("setOpacity:"), float32(.55))
			continue
		}
		start := delay + float64(k)*cardStagger.Seconds()
		k++
		switch e.Kind {
		case menubar.MotionDeal:
			deckX := x - (x + at.x)
			t := []float64{0, .3, 1}
			l.Send(sel("addAnimation:forKey:"), keyframes("transform.translation.x", numbers(deckX, deckX*.3, 0), t, cardPop.Seconds(), start, spring(), easeOut()), str("deal-x"))
			l.Send(sel("addAnimation:forKey:"), keyframes("transform.scale", numbers(.6, .95, 1), t, cardPop.Seconds(), start, spring(), easeOut()), str("deal-s"))
			l.Send(sel("addAnimation:forKey:"), keyframes("opacity", numbers(0, 1, 1), t, cardPop.Seconds(), start, linear(), linear()), str("deal-o"))
		case menubar.MotionReport:
			l.Send(sel("addAnimation:forKey:"), keyframes("transform.scale.x", numbers(1, .05, 1.06, 1), []float64{0, .46, .85, 1}, turnLength.Seconds(), start, easeIn(), easeOut(), easeOut()), str("turn"))
			from := live
			if c.Queued {
				from = queued
			}
			l.Send(sel("addAnimation:forKey:"), discrete("borderColor", []objc.ID{from, edge}, []float64{0, .46, 1}, turnLength.Seconds(), start), str("face"))
			if rose != 0 {
				rose.Send(sel("addAnimation:forKey:"), discrete("opacity", []objc.ID{number(0), number(1)}, []float64{0, .46, 1}, turnLength.Seconds(), start), str("face"))
			}
		case menubar.MotionStart:
			// The first breath: the queued face gives way to the working
			// one, and the card breathes in once.
			l.Send(sel("addAnimation:forKey:"), discrete("borderColor", []objc.ID{queued, live}, []float64{0, .01, 1}, breathLength.Seconds(), start), str("face"))
			l.Send(sel("addAnimation:forKey:"), keyframes("opacity", numbers(.45, 1), []float64{0, 1}, breathLength.Seconds(), start, timing(.42, 0, .58, 1)), str("breath"))
		case menubar.MotionCancel:
			n.burnCard(l, r, c, scale, p, start)
			parent.Send(sel("addSublayer:"), n.ashLayer(r, at, x, y, p, 0, start+burnLength.Seconds()))
		}
	}
	if m := more(hidden); m != "" {
		t := newLayer("CATextLayer", rect{Origin: point{X: x + moreX, Y: y + (r.card.H-r.fontPt-3)/2}, Size: size{W: moreW, H: r.fontPt + 3}})
		t.Send(sel("setString:"), str(m))
		t.Send(sel("setFont:"), cls("NSFont").Send(sel("monospacedSystemFontOfSize:weight:"), r.fontPt, moreWeight))
		t.Send(sel("setFontSize:"), r.fontPt)
		color := p.text2
		if r.mono != "" {
			color = r.mono
		}
		t.Send(sel("setForegroundColor:"), cgColor(color))
		t.Send(sel("setContentsScale:"), scale)
		parent.Send(sel("addSublayer:"), t)
	}
}

// discrete is a keyframe animation that steps between values (n values,
// n+1 key times).
func discrete(path string, values []objc.ID, times []float64, seconds, delay float64) objc.ID {
	a := keyframes(path, array(values), times, seconds, delay)
	a.Send(sel("setCalculationMode:"), str("discrete"))
	return a
}

// failFace is a failure's face on a mini card: the whole
// card in the failure's color, nothing of it outside the card. A NOGO is
// the card reversed, its logo upside down; a failed task has a cross where
// the logo was.
func (n *native) failFace(r miniRow, c rowCard, p palette, scale float64) objc.ID {
	face := newLayer("CALayer", rect{Size: size{W: r.card.W, H: r.card.H}})
	face.Send(sel("setCornerRadius:"), r.radius)
	face.Send(sel("setBackgroundColor:"), cgColor(p.fail))
	if c.ResultFace() == ownerview.FaceFail {
		const side = 5.0
		x := newLayer("CAShapeLayer", rect{Origin: point{X: (r.card.W - side) / 2, Y: (r.card.H - side) / 2}, Size: size{W: side, H: side}})
		x.Send(sel("setPath:"), cgPath(false, []pathStep{{'M', []float64{.6, .6}}, {'L', []float64{4.4, 4.4}}, {'M', []float64{4.4, .6}}, {'L', []float64{.6, 4.4}}}))
		x.Send(sel("setStrokeColor:"), cgColor(p.surface))
		x.Send(sel("setLineWidth:"), 1.4)
		x.Send(sel("setLineCap:"), str("round"))
		face.Send(sel("addSublayer:"), x)
		return face
	}
	logo := n.logoLayer(c.Harness, p.surface, (r.card.W-r.logo)/2, (r.card.H-r.logo)/2, r.logo, p, scale)
	setKey(logo, "transform.rotation.z", math.Pi)
	face.Send(sel("addSublayer:"), logo)
	return face
}

// ashLayer is a canceled card's ash outline: a dashed
// text3 edge, no fill, no logo; it shows from `from` seconds on, or at
// once with opacity 1.
func (n *native) ashLayer(r miniRow, at cardPlace, x, y float64, p palette, opacity float32, from float64) objc.ID {
	a := newLayer("CAShapeLayer", rect{Size: size{W: r.card.W, H: r.card.H}})
	a.Send(sel("setAnchorPoint:"), point{X: .5, Y: at.pivotOf()})
	a.Send(sel("setPosition:"), point{X: x + at.x + r.card.W/2, Y: y + at.y + r.card.H*at.pivotOf()})
	if at.rot != 0 {
		setKey(a, "transform.rotation.z", at.rot)
	}
	e := r.edge / 2
	a.Send(sel("setPath:"), roundedPath(e, e, r.card.W-2*e, r.card.H-2*e, r.radius).Send(sel("CGPath")))
	a.Send(sel("setFillColor:"), objc.ID(0))
	color := cgColor(p.text3)
	if r.mono != "" {
		color = nsColor(r.mono, .45).Send(sel("CGColor"))
	}
	a.Send(sel("setStrokeColor:"), color)
	a.Send(sel("setLineWidth:"), r.edge*.8)
	dash, gap, phase := ashDash(r.card.W-2*e, r.card.H-2*e, r.radius)
	a.Send(sel("setLineDashPattern:"), numbers(dash, gap))
	a.Send(sel("setLineDashPhase:"), phase)
	a.Send(sel("setOpacity:"), opacity)
	if opacity == 0 {
		show := discrete("opacity", []objc.ID{number(0), number(1)}, []float64{0, .01, 1}, islandAshIn.Seconds(), from)
		show.Send(sel("setFillMode:"), str("forwards"))
		show.Send(sel("setRemovedOnCompletion:"), false)
		a.Send(sel("addAnimation:forKey:"), show, str("ash"))
	}
	return a
}

// burnCard burns card l away (the simplified burn): its mask steps
// through the frames of the face that stays, an ember layer through the
// glowing band; both are images drawn once per size and color. The card
// stays gone at the end.
func (n *native) burnCard(l objc.ID, r miniRow, c rowCard, scale float64, p palette, start float64) {
	ember := p.glow
	if r.mono != "" {
		ember = r.mono
	}
	w, h := int(math.Round(r.card.W*scale)), int(math.Round(r.card.H*scale))
	masks, embers := n.burnImages(w, h, scale, r.radius, ember)
	if masks == nil {
		return
	}
	bounds := rect{Size: size{W: r.card.W, H: r.card.H}}
	// The card's edge moves to a layer under the ember: a layer's own
	// border draws above its sublayers and would cover the last ember
	// as a line of edge.
	edge := newLayer("CALayer", bounds)
	edge.Send(sel("setCornerRadius:"), r.radius)
	edge.Send(sel("setBorderWidth:"), r.edge)
	edge.Send(sel("setBorderColor:"), l.Send(sel("borderColor")))
	l.Send(sel("setBorderWidth:"), 0.0)
	l.Send(sel("addSublayer:"), edge)
	glow := newLayer("CALayer", bounds)
	glow.Send(sel("setContentsScale:"), scale)
	l.Send(sel("addSublayer:"), glow)
	mask := newLayer("CALayer", bounds)
	mask.Send(sel("setContentsScale:"), scale)
	mask.Send(sel("setContents:"), masks[0])
	l.Send(sel("setMask:"), mask)
	times := burnTimes()
	for _, x := range []struct {
		layer  objc.ID
		images []objc.ID
	}{{mask, masks}, {glow, embers}} {
		a := discrete("contents", x.images, times, burnLength.Seconds(), start)
		a.Send(sel("setFillMode:"), str("both"))
		a.Send(sel("setRemovedOnCompletion:"), false)
		x.layer.Send(sel("addAnimation:forKey:"), a, str("burn"))
	}
}

// burnImages are the burn's frames of a w×h pixel card at scale, with
// corners of radius pt, as images: the masks (opaque where the face
// stays) and the ember bands in color; islands under 2×2 pt are dropped.
// They are kept for the process lifetime, per size, radius and color.
func (n *native) burnImages(w, h int, scale, radius float64, color string) (masks, embers []objc.ID) {
	key := fmt.Sprintf("%dx%d r%g %s", w, h, radius*scale, color)
	if b, ok := n.burns[key]; ok {
		return b[0], b[1]
	}
	v, _ := strconv.ParseUint(color[1:], 16, 32)
	rgb := [3]uint8{uint8(v >> 16), uint8(v >> 8), uint8(v)}
	island := int(math.Round(burnIsland * scale))
	for _, f := range burnFrames(w, h, radius*scale, island) {
		m, e := image.NewNRGBA(image.Rect(0, 0, w, h)), image.NewNRGBA(image.Rect(0, 0, w, h))
		for i := range f.keep {
			if f.keep[i] {
				m.Pix[i*4], m.Pix[i*4+1], m.Pix[i*4+2], m.Pix[i*4+3] = 255, 255, 255, 255
			}
			if f.ember[i] {
				e.Pix[i*4], e.Pix[i*4+1], e.Pix[i*4+2], e.Pix[i*4+3] = rgb[0], rgb[1], rgb[2], 255
			}
		}
		mi, ei := cgImage(m), cgImage(e)
		if mi == 0 || ei == 0 {
			if !n.burnMissing {
				n.burnMissing = true
				fmt.Fprintln(os.Stderr, "menubar: a burn frame could not be drawn; canceled cards show their ash outline only")
			}
			return nil, nil
		}
		masks, embers = append(masks, mi), append(embers, ei)
	}
	if n.burns == nil {
		n.burns = map[string][2][]objc.ID{}
	}
	n.burns[key] = [2][]objc.ID{masks, embers}
	return masks, embers
}

// cgImage is img as a CGImage, through PNG and NSImage (as the logos are
// drawn); the NSImage is kept, and with it the CGImage. 0 when it cannot
// be made.
func cgImage(img image.Image) objc.ID {
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return 0
	}
	b := buf.Bytes()
	data := cls("NSData").Send(sel("dataWithBytes:length:"), b, uint64(len(b)))
	runtime.KeepAlive(b)
	ns := cls("NSImage").Send(sel("alloc")).Send(sel("initWithData:"), data)
	if ns == 0 {
		return 0
	}
	return ns.Send(sel("CGImageForProposedRect:context:hints:"), uintptr(0), objc.ID(0), objc.ID(0))
}

// motionPlay is the play in progress (kind "": none): its kind and where it
// plays (route; what to undo), and until when it runs: the island's is zero
// until it leaves (motionDecision.leave).
type motionPlay struct {
	until time.Time
	strip bool
	kind  string
	route string
	dest  islandDest // the display it plays on, resolved at its start
	// event is the play's event, for the play log when it ends early.
	event menubar.MotionEvent
	// In the island: when everything the play shows has ended
	// (islandPlan.last).
	last time.Time
}

// over reports whether the play has run its time at now.
func (p motionPlay) over(now time.Time) bool { return !p.until.IsZero() && !now.Before(p.until) }

// tickClock is one moment on the two clocks a play uses: the tick's and
// the layers'. A tick reads them once, together, before anything else.
type tickClock struct {
	now   time.Time
	layer float64
}

func readClock() tickClock {
	layer := caNow()
	return tickClock{time.Now(), layer}
}

// wall is the layer clock's moment at on the tick's clock.
func (c tickClock) wall(at float64) time.Time {
	return c.now.Add(time.Duration((at - c.layer) * float64(time.Second)))
}

func (n *native) scale() float64 {
	w := n.button.Send(sel("window"))
	if w == 0 {
		return 2
	}
	return objc.Send[float64](w, sel("backingScaleFactor"))
}

// reducedEnter fades a layer in from at on (the layer clock; Reduce Motion:
// reducedFade), not there before.
func reducedEnter(l objc.ID, at float64) {
	in := keyframes("opacity", numbers(0, 1), []float64{0, 1}, reducedFade.Seconds(), 0, linear())
	in.Send(sel("setBeginTime:"), at)
	in.Send(sel("setFillMode:"), str("backwards"))
	l.Send(sel("addAnimation:forKey:"), in, str("in"))
}

// reducedLeave fades a layer out from at on (the layer clock) and keeps it
// so. It holds its end only: holding its start would hide a fade in.
func reducedLeave(l objc.ID, at float64) {
	leave := keyframes("opacity", numbers(1, 0), []float64{0, 1}, reducedFade.Seconds(), 0, easeIn())
	leave.Send(sel("setBeginTime:"), at)
	leave.Send(sel("setFillMode:"), str("forwards"))
	leave.Send(sel("setRemovedOnCompletion:"), false)
	l.Send(sel("addAnimation:forKey:"), leave, str("out"))
}

// playStrip widens the item to a strip that plays the row left of the
// mark. The width changes in one step at the start and at the end: the
// length of a status item is not animatable, and a frame timer is not
// used; the cards and the mark move.
func (n *native) playStrip(e menubar.MotionEvent, dark bool) time.Duration {
	p := paletteFor(dark)
	w := stripRow.width(e)
	length := 24 + w + 4
	n.item.Send(sel("setLength:"), length)
	n.markPlace(length)
	host := n.button.Send(sel("layer"))
	bounds := objc.Send[rect](host, sel("bounds"))
	h := bounds.Size.H
	if h <= 0 {
		h = 22
	}
	transaction(func() {
		if n.strip != 0 {
			n.strip.Send(sel("removeFromSuperlayer"))
			n.strip.Send(sel("release"))
		}
		n.strip = newLayer("CALayer", rect{Origin: point{X: 3, Y: math.Round((h - stripRow.card.H) / 2)}, Size: size{W: w, H: stripRow.card.H}})
		n.strip.Send(sel("retain"))
		n.strip.Send(sel("setGeometryFlipped:"), !objc.Send[bool](host, sel("contentsAreFlipped")))
		row := stripRow
		row.mono = p.tint
		n.fillRow(n.strip, row, e, 0, 0, p, n.scale(), .05)
		host.Send(sel("addSublayer:"), n.strip)
	})
	return stripLength(e.Kind, len(e.Cards))
}

// endPlay undoes a play once: the island leaves or the item narrows, and
// the mark's one-shots stop.
func (n *native) endPlay(now time.Time) {
	if n.play.kind == "" {
		return
	}
	if n.play.strip {
		if n.strip != 0 {
			transaction(func() {
				n.strip.Send(sel("removeFromSuperlayer"))
			})
			n.strip.Send(sel("release"))
			n.strip = 0
		}
		n.item.Send(sel("setLength:"), float64(24))
		n.markPlace(24)
	}
	was := n.play
	n.stopShots()
	n.play = motionPlay{}
	n.queue.ended(now)
	if was.route == routeIsland {
		n.endIsland(was.over(now))
	}
}

// stopShots removes the mark's one-shot animations (pop, fan, ghost burn,
// kick, turn, fade).
func (n *native) stopShots() {
	m := &n.mark
	if !m.built {
		return
	}
	m.until = 0
	transaction(func() {
		for _, k := range []string{"pop-o", "pop-x", "pop-y", "pop-r"} {
			m.ghost1.Send(sel("removeAnimationForKey:"), str(k))
		}
		m.ghost1.Send(sel("setMask:"), objc.ID(0))
		for _, f := range m.fan {
			f.Send(sel("removeAllAnimations"))
		}
		m.fill.Send(sel("removeAnimationForKey:"), str("kick"))
		m.star.Send(sel("removeAnimationForKey:"), str("kick"))
		m.ghost2.Send(sel("removeAnimationForKey:"), str("pop-o"))
		m.body.Send(sel("removeAnimationForKey:"), str("pop"))
		m.body.Send(sel("removeAnimationForKey:"), str("fade"))
		m.turn.Send(sel("removeAnimationForKey:"), str("turn"))
	})
}

// reduceMotion is the system's Reduce Motion setting.
func reduceMotion() bool {
	return objc.Send[bool](cls("NSWorkspace").Send(sel("sharedWorkspace")), sel("accessibilityDisplayShouldReduceMotion"))
}

// itemPlace samples the status item's window: its raw occlusion and, only
// when it is not occluded, its place (itemInBar). An occluded item is
// parked wherever it is, so its sample reads no screen and no geometry.
func (n *native) itemPlace() (inBar, occluded bool) {
	w := n.button.Send(sel("window"))
	if w == 0 {
		return false, false
	}
	if uint64(w.Send(sel("occlusionState")))&2 == 0 {
		return false, true
	}
	list := cls("NSScreen").Send(sel("screens"))
	count := objc.Send[uint64](list, sel("count"))
	screens := make([]rect, 0, count)
	for i := range count {
		screens = append(screens, objc.Send[rect](list.Send(sel("objectAtIndex:"), i), sel("frame")))
	}
	// The mark's rect: where markPlace puts it in the button (at the
	// button's right end before the mark is built), on screen.
	bounds := objc.Send[rect](n.button, sel("bounds"))
	x := n.mark.x
	if !n.mark.built {
		x = bounds.Size.W - markInset
	}
	in := rect{Origin: point{X: x, Y: (bounds.Size.H - markSide) / 2}, Size: size{W: markSide, H: markSide}}
	inWindow := objc.Send[rect](n.button, sel("convertRect:toView:"), in, objc.ID(0))
	mark := objc.Send[rect](w, sel("convertRectToScreen:"), inWindow)
	return itemInBar(objc.Send[rect](w, sel("frame")), mark, screens, notchRects()), false
}

// gate is what the icon may do now (gateOf).
func (n *native) gate() motionGate { return gateOf(n.model, n.open.Load(), n.look) }

// motionTick runs once per event-loop pass: it carries out motionStep
// and logs its notes and the play it starts.
func (n *native) motionTick(c tickClock) {
	now := c.now
	defer n.earTakesClicks(now)
	n.earCovered = n.earCovered && n.earWanted().on() // whatever plays now
	s := n.motionStep(now)
	if s.end {
		n.endPlay(now)
	}
	for _, note := range s.notes {
		n.log(note)
	}
	if s.leave {
		n.play.until = now.Add(n.leaveIsland(c.layer))
	}
	if !s.ok {
		n.earTick(c)
		return
	}
	g, e := s.g, s.e
	if g.visible {
		n.markEvent(e, g.reduce)
	}
	switch s.route {
	case routeStrip:
		n.play.until = now.Add(n.playStrip(e, n.look.dark))
	case routeIsland:
		if s.how == stageOpen {
			n.playIsland(e, s.d, g.reduce)
		} else {
			n.followIsland(n.play.event, s.how, g.reduce)
		}
		n.play.last = c.wall(n.stage.sc.start).Add(n.stage.sc.plan.last)
		n.sayIsland(n.stage.sc.text.spoken())
	default:
		n.play.until = now.Add(400 * time.Millisecond) // Reduce Motion with the strip: the mark's fade only
	}
	outcome := outDispatch
	if s.how == stageJoin {
		outcome = outJoin
	}
	why := ""
	if s.undrawn {
		why = "undrawn" // it shows without its bond (bondsWait)
	}
	note := noteOf(e, g, outcome, why)
	note.route, note.d, note.checked = s.route, s.d, true
	note.window, note.frame = n.playWindow(s.route)
	n.log(note)
}

// playWindow is the window a play of route shows in: its number and frame.
func (n *native) playWindow(route string) (int64, rect) {
	w := n.button.Send(sel("window"))
	switch route {
	case routeIsland:
		w = n.island
	}
	if w == 0 {
		return 0, rect{}
	}
	return int64(w.Send(sel("windowNumber"))), objc.Send[rect](w, sel("frame"))
}

// log writes a note to the play log (none without a writer: tests).
func (n *native) log(p playNote) {
	if n.logLine != nil {
		n.logLine(p.line())
	}
}

// motionDecision is the tick's one decision (motionStep), with its own
// typed data: the gate, whether the running play ends, the destination
// when it was resolved, the play that starts now (ok) on its route, and
// the notes for the play log: an early end, then each dropped play, with
// the reason.
type motionDecision struct {
	g       motionGate
	end     bool
	d       islandDest
	checked bool
	e       menubar.MotionEvent
	route   string
	ok      bool
	// how an island play comes on: it opens the island, follows the play
	// there or joins its row (then e is what joins; the play's event is
	// the whole row). leave: the island's play leaves now. undrawn: the
	// approval play that starts lacks an image of its bonds.
	how     string
	leave   bool
	undrawn bool
	notes   []playNote
}

// note adds a note about e at outcome for reason, with the decision's
// destination when it was resolved.
func (s *motionDecision) note(e menubar.MotionEvent, route, outcome, reason string) {
	p := noteOf(e, s.g, outcome, reason)
	p.route, p.d, p.checked = route, s.d, s.checked
	s.notes = append(s.notes, p)
}

// destWhy is why a destination takes no play: no display read, a
// full-screen app, or (for a running play) another display.
func destWhy(d islandDest) string {
	switch {
	case !d.known:
		return "unknown"
	case d.full:
		return "full"
	}
	return "display"
}

// motionStep is the tick's one decision, in this order, whenever a play
// runs or one is pending (no other place decides eligibility):
//
//  1. The gate: Off or the popover open ends the running play and drops
//     every pending one. Past the gate every kind has a route (island,
//     strip or the mark).
//  2. The destination is resolved once, fresh (islandDest).
//  3. From that one value: the running play ends when it is over, a
//     guard changed (motionGate.cancels), its route changed, or its
//     display shows a full-screen app or stopped being the destination
//     (islandDest.leaves); on a full-screen or unknown destination every
//     pending play is dropped (on another open display they wait).
//  4. Only then the timing guards decide whether the next play starts now
//     (ok), on its route, on that same destination: beside a running play
//     in the island the buffer (follow); else the merge window and, but
//     for the island, the gap.
func (n *native) motionStep(now time.Time) (s motionDecision) {
	g, prev := n.gate(), n.played
	n.played = g
	s.g = g
	running := n.play.kind != ""
	if !running && len(n.queue.pending) == 0 {
		return s
	}
	// The running play's end: its time is over (no note), or why it ends
	// early.
	ends := func(why string) {
		s.end = true
		if !n.play.over(now) {
			s.note(n.play.event, n.play.route, outEnd, why)
		}
	}
	// 1.
	if why := g.holds(); why != "" {
		if running {
			ends(g.cancels(prev))
		}
		// With the setting Off nothing plays and no drop is logged.
		for _, e := range n.queue.pending {
			if why != "off" {
				s.note(n.queue.row(e), routeNone, outDrop, why)
			}
		}
		n.queue.drop(nil)
		return s
	}
	// In Strip an approval beside a visible item, and every need, has no place.
	n.queue.drop(func(e menubar.MotionEvent) bool {
		none := g.route(e.Kind) == routeNone
		if none {
			s.note(n.queue.row(e), routeNone, outDrop, "strip")
		}
		return none
	})
	if !running && len(n.queue.pending) == 0 {
		return s
	}
	// 2.
	s.d, s.checked = n.where(), true
	// 3.
	if running {
		switch {
		case n.play.over(now):
			s.end = true
		case g.cancels(prev) != "":
			ends(g.cancels(prev))
		case g.moves(n.play.kind, n.play.route):
			ends("route")
		case n.play.dest.leaves(s.d):
			ends(destWhy(s.d))
		}
	}
	if !s.d.open() {
		for _, e := range n.queue.pending {
			s.note(n.queue.row(e), g.route(e.Kind), outDrop, destWhy(s.d))
		}
		n.queue.drop(nil)
		return s
	}
	// 4.
	waits, undrawn := n.bondsWait(now, s.d, g.reduce)
	if running && !s.end {
		if n.play.route == routeIsland {
			n.follow(now, &s, waits)
			s.undrawn = s.ok && s.e.Kind == menubar.MotionApproval && undrawn
		}
		return s
	}
	gap := playGap
	if len(n.queue.pending) > 0 && g.route(n.queue.pending[0].Kind) == routeIsland {
		gap = 0
	}
	if running || waits && n.queue.pending[0].Kind == menubar.MotionApproval {
		return s
	}
	if s.e, s.ok = n.queue.next(now, gap); !s.ok {
		return s
	}
	s.route, s.how, s.undrawn = g.route(s.e.Kind), stageOpen, s.e.Kind == menubar.MotionApproval && undrawn
	// The play keeps its kind, route, display and event; motionTick adds
	// its length once it is drawn.
	n.play = motionPlay{strip: s.route == routeStrip, kind: s.e.Kind, route: s.route, dest: s.d, event: s.e}
	return s
}

// follow is the island's buffer beside the play that shows, decided anew at
// each tick from what shows and what waits: nothing happens until everything
// that play shows has ended (islandPlan.last). Then what can join its row does
// (motionQueue.joined). Else the oldest waiting play follows, bufferHold after
// that end. With nothing waiting it leaves playHold after that end; from then
// on what comes waits for the island to close and opens it again. waits: the
// pending approval waits for its bond's images (bondsWait).
func (n *native) follow(now time.Time, s *motionDecision, waits bool) {
	p := &n.play
	if !p.until.IsZero() || now.Before(p.last) {
		return // it leaves already, or still moves
	}
	if len(n.queue.pending) == 0 {
		s.leave = now.Sub(p.last) >= playHold
		return
	}
	if waits && n.queue.pending[0].Kind == menubar.MotionApproval {
		return
	}
	if row, ok := n.queue.joined(p.event); ok {
		p.event = row
		s.e, s.ok, s.route, s.how = n.queue.join(now, row), true, routeIsland, stageJoin
		return
	}
	if now.Sub(p.last) >= bufferHold && now.Sub(n.queue.since) >= mergeWindow {
		s.e, s.ok = n.queue.pop(now), true
		s.route, s.how = routeIsland, stageNext
		n.play = motionPlay{kind: s.e.Kind, route: routeIsland, dest: s.d, event: s.e}
	}
}

// hideMark returns to the still image: no layer, no animation.
func (n *native) hideMark() {
	m := &n.mark
	if !m.built || m.state == "" {
		return
	}
	transaction(func() {
		m.root.Send(sel("setHidden:"), true)
		m.fill.Send(sel("removeAnimationForKey:"), str("turn"))
		m.lift.Send(sel("removeAnimationForKey:"), str("hop"))
	})
	n.stopShots()
	m.state, m.spin, m.hop, m.lifted = "", false, false, false
}
