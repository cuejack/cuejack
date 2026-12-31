package appkit

import (
	"strconv"
	"time"
)

// The island's ear: while something needs the owner and no play shows, a
// small still part of the island beside the notch (a capsule without one),
// with a hand and how many needs there are.

// earLook is what the ear shows: how many needs (0: there is no ear), and
// whether a fresh read says so: else it is dashed and has no gold.
type earLook struct {
	needs int
	fresh bool
}

func (e earLook) on() bool { return e.needs > 0 }

// count is the ear's number.
func (e earLook) count() string { return strconv.Itoa(e.needs) }

// spoken is the ear for a screen reader.
func (e earLook) spoken() string {
	if !e.on() {
		return ""
	}
	s := e.count() + " need you"
	if e.needs == 1 {
		s = "1 needs you"
	}
	if !e.fresh {
		s += ", not updated"
	}
	return s
}

// The ear's sizes, in points: how far it stands out of the notch with one
// digit, the capsule with one digit, the hand, the gaps from the notch to the
// hand and from it to the count, the count's font and a digit's width in it.
const (
	earW      = 42.0
	earPillW  = 64.0
	earPillH  = 22.0
	earHand   = 12.0
	earLead   = 6.0
	earGap    = 3.0
	earPt     = 11.0
	earWeight = .3
	earDigit  = 6.8
	// The line of an ear without a fresh read.
	earLine, earInset   = 1.0, 1.5
	earDash, earDashGap = 2.5, 2.0
)

// The ear's motion: its content fades out as a play opens and in as the
// island comes back to it; what changes in place fades as a play's words do;
// at the end it lowers and fades.
const (
	earOut    = 120 * time.Millisecond
	earIn     = 150 * time.Millisecond
	earChange = islandWordIn
	earSettle = settleLength
	earLower  = 2.0
)

// home is the island on screen s with no play: the closed shape (the notch,
// or the small pill that is not seen), with e's ear out of its right side, or
// the capsule.
func (s islandScreen) home(e earLook) islandGeo {
	closed, _, _ := islandShapes(islandWindowW/2, s.notch, s.notchH, s.band, false)
	if !e.on() {
		return closed
	}
	more := float64(len(e.count())-1) * earDigit
	if closed.float {
		closed.bodyW, closed.h, closed.radius = earPillW+more, earPillH, earPillH/2
		return closed
	}
	closed.cx += (earW + more) / 2
	closed.bodyW += earW + more
	return closed
}

// earRect is the part of the island on s that e's ear is, in the island's
// window from its top left: the capsule, or what stands out of the notch.
func (s islandScreen) earRect(e earLook) rect {
	g := s.home(e)
	x, w := g.cx-g.bodyW/2, g.bodyW
	if !g.float {
		x, w = x+s.notch, w-s.notch
	}
	return rect{Origin: point{X: x, Y: g.top}, Size: size{W: w, H: g.h}}
}

// earPlaces are the left ends of the hand and of the count, and the line
// that both are centred on, in the ear's shape g on s.
func (s islandScreen) earPlaces(e earLook, g islandGeo) (hand, count, middle float64) {
	hand = g.cx - g.bodyW/2 + s.notch + earLead
	if g.float {
		hand = g.cx - (earHand+earGap+float64(len(e.count()))*earDigit)/2
	}
	return hand, hand + earHand + earGap, g.top + g.h/2
}

// earEdge is the line along the ear on s, just inside: round the capsule, or
// from the notch along the ear's foot and side.
func (s islandScreen) earEdge(e earLook) []pathStep {
	g := s.home(e)
	r, bot := g.cx+g.bodyW/2-earInset, g.top+g.h-earInset
	if g.float {
		g.top, g.bodyW, g.h, g.radius = g.top+earInset, g.bodyW-2*earInset, g.h-2*earInset, g.radius-earInset
		return islandPath(g)
	}
	k := cornerReach * (g.radius - earInset)
	return []pathStep{
		{'M', []float64{g.cx - g.bodyW/2 + s.notch + 1, bot}},
		{'L', []float64{r - k, bot}},
		corner(r-k, bot, r, bot-k, r, bot),
		{'L', []float64{r, g.top + 1}},
	}
}

// earAfter is when a shape that springs by s is near enough to its end for
// the ear's content.
func earAfter(s springSpec) time.Duration {
	first, _ := s.times(.9)
	return first
}

// The hand in a 16 × 16 box: four fingers and a thumb as lines over a full
// palm. The fingers stand on whole pixels at 12 pt, so it reads as a hand at 1
// pixel a point too, where an outlined one (the canvas's) is a blot.
const (
	earFingers    = "M4.667 7.6V4M7.333 7V2.3M10 7V2.7M12.667 7.6V4.6M5 10.8L2.5 8.8"
	earFingerLine = "1.5"
	earPalm       = "M4 7.3H13.4V10a4.2 4.2 0 01-4.2 4.2H8.4A4.2 4.2 0 015.2 12.7L4 11.2Z"
)

// How an ear comes that no play leaves behind.
const (
	earComes  = "comes"  // the first need: it grows out of the notch
	earMoves  = "moves"  // to the display with the focus, or back when what covered it went: it fades in
	earStands = "stands" // in the place of a play that was cut: it is there
)
