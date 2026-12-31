package local

import (
	"io"
	"log"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxErrorLine bounds one line of an HTTP server's error log.
const maxErrorLine = 240

// errorLog is the ErrorLog of each daemon HTTP server. Its lines are
// net/http's: their text is foreign (a peer's address, its bytes, a TLS
// library's message), so each line is cut to maxErrorLine bytes of valid
// UTF-8 without control characters, and says it was cut. Without it, net/http
// writes to the process's standard logger.
func errorLog(w io.Writer, prefix string) *log.Logger {
	if w == nil {
		w = io.Discard
	}
	return log.New(cutLines{w}, prefix, 0)
}

// cutLines writes each log message as one bounded line.
type cutLines struct{ w io.Writer }

func (c cutLines) Write(p []byte) (int, error) {
	line := strings.ToValidUTF8(strings.TrimRight(string(p), "\n"), "?")
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, line)
	if len(line) > maxErrorLine {
		cut := maxErrorLine
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		line = line[:cut] + " (cut)"
	}
	_, err := io.WriteString(c.w, line+"\n")
	return len(p), err
}
