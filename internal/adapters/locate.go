package adapters

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Place says where an adapter command runs from.
type Place struct {
	// Inside: the command resolves into the current set's directory.
	Inside bool `json:"inside"`
	// Missing: the command does not resolve to a file.
	Missing bool `json:"missing,omitempty"`
	// Package is name@version of the npm package that holds the resolved
	// file, when one is found above it.
	Package string `json:"package,omitempty"`
}

// Locate resolves command (an absolute path, after ~ expansion) through
// its symlinks and tells whether it lies in the current set. Without a
// current set nothing is inside.
func (s Store) Locate(command string) Place {
	target, err := filepath.EvalSymlinks(command)
	if err != nil {
		return Place{Missing: true}
	}
	p := Place{Package: packageOf(target)}
	if cur, err := filepath.EvalSymlinks(filepath.Join(s.Dir, currentLink)); err == nil {
		rel, err := filepath.Rel(cur, target)
		p.Inside = err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	return p
}

// Needs is the version in the named member of the package.json of an adapter of
// the set, or "" when there is no plain version.
func (s Store) Needs(adapter, member string) string {
	target, err := filepath.EvalSymlinks(s.Command(adapter))
	for dir := filepath.Dir(target); err == nil && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		var m map[string]any
		if b, err := os.ReadFile(filepath.Join(dir, packageFile)); err == nil && json.Unmarshal(b, &m) == nil {
			if v, _ := m[member].(string); exact.MatchString(v) {
				return v
			}
		}
	}
	return ""
}

// packageOf is name@version of the nearest package.json above file that
// has both, or "".
func packageOf(file string) string {
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		var m struct{ Name, Version string }
		if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil &&
			json.Unmarshal(b, &m) == nil && m.Name != "" && m.Version != "" {
			return m.Name + "@" + m.Version
		}
		if parent := filepath.Dir(dir); parent == dir {
			return ""
		}
	}
}

// Outside is a profile, or a providers entry, whose adapter command runs
// from outside the current set. It still works; Fix says how
// to move it onto the set.
type Outside struct {
	Profile  string `json:"profile,omitempty"`
	Provider string `json:"provider,omitempty"`
	Command  string `json:"command"`
	Place
	Fix string `json:"fix"`
}

// Line is the one line that adapter status and setup show for o.
func (o Outside) Line() string {
	who := "profile " + o.Profile
	if o.Profile == "" {
		who = "providers entry " + o.Provider
	}
	what := o.Package
	if o.Missing {
		what = "not found"
	}
	if what != "" {
		what = " (" + what + ")"
	}
	return who + ": adapter " + o.Command + what + " is outside the current set. " + o.Fix
}
