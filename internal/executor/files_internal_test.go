package executor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A crash or a failed write at each step of a report's import with files:
// before the commit the spool stays and the next import takes it again;
// between the commit and the spool's removal, the host's next hello names
// the imported files and the driver removes them; the page never imports
// twice.
func TestCrashAtEachImportStep(t *testing.T) {
	ctx := context.Background()
	root, err := os.MkdirTemp("/tmp", "fi-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testenv.RemoveTree(root) })
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fs, err := files.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	s.SetFiles(fs)
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "fi", Profile: "fake", Cwd: "/work", Brief: "work"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err = s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "brief" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Seq: 1, At: at, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	dir, _ := host.Dir(root, c.SessionID)
	sp, err := files.WriteSpool(ctx, root, files.Quota, dir, "shot.png", []byte("\x89PNG\r\n\x1a\nfake"))
	if err != nil {
		t.Fatal(err)
	}
	page := func() []task.Observation {
		return []task.Observation{{Seq: 2, At: at, Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done",
			Files: spooledFiles([]files.Spooled{sp})}}}
	}
	// Crash before the commit: the import fails (a fenced cursor stands in
	// for any failure), nothing is recorded, the spool file stays.
	if err := importPage(ctx, s, dir, c.SessionID, 7, 8, page()); err == nil {
		t.Fatal("a fenced import passed")
	}
	if _, err := os.Stat(files.SpoolPath(dir, sp.ID)); err != nil {
		t.Fatalf("the spool file went before a commit: %v", err)
	}
	// The bytes that import stored have no row: the next sweep removes them,
	// and the spool file still has them.
	if n, err := fs.Collect(func() (map[string]bool, error) { return s.LiveFiles(ctx) }); err != nil || n != 1 {
		t.Fatalf("the sweep after a failed import removed %d %v", n, err)
	}
	// A write that fails while the path is made (a folder it cannot write
	// stands in for a full disk or an I/O error) is not a loss: the import
	// fails, the cursor and the spool file stay, no use is recorded; a
	// later import takes it. A ledger with no files folder waits the same
	// way, never marking the file missing.
	in := filepath.Join(fs.Root(), "in")
	if err := os.Chmod(in, 0o500); err != nil {
		t.Fatal(err)
	}
	err = importPage(ctx, s, dir, c.SessionID, 1, 2, page())
	os.Chmod(in, 0o700)
	if err == nil {
		t.Fatal("an import whose path failed passed")
	}
	if ses, _ := s.Session(ctx, c.SessionID); ses.JournalCursor != 1 {
		t.Fatalf("the cursor moved to %d after a failed path", ses.JournalCursor)
	}
	if uses, _ := s.Uses(ctx, task.OwnerReport, a.ID); len(uses[a.ID]) != 0 {
		t.Fatalf("a failed path recorded %+v", uses[a.ID])
	}
	if _, _, err := takeSpool(ctx, nil, dir, page()); !errors.Is(err, task.ErrNoFiles) {
		t.Fatalf("an import with no files folder: %v", err)
	}
	if _, err := os.Stat(files.SpoolPath(dir, sp.ID)); err != nil {
		t.Fatalf("the spool file went with a failed path: %v", err)
	}
	// Crash after the commit, before the removal.
	crashed := errors.New("crash")
	crashAfterImport = func([]string) { panic(crashed) }
	func() {
		defer func() {
			if r := recover(); r != crashed {
				t.Fatalf("recovered %v", r)
			}
		}()
		_ = importPage(ctx, s, dir, c.SessionID, 1, 2, page())
	}()
	crashAfterImport = nil
	uses, err := s.Uses(ctx, task.OwnerReport, a.ID)
	if err != nil || len(uses[a.ID]) != 1 || !uses[a.ID][0].Live() {
		t.Fatalf("uses = %+v %v", uses, err)
	}
	if _, err := os.Stat(files.SpoolPath(dir, sp.ID)); err != nil {
		t.Fatalf("the spool file went with the crash: %v", err)
	}
	// The page does not import twice.
	if err := importPage(ctx, s, dir, c.SessionID, 1, 2, page()); !errors.Is(err, task.ErrConflict) {
		t.Fatalf("a repeat import: %v", err)
	}
	// The next hello names the file with its record's seq.
	ses, _ := s.Session(ctx, c.SessionID)
	dropImported(ctx, dir, map[string]int64{sp.ID: 2, "sp_000000000000000000000000": 3}, ses.JournalCursor)
	if _, err := os.Stat(files.SpoolPath(dir, sp.ID)); !os.IsNotExist(err) {
		t.Fatalf("the imported spool file stayed: %v", err)
	}
	// No hard links from the spool to the files folder (another volume): the
	// report is accepted already, so it imports and keeps its text, its file
	// recorded missing. Another failure of the link waits, as above.
	other, err := files.WriteSpool(ctx, root, files.Quota, dir, "late.txt", []byte("late"))
	if err != nil {
		t.Fatal(err)
	}
	linkless := func() []task.Observation {
		return []task.Observation{{Seq: 3, At: at, Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done",
			Files: spooledFiles([]files.Spooled{other})}}}
	}
	restore := files.FailLinksForTest(syscall.EIO)
	_, _, err = takeSpool(ctx, fs, dir, linkless())
	restore()
	if !errors.Is(err, syscall.EIO) {
		t.Fatalf("a link that failed: %v", err)
	}
	restore = files.FailLinksForTest(syscall.EXDEV)
	obs := linkless()
	_, release, err := takeSpool(ctx, fs, dir, obs)
	restore()
	release()
	if f := obs[0].Report.Files[0]; err != nil || f.Ended != task.EndedMissing || f.Path != "" {
		t.Fatalf("no hard links at an import: %+v %v", f, err)
	}
	// A file lost before the import is a use ended missing.
	lost := sp
	lost.ID = "sp_111111111111111111111111"
	b, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "fi2", Profile: "fake", Cwd: "/work", Brief: "work"})
	if err != nil {
		t.Fatal(err)
	}
	obs = []task.Observation{{Report: &task.ObservedReport{Files: spooledFiles([]files.Spooled{lost})}}}
	spool, release, err := takeSpool(ctx, fs, dir, obs)
	release()
	if err != nil || len(spool) != 1 || obs[0].Report.Files[0].Ended != task.EndedMissing {
		t.Fatalf("lost: %v %+v %v", spool, obs[0].Report.Files, err)
	}
	_ = b
}

// A stopped host sends no hello: when an import of its journal committed
// and stopped before the spool removal, the next pass over the journal
// (cursor at its end) clears its spool under the host's lock: the imported
// records' files, a file no record names (its bridge never called) and a
// write temporary.
func TestStoppedJournalClearsTheSpool(t *testing.T) {
	ctx := context.Background()
	root, err := os.MkdirTemp("/tmp", "fs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testenv.RemoveTree(root) })
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fs, err := files.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	s.SetFiles(fs)
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "fs", Profile: "fake", Cwd: "/work", Brief: "work"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err = s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "brief" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	dir, _ := host.Dir(root, c.SessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sp, err := files.WriteSpool(ctx, root, files.Quota, dir, "shot.png", []byte("\x89PNG\r\n\x1a\nfake"))
	if err != nil {
		t.Fatal(err)
	}
	loose, err := files.WriteSpool(ctx, root, files.Quota, dir, "loose.txt", []byte("loose"))
	if err != nil {
		t.Fatal(err)
	}
	temp := filepath.Join(dir, files.SpoolDir, ".w-1")
	if err := os.WriteFile(temp, []byte("part"), 0o600); err != nil {
		t.Fatal(err)
	}
	j, _, err := host.OpenJournal(filepath.Join(dir, host.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = j.Append(host.RecPromptIntent, 1, map[string]any{"attemptId": a.ID, "taskId": tk.ID})
	if err == nil {
		_, err = j.Append(host.RecReport, 1, map[string]any{"attemptId": a.ID,
			"report": host.Report{AttemptID: a.ID, Outcome: "succeeded", Summary: "done", Files: []files.Spooled{sp}}})
	}
	if err == nil {
		err = j.Sync()
	}
	j.Close()
	if err != nil {
		t.Fatal(err)
	}
	crashed := errors.New("crash")
	crashAfterImport = func([]string) { panic(crashed) }
	func() {
		defer func() {
			if r := recover(); r != crashed {
				t.Fatalf("recovered %v", r)
			}
		}()
		_ = importFileErr(ctx, plugins, s, c.SessionID, dir)
	}()
	crashAfterImport = nil
	if ses, _ := s.Session(ctx, c.SessionID); ses.JournalCursor != 2 {
		t.Fatalf("cursor %d, want the journal's end", ses.JournalCursor)
	}
	if _, err := os.Stat(files.SpoolPath(dir, sp.ID)); err != nil {
		t.Fatalf("the spool file went with the crash: %v", err)
	}
	if err := importFileErr(ctx, plugins, s, c.SessionID, dir); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{"imported": files.SpoolPath(dir, sp.ID), "unrecorded": files.SpoolPath(dir, loose.ID), "temporary": temp} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("the %s spool file of a stopped host stayed: %v", name, err)
		}
	}
}

// importFileErr is importFile's error alone, for tests that do not look at
// the spool.
func importFileErr(ctx context.Context, plugins *harness.Registry, store *task.Store, sessionID, dir string) error {
	_, err := importFile(ctx, plugins, store, sessionID, dir)
	return err
}

// Retirement carries the spool's keep decision: a session whose context
// asked for deletion and whose journal proves every import loses its whole
// directory, spool included; one whose journal ends in a torn line keeps
// its spool, so its directory is not removed.
func TestRetirementKeepsAKeptSpool(t *testing.T) {
	ctx := context.Background()
	for _, torn := range []bool{false, true} {
		root := ctRoot(t)
		s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		sid, dir := ctSession(t, s, root)
		ctAppend(t, dir, ctRec(host.RecSessionCreated, map[string]string{"sessionId": "h-1"}), ctRec(host.RecClosed, map[string]string{}),
			ctRec(host.RecSessionDeleted, host.SessionCleanup{SessionID: "h-1"}))
		if torn {
			f, err := os.OpenFile(filepath.Join(dir, host.JournalFile), os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			f.WriteString(`{"seq":4,"type":"report"`)
			f.Close()
		}
		id, _ := files.NewSpoolID()
		spool := files.SpoolPath(dir, id)
		if err := os.MkdirAll(filepath.Dir(spool), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(spool, []byte("acknowledged"), 0o400); err != nil {
			t.Fatal(err)
		}
		done, err := retireHost(ctx, plugins, s, root, sid)
		if !done || err != nil {
			t.Fatalf("torn %v: retire done=%v err=%v", torn, done, err)
		}
		_, dirErr := os.Stat(dir)
		_, spoolErr := os.Stat(spool)
		switch {
		case !torn && !os.IsNotExist(dirErr):
			t.Errorf("a fully imported session's directory stayed: %v", dirErr)
		case torn && spoolErr != nil:
			t.Errorf("a kept spool went with retirement: %v", spoolErr)
		}
	}
}

// A held followUp's files are checked when the driver first hands it over,
// and no more while its host holds it: a step runs at each change of a turn.
func TestFollowUpFilesAreCheckedOnce(t *testing.T) {
	ctx := context.Background()
	root := testenv.StateDir(t)
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fs, err := files.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	s.SetFiles(fs)
	o, hold, err := fs.Ingest(ctx, "a.txt", strings.NewReader("right"))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Release()
	if err := errors.Join(os.Chmod(o.Path, 0o600), os.WriteFile(o.Path, []byte("wrong"), 0o600)); err != nil {
		t.Fatal(err)
	}
	fu := func(id string) task.FollowUpControl {
		return task.FollowUpControl{Message: task.Message{ID: id}, Incarnation: "inc", Files: []task.FileUse{{ID: "fu_1", Name: "a.txt", SHA256: o.SHA256, Size: 5, Path: o.Path}}}
	}
	d := &driver{store: s, followUps: map[string]map[string]bool{"ses": {"inc held": true}}}
	list := []task.FollowUpControl{fu("held"), fu("new")}
	if err := d.handOverFollowUps(ctx, task.Session{ID: "ses"}, list); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(followUpText(list[0]), o.Path) || !strings.Contains(followUpText(list[1]), "- a.txt: removed (the file was lost or changed)") {
		t.Fatalf("held:\n%s\nnew:\n%s", followUpText(list[0]), followUpText(list[1]))
	}
}
