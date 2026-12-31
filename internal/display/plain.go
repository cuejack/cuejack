package display

import (
	"regexp"
	"strings"
)

var (
	mdLink   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	mdAuto   = regexp.MustCompile(`<(https?://[^>\s]+)>`)
	mdMark   = regexp.MustCompile(`^(?:>|#{1,6}(?:\s|$)|[-*+]\s|\d{1,9}[.)]\s|\[[ xX]\]\s)\s*`)
	mdOpen   = regexp.MustCompile(`(?:\*\*|~~)(\S)`)
	mdClose  = regexp.MustCompile(`(\S)(?:\*\*|~~)`)
	mdStar   = regexp.MustCompile(`\*([^*\s](?:[^*]*[^*\s])?)\*`)
	mdUnder  = regexp.MustCompile(`(^|[\s("'])_{1,2}([^_\s](?:[^_]*[^_\s])?)_{1,2}($|[\s).,:;!?"'])`)
	mdEscape = regexp.MustCompile("\\\\([\\\\`*_{}\\[\\]()#+.!|>~-])")
)

// PlainLine is the first line of a Markdown text that says something, without
// its Markdown marks and at most n characters long, the last one an ellipsis
// when it is cut. Lines of a code block, rules and the lines that only draw a
// table say nothing; "" when no line does. It is for a list row: the marks it
// does not know stay, and what a code span holds stays as written.
func PlainLine(text string, n int) string {
	fence := ""
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if f := line; strings.HasPrefix(f, "```") || strings.HasPrefix(f, "~~~") {
			switch {
			case fence == "":
				fence = f[:3]
			case strings.HasPrefix(f, fence):
				fence = ""
			}
			continue
		}
		if fence != "" || strings.Trim(line, "-*_=|:+ ") == "" {
			continue
		}
		// More than its row can show, with room for marks and links.
		if len(line) > 4*n {
			line = strings.ToValidUTF8(line[:4*n], "")
		}
		if line = plain(line); line == "" {
			continue
		}
		if r := []rune(line); len(r) > n {
			return strings.TrimRight(string(r[:n-1]), " ") + "…"
		}
		return line
	}
	return ""
}

func plain(line string) string {
	for {
		rest := mdMark.ReplaceAllString(line, "")
		if rest == line {
			break
		}
		line = rest
	}
	if strings.HasPrefix(line, "|") {
		cells := strings.Split(strings.Trim(line, "| "), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		line = strings.Join(cells, " · ")
	}
	if !strings.ContainsAny(line, "*_~`[<\\") {
		return strings.Join(strings.Fields(line), " ")
	}
	line = mdAuto.ReplaceAllString(mdLink.ReplaceAllString(line, "$1"), "$1")
	// An unclosed backtick opens no span.
	parts := strings.Split(line, "`")
	if len(parts)%2 == 0 {
		last := len(parts) - 1
		parts = append(parts[:last-1], parts[last-1]+"`"+parts[last])
	}
	for i := 0; i < len(parts); i += 2 {
		// An escaped mark is out of the way (a private character) until the end.
		p := mdEscape.ReplaceAllStringFunc(parts[i], func(e string) string { return string(0xE000 + rune(e[1])) })
		p = mdClose.ReplaceAllString(mdOpen.ReplaceAllString(p, "$1"), "$1")
		p = mdStar.ReplaceAllString(p, "$1")
		// Twice: two marked words share the space between them.
		p = mdUnder.ReplaceAllString(mdUnder.ReplaceAllString(p, "$1$2$3"), "$1$2$3")
		// A mark beside a code span has no text of its own side here.
		if i > 0 {
			p = strings.TrimPrefix(p, "**")
		}
		if i < len(parts)-1 {
			p = strings.TrimSuffix(p, "**")
		}
		parts[i] = strings.Map(func(r rune) rune {
			if r > 0xE000 && r < 0xE080 {
				return r - 0xE000
			}
			return r
		}, p)
	}
	return strings.Join(strings.Fields(strings.Join(parts, "")), " ")
}
