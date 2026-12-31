package qr

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CUEJACK_QR_GOLDEN=write rewrites the golden files in testdata:
// CUEJACK_QR_GOLDEN=write make test PKGS=./internal/qr RUN=TestGolden GATE_FRESH=1
var update = os.Getenv("CUEJACK_QR_GOLDEN") == "write"

// payload returns n deterministic pairing-like bytes: "cjp1." and base64url
// characters.
func payload(n int) []byte {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	out := []byte("cjp1.")
	x := uint32(12345)
	for len(out) < n {
		x = x*1103515245 + 12345
		out = append(out, alphabet[x>>16%64])
	}
	return out[:n]
}

var goldens = []struct {
	name string
	data []byte
}{
	{"hello", []byte("hello world")},
	{"v1-full", payload(14)},
	{"v2-first", payload(15)},
	{"v9-full", payload(180)},
	{"v10-first", payload(181)},
	{"p120", payload(120)},
	{"p500", payload(500)},
	{"p2000", payload(2000)},
}

func render(m [][]bool) string {
	var b strings.Builder
	for _, row := range m {
		for _, d := range row {
			if d {
				b.WriteByte('#')
			} else {
				b.WriteByte('.')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestGolden(t *testing.T) {
	for _, g := range goldens {
		m, err := Encode(g.data)
		if err != nil {
			t.Fatalf("%s: %v", g.name, err)
		}
		got := hex.EncodeToString(g.data) + "\n" + render(m)
		path := filepath.Join("testdata", g.name+".txt")
		if update {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v (write it: CUEJACK_QR_GOLDEN=write make test PKGS=./internal/qr RUN=TestGolden GATE_FRESH=1)", g.name, err)
		}
		if got != string(want) {
			t.Errorf("%s: matrix differs from %s", g.name, path)
		}
	}
}

func TestVersionBoundaries(t *testing.T) {
	for _, c := range []struct{ n, version int }{
		{0, 1}, {14, 1}, {15, 2}, {180, 9}, {181, 10}, {560, 18}, {561, 19}, {600, 19}, {2331, 40},
	} {
		m, err := Encode(payload(c.n))
		if err != nil {
			t.Fatalf("%d bytes: %v", c.n, err)
		}
		if len(m) != 17+4*c.version {
			t.Errorf("%d bytes: size %d, want version %d (size %d)", c.n, len(m), c.version, 17+4*c.version)
		}
		for _, row := range m {
			if len(row) != len(m) {
				t.Fatalf("%d bytes: row length %d, size %d", c.n, len(row), len(m))
			}
		}
	}
	if _, err := Encode(payload(2332)); !errors.Is(err, ErrTooLong) {
		t.Fatalf("2332 bytes: err %v, want ErrTooLong", err)
	}
}

// TestBlockTable checks each table row against the codeword count of the
// symbol: the modules left after the function patterns, in whole bytes.
func TestBlockTable(t *testing.T) {
	for v := 1; v <= 40; v++ {
		s := newSymbol(v)
		free := 0
		for _, row := range s.function {
			for _, f := range row {
				if !f {
					free++
				}
			}
		}
		spec := levelM[v-1]
		total := spec.dataCodewords() + (spec.n1+spec.n2)*spec.ec
		if free/8 != total {
			t.Errorf("version %d: %d codewords in the table, %d in the symbol", v, total, free/8)
		}
		if spec.n2 != 0 && spec.d2 != spec.d1+1 {
			t.Errorf("version %d: group 2 data %d, group 1 %d", v, spec.d2, spec.d1)
		}
	}
	if got := levelM[39].dataCodewords(); got != 2334 {
		t.Errorf("version 40-M data codewords %d, want 2334", got)
	}
}

func TestAlignmentPositions(t *testing.T) {
	for v, want := range map[int][]int{
		2: {6, 18}, 7: {6, 22, 38}, 14: {6, 26, 46, 66}, 32: {6, 34, 60, 86, 112, 138},
		36: {6, 24, 50, 76, 102, 128, 154}, 40: {6, 30, 58, 86, 114, 142, 170},
	} {
		got := alignmentPositions(v)
		if !equal(got, want) {
			t.Errorf("version %d: %v, want %v", v, got, want)
		}
	}
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestReedSolomon checks the EC codewords of the ISO/IEC 18004 Annex I
// example (01234567 in numeric mode, version 1-M).
func TestReedSolomon(t *testing.T) {
	data := []byte{0x10, 0x20, 0x0C, 0x56, 0x61, 0x80, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11}
	want := []byte{0xA5, 0x24, 0xD4, 0xC1, 0xED, 0x36, 0xC7, 0x87, 0x2C, 0x55}
	if got := remainder(data, generator(10)); !bytes.Equal(got, want) {
		t.Fatalf("EC % X, want % X", got, want)
	}
}

func TestStructure(t *testing.T) {
	for _, g := range goldens {
		m, _ := Encode(g.data)
		size := len(m)
		v := (size - 17) / 4
		for _, c := range [][2]int{{0, 0}, {0, size - 7}, {size - 7, 0}} {
			for r := 0; r < 7; r++ {
				for k := 0; k < 7; k++ {
					d := max(abs(r-3), abs(k-3))
					if m[c[0]+r][c[1]+k] != (d != 2) {
						t.Fatalf("%s: finder at %v wrong at %d,%d", g.name, c, r, k)
					}
				}
			}
		}
		for i := 8; i < size-8; i++ {
			if m[6][i] != (i%2 == 0) || m[i][6] != (i%2 == 0) {
				t.Fatalf("%s: timing wrong at %d", g.name, i)
			}
		}
		if !m[size-8][8] {
			t.Fatalf("%s: dark module is light", g.name)
		}
		// Format copy 1: row 8 columns 0-5,7,8 then column 8 rows 7,5..0
		// carry bits 14 down to 0.
		var f1, f2 int
		var cells1 [][2]int
		for c := 0; c <= 5; c++ {
			cells1 = append(cells1, [2]int{8, c})
		}
		cells1 = append(cells1, [2]int{8, 7}, [2]int{8, 8}, [2]int{7, 8})
		for r := 5; r >= 0; r-- {
			cells1 = append(cells1, [2]int{r, 8})
		}
		for _, p := range cells1 {
			f1 = f1<<1 | b2i(m[p[0]][p[1]])
		}
		for r := size - 1; r >= size-7; r-- {
			f2 = f2<<1 | b2i(m[r][8])
		}
		for c := size - 8; c < size; c++ {
			f2 = f2<<1 | b2i(m[8][c])
		}
		if f1 != f2 {
			t.Fatalf("%s: format copies differ: %015b %015b", g.name, f1, f2)
		}
		raw := f1 ^ 0x5412
		if raw>>13 != 0b00 {
			t.Fatalf("%s: level bits %02b, want 00 (M)", g.name, raw>>13)
		}
		mask := raw >> 10 & 7
		if formatBits(mask) != f1 {
			t.Fatalf("%s: format %015b has a bad BCH code", g.name, f1)
		}
		if want := chooseMask(g.data); mask != want {
			t.Fatalf("%s: mask %d, want %d", g.name, mask, want)
		}
		if v >= 7 {
			// Version copy 1: the 6x3 block above the bottom-left finder;
			// bit i is at row size-11+i%3, column i/3.
			var a, b int
			for i := 17; i >= 0; i-- {
				a = a<<1 | b2i(m[size-11+i%3][i/3])
				b = b<<1 | b2i(m[i/3][size-11+i%3])
			}
			if a != b || a>>12 != v {
				t.Fatalf("%s: version info %018b / %018b, want version %d", g.name, a, b, v)
			}
			rem := a
			for i := 17; i >= 12; i-- {
				if rem>>i&1 == 1 {
					rem ^= 0x1F25 << (i - 12)
				}
			}
			if rem != 0 {
				t.Fatalf("%s: version info %018b has a bad BCH code", g.name, a)
			}
		}
	}
}

// chooseMask repeats the mask choice to check the format bits name it.
func chooseMask(data []byte) int {
	m, _ := Encode(data)
	v := (len(m) - 17) / 4
	s := newSymbol(v)
	s.placeData(addECC(dataCodewords(data, v), levelM[v-1]))
	best, score := 0, -1
	for k := 0; k < 8; k++ {
		if p := s.withMask(k).penalty(); score < 0 || p < score {
			best, score = k, p
		}
	}
	return best
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestKnownFormatBits(t *testing.T) {
	// ISO/IEC 18004 Annex C: level M, mask 101 gives 100000011001110.
	if got := formatBits(5); got != 0b100000011001110 {
		t.Fatalf("format bits %015b", got)
	}
}
