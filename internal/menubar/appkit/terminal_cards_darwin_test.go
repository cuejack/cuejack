//go:build darwin

package appkit

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The notice rows' cards in Claude Code are the island's
// card: this test draws them with drawCard at the island's size and packs
// them into cards.js. The faces the island does not have (a request, a
// message, ...) are drawn here with its helpers, in its points.
const (
	cardsFile  = "../../../integrations/claude-code/shared/cards.js"
	cardsScale = 8.0 / 3 // 18 x 24 pt to 48 x 64 px: 3 x 2 cells at 2x
	cardsPxW   = 48
	cardsPxH   = 64
	// The logo's box in pixels: 10.5 pt about the centre holds the 9 pt logo
	// and every initial, inside the frame. It is symmetric, so a reversed
	// card's box is the same box turned.
	logoX, logoY, logoSide = 10, 18, 28
)

// terminalColours gives the drawing the terminal's own set until done: the
// cards there stand on a ground that Cuejack does not know, light or dark, so
// they follow no theme and have one fixed set, the light list's states and one
// working face (look.jsx has the tiles').
func terminalColours() (done func()) {
	vars := []*string{&cardGo, &cardNogo, &cardWait, &cardNeed, &cardCaller, &cardWorkFace}
	set := []string{cardLight.good, cardLight.nogo, cardLight.wait, cardLight.need, cardLight.caller, "#24423b"}
	was := make([]string, len(vars))
	for i, v := range vars {
		was[i], *v = *v, set[i]
	}
	return func() {
		for i, v := range vars {
			*v = was[i]
		}
	}
}

type pix [4]uint8

// readPixels is an owned image's pixels, not premultiplied; it releases
// the image.
func readPixels(t *testing.T, img objc.ID) []pix {
	t.Helper()
	if img == 0 {
		t.Fatal("a card could not be drawn")
	}
	defer cfRelease(img)
	rep := cls("NSBitmapImageRep").Send(sel("alloc")).Send(sel("initWithCGImage:"), img)
	defer rep.Send(sel("release"))
	w, h := objc.Send[int64](rep, sel("pixelsWide")), objc.Send[int64](rep, sel("pixelsHigh"))
	out := make([]pix, 0, w*h)
	for y := range h {
		for x := range w {
			var p [5]uint64
			rep.Send(sel("getPixel:atX:y:"), unsafe.Pointer(&p[0]), x, y)
			c := pix{uint8(p[0]), uint8(p[1]), uint8(p[2]), uint8(p[3])}
			// The bitmap is premultiplied.
			if a := int(c[3]); a > 0 && a < 255 {
				for i := range 3 {
					c[i] = uint8(min(255, (int(c[i])*255+a/2)/a))
				}
			} else if a == 0 {
				c = pix{}
			}
			out = append(out, c)
		}
	}
	return out
}

// cardEdge is a one pixel line along the card's outer edge, which parts a
// paper card from a light terminal. The corner stars stand clear of it.
func cardEdge(W, H float64) {
	lw := 1 / cardsScale
	setColor(cardInk, .2)
	strokePath(rounded(lw/2, lw/2, W-lw, H-lw, cardFormOf(W, H).round-lw/2), lw)
}

func line(color string, width float64, pts ...[]point) {
	b := cls("NSBezierPath").Send(sel("bezierPath"))
	for _, run := range pts {
		b.Send(sel("moveToPoint:"), run[0])
		for _, p := range run[1:] {
			b.Send(sel("lineToPoint:"), p)
		}
	}
	b.Send(sel("setLineCapStyle:"), uint64(1))
	b.Send(sel("setLineJoinStyle:"), uint64(1))
	setColor(color, 1)
	strokePath(b, width)
}

func dot(x, y, r float64, color string) {
	setColor(color, 1)
	cls("NSBezierPath").Send(sel("bezierPathWithOvalInRect:"), rect{Origin: point{X: x - r, Y: y - r}, Size: size{W: 2 * r, H: 2 * r}}).Send(sel("fill"))
}

func questionMark(cx, cy float64, color string) {
	b := cls("NSBezierPath").Send(sel("bezierPath"))
	at := func(i int) point { return point{X: cx + cardQuery[i][0], Y: cy + cardQuery[i][1]} }
	b.Send(sel("moveToPoint:"), at(0))
	b.Send(sel("curveToPoint:controlPoint1:controlPoint2:"), at(3), at(1), at(2))
	b.Send(sel("curveToPoint:controlPoint1:controlPoint2:"), at(6), at(4), at(5))
	b.Send(sel("setLineCapStyle:"), uint64(1))
	setColor(color, 1)
	strokePath(b, cardMarkQuery)
	dot(cx, cy+cardMarkDot, cardQueryDot, color)
}

func dashedCard(W, H float64, color string) {
	b := rounded(cardDashInset, cardDashInset, W-2*cardDashInset, H-2*cardDashInset, cardFormOf(W, H).round)
	dash := []float64{cardAshDash, cardAshGap}
	b.Send(sel("setLineDash:count:phase:"), unsafe.Pointer(&dash[0]), int64(2), 0.0)
	setColor(color, 1)
	strokePath(b, cardAshLine)
}

// The approval faces are bound by the island's briar, as it stands: the first
// small winding, from below, on a card of cardBound of its size. That one stands
// at the cell's top, so the bends have their room at its foot.
const (
	cardBound = .88
	underNext = "-under" // the face for a hand, under the next card
)

// boundFace draws card, a face of W by H, bound.
func boundFace(W, H float64, card func()) {
	begin, end := transparencyLayers()
	f := newBondForm(false, 0)
	// parts draws those of the bond over or under the card, drawn in as on the
	// island; each in a layer of its own, as a gap is cut out of one alone.
	parts := func(over bool) {
		withTransform(func(t objc.ID) {
			t.Send(sel("translateXBy:yBy:"), W/2*bondDrawn, H*bondMiddle*bondDrawn)
			t.Send(sel("scaleBy:"), 1-bondDrawn)
		}, func() {
			for _, p := range f.parts {
				if p.over != over || p.more {
					continue
				}
				own := slices.DeleteFunc(slices.Clone(p.cuts), func(c bondCut) bool { return c.more })
				ctx := cls("NSGraphicsContext").Send(sel("currentContext")).Send(sel("CGContext"))
				begin(ctx, 0)
				drawInk(f.ink(p, bondState{cuts: len(own)}, bondIron))
				end(ctx)
			}
		})
	}
	withTransform(func(t objc.ID) {
		t.Send(sel("translateXBy:yBy:"), W*(1-cardBound)/2, 0.0)
		t.Send(sel("scaleBy:"), cardBound)
	}, func() {
		parts(false)
		card()
		withTransform(func(objc.ID) {}, func() {
			rounded(0, 0, W, H, cardFormOf(W, H).round).Send(sel("addClip"))
			parts(true)
		})
	})
}

func transparencyLayers() (begin func(ctx, info objc.ID), end func(ctx objc.ID)) {
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		panic(err)
	}
	purego.RegisterLibFunc(&begin, cg, "CGContextBeginTransparencyLayer")
	purego.RegisterLibFunc(&end, cg, "CGContextEndTransparencyLayer")
	return begin, end
}

// filled is a coloured card with the island's frame, and its corner stars
// when starred.
func filled(W, H float64, fill string, starred bool) {
	r := cardFormOf(W, H).round
	setColor(fill, 1)
	rounded(0, 0, W, H, r).Send(sel("fill"))
	_, two := cardCorners(W, H)
	var idx []cornerIndex
	if starred {
		idx = two[:]
	}
	drawFrame(W, H, frameInset, r, idx, cardInk, cardMarkInk, cardFrameLine)
	for _, c := range idx {
		drawStar(c.x, c.y, indexStar, cardInk)
	}
}

// terminalFace draws a face of cards.js.
func (n *native) terminalFace(name, art string, W, H float64) {
	island := func(side, verdict string, fin bool) {
		n.drawCard(cardImage{side: side, art: art, verdict: verdict, finalizer: fin, w: W, h: H, scale: cardsScale})
		if side != sideWaiting && !fin {
			cardEdge(W, H)
		}
	}
	base, fin := strings.CutSuffix(name, "+")
	switch base {
	case "ok":
		island(sideFace, verdictNone, fin)
	case "go":
		island(sideFace, verdictGo, fin)
	case "nogo":
		island(sideFace, verdictNogo, fin)
	case "idle":
		island(sideBack, verdictNone, fin)
	case "queued":
		island(sideWaiting, verdictNone, false)
	case "working":
		setColor(cardWorkFace, 1)
		r, e := cardFormOf(W, H).round, cardWorkLine/2
		rounded(0, 0, W, H, r).Send(sel("fill"))
		setColor(cardGo, 1)
		strokePath(rounded(e, e, W-2*e, H-2*e, r-e), cardWorkLine)
		idx := cornersAt(W, H, edgedInset, edgedStar)
		drawFrame(W, H, edgedInset, r, idx[:], cardGo, edgedInk, cardFrameLine)
		for _, c := range idx {
			drawStar(c.x, c.y, c.r, cardGo)
		}
		n.drawLogo(art, map[bool]string{true: cardPaper}[art == "codex" || strings.HasPrefix(art, artInitial)], cardPaper, W/2, H/2, min(W, H)*cardLogoSide)
	case "approval", "ask", "approval" + underNext, "ask" + underNext:
		kind, under := strings.CutSuffix(base, underNext)
		fill := map[string]string{"approval": cardNeed, "ask": cardCaller}[kind]
		boundFace(W, H, func() {
			if !under {
				filled(W, H, fill, true)
			} else {
				// The next card would cut the lower star and the frame's right line
				// in two: this one has neither.
				r := cardFormOf(W, H).round
				_, two := cardCorners(W, H)
				withTransform(func(objc.ID) {}, func() {
					rounded(0, 0, W, H, r).Send(sel("addClip"))
					setColor(fill, 1)
					rounded(0, 0, W, H, r).Send(sel("fill"))
					drawFrame(W+8, H, frameInset, r, two[:1], cardInk, cardMarkInk, cardFrameLine)
				})
				drawStar(two[0].x, two[0].y, indexStar, cardInk)
			}
			line(cardInk, cardMarkBang, []point{{X: W / 2, Y: H/2 + cardBangTop}, {X: W / 2, Y: H/2 + cardBangFoot}})
			dot(W/2, H/2+cardMarkDot, cardBangDot, cardInk)
			cardEdge(W, H)
		})
	case "question", "query":
		filled(W, H, map[string]string{"question": cardNeed, "query": cardCaller}[base], true)
		questionMark(W/2, H/2, cardInk)
		cardEdge(W, H)
	case "uncertain", "unsure":
		cut, fill := H*cardUnsureCut, map[string]string{"uncertain": cardNeed, "unsure": cardCaller}[base]
		withTransform(func(objc.ID) {}, func() {
			cls("NSBezierPath").Send(sel("bezierPathWithRect:"), rect{Size: size{W: W, H: cut}}).Send(sel("addClip"))
			filled(W, H, fill, true)
			cardEdge(W, H)
		})
		withTransform(func(objc.ID) {}, func() {
			cls("NSBezierPath").Send(sel("bezierPathWithRect:"), rect{Origin: point{Y: cut + cardUnsureGap}, Size: size{W: W, H: H}}).Send(sel("addClip"))
			dashedCard(W, H, fill)
		})
		for _, dx := range []float64{-cardUnsureStep, 0, cardUnsureStep} {
			dot(W/2+dx, H*cardUnsureDots, cardUnsureDot, cardInk)
		}
	case "fail":
		island(sideFailed, verdictNone, false)
	case "message":
		filled(W, H, cardCaller, false)
		setColor(cardInk, 1)
		rounded(W/2-cardMailW/2, H/2-cardMailH/2, cardMailW, cardMailH, 1).Send(sel("fill"))
		x, y := cardMailW/2-cardMailInset, cardMailH/2-cardMailInset
		line(cardCaller, cardMailLine, []point{{X: W/2 - x, Y: H/2 - y}, {X: W / 2, Y: H/2 + cardMailFold}, {X: W/2 + x, Y: H/2 - y}})
		cardEdge(W, H)
	case "timer":
		filled(W, H, cardCaller, false)
		dot(W/2, H/2, cardClock, cardInk)
		line(cardCaller, cardClockLine, []point{{X: W / 2, Y: H/2 - cardClockUp}, {X: W / 2, Y: H / 2}, {X: W/2 + cardClockRight, Y: H / 2}})
		cardEdge(W, H)
	case "canceled":
		dashedCard(W, H, cardWait)
	case "was-approval":
		dashedCard(W, H, cardWait)
		line(cardWait, 2.2, []point{{X: W / 2, Y: H/2 + cardBangTop}, {X: W / 2, Y: H/2 + cardBangFoot}})
		dot(W/2, H/2+cardMarkDot, 1.2, cardWait)
	case "was-uncertain":
		dashedCard(W, H, cardWait)
		for _, dx := range []float64{-cardUnsureStep, 0, cardUnsureStep} {
			dot(W/2+dx, H/2, cardUnsureDot, cardWait)
		}
	case "unreadable", "was-question":
		dashedCard(W, H, cardWait)
		questionMark(W/2, H/2, cardWait)
	}
}

// The faces of cards.js; "+" is the finalizer's rim. The faces with a logo
// are drawn with Claude Code's; another art replaces the logo's box, by
// the face's ground.
var (
	cardFaces   = []string{"ok", "ok+", "go", "go+", "nogo", "nogo+", "idle", "idle+", "working", "queued", "approval", "question", "uncertain", "unsure", "ask", "query", "fail", "message", "timer", "canceled", "unreadable", "was-approval", "was-question", "was-uncertain", "approval" + underNext, "ask" + underNext}
	logoGrounds = []string{"ok", "working", "queued"}
)

func logoArts() []string {
	out := []string{"codex", "antigravity"}
	for _, r := range "abcdefghijklmnopqrstuvwxyz0123456789?" {
		out = append(out, artInitial+string(r))
	}
	return out
}

// packed is cards.js as data: a palette of RGBA colours, and each sprite
// as [run, colour] byte pairs in base64.
type packed struct {
	Card    [2]int            `json:"card"` // width, height
	Box     [3]int            `json:"box"`  // the logo's: x, y, side
	Palette string            `json:"palette"`
	Faces   map[string]string `json:"faces"`
	Logos   map[string]string `json:"logos"` // "ground art"
}

func dist(a, b pix) int {
	if a[3] == 0 && b[3] == 0 {
		return 0
	}
	d := 0
	for i := range a {
		x := int(a[i]) - int(b[i])
		d += x * x
	}
	return d
}

func nearest(p []pix, c pix) (at, d int) {
	d = math.MaxInt
	for i, q := range p {
		if x := dist(q, c); x < d {
			at, d = i, x
		}
	}
	return at, d
}

// drawTerminalCards renders every sprite: the faces, and the logo boxes.
func drawTerminalCards(t *testing.T) (faces, logos map[string][]pix) {
	t.Helper()
	defer terminalColours()()
	n := &native{plugins: plugins}
	W, H := islandRow.card.W, islandRow.card.H
	render := func(name, art string) []pix {
		px := readPixels(t, bitmap(W, H, cardsScale, func() { n.terminalFace(name, art, W, H) }))
		if len(px) != cardsPxW*cardsPxH {
			t.Fatalf("a card of %d pixels", len(px))
		}
		return px
	}
	faces, logos = map[string][]pix{}, map[string][]pix{}
	for _, f := range cardFaces {
		faces[f] = render(f, "claude")
	}
	for _, g := range logoGrounds {
		for _, a := range logoArts() {
			full := render(g, a)
			var b []pix
			for y := range logoSide {
				b = append(b, full[(logoY+y)*cardsPxW+logoX:][:logoSide]...)
			}
			// The box holds all that differs from the face, and nothing of
			// the frame: it fits every face of its ground.
			for i, c := range full {
				x, y := i%cardsPxW, i/cardsPxW
				in := x >= logoX && x < logoX+logoSide && y >= logoY && y < logoY+logoSide
				if !in && dist(c, faces[g][i]) > 48 {
					t.Fatalf("%s %s differs from the face outside the logo's box at %d,%d", g, a, x, y)
				}
				if edge := x == logoX || x == logoX+logoSide-1 || y == logoY || y == logoY+logoSide-1; in && edge && g == "ok" {
					for _, f := range []string{"ok+", "go", "go+", "nogo", "nogo+"} {
						if dist(faces[f][i], faces[g][i]) > 48 {
							t.Fatalf("the logo's box cuts %s at %d,%d", f, x, y)
						}
					}
				}
			}
			logos[g+" "+strings.TrimPrefix(a, artInitial)] = b
		}
	}
	return faces, logos
}

func packCards(faces, logos map[string][]pix) packed {
	count := map[pix]int{}
	for _, m := range []map[string][]pix{faces, logos} {
		for _, px := range m {
			for _, c := range px {
				count[c]++
			}
		}
	}
	all := make([]pix, 0, len(count))
	for c := range count {
		if c[3] != 0 {
			all = append(all, c)
		}
	}
	slices.SortFunc(all, func(a, b pix) int {
		if count[a] != count[b] {
			return count[b] - count[a]
		}
		return bytes.Compare(a[:], b[:])
	})
	// The most used colours, each at least some distance from the others:
	// the smallest distance that leaves at most 255 and transparent.
	var pal []pix
	for limit := 16; ; limit += limit / 2 {
		pal = []pix{{}}
		for _, c := range all {
			if _, d := nearest(pal, c); d > limit {
				pal = append(pal, c)
			}
		}
		if len(pal) <= 256 {
			break
		}
	}
	var raw []byte
	for _, c := range pal {
		raw = append(raw, c[:]...)
	}
	out := packed{Card: [2]int{cardsPxW, cardsPxH}, Box: [3]int{logoX, logoY, logoSide}, Palette: base64.StdEncoding.EncodeToString(raw), Faces: map[string]string{}, Logos: map[string]string{}}
	pack := func(px []pix) string {
		var b []byte
		for _, c := range px {
			i, _ := nearest(pal, c)
			if k := len(b); k > 0 && b[k-1] == byte(i) && b[k-2] < 255 {
				b[k-2]++
			} else {
				b = append(b, 1, byte(i))
			}
		}
		return base64.StdEncoding.EncodeToString(b)
	}
	for k, px := range faces {
		out.Faces[k] = pack(px)
	}
	for k, px := range logos {
		out.Logos[k] = pack(px)
	}
	return out
}

const cardsHead = `// Generated: the island's card (internal/menubar/appkit drawCard) as sprites
// for the notice rows; see TestTerminalCardsAreTheIslandsCard. Do not edit:
//   CUEJACK_UPDATE_CARDS=1 make test PKGS=./internal/menubar/appkit RUN=TestTerminalCards
// Logos: lobehub/lobe-icons, MIT, Copyright (c) 2023 LobeHub (THIRD_PARTY_NOTICES.md).
export const CARDS = `

// maxCards bounds the generated file.
const maxCards = 160 << 10

// faceColours names the colours that fill each face, by their roles in the
// tiles' palette (look.jsx).
var faceColours = map[string][]string{
	"ok": {"paper"}, "ok+": {"paper", "brand"}, "go": {"paper", "live"}, "go+": {"paper", "brand", "live"},
	"nogo": {"paper", "fail"}, "nogo+": {"paper", "brand", "fail"}, "idle": {"brand"}, "idle+": {"brand", "paper"},
	"working": {"face", "live"}, "queued": {"t3"}, "fail": {"fail"}, "message": {"info"}, "timer": {"info"},
	"approval": {"gold"}, "question": {"gold"}, "uncertain": {"gold"}, "ask": {"info"}, "query": {"info"}, "unsure": {"info"},
	"approval" + underNext: {"gold"}, "ask" + underNext: {"info"},
	"canceled": {"t3"}, "unreadable": {"t3"}, "was-approval": {"t3"}, "was-question": {"t3"}, "was-uncertain": {"t3"},
}

// tileColours are the terminal's fixed colours by role: look.jsx's dark
// tiles, and the picture's own working face, which no tile has.
func tileColours(t *testing.T) map[string]pix {
	t.Helper()
	b, err := os.ReadFile("../../../integrations/claude-code/shared/look.jsx")
	if err != nil {
		t.Fatal(err)
	}
	card := regexp.MustCompile(`(?m)^const CARD = \{.*\}$`).Find(b)
	dark := regexp.MustCompile(`(?s)\n  dark: \{.*?\}`).Find(b)
	out := map[string]pix{"face": {0x24, 0x42, 0x3b, 255}}
	for _, m := range regexp.MustCompile(`(\w+): '#([0-9a-f]{6})'`).FindAllSubmatch(append(card, dark...), -1) {
		c, _ := hex.DecodeString(string(m[2]))
		out[string(m[1])] = pix{c[0], c[1], c[2], 255}
	}
	return out
}

// mostUsed are the three opaque colours that fill most of px.
func mostUsed(px []pix) []pix {
	count := map[pix]int{}
	var all []pix
	for _, c := range px {
		if c[3] == 255 {
			if count[c]++; count[c] == 1 {
				all = append(all, c)
			}
		}
	}
	slices.SortFunc(all, func(a, b pix) int { return cmp.Or(count[b]-count[a], bytes.Compare(a[:], b[:])) })
	return all[:min(3, len(all))]
}

// The notice rows' sprites are the island's card as drawCard draws it now:
// a change of the card without a new cards.js fails here. The two are
// compared by pixel with room for the palette and for another macOS's
// antialiasing. That room hides another shade of a whole face, so the colours
// that fill a face are compared apart: a sprite's are the tiles' own, exactly,
// and the drawing's are those within two steps a channel.
func TestTerminalCardsAreTheIslandsCard(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	faces, logos := drawTerminalCards(t)
	if os.Getenv("CUEJACK_UPDATE_CARDS") == "1" {
		b, err := json.MarshalIndent(packCards(faces, logos), "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cardsFile, []byte(cardsHead+string(b)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	file, err := os.ReadFile(cardsFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(file) > maxCards {
		t.Errorf("cards.js is %d bytes, more than %d", len(file), maxCards)
	}
	body, ok := strings.CutPrefix(string(file), cardsHead)
	var p packed
	if err := json.Unmarshal([]byte(body), &p); !ok || err != nil {
		t.Fatalf("cards.js: head %v, %v", ok, err)
	}
	raw, _ := base64.StdEncoding.DecodeString(p.Palette)
	tiles := tileColours(t)
	compare := func(name, sprite string, want []pix, roles []string) {
		b, err := base64.StdEncoding.DecodeString(sprite)
		var got []pix
		for i := 0; err == nil && i+1 < len(b); i += 2 {
			at := int(b[i+1]) * 4
			if at+4 > len(raw) {
				t.Fatalf("%s: colour %d is not in the palette", name, b[i+1])
			}
			for range b[i] {
				got = append(got, pix(raw[at:at+4]))
			}
		}
		if err != nil || len(got) != len(want) {
			t.Errorf("%s: %d pixels, want %d, %v", name, len(got), len(want), err)
			return
		}
		for _, role := range roles {
			c, ok := tiles[role]
			if !ok || !slices.Contains(mostUsed(got), c) {
				t.Errorf("%s: the tiles' %s %x does not fill the sprite: %x", name, role, c, mostUsed(got))
			}
			if _, d := nearest(mostUsed(want), c); d > 3*2*2 {
				t.Errorf("%s: the tiles' %s %x does not fill the drawing: %x", name, role, c, mostUsed(want))
			}
		}
		far := 0
		for i := range got {
			if dist(got[i], want[i]) > 60*60 {
				far++
			}
		}
		// A mark moved by .3 pt changes 20 pixels; the same drawing none on the
		// macOS that made cards.js (27), and at most 9 seen on another (26).
		if far > 12 {
			t.Errorf("%s: %d of %d pixels differ from the island's drawing; write cards.js again (its head says how)", name, far, len(want))
		}
	}
	if p.Card != [2]int{cardsPxW, cardsPxH} || p.Box != [3]int{logoX, logoY, logoSide} {
		t.Errorf("cards.js has cards of %v with logos at %v", p.Card, p.Box)
	}
	if len(p.Faces) != len(faces) || len(p.Logos) != len(logos) {
		t.Errorf("cards.js has %d faces and %d logos, want %d and %d", len(p.Faces), len(p.Logos), len(faces), len(logos))
	}
	for k, px := range faces {
		if faceColours[k] == nil {
			t.Errorf("face %s has no colours in faceColours", k)
		}
		compare("face "+k, p.Faces[k], px, faceColours[k])
	}
	for k, px := range logos {
		compare("logo "+k, p.Logos[k], px, nil)
	}
}
