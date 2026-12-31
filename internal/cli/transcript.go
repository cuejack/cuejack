package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
)

// The full transcript (`watch --full`) renders each line's entry as a
// header and an indented body. Every string from the daemon is executor
// output: headers are made one terminal-safe line (host.OneLine) and bodies
// pass through safeText, so nothing the worker printed can reach the
// terminal as a control sequence. ANSI styling is the printer's own, and
// only on a terminal.

// SGR styles of the transcript.
const (
	sgrReset = "\x1b[0m"
	sgrBold  = "\x1b[1m"
	sgrDim   = "\x1b[2m"
	sgrRed   = "\x1b[31m"
	sgrGreen = "\x1b[32m"
	sgrAmber = "\x1b[33m"
	sgrCyan  = "\x1b[36m"
)

// headerLimit bounds a header line in bytes.
const headerLimit = 400

// terminalOutput reports whether out is a terminal and its width; a width
// of 0 means do not wrap. COLUMNS overrides the width.
func terminalOutput(out io.Writer) (tty bool, width int) {
	if f, ok := out.(*os.File); ok {
		width, tty = terminalWidth(f)
	}
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n > 0 {
		width = n
	}
	return tty, width
}

func (p *printer) style(sgr, s string) string {
	if !p.color || sgr == "" {
		return s
	}
	return sgr + s + sgrReset
}

// entry renders one transcript line. Consecutive parts of a streamed
// message continue the same body.
func (p *printer) entry(l service.WatchLine) {
	e := l.Entry
	key := l.TaskID + "/" + e.Kind
	if e.Cont && p.body.open && p.body.key == key {
		p.body.write(e.Text)
		p.cut(e.TextCut)
		return
	}
	p.endBody()
	if e.Kind == "thought" && e.TextCut == 0 && strings.TrimSpace(e.Text) == "" {
		return // a thought without words is no item of a conversation either
	}
	at := clock(l.At)
	if p.context {
		at += " " + shortID(l.TaskID)
	}
	header := func(sgr, text string) {
		fmt.Fprintln(p.out, p.style(sgrDim, at)+" "+p.style(sgr, host.OneLine(safeText(text), headerLimit)))
	}
	switch e.Kind {
	case "turn":
		header(sgrBold, fmt.Sprintf("turn %d started", e.Turn))
		p.text("  ", sgrDim, e.Text, e.TextCut, key)
	case "message", "thought":
		label, sgr := "assistant", ""
		if e.Kind == "thought" {
			label, sgr = "thinking", sgrDim
		}
		if e.Cont {
			label += " (continued)"
		}
		header(sgrBold, label)
		// The body stays open: the message's next part continues it.
		p.startBody("  ", sgr, key)
		p.body.write(e.Text)
		p.cut(e.TextCut)
	case "plan":
		header(sgrBold, "plan")
		marks := map[string]string{"completed": "[x]", "in_progress": "[~]"}
		for _, item := range e.Plan {
			mark := marks[item.Status]
			if mark == "" {
				mark = "[ ]"
			}
			p.text("  "+mark+" ", "", item.Content, 0, key)
		}
	case "tool", "permission":
		t := e.Tool
		if t == nil {
			t = &host.EntryTool{}
		}
		title := t.Title
		if title == "" {
			title = t.Name
		}
		if t.Kind != "" {
			title = "[" + t.Kind + "] " + title
		}
		if e.Kind == "permission" {
			line := "permission requested: " + title
			if e.ApprovalID != "" {
				line += " (" + e.ApprovalID + ")"
			}
			header(sgrAmber, line)
		} else {
			if t.Status != "" {
				title += " (" + t.Status + ")"
			}
			sgr := sgrCyan
			if t.Status == "failed" {
				sgr = sgrRed
			}
			header(sgr, "tool "+title)
		}
		if t.Command != "" {
			p.text("  > ", "", "command: "+t.Command, t.CommandCut, key)
		}
		if t.Words != "" {
			p.text("  > ", "", "description: "+t.Words, 0, key)
		}
		p.text("  > ", "", t.Input, t.InputCut, key)
		p.text("  | ", sgrDim, t.Output, t.OutputCut, key)
		if len(e.Options) > 0 {
			fmt.Fprintln(p.out, "  options: "+host.OneLine(safeText(strings.Join(e.Options, ", ")), headerLimit))
		}
	case "decision":
		header(sgrAmber, "permission answered: "+e.Answer+decider(e))
	case "turn_end":
		if e.Error != "" {
			header(sgrRed, fmt.Sprintf("turn %d failed: %s", e.Turn, e.Error))
		} else {
			header(sgrBold, fmt.Sprintf("turn %d ended: %s", e.Turn, e.Stop))
		}
	case "idle":
		header(sgrAmber, "idle: the turn ended without a report")
	case "report":
		r := e.Report
		if r == nil {
			r = &host.EntryReport{}
		}
		label, sgr := "report: "+r.Outcome, sgrGreen
		if r.Outcome != "succeeded" {
			sgr = sgrRed
		}
		if r.Late {
			label = "late " + label
		}
		header(sgr, label)
		p.text("  ", "", r.Summary, r.SummaryCut, key)
		if r.Branch != "" {
			p.text("  branch: ", "", r.Branch, 0, key)
		}
		for _, list := range []struct {
			name  string
			items []string
		}{{"commit", r.Commits}, {"check", r.Checks}, {"question", r.Questions}} {
			for _, item := range list.items {
				p.text("  "+list.name+": ", "", item, 0, key)
			}
		}
		if r.More > 0 {
			fmt.Fprintf(p.out, "  … %d more items\n", r.More)
		}
	case "stop":
		header(sgrRed, "stopped: "+e.Text)
	default:
		header(sgrDim, e.Text)
	}
}

// decider says who answered a permission request.
func decider(e *service.TranscriptEntry) string {
	switch {
	case e.By == "cancel":
		return " (the turn was cancelled)"
	case e.By == "policy":
		return " by profile policy"
	case e.DecidedBy == "agent":
		return " by the originator"
	case e.DecidedBy != "":
		return " by the " + e.DecidedBy
	}
	return ""
}

// text writes a body: indent on every line, wrapped to the width.
func (p *printer) text(indent, sgr, s string, cut int, key string) {
	if s != "" {
		p.startBody(indent, sgr, key)
		p.body.write(s)
		p.endBody()
	}
	p.cut(cut)
}

func (p *printer) startBody(indent, sgr, key string) {
	p.endBody()
	p.body = body{out: p.out, indent: indent, width: p.width, open: true, key: key}
	if p.color {
		p.body.sgr = sgr
	}
}

func (p *printer) cut(n int) {
	if n > 0 {
		p.endBody()
		fmt.Fprintln(p.out, "  "+p.style(sgrDim, fmt.Sprintf("… %d more bytes not shown", n)))
	}
}

// endBody finishes an open body or message line, so the next output starts
// a line.
func (p *printer) endBody() {
	if p.body.open {
		p.body.end()
	}
	p.body = body{}
	if p.msg.open {
		p.msg.write(p.out, true)
		io.WriteString(p.out, "\n")
	}
	p.msg = msgLine{}
}

// body writes terminal-safe text with an indent on every line, wrapped at
// word boundaries to width (0: no wrapping). It stays open for streamed
// continuations until end.
type body struct {
	out    io.Writer
	indent string
	sgr    string
	width  int
	open   bool
	key    string
	col    int  // columns on the current line, indent included
	start  bool // nothing written on the current line yet
	begun  bool
	word   []rune
	wordW  int
}

func (b *body) write(s string) {
	if !b.begun {
		b.begun, b.start = true, true
		if b.sgr != "" {
			io.WriteString(b.out, b.sgr)
		}
	}
	for _, r := range safeText(s) {
		switch r {
		case '\n':
			b.flushWord()
			b.newline()
		case '\t':
			b.flushWord()
			b.lineStart()
			n := 8 - (b.col-len(b.indent))%8
			b.space(n)
		case ' ':
			b.flushWord()
			b.lineStart()
			b.space(1)
		default:
			b.word = append(b.word, r)
			b.wordW += runeWidth(r)
		}
	}
}

func (b *body) end() {
	b.open = false
	if !b.begun {
		return
	}
	b.flushWord()
	if !b.start {
		io.WriteString(b.out, "\n")
	}
	if b.sgr != "" {
		io.WriteString(b.out, sgrReset)
	}
}

func (b *body) newline() {
	io.WriteString(b.out, "\n")
	b.col, b.start = 0, true
}

// lineStart writes the indent before the first character of a line.
func (b *body) lineStart() {
	if b.start {
		io.WriteString(b.out, b.indent)
		b.col, b.start = len(b.indent), false
	}
}

func (b *body) space(n int) {
	if b.width > 0 && b.col+n > b.width {
		b.newline() // a space that would wrap ends the line instead
		return
	}
	io.WriteString(b.out, strings.Repeat(" ", n))
	b.col += n
}

func (b *body) flushWord() {
	if len(b.word) == 0 {
		return
	}
	if b.width > 0 && !b.start && b.col+b.wordW > b.width && b.col > len(b.indent) {
		b.newline()
	}
	for _, r := range b.word {
		b.lineStart()
		w := runeWidth(r)
		if b.width > 0 && b.col+w > b.width && b.col > len(b.indent) {
			b.newline() // a word longer than the line breaks anywhere
			b.lineStart()
		}
		io.WriteString(b.out, string(r))
		b.col += w
	}
	b.word, b.wordW = b.word[:0], 0
}

// safeText removes what a terminal would act on from executor output:
// escape sequences (CSI, and OSC, DCS and other strings, including their
// C1 forms) are dropped whole; every other control or format character
// except newline and tab, and invalid UTF-8, is dropped; a carriage return
// becomes a newline.
func safeText(s string) string {
	var b strings.Builder
	rs := []rune(strings.ReplaceAll(s, "\r\n", "\n"))
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		// Fold C1 introducers into their ESC forms.
		switch r {
		case 0x9b:
			r = '['
		case 0x9d:
			r = ']'
		case 0x90:
			r = 'P'
		case 0x98, 0x9e, 0x9f:
			r = '_'
		case 0x1b:
			if i+1 == len(rs) {
				continue // a trailing ESC
			}
			i++
			r = rs[i]
		default:
			switch {
			case r == '\n' || r == '\t':
				b.WriteRune(r)
			case r == '\r':
				b.WriteByte('\n')
			case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar:
			default:
				b.WriteRune(r)
			}
			continue
		}
		i = skipSequence(rs, i, r)
	}
	return b.String()
}

// skipSequence skips an escape sequence whose introducer (the character
// after ESC) is at i and returns the index of its last character. A
// sequence is cut short at any other control character, which is then read
// as text, so a missing terminator hides nothing beyond its line.
func skipSequence(rs []rune, i int, intro rune) int {
	switch intro {
	case '[':
		for j := i + 1; j < len(rs); j++ {
			switch c := rs[j]; {
			case c >= 0x40 && c <= 0x7e:
				return j
			case c < 0x20 || c > 0x7e:
				return j - 1
			}
		}
		return len(rs) - 1
	case ']', 'P', '_', '^', 'X':
		for j := i + 1; j < len(rs); j++ {
			switch c := rs[j]; {
			case c == 0x07 || c == 0x9c:
				return j
			case c == 0x1b:
				if j+1 < len(rs) && rs[j+1] == '\\' {
					return j + 1
				}
				return j - 1
			case c < 0x20 || (c >= 0x80 && c < 0xa0):
				return j - 1
			}
		}
		return len(rs) - 1
	}
	if intro < 0x20 || intro > 0x7e {
		return i - 1 // ESC alone; read the next character as text
	}
	return i
}

// runeWidth approximates a character's terminal columns: combining marks
// take none, East Asian wide characters and emoji take two.
func runeWidth(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me):
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0x303e, r >= 0x3041 && r <= 0x33ff,
		r >= 0x3400 && r <= 0x4dbf, r >= 0x4e00 && r <= 0x9fff, r >= 0xa000 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3, r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe4f,
		r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1f64f,
		r >= 0x1f900 && r <= 0x1f9ff, r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}
