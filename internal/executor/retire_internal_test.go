package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

func TestHostDirectoryGoesOnlyAfterImport(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	closedSession := func(key string, keep bool) task.Session {
		tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: key, Profile: "fake", Cwd: "/work", Brief: "work",
			Snapshot: &task.Snapshot{Config: json.RawMessage(`{"name":"fake"}`), KeepSession: keep}})
		if err != nil {
			t.Fatal(err)
		}
		c, _ := s.Context(ctx, tk.ContextID)
		if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
			t.Fatal(err)
		}
		// Closed as a host journal's closed record closes it.
		if err := s.Import(ctx, c.SessionID, 0, 0, []task.Observation{{Kind: task.ObsClosed}}); err != nil {
			t.Fatal(err)
		}
		ses, _ := s.Session(ctx, c.SessionID)
		return ses
	}
	// journalData writes the journal of a stopped host; with created, the
	// adapter made the harness session h-1 first.
	journalData := func(id, last, data string, created bool) string {
		dir, _ := host.Dir(root, id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Format(time.RFC3339Nano)
		recs := []host.Record{{Type: host.RecClosed, Data: json.RawMessage(`{}`)}, {Type: last, Data: json.RawMessage(data)}}
		if created {
			recs = append([]host.Record{{Type: host.RecSessionCreated, Data: json.RawMessage(`{"sessionId":"h-1"}`)}}, recs...)
		}
		var b []byte
		for i, r := range recs {
			r.Seq, r.At = int64(i+1), at
			line, _ := json.Marshal(r)
			b = append(append(b, line...), '\n')
		}
		if err := os.WriteFile(filepath.Join(dir, host.JournalFile), b, 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	journal := func(id, last string) string {
		return journalData(id, last, `{"sessionId":"h-1","reason":"x"}`, true)
	}
	deleted := closedSession("a", false)
	dir := journal(deleted.ID, host.RecSessionDeleted)
	// While the host holds its lock nothing is imported or removed.
	f, err := os.OpenFile(filepath.Join(dir, "host.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if done, err := retireHost(ctx, plugins, s, root, deleted.ID); done || err != nil {
		t.Fatalf("retired while the host ran: %v %v", done, err)
	}
	if got, _ := s.Session(ctx, deleted.ID); got.Cleanup != "" || got.Retired {
		t.Fatalf("session = %+v", got)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("the directory went while its host ran")
	}
	f.Close()
	if done, err := retireHost(ctx, plugins, s, root, deleted.ID); !done || err != nil {
		t.Fatalf("retire = %v %v", done, err)
	}
	got, _ := s.Session(ctx, deleted.ID)
	if got.Cleanup != task.CleanupDeleted || got.JournalCursor != 3 || !got.Retired {
		t.Fatalf("session = %+v", got)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the deleted session's directory is still there: %v", err)
	}
	kept := closedSession("b", false)
	dir = journal(kept.ID, host.RecSessionKept)
	if done, err := retireHost(ctx, plugins, s, root, kept.ID); !done || err != nil {
		t.Fatalf("retire = %v %v", done, err)
	}
	if got, _ := s.Session(ctx, kept.ID); got.Cleanup != task.CleanupKept || got.CleanupDetail != "x" {
		t.Fatalf("session = %+v", got)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("the kept session lost its directory")
	}
	// A context that asked for deletion but never created a harness session
	// (canceled before its first turn) has nothing to keep: its directory
	// goes. One that keeps its session keeps the directory.
	for _, keep := range []bool{false, true} {
		ses := closedSession(fmt.Sprintf("noSession-%v", keep), keep)
		dir := journalData(ses.ID, host.RecSessionKept, fmt.Sprintf(`{"reason":%q}`, host.KeptNoSession), false)
		if done, err := retireHost(ctx, plugins, s, root, ses.ID); !done || err != nil {
			t.Fatalf("retire = %v %v", done, err)
		}
		got, _ := s.Session(ctx, ses.ID)
		if got.Cleanup != task.CleanupKept || got.CleanupDetail != host.KeptNoSession || !got.Retired {
			t.Fatalf("session = %+v", got)
		}
		_, err := os.Stat(dir)
		if gone := os.IsNotExist(err); gone == keep {
			t.Fatalf("keepSession %v: directory gone = %v (%v)", keep, gone, err)
		}
	}
	// A session whose host never ran has nothing to retire but its row.
	none := closedSession("c", false)
	if done, err := retireHost(ctx, plugins, s, root, none.ID); !done || err != nil {
		t.Fatalf("retire = %v %v", done, err)
	}
	if got, _ := s.Session(ctx, none.ID); !got.Retired {
		t.Fatal("not retired")
	}
}

// A closing session whose host journaled closed and exited before the
// driver imported it ends closed from the journal: its host is not started
// again (executor-cleanup.md, journalClosed).
func TestClosedJournalEndsAClosingSession(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "a", Profile: "fake", Cwd: "/work", Brief: "work",
		Snapshot: &task.Snapshot{Config: json.RawMessage(`{"name":"fake"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cancel(ctx, task.CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseContext(ctx, "orig", c.ID); err != nil {
		t.Fatal(err)
	}
	ses, _ := s.Session(ctx, c.SessionID)
	if ses.State != "closing" {
		t.Fatalf("session = %+v", ses)
	}
	// The host ran (its spec is there), journaled closed and exited: its
	// link is gone.
	dir, _ := host.Dir(root, ses.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, host.SpecFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	var b []byte
	for i, typ := range []string{host.RecAdapterReady, host.RecClosed} {
		line, _ := json.Marshal(host.Record{Seq: int64(i + 1), At: time.Now().UTC().Format(time.RFC3339Nano), Type: typ, Data: json.RawMessage(`{}`)})
		b = append(append(b, line...), '\n')
	}
	if err := os.WriteFile(filepath.Join(dir, host.JournalFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	// No binary is configured: a relaunch would fail the step.
	d := &driver{store: s, opt: Options{Root: root, Plugins: plugins}, busy: map[string]bool{}, errs: map[string]string{}, down: map[string]time.Time{}}
	if _, err := d.step(ctx, ses); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Session(ctx, ses.ID); got.State != "closed" {
		t.Fatalf("session = %+v", got)
	}
}

// A late timeline record after the close, a host that owns the directory,
// and a journal that cannot be read for the sync.
func TestRetirementImportsOnlyADurableJournal(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "k", Profile: "fake", Cwd: "/work", Brief: "work",
		Snapshot: &task.Snapshot{Config: json.RawMessage(`{"name":"fake"}`), KeepSession: true}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 0, []task.Observation{{Kind: task.ObsClosed}}); err != nil {
		t.Fatal(err)
	}
	dir, _ := host.Dir(root, c.SessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The close, then one activity that the host wrote while it waited
	// for its adapter and did not sync before it died.
	at := time.Now().UTC().Format(time.RFC3339Nano)
	var b []byte
	for i, typ := range []string{host.RecClosed, host.RecActivity} {
		line, _ := json.Marshal(host.Record{Seq: int64(i + 1), At: at, Type: typ, Data: json.RawMessage(`{"kind":"tool_call","title":"late"}`)})
		b = append(append(b, line...), '\n')
	}
	path := filepath.Join(dir, host.JournalFile)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	unmoved := func(what string) {
		t.Helper()
		if got, _ := s.Session(ctx, c.SessionID); got.JournalCursor != 0 || got.Retired {
			t.Fatalf("%s: cursor %d, retired %v", what, got.JournalCursor, got.Retired)
		}
	}
	// A host owns the directory at the moment of the file import.
	f, err := os.OpenFile(filepath.Join(dir, "host.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err := importFileErr(ctx, plugins, s, c.SessionID, dir); !errors.Is(err, host.ErrHostRunning) {
		t.Fatalf("file import while a host owns the directory: %v", err)
	}
	unmoved("a host owns the directory")
	f.Close()
	// The journal cannot be opened for its sync.
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if done, err := retireHost(ctx, plugins, s, root, c.SessionID); done || err == nil {
		t.Fatalf("retired with a journal that could not be made durable: %v %v", done, err)
	}
	unmoved("the journal cannot be made durable")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := retireHost(ctx, plugins, s, root, c.SessionID); !done || err != nil {
		t.Fatalf("retire = %v %v", done, err)
	}
	if got, _ := s.Session(ctx, c.SessionID); got.JournalCursor != 2 || !got.Retired {
		t.Fatalf("session = %+v", got)
	}
}

// For example a host that died between the write of `closed` and its sync,
// then a power cut after the ledger recorded the close.
func TestCloseIsLearnedOnlyFromADurableJournal(t *testing.T) {
	ctx := context.Background()
	// A short root: the host's socket path has a length limit.
	root, err := os.MkdirTemp("/tmp", "cj-close-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "a", Profile: "fake", Cwd: "/work", Brief: "work",
		Snapshot: &task.Snapshot{Config: json.RawMessage(`{"name":"fake"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cancel(ctx, task.CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseContext(ctx, "orig", c.ID); err != nil {
		t.Fatal(err)
	}
	ses, _ := s.Session(ctx, c.SessionID)
	spec, err := host.NewSpec(ses.ID, root, host.Profile{Name: "fake", Purpose: "fixture", Adapter: host.AdapterCommand{Command: []string{"/bin/false"}}})
	if err != nil {
		t.Fatal(err)
	}
	spec.Incarnation = "inc"
	dir, err := host.Prepare(plugins, root, spec)
	if err != nil {
		t.Fatal(err)
	}
	// The host synced its session, wrote `closed` and died before the
	// sync of it: a complete line that is not durable yet.
	j, _, err := host.OpenJournal(filepath.Join(dir, host.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append(host.RecSessionCreated, 0, map[string]any{"sessionId": "h-1"}); err != nil {
		t.Fatal(err)
	}
	if err := j.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append(host.RecClosed, 0, nil); err != nil {
		t.Fatal(err)
	}
	if j.Head() != 1 {
		t.Fatalf("the close is synced: head %d", j.Head())
	}
	j.Close()
	path := filepath.Join(dir, host.JournalFile)
	// No binary is configured: a relaunch would fail the step.
	d := &driver{store: s, opt: Options{Root: root, Plugins: plugins}, busy: map[string]bool{}, errs: map[string]string{}, down: map[string]time.Time{}}
	closing := func(what string) {
		t.Helper()
		if got, _ := s.Session(ctx, ses.ID); got.State != "closing" || got.JournalCursor != 0 {
			t.Fatalf("%s: session state %s, cursor %d", what, got.State, got.JournalCursor)
		}
	}

	// A host owns the directory: not gone. No close, no start, look again.
	f, err := os.OpenFile(filepath.Join(dir, "host.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if closed, err := journalClosed(dir); closed || !errors.Is(err, host.ErrHostRunning) {
		t.Fatalf("journalClosed while a host owns the directory = %v, %v", closed, err)
	}
	out, err := d.step(ctx, ses)
	if err != nil || !out.starting {
		t.Fatalf("step while a host owns the directory = %+v, %v (an error is a relaunch that was tried)", out, err)
	}
	closing("a host owns the directory")
	f.Close()

	// The journal cannot be opened for its sync: an error, tried again.
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if closed, err := journalClosed(dir); closed || err == nil {
		t.Fatalf("journalClosed with a journal that cannot be made durable = %v, %v", closed, err)
	}
	if _, err := d.step(ctx, ses); err == nil || !strings.Contains(err.Error(), "the journal of the stopped host") {
		t.Fatalf("step with a journal that cannot be made durable: %v", err)
	}
	closing("the journal cannot be made durable")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	// A directory that no host made, or that cannot exist (its parent is
	// a file), has no close, and no error: a start follows as before.
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, none := range []string{filepath.Join(root, "absent"), filepath.Join(root, "file", "ses")} {
		if closed, err := journalClosed(none); closed || err != nil {
			t.Fatalf("journalClosed(%s) = %v, %v", none, closed, err)
		}
	}

	// The close is durable by the read that reports it.
	if _, err := d.step(ctx, ses); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Session(ctx, ses.ID); got.State != "closed" {
		t.Fatalf("session = %+v", got)
	}
	// The journal a power cut leaves now is the whole file (the fenced
	// read synced it: TestStoppedJournalIsMadeDurableBeforeItsImport), so
	// the ledger's close has its record: the retirement imports it and a
	// purge finds the session.
	if done, err := retireHost(ctx, plugins, s, root, ses.ID); !done || err != nil {
		t.Fatalf("retire = %v %v", done, err)
	}
	facts, err := host.Inspect(dir)
	if err != nil || !facts.Closed {
		t.Fatalf("journal facts = %+v %v", facts, err)
	}
	if got, _ := s.Session(ctx, ses.ID); got.JournalCursor != 2 || !got.Retired {
		t.Fatalf("session = %+v", got)
	}
	candidates, err := NewPurger(s, Options{Root: root, Plugins: plugins}).Candidates(ctx)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("purge candidates = %d %v", len(candidates), err)
	}
}
