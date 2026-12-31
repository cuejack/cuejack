package task

import (
	"errors"
	"strings"
	"testing"
)

// A cleanup record sets the session's outcome, and a deleted session stays
// deleted. (Close asks for deletion end to end: executor cleanup_test.go.)
func TestCleanupImportAndCloseControl(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	no := false
	tk, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "o", Key: "k", Profile: "fake", Cwd: "/w", Brief: "b",
		Snapshot: &Snapshot{Config: []byte(`{"name":"fake"}`)}, KeepSession: &no})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := f.s.Context(f.ctx, tk.ContextID)
	if c.HarnessSession == nil || c.HarnessSession.Keep == nil || *c.HarnessSession.Keep {
		t.Fatalf("harness session = %+v", c.HarnessSession)
	}
	// The host journals closed before its cleanup record.
	if err := f.s.Import(f.ctx, c.SessionID, 0, 2, []Observation{{Kind: ObsClosed}, {Kind: ObsCleanup, Cleanup: CleanupDeleted},
		{Kind: ObsCleanup, Cleanup: CleanupKept, Error: "later"}}); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.s.Session(f.ctx, c.SessionID); s.Cleanup != CleanupDeleted {
		t.Fatalf("session = %+v", s)
	}
	if err := f.s.Import(f.ctx, c.SessionID, 2, 3, []Observation{{Kind: ObsCleanup, Cleanup: "gone"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown outcome: %v", err)
	}
}

func TestCleanupStateTransitions(t *testing.T) {
	t.Parallel()
	type step struct {
		o     Observation
		state string
		tries int
	}
	pending := Observation{Kind: ObsCleanup, Cleanup: CleanupPending, Error: "deferred"}
	failed := Observation{Kind: ObsCleanup, Cleanup: CleanupPending, AutoTry: true, Error: "failed"}
	stopped := Observation{Kind: ObsCleanup, Cleanup: CleanupPending, Error: "interrupted"}
	owner := Observation{Kind: ObsCleanup, Cleanup: CleanupKept, Error: "the owner's try failed"}
	deleted := Observation{Kind: ObsCleanup, Cleanup: CleanupDeleted, AutoTry: true}
	for name, steps := range map[string][]step{
		"tries used up":            {{pending, CleanupPending, 0}, {failed, CleanupPending, 1}, {stopped, CleanupPending, 1}, {failed, CleanupKept, 2}},
		"deleted on a retry":       {{pending, CleanupPending, 0}, {failed, CleanupPending, 1}, {deleted, CleanupDeleted, 2}, {owner, CleanupDeleted, 2}},
		"the owner's purge":        {{pending, CleanupPending, 0}, {owner, CleanupKept, 0}},
		"a purge after kept":       {{pending, CleanupPending, 0}, {failed, CleanupPending, 1}, {failed, CleanupKept, 2}, {deleted, CleanupDeleted, 3}},
		"kept as the context asks": {{Observation{Kind: ObsCleanup, Cleanup: CleanupKept, Error: "not asked"}, CleanupKept, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			sid := f.closedSession(t)
			for i, st := range steps {
				if err := f.s.Import(f.ctx, sid, int64(i+1), int64(i+2), []Observation{st.o}); err != nil {
					t.Fatal(err)
				}
				s, _ := f.s.Session(f.ctx, sid)
				var tries int
				f.s.db.QueryRow(`SELECT cleanup_tries FROM sessions WHERE id=?`, sid).Scan(&tries)
				if s.Cleanup != st.state || tries != st.tries || (s.Cleanup != CleanupDeleted && s.CleanupDetail != st.o.Error) {
					t.Fatalf("step %d: %q %q, %d tries; want %q, %d", i, s.Cleanup, s.CleanupDetail, tries, st.state, st.tries)
				}
			}
		})
	}
}

// closedSession is a closed session of a context that asked for deletion,
// its closed record imported (journal cursor 1).
func (f *fixture) closedSession(t *testing.T) string {
	t.Helper()
	no := false
	tk, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "o", Key: "k", Profile: "fake", Cwd: "/w", Brief: "b",
		Snapshot: &Snapshot{Config: []byte(`{"name":"fake"}`)}, KeepSession: &no})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := f.s.Context(f.ctx, tk.ContextID)
	if err := f.s.Import(f.ctx, c.SessionID, 0, 1, []Observation{{Kind: ObsClosed}}); err != nil {
		t.Fatal(err)
	}
	return c.SessionID
}

func TestCleanupChecksRefuseImpossibleRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "o", Key: "k", Profile: "fake", Cwd: "/w", Brief: "b",
		Snapshot: &Snapshot{Config: []byte(`{"name":"fake"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := f.s.Context(f.ctx, tk.ContextID)
	for _, q := range []string{
		`UPDATE sessions SET retired_at='2026-11-14T00:00:00Z' WHERE id=?`,
		`UPDATE sessions SET cleanup='kept' WHERE id=?`,
		`UPDATE sessions SET cleanup='pending' WHERE id=?`,
		`UPDATE sessions SET state='closed',closed_at='2026-11-14T00:00:00Z',cleanup='gone' WHERE id=?`,
		`UPDATE sessions SET cleanup_tries=-1 WHERE id=?`,
	} {
		if _, err := f.s.write(q, c.SessionID); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
			t.Errorf("%s: %v", q, err)
		}
	}
	if s, _ := f.s.Session(f.ctx, c.SessionID); s.State != "open" || s.Cleanup != "" || s.Retired {
		t.Fatalf("session = %+v", s)
	}
}

func TestReconcileCleanup(t *testing.T) {
	t.Parallel()
	deferred := Observation{Kind: ObsCleanup, Cleanup: CleanupPending, Error: "deferred"}
	failed := Observation{Kind: ObsCleanup, Cleanup: CleanupPending, AutoTry: true, Error: "failed"}
	stopped := Observation{Kind: ObsCleanup, Cleanup: CleanupPending, Error: "interrupted"}
	read := func(f *fixture, sid string) (string, *int) {
		s, err := f.s.Session(f.ctx, sid)
		if err != nil {
			t.Fatal(err)
		}
		return s.Cleanup, s.CleanupTries
	}
	unknown := func(f *fixture, sid string) {
		if _, err := f.s.write(`UPDATE sessions SET cleanup_tries=NULL WHERE id=?`, sid); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		records []Observation
		state   string
		tries   int
	}{
		"one failed try":     {[]Observation{deferred, failed}, CleanupPending, 1},
		"an interruption":    {[]Observation{deferred, failed, stopped}, CleanupPending, 1},
		"tries used up":      {[]Observation{deferred, failed, stopped, failed}, CleanupKept, 2},
		"no cleanup record":  {nil, CleanupKept, 0},
		"deleted on a retry": {[]Observation{deferred, failed, {Kind: ObsCleanup, Cleanup: CleanupDeleted, AutoTry: true}}, CleanupDeleted, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			sid := f.closedSession(t)
			// As an older Cuejack left it: kept, the count unknown.
			if err := f.s.Import(f.ctx, sid, 1, 2, []Observation{{Kind: ObsCleanup, Cleanup: CleanupKept, Error: "as an older Cuejack stored it"}}); err != nil {
				t.Fatal(err)
			}
			unknown(f, sid)
			if err := f.s.ReconcileCleanup(f.ctx, sid, 1, c.records); !errors.Is(err, ErrConflict) {
				t.Fatalf("a moved cursor: %v", err)
			}
			if err := f.s.ReconcileCleanup(f.ctx, sid, 2, c.records); err != nil {
				t.Fatal(err)
			}
			if state, tries := read(f, sid); state != c.state || tries == nil || *tries != c.tries {
				t.Fatalf("%s/%v, want %s/%d", state, tries, c.state, c.tries)
			}
			// A known count is not read again.
			if err := f.s.ReconcileCleanup(f.ctx, sid, 2, nil); err != nil {
				t.Fatal(err)
			}
			if state, tries := read(f, sid); state != c.state || *tries != c.tries {
				t.Fatalf("again: %s/%v", state, tries)
			}
		})
	}
	f := newFixture(t)
	sid := f.closedSession(t)
	unknown(f, sid)
	if err := f.s.Import(f.ctx, sid, 1, 2, []Observation{failed}); err != nil {
		t.Fatal(err)
	}
	if state, tries := read(f, sid); state != CleanupPending || tries != nil {
		t.Fatalf("an import while unknown: %s/%v", state, tries)
	}
}
