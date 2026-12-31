package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/cuejack/cuejack/internal/qr"
)

// qrQuiet is the QR code's quiet zone in modules on each side.
const qrQuiet = 4

// printQR prints text's QR code after the pairing text when tty (from
// terminalOutput) and width allow it, else one line says what to do.
func printQR(w io.Writer, text string, tty bool, width int) {
	if !tty {
		return
	}
	qr, cols, ok := terminalQR(text)
	switch {
	case !ok:
		fmt.Fprintln(w, "The pairing text is too long for a QR code. Paste it in the app.")
	case width < cols:
		fmt.Fprintf(w, "Widen the terminal to %d columns to show the QR code, or paste the pairing text.\n", cols)
	default:
		fmt.Fprint(w, qr)
	}
}

// terminalQR draws text's QR code for a terminal; cols is its width in
// columns. ok is false when the text does not fit a QR code.
func terminalQR(text string) (out string, cols int, ok bool) {
	symbol, err := qr.Encode([]byte(text))
	if err != nil {
		return "", 0, false
	}
	n := len(symbol) + 2*qrQuiet
	dark := func(r, c int) bool {
		r, c = r-qrQuiet, c-qrQuiet
		return r >= 0 && c >= 0 && r < len(symbol) && c < len(symbol) && symbol[r][c]
	}
	var b strings.Builder
	for r := 0; r < n; r += 2 {
		for c := 0; c < n; c++ {
			// The upper module is the foreground, the lower the background.
			fg, bg := "97", "107"
			if dark(r, c) {
				fg = "30"
			}
			if dark(r+1, c) {
				bg = "40"
			}
			b.WriteString("\x1b[" + fg + ";" + bg + "m▀")
		}
		b.WriteString("\x1b[0m\n")
	}
	return b.String(), n, true
}
