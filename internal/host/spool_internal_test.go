package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/files"
)

// imageBlocks gives the images among a prompt's files natively: png,
// jpeg, gif or webp of at most 3 MiB, in order, until 8 MiB, and reads
// only the daemon's files under <state>/files/in; one an agent changed is
// not given.
func TestImageBlocksCaps(t *testing.T) {
	root := t.TempDir()
	h := &Host{plugins: plugins, dir: filepath.Join(root, "hosts", "s1")}
	in := filepath.Join(root, files.Dir, "in", strings.Repeat("a", 64))
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	png := func(name string, n int) PromptFile {
		data := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, n-8)...)
		p := filepath.Join(in, name)
		if err := os.WriteFile(p, data, 0o400); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		return PromptFile{Path: p, Name: name, Media: "image/png", Size: int64(n), SHA256: hex.EncodeToString(sum[:])}
	}
	outside := filepath.Join(root, "agent.png")
	os.WriteFile(outside, []byte("\x89PNG\r\n\x1a\nxx"), 0o600)
	text := filepath.Join(in, "notes.txt")
	os.WriteFile(text, []byte("notes"), 0o400)
	changed := png("changed.png", 50)
	changed.SHA256 = strings.Repeat("b", 64)
	list := []PromptFile{
		changed,
		png("small.png", 100),
		png("big.png", files.MaxImageBytes+1),
		{Path: outside, Name: "agent.png", Media: "image/png", Size: 10},
		{Path: filepath.Join(in, "..", "..", "..", "agent.png"), Name: "up.png", Media: "image/png", Size: 10},
		{Path: text, Name: "notes.txt", Media: "text/plain", Size: 5},
		png("one.png", files.MaxImageBytes),
		png("two.png", files.MaxImageBytes),
		png("three.png", files.MaxImageBytes),
	}
	blocks, names := h.imageBlocks(list)
	if len(blocks) != 3 || names[0] != "small.png" || names[1] != "one.png" || names[2] != "two.png" {
		t.Fatalf("images = %v", names)
	}
	if blocks[0].Type != "image" || blocks[0].MimeType != "image/png" || blocks[0].Data == "" {
		t.Fatalf("block = %+v", blocks[0])
	}
	if acp.ImageSupported([]byte(`{"agentCapabilities":{"promptCapabilities":{"image":false}}}`)) ||
		!acp.ImageSupported([]byte(`{"agentCapabilities":{"promptCapabilities":{"image":true}}}`)) {
		t.Fatal("ImageSupported")
	}
}

// A write that stopped before its rename leaves a temporary that the next
// sweep removes, at start or later, with the stale files no record names;
// a file a record names stays. The reaper sweeps with no spool call.
func TestSpoolSweepRemovesTempsAndReaps(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		p := filepath.Join(dir, files.SpoolDir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("abc"), 0o400); err != nil {
			t.Fatal(err)
		}
		return p
	}
	named, _ := files.NewSpoolID()
	loose, _ := files.NewSpoolID()
	write(named)
	write(loose)
	write(".w-123")
	h := &Host{plugins: plugins, dir: dir, st: &State{Spooled: map[string]int64{named: 4}}, done: make(chan struct{})}
	h.sweepSpoolLocked(0)
	if got := files.SpoolUsage(dir); got != 3 {
		t.Fatalf("after the start sweep the spool holds %d bytes, want the named file's 3", got)
	}
	if _, err := os.Stat(files.SpoolPath(dir, named)); err != nil {
		t.Fatalf("the named file: %v", err)
	}
	// The reaper removes a stale file and a temporary with no spool call.
	old := time.Now().Add(-2 * spoolStale)
	for _, p := range []string{write(loose), write(".w-456")} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	reaped := make(chan struct{})
	go func() {
		h.reapSpool(10 * time.Millisecond)
		close(reaped)
	}()
	defer func() {
		close(h.done)
		<-reaped // joined: nothing of the reaper runs after the test
	}()
	deadline := time.Now().Add(5 * time.Second)
	for files.SpoolUsage(dir) != 3 {
		if time.Now().After(deadline) {
			t.Fatalf("the reaper left %d bytes", files.SpoolUsage(dir))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A spool write counts the whole Mac: the files folder and every host's
// spool. One over the quota is refused, so a host never acknowledges
// bytes this Mac has no room for.
func TestSpoolChecksTheMacQuota(t *testing.T) {
	state := t.TempDir()
	other := filepath.Join(state, "hosts", "s0", files.SpoolDir)
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "sp_x"), []byte("12345"), 0o400); err != nil {
		t.Fatal(err)
	}
	h := &Host{plugins: plugins, dir: filepath.Join(state, "hosts", "s1"), spec: Spec{Incarnation: "inc"}, st: &State{}, quota: 8}
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, rerr := h.spool(SpoolParams{Incarnation: "inc", Name: "a.txt", Data: []byte("abcd")}); rerr == nil || !strings.Contains(rerr.Message, "1 GiB") {
		t.Fatalf("a spool write over the Mac's quota: %v", rerr)
	}
	if _, rerr := h.spool(SpoolParams{Incarnation: "inc", Name: "a.txt", Data: []byte("abc")}); rerr != nil {
		t.Fatalf("a spool write within it: %v", rerr)
	}
}

// A stopped host's spool is cleared only on full evidence: a journal that
// reads complete with exactly the records imported. A grown, shorter,
// cut (also at its first line) or missing journal keeps every file.
func TestClearStoppedSpoolNeedsFullEvidence(t *testing.T) {
	ctx := context.Background()
	setup := func(lines int) (dir, file string) {
		dir = filepath.Join(t.TempDir(), "hosts", "s1")
		spool := filepath.Join(dir, files.SpoolDir)
		if err := os.MkdirAll(spool, 0o700); err != nil {
			t.Fatal(err)
		}
		id, _ := files.NewSpoolID()
		file = filepath.Join(spool, id)
		if err := os.WriteFile(file, []byte("abc"), 0o400); err != nil {
			t.Fatal(err)
		}
		if lines == 0 {
			return dir, file
		}
		j, _, err := OpenJournal(filepath.Join(dir, JournalFile))
		if err != nil {
			t.Fatal(err)
		}
		for range lines {
			if _, err := j.Append(RecIdle, 1, map[string]any{}); err != nil {
				t.Fatal(err)
			}
		}
		if err := j.Sync(); err != nil {
			t.Fatal(err)
		}
		j.Close()
		return dir, file
	}
	for name, c := range map[string]struct {
		lines    int
		imported int64
		damage   bool
	}{
		"grown":      {2, 1, false},
		"shorter":    {1, 2, false},
		"missing":    {0, 0, false},
		"first line": {2, 0, true},
	} {
		dir, file := setup(c.lines)
		if c.damage {
			path := filepath.Join(dir, JournalFile)
			b, _ := os.ReadFile(path)
			b[0] = '#'
			if err := os.WriteFile(path, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := ClearStoppedSpool(ctx, dir, c.imported); !errors.Is(err, ErrSpoolKept) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("%s: the spool file went: %v", name, err)
		}
	}
	dir, file := setup(2)
	if err := ClearStoppedSpool(ctx, dir, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("a fully imported spool stayed: %v", err)
	}
}
