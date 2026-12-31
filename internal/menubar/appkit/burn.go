package appkit

import (
	"math"
	"slices"
)

// The simplified burn: the corner
// burn's shape, one ember edge, no char band, drawn once as
// burnFrameCount frames the render server steps through (at most 15 a
// second). A field (a gradient from the bottom-right corner plus seeded
// value noise) sweeps under a threshold: a pixel at or above it keeps the
// face, a band just above it is the ember, below it the card is gone.

// burnFrame is one frame at w×h pixels, y down: keep is the face that
// stays (the card layer's mask), ember the band that glows.
type burnFrame struct {
	keep, ember []bool
}

// burnEdge is the ember band's width on the field's 0..1 range.
const burnEdge = .1

// burnIsland is the side, in points, of the smallest piece of face a
// frame keeps.
const burnIsland = 2.0

// burnSeed fixes the noise: every burn of a size looks the same, so its
// frames are drawn once per size and color.
const burnSeed = 20261218

// burnFrames are the burn of a w×h card with corners of radius px: the
// first frame the whole card, the last two empty, each frame's face inside
// the one before. Nothing is kept outside the rounded card, so no ember
// shows past its corners; a kept island of fewer than island×island
// pixels is dropped, so no speck stays apart from the face. The schedule
// reaches the field's top one frame early: the last piece shows one
// frame, then the card is gone.
func burnFrames(w, h int, radius float64, island int) []burnFrame {
	f := burnField(w, h)
	inside := roundedInside(w, h, radius)
	// The field spans 0..1 over the card's own pixels, so the schedule's
	// last steps reach what the corners leave.
	lo, hi := math.Inf(1), math.Inf(-1)
	for i, v := range f {
		if inside[i] {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	for i := range f {
		f[i] = (f[i] - lo) / math.Max(hi-lo, 1e-9)
	}
	// The last piece (frame n-2) keeps at least two islands' worth of the
	// card's top values, so on a small card it is not dropped as a speck
	// and the burn does not end early.
	var vals []float64
	for i, v := range f {
		if inside[i] {
			vals = append(vals, v)
		}
	}
	slices.Sort(vals)
	last := vals[max(0, len(vals)-2*island*island)]
	out := make([]burnFrame, burnFrameCount)
	for k := range out {
		p := math.Min(1, float64(k)/float64(burnFrameCount-2))
		p = p * p * (3 - 2*p)
		t := -burnEdge + p*(1+burnEdge+.001)
		if k == burnFrameCount-3 {
			t = math.Min(t, last)
		}
		fr := burnFrame{keep: make([]bool, w*h), ember: make([]bool, w*h)}
		for i, v := range f {
			fr.keep[i] = inside[i] && v >= t
		}
		dropIslands(fr.keep, w, h, island*island)
		for i, v := range f {
			fr.ember[i] = fr.keep[i] && v < t+burnEdge
		}
		out[k] = fr
	}
	return out
}

// roundedInside marks the pixels of a w×h card whose centers lie in its
// rounded shape (corner radius r px).
func roundedInside(w, h int, r float64) []bool {
	in := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			px, py := float64(x)+.5, float64(y)+.5
			cx := math.Max(r, math.Min(float64(w)-r, px))
			cy := math.Max(r, math.Min(float64(h)-r, py))
			in[y*w+x] = math.Hypot(px-cx, py-cy) <= r
		}
	}
	return in
}

// dropIslands clears each group of kept pixels (touching sides or
// corners) smaller than min pixels.
func dropIslands(keep []bool, w, h, min int) {
	seen := make([]bool, len(keep))
	var group, stack []int
	for start := range keep {
		if !keep[start] || seen[start] {
			continue
		}
		group, stack = group[:0], append(stack[:0], start)
		seen[start] = true
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			group = append(group, i)
			x, y := i%w, i/w
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := x+dx, y+dy
					if nx < 0 || ny < 0 || nx >= w || ny >= h {
						continue
					}
					if j := ny*w + nx; keep[j] && !seen[j] {
						seen[j] = true
						stack = append(stack, j)
					}
				}
			}
		}
		if len(group) < min {
			for _, i := range group {
				keep[i] = false
			}
		}
	}
}

// burnField is the field of a w×h card, normalized to 0..1: low values
// burn first, from the bottom-right corner.
func burnField(w, h int) []float64 {
	const cells, g, n = 3, .62, .38
	r := uint32(burnSeed)
	rnd := func() float64 { r = r*1664525 + 1013904223; return float64(r) / 4294967296 }
	grid := make([]float64, (cells+1)*(cells+1))
	for i := range grid {
		grid[i] = rnd()
	}
	smooth := func(t float64) float64 { return t * t * (3 - 2*t) }
	f := make([]float64, w*h)
	lo, hi := math.Inf(1), math.Inf(-1)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			u, v := float64(x)/math.Max(1, float64(w-1)), float64(y)/math.Max(1, float64(h-1))
			gx, gy := u*cells, v*cells
			ix, iy := math.Min(cells-1, math.Floor(gx)), math.Min(cells-1, math.Floor(gy))
			fx, fy := smooth(gx-ix), smooth(gy-iy)
			at := func(i, j float64) float64 { return grid[int(j)*(cells+1)+int(i)] }
			top := at(ix, iy) + (at(ix+1, iy)-at(ix, iy))*fx
			bottom := at(ix, iy+1) + (at(ix+1, iy+1)-at(ix, iy+1))*fx
			val := g*math.Hypot(1-u, 1-v)/math.Sqrt2 + n*(top+(bottom-top)*fy)
			f[y*w+x] = val
			lo, hi = math.Min(lo, val), math.Max(hi, val)
		}
	}
	for i := range f {
		f[i] = (f[i] - lo) / math.Max(hi-lo, 1e-9)
	}
	return f
}

// burnTimes are the key times of the frames' discrete animation: frame i
// from i/(n-1) of the burn, so the first is whole at the start, the last
// (empty) at the end, and a frame lasts burnLength/(n-1), 104 ms: under 15
// frames a second.
func burnTimes() []float64 {
	times := make([]float64, burnFrameCount+1)
	for i := 0; i < burnFrameCount; i++ {
		times[i] = float64(i) / (burnFrameCount - 1)
	}
	times[burnFrameCount] = 1
	return times
}

// ashDash is the ash outline's dash and gap, about 2 and 1.5 pt, fitted
// so a whole number of them runs around a w×h rounded rectangle (corner
// radius r) and no dash joins the first one where the path closes; the
// phase centers a dash on the first corner: NSBezierPath starts a rounded
// rectangle where a corner's arc begins.
func ashDash(w, h, r float64) (dash, gap, phase float64) {
	length := ashLength(w, h, r)
	n := math.Max(1, math.Round(length/3.5))
	period := length / n
	dash, gap = period*2/3.5, period*1.5/3.5
	phase = math.Mod(dash/2-math.Pi*r/4+period, period)
	return dash, gap, phase
}

// ashLength is the length of a w×h rounded rectangle's outline.
func ashLength(w, h, r float64) float64 { return 2*(w+h) - 8*r + 2*math.Pi*r }
