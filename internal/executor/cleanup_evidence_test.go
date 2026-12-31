package executor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// No host or harness runs in these tests; a synthetic script stands for the
// delete-only host.

// A journal file replaced by a shorter valid one: rotated away, or cut at a
// line end.
func TestShortValidJournalReplacementKeepsHistory(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"whole-control", "line-end-prefix", "rotated-with-short-valid-file"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			root := ctRoot(t)
			s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			sid, dir := ctSession(t, s, root)
			ctAppend(t, dir, ctRec(host.RecSessionCreated, map[string]string{"sessionId": "h-live"}), ctRec(host.RecClosed, map[string]string{}),
				ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptDeferred}),
				ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptError, Auto: true}),
				ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptError}))
			if err := importFileErr(ctx, plugins, s, sid, dir); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "rotated-with-short-valid-file":
				if err := os.Rename(filepath.Join(dir, host.JournalFile), filepath.Join(dir, host.JournalFile+".1")); err != nil {
					t.Fatal(err)
				}
				ctAppend(t, dir, ctRec(host.RecClosed, map[string]string{}), ctRec(host.RecSessionKept, host.SessionCleanup{Reason: host.KeptNoSession}))
			case "line-end-prefix":
				rs, _, err := host.ScanJournal(dir)
				if err != nil {
					t.Fatal(err)
				}
				var prefix []byte
				for _, r := range rs[:2] {
					b, _ := json.Marshal(r)
					prefix = append(append(prefix, b...), '\n')
				}
				if err := os.WriteFile(filepath.Join(dir, host.JournalFile), prefix, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			done, err := retireHost(ctx, plugins, s, root, sid)
			if _, stat := os.Stat(filepath.Join(dir, host.SpecFile)); !done || err != nil || stat != nil {
				t.Fatalf("retire done=%v err=%v spec: %v", done, err, stat)
			}
			if mode == "rotated-with-short-valid-file" {
				if _, err := os.Stat(filepath.Join(dir, host.JournalFile+".1")); err != nil {
					t.Fatal("the rotated journal went:", err)
				}
			}
		})
	}
}

// ctUnknown is a session an older Cuejack recorded: one failed automatic
// try imported, retired, the try count unknown.
func ctUnknown(t *testing.T) (root, path, sid, dir string) {
	t.Helper()
	root, path, sid, dir = ctLostRetry(t)
	testenv.UnknownCleanup(t, path)
	return root, path, sid, dir
}

// A journal shorter than the ledger's cursor, and a host directory that is
// gone.
func TestUnknownTryCountIsVisible(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{"short": EvidenceShort, "gone": EvidenceDirGone} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			root, path, sid, dir := ctUnknown(t)
			if mode == "gone" {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			} else {
				rs, _, err := host.ScanJournal(dir)
				if err != nil {
					t.Fatal(err)
				}
				var prefix []byte
				for _, r := range rs[:2] {
					b, _ := json.Marshal(r)
					prefix = append(append(prefix, b...), '\n')
				}
				if err := os.WriteFile(filepath.Join(dir, host.JournalFile), prefix, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s, err := task.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			d := &driver{store: s, opt: Options{Root: root, Plugins: plugins}, kicks: make(chan struct{}, 1)}
			d.requeue(ctx)
			p := NewPurger(s, Options{Root: root, Plugins: plugins})
			normal, err := p.Candidates(ctx)
			if err != nil {
				t.Fatal(err)
			}
			unknown, err := p.Unconfirmed(ctx)
			if err != nil {
				t.Fatal(err)
			}
			v, _ := s.Session(ctx, sid)
			if v.CleanupTries != nil || len(d.deletes) != 0 || len(normal) != 0 {
				t.Fatalf("count %v, queued %d, candidates %d", v.CleanupTries, len(d.deletes), len(normal))
			}
			if len(unknown) != 1 || unknown[0].SessionID != sid || unknown[0].Evidence != want {
				t.Fatalf("unconfirmed = %+v, want %q", unknown, want)
			}
		})
	}
}

func TestAutoPurgeOfUnknownTryCountRefuses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, path, sid, _ := ctUnknown(t)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	before, _ := s.Session(ctx, sid)
	marker := filepath.Join(root, "auto-invoked")
	bin := filepath.Join(root, "auto-probe")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n: > '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = NewPurger(s, Options{Root: root, Plugins: plugins, Binary: bin}).purge(ctx, sid, host.DeleteOptions{Auto: true})
	if !errors.Is(err, ErrNotPending) {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("an unknown count ran a child:", err)
	}
	after, _ := s.Session(ctx, sid)
	if after.CleanupTries != nil || after.Retired != before.Retired || after.JournalCursor != before.JournalCursor {
		t.Fatalf("the refusal changed state: %+v", after)
	}
}

// A session whose journal is missing, empty or cut, or whose spec is
// missing; a complete one runs the owner's purge.
func TestUnconfirmedPurgeRefuses(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"missing", "empty", "cut", "spec-missing", "complete"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			root := ctRoot(t)
			s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			sid, dir := ctSession(t, s, root)
			ctAppend(t, dir, ctRec(host.RecSessionCreated, map[string]string{"sessionId": "h-live"}), ctRec(host.RecClosed, map[string]string{}),
				ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptError}))
			if err := importFileErr(ctx, plugins, s, sid, dir); err != nil {
				t.Fatal(err)
			}
			if err := s.Retire(ctx, sid); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "missing":
				err = os.Remove(filepath.Join(dir, host.JournalFile))
			case "empty":
				err = os.WriteFile(filepath.Join(dir, host.JournalFile), nil, 0o600)
			case "cut":
				err = os.WriteFile(filepath.Join(dir, host.JournalFile), []byte(`{"seq":1`), 0o600)
			case "spec-missing":
				err = os.Remove(filepath.Join(dir, host.SpecFile))
			}
			if err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(root, "invoked")
			bin := filepath.Join(root, "synthetic-delete")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n: > '"+marker+"'\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			p := NewPurger(s, Options{Root: root, Plugins: plugins, Binary: bin})
			unknown, err := p.Unconfirmed(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.Purge(ctx, sid, false)
			_, stat := os.Stat(marker)
			if mode == "complete" {
				if err != nil || stat != nil || len(unknown) != 0 {
					t.Fatal("the owner's purge did not run its synthetic worker:", err, stat, unknown)
				}
				return
			}
			if !errors.Is(err, ErrNotCandidate) || !os.IsNotExist(stat) || len(unknown) != 1 || unknown[0].Evidence == "" {
				t.Fatal(mode, err, stat, unknown)
			}
			if _, err := p.purge(ctx, sid, host.DeleteOptions{Auto: true}); !errors.Is(err, ErrNotCandidate) {
				t.Fatal(err)
			}
		})
	}
}

// ctMissingSpecClose imports a real session_created record, closes the
// context as the owner does, and lets the driver's launch find no spec (it
// is kept aside under a recovery name, as after an interrupted backup).
func ctMissingSpecClose(t *testing.T, s *task.Store, root string) (sid, dir string) {
	t.Helper()
	ctx := context.Background()
	sid, dir = ctSession(t, s, root)
	ctAppend(t, dir, ctRec(host.RecSessionCreated, map[string]string{"sessionId": "h-live"}))
	if err := importFileErr(ctx, plugins, s, sid, dir); err != nil {
		t.Fatal(err)
	}
	v, _ := s.Session(ctx, sid)
	tasks, _, err := s.List(ctx, task.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tasks {
		if _, err := s.Cancel(ctx, task.CancelRequest{TaskID: tk.ID, Reason: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CloseContext(ctx, "", v.ContextID); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, host.SpecFile), filepath.Join(dir, "spec.recovery")); err != nil {
		t.Fatal(err)
	}
	v, _ = s.Session(ctx, sid)
	d := &driver{store: s, opt: Options{Root: root, Plugins: plugins}}
	if closed, err := d.launch(ctx, v, dir); err != nil || !closed {
		t.Fatalf("launch closed=%v error=%v", closed, err)
	}
	return sid, dir
}

// A missing spec at close; retirement keeps the directory with the restored
// spec.
func TestMissingSpecKeepsPositiveHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := ctRoot(t)
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sid, dir := ctMissingSpecClose(t, s, root)
	v, _ := s.Session(ctx, sid)
	if v.HarnessSeen == nil || *v.HarnessSeen != task.HarnessSeenCreated || v.CleanupDetail != task.NoHostSpec {
		t.Fatalf("after the close: seen %v, detail %q", v.HarnessSeen, v.CleanupDetail)
	}
	if err := os.Rename(filepath.Join(dir, "spec.recovery"), filepath.Join(dir, host.SpecFile)); err != nil {
		t.Fatal(err)
	}
	done, err := retireHost(ctx, plugins, s, root, sid)
	if _, stat := os.Stat(filepath.Join(dir, host.SpecFile)); !done || err != nil || stat != nil {
		t.Fatalf("retire done=%v err=%v spec: %v", done, err, stat)
	}
}

// An older driver wrote the exact "no harness session was created" detail on
// that path after an imported creation. Such a row (cursor 1) is unknown:
// the journal that continues the history fills created, and the directory
// stays.
func TestOldNoSessionDetailKeepsPositiveHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := ctRoot(t)
	path := filepath.Join(root, "ledger.db")
	s, err := task.Open(freshPath(t, path))
	if err != nil {
		t.Fatal(err)
	}
	sid, dir := ctMissingSpecClose(t, s, root)
	s.Close()
	// What the older driver stored: kept with the exact old detail.
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET cleanup_detail=? WHERE id=?`, task.NoHarnessSession, sid); err != nil {
		t.Fatal(err)
	}
	db.Close()
	testenv.UnknownCleanup(t, path)
	if s, err = task.Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Session(ctx, sid); v.HarnessSeen != nil || v.CleanupTries != nil || v.JournalCursor != 1 {
		t.Fatalf("as the older driver left it: seen %v, count %v, cursor %d", v.HarnessSeen, v.CleanupTries, v.JournalCursor)
	}
	if err := os.Rename(filepath.Join(dir, "spec.recovery"), filepath.Join(dir, host.SpecFile)); err != nil {
		t.Fatal(err)
	}
	done, err := retireHost(ctx, plugins, s, root, sid)
	if _, stat := os.Stat(filepath.Join(dir, host.SpecFile)); !done || err != nil || stat != nil {
		t.Fatalf("retire done=%v err=%v spec: %v", done, err, stat)
	}
	if v, _ := s.Session(ctx, sid); v.HarnessSeen == nil || *v.HarnessSeen != task.HarnessSeenCreated {
		t.Fatalf("seen %v", v.HarnessSeen)
	}
}
