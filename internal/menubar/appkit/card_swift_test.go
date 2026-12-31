package appkit

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// The phone's cards: Swift paths generated from the card's table, as the
// popover's SVG is (card_svg_test.go), for the app and its Live Activity. A
// change fails
// TestPhoneCardsAreTheTables until the files are generated again
// (CUEJACK_UPDATE_CARDS=1).
const phoneCards = "../../../apps/ios/App/Activity/CardArt.swift"

// The phone's sizes, each on whole pixels at 3x: a row (and the Lock Screen);
// the popover's card, drawn larger on a task's page and beside a need; a
// swarm's hand (and the Dynamic Island); a branch's newest tasks.
var phoneSizes = []struct {
	name, about string
	w, h        float64
	faces       []string
}{
	{"row", "a task's row and the Lock Screen", 21, 28, append([]string{"mark", "message"}, pageFaces...)},
	{"full", "a page's head, a need and a dealt card", 18, 24, append([]string{"mark", "message"}, pageFaces...)},
	{"hand", "a swarm's hand and the Dynamic Island", 15, 20, append([]string{"mark", "message"}, pageFaces...)},
	{"link", "a branch's tasks", 9, 12, linkFaces},
}

// swiftHex is a colour as a Swift number, swiftColor a path's: a tone that
// follows the theme is its role.
func swiftHex(hex string) string { return "0x" + strings.ToUpper(strings.TrimPrefix(hex, "#")) }

func swiftColor(color string) string {
	t, ok := toneOf(color)
	switch {
	case !ok:
		return swiftHex(color)
	case t.role != "":
		return "." + t.role
	}
	return swiftHex(t.hex)
}

// swift is the shape as calls on a Path (CardView.swift has their helpers).
func (s shape) swift() string {
	var calls []string
	var x, y float64
	call := func(name string, v ...float64) {
		args := make([]string, len(v))
		for i, n := range v {
			args[i] = coord(n)
		}
		calls = append(calls, "p."+name+"("+strings.Join(args, ", ")+")")
	}
	for _, g := range s {
		v := g.v
		switch g.op {
		case 'M':
			x, y = v[0], v[1]
			call("m", x, y)
		case 'L', 'H', 'V':
			switch g.op {
			case 'L':
				x, y = v[0], v[1]
			case 'H':
				x = v[0]
			case 'V':
				y = v[0]
			}
			call("l", x, y)
		case 'A', 'a':
			// The corner that the quarter circle rounds: ahead of the pen
			// along x when the turn goes that way, else along y.
			cx, cy := x, v[2]
			if ((v[1]-x)*(v[2]-y) > 0) == (g.op == 'A') {
				cx, cy = v[1], y
			}
			x, y = v[1], v[2]
			call("a", cx, cy, x, y, v[0])
		case 'C':
			x, y = v[4], v[5]
			call("c", v...)
		case 'O':
			call("o", v...)
		case 'Z':
			calls = append(calls, "p.closeSubpath()")
		default:
			panic("no step " + string(g.op))
		}
	}
	return strings.Join(calls, "; ")
}

// swift is the card as a CardArt.
func (c svgCard) swift() string {
	var b strings.Builder
	fmt.Fprintf(&b, "CardArt(w: %s, h: %s", coord(c.W), coord(c.H))
	if c.Logo > 0 {
		fmt.Fprintf(&b, ", logo: %s, ink: %s", coord(c.Logo), swiftColor(c.Ink))
		if t, ok := toneOf(c.Ink); ok {
			fmt.Fprintf(&b, ", lightInk: %s", swiftHex(t.light))
		}
		if c.Mono {
			b.WriteString(", mono: true")
		}
	}
	if c.Reversed {
		b.WriteString(", reversed: true")
	}
	b.WriteString(", paths: [\n")
	for _, p := range c.Paths {
		var args []string
		arg := func(format string, v any) { args = append(args, fmt.Sprintf(format, v)) }
		if p.Fill != "none" {
			arg("fill: %s", swiftColor(p.Fill))
		}
		if p.Stroke != "" && p.Stroke != token(inkEdge) {
			arg("stroke: %s", swiftColor(p.Stroke))
		}
		for _, color := range []string{p.Fill, p.Stroke} {
			if t, ok := toneOf(color); ok {
				arg("light: %s", swiftHex(t.light))
			}
		}
		if p.Width != 0 {
			arg("width: %s", coord(p.Width))
		}
		if p.Opacity != 0 {
			arg("opacity: %s", coord(p.Opacity))
		}
		if p.Dash != "" {
			arg("dash: [%s]", strings.ReplaceAll(p.Dash, " ", ", "))
		}
		if p.Cap != "" {
			args = append(args, "round: true")
		}
		if p.Class == "working" {
			args = append(args, "breathes: true")
		}
		fmt.Fprintf(&b, "        CardPath(%s) { p in %s },\n", strings.Join(args, ", "), p.D.swift())
	}
	b.WriteString("    ])")
	return b.String()
}

// phoneCardFile is the generated file.
func phoneCardFile() []byte {
	var b bytes.Buffer
	b.WriteString("// Generated from internal/menubar/appkit/card_table.go; do not edit.\n// CUEJACK_UPDATE_CARDS=1 make test PKGS=./internal/menubar/appkit RUN=TestPhoneCardsAreTheTables\n\nimport SwiftUI\n\n")
	b.WriteString("extension CardArt {\n    enum Size: CaseIterable, Sendable {\n")
	for _, s := range phoneSizes {
		fmt.Fprintf(&b, "        /// %s x %s: %s.\n        case %s\n", coord(s.w), coord(s.h), s.about, s.name)
	}
	b.WriteString("    }\n\n    /// Each size's faces; a finalizer's own under \"FACE*\".\n    static func faces(_ size: Size) -> [String: CardArt] {\n        switch size {\n")
	for _, s := range phoneSizes {
		fmt.Fprintf(&b, "        case .%s: %s\n", s.name, s.name)
	}
	b.WriteString("        }\n    }\n")
	for _, s := range phoneSizes {
		var names, cards bytes.Buffer
		put := func(face string, finalizer bool) {
			id, key := s.name+"_"+face, face
			if finalizer {
				id, key = id+"_rim", key+"*"
			}
			fmt.Fprintf(&names, "        %q: %s,\n", key, id)
			fmt.Fprintf(&cards, "    private static let %s = %s\n", id, cardSVG(face, s.w, s.h, finalizer).swift())
		}
		for _, face := range s.faces {
			put(face, false)
			if _, ok := rimmedFace[face]; ok && s.w >= 12 {
				put(face, true)
			}
		}
		fmt.Fprintf(&b, "\n    private static let %s: [String: CardArt] = [\n%s    ]\n%s", s.name, names.Bytes(), cards.Bytes())
	}
	b.WriteString("}\n")
	return b.Bytes()
}

// The phone's card file is the table's, byte for byte.
func TestPhoneCardsAreTheTables(t *testing.T) {
	testenv.PhoneApp(t, phoneCards)
	want := phoneCardFile()
	got, err := os.ReadFile(phoneCards)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if bytes.Equal(got, want) {
		return
	}
	if os.Getenv("CUEJACK_UPDATE_CARDS") == "" {
		t.Fatalf("%s is not the table's; generate it: CUEJACK_UPDATE_CARDS=1 make test PKGS=./internal/menubar/appkit RUN=TestPhoneCardsAreTheTables", phoneCards)
	}
	if err := os.WriteFile(phoneCards, want, 0o644); err != nil {
		t.Fatal(err)
	}
}
