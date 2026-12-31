package task

import (
	"errors"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

func reported(n int64) harness.TokenCount {
	return harness.TokenCount{State: harness.TokensReported, Value: n}
}

var notGiven = harness.TokenCount{State: harness.TokensNotGiven}

// item is a usable item: a turn of model m with input n.
func item(key, model string, n int64, at time.Time) harness.UsageItem {
	return harness.UsageItem{Key: key, Turn: "t-" + key, At: at, Usage: harness.TurnUsage{Decoder: "synthetic.1", Source: harness.SourceUsage,
		Models: []harness.ModelUsage{{Model: model, ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn,
			Input: reported(n), Output: reported(1), CacheRead: notGiven, CacheWrite: notGiven, Reasoning: notGiven}}}}
}

func registerLoad(t *testing.T, f *fixture, session, waiter string) {
	t.Helper()
	if _, _, err := f.s.RegisterSessionWaiter(f.ctx, session, waiter, claudeAgent(harness.SessionNative(session), "/work")); err != nil {
		t.Fatal(err)
	}
}

func record(t *testing.T, f *fixture, r UsageReport) UsageRecorded {
	t.Helper()
	if r.Harness == "" {
		r.Harness = "claude"
	}
	if r.Origin == "" {
		r.Origin = OriginCall
	}
	out, err := f.s.RecordUsageItems(f.ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func results(out UsageRecorded) []string {
	var list []string
	for _, r := range out.Items {
		list = append(list, r.Result+"/"+r.State+"/"+r.Reason)
	}
	return list
}

// A repeat, an item that fails the record's check beside good ones, and a
// row with tokens and neither a model nor a use.
func TestUsageItemResults(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:a", "wa")
	at := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	bad := item("k2", "m", 5, at)
	bad.Usage.Models[0].Input = harness.TokenCount{State: harness.TokensReported, Value: -1}
	loose := item("k3", "", 7, at)
	loose.Usage.Models[0].ModelFrom, loose.Usage.Models[0].Use = harness.ModelFromUnknown, ""
	report := UsageReport{Session: "claude:a", Waiter: "wa", Integration: "mod 1", HarnessVersion: "2.1", Projection: "p.1",
		Items: []harness.UsageItem{item("k1", "m", 10, at), bad, loose}}
	out := record(t, f, report)
	want := []string{"recorded/recorded/", "recorded/unreadable/invalid_row", "recorded/unattributed/unattributed"}
	if out.Refused != "" || len(out.Items) != 3 || results(out)[0] != want[0] || results(out)[1] != want[1] || results(out)[2] != want[2] {
		t.Fatalf("results %v, refused %q", results(out), out.Refused)
	}
	again := record(t, f, report)
	for i, r := range again.Items {
		if r.Result != ResultRepeat || r.State != out.Items[i].State || r.Reason != out.Items[i].Reason {
			t.Fatalf("repeat %d: %+v", i, r)
		}
	}
	series, items, err := f.s.UsageSeriesOf(f.ctx, "claude:a")
	if err != nil || len(items) != 3 {
		t.Fatal(items, err)
	}
	if series.FirstAt != Stamp(at) || series.LastAt != Stamp(at) || series.Integration != "mod 1" || series.Role != "claude:a" || series.Repository != "/work" {
		t.Fatalf("series %+v", series)
	}
	if len(items[0].Models) != 1 || *items[0].Models[0].Input.Tokens != 10 || len(items[1].Models) != 0 {
		t.Fatalf("items %+v", items)
	}
	if m := items[2].Models; len(m) != 1 || m[0].Use != "" || m[0].Model != "" || *m[0].Input.Tokens != 7 {
		t.Fatalf("the unattributed remainder %+v", m)
	}
	// A repeat inside one report counts once too.
	twice := record(t, f, UsageReport{Session: "claude:a", Waiter: "wa", Items: []harness.UsageItem{item("k4", "m", 1, at), item("k4", "m", 1, at)}})
	if twice.Items[0].Result != ResultRecorded || twice.Items[1].Result != ResultRepeat {
		t.Fatalf("twice %v", results(twice))
	}
}

// A continuation with the parent's queued items, a load that never
// registered, a wrong role, an unknown session and a retired one.
func TestUsageSeriesIdentity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:a", "wa")
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:a", "claude:b", "wb", *claudeAgent("b", "/work")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:b", "claude:c", "wc", *claudeAgent("c", "/work")); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	for _, c := range []struct{ session, waiter, key string }{{"claude:a", "wa", "a1"}, {"claude:b", "wb", "b1"}, {"claude:c", "wc", "c1"}} {
		// Every series is under the role claude:a.
		if out := record(t, f, UsageReport{Session: c.session, Waiter: c.waiter, Items: []harness.UsageItem{item(c.key, "m", 1, at)}}); out.Refused != "" {
			t.Fatalf("%s: %v %q", c.session, results(out), out.Refused)
		}
		series, items, err := f.s.UsageSeriesOf(f.ctx, c.session)
		if err != nil || series.Role != "claude:a" || len(items) != 1 || items[0].Key != c.key || items[0].Load != c.waiter {
			t.Fatalf("%s: %+v %+v %v", c.session, series, items, err)
		}
	}
	// B's load cannot write into A's series.
	if out := record(t, f, UsageReport{Session: "claude:a", Waiter: "wb", Items: []harness.UsageItem{item("x1", "m", 1, at)}}); out.Refused != RefusedStaleLoad || out.Items[0].Result != ResultRefused {
		t.Fatalf("a foreign load: %v %q", results(out), out.Refused)
	}
	if _, items, _ := f.s.UsageSeriesOf(f.ctx, "claude:a"); len(items) != 2 || items[1].State != ItemRefused || items[1].Reason != RefusedStaleLoad {
		t.Fatalf("the stale load is not counted: %+v", items)
	}
	// An unknown session stores nothing.
	if out := record(t, f, UsageReport{Session: "claude:z", Waiter: "wz", Items: []harness.UsageItem{item("z1", "m", 1, at)}}); out.Refused != RefusedNotRegistered {
		t.Fatalf("an unknown session: %q", out.Refused)
	}
	if _, _, err := f.s.UsageSeriesOf(f.ctx, "claude:z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown session has a series: %v", err)
	}
	// Without a waiter: a registered session that is not retired.
	if out := record(t, f, UsageReport{Session: "claude:a", Items: []harness.UsageItem{item("n1", "m", 1, at)}}); out.Refused != RefusedRetired {
		t.Fatalf("a retired session without loads: %q", out.Refused)
	}
	if out := record(t, f, UsageReport{Session: "claude:c", Items: []harness.UsageItem{item("n2", "m", 1, at)}}); out.Refused != "" {
		t.Fatalf("a registered session without loads: %q", out.Refused)
	}
	// The history keeps the newest eight loads; an older one is stale.
	for i := range 9 {
		registerLoad(t, f, "claude:c", "l"+string(rune('0'+i)))
	}
	loads, err := f.s.UsageLoads(f.ctx, "claude:c")
	if err != nil || len(loads) != usageLoadsKept || loads[0] != "l8" {
		t.Fatal(loads, err)
	}
	if out := record(t, f, UsageReport{Session: "claude:c", Waiter: "wc", Items: []harness.UsageItem{item("c2", "m", 1, at)}}); out.Refused != RefusedStaleLoad {
		t.Fatalf("a pruned load: %q", out.Refused)
	}
}

// With Hold: a report before its registration, a repeat, another refusal.
func TestUsageHold(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:a", "wa")
	at := time.Now()
	spool := func(name, session, waiter, key string, hold bool) UsageRecorded {
		t.Helper()
		out, err := f.s.RecordUsageItems(f.ctx, UsageReport{Session: session, Harness: "claude", Waiter: waiter, Origin: OriginSpool, Spool: name,
			Projection: "p.1", Cut: 1, Hold: hold, Items: []harness.UsageItem{item(key, "m", 1, at)}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// A load that has not registered, and a session the ledger does not know.
	for _, c := range []struct{ session, waiter string }{{"claude:a", "w-new"}, {"claude:new", "w-new"}} {
		if out := spool("f-"+c.session, c.session, c.waiter, "k1", true); !out.Held || len(out.Items) != 0 || out.Refused != "" {
			t.Fatalf("%s: %+v", c.session, out)
		}
	}
	if _, items, err := f.s.UsageSeriesOf(f.ctx, "claude:a"); err == nil && len(items) != 0 {
		t.Fatalf("a held report wrote items: %+v", items)
	}
	if st, _ := f.s.UsageSpoolState(f.ctx); len(st.Counts) != 0 {
		t.Fatalf("a held report was counted: %+v", st.Counts)
	}
	// The load registers: the same file is recorded, with its cut.
	registerLoad(t, f, "claude:a", "w-new")
	if out := spool("f-claude:a", "claude:a", "w-new", "k1", true); out.Held || out.Items[0].Result != ResultRecorded {
		t.Fatalf("after the registration: %+v", out)
	}
	if series, _, _ := f.s.UsageSeriesOf(f.ctx, "claude:a"); series.Cut != 1 {
		t.Fatalf("series %+v", series)
	}
	// The same file again is a repeat, held or not; without Hold the
	// unknown session is refused and counted as before.
	if out := spool("f-claude:a", "claude:a", "w-new", "k1", true); out.Held || out.Items[0].Result != ResultRepeat {
		t.Fatalf("a repeat: %+v", out)
	}
	if out := spool("f-claude:new", "claude:new", "w-new", "k1", false); out.Held || out.Refused != RefusedNotRegistered {
		t.Fatalf("an old file: %+v", out)
	}
	if st, _ := f.s.UsageSpoolState(f.ctx); st.Counts[RefusedNotRegistered] != 1 {
		t.Fatalf("counts %+v", st.Counts)
	}
}

func TestUsageLossAndSpoolCounts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:a", "wa")
	for range 2 {
		if refused, err := f.s.RecordUsageLoss(f.ctx, "claude:a", "claude", "lost-1"); err != nil || refused != "" {
			t.Fatal(refused, err)
		}
	}
	series, items, err := f.s.UsageSeriesOf(f.ctx, "claude:a")
	if err != nil || series.LostAt == "" || series.FirstAt != "" || len(items) != 0 {
		t.Fatalf("a flag before the first item: %+v %v", series, err)
	}
	first := series.LostAt
	record(t, f, UsageReport{Session: "claude:a", Waiter: "wa", Items: []harness.UsageItem{item("k1", "m", 1, time.Now())}})
	if _, err := f.s.RecordUsageLoss(f.ctx, "claude:a", "claude", "lost-1"); err != nil {
		t.Fatal(err)
	}
	if series, _, _ = f.s.UsageSeriesOf(f.ctx, "claude:a"); series.LostAt != first {
		t.Fatalf("the loss state moved: %q, was %q", series.LostAt, first)
	}
	for range 2 {
		if refused, err := f.s.RecordUsageLoss(f.ctx, "claude:z", "claude", "lost-z"); err != nil || refused != RefusedNotRegistered {
			t.Fatal(refused, err)
		}
	}
	if _, err := f.s.RecordUsageLoss(f.ctx, "", "", "lost-any"); err != nil {
		t.Fatal(err)
	}
	spool := UsageReport{Session: "claude:z", Origin: OriginSpool, Spool: "n1.json", Items: []harness.UsageItem{item("z1", "m", 1, time.Now())}}
	for range 2 {
		record(t, f, spool)
	}
	if err := f.s.CountUsageSpool(f.ctx, "hostile", "", ""); err != nil {
		t.Fatal(err)
	}
	state, err := f.s.UsageSpoolState(f.ctx)
	if err != nil || state.LostAny == "" || state.Counts[RefusedNotRegistered] != 2 || state.Counts["hostile"] != 1 {
		t.Fatalf("spool state %+v %v", state, err)
	}
	// A spool file applied before is a repeat as a whole.
	registerLoad(t, f, "claude:b", "wb")
	ok := UsageReport{Session: "claude:b", Waiter: "wb", Origin: OriginSpool, Spool: "n2.json", Cut: 1, Items: []harness.UsageItem{item("b1", "m", 1, time.Now())}}
	record(t, f, ok)
	if out := record(t, f, ok); out.Items[0].Result != ResultRepeat {
		t.Fatalf("a spool file again: %v", results(out))
	}
	if series, _, _ := f.s.UsageSeriesOf(f.ctx, "claude:b"); series.Cut != 1 {
		t.Fatalf("a spool file's cut counted twice: %+v", series)
	}
}

func TestUsageItemNestedCalls(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:n", "wn")
	it := item("k1", "m", 10, time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC))
	it.Usage.Partial, it.Usage.Source = harness.PartialNestedCalls, harness.SourceModelUsage
	if out := record(t, f, UsageReport{Session: "claude:n", Waiter: "wn", Items: []harness.UsageItem{it}}); results(out)[0] != "recorded/recorded/" {
		t.Fatalf("results %v", results(out))
	}
	var partial, source string
	if err := f.s.db.QueryRow(`SELECT partial, source FROM usage_items WHERE key='k1'`).Scan(&partial, &source); err != nil ||
		partial != harness.PartialNestedCalls || source != harness.SourceModelUsage {
		t.Fatalf("stored %q %q %v", partial, source, err)
	}
}
