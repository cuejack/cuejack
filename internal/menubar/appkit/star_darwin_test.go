//go:build darwin

package appkit

import (
	"math"
	"testing"
)

// The cards' star is the app icon's: as many arms, in the same directions
// from the card's long side, and bars as wide for their radius. The icon's
// star (markStar) is an outline of 18 points, three for each arm: its two
// outer corners and the notch after them.
func TestStarIsTheAppIcons(t *testing.T) {
	var pts [][2]float64
	for _, s := range markStar {
		if len(s.p) == 2 {
			pts = append(pts, [2]float64{s.p[0], s.p[1]})
		}
	}
	if len(pts) != 3*2*len(starArms) {
		t.Fatalf("the icon's star has %d points, the cards' %d bars", len(pts), len(starArms))
	}
	cx, cy := starCenter()
	// The icon's card leans: its long side from the top right corner down.
	long := math.Atan2(markCard[3].p[1]-markCard[2].p[5], markCard[3].p[0]-markCard[2].p[4])
	seen := map[int]bool{}
	for i := 0; i < len(pts); i += 3 {
		a, b := pts[i], pts[i+1]
		dx, dy := (a[0]+b[0])/2-cx, (a[1]+b[1])/2-cy
		if got := math.Hypot(a[0]-b[0], a[1]-b[1]) / math.Hypot(dx, dy); math.Abs(got-starBar) > .02 {
			t.Errorf("arm %d of the icon is %.3f of its radius wide, the cards' star %.3f", i/3, got, starBar)
		}
		// On an upright card the long side is upright.
		at := math.Atan2(dy, dx) - long + math.Pi/2
		for k, arm := range starArms {
			if d := math.Remainder(at-arm, math.Pi); math.Abs(d) < .03 {
				seen[k] = true
			}
		}
	}
	if len(seen) != len(starArms) {
		t.Errorf("only %d of the cards' star's bars lie as the icon's", len(seen))
	}
}
