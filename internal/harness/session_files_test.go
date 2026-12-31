package harness_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

const (
	sessA = "0f0c2f5e-6a52-4c1d-9b3e-1d2a3b4c5d6e"
	sessB = "1a2b3c4d-5e6f-4a1b-8c2d-3e4f5a6b7c8d"
	child = "2b3c4d5e-6f7a-4b2c-9d3e-4f5a6b7c8d9e"
)

// files is a SessionFiles shaped like the agy plan's: a database with
// its sidecars, a directory and an annotation file per session.
func files(root string) harness.SessionFiles {
	return harness.SessionFiles{Root: root, ValidID: harness.IsUUID, Paths: func(id string) []string {
		return []string{"conversations/" + id + ".db", "conversations/" + id + ".db-wal", "brain/" + id, "annotations/" + id + ".pbtxt"}
	}, Optional: func(p string) bool { return strings.HasSuffix(p, "-wal") }}
}

func write(t *testing.T, root, rel string, n int) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
		t.Fatal(err)
	}
}

func present(root string, rels ...string) bool {
	for _, rel := range rels {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			return false
		}
	}
	return true
}

// session writes id's files, the -wal file missing.
func session(t *testing.T, root, id string) {
	write(t, root, "conversations/"+id+".db", 5)
	write(t, root, "brain/"+id+"/plan.md", 3)
	write(t, root, "brain/"+id+"/sub/notes.md", 2)
	write(t, root, "annotations/"+id+".pbtxt", 1)
}

func TestSessionFilesRemoveTheSessionAndItsChildren(t *testing.T) {
	root := t.TempDir()
	session(t, root, sessA)
	session(t, root, child)
	session(t, root, sessB)
	write(t, root, "conversation_summaries.db", 4)
	note, err := files(root).Remove(sessA, []string{child, sessA})
	if err != nil || note != "" {
		t.Fatalf("remove = %q %v", note, err)
	}
	for _, id := range []string{sessA, child} {
		for _, rel := range []string{"conversations/" + id + ".db", "brain/" + id, "annotations/" + id + ".pbtxt"} {
			if present(root, rel) {
				t.Fatalf("%s is still there", rel)
			}
		}
	}
	if !present(root, "conversations/"+sessB+".db", "brain/"+sessB+"/plan.md", "annotations/"+sessB+".pbtxt", "conversation_summaries.db") {
		t.Fatal("removed another session's files or the index")
	}
	if note, err := files(root).Remove(sessA, nil); !errors.Is(err, harness.ErrNoSessionFiles) || note != "" {
		t.Fatalf("second remove = %q %v", note, err)
	}
	if note, err := files(filepath.Join(root, "absent")).Remove(sessA, nil); !errors.Is(err, harness.ErrNoSessionFiles) || note != "" {
		t.Fatalf("remove under a missing root = %q %v", note, err)
	}
}

func TestSessionFilesPartialEvidence(t *testing.T) {
	root := t.TempDir()
	session(t, root, child) // the child is there, the session is not
	if _, err := files(root).Remove(sessA, []string{child}); !errors.Is(err, harness.ErrNoSessionFiles) || !strings.Contains(err.Error(), "nothing was removed") {
		t.Fatalf("no own files: %v", err)
	}
	if !present(root, "conversations/"+child+".db") {
		t.Fatal("a failed delete removed a child's files")
	}
	write(t, root, "conversations/"+sessA+".db", 5) // only the database
	note, err := files(root).Remove(sessA, []string{child})
	if err != nil || note != "not there: brain/"+sessA+", annotations/"+sessA+".pbtxt" {
		t.Fatalf("partial = %q %v", note, err)
	}
	if present(root, "conversations/"+sessA+".db") || present(root, "conversations/"+child+".db") {
		t.Fatal("a partial delete left files")
	}
	var kids []string
	for i := range 5 {
		kids = append(kids, fmt.Sprintf("2b3c4d5e-6f7a-4b2c-9d3e-4f5a6b7c8d%02d", i))
	}
	write(t, root, "conversations/"+sessB+".db", 5)
	note, err = files(root).Remove(sessB, kids)
	if err != nil || !strings.HasPrefix(note, "not there: brain/"+sessB+", annotations/"+sessB+".pbtxt, conversations/"+kids[0]+".db, ") || !strings.HasSuffix(note, "and 9 more") || strings.Count(note, ", ") != 8 {
		t.Fatalf("cut note = %q %v", note, err)
	}
}

func TestSessionFilesRefusals(t *testing.T) {
	for _, c := range []struct {
		name     string
		setup    func(t *testing.T, root, outside string) harness.SessionFiles
		children []string
		want     string
	}{
		{"session id not a UUID", nil, nil, "id form"},
		{"child id not a UUID", nil, []string{"../" + sessB}, "id form"},
		{"path outside the root", func(t *testing.T, root, _ string) harness.SessionFiles {
			f := files(root)
			f.Paths = func(id string) []string { return []string{"brain/" + id, "../outside/keep"} }
			return f
		}, nil, "not inside"},
		{"absolute path", func(t *testing.T, root, outside string) harness.SessionFiles {
			f := files(root)
			f.Paths = func(id string) []string { return []string{"brain/" + id, outside + "/keep"} }
			return f
		}, nil, "not inside"},
		{"relative root", func(t *testing.T, root, _ string) harness.SessionFiles {
			f := files(root)
			f.Root = "relative/dir"
			return f
		}, nil, "absolute"},
		{"symlinked directory on the way", func(t *testing.T, root, outside string) harness.SessionFiles {
			if err := os.RemoveAll(filepath.Join(root, "annotations")); err != nil {
				t.Fatal(err)
			}
			write(t, outside, "annotations/"+sessA+".pbtxt", 1)
			if err := os.Symlink(filepath.Join(outside, "annotations"), filepath.Join(root, "annotations")); err != nil {
				t.Fatal(err)
			}
			return files(root)
		}, nil, "not a regular file or directory"},
		{"symlink as the path", func(t *testing.T, root, outside string) harness.SessionFiles {
			p := filepath.Join(root, "conversations", sessA+".db-wal")
			if err := os.Symlink(filepath.Join(outside, "keep"), p); err != nil {
				t.Fatal(err)
			}
			return files(root)
		}, nil, "not a regular file or directory"},
		{"symlink inside the tree", func(t *testing.T, root, outside string) harness.SessionFiles {
			if err := os.Symlink(outside, filepath.Join(root, "brain", sessA, "sub", "out")); err != nil {
				t.Fatal(err)
			}
			return files(root)
		}, nil, "not a regular file or directory"},
		{"named pipe", func(t *testing.T, root, _ string) harness.SessionFiles {
			p := filepath.Join(root, "conversations", sessA+".db-wal")
			if err := syscall.Mkfifo(p, 0o600); err != nil {
				t.Skip("no mkfifo:", err)
			}
			return files(root)
		}, nil, "not a regular file or directory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := t.TempDir()
			root, outside := filepath.Join(base, "root"), filepath.Join(base, "outside")
			session(t, root, sessA)
			write(t, outside, "keep", 9)
			f := files(root)
			if c.setup != nil {
				f = c.setup(t, root, outside)
			}
			id := sessA
			if c.name == "session id not a UUID" {
				id = "../outside"
			}
			_, err := f.Remove(id, c.children)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("remove = %v, want an error with %q", err, c.want)
			}
			if !present(root, "conversations/"+sessA+".db", "brain/"+sessA+"/plan.md") || !present(outside, "keep") {
				t.Fatal("a refused removal removed files")
			}
			if c.name == "symlinked directory on the way" && !present(outside, "annotations/"+sessA+".pbtxt") {
				t.Fatal("removed a file through a symlink")
			}
		})
	}
}

func TestSessionFilesBytes(t *testing.T) {
	root := t.TempDir()
	session(t, root, sessA)
	write(t, root, "conversations/"+sessB+".db", 4)
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "brain", sessB)); err != nil {
		t.Fatal(err)
	}
	if n, ok := files(root).Size(sessA, nil); !ok || n != 11 {
		t.Fatalf("size = %d %v", n, ok)
	}
	for _, id := range []string{sessB, child, "not-a-uuid"} { // refused, none of its own, bad id
		if n, ok := files(root).Size(id, nil); ok {
			t.Errorf("%s: size %d", id, n)
		}
	}
	session(t, root, child)
	if _, ok := files(root).Size(sessB+"x", []string{child}); ok {
		t.Error("an id of another form was sized")
	}
	if n, ok := files(root).Size(sessA, []string{child}); !ok || n != 22 {
		t.Errorf("with the child = %d %v", n, ok)
	}
}

func TestSessionFilesUnderALinkedRoot(t *testing.T) {
	base := t.TempDir()
	real, link, outside := filepath.Join(base, "real"), filepath.Join(base, "link"), filepath.Join(base, "outside")
	session(t, real, sessA)
	session(t, real, sessB)
	write(t, outside, "keep", 9)
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if note, err := files(link).Remove(sessA, nil); err != nil || note != "" {
		t.Fatalf("remove under a linked root = %q %v", note, err)
	}
	if present(real, "conversations/"+sessA+".db") || present(real, "brain/"+sessA) || present(real, "annotations/"+sessA+".pbtxt") {
		t.Fatal("the session's files stayed in the linked directory")
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 || !present(real, "conversations/"+sessB+".db") {
		t.Fatalf("the link or another session's files are gone: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(real, "brain", sessB, "out")); err != nil {
		t.Fatal(err)
	}
	if _, err := files(link).Remove(sessB, nil); err == nil || !strings.Contains(err.Error(), "not a regular file or directory") {
		t.Fatalf("a link below a linked root = %v", err)
	}
	if !present(real, "conversations/"+sessB+".db") || !present(outside, "keep") {
		t.Fatal("a refused removal removed files")
	}
}
