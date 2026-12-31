package menubar

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/atomicfile"
)

// DefaultTheme is the theme of a device that has no choice, and of what
// does not follow the choice: the island and the menu bar icon.
func DefaultTheme() Theme { return Themes[0] }

// ValidTheme reports whether id is a dark theme.
func ValidTheme(id string) bool {
	return slices.ContainsFunc(Themes, func(t Theme) bool { return t.ID == id })
}

// ThemeStore keeps this Mac's dark theme in a file of the state directory.
// The menu bar reads it before it loads its page, with or without a
// daemon, so the first frame has the theme. It is no daemon setting: it
// belongs to the device and nothing sends it on.
type ThemeStore struct{ Dir string }

func (s ThemeStore) path() string { return filepath.Join(s.Dir, "menubar-theme") }

// Load is the kept theme, or the default without one. A file that cannot be
// read or names no theme is the default too, with an error that says so.
func (s ThemeStore) Load() (string, error) {
	f, err := os.Open(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultTheme().ID, nil
	}
	var raw []byte
	if err == nil {
		raw, err = io.ReadAll(io.LimitReader(f, 64))
		_ = f.Close()
	}
	if err != nil {
		return DefaultTheme().ID, fmt.Errorf("dark theme not read: %w", err)
	}
	id := strings.TrimSpace(string(raw))
	if !ValidTheme(id) {
		return DefaultTheme().ID, errors.New("dark theme not read: " + s.path() + " names no theme")
	}
	return id, nil
}

// Save keeps id.
func (s ThemeStore) Save(id string) error {
	if !ValidTheme(id) {
		return errors.New("no such dark theme")
	}
	if err := atomicfile.Write(s.path(), []byte(id+"\n"), 0o600); err != nil && !errors.Is(err, atomicfile.ErrNotDurable) {
		return fmt.Errorf("dark theme not saved: %w", err)
	}
	return nil
}

// themeRoot is the page's root element, where its theme stands.
const themeRoot = `<html lang="en" data-theme="`

// Page is the popover's page with its font, and the dark theme id from its
// first frame.
func Page(id string) string {
	if !ValidTheme(id) {
		id = DefaultTheme().ID
	}
	return withFont(strings.Replace(HTML, themeRoot+DefaultTheme().ID+`"`, themeRoot+id+`"`, 1))
}
