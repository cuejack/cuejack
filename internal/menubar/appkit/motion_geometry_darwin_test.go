//go:build darwin

package appkit

import (
	"math"
	"testing"
)

// The star repeats every 60°: the turn's keyframes, 0° to 60°, loop with
// no jump. Its center is the mark's star center.
func TestStarTurnLoopsSeamlessly(t *testing.T) {
	cx, cy := starCenter()
	if math.Abs(cx-8.937) > .01 || math.Abs(cy-8.706) > .01 {
		t.Fatalf("center %.3f %.3f", cx, cy)
	}
	vertices := func(steps []pathStep) [][2]float64 {
		var out [][2]float64
		for _, s := range steps {
			if len(s.p) == 2 {
				out = append(out, [2]float64{s.p[0], s.p[1]})
			}
		}
		return out
	}
	turned := vertices(rotated(markStar, 60, cx, cy))
	for _, v := range vertices(markStar) {
		found := false
		for _, w := range turned {
			if math.Hypot(v[0]-w[0], v[1]-w[1]) < .03 {
				found = true
			}
		}
		if !found {
			t.Fatalf("vertex %v has no match after 60°", v)
		}
	}
}

// A status item counts as drawn only in a screen's top menu bar strip
// (as observed): parked below the screen (hidden or folded), off
// the left edge, or sliding in (a transient frame) it does not.
func TestItemOnMenuBarOnlyInTheStrip(t *testing.T) {
	r := func(x, y, w, h float64) rect { return rect{Origin: point{X: x, Y: y}, Size: size{W: w, H: h}} }
	main := r(0, 0, 2560, 1440)
	right := r(2560, 200, 1920, 1080) // second display, its top at 1280
	screens := []rect{main, right}
	for _, c := range []struct {
		name string
		item rect
		want bool
	}{
		{"drawn", r(1700, 1410, 38, 30), true},
		{"drawn on the second screen", r(4000, 1250, 38, 30), true},
		{"scaled top", r(1700, 1410.25, 38, 30), true},
		{"hidden or folded", r(0, -30, 38, 30), false},
		{"sliding in", r(1700, 1395, 38, 30), false},
		{"off the left edge", r(-200, 1410, 38, 30), false},
		{"across two screens", r(2540, 1410, 38, 30), false},
		{"second screen's top on the main screen", r(1000, 1250, 38, 30), false},
	} {
		if got := onMenuBar(c.item, screens); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if onMenuBar(r(1700, 1410, 38, 30), nil) {
		t.Error("no screens: drawn")
	}
}
