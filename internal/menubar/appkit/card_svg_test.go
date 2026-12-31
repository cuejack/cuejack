package appkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The popover's cards: SVG paths generated from the card's table, written
// into the page between its marks. The page draws only from them, so its
// cards cannot differ from the island's: a change of the table fails
// TestPopoverCardsAreTheTables until the page is generated again
// (CUEJACK_UPDATE_CARDS=1), and TestPopoverCardsLookLikeDrawCard compares
// the two drawings.
const cardPage = "../web/index.html"

// tone is a card's colour that follows the theme or the appearance: its
// token's value in a dark theme (css), in the default one (hex), on a light
// page, and the role that the phone's CardColor reads, "" for a fixed one.
type tone struct{ css, hex, light, role string }

const (
	inkGood     = "card-live"
	inkNogo     = "card-fail"
	inkWait     = "card-wait"
	inkNeed     = "card-needs"
	inkCaller   = "card-info"
	inkWork     = "card-work"
	inkWorkEdge = "card-work-edge"
	inkSilent   = "card-silent-edge"
	inkRest     = "card-rest"
	inkRestEdge = "card-rest-edge"
	inkOn       = "card-on"
	inkEdge     = "card-edge"
	inkMark     = "card-mark"
)

// tones are the card's tokens. card-work stands with the page's colours: it
// has a value of its own in each theme. The mark is only on the phone.
var tones = map[string]tone{
	inkGood:     {"var(--live)", cardGo, cardLight.good, "live"},
	inkNogo:     {"var(--fail)", cardNogo, cardLight.nogo, "fail"},
	inkWait:     {"var(--text3)", cardWait, cardLight.wait, "text3"},
	inkNeed:     {"var(--needs)", cardNeed, cardLight.need, "needs"},
	inkCaller:   {"var(--info)", cardCaller, cardLight.caller, "info"},
	inkWork:     {"", cardWorkFace, cardLight.workFace, "cardWork"},
	inkWorkEdge: {"var(--live)", cardGo, cardLight.workEdge, "live"},
	inkSilent:   {"var(--caution)", cardSilent, cardLight.silentEdge, "caution"},
	inkRest:     {"var(--chip)", cardRestFace, cardLight.restFace, "chip"},
	inkRestEdge: {"var(--text3)", cardWait, cardLight.restEdge, "text3"},
	inkOn:       {cardPaper, cardPaper, cardInk, ""},
	inkEdge:     {"none", "none", cardLight.edge, ""},
	inkMark:     {"", cardBrand, cardMarkLight, ""},
}

// token is a tone as the page's SVG names it, toneOf the tone of a colour
// that is one.
func token(name string) string { return "var(--" + name + ")" }

func toneOf(color string) (tone, bool) {
	t, ok := tones[strings.TrimSuffix(strings.TrimPrefix(color, "var(--"), ")")]
	return t, ok
}

// svgPath is one path of a card, its fields the SVG attributes the page
// sets. Class is set on the edge that breathes.
type svgPath struct {
	Class   string  `json:"class,omitempty"`
	D       shape   `json:"d"`
	Fill    string  `json:"fill"`
	Stroke  string  `json:"stroke,omitempty"`
	Width   float64 `json:"stroke-width,omitempty"`
	Opacity float64 `json:"opacity,omitempty"`
	Dash    string  `json:"stroke-dasharray,omitempty"`
	Cap     string  `json:"stroke-linecap,omitempty"`
}

// svgCard is one card at one size: its paths, bottom first, and its logo,
// drawn over them in the middle: its side, its ink (a mono logo, and a
// currentColor one), whether every logo takes the ink. Reversed: the card
// stands on its head.
type svgCard struct {
	W        float64   `json:"w"`
	H        float64   `json:"h"`
	Logo     float64   `json:"logo,omitempty"`
	Ink      string    `json:"ink,omitempty"`
	Mono     bool      `json:"mono,omitempty"`
	Reversed bool      `json:"reversed,omitempty"`
	Paths    []svgPath `json:"paths"`
}

// The page's sizes: a row, a folded project's cards, a swarm's hand, the
// branch list of a task page, a branch's head; the needs card and a task
// page show the row's card larger. Below 12 pt only a round's links show,
// so only their faces are made.
var (
	pageSizes  = [][2]float64{{18, 24}, {15, 20}, {13.5, 18}, {9, 12}, {7.5, 10}}
	pageFaces  = []string{"ok", "go", "nogo", "back", "fail", "working", "silent", "resting", "queued", "approval", "question", "uncertain", "ask", "query", "canceled"}
	linkFaces  = []string{"ok", "go", "nogo", "fail", "working", "resting", "queued"}
	rimmedFace = map[string]string{"ok": cardBrand, "go": cardBrand, "nogo": cardBrand, "back": cardPaper, "fail": cardPaper}
)

// coord writes a coordinate, to a thousandth of a point.
func coord(v float64) string {
	return strconv.FormatFloat(math.Round(v*1000)/1000+0, 'f', -1, 64)
}

// seg is one step of a shape, in points: M x y, L x y, H x, V y and Z as in
// SVG; C two control points and the end; A and a a quarter circle of radius r
// to x y, clockwise and against the clock; O a circle at x y of radius r. The
// page (String) and the phone (swift) write the same steps.
type seg struct {
	op byte
	v  []float64
}

type shape []seg

// d makes a shape: each letter, then its numbers.
func d(parts ...any) shape {
	var s shape
	for _, p := range parts {
		switch p := p.(type) {
		case string:
			s = append(s, seg{op: p[0]})
		case float64:
			s[len(s)-1].v = append(s[len(s)-1].v, p)
		}
	}
	return s
}

// String is the shape as an SVG path.
func (s shape) String() string {
	var b strings.Builder
	put := func(letter string, v ...float64) {
		b.WriteString(letter)
		for i, x := range v {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(coord(x))
		}
	}
	for _, g := range s {
		switch v := g.v; g.op {
		case 'A':
			put("A", v[0], v[0], 0, 0, 1, v[1], v[2])
		case 'a':
			put("A", v[0], v[0], 0, 0, 0, v[1], v[2])
		case 'O':
			x, y, r := v[0], v[1], v[2]
			put("M", x-r, y)
			put("a", r, r, 0, 1, 0, 2*r, 0)
			put("a", r, r, 0, 1, 0, -2*r, 0)
			put("Z")
		default:
			put(string(g.op), v...)
		}
	}
	return b.String()
}

func (s shape) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

func roundRect(x, y, w, h, r float64) shape {
	return d("M", x+r, y, "H", x+w-r, "A", r, x+w, y+r, "V", y+h-r, "A", r, x+w-r, y+h, "H", x+r, "A", r, x, y+h-r, "V", y+r, "A", r, x+r, y, "Z")
}

// dashedRect is the rounded outline from the corner and in the direction
// AppKit walks it, so the dashes fall alike.
func dashedRect(x, y, w, h, r float64) shape {
	return d("M", x+r, y+h, "A", r, x, y+h-r, "V", y+r, "A", r, x+r, y, "H", x+w-r, "A", r, x+w, y+r, "V", y+h-r, "A", r, x+w-r, y+h, "Z")
}

func disc(x, y, r float64) shape { return d("O", x, y, r) }

func starPath(cx, cy, r float64) shape {
	var s shape
	for _, t := range starArms {
		x, y := r*math.Cos(t), r*math.Sin(t)
		s = append(s, d("M", cx-x, cy-y, "L", cx+x, cy+y)...)
	}
	return s
}

// framePath is the frame of a card of corner radius round, inset from its
// edge and open around the corner stars that show, of radius star.
func framePath(w, h, round, inset, star float64, top, foot bool) shape {
	x0, y0, x1, y1, r, e := inset, inset, w-inset, h-inset, math.Max(.6, round-inset*.6), star+indexGap
	if !top && !foot {
		return roundRect(x0, y0, x1-x0, y1-y0, r)
	}
	s := d("M", x0+e, y0, "H", x1-r, "A", r, x1, y0+r)
	if foot {
		s = append(s, d("V", y1-e, "M", x1-e, y1)...)
	} else {
		s = append(s, d("V", y1-r, "A", r, x1-r, y1)...)
	}
	return append(s, d("H", x0+r, "A", r, x0, y1-r, "V", y0+e)...)
}

// frames reports whether the form has its frame: beside a finalizer's rim
// a small card's frame would run into it.
func (f cardForm) frames(finalizer bool) bool { return f.framed && (f.stars || !finalizer) }

// cardSVG is a face at w × h, as drawCard draws it where both have the
// face; a finalizer's has its rim.
func cardSVG(face string, w, h float64, finalizer bool) svgCard {
	f := cardFormOf(w, h)
	c := svgCard{W: w, H: h}
	cx, cy, k := w/2, h/2, markScale(w, h)
	small := !f.framed
	add := func(p svgPath) {
		if p.Fill == "" {
			p.Fill = "none"
		}
		c.Paths = append(c.Paths, p)
	}
	base := func(color string) { add(svgPath{D: roundRect(0, 0, w, h, f.round), Fill: color}) }
	stroke := func(path shape, color string, width, alpha float64) {
		if alpha == 1 {
			alpha = 0
		}
		add(svgPath{D: path, Stroke: color, Width: width, Opacity: alpha})
	}
	round := func(path shape, color string, width float64) {
		add(svgPath{D: path, Stroke: color, Width: math.Round(width*1000) / 1000, Cap: "round"})
	}
	frame := func(color string, width, alpha float64, top, foot bool) {
		if f.frames(finalizer) {
			stroke(framePath(w, h, f.round, f.inset, indexStar, top && f.stars, foot && f.stars), color, width, alpha)
		}
	}
	star := func(x, y float64, color string) {
		if f.stars {
			stroke(starPath(x, y, indexStar), color, indexStar*starBar, 1)
		}
	}
	logo := func(ink string) {
		if f.logos {
			c.Logo, c.Ink = math.Min(w, h)*cardLogoSide, ink
		}
	}
	// finish draws what lies on every solid card last: a finalizer's rim,
	// and the grey line of the light appearance, which a brand rim does
	// without.
	finish := func() {
		if rim, ok := rimmedFace[face]; ok && finalizer {
			stroke(roundRect(rimWidth/2, rimWidth/2, w-rimWidth, h-rimWidth, f.round-rimWidth/2), rim, rimWidth, 1)
			if rim != cardPaper {
				return
			}
		}
		add(svgPath{D: roundRect(cardEdgeLine/2, cardEdgeLine/2, w-cardEdgeLine, h-cardEdgeLine, f.round-cardEdgeLine/2), Stroke: token(inkEdge), Width: cardEdgeLine})
	}
	dashed := func(line, dash, gap float64) {
		add(svgPath{D: dashedRect(cardDashInset, cardDashInset, w-2*cardDashInset, h-2*cardDashInset, f.round), Stroke: token(inkWait), Width: line, Dash: coord(dash) + " " + coord(gap)})
	}
	bang := func() {
		round(d("M", cx, cy+cardBangTop*k, "V", cy+cardBangFoot*k), cardInk, cardMarkBang*k)
		add(svgPath{D: disc(cx, cy+cardMarkDot*k, cardBangDot*k), Fill: cardInk})
	}
	query := func() {
		var q [14]float64
		for i, p := range cardQuery {
			q[2*i], q[2*i+1] = cx+p[0]*k, cy+p[1]*k
		}
		round(d("M", q[0], q[1], "C", q[2], q[3], q[4], q[5], q[6], q[7], "C", q[8], q[9], q[10], q[11], q[12], q[13]), cardInk, cardMarkQuery*k)
		add(svgPath{D: disc(cx, cy+cardMarkDot*k, cardQueryDot*k), Fill: cardInk})
	}
	switch face {
	case "ok":
		base(cardPaper)
		frame(cardInk, cardFrameLine, cardFrameInk, true, true)
		star(f.inset, f.inset, cardStar)
		star(w-f.inset, h-f.inset, cardStar)
		logo(cardInk)
		finish()
	case "go", "nogo":
		color := token(inkGood)
		base(cardPaper)
		if face == "nogo" {
			color, c.Reversed = token(inkNogo), true
			frame(cardRose, cardNogoLine, 1, true, false)
		} else {
			frame(cardInk, cardFrameLine, cardFrameInk, true, false)
		}
		star(f.inset, f.inset, cardStar)
		y, r := h-f.band, f.round
		add(svgPath{D: d("M", 0.0, y, "H", w, "V", h-r, "A", r, w-r, h, "H", r, "A", r, 0.0, h-r, "Z"), Fill: color})
		if !small {
			add(svgPath{D: d("M", 0.0, y, "H", w, "V", y+cardBandLine, "H", 0.0, "Z"), Fill: cardInk, Opacity: cardBandInk})
		}
		logo(cardInk)
		finish()
	case "back":
		base(cardBrand)
		frame(cardWhite, cardFrameLine, cardBackInk, false, false)
		stroke(starPath(cx, cy, f.backStar), cardWhite, f.backStar*starBar, 1)
		finish()
	case "mark":
		// The app icon's card is upright here, its star larger than a back's.
		base(cardWhite)
		r := h * .2
		add(svgPath{D: starPath(cx, cy, r), Stroke: token(inkMark), Width: r * starBar})
		finish()
	case "fail":
		base(token(inkNogo))
		frame(cardInk, cardFrameLine, cardMarkInk, false, false)
		a := cardCrossHalf * k
		round(d("M", cx-a, cy-a, "L", cx+a, cy+a, "M", cx+a, cy-a, "L", cx-a, cy+a), cardInk, cardMarkCross*k)
		finish()
	case "working", "silent", "resting":
		fill, edge, class := token(inkWork), token(inkWorkEdge), "working"
		switch face {
		case "silent":
			edge, class = token(inkSilent), ""
		case "resting":
			fill, edge, class = token(inkRest), token(inkRestEdge), ""
		}
		if small {
			// A small card in work is a solid green one; at rest, an outline.
			if face == "working" {
				base(token(inkGood))
				finish()
				break
			}
			l := cardSmallLine
			add(svgPath{Class: class, D: roundRect(l/2, l/2, w-l, h-l, f.round-l/2), Stroke: edge, Width: l})
			break
		}
		base(fill)
		if f.stars {
			stroke(framePath(w, h, f.round, edgedInset, edgedStar, true, true), edge, cardFrameLine, edgedInk)
			for _, c := range cornersAt(w, h, edgedInset, edgedStar) {
				stroke(starPath(c.x, c.y, c.r), edge, c.r*starBar, 1)
			}
		}
		l := cardWorkLine
		add(svgPath{Class: class, D: roundRect(l/2, l/2, w-l, h-l, f.round-l/2), Stroke: edge, Width: l})
		logo(token(inkOn))
	case "queued":
		dashed(cardDashLine, cardDash, cardDashGap)
		if logo(token(inkWait)); f.logos {
			c.Logo, c.Mono = c.Logo*cardWaitLogo, true
		}
	case "canceled":
		dashed(cardAshLine, cardAshDash, cardAshGap)
	case "approval", "ask", "question", "query":
		color := token(inkNeed)
		if face == "ask" || face == "query" {
			color = token(inkCaller)
		}
		base(color)
		frame(cardInk, cardFrameLine, cardMarkInk, true, true)
		star(f.inset, f.inset, cardInk)
		star(w-f.inset, h-f.inset, cardInk)
		if face == "approval" || face == "ask" {
			bang()
		} else {
			query()
		}
		finish()
	case "message":
		// Words of another agent: an envelope.
		base(token(inkCaller))
		frame(cardInk, cardFrameLine, cardMarkInk, false, false)
		add(svgPath{D: roundRect(cx-cardMailW/2*k, cy-cardMailH/2*k, cardMailW*k, cardMailH*k, k), Fill: cardInk})
		a, top := (cardMailW/2-cardMailInset)*k, cy-(cardMailH/2-cardMailInset)*k
		round(d("M", cx-a, top, "L", cx, cy+cardMailFold*k, "L", cx+a, top), token(inkCaller), cardMailLine*k)
		finish()
	case "uncertain":
		// The card is cut: its foot is not seen, so what is there is a
		// dashed outline.
		y, r, a := h*cardUnsureCut, f.round, cardDashInset
		add(svgPath{D: d("M", 0.0, y, "V", r, "A", r, r, 0.0, "H", w-r, "A", r, w, r, "V", y, "Z"), Fill: token(inkNeed)})
		if f.stars {
			q, e := math.Max(.6, r-f.inset*.6), indexStar+indexGap
			stroke(d("M", f.inset+e, f.inset, "H", w-f.inset-q, "A", q, w-f.inset, f.inset+q, "V", y, "M", f.inset, y, "V", f.inset+e), cardInk, cardFrameLine, cardMarkInk)
			star(f.inset, f.inset, cardInk)
		}
		add(svgPath{D: d("M", a, y+cardUnsureGap, "V", h-r-a, "a", r, r+a, h-a, "H", w-r-a, "a", r, w-a, h-r-a, "V", y+cardUnsureGap), Stroke: token(inkNeed), Width: cardAshLine, Dash: coord(cardAshDash) + " " + coord(cardAshGap)})
		for _, x := range []float64{-cardUnsureStep, 0, cardUnsureStep} {
			add(svgPath{D: disc(cx+x*k, h*cardUnsureDots, cardUnsureDot*k), Fill: cardInk})
		}
	default:
		panic("no card face " + face)
	}
	return c
}

// pageCards is the page's generated script: every size's faces, a
// finalizer's own under "face*".
func pageCards() []byte {
	var b bytes.Buffer
	line := func(v any) []byte {
		var o bytes.Buffer
		e := json.NewEncoder(&o)
		e.SetEscapeHTML(false)
		if err := e.Encode(v); err != nil {
			panic(err)
		}
		return bytes.TrimSpace(o.Bytes())
	}
	b.WriteString("const cardArt={\n")
	for _, s := range pageSizes {
		faces := pageFaces
		if s[0] < 12 {
			faces = linkFaces
		}
		fmt.Fprintf(&b, "%q:{\n", coord(s[0]))
		for _, face := range faces {
			fmt.Fprintf(&b, "%q:%s,\n", face, line(cardSVG(face, s[0], s[1], false)))
			if _, ok := rimmedFace[face]; ok && s[0] >= 12 {
				fmt.Fprintf(&b, "%q:%s,\n", face+"*", line(cardSVG(face, s[0], s[1], true)))
			}
		}
		b.WriteString("},\n")
	}
	b.WriteString("};\n")
	return b.Bytes()
}

// pageCardStyle is the page's generated style: the cards' tokens in a dark
// theme (also of a picker's preview, data-theme) and on a light page.
func pageCardStyle() []byte {
	var dark, light strings.Builder
	for _, name := range slices.Sorted(maps.Keys(tones)) {
		if t := tones[name]; t.css != "" {
			fmt.Fprintf(&dark, "--%s:%s;", name, t.css)
			fmt.Fprintf(&light, "--%s:%s;", name, t.light)
		}
	}
	return fmt.Appendf(nil, ":root,[data-theme]{%s}\n@media(prefers-color-scheme:light){:root:root{%s}}\n", strings.TrimSuffix(dark.String(), ";"), strings.TrimSuffix(light.String(), ";"))
}

// The page's card block is the table's, byte for byte.
func TestPopoverCardsAreTheTables(t *testing.T) {
	page, err := os.ReadFile(cardPage)
	if err != nil {
		t.Fatal(err)
	}
	next := page
	for _, part := range []struct {
		name, open, shut string
		want             []byte
	}{
		{"style", "/* cards: generated from appkit/card_table.go */\n", "/* cards end */", pageCardStyle()},
		{"script", "// cards: generated from appkit/card_table.go\n", "// cards end", pageCards()},
	} {
		i := bytes.Index(next, []byte(part.open))
		j := bytes.Index(next, []byte(part.shut))
		if i < 0 || j < i {
			t.Fatalf("the page has no marks for the cards' %s", part.name)
		}
		i += len(part.open)
		if !bytes.Equal(next[i:j], part.want) && os.Getenv("CUEJACK_UPDATE_CARDS") == "" {
			t.Errorf("the page's card %s is not the table's; generate it: CUEJACK_UPDATE_CARDS=1 make test PKGS=./internal/menubar/appkit RUN=TestPopoverCardsAreTheTables", part.name)
		}
		next = bytes.Join([][]byte{next[:i], part.want, next[j:]}, nil)
	}
	if os.Getenv("CUEJACK_UPDATE_CARDS") != "" && !bytes.Equal(next, page) {
		if err := os.WriteFile(cardPage, next, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A big card with an edge has paper's frame and corner stars in its edge's
// colour, still, clear of the edge and of the logo; no other card and no
// smaller one has them.
func TestEdgedCardsHaveTheFrame(t *testing.T) {
	edges := map[string]string{"working": token(inkWorkEdge), "silent": token(inkSilent), "resting": token(inkRestEdge)}
	for _, s := range [][2]float64{{18, 24}, {21, 28}, {15, 20}, {13.5, 18}} {
		w, h := s[0], s[1]
		for face, edge := range edges {
			c := cardSVG(face, w, h, false)
			if w < 16 {
				if len(c.Paths) != 2 {
					t.Errorf("%s at %g has %d paths, want its ground and its edge", face, w, len(c.Paths))
				}
				continue
			}
			want := []svgPath{
				{D: framePath(w, h, 2.5, edgedInset, edgedStar, true, true), Width: cardFrameLine, Opacity: edgedInk},
				{D: starPath(edgedInset, edgedInset, edgedStar), Width: edgedStar * starBar},
				{D: starPath(w-edgedInset, h-edgedInset, edgedStar), Width: edgedStar * starBar},
			}
			if len(c.Paths) != 5 {
				t.Fatalf("%s at %g has %d paths, want 5", face, w, len(c.Paths))
			}
			for i, p := range want {
				p.Fill, p.Stroke = "none", edge
				if got := c.Paths[1+i]; !reflect.DeepEqual(got, p) {
					t.Errorf("%s at %g, path %d: %+v, want %+v", face, w, 1+i, got, p)
				}
			}
			if last := c.Paths[4]; last.Stroke != edge || (last.Class == "working") != (face == "working") {
				t.Errorf("%s at %g: its edge is %+v", face, w, last)
			}
			if edgedInset-edgedStar <= cardWorkLine || edgedInset+cardFrameLine/2 >= (w-c.Logo)/2 {
				t.Errorf("%s at %g: the frame or its stars touch the edge or the logo", face, w)
			}
		}
	}
}
