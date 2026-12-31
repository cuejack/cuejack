package task

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// limitTurn runs one task's turn to an end, at at, that proves l.
func (f *fixture) limitTurn(key string, at time.Time, l ObservedLimit) *Attempt {
	f.t.Helper()
	ses, a := f.limitAttempt(key)
	f.limitEnd(ses, a, at, l)
	return a
}

// limitAttempt sends a new task's first attempt: the ledger orders
// attempts as they are created.
func (f *fixture) limitAttempt(key string) (string, *Attempt) {
	f.t.Helper()
	ses := f.session(f.delegate(key, "brief "+key))
	return ses, f.start(ses)
}

// limitEnd imports a's turn end, at at (a wall time that orders nothing),
// that proves l.
func (f *fixture) limitEnd(ses string, a *Attempt, at time.Time, l ObservedLimit) {
	f.t.Helper()
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn", At: rfc(at), Limit: &l},
		Observation{Kind: ObsIdle, AttemptID: a.ID})
}

func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// response is a turn end's proof of a model response at at.
func response(provider, account, model string, at time.Time) ObservedLimit {
	return ObservedLimit{Provider: provider, Account: account, Model: model, RespondedAt: rfc(at)}
}

func (f *fixture) limits() map[string]ProviderLimit {
	f.t.Helper()
	list, err := f.s.Limits(f.ctx, "")
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]ProviderLimit{}
	for _, l := range list {
		out[l.Provider+"|"+l.Account+"|"+l.Model] = l
	}
	return out
}

func TestProviderLimitsRecordAndClear(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	t0 := time.Now().Add(-time.Hour)
	sesEarly, early := f.limitAttempt("k0") // an attempt older than every other here
	usage := ObservedLimit{Provider: "codex", Model: "m1", Kind: LimitUsage, Scope: ScopeAccount, ResetsAt: "2099-01-01T00:00:00Z",
		Source: "codexErrorInfo", Detail: "rpc error -32603: usage"}
	hit := f.limitTurn("k1", t0, usage)
	got := f.limits()["codex||m1"]
	if got.Kind != LimitUsage || got.ResetsAt != "2099-01-01T00:00:00Z" || got.AttemptID != hit.ID || got.ClearedAt != "" || got.Detail == "" {
		t.Fatalf("limit = %+v", got)
	}
	// Another model, another account, another provider: none clears it.
	f.limitTurn("k2", t0.Add(time.Minute), response("codex", "", "m2", t0.Add(time.Minute)))
	f.limitTurn("k3", t0.Add(time.Minute), response("codex", "/alt", "m1", t0.Add(time.Minute)))
	f.limitTurn("k4", t0.Add(time.Minute), response("claude", "", "m1", t0.Add(time.Minute)))
	if got := f.limits(); len(got) != 1 || got["codex||m1"].ClearedAt != "" {
		t.Fatalf("limits = %+v", got)
	}
	// An older attempt's limit does not replace a newer one.
	f.limitEnd(sesEarly, early, t0.Add(5*time.Minute), ObservedLimit{Provider: "codex", Model: "m1", Kind: LimitCapacity, Scope: ScopeModel, Source: "errorKind"})
	if got := f.limits()["codex||m1"]; got.Kind != LimitUsage {
		t.Fatalf("limit = %+v", got)
	}
	// A response on the same key clears it.
	ok := f.limitTurn("k7", t0.Add(2*time.Minute), response("codex", "", "m1", t0.Add(2*time.Minute)))
	if got := f.limits()["codex||m1"]; got.ClearedBy != ok.ID || got.ClearedAt == "" {
		t.Fatalf("limit = %+v", got)
	}
	// A newer limit replaces the cleared one.
	again := f.limitTurn("k8", t0.Add(3*time.Minute), ObservedLimit{Provider: "codex", Model: "m1", Kind: LimitRate, Scope: ScopeAccount, Source: "errorKind"})
	if got := f.limits()["codex||m1"]; got.Kind != LimitRate || got.ClearedAt != "" || got.ClearedBy != "" || got.ResetsAt != "" || got.AttemptID != again.ID {
		t.Fatalf("limit = %+v", got)
	}
	// Without a provider (a generic agent) nothing is kept.
	f.limitTurn("k9", t0.Add(4*time.Minute), ObservedLimit{Model: "m1", Kind: LimitRate, Scope: ScopeAccount, Source: "errorKind"})
	if got := f.limits(); len(got) != 1 {
		t.Fatalf("limits = %+v", got)
	}
}

var codexUsage = ObservedLimit{Provider: "codex", Model: "m1", Kind: LimitUsage, Scope: ScopeAccount, Source: "codexErrorInfo"}

// A turn got its model output before another turn hit the limit, and ended
// after it.
func TestOlderResponseDoesNotClearANewerLimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	base := time.Now().Add(-time.Hour)
	sesA, a := f.limitAttempt("a") // A runs first and responds early
	f.limitTurn("b", base.Add(time.Minute), codexUsage)
	f.limitEnd(sesA, a, base.Add(2*time.Minute), response("codex", "", "m1", base))
	if l := f.limits()["codex||m1"]; l.ClearedAt != "" {
		t.Errorf("an older attempt's response cleared a newer limit: %+v", l)
	}
	// Even with a later wall time, an older attempt's response is old.
	sesC, c := f.limitAttempt("c")
	f.limitTurn("d", base.Add(3*time.Minute), codexUsage)
	f.limitEnd(sesC, c, base.Add(4*time.Minute), response("codex", "", "m1", base.Add(4*time.Minute)))
	if l := f.limits()["codex||m1"]; l.ClearedAt != "" {
		t.Errorf("a response of an older attempt cleared a limit: %+v", l)
	}
	// A newer attempt's response clears it.
	ok := f.limitTurn("e", base, response("codex", "", "m1", base))
	if l := f.limits()["codex||m1"]; l.ClearedBy != ok.ID {
		t.Errorf("a newer attempt's response did not clear: %+v", l)
	}
}

// A host journal imported late.
func TestLateOlderLimitIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	base := time.Now().Add(-time.Hour)
	f.limitTurn("first", base, codexUsage)
	sesDelayed, delayed := f.limitAttempt("delayed") // failed before the response below
	f.limitTurn("response", base.Add(2*time.Minute), response("codex", "", "m1", base.Add(2*time.Minute)))
	f.limitEnd(sesDelayed, delayed, base.Add(time.Minute), codexUsage)
	if l := f.limits()["codex||m1"]; l.ClearedAt == "" {
		t.Errorf("a late older failure brought the limit back: %+v", l)
	}
	// With no limit row yet, the response is kept all the same.
	sesStale, stale := f.limitAttempt("stale")
	f.limitTurn("fresh", base.Add(2*time.Minute), response("claude", "", "m2", base.Add(2*time.Minute)))
	f.limitEnd(sesStale, stale, base.Add(3*time.Minute), ObservedLimit{Provider: "claude", Model: "m2", Kind: LimitRate, Scope: ScopeAccount, Source: "errorKind"})
	if l, ok := f.limits()["claude||m2"]; ok {
		t.Errorf("a failure of an older attempt than the key's response was kept: %+v", l)
	}
	// A newer attempt's failure is recorded, with an earlier wall time too.
	f.limitTurn("new", base.Add(-time.Hour), ObservedLimit{Provider: "claude", Model: "m2", Kind: LimitRate, Scope: ScopeAccount, Source: "errorKind"})
	if l := f.limits()["claude||m2"]; l.Kind != LimitRate || l.ClearedAt != "" {
		t.Errorf("newer failure: %+v", l)
	}
}

// A wall clock set back an hour after a response.
func TestLimitOrderSurvivesRestartAndClockChange(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	base := time.Now()
	sesOld, old := f.limitAttempt("older") // created before the response
	f.limitTurn("response", base.Add(time.Hour), response("codex", "", "m1", base.Add(time.Hour)))
	f.s.Close()
	f = fixtureAt(t, path)
	var cursor int64
	if err := f.s.db.QueryRow(`SELECT journal_cursor FROM sessions WHERE id=?`, sesOld).Scan(&cursor); err != nil {
		t.Fatal(err)
	}
	f.seq[sesOld] = cursor // a new fixture forgets what was imported before the restart
	f.limitEnd(sesOld, old, base.Add(2*time.Hour), codexUsage)
	if _, ok := f.limits()["codex||m1"]; ok {
		t.Fatal("the restart lost the response mark")
	}
	f.limitTurn("after-clock-correction", base.Add(time.Minute), codexUsage)
	if l, ok := f.limits()["codex||m1"]; !ok || l.ClearedAt != "" {
		t.Fatalf("a new failure after a clock correction was suppressed: %+v", l)
	}
}

func TestSameTurnLimitWins(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	base := time.Now().Add(-time.Hour)
	l := codexUsage
	l.RespondedAt = rfc(base)
	f.limitTurn("same", base.Add(time.Minute), l)
	if got := f.limits()["codex||m1"]; got.Kind != LimitUsage || got.ClearedAt != "" {
		t.Fatal(got)
	}
}

func TestLimitShowsItsObservationTime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	base := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)
	l := codexUsage
	l.ObservedAt = rfc(base)
	f.limitTurn("seen", base.Add(time.Second), l)
	got, err := time.Parse(time.RFC3339Nano, f.limits()["codex||m1"].SeenAt)
	if err != nil || !got.Equal(base) {
		t.Fatalf("seen at %v (%v), want %v", got, err, base)
	}
}

// joinedReport is one report of a joined session's items from home,
// each proving a response of model.
func joinedReport(home, model string, items ...harness.UsageItem) UsageReport {
	r := UsageReport{Session: "claude:j", Waiter: "wj", Origin: OriginSpool, Provider: "claude", Home: home, Items: items}
	r.Spool = "spool-" + items[0].Key
	for _, it := range items {
		r.Responses = append(r.Responses, JoinedResponse{Key: it.Key, Model: model})
	}
	return r
}

// fableLimit is a Fable usage limit of the default account seen at at on
// home ("" unknown).
func fableLimit(home string, at time.Time) ObservedLimit {
	return ObservedLimit{Provider: "claude", Model: "fable", Home: home, Kind: LimitUsage, Scope: ScopeAccount, Source: "errorKind", ObservedAt: rfc(at)}
}

func TestJoinedResponseEndsALimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:j", "wj")
	t0 := time.Date(2026, 11, 15, 9, 22, 12, 0, time.UTC)
	const home = "/u/.claude"
	f.limitTurn("k1", t0, fableLimit(home, t0))
	cleared := func() ProviderLimit {
		t.Helper()
		return f.limits()["claude||fable"]
	}
	// Arrives after the limit, observed before it: the model answered
	// before the limit, which proves nothing about it.
	record(t, f, joinedReport(home, "fable", item("before", "claude-fable-5-2", 1, t0.Add(-time.Second))))
	// Observed after it, but another family, another home, or no stated
	// home.
	record(t, f, joinedReport(home, "opus", item("opus", "claude-opus-5-5", 1, t0.Add(time.Minute))))
	record(t, f, joinedReport("/alt", "fable", item("alt", "claude-fable-5-2", 1, t0.Add(time.Minute))))
	record(t, f, joinedReport("", "fable", item("unstated", "claude-fable-5-2", 1, t0.Add(time.Minute))))
	other := joinedReport(home, "fable", item("codex", "claude-fable-5-2", 1, t0.Add(time.Minute)))
	other.Provider = "codex"
	record(t, f, other)
	if got := cleared(); got.ClearedAt != "" {
		t.Fatalf("limit = %+v", got)
	}
	// A later Fable turn on the limit's home ends it.
	at := t0.Add(2 * time.Minute)
	record(t, f, joinedReport(home, "fable", item("after", "claude-fable-5-2", 1, at)))
	if got := cleared(); got.ClearedAt != Stamp(at) || got.ClearedBySession != "claude:j" || got.ClearedBy != "" {
		t.Fatalf("limit = %+v", got)
	}
	var series sql.NullString
	if err := f.s.db.QueryRow(`SELECT home FROM usage_series WHERE session='claude:j'`).Scan(&series); err != nil || series.String != home {
		t.Fatalf("series home = %+v, %v", series, err)
	}
	// A newer limit stands against the older joined response.
	f.limitTurn("k2", t0.Add(3*time.Minute), fableLimit(home, t0.Add(3*time.Minute)))
	if got := cleared(); got.ClearedAt != "" {
		t.Fatalf("newer limit = %+v", got)
	}
}

// A turn of another home after the daemon's default changes, and a limit
// stored without a home.
func TestJoinedResponseMatchesTheLimitsHomeNotTheDefaultAccount(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:j", "wj")
	t0 := time.Date(2026, 11, 15, 9, 22, 12, 0, time.UTC)
	f.limitTurn("k1", t0, fableLimit("/review/account-a", t0))
	record(t, f, joinedReport("/review/account-b", "fable", item("b", "claude-fable-5-2", 5, t0.Add(time.Second))))
	if got := f.limits()["claude||fable"]; got.ClearedAt != "" {
		t.Fatalf("another home cleared it: %+v", got)
	}
	f.limitTurn("k2", t0.Add(time.Minute), ObservedLimit{Provider: "claude", Model: "opus", Kind: LimitUsage, Scope: ScopeModel, Source: "errorKind",
		ObservedAt: rfc(t0.Add(time.Minute))})
	record(t, f, joinedReport("/review/account-a", "opus", item("a", "claude-opus-5-5", 5, t0.Add(2*time.Minute))))
	if got := f.limits()["claude||opus"]; got.ClearedAt != "" {
		t.Fatalf("a limit without a home was cleared: %+v", got)
	}
	record(t, f, joinedReport("/review/account-a", "fable", item("a2", "claude-fable-5-2", 5, t0.Add(2*time.Minute))))
	if got := f.limits()["claude||fable"]; got.ClearedBySession != "claude:j" {
		t.Fatalf("its own home did not clear it: %+v", got)
	}
}

func TestJoinedResponseEndsALimitImportedAfterIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:j", "wj")
	t0 := time.Date(2026, 11, 15, 9, 22, 12, 0, time.UTC)
	const home = "/u/.claude"
	record(t, f, joinedReport(home, "fable", item("first", "claude-fable-5-2", 5, t0.Add(time.Second))))
	f.limitTurn("k1", t0, fableLimit(home, t0))
	if got := f.limits()["claude||fable"]; got.ClearedBySession != "claude:j" || got.ClearedAt != Stamp(t0.Add(time.Second)) {
		t.Fatalf("limit = %+v", got)
	}
}

// fableKey is the Claude plugin's family key for the ledger's tests.
func fableKey(model string) string {
	if strings.HasPrefix(model, "claude-fable-") {
		return "fable"
	}
	return model
}

func TestRekeyMergesResolvedIdRowsByTheEvidenceOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	t0 := time.Date(2026, 11, 15, 9, 22, 12, 0, time.UTC)
	idLimit := ObservedLimit{Provider: "claude", Model: "claude-fable-5-2", Kind: LimitUsage, Scope: ScopeAccount, Source: "errorKind", ObservedAt: rfc(t0)}
	// An alias response of an older attempt, the id's limit, then a
	// response under the id on another account, and an opus row.
	f.limitTurn("k0", t0, response("claude", "", "fable", t0))
	f.limitTurn("k1", t0, idLimit)
	f.limitTurn("k2", t0, response("claude", "/alt", "claude-fable-5-2", t0))
	f.limitTurn("k3", t0, response("claude", "", "opus", t0))
	if err := f.s.RekeyLimits(f.ctx, "claude", fableKey); err != nil {
		t.Fatal(err)
	}
	got := f.limits()
	if len(got) != 1 || got["claude||fable"].Kind != LimitUsage || got["claude||fable"].ClearedAt != "" {
		t.Fatalf("after the merge: %+v", got)
	}
	var n int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM provider_limits WHERE model LIKE 'claude-fable-%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("id rows left: %d %v", n, err)
	}
	// A second run changes nothing.
	if err := f.s.RekeyLimits(f.ctx, "claude", fableKey); err != nil {
		t.Fatal(err)
	}
	// A later executor response of the family ends it.
	f.limitTurn("k4", t0.Add(time.Hour), response("claude", "", "fable", t0.Add(time.Hour)))
	if got := f.limits()["claude||fable"]; got.ClearedAt == "" {
		t.Fatalf("limit = %+v", got)
	}

	// The response of a later attempt than the id's limit clears the
	// merged row at once.
	g := newFixture(t)
	g.limitTurn("k1", t0, ObservedLimit{Provider: "claude", Model: "claude-opus-5-5", Kind: LimitUsage, Scope: ScopeModel, Source: "errorKind", ObservedAt: rfc(t0)})
	g.limitTurn("k2", t0, response("claude", "", "opus", t0))
	if err := g.s.RekeyLimits(g.ctx, "claude", func(m string) string { return strings.TrimSuffix(strings.TrimPrefix(m, "claude-"), "-5-5") }); err != nil {
		t.Fatal(err)
	}
	if got := g.limits()["claude||opus"]; got.ClearedAt == "" || got.Kind != LimitUsage {
		t.Fatalf("merged = %+v", g.limits())
	}
}

// A joined response ends only a limit of its own home: a limit whose home
// is unknown waits for an executor's response.
func TestJoinedResponseLeavesALimitWithoutAHome(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	t0 := time.Date(2026, 11, 15, 9, 22, 12, 0, time.UTC)
	f.limitTurn("k1", t0, ObservedLimit{Provider: "claude", Model: "claude-fable-5-2", Kind: LimitUsage, Scope: ScopeAccount, Source: "errorKind", ObservedAt: rfc(t0)})
	if err := f.s.RekeyLimits(f.ctx, "claude", fableKey); err != nil {
		t.Fatal(err)
	}
	registerLoad(t, f, "claude:j", "wj")
	if got := f.limits()["claude||fable"]; got.Kind != LimitUsage || got.ClearedAt != "" {
		t.Fatalf("limit = %+v", f.limits())
	}
	record(t, f, joinedReport("/u/.claude", "fable", item("after", "claude-fable-5-2", 1, t0.Add(time.Hour))))
	if got := f.limits()["claude||fable"]; got.ClearedAt != "" {
		t.Fatalf("a joined response cleared a row without a home: %+v", got)
	}
	f.limitTurn("k2", t0.Add(time.Hour), response("claude", "", "fable", t0.Add(time.Hour)))
	if got := f.limits()["claude||fable"]; got.ClearedAt == "" || got.ClearedBy == "" {
		t.Fatalf("limit = %+v", got)
	}
}

// Another home, observed before the limit, after the limit was already ended.
func TestJoinedResponseThatEndsALimitMovesTheStatusMark(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:j", "wj")
	t0 := time.Date(2026, 11, 15, 9, 22, 12, 0, time.UTC)
	const home = "/u/.claude"
	f.limitTurn("k1", t0, fableLimit(home, t0))
	mark := func() string {
		t.Helper()
		m, err := f.s.StatusMark(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	still := func(name string, r UsageReport) {
		t.Helper()
		before := mark()
		record(t, f, r)
		if after := mark(); after != before {
			t.Fatalf("%s moved the status mark", name)
		}
	}
	still("another home", joinedReport("/alt", "fable", item("alt", "claude-fable-5-2", 5, t0.Add(time.Second))))
	still("observed before the limit", joinedReport(home, "fable", item("early", "claude-fable-5-2", 5, t0.Add(-time.Second))))
	before := mark()
	record(t, f, joinedReport(home, "fable", item("end", "claude-fable-5-2", 5, t0.Add(time.Second))))
	if mark() == before || f.limits()["claude||fable"].ClearedBySession == "" {
		t.Fatalf("the response that ended the limit left the mark: %+v", f.limits())
	}
	still("after the end", joinedReport(home, "fable", item("later", "claude-fable-5-2", 5, t0.Add(time.Minute))))
}

// A usage limit with a known reset ends at a later model response on its
// provider, home and model key, as one without a reset does: after an
// account switch under one home, the old account's limit no longer applies.
// A response of another model key does not end it, and a response seen
// before the limit does not either.
func TestKnownResetLimitEndsAtALaterResponseOnItsKey(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:j", "wj")
	t0 := time.Date(2026, 11, 15, 9, 22, 12, 0, time.UTC)
	const home = "/u/.claude"
	known := fableLimit(home, t0)
	known.Name, known.ResetsAt = "seven_day", "2099-01-01T00:00:00Z"
	f.limitTurn("k1", t0, known)
	got := func() ProviderLimit { t.Helper(); return f.limits()["claude||fable"] }
	record(t, f, joinedReport(home, "fable", item("before", "claude-fable-5-2", 1, t0.Add(-time.Second))))
	record(t, f, joinedReport(home, "opus", item("opus", "claude-opus-5-5", 1, t0.Add(time.Minute))))
	f.limitTurn("k2", t0.Add(time.Minute), response("claude", "", "opus", t0.Add(time.Minute)))
	if l := got(); l.ClearedAt != "" || l.ResetsAt != known.ResetsAt {
		t.Fatalf("limit = %+v", l)
	}
	// The joined session's later response on its key ends it.
	at := t0.Add(2 * time.Minute)
	record(t, f, joinedReport(home, "fable", item("after", "claude-fable-5-2", 1, at)))
	if l := got(); l.ClearedAt != Stamp(at) || l.ClearedBySession != "claude:j" {
		t.Fatalf("joined: limit = %+v", l)
	}
	// So does an executor's later response on its key.
	again := known
	again.ObservedAt = rfc(t0.Add(3 * time.Minute))
	f.limitTurn("k3", t0.Add(3*time.Minute), again)
	if l := got(); l.ClearedAt != "" {
		t.Fatalf("newer limit = %+v", l)
	}
	ok := f.limitTurn("k4", t0.Add(4*time.Minute), response("claude", "", "fable", t0.Add(4*time.Minute)))
	if l := got(); l.ClearedBy != ok.ID {
		t.Fatalf("executor: limit = %+v", l)
	}
}
