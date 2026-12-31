package appkit

import (
	"math"

	"github.com/cuejack/cuejack/internal/menubar"
)

// The card's table: every number and colour of the one card. drawCard
// (the island) draws from it, and the popover's and the phone's card faces are
// generated from it (card_svg_test.go, card_swift_test.go), so a card is the
// same object on each. Paper, ink and the brand are the card's own. Its state
// colours are the dark theme's (menubar.Themes): the default's here, the
// chosen one's in the popover and on the phone. On a light page they are
// cardLight. The terminal's cards have a fixed set of their own
// (terminal_cards_darwin_test.go).

// The faces' colours that are the card's own. Paper is a little dimmer than
// white, so the card is not brighter than the island's words.
const (
	cardPaper = menubar.CardPaper
	cardInk   = menubar.CardInk
	cardStar  = "#e26141"
	cardRose  = "#b8325a"
	cardWhite = "#ffffff"
)

// The colours of the default dark theme.
var (
	cardBrand = menubar.FixedDark.Brand
	cardGo    = menubar.DefaultTheme().Live
	cardNogo  = menubar.DefaultTheme().Fail
	cardWait  = menubar.DefaultTheme().Text3
	// The faces a list has beyond the island's: a need of the owner and a
	// need the caller decides, a card in work, one at rest, one in work
	// that is silent.
	cardNeed     = menubar.DefaultTheme().Needs
	cardCaller   = menubar.DefaultTheme().Info
	cardWorkFace = menubar.DefaultTheme().CardWork
	cardRestFace = menubar.DefaultTheme().Chip
	cardSilent   = menubar.DefaultTheme().Caution
	// The brand's own card, the app icon's: white with the
	// star in brand, on a light surface the light theme's brand. The Live
	// Activity shows it while nothing waits.
	cardMarkLight = menubar.FixedLight.Brand
)

// cardLight is the light appearance's cards, which no dark theme changes: the
// states have their own values, a card without a result yet stands light, so
// the results (paper) are seen first, and each solid card gets a grey line,
// since paper on a light list has a contrast of 1.1 only.
var cardLight = struct {
	good, nogo, wait, need, caller                           string
	workFace, workEdge, silentEdge, restFace, restEdge, edge string
}{
	"#7fb8a8", "#de5d7a", "#8c9a93", "#e8c35a", "#8fb3c7",
	menubar.Light.CardWork, menubar.Light.Live, menubar.Light.Caution, "#dfe3dc", menubar.Light.Border, menubar.Light.Border,
}

// cardForm is a card's drawing at one size class.
type cardForm struct {
	round, inset         float64 // the corner radius, the frame's inset
	band                 float64 // a verdict's foot band
	backStar             float64 // the radius of the back's star
	stars, framed, logos bool    // corner stars, a hairline frame, a logo
}

// cardFormOf is the form of a w × h card: full from 16 pt wide; no corner
// stars below; no frame and no logo below 12.
func cardFormOf(w, h float64) cardForm {
	switch {
	case w >= 16:
		return cardForm{2.5, frameInset, cardBand, 4, true, true, true}
	case w >= 12:
		return cardForm{1.6, 1.1, 3.4, 2.8, false, true, true}
	default:
		return cardForm{1.6, 1.1, math.Max(2, h*.24), w * .3, false, false, false}
	}
}

// markScale is the size of a card's own mark (a cross, !, ?) on a w × h
// card: 1 on the row's 18 × 24.
func markScale(w, h float64) float64 { return math.Min(w/18, h/24) }

// The lines, in points.
const (
	cardFrameLine, cardFrameInk  = .5, .34 // the frame, its ink's alpha
	cardNogoLine                 = .9      // the frame of a NOGO, in rose
	cardBackInk                  = .6      // the back's white frame
	cardBandLine, cardBandInk    = .5, .28 // the band's top line
	cardLogoSide, cardWaitLogo   = .5, .85 // of the short side; of that
	cardDashInset, cardDashLine  = .6, .75 // the waiting outline
	cardDash, cardDashGap        = 1.6, 1.2
	cardMarkInk                  = .4  // the frame on a coloured face
	cardWorkLine                 = 1.5 // the edge of a card in work
	cardSmallLine                = 1.2 // of a resting card below 12 pt
	cardEdgeLine                 = .5  // the grey line on light
	cardAshLine                  = .9
	cardAshDash, cardAshGap      = 1.9, 1.6
	cardUnsureCut                = .6 // where the uncertain card is cut
	cardUnsureDots               = .36
	cardMarkBang, cardMarkQuery  = 2.5, 1.9 // the strokes of ! and ?
	cardMarkCross, cardCrossHalf = 2.2, 3.4
)

// The need's marks, in points on the row's 18 × 24 from the card's middle
// (markScale sizes them): the stroke of ! from its top to its foot, the dot
// below ! and ? with its radius under each, and the uncertain card's dots:
// their radius, the step between them and the room under its cut.
const (
	cardBangTop, cardBangFoot     = -5.0, 1.0
	cardMarkDot                   = 4.9
	cardBangDot, cardQueryDot     = 1.3, 1.15
	cardUnsureDot, cardUnsureStep = 1.1, 3.6
	cardUnsureGap                 = 1.4
)

// The envelope of a message's card on the row's 18 × 24, from its middle: its
// size, the fold's inset from its edge, how far the fold comes down, its line.
const (
	cardMailW, cardMailH        = 10.4, 7.4
	cardMailInset, cardMailFold = 1.1, .8
	cardMailLine                = 1.2
)

// The clock of a schedule's card, from the card's middle: its radius, its two
// hands (up and to the right) and their line.
const (
	cardClock                   = 4.8
	cardClockUp, cardClockRight = 3.1, 2.5
	cardClockLine               = 1.2
)

// cardQuery is the stroke of ?: its start, then two curves, each two
// control points and its end.
var cardQuery = [7][2]float64{{-2.7, -2.6}, {-2.5, -6.3}, {2.7, -6.3}, {2.7, -2.7}, {2.7, -.8}, {0, -.4}, {0, 1.6}}

// The corner indexes of a big card's face, as a playing card's: each is a
// small star centred on the frame line, which breaks around it with an
// even gap. A star's radius, the gap, the verdict band's height, the
// frame's inset; the width of the finalizer's rim along the card's outer
// edge (one whole pixel at 1x, two at 2x).
const (
	indexStar  = 1.25
	indexGap   = .8
	cardBand   = 4.6
	frameInset = 2.9
	rimWidth   = 1.0
)

// The frame and the corner stars of a big card with an edge (at work, silent,
// at rest), in the edge's colour. They stand further in than paper's, clear of
// the edge, and the frame lies on whole pixels at 2x. The frame is quiet, so
// the logo and a result stay the brightest.
const (
	edgedInset = 3.75
	edgedStar  = 1.15
	edgedInk   = .55 // the frame's alpha
)

// The star is the app icon's: three bars crossing, six arms. The icon's
// card leans and its star with it, so on an upright card one bar stands
// upright. starBar is a bar's width, of the star's radius.
var starArms = [...]float64{math.Pi / 2, 5 * math.Pi / 6, 7 * math.Pi / 6}

const starBar = .5
