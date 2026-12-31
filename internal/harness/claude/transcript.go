package claude

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/cuejack/cuejack/internal/harness/jsonl"
)

// projectDir reports whether dir is <configDir>/projects/<dir>: one
// directory below projects, each part a real directory (checked with
// Lstat), whose canonical path is the canonical configDir's.
func projectDir(configDir, dir string) bool {
	if configDir == "" || !filepath.IsAbs(configDir) || filepath.Clean(configDir) != configDir || !filepath.IsAbs(dir) ||
		filepath.Clean(dir) != dir {
		return false
	}
	rel, err := filepath.Rel(configDir, dir)
	parts := strings.Split(rel, string(filepath.Separator))
	if err != nil || len(parts) != 2 || parts[0] != "projects" || parts[1] == "." || parts[1] == ".." {
		return false
	}
	for _, p := range []string{filepath.Join(configDir, "projects"), dir} {
		st, err := os.Lstat(p)
		if err != nil || !st.IsDir() {
			return false
		}
	}
	root, err := filepath.EvalSymlinks(configDir)
	if err != nil {
		return false
	}
	canonical, err := filepath.EvalSymlinks(dir)
	return err == nil && canonical == filepath.Join(root, rel)
}

// errTranscript says why a transcript path is refused.
var errTranscript = errors.New("the transcript is not a file of this session in the Claude Code configuration directory that Cuejack was integrated into")

// openTranscript opens the session's transcript at path only when it is
// <configDir>/projects/<dir>/<session>.jsonl: one directory below projects,
// the session's own name, no symlink below configDir (each part is checked
// with Lstat, and the canonical path must be the canonical configDir's), a
// regular file opened without following a link.
func openTranscript(configDir, session, path string) (*os.File, error) {
	if session == "" || strings.ContainsRune(session, filepath.Separator) || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Base(path) != session+".jsonl" || !projectDir(configDir, filepath.Dir(path)) {
		return nil, errTranscript
	}
	root, err := filepath.EvalSymlinks(configDir)
	if err != nil {
		return nil, errTranscript
	}
	rel, _ := filepath.Rel(configDir, path)
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != filepath.Join(root, rel) {
		return nil, errTranscript
	}
	f, err := jsonl.Open(path)
	if err != nil {
		return nil, errTranscript
	}
	return f, nil
}
