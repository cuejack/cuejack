// Package qr encodes data as a QR Code symbol (ISO/IEC 18004:2015) in byte
// mode at error correction level M. It only draws modules; the caller renders
// them and adds the quiet zone.
package qr

import (
	"errors"
	"fmt"
)

// blockSpec is one row of the level M error correction table: EC codewords
// per block, then the block count and data codewords of group 1 and group 2.
type blockSpec struct {
	ec, n1, d1, n2, d2 int
}

// levelM holds the level M block structure for versions 1 to 40 (index v-1).
var levelM = [40]blockSpec{
	{10, 1, 16, 0, 0}, {16, 1, 28, 0, 0}, {26, 1, 44, 0, 0}, {18, 2, 32, 0, 0},
	{24, 2, 43, 0, 0}, {16, 4, 27, 0, 0}, {18, 4, 31, 0, 0}, {22, 2, 38, 2, 39},
	{22, 3, 36, 2, 37}, {26, 4, 43, 1, 44}, {30, 1, 50, 4, 51}, {22, 6, 36, 2, 37},
	{22, 8, 37, 1, 38}, {24, 4, 40, 5, 41}, {24, 5, 41, 5, 42}, {28, 7, 45, 3, 46},
	{28, 10, 46, 1, 47}, {26, 9, 43, 4, 44}, {26, 3, 44, 11, 45}, {26, 3, 41, 13, 42},
	{26, 17, 42, 0, 0}, {28, 17, 46, 0, 0}, {28, 4, 47, 14, 48}, {28, 6, 45, 14, 46},
	{28, 8, 47, 13, 48}, {28, 19, 46, 4, 47}, {28, 22, 45, 3, 46}, {28, 3, 45, 23, 46},
	{28, 21, 45, 7, 46}, {28, 19, 47, 10, 48}, {28, 2, 46, 29, 47}, {28, 10, 46, 23, 47},
	{28, 14, 46, 21, 47}, {28, 14, 46, 23, 47}, {28, 12, 47, 26, 48}, {28, 6, 47, 34, 48},
	{28, 29, 46, 14, 47}, {28, 13, 46, 32, 47}, {28, 40, 47, 7, 48}, {28, 18, 47, 31, 48},
}

func (b blockSpec) dataCodewords() int { return b.n1*b.d1 + b.n2*b.d2 }

// countBits is the length of the byte mode character count field.
func countBits(version int) int {
	if version <= 9 {
		return 8
	}
	return 16
}

// ErrTooLong reports data that does not fit version 40 at level M.
var ErrTooLong = errors.New("qr: data too long for version 40-M")

// Encode returns the QR symbol for data in byte mode at error correction level M,
// the smallest version (1 to 40) that holds it, as rows of modules (true = dark),
// without the quiet zone. An error when data does not fit version 40-M.
func Encode(data []byte) ([][]bool, error) {
	version := 0
	for v := 1; v <= 40; v++ {
		if 4+countBits(v)+8*len(data) <= 8*levelM[v-1].dataCodewords() {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLong, len(data))
	}
	codewords := addECC(dataCodewords(data, version), levelM[version-1])
	s := newSymbol(version)
	s.placeData(codewords)
	best, bestScore := 0, -1
	for mask := 0; mask < 8; mask++ {
		score := s.withMask(mask).penalty()
		if bestScore < 0 || score < bestScore {
			best, bestScore = mask, score
		}
	}
	return s.withMask(best).dark, nil
}

// dataCodewords builds the mode, count, data, terminator and padding bits.
func dataCodewords(data []byte, version int) []byte {
	capacity := 8 * levelM[version-1].dataCodewords()
	var bits bitBuffer
	bits.append(0b0100, 4)
	bits.append(len(data), countBits(version))
	for _, b := range data {
		bits.append(int(b), 8)
	}
	bits.append(0, min(4, capacity-len(bits)))
	bits.append(0, (8-len(bits)%8)%8)
	for pad := 0xEC; len(bits) < capacity; pad ^= 0xEC ^ 0x11 {
		bits.append(pad, 8)
	}
	out := make([]byte, len(bits)/8)
	for i, bit := range bits {
		if bit {
			out[i/8] |= 0x80 >> (i % 8)
		}
	}
	return out
}

type bitBuffer []bool

func (b *bitBuffer) append(value, n int) {
	for i := n - 1; i >= 0; i-- {
		*b = append(*b, value>>i&1 == 1)
	}
}

// addECC splits data into blocks, adds Reed-Solomon EC codewords to each and
// interleaves the result.
func addECC(data []byte, spec blockSpec) []byte {
	gen := generator(spec.ec)
	var blocks, ecs [][]byte
	for i := 0; i < spec.n1+spec.n2; i++ {
		n := spec.d1
		if i >= spec.n1 {
			n = spec.d2
		}
		blocks = append(blocks, data[:n])
		ecs = append(ecs, remainder(data[:n], gen))
		data = data[n:]
	}
	var out []byte
	for i := 0; i < max(spec.d1, spec.d2); i++ {
		for _, b := range blocks {
			if i < len(b) {
				out = append(out, b[i])
			}
		}
	}
	for i := 0; i < spec.ec; i++ {
		for _, e := range ecs {
			out = append(out, e[i])
		}
	}
	return out
}

// gfMul multiplies in GF(256) with the field polynomial 0x11D.
func gfMul(a, b byte) byte {
	var p byte
	for ; b != 0; b >>= 1 {
		if b&1 == 1 {
			p ^= a
		}
		carry := a & 0x80
		a <<= 1
		if carry != 0 {
			a ^= 0x1D
		}
	}
	return p
}

// generator returns the coefficients of (x - a^0)...(x - a^(n-1)), highest
// degree first, without the leading 1.
func generator(n int) []byte {
	g := make([]byte, n)
	g[n-1] = 1
	root := byte(1)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			g[j] = gfMul(g[j], root)
			if j+1 < n {
				g[j] ^= g[j+1]
			}
		}
		root = gfMul(root, 2)
	}
	return g
}

// remainder returns data(x) * x^n mod gen(x), the EC codewords of a block.
func remainder(data, gen []byte) []byte {
	r := make([]byte, len(gen))
	for _, b := range data {
		factor := b ^ r[0]
		copy(r, r[1:])
		r[len(r)-1] = 0
		for i, g := range gen {
			r[i] ^= gfMul(g, factor)
		}
	}
	return r
}

// symbol is a module matrix indexed [row][column]; function marks the modules
// of function patterns, which data and masks do not change.
type symbol struct {
	version  int
	dark     [][]bool
	function [][]bool
}

func newSymbol(version int) *symbol {
	size := 17 + 4*version
	s := &symbol{version: version, dark: grid(size), function: grid(size)}
	for i := 0; i < size; i++ {
		s.set(6, i, i%2 == 0)
		s.set(i, 6, i%2 == 0)
	}
	for _, c := range [][2]int{{3, 3}, {3, size - 4}, {size - 4, 3}} {
		s.square(c[0], c[1], 4, func(d int) bool { return d != 2 && d != 4 })
	}
	pos := alignmentPositions(version)
	for i, r := range pos {
		for j, c := range pos {
			last := len(pos) - 1
			if i == 0 && j == 0 || i == 0 && j == last || i == last && j == 0 {
				continue
			}
			s.square(r, c, 2, func(d int) bool { return d != 1 })
		}
	}
	s.drawFormat(0) // reserves the format areas; withMask redraws them
	if version >= 7 {
		bits := version << 12
		for i := 17; i >= 12; i-- {
			if bits>>i&1 == 1 {
				bits ^= 0x1F25 << (i - 12)
			}
		}
		bits |= version << 12
		for i := 0; i < 18; i++ {
			a, b := size-11+i%3, i/3
			s.set(a, b, bits>>i&1 == 1)
			s.set(b, a, bits>>i&1 == 1)
		}
	}
	return s
}

func grid(size int) [][]bool {
	g := make([][]bool, size)
	for i := range g {
		g[i] = make([]bool, size)
	}
	return g
}

// set writes a function module; positions outside the symbol are ignored.
func (s *symbol) set(row, col int, dark bool) {
	if row < 0 || col < 0 || row >= len(s.dark) || col >= len(s.dark) {
		return
	}
	s.dark[row][col] = dark
	s.function[row][col] = true
}

// square draws the modules within radius of a center; dark(d) decides by
// the Chebyshev distance d from the center.
func (s *symbol) square(row, col, radius int, dark func(int) bool) {
	for dr := -radius; dr <= radius; dr++ {
		for dc := -radius; dc <= radius; dc++ {
			s.set(row+dr, col+dc, dark(max(abs(dr), abs(dc))))
		}
	}
}

// alignmentPositions returns the row and column centers of the alignment
// patterns (empty for version 1).
func alignmentPositions(version int) []int {
	if version == 1 {
		return nil
	}
	n := version/7 + 2
	step := (version*8 + n*3 + 5) / (n*4 - 4) * 2
	pos := make([]int, n)
	pos[0] = 6
	for i, p := n-1, 17+4*version-7; i >= 1; i, p = i-1, p-step {
		pos[i] = p
	}
	return pos
}

// formatBits returns the 15 format bits for level M and a mask.
func formatBits(mask int) int {
	data := 0b00<<3 | mask
	bits := data << 10
	for i := 14; i >= 10; i-- {
		if bits>>i&1 == 1 {
			bits ^= 0x537 << (i - 10)
		}
	}
	return (data<<10 | bits) ^ 0x5412
}

// drawFormat writes both copies of the format information and the dark module.
func (s *symbol) drawFormat(mask int) {
	size := len(s.dark)
	bits := formatBits(mask)
	bit := func(i int) bool { return bits>>i&1 == 1 }
	for i := 0; i <= 5; i++ {
		s.set(i, 8, bit(i))
	}
	s.set(7, 8, bit(6))
	s.set(8, 8, bit(7))
	s.set(8, 7, bit(8))
	for i := 9; i < 15; i++ {
		s.set(8, 14-i, bit(i))
	}
	for i := 0; i < 8; i++ {
		s.set(8, size-1-i, bit(i))
	}
	for i := 8; i < 15; i++ {
		s.set(size-15+i, 8, bit(i))
	}
	s.set(size-8, 8, true)
}

// placeData writes codewords in the zigzag order, most significant bit first.
// Remainder bits stay light.
func (s *symbol) placeData(codewords []byte) {
	size := len(s.dark)
	i := 0
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		upward := (right+1)&2 == 0
		for vert := 0; vert < size; vert++ {
			row := vert
			if upward {
				row = size - 1 - vert
			}
			for col := right; col > right-2; col-- {
				if s.function[row][col] || i >= len(codewords)*8 {
					continue
				}
				s.dark[row][col] = codewords[i/8]>>(7-i%8)&1 == 1
				i++
			}
		}
	}
}

// masks are the eight data mask conditions; true inverts the module.
var masks = [8]func(r, c int) bool{
	func(r, c int) bool { return (r+c)%2 == 0 },
	func(r, c int) bool { return r%2 == 0 },
	func(r, c int) bool { return c%3 == 0 },
	func(r, c int) bool { return (r+c)%3 == 0 },
	func(r, c int) bool { return (r/2+c/3)%2 == 0 },
	func(r, c int) bool { return r*c%2+r*c%3 == 0 },
	func(r, c int) bool { return (r*c%2+r*c%3)%2 == 0 },
	func(r, c int) bool { return ((r+c)%2+r*c%3)%2 == 0 },
}

// withMask returns a copy with the mask applied and its format information.
func (s *symbol) withMask(mask int) *symbol {
	m := &symbol{version: s.version, dark: grid(len(s.dark)), function: s.function}
	for r, row := range s.dark {
		for c, d := range row {
			m.dark[r][c] = d != (!s.function[r][c] && masks[mask](r, c))
		}
	}
	m.drawFormat(mask)
	return m
}

// penalty scores the symbol with the four mask evaluation rules.
func (s *symbol) penalty() int {
	size := len(s.dark)
	at := func(r, c int, transpose bool) bool {
		if transpose {
			return s.dark[c][r]
		}
		return s.dark[r][c]
	}
	finder := [11]bool{true, false, true, true, true, false, true, false, false, false, false}
	score, darkCount := 0, 0
	for _, t := range []bool{false, true} {
		for r := 0; r < size; r++ {
			run := 0
			for c := 0; c < size; c++ {
				if c > 0 && at(r, c, t) == at(r, c-1, t) {
					run++
				} else {
					run = 1
				}
				if run == 5 {
					score += 3
				} else if run > 5 {
					score++
				}
			}
			for c := 0; c+11 <= size; c++ {
				fwd, back := true, true
				for k := 0; k < 11; k++ {
					fwd = fwd && at(r, c+k, t) == finder[k]
					back = back && at(r, c+k, t) == finder[10-k]
				}
				if fwd {
					score += 40
				}
				if back {
					score += 40
				}
			}
		}
	}
	for r := 0; r < size; r++ {
		for c := 0; c < size; c++ {
			d := s.dark[r][c]
			if d {
				darkCount++
			}
			if r+1 < size && c+1 < size && d == s.dark[r][c+1] && d == s.dark[r+1][c] && d == s.dark[r+1][c+1] {
				score += 3
			}
		}
	}
	total := size * size
	return score + 10*(abs(20*darkCount-10*total)/total)
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
