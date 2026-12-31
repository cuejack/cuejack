package task

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func reportedUsage(models ...harness.ModelUsage) *ObservedUsage {
	return &ObservedUsage{State: UsageReported, Provider: "fake", Account: "/home/a", Adapter: "fake-acp", AdapterVersion: "1.0.0", Projection: "fake.1",
		TurnUsage: harness.TurnUsage{Decoder: "fake.1", Source: harness.SourceModelUsage, Models: models}}
}

func tokens(in, out int64) harness.ModelUsage {
	return harness.ModelUsage{Model: "model-a", ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn,
		Input: harness.TokenCount{State: harness.TokensReported, Value: in}, Output: harness.TokenCount{State: harness.TokensReported, Value: out},
		CacheRead: harness.TokenCount{State: harness.TokensUnreadable}, CacheWrite: harness.TokenCount{State: harness.TokensReported},
		Reasoning: harness.TokenCount{State: harness.TokensNotGiven}}
}

func (f *fixture) usage(where string, args ...any) []TurnUsage {
	f.t.Helper()
	out, err := usageTurns(f.ctx, f.s.db, where, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// A replayed page, a second write of the same key, and a mixed turn.
func TestUsageImportOnce(t *testing.T) {
	f := newFixture(t)
	tk := f.delegate("k1", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	end := Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn", Usage: reportedUsage(tokens(10, 20))}
	f.observe(ses, end)
	from := f.seq[ses]
	end.Seq = from
	check := func(when string) {
		t.Helper()
		got := f.usage(`session_id=?`, ses)
		if len(got) != 1 || got[0].AttemptID != a.ID || got[0].Seq != from || got[0].HostTurn != 1 || got[0].State != UsageReported ||
			got[0].Provider != "fake" || got[0].Account != "/home/a" || got[0].Adapter != "fake-acp" || got[0].AdapterVersion != "1.0.0" ||
			got[0].Projection != "fake.1" || got[0].Decoder != "fake.1" || got[0].Source != harness.SourceModelUsage || len(got[0].Models) != 1 {
			t.Fatalf("%s: usage = %+v", when, got)
		}
		m := got[0].Models[0]
		if m.Model != "model-a" || m.Use != harness.UseTurn || m.ModelFrom != harness.ModelFromAdapter || m.Input.Tokens == nil || *m.Input.Tokens != 10 || *m.Output.Tokens != 20 ||
			m.CacheRead.State != harness.TokensUnreadable || m.CacheRead.Tokens != nil || m.CacheWrite.Tokens == nil || *m.CacheWrite.Tokens != 0 ||
			m.Reasoning.State != harness.TokensNotGiven || m.Reasoning.Tokens != nil {
			t.Fatalf("%s: row = %+v", when, m)
		}
	}
	check("first import")
	// The same page again: the cursor fence refuses it.
	again := end
	again.Usage = reportedUsage(tokens(999, 999))
	if err := f.s.Import(f.ctx, ses, from-1, from, []Observation{again}); !errors.Is(err, ErrConflict) {
		t.Fatalf("replayed page: %v", err)
	}
	check("after a replayed page")
	// The same record under a later cursor (a journal read twice): the key
	// holds.
	if err := f.s.Import(f.ctx, ses, from, from+1, []Observation{again}); err != nil {
		t.Fatal(err)
	}
	f.seq[ses]++
	check("after the same record again")
	byAttempt, err := f.s.AttemptUsage(f.ctx, tk.ID)
	if err != nil || len(byAttempt) != 1 || len(byAttempt[a.ID]) != 1 {
		t.Fatalf("attempt usage = %+v, %v", byAttempt, err)
	}
}

func TestUnknownTurns(t *testing.T) {
	f := newFixture(t)
	states := []*ObservedUsage{nil, {State: UsageNotCaptured}, {State: UsageAbsent, Projection: "fake.1"}, {State: UsageCut, Projection: "fake.1"},
		// A state without numbers never stores rows, whatever it carries.
		{State: UsageUnreadable, TurnUsage: harness.TurnUsage{Models: []harness.ModelUsage{tokens(1, 2)}}}}
	want := []string{UsageNotCaptured, UsageNotCaptured, UsageAbsent, UsageCut, UsageUnreadable}
	for i, u := range states {
		ses := f.session(f.delegate(fmt.Sprint("k", i), "brief"))
		a := f.start(ses)
		f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn", Usage: u}, Observation{Kind: ObsIdle, AttemptID: a.ID})
		got := f.usage(`attempt_id=?`, a.ID)
		if len(got) != 1 || got[0].State != want[i] || len(got[0].Models) != 0 {
			t.Fatalf("turn %d: usage = %+v, want state %s", i, got, want[i])
		}
	}
	if n := f.count(`SELECT count(*) FROM usage_tokens`); n != 0 {
		t.Fatalf("%d token rows for turns without numbers", n)
	}
	ses := f.session(f.delegate("recovered", "brief"))
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsRecovery, AttemptID: a.ID, Verdict: PhaseInterrupted})
	if got := f.usage(`session_id=?`, ses); len(got) != 0 {
		t.Fatalf("a recovered turn has usage: %+v", got)
	}
}

// A restored ledger without the turn's attempt, the same turn number in
// another session, and a lookup that fails for another reason.
func TestUsageAfterRestore(t *testing.T) {
	f := newFixture(t)
	ses := f.session(f.delegate("k1", "brief"))
	other := f.session(f.delegate("k2", "brief"))
	foreign := f.start(other) // host turn 1 of another session
	if f.turnOf(foreign) != 1 {
		t.Fatal("fixture")
	}
	// The restored ledger never saw this session's turn 1.
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: 1, StopReason: "end_turn", Usage: reportedUsage(tokens(10, 20))})
	got := f.usage(`session_id=?`, ses)
	if len(got) != 1 || got[0].AttemptID != "" || got[0].State != UsageReported || len(got[0].Models) != 1 || *got[0].Models[0].Input.Tokens != 10 {
		t.Fatalf("usage without an attempt = %+v", got)
	}
	if n := f.count(`SELECT count(*) FROM usage_turns WHERE attempt_id IS NULL`); n != 1 {
		t.Fatalf("%d rows without an attempt", n)
	}
	if got := f.usage(`attempt_id=?`, foreign.ID); len(got) != 0 {
		t.Fatalf("another session's attempt took the usage: %+v", got)
	}
	if after, _ := attemptByID(f.ctx, f.s.db, foreign.ID); after.StopReason != "" || after.Phase != foreign.Phase && after.Phase != PhaseRunning {
		t.Fatalf("another session's attempt changed: %+v", after)
	}
	// A session that the restored ledger does not hold imports nothing.
	if err := f.s.Import(f.ctx, "ses_absent", 0, 1, []Observation{{Kind: ObsTurnEnd, Seq: 1, Turn: 1, Usage: reportedUsage(tokens(1, 1))}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("absent session: %v", err)
	}
	// A lookup error that is not "no such attempt" aborts.
	if _, err := f.s.write(`ALTER TABLE attempts RENAME COLUMN host_turn TO host_turn_gone`); err != nil {
		t.Fatal(err)
	}
	from := f.seq[ses]
	err := f.s.Import(f.ctx, ses, from, from+1, []Observation{{Kind: ObsTurnEnd, Seq: from + 1, Turn: 2, Usage: reportedUsage(tokens(5, 5))}})
	if err == nil || errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "host_turn") {
		t.Fatalf("broken lookup: %v", err)
	}
	if s, _ := f.s.Session(f.ctx, ses); s.JournalCursor != from {
		t.Fatalf("cursor moved to %d past a failed import", s.JournalCursor)
	}
	if n := f.count(`SELECT count(*) FROM usage_turns WHERE session_id=?`, ses); n != 1 {
		t.Fatalf("%d rows after the aborted import", n)
	}
}

// The validation is the decoder's (harness.TurnUsage.Check).
func TestUsageRowNeedsModelOrUse(t *testing.T) {
	f := newFixture(t)
	ses := f.session(f.delegate("k1", "brief"))
	seq := f.seq[ses]
	end := func(edit func(*harness.ModelUsage)) TurnUsage {
		t.Helper()
		m := tokens(10, 20)
		edit(&m)
		seq++
		if err := f.s.Import(f.ctx, ses, seq-1, seq, []Observation{{Kind: ObsTurnEnd, Seq: seq, Turn: int(seq), Usage: reportedUsage(m)}}); err != nil {
			t.Fatalf("the import stopped: %v", err)
		}
		got := f.usage(`session_id=? AND seq=?`, ses, seq)
		if len(got) != 1 {
			t.Fatalf("usage = %+v", got)
		}
		return got[0]
	}
	// An executor turn keeps no unattributed remainder: its turn is
	// unreadable with the reason, without token rows.
	if u := end(func(m *harness.ModelUsage) { m.Model, m.ModelFrom, m.Use = "", harness.ModelFromUnknown, "" }); u.State != UsageUnreadable || u.Reason != harness.ReasonUnattributed || len(u.Models) != 0 {
		t.Fatalf("no model and no use: usage = %+v", u)
	}
	for name, edit := range map[string]func(*harness.ModelUsage){
		"an unknown use":              func(m *harness.ModelUsage) { m.Use = "something" },
		"an empty model from adapter": func(m *harness.ModelUsage) { m.Model = "" },
		"a named model of no origin":  func(m *harness.ModelUsage) { m.ModelFrom = "" },
		"a negative count":            func(m *harness.ModelUsage) { m.Input.Value = -1 },
		"a number without a report":   func(m *harness.ModelUsage) { m.CacheRead.Value = 3 },
	} {
		if u := end(edit); u.State != UsageUnreadable || u.Reason != harness.ReasonInvalidRow || len(u.Models) != 0 || u.Source != "" {
			t.Fatalf("%s: usage = %+v", name, u)
		}
	}
	if n := f.count(`SELECT count(*) FROM usage_tokens`); n != 0 {
		t.Fatalf("%d token rows of refused records", n)
	}
	u := end(func(m *harness.ModelUsage) { m.Model, m.ModelFrom = "", harness.ModelFromUnknown })
	if u.State != UsageReported || u.Models[0].Model != "" || u.Models[0].ModelFrom != harness.ModelFromUnknown || u.Models[0].Use != harness.UseTurn {
		t.Fatalf("a use without a model: %+v", u)
	}
	u = end(func(m *harness.ModelUsage) { m.Use = "" })
	if u.State != UsageReported || u.Models[0].Model != "model-a" || u.Models[0].Use != "" {
		t.Fatalf("a model without a use: %+v", u)
	}
}

// The bytes a turn's rows take in a ledger, tables and indexes, with one
// model row per turn. Reported, not asserted tightly.
func TestUsageRowBytes(t *testing.T) {
	f := newFixture(t)
	ses := f.session(f.delegate("k1", "brief"))
	size := func() int64 {
		var n int64
		if err := f.s.db.QueryRow(`SELECT COALESCE(sum(pgsize),0) FROM dbstat WHERE name LIKE 'usage_%' OR name LIKE 'sqlite_autoindex_usage_%'`).Scan(&n); err != nil {
			t.Skipf("dbstat: %v", err)
		}
		return n
	}
	const turns = 2000
	before := size()
	u := reportedUsage(harness.ModelUsage{Model: "a-model-name-of-19b", ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn,
		Input: harness.TokenCount{State: harness.TokensReported, Value: 12345}, Output: harness.TokenCount{State: harness.TokensReported, Value: 6789},
		CacheRead: harness.TokenCount{State: harness.TokensReported, Value: 1234567}, CacheWrite: harness.TokenCount{State: harness.TokensReported, Value: 45678},
		Reasoning: harness.TokenCount{State: harness.TokensNotGiven}})
	u.Provider, u.Account, u.Adapter, u.AdapterVersion, u.Projection, u.Decoder = "a-name", "", "@agentclientprotocol/some-agent-acpx", "0.105.0", "some-agent-acpx.1", "some-agent-acpx.1"
	obs := make([]Observation, turns)
	for i := range obs {
		obs[i] = Observation{Kind: ObsTurnEnd, Turn: 1000 + i, StopReason: "end_turn", Usage: u}
	}
	f.observe(ses, obs...)
	per := float64(size()-before) / turns
	t.Logf("usage rows: %.0f bytes per turn (one model row, tables and indexes, %d turns)", per, turns)
	if per <= 0 || per > 1024 {
		t.Fatalf("%.0f bytes per turn", per)
	}
}
