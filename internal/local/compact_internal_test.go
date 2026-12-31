package local

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// Serial: it patches compactDue and compactLimit.
func TestCompactAtStartOnceAndNotAgainAfterAFailure(t *testing.T) {
	dir := t.TempDir()
	s, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	marker := filepath.Join(dir, compactMarker)
	real, limit := compactDue, compactLimit
	defer func() { compactDue, compactLimit = real, limit }()
	run := func(c context.Context) string {
		var log bytes.Buffer
		compactAtStart(c, s, dir, &log)
		return log.String()
	}
	exists := func() bool { _, err := os.Stat(marker); return err == nil }

	// The real thresholds on a new ledger: nothing to do, nothing logged.
	if out := run(ctx); out != "" || exists() {
		t.Fatalf("a new ledger: %q, marker %v", out, exists())
	}
	// A compact that fails (it passes its limit): one line, the marker stays.
	compactDue = func(task.LedgerSpace) bool { return true }
	compactLimit = time.Nanosecond
	out := run(ctx)
	compactLimit = limit
	if !strings.Contains(out, "start compact: failed") || !strings.Contains(out, "not tried again") || strings.Count(out, "\n") != 1 || !exists() {
		t.Fatalf("a failed compact: %q, marker %v", out, exists())
	}
	// The next start does not try again, and says so.
	before, err := s.Space(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if out := run(ctx); !strings.Contains(out, "not tried: the compact of an earlier start did not end") || strings.Count(out, "\n") != 1 || !exists() {
		t.Fatalf("the start after a failed compact: %q, marker %v", out, exists())
	}
	if after, _ := s.Space(ctx); after != before {
		t.Fatalf("the ledger changed: %+v -> %+v", before, after)
	}
	// The free pages are gone (the owner compacted): the marker goes.
	compactDue = func(task.LedgerSpace) bool { return false }
	if out := run(ctx); out != "" || exists() {
		t.Fatalf("after the free pages went: %q, marker %v", out, exists())
	}
	// Due and no marker: it compacts once and removes its marker.
	compactDue = func(task.LedgerSpace) bool { return true }
	if out := run(ctx); !strings.Contains(out, "start compact: the ledger went from") || strings.Count(out, "\n") != 1 || exists() {
		t.Fatalf("a compact: %q, marker %v", out, exists())
	}
}
