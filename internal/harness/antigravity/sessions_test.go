package antigravity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

const (
	parent   = "0f0c2f5e-6a52-4c1d-9b3e-1d2a3b4c5d6e"
	child    = "1a2b3c4d-5e6f-4a1b-8c2d-3e4f5a6b7c8d"
	grand    = "2b3c4d5e-6f7a-4b2c-9d3e-4f5a6b7c8d9e"
	other    = "3c4d5e6f-7a8b-4c3d-8e4f-5a6b7c8d9e0f"
	otherKid = "4d5e6f7a-8b9c-4d4e-9f5a-6b7c8d9e0f1a"
)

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

func exists(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// conversation writes id's files as agy keeps them: 10 bytes in all.
func writeConversation(t *testing.T, root, id string) {
	write(t, root, "conversations/"+id+".db", 4)
	write(t, root, "conversations/"+id+".db-wal", 1)
	write(t, root, "brain/"+id+"/task.md", 3)
	write(t, root, "annotations/"+id+".pbtxt", 2)
}

// makeIndex writes agy's index in WAL mode, as agy keeps it, with rows of
// (conversation, parent), and returns an open writer: agy may hold it
// while Cuejack reads. The test closes it.
func makeIndex(t *testing.T, root string, rows [][2]string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(root, indexFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`PRAGMA journal_mode=WAL`,
		"CREATE TABLE `conversation_summaries` (`conversation_id` text,`title` text NOT NULL DEFAULT \"\",`parent_conversation_id` text NOT NULL DEFAULT \"\",`nesting_depth` integer NOT NULL DEFAULT 0,PRIMARY KEY (`conversation_id`))"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO conversation_summaries(conversation_id, parent_conversation_id) VALUES(?, ?)`, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func home(root string) []string { return []string{"HOME=/nowhere", "HOME=" + root} }

func agyRoot(t *testing.T) (home, root string) {
	home = t.TempDir()
	root = filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return home, root
}

// The index is read while agy holds it open; another session and its child
// are the control.
func TestDeleteRemovesTheSessionAndItsChildren(t *testing.T) {
	h, root := agyRoot(t)
	for _, id := range []string{parent, child, grand, other, otherKid} {
		writeConversation(t, root, id)
	}
	db := makeIndex(t, root, [][2]string{{parent, ""}, {child, parent}, {grand, child}, {other, ""}, {otherKid, other}})
	defer db.Close()
	before, err := os.ReadFile(filepath.Join(root, indexFile))
	if err != nil {
		t.Fatal(err)
	}
	if got := (Plugin{}).SessionBytes(harness.Launch{}, func(k string) string { return map[string]string{"HOME": h}[k] }, []string{parent, other, "not-a-uuid"}); got[parent] != 30 || got[other] != 20 || len(got) != 2 {
		t.Fatalf("sizes = %v", got)
	}
	note, err := Plugin{}.DeleteSession(context.Background(), harness.Launch{}, home(h), parent)
	if err != nil || note != "" {
		t.Fatalf("delete: %q %v", note, err)
	}
	for _, id := range []string{parent, child, grand} {
		for _, rel := range sessionPaths(id) {
			if exists(root, rel) {
				t.Errorf("%s stays", rel)
			}
		}
	}
	for _, id := range []string{other, otherKid} {
		if !exists(root, "conversations/"+id+".db") || !exists(root, "brain/"+id+"/task.md") {
			t.Errorf("%s was removed", id)
		}
	}
	after, err := os.ReadFile(filepath.Join(root, indexFile))
	if err != nil || string(after) != string(before) {
		t.Errorf("the index changed: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM conversation_summaries`).Scan(&n); err != nil || n != 5 {
		t.Errorf("index rows %d %v", n, err)
	}
	// A second delete finds none of the session's files: it fails, so the
	// session is not recorded deleted.
	if note, err := (Plugin{}).DeleteSession(context.Background(), harness.Launch{}, home(h), parent); !errors.Is(err, harness.ErrNoSessionFiles) || note != "" {
		t.Errorf("repeat: %q %v", note, err)
	}
}

// No index, an index that cannot be read, and a child id that is not a UUID.
func TestDeleteWhenTheIndexFails(t *testing.T) {
	// A missing index is no evidence that there are no
	// children: a child left behind is stated.
	t.Run("no index", func(t *testing.T) {
		h, root := agyRoot(t)
		writeConversation(t, root, parent)
		writeConversation(t, root, child)
		note, err := Plugin{}.DeleteSession(context.Background(), harness.Launch{}, home(h), parent)
		if err != nil || note != "child conversations, if any, stay: agy's index is not there" || exists(root, "conversations/"+parent+".db") || !exists(root, "conversations/"+child+".db") {
			t.Fatalf("%q %v", note, err)
		}
	})
	t.Run("unreadable index", func(t *testing.T) {
		h, root := agyRoot(t)
		writeConversation(t, root, parent)
		writeConversation(t, root, child)
		write(t, root, indexFile, 64) // not a database
		note, err := Plugin{}.DeleteSession(context.Background(), harness.Launch{}, home(h), parent)
		if err != nil || !strings.Contains(note, "child conversations stay") || exists(root, "conversations/"+parent+".db") || !exists(root, "conversations/"+child+".db") {
			t.Fatalf("%q %v", note, err)
		}
	})
	t.Run("index is a link", func(t *testing.T) {
		h, root := agyRoot(t)
		writeConversation(t, root, parent)
		elsewhere := t.TempDir()
		db := makeIndex(t, elsewhere, [][2]string{{child, parent}})
		db.Close()
		if err := os.Symlink(filepath.Join(elsewhere, indexFile), filepath.Join(root, indexFile)); err != nil {
			t.Fatal(err)
		}
		note, err := Plugin{}.DeleteSession(context.Background(), harness.Launch{}, home(h), parent)
		if err != nil || !strings.Contains(note, "not a regular file") {
			t.Fatalf("%q %v", note, err)
		}
	})
	t.Run("a child id that is not a uuid", func(t *testing.T) {
		h, root := agyRoot(t)
		writeConversation(t, root, parent)
		writeConversation(t, root, child)
		db := makeIndex(t, root, [][2]string{{child, parent}, {"../escape", parent}})
		defer db.Close()
		note, err := Plugin{}.DeleteSession(context.Background(), harness.Launch{}, home(h), parent)
		if err != nil || note != "1 child conversations stay: their ids are not agy conversation ids" || exists(root, "conversations/"+child+".db") {
			t.Fatalf("%q %v", note, err)
		}
	})
	t.Run("a cycle in the index", func(t *testing.T) {
		h, root := agyRoot(t)
		writeConversation(t, root, parent)
		writeConversation(t, root, child)
		db := makeIndex(t, root, [][2]string{{child, parent}, {parent, child}})
		defer db.Close()
		if note, err := (Plugin{}).DeleteSession(context.Background(), harness.Launch{}, home(h), parent); err != nil || note != "" || exists(root, "conversations/"+child+".db") {
			t.Fatalf("%q %v", note, err)
		}
	})
}

func TestDeleteBoundsTheChildren(t *testing.T) {
	_, root := agyRoot(t)
	writeConversation(t, root, parent)
	var rows [][2]string
	for i := range maxChildren + 3 {
		rows = append(rows, [2]string{fmt.Sprintf("00000000-0000-4000-8000-%012d", i), parent})
	}
	db := makeIndex(t, root, rows)
	defer db.Close()
	ix, err := openIndex(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.close()
	kids, note, err := ix.descendants(context.Background(), parent)
	if err != nil || len(kids) != maxChildren || !strings.Contains(note, "the rest stay") {
		t.Fatalf("%d %q %v", len(kids), note, err)
	}
}

func TestDeleteRefusals(t *testing.T) {
	h, root := agyRoot(t)
	writeConversation(t, root, parent)
	gem := t.TempDir()
	data := filepath.Join(gem, "antigravity-cli")
	writeConversation(t, data, parent)
	writeConversation(t, gem, parent) // the level above agy's directory: never touched
	l := harness.Launch{Config: map[string]any{GeminiDirKey: gem}}
	if got := (Plugin{}).SessionBytes(l, func(string) string { return h }, []string{parent}); got[parent] != 10 {
		t.Fatalf("geminiDir sizes: %v", got)
	}
	if note, err := (Plugin{}).DeleteSession(context.Background(), l, home(h), parent); err != nil || !strings.Contains(note, "index is not there") || exists(data, "conversations/"+parent+".db") || !exists(gem, "conversations/"+parent+".db") || !exists(root, "conversations/"+parent+".db") {
		t.Fatalf("geminiDir: %q %v", note, err)
	}
	if dataDir(l, func(string) string { return h }) != data || dataDir(harness.Launch{}, func(string) string { return h }) != root {
		t.Fatal("dataDir")
	}
	for name, c := range map[string]struct {
		env []string
		id  string
	}{
		"bad id":        {home(h), "../" + parent},
		"no home":       {nil, parent},
		"relative home": {[]string{"HOME=rel"}, parent},
	} {
		if _, err := (Plugin{}).DeleteSession(context.Background(), harness.Launch{}, c.env, c.id); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if !exists(root, "conversations/"+parent+".db") {
		t.Fatal("a refused delete removed files")
	}
}

// An id that is not a UUID sorts first in the index.
func TestDeleteCutCountsValidChildren(t *testing.T) {
	h, root := agyRoot(t)
	writeConversation(t, root, parent)
	rows := [][2]string{{"0-not-a-uuid", parent}}
	var last string
	for i := range maxChildren + 1 {
		last = fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		rows = append(rows, [2]string{last, parent})
	}
	writeConversation(t, root, last)
	db := makeIndex(t, root, rows)
	defer db.Close()
	note, err := Plugin{}.DeleteSession(context.Background(), harness.Launch{}, home(h), parent)
	if err != nil || !strings.Contains(note, "1 child conversations stay: their ids are not agy conversation ids") ||
		!strings.Contains(note, "stopped at its bound") || !exists(root, "conversations/"+last+".db") {
		t.Fatalf("%q %v", note, err)
	}
}

// The host's context allows more time than the plugin's deadline.
func TestDeleteIndexDeadline(t *testing.T) {
	old := indexTimeout
	indexTimeout = 300 * time.Millisecond
	t.Cleanup(func() { indexTimeout = old })
	h, root := agyRoot(t)
	writeConversation(t, root, parent)
	writeConversation(t, root, child)
	db, err := sql.Open("sqlite", filepath.Join(root, indexFile))
	if err != nil {
		t.Fatal(err)
	}
	// A view whose every read counts far past the deadline first.
	for _, q := range []string{`CREATE TABLE rows_ (conversation_id text, parent_conversation_id text)`,
		`INSERT INTO rows_ VALUES ('` + child + `', '` + parent + `')`,
		`CREATE VIEW conversation_summaries AS SELECT conversation_id, parent_conversation_id FROM rows_
		 WHERE (WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x < 200000000) SELECT max(x) FROM n) > 0`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	start := time.Now()
	note, err := Plugin{}.DeleteSession(ctx, harness.Launch{}, home(h), parent)
	if err != nil || !strings.Contains(note, "child conversations stay: agy's index could not be read") || !exists(root, "conversations/"+child+".db") || exists(root, "conversations/"+parent+".db") {
		t.Fatalf("%q %v", note, err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the lookup took %v", took)
	}
}

// A parent with none of its own files, then with its file back.
func TestAGYPurgeSizeMatchesKeptParent(t *testing.T) {
	h, root := agyRoot(t)
	write(t, root, "conversations/"+child+".db", 2<<20)
	db := makeIndex(t, root, [][2]string{{parent, ""}, {child, parent}})
	defer db.Close()
	getenv := func(k string) string { return map[string]string{"HOME": h}[k] }
	if got := (Plugin{}).SessionBytes(harness.Launch{}, getenv, []string{parent}); len(got) != 0 {
		t.Fatalf("size of a session the delete keeps = %v", got)
	}
	if _, err := (Plugin{}).DeleteSession(context.Background(), harness.Launch{}, home(h), parent); !errors.Is(err, harness.ErrNoSessionFiles) || !exists(root, "conversations/"+child+".db") {
		t.Fatalf("delete: %v", err)
	}
	write(t, root, "conversations/"+parent+".db", 3)
	if got := (Plugin{}).SessionBytes(harness.Launch{}, getenv, []string{parent}); got[parent] != 2<<20+3 {
		t.Fatalf("size with the parent = %v", got)
	}
	if _, err := (Plugin{}).DeleteSession(context.Background(), harness.Launch{}, home(h), parent); err != nil || exists(root, "conversations/"+child+".db") {
		t.Fatalf("delete with the parent: %v", err)
	}
}
