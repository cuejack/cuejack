package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// fixture drives the ledger the way the executor driver does, with host
// journal records written by hand.
type fixture struct {
	t   *testing.T
	s   *Store
	ctx context.Context
	seq map[string]int64
}

// fresh is a migrated ledger, built once per test process by Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger in a new temporary directory. A
// test opens it with Open, which checks it and finds no migration pending,
// on a new connection; the schema tests migrate from scratch instead
// (newScratchFixture, TestMigrationLeavesItsConnectionReady).
func freshPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	return path
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return fixtureAt(t, freshPath(t))
}

// newScratchFixture migrates a new file, and its store keeps the connection
// that ran the migrations: a test of state a migration sets on its own
// connection (foreign_keys) uses it, since a reopened copy gets that state
// from the DSN instead.
func newScratchFixture(t *testing.T) *fixture {
	t.Helper()
	return fixtureAt(t, filepath.Join(t.TempDir(), "tasks.db"))
}

func fixtureAt(t *testing.T, path string) *fixture {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return &fixture{t: t, s: s, ctx: context.Background(), seq: map[string]int64{}}
}

func compose(f Framing) string {
	// The files the text would name, in the executor's order: the turn's
	// native delivery is what compose shows.
	if f.Brief {
		f.Files.Show(f.Files.Brief)
	}
	var texts []string
	for _, m := range f.Messages {
		texts = append(texts, m.Text)
		f.Files.Show(f.Files.Messages[m.ID])
	}
	for _, r := range f.References {
		f.Files.Show(f.Files.References[r.TaskID])
	}
	switch {
	case !f.Brief:
		return "message: " + strings.Join(texts, " | ")
	case len(texts) > 0:
		return "brief: " + f.Task.Brief + " + message: " + strings.Join(texts, " | ")
	}
	return "brief: " + f.Task.Brief
}

func (f *fixture) delegate(key, brief string, edit ...func(*Delegate)) Task {
	f.t.Helper()
	in := Delegate{Originator: "orig", Key: key, Profile: "fake", Brief: brief, Cwd: "/work"}
	for _, e := range edit {
		e(&in)
	}
	t, _, err := f.s.Delegate(f.ctx, in)
	if err != nil {
		f.t.Fatalf("delegate %s: %v", key, err)
	}
	return t
}

func (f *fixture) get(id string) Task {
	f.t.Helper()
	t, err := f.s.Get(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

func (f *fixture) session(t Task) string {
	f.t.Helper()
	c, err := f.s.Context(f.ctx, t.ContextID)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.s.SetIncarnation(f.ctx, c.SessionID, "inc_fixture"); err != nil {
		f.t.Fatal(err)
	}
	if f.seq[c.SessionID] == 0 {
		// Its adapter does not steer unless a test says so (steering).
		f.observe(c.SessionID, Observation{Kind: ObsCapabilities, Capabilities: json.RawMessage(`{"protocolVersion":1}`)})
	}
	return c.SessionID
}

// steering records that the session's adapter advertises steering.
func (f *fixture) steering(session string) {
	f.t.Helper()
	f.observe(session, Observation{Kind: ObsCapabilities, Capabilities: json.RawMessage(`{"_meta":{"steering":{"supported":true}}}`)})
}

// start sends the session's next attempt and records the host's turn number.
func (f *fixture) start(session string) *Attempt {
	f.t.Helper()
	a, err := f.s.NextAttempt(f.ctx, session, compose)
	if err != nil {
		f.t.Fatal(err)
	}
	if a != nil {
		f.observe(session, Observation{Kind: ObsPrompt, AttemptID: a.ID, Turn: f.turns(session) + 1})
	}
	return a
}

func (f *fixture) turns(session string) int {
	var n int
	if err := f.s.db.QueryRow(`SELECT COALESCE(max(host_turn),0) FROM attempts WHERE session_id=?`, session).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) observe(session string, obs ...Observation) {
	f.t.Helper()
	from := f.seq[session]
	for i := range obs {
		obs[i].Seq = from + int64(i) + 1
		if obs[i].At == "" {
			obs[i].At = now() // every host record carries its journal time
		}
	}
	if err := f.s.Import(f.ctx, session, from, from+int64(len(obs)), obs); err != nil {
		f.t.Fatal(err)
	}
	f.seq[session] = from + int64(len(obs))
}

func (f *fixture) turnOf(a *Attempt) int {
	got, err := attemptByID(f.ctx, f.s.db, a.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return got.HostTurn
}

func (f *fixture) idle(session string, a *Attempt) {
	f.observe(session, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"}, Observation{Kind: ObsIdle, AttemptID: a.ID})
}

func (f *fixture) report(session string, a *Attempt, outcome string, late bool) {
	f.observe(session, Observation{Kind: ObsReport, AttemptID: a.ID, Report: &ObservedReport{Outcome: outcome, Summary: "did " + a.ID, Late: late}})
}

func (f *fixture) notices() []Notice {
	f.t.Helper()
	n, err := f.s.Notices(f.ctx, "orig", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func kinds(ns []Notice) string {
	out := ""
	for _, n := range ns {
		out += n.Kind + " "
	}
	return out
}

func (f *fixture) state(id, want string) Task {
	f.t.Helper()
	t := f.get(id)
	if got := t.State + "/" + t.Reason; got != want && t.State != want {
		f.t.Fatalf("task %s state = %s, want %s", id, got, want)
	}
	return t
}

func must(t *testing.T, err error, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

var _ = fmt.Sprint
