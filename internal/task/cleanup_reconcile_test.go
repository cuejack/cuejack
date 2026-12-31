package task

import (
	"errors"
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// Two stores reconcile and one imports the same session at once; one wins by
// the cursor fence, the others conflict, and the final state counts each ended
// try once.
func TestConcurrentCleanupReconcile(t *testing.T) {
	for i := 0; i < 24; i++ {
		path := freshPath(t)
		f := fixtureAt(t, path)
		other, err := Open(path)
		ctMust(t, err)
		sid := f.closedSession(t)
		failed := Observation{Kind: ObsCleanup, Cleanup: CleanupPending, AutoTry: true, Error: "synthetic failure"}
		ctMust(t, f.s.Import(f.ctx, sid, 1, 2, []Observation{failed}))
		_, err = f.s.write(`UPDATE sessions SET cleanup='kept',cleanup_tries=NULL WHERE id=?`, sid)
		ctMust(t, err)
		start := make(chan struct{})
		errs := make(chan error, 3)
		for _, writer := range []*Store{f.s, other} {
			go func() {
				<-start
				errs <- writer.ReconcileCleanup(f.ctx, sid, 2, []Observation{failed})
			}()
		}
		go func() {
			<-start
			errs <- f.s.Import(f.ctx, sid, 2, 3, []Observation{failed})
		}()
		close(start)
		for j := 0; j < 3; j++ {
			if err := <-errs; err != nil && !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
		}
		ctMust(t, other.Close())
		ctMust(t, f.s.ReconcileCleanup(f.ctx, sid, 3, []Observation{failed, failed}))
		v, err := f.s.Session(f.ctx, sid)
		ctMust(t, err)
		if v.Cleanup != CleanupKept || v.CleanupTries == nil || *v.CleanupTries != 2 {
			t.Fatal(v)
		}
		ctMust(t, f.s.ReconcileCleanup(f.ctx, sid, 2, nil))
		if v, _ = f.s.Session(f.ctx, sid); v.Cleanup != CleanupKept || *v.CleanupTries != 2 {
			t.Fatal("a known count changed", v)
		}
	}
}

func TestCleanupReconcileInvalidRollsBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sid := f.closedSession(t)
	_, err := f.s.write(`UPDATE sessions SET cleanup='kept',cleanup_detail='saved',cleanup_tries=NULL WHERE id=?`, sid)
	ctMust(t, err)
	err = f.s.ReconcileCleanup(f.ctx, sid, 1, []Observation{{Kind: ObsCleanup, Cleanup: CleanupPending, AutoTry: true}, {Kind: ObsCleanup, Cleanup: "invalid"}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	v, err := f.s.Session(f.ctx, sid)
	ctMust(t, err)
	if v.Cleanup != "kept" || v.CleanupDetail != "saved" || v.CleanupTries != nil || v.JournalCursor != 1 {
		t.Fatal(v)
	}
}

func TestHarnessSeenFromImports(t *testing.T) {
	t.Parallel()
	seen := func(f *fixture, sid string) string {
		v, err := f.s.Session(f.ctx, sid)
		ctMust(t, err)
		if v.HarnessSeen == nil {
			return "NULL"
		}
		return "'" + *v.HarnessSeen + "'"
	}
	open := func(f *fixture) string {
		no := false
		tk, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "o", Key: "k", Profile: "fake", Cwd: "/w", Brief: "b",
			Snapshot: &Snapshot{Config: []byte(`{"name":"fake"}`)}, KeepSession: &no})
		ctMust(t, err)
		c, _ := f.s.Context(f.ctx, tk.ContextID)
		return c.SessionID
	}
	created := Observation{Kind: ObsConfig, HarnessSession: true}
	closed := Observation{Kind: ObsClosed}

	f := newFixture(t)
	sid := open(f)
	if got := seen(f, sid); got != "''" {
		t.Fatalf("new: %s", got)
	}
	ctMust(t, f.s.Import(f.ctx, sid, 0, 2, []Observation{created, closed}))
	if got := seen(f, sid); got != "'created'" {
		t.Fatalf("created then closed: %s", got)
	}

	f = newFixture(t)
	sid = open(f)
	ctMust(t, f.s.Import(f.ctx, sid, 0, 2, []Observation{closed, {Kind: ObsCleanup, Cleanup: CleanupKept, Error: "no harness session was created"}}))
	if got := seen(f, sid); got != "'none'" {
		t.Fatalf("closed without a session: %s", got)
	}
	// A cleanup record that names the session is a record of it.
	ctMust(t, f.s.Import(f.ctx, sid, 2, 3, []Observation{{Kind: ObsCleanup, Cleanup: CleanupKept, HarnessSession: true}}))
	if got := seen(f, sid); got != "'created'" {
		t.Fatalf("a cleanup record with an id: %s", got)
	}

	// A row whose imported records an older Cuejack did not keep: unknown.
	unknown := func() (*fixture, string) {
		path := freshPath(t)
		f := fixtureAt(t, path)
		sid := open(f)
		ctMust(t, f.s.Import(f.ctx, sid, 0, 3, nil))
		testenv.UnknownCleanup(t, path)
		return f, sid
	}
	f, sid = unknown()
	s := f.s
	if got := seen(f, sid); got != "NULL" {
		t.Fatalf("imported by an older Cuejack: %s", got)
	}
	if _, err := s.write(`UPDATE sessions SET harness_seen='created' WHERE id=?`, sid); err != nil {
		t.Fatal("NULL to created is forward:", err)
	}
	for _, back := range []string{"NULL", "''", "'none'"} {
		if _, err := s.write(`UPDATE sessions SET harness_seen=`+back+` WHERE id=?`, sid); err == nil {
			t.Fatalf("the ledger let created become %s", back)
		}
	}
	// An unknown row again, for the import below.
	f, sid = unknown()
	ctMust(t, f.s.Import(f.ctx, sid, 3, 4, []Observation{closed}))
	if got := seen(f, sid); got != "NULL" {
		t.Fatalf("closed after an unknown history: %s", got)
	}
	// The replay of the imported history is the only evidence; a value
	// cannot be passed.
	if err := f.s.ReconcileCleanup(f.ctx, sid, 3, []Observation{closed}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a moved cursor: %v", err)
	}
	ctMust(t, f.s.ReconcileCleanup(f.ctx, sid, 4, []Observation{closed}))
	if got := seen(f, sid); got != "'none'" {
		t.Fatalf("reconciled: %s", got)
	}
	ctMust(t, f.s.ReconcileCleanup(f.ctx, sid, 4, []Observation{created, closed}))
	if got := seen(f, sid); got != "'none'" {
		t.Fatalf("a known value changed: %s", got)
	}
	if err := f.s.ReconcileCleanup(f.ctx, sid, 4, []Observation{{Kind: ObsTurnEnd}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an observation that is no evidence: %v", err)
	}
	ctMust(t, f.s.Import(f.ctx, sid, 4, 5, []Observation{created}))
	if got := seen(f, sid); got != "'created'" {
		t.Fatalf("a later session record: %s", got)
	}
}

// Every production writer of harness_seen, and every close path that records a
// cleanup, run against a session whose imports saw the harness session: it
// stays created. The writers: the import (harnessFact, through every
// observation kind that carries the fact), ReconcileCleanup, the owner's close
// (closeContext), the driver's MarkClosed and MarkNeverStarted (a missing host
// spec), and any other UPDATE (the ledger's trigger).
func TestCreatedSurvivesEveryWriter(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	no := false
	tk, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "o", Key: "k", Profile: "fake", Cwd: "/w", Brief: "b",
		Snapshot: &Snapshot{Config: []byte(`{"name":"fake"}`)}, KeepSession: &no})
	ctMust(t, err)
	c, _ := f.s.Context(f.ctx, tk.ContextID)
	sid := c.SessionID
	_, err = f.s.SetIncarnation(f.ctx, sid, "inc")
	ctMust(t, err)
	cursor := int64(0)
	step := func(name string, run func() error) {
		t.Helper()
		if err := run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		v, err := f.s.Session(f.ctx, sid)
		ctMust(t, err)
		if v.HarnessSeen == nil || *v.HarnessSeen != HarnessSeenCreated {
			t.Fatalf("%s: harness_seen %v", name, v.HarnessSeen)
		}
	}
	importOne := func(o Observation) func() error {
		return func() error {
			cursor++
			return f.s.Import(f.ctx, sid, cursor-1, cursor, []Observation{o})
		}
	}
	step("import of a session record", importOne(Observation{Kind: ObsConfig, HarnessSession: true}))
	step("import of a config record", importOne(Observation{Kind: ObsConfig}))
	step("owner close", func() error {
		if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "o", TaskID: tk.ID, Reason: "done"}); err != nil {
			return err
		}
		_, err := f.s.CloseContext(f.ctx, "o", c.ID)
		return err
	})
	step("MarkNeverStarted (no host spec)", func() error { return f.s.MarkNeverStarted(f.ctx, sid) })
	step("MarkClosed", func() error { return f.s.MarkClosed(f.ctx, sid) })
	step("import of the closed record", importOne(Observation{Kind: ObsClosed}))
	step("import of a kept record without an id", importOne(Observation{Kind: ObsCleanup, Cleanup: CleanupKept, Error: NoHarnessSession}))
	step("import of a deleted record", importOne(Observation{Kind: ObsCleanup, Cleanup: CleanupDeleted}))
	step("reconcile of a closed-only history", func() error {
		return f.s.ReconcileCleanup(f.ctx, sid, cursor, []Observation{{Kind: ObsClosed}})
	})
	for _, back := range []string{"NULL", "''", "'none'"} {
		if _, err := f.s.write(`UPDATE sessions SET harness_seen=`+back+` WHERE id=?`, sid); err == nil {
			t.Fatalf("an UPDATE moved created to %s", back)
		}
	}
}
