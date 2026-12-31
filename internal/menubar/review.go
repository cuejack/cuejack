package menubar

import (
	"fmt"
	"strings"
	"unicode"
)

// ReviewText makes control/format characters visible in a question.
// Newlines and tabs remain useful for the trusted review layout.
func ReviewText(s string) string {
	var out strings.Builder
	for _, r := range s {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			fmt.Fprintf(&out, "\\u%04x", r)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}
