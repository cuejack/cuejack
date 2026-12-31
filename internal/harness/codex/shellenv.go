package codex

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Codex runs every shell command, and writes every shell snapshot, with the
// variables [shell_environment_policy] admits; by default it admits all of
// them (ignore_default_excludes = true). So integrate adds the credential
// variables of other harnesses to its exclude list. The list is Codex's
// legacy array of case-insensitive wildcard patterns (codex-rs
// config/src/shell_environment_policy.rs); Codex refuses it beside the newer
// filters table, which integrate does not edit.

const shellPolicy = "shell_environment_policy"

var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// ExcludeHelp tells the owner how to exclude the names by hand.
func ExcludeHelp(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = quote(n)
	}
	return "In config.toml, add these names to [" + shellPolicy + "] exclude (or, with its filters table, one exclude filter each): " +
		strings.Join(quoted, ", ")
}

// MissingExcludes lists the names that the top-level
// [shell_environment_policy] of a CODEX_HOME's config does not exclude yet,
// in their order.
func MissingExcludes(home string, names []string) ([]string, error) {
	snap, err := readConfig(home)
	if err != nil {
		return nil, err
	}
	_, added, err := excludeEnv(snap.content, names)
	return added, err
}

// Overrides lists the names that the top-level policy's set table gives every
// shell command. Codex applies set after exclude (codex-rs
// protocol/src/shell_environment.rs), so an excluded name that set gives
// still reaches the commands. Only names are read, never values; integrate
// never edits set.
func Overrides(home string, names []string) ([]string, error) {
	snap, err := readConfig(home)
	if err != nil {
		return nil, err
	}
	return setOverrides(snap.content, names)
}

func setOverrides(content string, names []string) ([]string, error) {
	defs, err := scanTOML(content)
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, d := range defs {
		if d.header || len(d.path) < 2 || d.path[0] != shellPolicy || d.path[1] != "set" {
			continue
		}
		switch len(d.path) {
		case 2:
			inline, err := inlineKeys(content[d.valueStart:d.valueEnd])
			if err != nil {
				return nil, fmt.Errorf("line %d: %s.set %w", d.line, shellPolicy, err)
			}
			keys = append(keys, inline...)
		case 3:
			keys = append(keys, d.path[2])
		}
	}
	var out []string
	for _, n := range names {
		if slices.Contains(keys, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// inlineKeys reads the keys of an inline table, not its values.
func inlineKeys(v string) ([]string, error) {
	p := &scanner{s: v, line: 1}
	if !p.peek("{") {
		return nil, errors.New("is not a table")
	}
	p.i++
	var keys []string
	for first := true; ; first = false {
		if err := p.gap(); err != nil {
			return nil, err
		}
		if first && p.peek("}") {
			return keys, nil
		}
		path, err := p.key()
		if err != nil {
			return nil, err
		}
		if len(path) == 1 {
			keys = append(keys, path[0])
		}
		if !p.peek("=") {
			return nil, errors.New("is not a table integrate can read")
		}
		p.i++
		p.blank()
		if err := p.value(); err != nil {
			return nil, err
		}
		if err := p.gap(); err != nil {
			return nil, err
		}
		switch {
		case p.peek(","):
			p.i++
		case p.peek("}"):
			return keys, nil
		default:
			return nil, errors.New("is not a table integrate can read")
		}
	}
}

// excludeEnv adds each name that no exclude pattern matches yet to the
// exclude array, keeping every other byte; it returns the names it added.
// A shape it cannot extend refuses the whole edit.
func excludeEnv(content string, names []string) (string, []string, error) {
	if len(names) == 0 {
		return content, nil, nil
	}
	for _, n := range names {
		if !envName.MatchString(n) {
			return "", nil, fmt.Errorf("invalid environment variable name %q", n)
		}
	}
	defs, err := scanTOML(content)
	if err != nil {
		return "", nil, err
	}
	var table, exclude, dotted *definition
	for i := range defs {
		d := &defs[i]
		if len(d.path) == 0 || d.path[0] != shellPolicy {
			continue
		}
		switch {
		case len(d.path) == 1 && (!d.header || d.array):
			return "", nil, fmt.Errorf("line %d: %s is a value or array that integrate cannot extend", d.line, shellPolicy)
		case len(d.path) == 1:
			if table != nil {
				return "", nil, fmt.Errorf("[%s] is defined twice (lines %d and %d)", shellPolicy, table.line, d.line)
			}
			table = d
		case d.path[1] == "filters":
			return "", nil, fmt.Errorf("line %d: %s uses filters, which Codex does not take beside exclude", d.line, shellPolicy)
		case d.path[1] == "exclude":
			if d.header || len(d.path) > 2 || exclude != nil {
				return "", nil, fmt.Errorf("line %d: %s.exclude is not one array", d.line, shellPolicy)
			}
			exclude = d
		case !d.header && len(d.table) == 0:
			dotted = d
		}
	}
	add := func(patterns []string) []string {
		var out []string
		for _, n := range names {
			if !slices.ContainsFunc(patterns, func(p string) bool { return wildMatch(strings.ToUpper(p), n) }) && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		return out
	}
	quoted := func(list []string) string {
		q := make([]string, len(list))
		for i, n := range list {
			q[i] = quote(n)
		}
		return strings.Join(q, ", ")
	}
	if exclude != nil {
		patterns, at, err := stringArray(content[exclude.valueStart:exclude.valueEnd])
		if err != nil {
			return "", nil, fmt.Errorf("line %d: %s.exclude %w", exclude.line, shellPolicy, err)
		}
		added := add(patterns)
		if len(added) == 0 {
			return content, nil, nil
		}
		text := quoted(added)
		if len(patterns) > 0 {
			text = ", " + text
		}
		pos := exclude.valueStart + at
		return content[:pos] + text + content[pos:], added, nil
	}
	added := add(nil)
	line := "exclude = [" + quoted(added) + "]\n"
	switch {
	case table != nil:
		pos := lineStart(content, table.line+1)
		sep := ""
		if pos > 0 && content[pos-1] != '\n' {
			sep = "\n"
		}
		return content[:pos] + sep + line + content[pos:], added, nil
	case dotted != nil:
		pos := lineStart(content, dotted.line)
		return content[:pos] + shellPolicy + "." + line + content[pos:], added, nil
	}
	sep := "\n"
	if content == "" {
		sep = ""
	}
	return content + sep + "[" + shellPolicy + "]\n" + line, added, nil
}

// stringArray reads a TOML array of one-line strings: its items and the
// offset just after the last item (or the opening bracket when it has
// none), where more items go.
func stringArray(v string) ([]string, int, error) {
	p := &scanner{s: v, line: 1}
	if !p.peek("[") {
		return nil, 0, errors.New("is not an array")
	}
	p.i++
	var items []string
	at := p.i
	for {
		if err := p.gap(); err != nil {
			return nil, 0, err
		}
		if p.peek("]") {
			return items, at, nil
		}
		start := p.i
		var item string
		switch {
		case p.peek(`"""`), p.peek("'''"):
			return nil, 0, errors.New("holds a multi-line string")
		case p.peek(`"`):
			if err := p.basic(); err != nil {
				return nil, 0, err
			}
			s, err := strconv.Unquote(v[start:p.i])
			if err != nil {
				return nil, 0, errors.New("holds an escape integrate cannot read")
			}
			item = s
		case p.peek("'"):
			if err := p.literal(); err != nil {
				return nil, 0, err
			}
			item = v[start+1 : p.i-1]
		default:
			return nil, 0, errors.New("holds a value that is not a string")
		}
		items, at = append(items, item), p.i
		if err := p.gap(); err != nil {
			return nil, 0, err
		}
		switch {
		case p.peek(","):
			p.i++
		case p.peek("]"):
			return items, at, nil
		default:
			return nil, 0, errors.New("is not an array")
		}
	}
}

// wildMatch reports whether name matches pattern, where * matches any run
// of characters and ? one character, as Codex's patterns do. Both are upper
// case: Codex matches without regard to case.
func wildMatch(pattern, name string) bool {
	p, n := []rune(pattern), []rune(name)
	pi, ni, star, mark := 0, 0, -1, 0
	for ni < len(n) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == n[ni]):
			pi, ni = pi+1, ni+1
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, ni
			pi++
		case star >= 0:
			pi, mark = star+1, mark+1
			ni = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
