package skill

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Frontmatter is the YAML frontmatter of SKILL.md as JSON values, for the
// MCP skills extension, which serves it verbatim. It reads one positively
// defined form and refuses everything else: exactly the lines `name: ` and
// `description: `, in that order, each value a plain scalar by the rules
// below, which YAML (1.1 and 1.2) reads as that same string. A later edit
// outside this form fails TestFrontmatter instead of being served wrong.
func Frontmatter() (map[string]any, error) {
	return frontmatter(Text)
}

var (
	// nameForm is the Agent Skills name: lowercase letters, digits and
	// single hyphens, starting with a letter.
	nameForm = regexp.MustCompile(`^[a-z](?:-?[a-z0-9])*$`)
	// textForm starts with a letter and holds only letters, digits,
	// spaces and , . ( ) ' -: no indicator, colon, hash or quote that
	// YAML could read otherwise.
	textForm = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 ,.()'-]*$`)
)

// keyWords are plain scalars YAML 1.1 or 1.2 reads as booleans or null;
// both forms above can spell them.
var keyWords = map[string]bool{"y": true, "n": true, "yes": true, "no": true, "on": true, "off": true, "true": true, "false": true, "null": true}

func frontmatter(text []byte) (map[string]any, error) {
	rest, ok := bytes.CutPrefix(text, []byte("---\n"))
	head, _, closed := bytes.Cut(rest, []byte("\n---\n"))
	if !ok || !closed {
		return nil, errors.New("SKILL.md has no frontmatter")
	}
	lines := strings.Split(string(head), "\n")
	keys := []string{"name", "description"}
	forms := []*regexp.Regexp{nameForm, textForm}
	if len(lines) != len(keys) {
		return nil, fmt.Errorf("frontmatter has %d lines; the served form is exactly name and description", len(lines))
	}
	out := map[string]any{}
	for i, line := range lines {
		value, ok := strings.CutPrefix(line, keys[i]+": ")
		if !ok {
			return nil, fmt.Errorf("frontmatter line %d is not %q", i+1, keys[i]+": ")
		}
		if !forms[i].MatchString(value) || strings.HasSuffix(value, " ") || keyWords[strings.ToLower(value)] {
			return nil, fmt.Errorf("frontmatter %s is outside the served plain-string form", keys[i])
		}
		out[keys[i]] = value
	}
	return out, nil
}
