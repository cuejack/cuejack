package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// No host or harness runs in these tests: the journals are written with
// the host's journal writer, the ledgers with the store's writers.

// ctSession is a closed session of a context that asked for deletion, with
// a prepared host directory whose spec matches the recorded incarnation.
func ctSession(t *testing.T, s *task.Store, root string) (sessionID, dir string) {
	t.Helper()
	ctx := context.Background()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "synthetic", Key: "k", Profile: "fake", Cwd: "/synthetic", Brief: "fixture",
		Snapshot: &task.Snapshot{Config: json.RawMessage(`{"name":"fake"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := host.NewSpec(c.SessionID, "/synthetic", host.Profile{Name: "fake", Purpose: "fixture",
		Adapter: host.AdapterCommand{Command: []string{"/synthetic/never-run"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, spec.Incarnation); err != nil {
		t.Fatal(err)
	}
	if dir, err = host.Prepare(plugins, root, spec); err != nil {
		t.Fatal(err)
	}
	return c.SessionID, dir
}

// ctAppend appends and syncs records to a journal no host holds.
func ctAppend(t *testing.T, dir string, recs ...host.Record) {
	t.Helper()
	j, _, err := host.OpenJournal(filepath.Join(dir, host.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	for _, r := range recs {
		var data any
		if err := json.Unmarshal(r.Data, &data); err != nil {
			t.Fatal(err)
		}
		if _, err := j.Append(r.Type, 0, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Sync(); err != nil {
		t.Fatal(err)
	}
}

// ctRoot is a short state root: the host socket path has a bound.
func ctRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "cj-ct-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	return root
}

func ctRec(typ string, v any) host.Record {
	b, _ := json.Marshal(v)
	return host.Record{Type: typ, Data: b}
}

// ctCleanup reads the cleanup state and count of a session from the file.
func ctCleanup(t *testing.T, path, sessionID string) (string, *int) {
	t.Helper()
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var state string
	var tries *int
	if err := db.QueryRow(`SELECT cleanup,cleanup_tries FROM sessions WHERE id=?`, sessionID).Scan(&state, &tries); err != nil {
		t.Fatal(err)
	}
	return state, tries
}

func TestCleanupRetireEvidence(t *testing.T) {
	t.Parallel()
	created := ctRec(host.RecSessionCreated, map[string]string{"sessionId": "h-live"})
	closed := ctRec(host.RecClosed, map[string]string{})
	kept := ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptHarnessError})
	line := func(r host.Record, seq int64) []byte {
		r.Seq = seq
		b, _ := json.Marshal(r)
		return append(b, '\n')
	}
	for mode, journal := range map[string][]byte{
		"complete":           append(append(line(created, 1), line(closed, 2)...), line(kept, 3)...),
		"empty":              {},
		"cut-before-created": []byte(`{"seq":1,"type":"session_created"`),
		"cut-after-created":  append(line(created, 1), []byte(`{"seq":2`)...),
		"older-loaded":       append(append(line(ctRec(host.RecSessionLoaded, map[string]string{"sessionId": "h-live"}), 1), line(closed, 2)...), line(kept, 3)...),
		"cleanup-only":       append(line(closed, 1), line(kept, 2)...),
		"missing":            nil,
	} {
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
			// The ledger imported the whole journal through the import
			// path; the file now has only what the mode leaves.
			switch mode {
			case "older-loaded":
				ctAppend(t, dir, ctRec(host.RecSessionLoaded, map[string]string{"sessionId": "h-live"}), closed, kept)
			case "cleanup-only":
				ctAppend(t, dir, closed, kept)
			default:
				ctAppend(t, dir, created, closed, kept)
			}
			if err := importFileErr(ctx, plugins, s, sid, dir); err != nil {
				t.Fatal(err)
			}
			switch {
			case journal == nil:
				if err := os.Remove(filepath.Join(dir, host.JournalFile)); err != nil {
					t.Fatal(err)
				}
			case mode != "complete" && mode != "older-loaded" && mode != "cleanup-only":
				if err := os.WriteFile(filepath.Join(dir, host.JournalFile), journal, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if v, _ := s.Session(ctx, sid); v.HarnessSeen == nil || *v.HarnessSeen != task.HarnessSeenCreated {
				t.Fatalf("the ledger's imports recorded %v", v.HarnessSeen)
			}
			done, err := retireHost(ctx, plugins, s, root, sid)
			if _, stat := os.Stat(filepath.Join(dir, host.SpecFile)); !done || err != nil || stat != nil {
				t.Fatalf("done=%v error=%v spec: %v", done, err, stat)
			}
			unconfirmed, err := NewPurger(s, Options{Root: root, Plugins: plugins}).Unconfirmed(ctx)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "complete", "older-loaded", "cut-after-created":
				// cut-after-created: closed is cut off.
				if mode == "cut-after-created" && (len(unconfirmed) != 1 || unconfirmed[0].Evidence != "the journal is cut") {
					t.Fatalf("unconfirmed = %+v", unconfirmed)
				}
				if mode != "cut-after-created" && len(unconfirmed) != 0 {
					t.Fatalf("unconfirmed = %+v", unconfirmed)
				}
			default:
				want := map[string]string{"empty": "the journal is empty", "cut-before-created": "the journal is cut",
					"missing": "the journal is missing", "cleanup-only": EvidenceNoSessionID}[mode]
				if len(unconfirmed) != 1 || unconfirmed[0].Evidence != want || unconfirmed[0].Cleanup != task.CleanupKept {
					t.Fatalf("unconfirmed = %+v, want %q", unconfirmed, want)
				}
			}
		})
	}
}

// ctLostRetry is a pre-step-93 image: the close's deferral and
// one failed automatic try imported (cursor 4) and the session retired, the
// second try still owed.
func ctLostRetry(t *testing.T) (root, path, sid, dir string) {
	t.Helper()
	ctx := context.Background()
	root = ctRoot(t)
	path = filepath.Join(root, "ledger.db")
	s, err := task.Open(freshPath(t, path))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sid, dir = ctSession(t, s, root)
	ctAppend(t, dir, ctRec(host.RecSessionCreated, map[string]string{"sessionId": "h-live"}), ctRec(host.RecClosed, map[string]string{}),
		ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptDeferred}),
		ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptHarnessError, Error: "exit 1", Auto: true}))
	if err := importFileErr(ctx, plugins, s, sid, dir); err != nil {
		t.Fatal(err)
	}
	if err := s.Retire(ctx, sid); err != nil {
		t.Fatal(err)
	}
	return root, path, sid, dir
}

func TestCleanupUpgradePreservesRetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, path, sid, _ := ctLostRetry(t)
	testenv.UnknownCleanup(t, path)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if state, tries := ctCleanup(t, path, sid); state != task.CleanupKept || tries != nil {
		t.Fatalf("as an older Cuejack left it: %s/%v", state, tries)
	}
	d := &driver{store: s, opt: Options{Root: root, Plugins: plugins}, kicks: make(chan struct{}, 1)}
	d.requeue(ctx)
	state, tries := ctCleanup(t, path, sid)
	if state != task.CleanupPending || tries == nil || *tries != 1 || len(d.deletes) != 1 {
		t.Fatalf("after the start: %s/%v, queued %d", state, tries, len(d.deletes))
	}
}

func TestCleanupUpgradeKeepsTheBudget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, path, sid, dir := ctLostRetry(t)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Unretire(ctx, sid); err != nil {
		t.Fatal(err)
	}
	s.Close()
	ctAppend(t, dir, ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptInterrupted, Auto: true}))
	testenv.UnknownCleanup(t, path)
	if s, err = task.Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := retireHost(ctx, plugins, s, root, sid); err != nil {
		t.Fatal(err)
	}
	if state, tries := ctCleanup(t, path, sid); state != task.CleanupPending || tries == nil || *tries != 1 {
		t.Fatalf("after the import: %s/%v", state, tries)
	}
	ctAppend(t, dir, ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptHarnessError, Error: "exit 1", Auto: true}))
	if _, err := retireHost(ctx, plugins, s, root, sid); err != nil {
		t.Fatal(err)
	}
	d := &driver{store: s, opt: Options{Root: root, Plugins: plugins}, kicks: make(chan struct{}, 1)}
	d.requeue(ctx)
	if state, tries := ctCleanup(t, path, sid); state != task.CleanupKept || tries == nil || *tries != 2 || len(d.deletes) != 0 {
		t.Fatalf("journal has 2 ended automatic tries; ledger %s/%v, queued %d", state, tries, len(d.deletes))
	}
}

func TestCleanupUpgradeWithoutTheJournal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, path, sid, dir := ctLostRetry(t)
	testenv.UnknownCleanup(t, path)
	if err := os.Remove(filepath.Join(dir, host.JournalFile)); err != nil {
		t.Fatal(err)
	}
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d := &driver{store: s, opt: Options{Root: root, Plugins: plugins}, kicks: make(chan struct{}, 1)}
	d.requeue(ctx)
	if state, tries := ctCleanup(t, path, sid); state != task.CleanupKept || tries != nil || len(d.deletes) != 0 {
		t.Fatalf("%s/%v, queued %d", state, tries, len(d.deletes))
	}
	u, err := NewPurger(s, Options{Root: root, Plugins: plugins}).Unconfirmed(ctx)
	if err != nil || len(u) != 1 || u[0].Evidence != "the journal is missing" {
		t.Fatalf("unconfirmed = %+v %v", u, err)
	}
}

func TestCleanupJournalImportCrash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := ctRoot(t)
	path := filepath.Join(root, "ledger.db")
	s, err := task.Open(freshPath(t, path))
	if err != nil {
		t.Fatal(err)
	}
	sid, dir := ctSession(t, s, root)
	ctAppend(t, dir, ctRec(host.RecSessionCreated, map[string]string{"sessionId": "h-live"}), ctRec(host.RecClosed, map[string]string{}),
		ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptDeferred}))
	failed := ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptHarnessError, Error: "exit 1", Auto: true})
	retire := func(state string, want int) {
		t.Helper()
		if _, err := retireHost(ctx, plugins, s, root, sid); err != nil {
			t.Fatal(err)
		}
		if got, tries := ctCleanup(t, path, sid); got != state || tries == nil || *tries != want {
			t.Fatalf("%s/%v, want %s/%d", got, tries, state, want)
		}
	}
	retire(task.CleanupPending, 0)
	if err := s.Unretire(ctx, sid); err != nil {
		t.Fatal(err)
	}
	ctAppend(t, dir, failed)
	s.Close() // the crash: record 4 is durable, the ledger is at 3
	if s, err = task.Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	retire(task.CleanupPending, 1)
	retire(task.CleanupPending, 1)
	ctAppend(t, dir, ctRec(host.RecSessionKept, host.SessionCleanup{SessionID: "h-live", Reason: host.KeptInterrupted, Auto: true}))
	retire(task.CleanupPending, 1)
	ctAppend(t, dir, failed)
	retire(task.CleanupKept, 2)
	d := &driver{store: s, opt: Options{Root: root, Plugins: plugins}, kicks: make(chan struct{}, 1)}
	d.requeue(ctx)
	if _, err := os.Stat(dir); len(d.deletes) != 0 || err != nil {
		t.Fatalf("queued %d, directory: %v", len(d.deletes), err)
	}
}
