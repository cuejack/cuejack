package cli

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/qr"
)

// The symbol is compared with qr.Encode's, whose decoding internal/qr's
// golden and structure tests check.
func TestTerminalQR(t *testing.T) {
	t.Parallel()
	text := "cjp2.eyJjIjoiQUJDREUtRkdISUotS0xNTk8tUFFSU1QtVVZXWFktWiIsIm0iOiJtY2hfMDEyMzQ1Njc4OWFiY2RlZiIsIm4iOiJtaW5pIn0"
	out, cols, ok := terminalQR(text)
	if !ok || cols != len(mustEncode(t, text))+2*qrQuiet {
		t.Fatal("no QR")
	}
	symbol, err := qr.Encode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	cell := regexp.MustCompile("\x1b\\[(30|97);(40|107)m▀")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	n := len(symbol) + 2*qrQuiet
	if len(lines) != (n+1)/2 {
		t.Fatalf("%d lines for %d modules", len(lines), n)
	}
	var grid [][]bool
	for _, line := range lines {
		if !strings.HasSuffix(line, "\x1b[0m") {
			t.Fatalf("line does not reset its colors: %q", line)
		}
		cells := cell.FindAllStringSubmatch(line, -1)
		if len(cells) != n || len(cell.ReplaceAllString(strings.TrimSuffix(line, "\x1b[0m"), "")) != 0 {
			t.Fatalf("%d cells in %q", len(cells), line)
		}
		top, bottom := make([]bool, n), make([]bool, n)
		for i, c := range cells {
			top[i], bottom[i] = c[1] == "30", c[2] == "40"
		}
		grid = append(grid, top, bottom)
	}
	for r := 0; r < len(grid); r++ {
		for c := 0; c < n; c++ {
			sr, sc := r-qrQuiet, c-qrQuiet
			want := sr >= 0 && sc >= 0 && sr < len(symbol) && sc < len(symbol) && symbol[sr][sc]
			if grid[r][c] != want {
				t.Fatalf("module %d,%d = %v, want %v", r, c, grid[r][c], want)
			}
		}
	}
	if _, _, ok := terminalQR(strings.Repeat("x", 4000)); ok {
		t.Fatal("a text too long for a QR code drew one")
	}
}

func mustEncode(t *testing.T, text string) [][]bool {
	t.Helper()
	symbol, err := qr.Encode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return symbol
}

// A relay pairing text is about 400 bytes, 85 columns.
func TestQROnlyWhenItFits(t *testing.T) {
	t.Parallel()
	text := "cjp2." + strings.Repeat("A", 403)
	_, cols, ok := terminalQR(text)
	if !ok || cols <= 80 {
		t.Fatalf("a relay text is %d columns", cols)
	}
	var b strings.Builder
	printQR(&b, text, true, 80)
	if want := fmt.Sprintf("Widen the terminal to %d columns to show the QR code, or paste the pairing text.\n", cols); b.String() != want {
		t.Fatalf("narrow terminal: %q", b.String())
	}
	b.Reset()
	printQR(&b, text, true, cols)
	if strings.Count(b.String(), "\n") != (cols+1)/2 || !strings.Contains(b.String(), "\u2580") {
		t.Fatalf("wide enough: %q", b.String())
	}
	b.Reset()
	printQR(&b, text, false, 200)
	if b.Len() != 0 {
		t.Fatalf("not a terminal: %q", b.String())
	}
	b.Reset()
	printQR(&b, strings.Repeat("x", 4000), true, 200)
	if !strings.Contains(b.String(), "too long") {
		t.Fatalf("too long: %q", b.String())
	}
	// A character device that is no terminal is not one.
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if tty, _ := terminalOutput(null); tty {
		t.Fatal("/dev/null is a terminal")
	}
}
