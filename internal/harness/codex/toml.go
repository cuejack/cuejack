package codex

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The scanner reads just enough TOML to edit one table safely: where every
// table header and key is defined, with its full dotted path. It does not
// build values and is not a validator: a bad escape, a duplicate key or a
// malformed scalar it can classify passes, which is safe because integrate
// changes only its own block and leaves every other byte as it was. What it
// cannot classify is an error, and integrate then refuses to edit.

type definition struct {
	path                 []string // full key path from the root table
	table                []string // for a key, the header path it is defined under
	header               bool     // a [table] or [[array]] header
	array                bool     // an [[array]] header
	line                 int      // 1-based line of the definition's start
	valueStart, valueEnd int      // value byte offsets for a key
}

type scanner struct {
	s    string
	i    int
	line int
	defs []definition
	// comments holds the offset of each comment that starts a line's
	// content, outside any value: the only places a Cuejack marker can be.
	comments []int
}

func scanTOML(s string) ([]definition, error) {
	defs, _, err := scanFile(s)
	return defs, err
}

// scanFile is scanTOML with the offsets of the comment lines.
func scanFile(s string) ([]definition, []int, error) {
	p := &scanner{s: s, line: 1}
	if err := p.document(); err != nil {
		return nil, nil, fmt.Errorf("line %d: %w", p.line, err)
	}
	return p.defs, p.comments, nil
}

func (p *scanner) eof() bool { return p.i >= len(p.s) }

func (p *scanner) peek(prefix string) bool { return strings.HasPrefix(p.s[p.i:], prefix) }

func (p *scanner) blank() {
	for !p.eof() && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
	}
}

func (p *scanner) newline() bool {
	switch {
	case p.peek("\n"):
		p.i++
	case p.peek("\r\n"):
		p.i += 2
	default:
		return false
	}
	p.line++
	return true
}

func (p *scanner) comment() error {
	if !p.peek("#") {
		return nil
	}
	for !p.eof() && p.s[p.i] != '\n' && !p.peek("\r\n") {
		if c := p.s[p.i]; c < 0x20 && c != '\t' || c == 0x7f {
			return fmt.Errorf("control character in a comment")
		}
		p.i++
	}
	return nil
}

// endOfLine accepts trailing blanks, a comment and the line's end.
func (p *scanner) endOfLine() error {
	p.blank()
	if err := p.comment(); err != nil {
		return err
	}
	if p.eof() || p.newline() {
		return nil
	}
	return fmt.Errorf("unexpected %q after a definition", p.s[p.i])
}

func (p *scanner) document() error {
	var table []string
	for {
		p.blank()
		if p.peek("#") {
			p.comments = append(p.comments, p.i)
		}
		if err := p.comment(); err != nil {
			return err
		}
		if p.eof() {
			return nil
		}
		if p.newline() {
			continue
		}
		line := p.line
		if p.peek("[") {
			array := p.peek("[[")
			p.i += map[bool]int{true: 2, false: 1}[array]
			p.blank()
			path, err := p.key()
			if err != nil {
				return err
			}
			closing := map[bool]string{true: "]]", false: "]"}[array]
			if !p.peek(closing) {
				return fmt.Errorf("unterminated table header")
			}
			p.i += len(closing)
			table = path
			p.defs = append(p.defs, definition{path: path, header: true, array: array, line: line})
			if err := p.endOfLine(); err != nil {
				return err
			}
			continue
		}
		path, err := p.key()
		if err != nil {
			return err
		}
		if !p.peek("=") {
			return fmt.Errorf("expected = after a key")
		}
		p.i++
		p.blank()
		valueStart := p.i
		if err := p.value(); err != nil {
			return err
		}
		p.defs = append(p.defs, definition{path: append(append([]string{}, table...), path...), table: table, line: line, valueStart: valueStart, valueEnd: p.i})
		if err := p.endOfLine(); err != nil {
			return err
		}
	}
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+`)

// key reads a dotted key and the blanks after it.
func (p *scanner) key() ([]string, error) {
	var path []string
	for {
		var part string
		switch {
		case p.peek(`"`):
			start := p.i
			if err := p.basic(); err != nil {
				return nil, err
			}
			s, err := strconv.Unquote(p.s[start:p.i])
			if err != nil {
				return nil, fmt.Errorf("unsupported escape in a quoted key")
			}
			part = s
		case p.peek("'"):
			start := p.i
			if err := p.literal(); err != nil {
				return nil, err
			}
			part = p.s[start+1 : p.i-1]
		default:
			m := bareKey.FindString(p.s[p.i:])
			if m == "" {
				return nil, fmt.Errorf("expected a key")
			}
			p.i += len(m)
			part = m
		}
		path = append(path, part)
		p.blank()
		if !p.peek(".") {
			return path, nil
		}
		p.i++
		p.blank()
	}
}

func (p *scanner) basic() error {
	p.i++ // opening quote
	for !p.eof() {
		switch c := p.s[p.i]; {
		case c == '\\':
			p.i += 2
		case c == '"':
			p.i++
			return nil
		case c == '\n' || c == '\r':
			return fmt.Errorf("newline in a string")
		default:
			p.i++
		}
	}
	return fmt.Errorf("unterminated string")
}

func (p *scanner) literal() error {
	end := strings.IndexAny(p.s[p.i+1:], "'\n")
	if end < 0 || p.s[p.i+1+end] != '\'' {
		return fmt.Errorf("unterminated literal string")
	}
	p.i += end + 2
	return nil
}

// multiline reads a triple-quoted string, basic or literal, whose closing
// delimiter may be followed by up to two more quotes of the content.
func (p *scanner) multiline(delim string) error {
	p.i += 3
	for !p.eof() {
		switch {
		case delim == `"""` && p.s[p.i] == '\\':
			p.i++
			if !p.eof() && p.s[p.i] == '\n' {
				p.line++
			}
			p.i++
		case p.peek(delim):
			p.i += 3
			for extra := 0; extra < 2 && !p.eof() && p.s[p.i] == delim[0]; extra++ {
				p.i++
			}
			return nil
		default:
			if p.s[p.i] == '\n' {
				p.line++
			}
			p.i++
		}
	}
	return fmt.Errorf("unterminated multi-line string")
}

// gap skips blanks, newlines and comments inside an array.
func (p *scanner) gap() error {
	for {
		p.blank()
		if err := p.comment(); err != nil {
			return err
		}
		if !p.newline() {
			return nil
		}
	}
}

var (
	scalarWord = regexp.MustCompile(`^[A-Za-z0-9_+\-.:]+`)
	scalarOK   = regexp.MustCompile(`^(true|false|[+-]?(inf|nan)|[+-]?[0-9][A-Za-z0-9_+\-.:]*)$`)
	dateTime   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:`)
)

func (p *scanner) value() error {
	switch {
	case p.peek(`"""`):
		return p.multiline(`"""`)
	case p.peek("'''"):
		return p.multiline("'''")
	case p.peek(`"`):
		return p.basic()
	case p.peek("'"):
		return p.literal()
	case p.peek("["):
		p.i++
		for {
			if err := p.gap(); err != nil {
				return err
			}
			if p.peek("]") {
				p.i++
				return nil
			}
			if err := p.value(); err != nil {
				return err
			}
			if err := p.gap(); err != nil {
				return err
			}
			switch {
			case p.peek(","):
				p.i++
			case p.peek("]"):
				p.i++
				return nil
			default:
				return fmt.Errorf("expected , or ] in an array")
			}
		}
	case p.peek("{"):
		p.i++
		for first := true; ; first = false {
			if err := p.gap(); err != nil {
				return err
			}
			if p.peek("}") && first {
				p.i++
				return nil
			}
			if _, err := p.key(); err != nil {
				return err
			}
			if !p.peek("=") {
				return fmt.Errorf("expected = in an inline table")
			}
			p.i++
			p.blank()
			if err := p.value(); err != nil {
				return err
			}
			if err := p.gap(); err != nil {
				return err
			}
			switch {
			case p.peek(","):
				p.i++
			case p.peek("}"):
				p.i++
				return nil
			default:
				return fmt.Errorf("expected , or } in an inline table")
			}
		}
	}
	word := scalarWord.FindString(p.s[p.i:])
	if !scalarOK.MatchString(word) {
		return fmt.Errorf("unrecognized value")
	}
	if dateTime.MatchString(p.s[p.i:]) {
		// A date-time may separate its date and time with a space.
		word += " " + scalarWord.FindString(p.s[p.i+len(word)+1:])
	}
	p.i += len(word)
	return nil
}

// quote renders s as a TOML basic string.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
