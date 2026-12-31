package antigravity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/cuejack/cuejack/internal/harness"
)

// The files agy keeps for a session: its conversation database with SQLite's
// side files, its brain directory and its annotation. A probe removed them and
// agy still started, listed, loaded and ran other sessions. agy's index,
// conversation_summaries.db, keeps a row for the removed id; it is agy's own,
// so the plugin only reads it.
func sessionPaths(id string) []string {
	return []string{"conversations/" + id + ".db", "conversations/" + id + ".db-wal", "conversations/" + id + ".db-shm",
		"brain/" + id, "annotations/" + id + ".pbtxt"}
}

// sideFile reports SQLite's side files, which exist only while a database is
// open or not yet checkpointed: removed when there, never named missing.
func sideFile(p string) bool {
	return strings.HasSuffix(p, ".db-wal") || strings.HasSuffix(p, ".db-shm")
}

// dataSubdir is agy's own directory under the directory --gemini-dir
// names (agy 1.5.12, seen in an acceptance run), as under ~/.gemini.
const dataSubdir = "antigravity-cli"

// indexFile is agy's conversation index, relative to its directory.
const indexFile = "conversation_summaries.db"

// Bounds of an index read: one deadline for the open and the whole lookup, the
// valid child ids removed, and the index rows read.
var indexTimeout = 5 * time.Second // a variable for tests

const (
	maxChildren = 256
	maxRows     = 4 * maxChildren
)

// errNoIndex is an index that does not exist.
var errNoIndex = errors.New("agy's index is not there")

// dataDir is agy's directory for the launch, derived as agy derives it:
// <geminiDir>/antigravity-cli when the launch sets geminiDir (the value agy's
// --gemini-dir takes), else $HOME/.gemini/antigravity-cli with HOME from the
// adapter's environment; "" when neither is absolute. The delete and the sizes
// use it; the launch passes geminiDir itself to agy, and the limit read has no
// directory.
func dataDir(l harness.Launch, getenv func(string) string) string {
	if dir := geminiDir(l); dir != "" {
		return filepath.Join(dir, dataSubdir)
	}
	if home := getenv("HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, ".gemini", dataSubdir)
	}
	return ""
}

func files(root string) harness.SessionFiles {
	return harness.SessionFiles{Root: root, ValidID: harness.IsUUID, Paths: sessionPaths, Optional: sideFile}
}

// envLookup reads NAME=value entries; the last entry of a name wins, as in
// a process's environment.
func envLookup(env []string) func(string) string {
	return func(name string) string {
		v := ""
		for _, kv := range env {
			if k, val, ok := strings.Cut(kv, "="); ok && k == name {
				v = val
			}
		}
		return v
	}
}

// DeleteSession removes the closed session's files and those of its child
// conversations (subagents), found read-only in agy's index by parent id,
// through SessionFiles.Remove. ctx is checked again before any file is removed,
// so a delete the host's stop ended removes nothing and returns ctx's error.
func (Plugin) DeleteSession(ctx context.Context, l harness.Launch, env []string, id string) (string, error) {
	root := dataDir(l, envLookup(env))
	if root == "" {
		return "", errors.New("agy's directory is unknown: no geminiDir and no absolute HOME in the adapter's environment")
	}
	ictx, cancel := context.WithTimeout(ctx, indexTimeout)
	children, childNote := findChildren(ictx, root, id)
	cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	note, err := files(root).Remove(id, children)
	if err != nil {
		return "", err
	}
	var notes []string
	for _, n := range []string{note, childNote} {
		if n != "" {
			notes = append(notes, n)
		}
	}
	return strings.Join(notes, "; "), nil
}

// findChildren is the session's descendants in agy's index, with a note
// for what stays: every child when the index is missing or unreadable,
// the rest when the lookup was cut.
func findChildren(ctx context.Context, root, id string) ([]string, string) {
	ix, err := openIndex(ctx, root)
	switch {
	case errors.Is(err, errNoIndex):
		return nil, "child conversations, if any, stay: agy's index is not there"
	case err != nil:
		return nil, "child conversations stay: agy's index could not be read (" + err.Error() + ")"
	}
	defer ix.close()
	children, note, err := ix.descendants(ctx, id)
	if err != nil {
		return nil, "child conversations stay: agy's index could not be read (" + err.Error() + ")"
	}
	return children, note
}

// SessionBytes sums, for each session, the files DeleteSession would remove:
// its own and its children's. Without a readable index only the session's own
// files count.
func (Plugin) SessionBytes(l harness.Launch, getenv func(string) string, ids []string) map[string]int64 {
	out := map[string]int64{}
	root := dataDir(l, getenv)
	if root == "" {
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), indexTimeout)
	defer cancel()
	ix, err := openIndex(ctx, root)
	if err != nil {
		ix = nil // only the sessions' own files count
	}
	if ix != nil {
		defer ix.close()
	}
	f := files(root)
	for _, id := range ids {
		group := []string{id}
		if ix != nil && harness.IsUUID(id) {
			if children, _, err := ix.descendants(ctx, id); err == nil {
				group = append(group, children...)
			}
		}
		if n, ok := f.Size(id, group[1:]); ok {
			out[id] = n
		}
	}
	return out
}

// index is a read-only connection to agy's conversation index.
type index struct{ db *sql.DB }

// openIndex opens agy's index read-only; errNoIndex when there is none. The
// file must be a regular file, not a link.
func openIndex(ctx context.Context, root string) (*index, error) {
	path := filepath.Join(root, indexFile)
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoIndex
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", indexFile)
	}
	// A file URI splits at '?' and '#' and decodes '%': such a path is
	// refused rather than read as another file.
	if strings.ContainsAny(path, "?#%") {
		return nil, fmt.Errorf("the index path holds '?', '#' or '%%'")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return &index{db: db}, nil
}

func (ix *index) close() { ix.db.Close() }

// descendants lists the conversations whose parent chain reaches id, depth
// first. It keeps at most maxChildren child ids and reads at most maxRows rows;
// past either bound the lookup is cut, and the note says the rest stay. An id
// that is not a UUID is not followed and the note counts it.
func (ix *index) descendants(ctx context.Context, id string) (out []string, note string, err error) {
	seen := map[string]bool{id: true}
	stack, skipped, rowsRead, cut := []string{id}, 0, 0, false
	for len(stack) > 0 && !cut {
		parent := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		kids, more, err := ix.children(ctx, parent, maxRows-rowsRead)
		if err != nil {
			return nil, "", err
		}
		rowsRead += len(kids)
		cut = more
		for _, c := range kids {
			switch {
			case seen[c]:
			case !harness.IsUUID(c):
				skipped++
			case len(out) == maxChildren:
				cut = true
			default:
				seen[c] = true
				out = append(out, c)
				stack = append(stack, c)
			}
		}
	}
	var notes []string
	if skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d child conversations stay: their ids are not agy conversation ids", skipped))
	}
	if cut {
		notes = append(notes, fmt.Sprintf("the lookup of child conversations stopped at its bound (%d conversations, %d index rows); the rest stay", maxChildren, maxRows))
	}
	slices.Sort(out)
	return out, strings.Join(notes, "; "), nil
}

// children reads at most limit child ids of parent; more reports that the
// index holds another one.
func (ix *index) children(ctx context.Context, parent string, limit int) (ids []string, more bool, err error) {
	rows, err := ix.db.QueryContext(ctx, "SELECT conversation_id FROM conversation_summaries WHERE parent_conversation_id = ? ORDER BY conversation_id LIMIT ?", parent, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, false, err
		}
		if len(ids) == limit {
			return ids, true, nil
		}
		ids = append(ids, c)
	}
	return ids, false, rows.Err()
}
