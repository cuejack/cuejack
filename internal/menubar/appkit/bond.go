package appkit

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
)

// The bond of an approval: a briar wound round its task's card.
// This file computes the drawing from the table (bond_table.go) and has the
// bond's motions as numbers; bond_darwin.go draws the images once and moves
// them.

// The bond's motions.
const (
	bondGrow    = 440 * time.Millisecond // the briar grows along its way
	bondBind    = 540 * time.Millisecond // and then draws in
	bondStir    = 460 * time.Millisecond // a wait turns to the owner: the card stirs once
	bondLetsGo  = 60 * time.Millisecond  // the tip lets go
	bondUncoil  = 420 * time.Millisecond // and the root this much later
	bondFalls   = 260 * time.Millisecond // a piece loosens, falls and is gone
	bondSettles = 580 * time.Millisecond // the free card settles from here on
	bondAllow   = bondSettles + 220*time.Millisecond
	bondQuick   = 640 * time.Millisecond // so long in a play that binds first: the same, faster
	bondReject  = 1150 * time.Millisecond
	bondSinks   = 640 * time.Millisecond // a rejected card sinks from here on
	bondFade    = 240 * time.Millisecond // nobody judged it: it fades
	// bondDrawMost is how long a play waits, from when its images were asked
	// for, before it shows without its bond.
	bondDrawMost = 1500 * time.Millisecond
	// bondSeen is how long a bond that was there shows still before its
	// answer changes it, when the island opens for the answer.
	bondSeen = 160 * time.Millisecond
)

// bondLength is how long a card moves whose bond goes from was to b; 0 when
// it stands.
func bondLength(was, b menubar.Bond) time.Duration {
	comes := !was.Waits()
	switch {
	case was == b:
		return 0
	case b.Waits() && comes:
		return bondBind
	case b == menubar.BondOwner:
		return bondStir
	case b == menubar.BondAllowed && comes:
		return bondBind + bondQuick
	case b == menubar.BondAllowed:
		return bondAllow
	case b == menubar.BondRejected && comes:
		return bondGrow + bondReject
	case b == menubar.BondRejected:
		return bondReject
	case b == menubar.BondEnded:
		return bondFade
	}
	return 0
}

// The canvas's curves.
func clamp01(x float64) float64 { return min(max(x, 0), 1) }
func cubicOut(x float64) float64 {
	return 1 - math.Pow(1-clamp01(x), 3)
}
func cubicIn(x float64) float64 { return math.Pow(clamp01(x), 3) }
func cubicInOut(x float64) float64 {
	if x = clamp01(x); x < .5 {
		return 4 * x * x * x
	}
	return 1 - math.Pow(2-2*x, 3)/2
}

// windingOf chooses a task's winding by its id (the same on every Mac), so
// that the cards of a row differ. task is a card's key: its source, then the
// id.
func windingOf(task string) int {
	h := uint32(0)
	for _, c := range task[strings.LastIndexByte(task, '/')+1:] {
		h = h*31 + uint32(c)
	}
	return int(h % 3)
}

// A bend outside one edge of the card: from the card at a (along the edge)
// out to depth and back at b, half an ellipse leaning along the edge; the
// strand changes from level zIn to zOut at its outermost point only.
type bend struct {
	edge      rune // L, R, T or B
	a, b      float64
	depth     float64
	zIn, zOut int
	lean      float64
}

func at(x, y float64, z int) wayPoint { return wayPoint{x: x, y: y, z: z} }
func round(edge rune, a, b, depth float64, zIn, zOut int, lean float64) wayPoint {
	return wayPoint{bend: &bend{edge, a, b, depth, zIn, zOut, lean}}
}

// points are the bend's points round a card of size c.
func (b *bend) points(c extent) []wayPoint {
	const inside = 1.4
	var out []wayPoint
	mid, half, e := (b.a+b.b)/2, (b.b-b.a)/2, b.depth+inside
	for _, d := range []float64{-90, -50, -20, 0, 20, 50, 90} {
		r := d * math.Pi / 180
		along := mid + half*math.Sin(r) + b.lean*math.Abs(half)*math.Cos(r)*.22
		off, z := e*math.Cos(r)-inside, b.zIn
		if d > 0 {
			z = b.zOut
		}
		switch b.edge {
		case 'L':
			out = append(out, at(-off, along, z))
		case 'R':
			out = append(out, at(c.W+off, along, z))
		case 'T':
			out = append(out, at(along, -off, z))
		default:
			out = append(out, at(along, c.H+off, z))
		}
	}
	return out
}

// strandPoint is one sample of a strand's centre line: its place and level,
// how far along it is (0 to 1), the way's direction (tx, ty) and its normal,
// the strand's width there, and how much that normal faces away from the light
// (upper left), -1 to 1.
type strandPoint struct {
	x, y   float64
	z      int
	s      float64
	tx, ty float64
	nx, ny float64
	w      float64
	shade  float64
}

// strand is a strand's computed centre line. root is where along the first
// strand a side shoot grows from (0 for a strand of its own).
type strand struct {
	p      []strandPoint
	len    float64
	width  float64
	thorns []strandThorn
	twist  [2]float64 // from and to along the strand; equal: none
	root   float64
	shoot  bool
}

type strandThorn struct {
	k         int // the sample it stands at
	side, len float64
}

// strandOf computes t round a card of size c: a uniform Catmull-Rom curve
// through its points, sampled evenly, its kinks rounded.
func strandOf(t briarStrand, c extent) *strand {
	var way []wayPoint
	for _, p := range t.way {
		if p.bend != nil {
			way = append(way, p.bend.points(c)...)
			continue
		}
		way = append(way, p)
	}
	n := max(60, len(way)*14)
	s := &strand{width: t.width}
	s.p, s.len = sampled(way, n)
	// The taper and the swell go by the way as it is placed.
	near := func(at spot) int {
		best, k := math.Inf(1), 0
		for i, p := range s.p {
			if d := (p.x-at.x)*(p.x-at.x) + (p.y-at.y)*(p.y-at.y); d < best {
				best, k = d, i
			}
		}
		return k
	}
	var nodes []float64
	for _, q := range t.nodes {
		nodes = append(nodes, s.p[near(q)].s)
	}
	for i := range s.p {
		p := &s.p[i]
		taper := math.Pow(clamp01(min(p.s/.08+.35, (1-p.s)/.3)), .8)
		swell := 1 + .14*math.Sin(p.s*9.7+t.seed)
		for _, q := range nodes {
			swell += .18 * math.Exp(-math.Pow((p.s-q)*s.len/1.6, 2))
		}
		p.w = t.width * taper * swell
	}
	for _, h := range t.thorns {
		s.thorns = append(s.thorns, strandThorn{near(spot{h.x, h.y}), h.side, h.len})
	}
	if len(t.twist) == 2 {
		s.twist = [2]float64{s.p[near(t.twist[0])].s, s.p[near(t.twist[1])].s}
	}
	s.roundKinks()
	return s
}

// sampled are n+1 even samples of the curve through way, and its length.
func sampled(way []wayPoint, n int) ([]strandPoint, float64) {
	type raw struct {
		x, y float64
		z    int
	}
	var list []raw
	p := func(i int) wayPoint { return way[min(max(i, 0), len(way)-1)] }
	for i := range len(way) - 1 {
		for k := range 16 {
			t := float64(k) / 16
			f := func(a, b, c, d float64) float64 {
				return .5 * (2*b + (c-a)*t + (2*a-5*b+4*c-d)*t*t + (3*b-a-3*c+d)*t*t*t)
			}
			z := p(i).z
			if t >= .5 {
				z = p(i + 1).z
			}
			list = append(list, raw{f(p(i-1).x, p(i).x, p(i+1).x, p(i+2).x), f(p(i-1).y, p(i).y, p(i+1).y, p(i+2).y), z})
		}
	}
	end := way[len(way)-1]
	list = append(list, raw{end.x, end.y, end.z})
	far := []float64{0}
	for i := 1; i < len(list); i++ {
		far = append(far, far[i-1]+math.Hypot(list[i].x-list[i-1].x, list[i].y-list[i-1].y))
	}
	total, j := far[len(far)-1], 0
	out := make([]strandPoint, n+1)
	for k := range out {
		d := total * float64(k) / float64(n)
		for j < len(list)-2 && far[j+1] < d {
			j++
		}
		a, b := list[j], list[j+1]
		u := 0.
		if far[j+1] > far[j] {
			u = (d - far[j]) / (far[j+1] - far[j])
		}
		z := a.z
		if u >= .5 {
			z = b.z
		}
		out[k] = strandPoint{x: a.x + (b.x-a.x)*u, y: a.y + (b.y-a.y)*u, z: z, s: float64(k) / float64(n)}
	}
	return out, total
}

// kinkRadius is the tightest bend a strand may have, in its own widths there:
// tighter, and the inner side of the ribbon folds over itself.
const kinkRadius = 1.0

// roundKinks relaxes the line where it bends tighter than kinkRadius until it
// does not, and leaves the rest of it where it is.
func (s *strand) roundKinks() {
	n := len(s.p)
	for range 600 {
		tight := make([]bool, n)
		any := false
		for k := range s.p {
			if s.radius(k) < kinkRadius*s.p[k].w {
				any = true
				for i := max(1, k-4); i <= min(n-2, k+4); i++ {
					tight[i] = true
				}
			}
		}
		if !any {
			break
		}
		was := slices.Clone(s.p)
		for k := range s.p {
			if tight[k] {
				s.p[k].x += .5 * ((was[k-1].x+was[k+1].x)/2 - was[k].x)
				s.p[k].y += .5 * ((was[k-1].y+was[k+1].y)/2 - was[k].y)
			}
		}
	}
	for k := range s.p {
		a, b := s.p[max(0, k-1)], s.p[min(n-1, k+1)]
		p := &s.p[k]
		l := math.Hypot(b.x-a.x, b.y-a.y)
		if l == 0 {
			l = 1
		}
		p.tx, p.ty = (b.x-a.x)/l, (b.y-a.y)/l
		p.nx, p.ny = -p.ty, p.tx
		p.shade = min(max((p.nx+p.ny)*math.Sqrt2/2*2.2, -1), 1)
	}
}

// radius is the line's radius at sample k, over about its own width there.
func (s *strand) radius(k int) float64 {
	step := max(2, int(math.Round(.35*s.p[k].w/s.len*float64(len(s.p)))))
	if k < step || k+step >= len(s.p) {
		return math.Inf(1)
	}
	a, b, c := s.p[k-step], s.p[k], s.p[k+step]
	ab, bc, ca := math.Hypot(b.x-a.x, b.y-a.y), math.Hypot(c.x-b.x, c.y-b.y), math.Hypot(a.x-c.x, a.y-c.y)
	area := math.Abs((b.x-a.x)*(c.y-a.y)-(b.y-a.y)*(c.x-a.x)) / 2
	if area < 1e-9 {
		return math.Inf(1)
	}
	return ab * bc * ca / (4 * area)
}

// The bond's pieces. A strand lies in stretches: bends outside the card,
// drawn under it, and passes on its face, drawn over it and clipped to its
// shape. Where a higher pass crosses a lower one, the lower one stops short of
// it: the gap is cut out of the lower one's image, so it shows the card as it
// is, and an image without the gap stands in until the higher one is there.
// To let go, the first strand comes apart in pieces, tip first; the end that
// is left tapers.

// bondCut is a gap in a pass: the pass over it (stretch from to of strand on)
// and how far the winding has come when that pass gets there (0 to 1 of the
// bond's growth; with more, of a rejection's).
type bondCut struct {
	on, from, to int
	at           float64
	more         bool
	// along is where on the first strand the higher pass crosses, for when it
	// lets go.
	along float64
}

// bondPart is one image of the bond: the stretch from to of strand on; over
// the card or under it, or the flat shadow of its passes on the paper. grows is
// the stretch of the bond's growth in which it appears. A piece (a bond that
// lets go) has a tapered end of ext samples at its root side, under its
// neighbour, and one at its tip side once that neighbour has gone.
type bondPart struct {
	on, from, to  int
	over, shadow  bool
	more, piece   bool
	grows         [2]float64
	cuts          []bondCut
	rootEnd, tail int
	whole         [2]int     // the whole piece's stretch: what is over the card and under it falls as one
	box           [4]float64 // x, y, w, h
}

// bondState is one variant of a part's image: with the first cuts of its gaps
// and, for a piece, its tapered tip.
type bondState struct {
	cuts int
	tip  bool
}

// states are the images a part needs, in the order state counts them.
func (p bondPart) states() []bondState {
	var out []bondState
	for _, tip := range []bool{false, true} {
		if tip && p.tail == 0 {
			break
		}
		for k := range len(p.cuts) + 1 {
			out = append(out, bondState{k, tip})
		}
	}
	return out
}

func (p bondPart) state(cuts int, tip bool) int {
	if tip && p.tail > 0 {
		return len(p.cuts) + 1 + cuts
	}
	return cuts
}

// bondForm is one computed winding: its card, its strands (all: first, shoots,
// then a rejection's), the parts it stands in and the pieces it falls in.
type bondForm struct {
	card    extent
	strands []*strand
	own     int // the strands before a rejection's
	gap     float64
	line    float64 // the contour's weight
	twist   float64 // the twist's pitch
	parts   []bondPart
	pieces  []bondPart
}

const (
	bondMargin  = 5.0 // how far a bend goes on under the card
	bondDrawn   = .03 // how much the bond draws in once it has grown,
	bondMiddle  = .58 // about this part of the card's height
	bondShootIn = .18 // a side shoot's growth, of the first strand's
	bondMoreLag = .22 // a rejection's second strand starts later
)

// bondCard is the card that a table of windings is drawn on.
func bondCard(big bool) extent {
	if big {
		return extent{36, 48}
	}
	return extent{18, 24}
}

func newBondForm(big bool, winding int) *bondForm {
	f := &bondForm{card: bondCard(big), gap: .35, line: .2, twist: 2.4}
	t := briarForms[1][winding]
	pieces := 10
	if big {
		f.gap, f.line, f.twist = .5, .3, 3.6
		t, pieces = briarForms[0][winding], 15
	}
	f.own = len(t.strands)
	for i, b := range slices.Concat(t.strands, t.more) {
		s := strandOf(b, f.card)
		if len(b.root) > 0 {
			best := math.Inf(1)
			for _, p := range f.strands[0].p {
				if d := math.Hypot(p.x-b.root[0].x, p.y-b.root[0].y); d < best {
					best, s.root = d, p.s
				}
			}
			s.shoot = i > 0
		}
		f.strands = append(f.strands, s)
	}
	f.parts = f.stand()
	f.pieces = f.fall(pieces)
	return f
}

// grown is how far the bond's growth has come when strand on reaches s.
func (f *bondForm) grown(on int, s float64) float64 {
	switch st := f.strands[on]; {
	case on >= f.own:
		lag := float64(on-f.own) * bondMoreLag
		return lag + s*(1-bondMoreLag)
	case st.shoot:
		return min(1, st.root+s*bondShootIn)
	}
	return s
}

// passes are strand on's stretches on the card's face.
func (f *bondForm) passes(on int) (out [][2]int) {
	p := f.strands[on].p
	for a := 0; a < len(p); a++ {
		if p[a].z < 0 {
			continue
		}
		b := a
		for b+1 < len(p) && p[b+1].z == p[a].z {
			b++
		}
		if b > a {
			out = append(out, [2]int{a, b})
		}
		a = b
	}
	return out
}

// cutsOf are the gaps of strand on's pass, in the order their passes come.
func (f *bondForm) cutsOf(on, from, to int) (out []bondCut) {
	low := f.strands[on].p
	for u, st := range f.strands {
		for _, r := range f.passes(u) {
			if st.p[r[0]].z <= low[from].z || (u == on && r[0] <= to && r[1] >= from) {
				continue
			}
			for k := r[0]; k <= r[1]; k++ {
				q := st.p[k]
				if !slices.ContainsFunc(low[from:to+1], func(p strandPoint) bool {
					return math.Hypot(p.x-q.x, p.y-q.y) < (p.w+q.w)/2+f.gap+.3
				}) {
					continue
				}
				c := bondCut{on: u, from: r[0], to: r[1], at: f.grown(u, q.s), more: u >= f.own, along: q.s}
				if st.shoot {
					c.along = st.root
				}
				out = append(out, c)
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b bondCut) int {
		switch {
		case a.more != b.more && b.more, a.more == b.more && a.at < b.at:
			return -1
		case a.more != b.more, a.at > b.at:
			return 1
		}
		return 0
	})
	return out
}

// stand are the parts of the bond as it stands: under the card the bends,
// over it the shadow and then the passes, lower ones first; a rejection's
// after them.
func (f *bondForm) stand() (out []bondPart) {
	for _, over := range []bool{false, true} {
		for _, more := range []bool{false, true} {
			for on, s := range f.strands {
				if over && (on >= f.own) == more {
					out = append(out, f.boxed(bondPart{on: on, to: len(s.p) - 1, over: true, shadow: true, more: more, grows: [2]float64{f.grown(on, 0), f.grown(on, 1)}}))
				}
			}
			first := len(out)
			for on, s := range f.strands {
				if (on >= f.own) != more {
					continue
				}
				runs := f.passes(on)
				if !over {
					runs = f.bends(on)
				}
				for _, r := range runs {
					p := bondPart{on: on, from: r[0], to: r[1], over: over, more: more, grows: [2]float64{f.grown(on, s.p[r[0]].s), f.grown(on, s.p[r[1]].s)}}
					if over {
						p.cuts = f.cutsOf(on, r[0], r[1])
					}
					out = append(out, f.boxed(p))
				}
			}
			slices.SortStableFunc(out[first:], func(a, b bondPart) int {
				if !over {
					return 0
				}
				return f.strands[a.on].p[a.from].z - f.strands[b.on].p[b.from].z
			})
		}
	}
	return out
}

// bends are strand on's stretches that show outside the card, each going on
// under it for bondMargin.
func (f *bondForm) bends(on int) (out [][2]int) {
	s := f.strands[on]
	more := int(math.Ceil(bondMargin / s.len * float64(len(s.p)-1)))
	for k, p := range s.p {
		if !f.shows(p) {
			continue
		}
		a, b := max(0, k-more), min(len(s.p)-1, k+more)
		if n := len(out); n > 0 && out[n-1][1] >= a {
			out[n-1][1] = b
			continue
		}
		out = append(out, [2]int{a, b})
	}
	return out
}

// shows reports whether any of the strand at p stands outside the card.
func (f *bondForm) shows(p strandPoint) bool {
	r := p.w/2 + .2
	return p.x-r < 0 || p.x+r > f.card.W || p.y-r < 0 || p.y+r > f.card.H
}

// fall cuts the first strand into n pieces, the tip's first, each with what
// shows of it under and over the card, and each side shoot as one piece.
func (f *bondForm) fall(n int) []bondPart {
	var under, over []bondPart
	add := func(on, from, to, rootEnd, tail int) {
		u := bondPart{on: on, from: from, to: to, piece: true, rootEnd: rootEnd, tail: tail, whole: [2]int{from, to}}
		if u = f.boxed(u); !f.hidden(u) {
			under = append(under, u)
		}
		for _, r := range f.passes(on) {
			a, b := max(from, r[0]), min(to, r[1])
			if b <= a {
				continue
			}
			p := bondPart{on: on, from: a, to: b, over: true, piece: true, cuts: f.cutsOf(on, r[0], r[1]), whole: [2]int{from, to}}
			p.cuts = slices.DeleteFunc(p.cuts, func(c bondCut) bool { return c.more })
			if a == from {
				p.rootEnd = min(rootEnd, a-r[0])
			}
			if b == to {
				p.tail = min(tail, r[1]-b)
			}
			over = append(over, f.boxed(p))
		}
	}
	for on := 1; on < f.own; on++ {
		add(on, 0, len(f.strands[on].p)-1, 0, 0)
	}
	first := f.strands[0]
	last := len(first.p) - 1
	ext := int(math.Round(1.9 * first.width / first.len * float64(last)))
	for i := n - 1; i >= 0; i-- {
		a, b := i*last/n, (i+1)*last/n
		rootEnd, tail := ext, ext
		if i == 0 {
			rootEnd = 0
		}
		if i == n-1 {
			tail = 0
		}
		add(0, a, b, rootEnd, tail)
	}
	return append(under, over...)
}

// drift is how far a piece at x, y has come age after it let go: it
// loosens away from the card's middle, then falls.
func (f *bondForm) drift(x, y float64, age time.Duration) (dx, dy float64) {
	ms := age.Seconds() * 1000
	ox, oy := x-f.card.W/2, y-f.card.H*.55
	l := math.Hypot(ox, oy)
	if l == 0 {
		l = 1
	}
	e := cubicIn(ms / 300)
	loose := 1.6 * clamp01(ms/120)
	return ox/l*loose - 2*e, oy/l*loose + 9*e
}

// released is when a piece lets go, after the bond's start, when the one before
// it (nearer the tip) did, and the point it drifts from: its middle, a side
// shoot's root on the first strand.
func (f *bondForm) released(p bondPart) (at, before time.Duration, x, y float64) {
	s, mid := f.strands[p.on], (p.whole[0]+p.whole[1])/2
	along, long := s.p[mid].s, s.p[p.whole[1]].s-s.p[p.whole[0]].s
	if s.shoot {
		along, long, s = s.root, 0, f.strands[0]
		mid = int(math.Round(along * float64(len(s.p)-1)))
	}
	when := func(s float64) time.Duration {
		return bondLetsGo + time.Duration((1-min(s, 1))*float64(bondUncoil))
	}
	return when(along), when(along + long), s.p[mid].x, s.p[mid].y
}

// hidden reports whether a piece under the card stays behind it until it is
// gone.
func (f *bondForm) hidden(p bondPart) bool {
	_, _, x, y := f.released(p)
	for age := time.Duration(0); age < bondFalls; age += 20 * time.Millisecond {
		dx, dy := f.drift(x, y, age)
		if p.box[0]+dx < 0 || p.box[1]+dy < 0 || p.box[0]+p.box[2]+dx > f.card.W || p.box[1]+p.box[3]+dy > f.card.H {
			return false
		}
	}
	return true
}

// boxed sets p's box: all that it draws in any state.
func (f *bondForm) boxed(p bondPart) bondPart {
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, st := range p.states() {
		for _, k := range f.ink(p, st, bondIron) {
			if k.erase {
				continue
			}
			for _, q := range k.path {
				x0, y0, x1, y1 = min(x0, q[0]), min(y0, q[1]), max(x1, q[0]), max(y1, q[1])
			}
		}
	}
	p.box = [4]float64{x0 - .5, y0 - .5, x1 - x0 + 1, y1 - y0 + 1}
	return p
}

// bondInk is one stroke or fill of a drawing; erase clears instead.
type bondInk struct {
	path   [][2]float64
	fill   string
	stroke string
	width  float64
	alpha  float64
	erase  bool
}

// bondTones are the strand's colours: the side in the light, the side away
// from it, the contour, the fine lit line.
type bondTones struct{ name, lit, shade, edge, high string }

// Iron, whomever it waits for (the words say that), ash as it falls.
var (
	bondIron = bondTones{"iron", "#7c8782", "#1d2321", "#0b0e0d", "#dde3df"}
	bondAsh  = bondTones{"ash", "#a9b1ad", "#8a948f", "#68736e", "#e2e7e4"}
)

// ink is part p in state st, in the form's points.
func (f *bondForm) ink(p bondPart, st bondState, c bondTones) []bondInk {
	if p.shadow {
		var out []bondInk
		for _, r := range f.passes(p.on) {
			out = append(out, bondInk{path: f.strands[p.on].outline(r[0], r[1], .15, .5, .7), fill: cardInk, alpha: .2})
		}
		return out
	}
	s := f.strands[p.on]
	from, to := p.from-p.rootEnd, p.to
	if st.tip {
		to += p.tail
	} else if p.tail > 0 {
		to++ // a hair over its neighbour, so no seam shows
	}
	width := func(k int) float64 {
		w := s.p[k].w
		narrow := func(past, all int) float64 { return max(.12, math.Sqrt(1-float64(past)/float64(all+1))) }
		if k < p.from {
			// The neighbour covers this end while it stands: whole for a
			// little, then to a point.
			if past := p.from - k - 2; past > 0 {
				w *= narrow(past, p.rootEnd-2)
			}
		}
		if st.tip && k > p.to {
			w *= narrow(k-p.to, p.tail)
		}
		return w
	}
	out := f.body(s, from, to, p.from, p.to, width, c)
	for _, cut := range p.cuts[:st.cuts] {
		out = append(out, bondInk{path: f.strands[cut.on].outline(cut.from, cut.to, f.gap, 0, 0), fill: "#000000", alpha: 1, erase: true})
	}
	return out
}

// outline is the closed outline of a stretch, grown and moved.
func (s *strand) outline(from, to int, grow, dx, dy float64) [][2]float64 {
	var out, back [][2]float64
	for _, p := range s.p[from : to+1] {
		w := p.w/2 + grow
		out = append(out, [2]float64{p.x + p.nx*w + dx, p.y + p.ny*w + dy})
		back = append(back, [2]float64{p.x - p.nx*w + dx, p.y - p.ny*w + dy})
	}
	slices.Reverse(back)
	return append(out, back...)
}

// body draws a strand from to: the ribbon, in its twist two irons that grow
// out of it and back into it, and the thorns that stand between first and last.
func (f *bondForm) body(s *strand, from, to, first, last int, width func(int) float64, c bondTones) (out []bondInk) {
	twisted := func(k int) bool {
		return s.twist[0] != s.twist[1] && s.p[k].s >= s.twist[0] && s.p[k].s <= s.twist[1]
	}
	for a := from; a < to; {
		b := a + 1
		for b < to && twisted(b) == twisted(a) {
			b++
		}
		if !twisted(a) {
			out = append(out, f.ribbon(s, a, b, func(int) float64 { return 0 }, width, c)...)
			a = b
			continue
		}
		ramp := func(k int) float64 {
			return math.Pow(math.Sin(math.Pi*clamp01((s.p[k].s-s.twist[0])/(s.twist[1]-s.twist[0]))), .6)
		}
		turn := func(k int) float64 { return s.p[k].s * s.len / f.twist * 2 * math.Pi }
		thin := func(k int) float64 { return width(k) * (1 - .42*ramp(k)) }
		var low, high []bondInk
		for _, side := range []float64{1, -1} {
			off := func(k int) float64 { return side * width(k) * .34 * ramp(k) * math.Sin(turn(k)) }
			up := func(k int) bool { return side*math.Cos(turn(k)) > 0 }
			for q := a; q < b; {
				e := q + 1
				for e < b && up(e) == up(q) {
					e++
				}
				part := f.ribbon(s, max(a, q-1), min(b, e+1), off, thin, c)
				if up(q) {
					high = append(high, part...)
				} else {
					low = append(low, part...)
				}
				q = e
			}
		}
		out = append(append(out, low...), high...)
		a = b
	}
	for _, h := range s.thorns {
		if h.k >= first && (h.k < last || last == len(s.p)-1) && h.k <= last {
			out = append(out, f.thorn(s, h, width(h.k), c))
		}
	}
	return out
}

// ribbon draws the stretch from to, off its centre line by off: the lit body,
// a solid band on the side away from the light, the contour, heavier on that
// side, and a fine lit line.
func (f *bondForm) ribbon(s *strand, from, to int, off, width func(int) float64, c bondTones) (out []bondInk) {
	if to <= from {
		return nil
	}
	pt := func(k int, d float64) [2]float64 {
		p := s.p[k]
		return [2]float64{p.x + p.nx*d, p.y + p.ny*d}
	}
	line := func(from, to int, d func(int) float64) (path [][2]float64) {
		for k := from; k <= to; k++ {
			path = append(path, pt(k, d(k)))
		}
		return path
	}
	band := func(a, b func(int) float64) [][2]float64 {
		back := line(from, to, b)
		slices.Reverse(back)
		return append(line(from, to, a), back...)
	}
	one := func(k int) float64 { return off(k) + width(k)/2 }
	two := func(k int) float64 { return off(k) - width(k)/2 }
	dark := func(k int) float64 { return off(k) + s.p[k].shade*width(k)/2 }
	core := func(k int) float64 { return off(k) + s.p[k].shade*width(k)*.04 }
	lit := func(k int) float64 { return off(k) - s.p[k].shade*width(k)*.21 }
	out = append(out, bondInk{path: band(one, two), fill: c.lit, alpha: 1}, bondInk{path: band(dark, core), fill: c.shade, alpha: 1})
	// The contour's weight goes by fixed stretches of the whole strand, so two
	// drawings of one stretch match.
	const stretch = 7
	for k := from / stretch * stretch; k < to; k += stretch {
		mean, end := 0., min(len(s.p)-1, k+stretch)
		for i := k; i <= end; i++ {
			mean += s.p[i].shade / float64(end-k+1)
		}
		a, b := max(from, k), min(to, k+stretch)
		out = append(out,
			bondInk{path: line(a, b, one), stroke: c.edge, width: f.line * (1 + 1.4*max(0, mean)), alpha: 1},
			bondInk{path: line(a, b, two), stroke: c.edge, width: f.line * (1 + 1.4*max(0, -mean)), alpha: 1})
	}
	return append(out, bondInk{path: line(from, to, lit), stroke: c.high, width: f.line * .7, alpha: .9})
}

// thorn is a hooked thorn: its base on the strand's edge, its tip bent back to
// the root, dark on the side away from the light.
func (f *bondForm) thorn(s *strand, h strandThorn, w float64, c bondTones) bondInk {
	p := s.p[h.k]
	l := h.len * (.55 + .45*p.w/s.width)
	bx, by := p.x+p.nx*h.side*w*.42, p.y+p.ny*h.side*w*.42
	at := func(out, along float64) [2]float64 {
		return [2]float64{bx + p.nx*h.side*out + p.tx*along, by + p.ny*h.side*out + p.ty*along}
	}
	quad := func(a, b, c [2]float64) (path [][2]float64) {
		for i := range 9 {
			t := float64(i) / 8
			u := 1 - t
			path = append(path, [2]float64{u*u*a[0] + 2*u*t*b[0] + t*t*c[0], u*u*a[1] + 2*u*t*b[1] + t*t*c[1]})
		}
		return path
	}
	tip := at(l, -.75*l)
	path := append(quad(at(0, -.8*w), at(.45*l, -.05*l), tip), quad(tip, at(.55*l, .15*l), at(0, .5*w))...)
	fill := c.lit
	if (p.nx+p.ny)*h.side > 0 {
		fill = c.shade
	}
	return bondInk{path: path, fill: fill, stroke: c.edge, width: f.line * .9, alpha: 1}
}

// bondLines are an approval play's words, the answer from the start. One card:
// the executor's name and what it asks to use, then whom it waits for or who
// answered. More: their caller, their names (bondNames), and at the right how
// many need the owner, in gold, were allowed or rejected, or wait (bondCounts).
// More than two things to count take the second line, and the names the first:
// the caller is on the tile.
func bondLines(e menubar.MotionEvent, l islandLayout, name, sub func(string) float64) islandText {
	if oneCard(e) {
		c, room := e.Cards[0], l.w-l.lineX-l.lineR
		tool := bondTools[c.Tool]
		if tool != "" {
			tool = " · " + tool
		}
		t := islandText{l1: []textRun{{s: cutText(c.Name, room-name(tool), name) + tool, tone: toneText}}}
		// with is word and the agent it names, when that is known.
		with := func(word, link string, who menubar.MotionCaller, unknown string) string {
			if who.Key == "" {
				return word + unknown
			}
			return cutText(word+link+who.Short(), room, sub)
		}
		answer := func(word string) string {
			if c.By == "owner" {
				return word + " by you"
			}
			return with(word, " by ", c.Decider, "")
		}
		switch c.Bond {
		case menubar.BondOwner:
			t.l2, t.tone2 = "Needs you · approval", toneNeed
		case menubar.BondAllowed:
			t.l2 = answer("Allowed")
		case menubar.BondRejected:
			t.l2 = answer("Rejected")
		case menubar.BondEnded:
			t.l2 = "No longer waits"
		default:
			t.l2 = with("Waits for", " ", c.Caller, " its caller")
		}
		return t
	}
	room := l.w - l.lineX - l.countR
	count, need, kinds := bondCounts(e, room, sub)
	t := islandText{need: need}
	if kinds > 2 {
		t.l1, t.l2 = []textRun{{s: bondNames(e, room, name), tone: toneText}}, count
		return t
	}
	t.l2, t.count = bondNames(e, room, sub), count
	who := "Approvals"
	switch {
	case len(e.Callers) > 1:
		who = strconv.Itoa(len(e.Callers)) + " callers"
	case e.CallerKey != "" && e.Callers[0].Short() != "":
		who = e.Callers[0].Short()
	}
	t.l1 = []textRun{{s: cutText(who, room-sub(count)-10, name), tone: toneText}}
	return t
}

// bondCounts are how many of e's cards stand in each way, whole in room: all of
// them, else the ones that matter first and "+N" for the other cards. need is
// what it starts with that needs the owner, kinds how many ways there are.
func bondCounts(e menubar.MotionEvent, room float64, measure func(string) float64) (text, need string, kinds int) {
	n := e.Bonds()
	words := map[menubar.Bond]string{menubar.BondOwner: "need you", menubar.BondAllowed: "allowed", menubar.BondRejected: "rejected", menubar.BondEnded: "ended", menubar.BondCaller: "waiting"}
	if n[menubar.BondOwner] == 1 {
		words[menubar.BondOwner] = "needs you"
	}
	counted := func(order []menubar.Bond) (out []string, of []int) {
		for _, b := range order {
			if n[b] > 0 {
				out, of = append(out, strconv.Itoa(n[b])+" "+words[b]), append(of, n[b])
			}
		}
		return out, of
	}
	all, _ := counted([]menubar.Bond{menubar.BondOwner, menubar.BondAllowed, menubar.BondRejected, menubar.BondEnded, menubar.BondCaller})
	if n[menubar.BondOwner] > 0 {
		need = all[0]
	}
	text, kinds = strings.Join(all, " · "), len(all)
	first, of := counted(menubar.BondOrder)
	for k := kinds - 1; k > 0 && measure(text) > room; k-- {
		rest := 0
		for _, c := range of[k:] {
			rest += c
		}
		text = strings.Join(first[:k], " · ") + " · " + more(rest)
	}
	return text, need, kinds
}

// bondNames are the names of an approval or need play's cards in room: who
// needs the owner first, then who was rejected, ended, was allowed and waits; as many as
// fit whole and "+N" for the others. The first is cut when it alone does not
// fit.
func bondNames(e menubar.MotionEvent, room float64, measure func(string) float64) string {
	var names []string
	for _, b := range append(slices.Clone(menubar.BondOrder), menubar.BondNone) {
		for _, c := range e.Cards {
			if s := lineBreaks.Replace(c.Name); c.Bond == b && s != "" && !slices.Contains(names, s) {
				names = append(names, s)
			}
		}
	}
	for k := len(names); k > 0; k-- {
		rest := ""
		if k < len(names) {
			rest = " " + more(len(names)-k)
		}
		if s := strings.Join(names[:k], ", "); measure(s+rest) <= room {
			return s + rest
		} else if k == 1 {
			return cutText(s, room-measure(rest), measure) + rest
		}
	}
	return ""
}

// bondTools are the words for what an approval asks to use, by the ACP kind of
// its tool call; another kind has none. Never the call's own title.
var bondTools = map[string]string{
	"read": "Read", "edit": "Edit", "delete": "Delete", "move": "Move", "search": "Search", "execute": "Command", "fetch": "Web",
}
