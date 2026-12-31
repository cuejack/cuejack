package task

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"testing"
)

func ctMust(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

// A random walk of legal host records, with exact repeats and store reopens,
// each walk on its own copy of a fresh ledger. Its 32 walks take every
// transition, which the test checks.
func TestCleanupModel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := rand.New(rand.NewSource(20261114))
	states := []string{"", "pending", "kept", "deleted"}
	transitions := map[string]bool{}
	stepsN, replays, reopens := 0, 0, 0
	for walk := range 32 {
		path := freshPath(t)
		s, e := Open(path)
		ctMust(t, e)
		tk, _, e := s.Delegate(ctx, Delegate{Originator: "synthetic", Key: "k", Profile: "fake", Cwd: "/synthetic", Brief: "fixture", Snapshot: &Snapshot{Config: json.RawMessage(`{"name":"fake"}`)}})
		ctMust(t, e)
		c, e := s.Context(ctx, tk.ContextID)
		ctMust(t, e)
		ctMust(t, s.Import(ctx, c.SessionID, 0, 1, []Observation{{Kind: ObsClosed}}))
		cursor := int64(1)
		state := ""
		tries := 0
		for i := 0; i < 32; i++ {
			o := Observation{Kind: ObsCleanup}
			roll := r.Intn(6)
			switch state {
			case "":
				o.Cleanup = states[1+r.Intn(3)]
				o.AutoTry = o.Cleanup == "deleted" && r.Intn(2) == 0
			case "pending":
				switch roll {
				case 0:
					o.Cleanup = "deleted"
					o.AutoTry = true
				case 1:
					o.Cleanup = "kept"
				case 2, 3:
					o.Cleanup = "pending"
					o.AutoTry = true
				default:
					o.Cleanup = "pending"
				}
			case "kept":
				if roll == 0 {
					o.Cleanup = "deleted"
				} else {
					o.Cleanup = "kept"
				}
			case "deleted":
				o.Cleanup = states[1+r.Intn(3)]
				o.AutoTry = r.Intn(2) == 0
			}
			o.Error = fmt.Sprintf("display text %d: %d", walk, i)
			beforeState := state
			if state != "deleted" {
				if o.AutoTry {
					tries++
				}
				state = o.Cleanup
				if state == "pending" && tries >= 2 {
					state = "kept"
				}
			}
			ctMust(t, s.Import(ctx, c.SessionID, cursor, cursor+1, []Observation{o}))
			stepsN++
			var got string
			var count int
			ctMust(t, s.db.QueryRow(`SELECT cleanup,cleanup_tries FROM sessions WHERE id=?`, c.SessionID).Scan(&got, &count))
			if got != state || count != tries {
				t.Fatalf("walk %d step %d: %s/%d want %s/%d", walk, i, got, count, state, tries)
			}
			transitions[beforeState+"->"+state] = true
			if r.Intn(3) == 0 {
				err := s.Import(ctx, c.SessionID, cursor, cursor+1, []Observation{o})
				if err != ErrConflict {
					t.Fatalf("replay: %v", err)
				}
				replays++
				ctMust(t, s.db.QueryRow(`SELECT cleanup_tries FROM sessions WHERE id=?`, c.SessionID).Scan(&count))
				if count != tries {
					t.Fatal("replay counted")
				}
			}
			cursor++
			if r.Intn(5) == 0 {
				ctMust(t, s.Close())
				s, e = Open(path)
				ctMust(t, e)
				reopens++
			}
		}
		ctMust(t, s.Close())
	}
	for _, want := range []string{"->pending", "->kept", "->deleted", "pending->pending", "pending->kept", "pending->deleted", "kept->kept", "kept->deleted", "deleted->deleted"} {
		if !transitions[want] {
			t.Errorf("the walks never took %s", want)
		}
	}
	t.Logf("seed=20261114 steps=%d exactReplays=%d storeReopens=%d transitions=%v", stepsN, replays, reopens, transitions)
}

func TestCleanupReplayAcrossRestart(t *testing.T) {
	ctx := context.Background()
	path := freshPath(t)
	s, e := Open(path)
	ctMust(t, e)
	f := &fixture{t: t, s: s, ctx: ctx}
	sid := f.closedSession(t)
	first := Observation{Kind: ObsCleanup, Cleanup: "pending", AutoTry: true, Error: "failed automatic try"}
	ctMust(t, s.Import(ctx, sid, 1, 2, []Observation{first}))
	ctMust(t, s.Close())
	s, e = Open(path)
	ctMust(t, e)
	defer s.Close()
	if e = s.Import(ctx, sid, 1, 2, []Observation{first}); e != ErrConflict {
		t.Fatal(e)
	}
	ctMust(t, s.Import(ctx, sid, 2, 3, []Observation{{Kind: ObsCleanup, Cleanup: "pending", AutoTry: true, Error: "second failed automatic try"}}))
	var state string
	var count int
	ctMust(t, s.db.QueryRow(`SELECT cleanup,cleanup_tries FROM sessions WHERE id=?`, sid).Scan(&state, &count))
	if state != "kept" || count != 2 {
		t.Fatal(state, count)
	}
	t.Log("first try committed; reopen; exact repeat refused without counting; second ended try kept/2")
}

// The ledger's SQL for an unsettled attempt and Attempt.Settled agree on
// every phase: a settled attempt is never counted as open
// work by a query, nor the reverse.
func TestCleanupSettledPredicates(t *testing.T) {
	s, e := Open(freshPath(t))
	ctMust(t, e)
	defer s.Close()
	for _, phase := range []string{PhasePending, PhaseRunning, PhaseCancelling, PhaseDraining, PhaseUncertain, PhaseEnded, PhaseCancelled, PhaseInterrupted, PhaseResolved, PhaseUnsent} {
		var unsettled bool
		ctMust(t, s.db.QueryRow(`SELECT `+unsettledSQL+` FROM (SELECT ?1 AS phase) a`, phase).Scan(&unsettled))
		if unsettled == (Attempt{Phase: phase}).Settled() {
			t.Fatalf("%s: unsettled in SQL %t, Settled %t", phase, unsettled, !unsettled)
		}
	}
}
