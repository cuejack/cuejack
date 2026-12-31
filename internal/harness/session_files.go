package harness

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// SessionFiles declares the files a harness keeps for each of its
// sessions, for a plugin whose harness cannot delete a session itself.
type SessionFiles struct {
	// Root is the absolute directory that holds every file of every
	// session; it may depend on the session's launch. It is the harness's
	// own data directory, so it may be a symbolic link the owner chose
	// (dotfiles): the harness reads and writes through the same link.
	Root string
	// ValidID reports whether id has the plugin's id form (IsUUID, for
	// one). An id it refuses is never turned into a path.
	ValidID func(id string) bool
	// Paths gives the files and directories of session id, relative to
	// Root, slash-separated: conversations/<id>.db, brain/<id>, ...
	Paths func(id string) []string
	// Optional reports whether a path of Paths is one the harness keeps
	// only at times (SQLite's -wal and -shm beside a database): removed
	// when there, never counted or named as missing. Nil: none is.
	Optional func(path string) bool
}

// ErrNoSessionFiles is a removal that found none of the session's own
// files: removed before, never written, or a Root that is not the
// harness's directory. Nothing was removed.
var ErrNoSessionFiles = errors.New("none of the session's files is there; nothing was removed")

// maxMissingNames bounds the paths a removal's note names.
const maxMissingNames = 8

var uuidForm = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsUUID reports whether id is a UUID in its 8-4-4-4-12 hex form.
func IsUUID(id string) bool { return uuidForm.MatchString(id) }

// Remove removes the files of session id and of the child sessions the
// plugin found for it (its harness records them as the session's own,
// subagent conversations for one), after it checked all of them. It
// fails with ErrNoSessionFiles when none of the session's own paths
// exists; otherwise the note names each path that was not there. An
// error after the check may leave part removed; a later call removes the
// rest.
func (f SessionFiles) Remove(id string, children []string) (note string, err error) {
	r, err := f.plan(id, children)
	if err != nil {
		return "", err
	}
	defer r.close()
	if !r.own {
		return "", fmt.Errorf("%w (%s)", ErrNoSessionFiles, f.Root)
	}
	var missing []string
	for i, rel := range r.rels {
		if !r.there[i] {
			if !f.optional(rel) {
				missing = append(missing, filepath.ToSlash(rel))
			}
			continue
		}
		if err := r.root.RemoveAll(rel); err != nil {
			return "", fmt.Errorf("remove %s: %w", rel, err)
		}
	}
	return missingNote(missing), nil
}

// Size is the bytes of the regular files Remove would remove for the
// session and the children, from the same checked paths and the same
// rule: ok is false when Remove would refuse or find
// none of the session's own files, so a purge preview never counts what
// the delete keeps.
func (f SessionFiles) Size(id string, children []string) (n int64, ok bool) {
	r, err := f.plan(id, children)
	if err != nil {
		return 0, false
	}
	defer r.close()
	if !r.own {
		return 0, false
	}
	for i, rel := range r.rels {
		if !r.there[i] {
			continue
		}
		_ = fs.WalkDir(r.root.FS(), filepath.ToSlash(rel), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					n += info.Size()
				}
			}
			return nil
		})
	}
	return n, true
}

// removal is what Remove would do: the checked paths, which of them are
// there, and whether one of the session's own (not optional) paths is.
type removal struct {
	root  *os.Root
	rels  []string
	there []bool
	own   bool
}

func (r removal) close() {
	if r.root != nil {
		r.root.Close()
	}
}

// plan checks every id and path (check) and finds which paths are there;
// Remove and Size both act on it, so they agree.
func (f SessionFiles) plan(id string, children []string) (removal, error) {
	root, rels, err := f.check(id, children)
	if err != nil || root == nil {
		return removal{}, err
	}
	r := removal{root: root, rels: rels, there: make([]bool, len(rels))}
	ownPaths := map[string]bool{}
	for _, p := range f.Paths(id) {
		ownPaths[filepath.FromSlash(p)] = true
	}
	for i, rel := range rels {
		if _, err := root.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			root.Close()
			return removal{}, fmt.Errorf("check %s: %w", rel, err)
		}
		r.there[i] = true
		if ownPaths[rel] && !f.optional(rel) {
			r.own = true
		}
	}
	return r, nil
}

func (f SessionFiles) optional(rel string) bool {
	return f.Optional != nil && f.Optional(filepath.ToSlash(rel))
}

// missingNote names the paths that were not there, at most
// maxMissingNames of them in order, then a count of the rest; "" when
// none is missing.
func missingNote(missing []string) string {
	if len(missing) == 0 {
		return ""
	}
	shown := missing[:min(len(missing), maxMissingNames)]
	note := "not there: " + strings.Join(shown, ", ")
	if rest := len(missing) - len(shown); rest > 0 {
		note += fmt.Sprintf(", and %d more", rest)
	}
	return note
}

// check opens Root and returns the session's and children's paths, each
// once, after it checked every id and every path (Remove).
func (f SessionFiles) check(id string, children []string) (*os.Root, []string, error) {
	if !filepath.IsAbs(f.Root) {
		return nil, nil, fmt.Errorf("the session files' root %q is not an absolute path", f.Root)
	}
	if f.ValidID == nil || f.Paths == nil {
		return nil, nil, errors.New("the plugin declares no id form or paths for its session files")
	}
	var rels []string
	seen := map[string]bool{}
	for _, sid := range append([]string{id}, children...) {
		if !f.ValidID(sid) {
			return nil, nil, fmt.Errorf("the session id %q does not have the harness's id form", sid)
		}
		for _, p := range f.Paths(sid) {
			rel := filepath.FromSlash(p)
			if !filepath.IsLocal(rel) || rel != filepath.Clean(rel) || rel == "." {
				return nil, nil, fmt.Errorf("the path %q is not inside the session files' root", p)
			}
			if !seen[rel] {
				seen[rel] = true
				rels = append(rels, rel)
			}
		}
	}
	root, err := os.OpenRoot(f.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil // no root: nothing of any session exists
	}
	if err != nil {
		return nil, nil, fmt.Errorf("open the session files' root: %w", err)
	}
	for _, rel := range rels {
		if err := plainPath(root, rel); err != nil {
			root.Close()
			return nil, nil, err
		}
	}
	return root, rels, nil
}

// plainPath checks that rel, if it exists, and each directory on the way
// to it are not symbolic links: the directories are directories, and rel
// is a regular file or a directory whose whole tree holds only regular
// files and directories.
func plainPath(root *os.Root, rel string) error {
	parts := strings.Split(rel, string(filepath.Separator))
	for i := range parts {
		p := filepath.Join(parts[:i+1]...)
		fi, err := root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("check %s: %w", p, err)
		}
		last := i == len(parts)-1
		switch {
		case fi.IsDir():
		case last && fi.Mode().IsRegular():
			return nil
		default:
			return fmt.Errorf("%s is not a regular file or directory (%s)", p, fi.Mode().Type())
		}
	}
	return fs.WalkDir(root.FS(), filepath.ToSlash(rel), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("check %s: %w", p, err)
		}
		if t := d.Type(); !t.IsDir() && !t.IsRegular() {
			return fmt.Errorf("%s is not a regular file or directory (%s)", p, t)
		}
		return nil
	})
}
