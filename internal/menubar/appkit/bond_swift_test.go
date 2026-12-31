package appkit

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// The phone's briar: samples of the island's own strand (bond_table.go, computed
// by strandOf), which the Live Activity draws round its card.
const phoneBriar = "../../../apps/ios/App/Activity/BriarArt.swift"

// phoneWinding is the winding of the phone, for every size of its card: the lower
// left one leaves the mark of the face free.
const phoneWinding = 2

// phoneBriarFile is the generated file.
func phoneBriarFile() []byte {
	const samples = 120
	var b bytes.Buffer
	card := extent{W: 36, H: 48}
	s := strandOf(briarForms[0][phoneWinding].strands[0], card)
	last := len(s.p) - 1
	b.WriteString("// Generated from internal/menubar/appkit/bond_table.go; do not edit.\n// CUEJACK_UPDATE_CARDS=1 make test PKGS=./internal/menubar/appkit RUN=TestPhoneBriarIsTheTables\n\n")
	fmt.Fprintf(&b, "extension Briar {\n    /// The height of the card that the numbers are for.\n    static let height = %.1f\n", card.H)
	fmt.Fprintf(&b, "    /// The iron's contour, its body and its lit line.\n    static let contour: UInt32 = %s, iron: UInt32 = %s, light: UInt32 = %s\n", swiftHex(bondIron.edge), swiftHex(bondIron.lit), swiftHex(bondIron.high))
	b.WriteString("    /// Even samples of the strand from its root: x, y, half its width, and its level (below 0: behind the card).\n    static let way: [Double] = [")
	for i := range samples + 1 {
		if i%6 == 0 {
			b.WriteString("\n       ")
		}
		p := s.p[int(math.Round(float64(i*last)/samples))]
		fmt.Fprintf(&b, " %.1f, %.1f, %.2f, %d,", p.x, p.y, p.w/2, p.z)
	}
	b.WriteString("\n    ]\n    /// The thorns: the sample, the length to the strand's left (below 0: right).\n    static let thorns: [(at: Int, length: Double)] = [")
	for i, h := range s.thorns {
		if i%8 == 0 {
			b.WriteString("\n       ")
		}
		fmt.Fprintf(&b, " (%d, %.1f),", int(math.Round(float64(h.k*samples)/float64(last))), h.side*h.len)
	}
	b.WriteString("\n    ]\n}\n")
	return b.Bytes()
}

// The phone's briar is the island's, byte for byte.
func TestPhoneBriarIsTheTables(t *testing.T) {
	testenv.PhoneApp(t, phoneBriar)
	want := phoneBriarFile()
	got, err := os.ReadFile(phoneBriar)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if bytes.Equal(got, want) {
		return
	}
	if os.Getenv("CUEJACK_UPDATE_CARDS") == "" {
		t.Fatalf("%s is not the table's; generate it: CUEJACK_UPDATE_CARDS=1 make test PKGS=./internal/menubar/appkit RUN=TestPhoneBriarIsTheTables", phoneBriar)
	}
	if err := os.WriteFile(phoneBriar, want, 0o644); err != nil {
		t.Fatal(err)
	}
}
