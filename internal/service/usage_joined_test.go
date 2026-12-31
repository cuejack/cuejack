package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// bothPlugin is one synthetic harness on both paths: its executor turns
// have a projection ("fake", the fixture profile's provider) and its own
// sessions report items. Its two declarations can change, as a later
// release of a plugin would change them.
type bothPlugin struct {
	usagetest.Synthetic
	turns, items *harness.UsageDeclaration
}

func (bothPlugin) UsageProjection() harness.UsageProjection { return harness.UsageProjection{} }
func (b bothPlugin) UsageReports() harness.UsageDeclaration { return *b.turns }
func (bothPlugin) DecodeTurnUsage(harness.TurnEnvelope, []harness.UsageValue) harness.TurnUsage {
	return harness.TurnUsage{}
}
func (b bothPlugin) ReportDeclares() harness.UsageDeclaration { return *b.items }

// openBoth is a service whose one harness "fake" runs executors and has a
// joined session fake:s1; "other" is a second reporter with other:s1.
func openBoth(t *testing.T) (*Service, *task.Store, bothPlugin) {
	t.Helper()
	return bothOn(t, openFresh(t))
}

// bothOn is openBoth on ledger s.
func bothOn(t *testing.T, s *task.Store) (*Service, *task.Store, bothPlugin) {
	t.Helper()
	p := bothPlugin{Synthetic: usagetest.Synthetic{PluginName: "fake", PluginKind: harness.Push},
		turns: &harness.UsageDeclaration{NotCounted: []string{harness.NotCountedAfterTurn}, Includes: []string{harness.IncludesSubagents}},
		items: &harness.UsageDeclaration{NotCounted: []string{harness.NotCountedSideCalls, harness.NotCountedNestedCalls}, AsObserved: true,
			ModelUnknown: map[string]string{harness.UseCompaction: "a sentence of the plugin that no read shows"}}}
	reg, err := newRegistry(stubPlugin{}, p, usagetest.Synthetic{PluginName: "other", PluginKind: harness.Push})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fake", "other"} {
		if _, _, err := s.RegisterSessionWaiter(context.Background(), name+":s1", "load-"+name, &task.AgentRegistration{Harness: name, Surface: "cli", NativeKey: "s1", Cwd: "/joined/" + name, Repository: "/joined/" + name}); err != nil {
			t.Fatal(err)
		}
	}
	return New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), reg), s, p
}

// turnOf is an executor turn's usage as the executor's import gives it:
// with the declaration that the provider's plugin has now.
func (b bothPlugin) turnOf(rows ...harness.ModelUsage) *task.ObservedUsage {
	u := reported(rows...)
	declared := b.UsageReports().Recorded()
	u.Declared = &declared
	return u
}

// joinedItem is one forwarded item of the synthetic reporter.
func joinedItem(key, at, model, kind, agent string, input, output any) json.RawMessage {
	doc := map[string]any{"key": key, "turn": "turn-" + key, "at": at, "kind": kind, "usage": map[string]any{"input": input, "output": output, "cacheRead": 0, "cacheWrite": 0}}
	if model != "" {
		doc["model"] = model
	}
	if agent != "" {
		doc["agent"] = agent
	}
	raw, _ := json.Marshal(doc)
	return raw
}

var spoolSeq atomic.Int64

// reportItems applies one spool file with items of session.
func reportItems(t *testing.T, svc *Service, session string, items ...json.RawMessage) {
	t.Helper()
	n := spoolSeq.Add(1)
	body, _ := json.Marshal(SpoolReport{Tokens: *tokens(session, items...)})
	if wait, err := svc.ApplySpoolReport(context.Background(), spoolName(1000+int(n)), body, false); err != nil || wait {
		t.Fatal(wait, err)
	}
}

func groupsOf(t *testing.T, svc *Service, by string) map[string]UsageGroup {
	t.Helper()
	a, err := svc.Usage(context.Background(), Owner, UsageQuery{By: by, Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]UsageGroup{}
	for _, g := range a.Groups {
		out[g.Key] = g
	}
	return out
}

func TestUsageBothSources(t *testing.T) {
	t.Parallel()
	svc, s, p := openBoth(t)
	ctx := context.Background()
	tk := delegate(t, svc, "me", "k1")
	usageTurn(t, s, tk, p.turnOf(row("model-a", 10, 20)), false)
	reportItems(t, svc, "fake:s1",
		joinedItem("z", "2025-03-12T10:09:00Z", "model-a", "turn", "", 100, 1),
		joinedItem("a", "2025-03-11T23:59:59Z", "model-b", "turn", "agent-1", 200, 2),
		joinedItem("c", "2025-03-12T10:05:00Z", "", "compaction", "", 400, 4))
	reportItems(t, svc, "other:s1", joinedItem("n1", "2025-03-12T11:00:00Z", "model-c", "turn", "", 800, 8))

	a, err := svc.Usage(ctx, Owner, UsageQuery{})
	if err != nil || a.Total.Records != 5 || *a.Total.Input.Tokens != 1510 || *a.Total.Output.Tokens != 35 || len(a.Total.UnknownRecords) != 0 {
		t.Fatalf("total = %+v, %v", a.Total, err)
	}
	for by, want := range map[string]map[string]int64{
		UsageByHarness:    {"fake": 710, "other": 800},
		UsageByProvider:   {"fake": 710, "other": 800},
		UsageByUse:        {harness.UseTurn: 910, harness.UseSubagent: 200, harness.UseCompaction: 400},
		UsageByModel:      {"model-a": 110, "model-b": 200, "model-c": 800, "": 400},
		UsageBySession:    {"fake:s1": 700, "other:s1": 800},
		UsageByRepository: {"/joined/fake": 700, "/joined/other": 800},
		UsageByDay:        {"2025-03-11": 200, "2025-03-12": 1300},
		UsageByTask:       {tk.ID: 10, "": 1500},
	} {
		got := groupsOf(t, svc, by)
		var sum int64
		for key, g := range got {
			sum += *g.Input.Tokens
			if n, ok := want[key]; ok && *g.Input.Tokens != n {
				t.Fatalf("by %s: %q = %d, want %d", by, key, *g.Input.Tokens, n)
			}
		}
		// Each group named here exists; the executor turn's own key (its
		// session, its repository, its day) is one more.
		for key := range want {
			if _, ok := got[key]; !ok {
				t.Fatalf("by %s: no group %q in %v", by, key, got)
			}
		}
		if sum != 1510 {
			t.Fatalf("by %s: groups sum to %d", by, sum)
		}
	}
	// A range selects an item by its observation's time.
	day, err := svc.Usage(ctx, Owner, UsageQuery{Since: "2025-03-12T00:00:00Z", Until: "2025-03-12T10:30:00Z"})
	if err != nil || day.Total.Records != 2 || *day.Total.Input.Tokens != 500 {
		t.Fatalf("a range = %+v, %v", day.Total, err)
	}
	// An agent reads its tasks' turns; a task's view reads the task.
	me, err := svc.Usage(ctx, Agent, UsageQuery{Originator: "me"})
	if err != nil || me.Total.Records != 1 || *me.Total.Input.Tokens != 10 || me.Declared.AsObserved != 0 {
		t.Fatalf("an agent's read = %+v, %v", me.Total, err)
	}
	if d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "me"}); err != nil || d.Usage.Total.Records != 1 || *d.Usage.Total.Input.Tokens != 10 {
		t.Fatalf("a task's view = %+v, %v", d.Usage, err)
	}
}

// This is the ledger's rule for registrations, not the mechanism that keeps an
// executor's usage in one source: that is the executor marker
// (TestExecutorMarkerPublishesNothing).
func TestUsageNoDoubleCount(t *testing.T) {
	t.Parallel()
	svc, s, p := openBoth(t)
	ctx := context.Background()
	tk := delegate(t, svc, "me", "k1")
	usageTurn(t, s, tk, p.turnOf(row("model-a", 10, 20)), false)
	// The same spend, sent again as an item of the executor's own harness
	// session: its hook fired without the executor's environment.
	body, _ := json.Marshal(SpoolReport{Tokens: *tokens("fake:executor-thread", joinedItem("n1", "2026-11-12T10:00:00Z", "model-a", "turn", "", 10, 20))})
	if wait, err := svc.ApplySpoolReport(ctx, spoolName(1), body, true); err != nil || !wait {
		t.Fatalf("a young report of an unregistered session: wait %v, %v", wait, err)
	}
	if wait, err := svc.ApplySpoolReport(ctx, spoolName(1), body, false); err != nil || wait {
		t.Fatal(wait, err)
	}
	if _, _, err := s.UsageSeriesOf(ctx, "fake:executor-thread"); err != task.ErrNotFound {
		t.Fatalf("the refused report made a series: %v", err)
	}
	a, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageBySession})
	if err != nil || a.Total.Records != 1 || *a.Total.Input.Tokens != 10 || *a.Total.Output.Tokens != 20 || len(a.Groups) != 1 {
		t.Fatalf("total = %+v, groups %+v, %v", a.Total, a.Groups, err)
	}
	if loss := a.Machines[0].Loss; len(loss) != 1 || loss[0] != (UsageLoss{Evidence: UsageLossRefused, Scope: UsageScopeOutside, Reason: task.RefusedNotRegistered, Harness: "fake", Count: 1}) {
		t.Fatalf("loss = %+v", loss)
	}
	// The executor's session can hold a delivery address (a relayed
	// executor with nested delegation). An address alone is no joined
	// registration: the same report is still refused.
	if _, err := svc.RegisterOriginator(ctx, Agent, RegisterRequest{Originator: "fake:executor-thread", Address: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	root, _ := json.Marshal(SpoolReport{Tokens: *tokens("fake:executor-thread", joinedItem("root", "2026-11-12T10:00:01Z", "model-a", "turn", "", 10, 20))})
	if wait, err := svc.ApplySpoolReport(ctx, spoolName(2), root, false); err != nil || wait {
		t.Fatalf("a report of a session with an address alone: wait %v, %v", wait, err)
	}
	if a, _ = svc.Usage(ctx, Owner, UsageQuery{}); a.Total.Records != 1 || *a.Total.Input.Tokens != 10 {
		t.Fatalf("a session with an address alone is counted: %+v", a.Total)
	}
	if loss := a.Machines[0].Loss; len(loss) != 1 || loss[0] != (UsageLoss{Evidence: UsageLossRefused, Scope: UsageScopeOutside, Reason: task.RefusedNotRegistered, Harness: "fake", Count: 2}) {
		t.Fatalf("loss = %+v", loss)
	}
	// The joined session of the same harness still counts, once.
	reportItems(t, svc, "fake:s1", joinedItem("n1", "2026-11-12T10:00:00Z", "model-a", "turn", "", 7, 1))
	if a, _ = svc.Usage(ctx, Owner, UsageQuery{}); a.Total.Records != 2 || *a.Total.Input.Tokens != 17 {
		t.Fatalf("with a joined session = %+v", a.Total)
	}
}

func TestUsageSumsAreChecked(t *testing.T) {
	t.Parallel()
	svc, s, p := openBoth(t)
	ctx := context.Background()
	total := func() UsageSum {
		t.Helper()
		a, err := svc.Usage(ctx, Owner, UsageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return a.Total
	}
	if e := total(); e.Input.Tokens != nil || e.Input.Partial || e.Records != 0 {
		t.Fatalf("empty = %+v", e)
	}
	// Whole counts: input, output, cache write. The fixture row's cache
	// read is unreadable and its reasoning not given.
	usageTurn(t, s, delegate(t, svc, "me", "k1"), p.turnOf(row("model-a", 10, 20)), false)
	reportItems(t, svc, "fake:s1", joinedItem("ok", "2026-11-12T10:00:00Z", "model-a", "turn", "", 5, 5))
	tt := total()
	if *tt.Input.Tokens != 15 || tt.Input.Partial || tt.Output.Partial || !tt.CacheRead.Partial || tt.CacheRead.Incomplete != 1 ||
		*tt.CacheRead.Tokens != 0 || !tt.Reasoning.Partial || tt.Reasoning.NotGiven != 2 || tt.Reasoning.Tokens != nil {
		t.Fatalf("counts = %+v", tt)
	}
	raw, _ := json.Marshal(tt.Input)
	if string(raw) != `{"tokens":15,"partial":false,"incomplete":0,"notGiven":0}` {
		t.Fatalf("a whole kind = %s", raw)
	}
	// A count of the wrong type is unreadable: its row adds no number for
	// that kind, and the kind is partial.
	reportItems(t, svc, "fake:s1", joinedItem("bad", "2026-11-12T10:00:00Z", "model-a", "turn", "", "x", "y"))
	tt = total()
	if tt.Records != 3 || *tt.Input.Tokens != 15 || tt.Input.Incomplete != 1 || !tt.Input.Partial || !tt.Output.Partial || tt.UnknownRecords != nil {
		t.Fatalf("a count that is unreadable = %+v", tt)
	}
	// The ledger's other item states, read through the fold.
	var sum UsageSum
	n := int64(9)
	rows := []task.ModelUsage{{Input: task.TokenCount{State: harness.TokensReported, Tokens: &n}}}
	for _, state := range []string{task.UsageUnreadable, task.UsageUnattributed, task.UsageRefused, task.UsageRecovered} {
		sum.add(task.UsageRecord{State: state, Models: rows}, nil)
	}
	if sum.Records != 4 || sum.Input.Tokens != nil || !sum.Input.Partial || !sum.Reasoning.Partial || len(sum.UnknownRecords) != 4 ||
		sum.UnknownRecords[task.UsageUnattributed] != 1 || sum.UnknownRecords[task.UsageRefused] != 1 {
		t.Fatalf("records without numbers = %+v", sum)
	}
	// A partial record and a 0 under the caveat.
	sum = UsageSum{}
	zero := int64(0)
	sum.add(task.UsageRecord{State: task.UsageReported, Partial: harness.PartialNestedCalls, Models: rows}, nil)
	if !sum.Input.Partial || *sum.Input.Tokens != 9 || sum.PartialRecords[harness.PartialNestedCalls] != 1 {
		t.Fatalf("a partial record = %+v", sum)
	}
	sum = UsageSum{}
	sum.add(task.UsageRecord{State: task.UsageReported, Caveat: harness.CaveatZeroOrMissing, Models: []task.ModelUsage{{
		Input:  task.TokenCount{State: harness.TokensReported, Tokens: &n},
		Output: task.TokenCount{State: harness.TokensReported, Tokens: &zero}}}}, nil)
	if sum.Input.Partial || !sum.Output.Partial || *sum.Output.Tokens != 0 {
		t.Fatalf("a 0 under the caveat = %+v", sum)
	}
	// Overflow, on both sources: the stored numbers are each valid.
	usageTurn(t, s, delegate(t, svc, "me", "k2"), p.turnOf(row("model-a", math.MaxInt64-10, 1)), false)
	reportItems(t, svc, "other:s1", joinedItem("big", "2026-11-12T10:00:00Z", "model-a", "turn", "", int64(math.MaxInt64-10), 1))
	a, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByHarness})
	if err != nil {
		t.Fatal(err)
	}
	if in := a.Total.Input; in.Tokens != nil || !in.Overflow || !in.Partial || *a.Total.Output.Tokens != 27 {
		t.Fatalf("a sum over the largest number = %+v", a.Total)
	}
	raw, _ = json.Marshal(a.Total.Input)
	if !strings.Contains(string(raw), `"tokens":null`) || !strings.Contains(string(raw), `"overflow":true`) {
		t.Fatalf("overflow = %s", raw)
	}
	for _, g := range a.Groups {
		// "fake": 15 and the large turn overflow; "other": the large item alone.
		if (g.Key == "fake") != g.Input.Overflow || (g.Key == "other" && *g.Input.Tokens != math.MaxInt64-10) {
			t.Fatalf("group %q = %+v", g.Key, g.Input)
		}
	}
	// A cut's rest carries the overflow, and the order of groups stands.
	few, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByHarness, Limit: 1})
	if err != nil || len(few.Groups) != 1 || few.Rest == nil || few.Groups[0].Key != "fake" || few.Rest.Input.Overflow || !few.Total.Input.Overflow {
		t.Fatalf("limit 1 = %+v rest %+v, %v", few.Groups, few.Rest, err)
	}
	var m KindSum
	m.merge(KindSum{Overflow: true, Partial: true})
	m.merge(KindSum{Tokens: &n})
	if m.Tokens != nil || !m.Overflow || !m.Partial {
		t.Fatalf("merge after overflow = %+v", m)
	}
}

func TestUsageStoredDeclaration(t *testing.T) {
	t.Parallel()
	svc, s, p := openBoth(t)
	ctx := context.Background()
	usageTurn(t, s, delegate(t, svc, "me", "k1"), p.turnOf(row("model-a", 1, 1)), false)
	reportItems(t, svc, "fake:s1", joinedItem("a", "2026-01-12T10:00:00Z", "model-a", "turn", "", 1, 1),
		joinedItem("b", "2026-01-12T10:00:01Z", "", "compaction", "", 1, 1))
	names := func(a UsageAnswer) string {
		var out []string
		for _, n := range a.NotCounted {
			out = append(out, fmt.Sprintf("%s/%s/%d", n.Harness, n.Source, *n.Records))
		}
		return strings.Join(out, " ")
	}
	before, err := svc.Usage(ctx, Owner, UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	const first = "fake/after_turn/1 fake/nested_calls/2 fake/side_calls/2"
	if names(before) != first || before.Declared.Records != 3 || before.Declared.NotRecorded != 0 || before.Declared.AsObserved != 2 ||
		before.Declared.Includes[harness.IncludesSubagents] != 1 || before.Declared.ModelUnknown[harness.UseCompaction] != 2 {
		t.Fatalf("before = %s, %+v", names(before), before.Declared)
	}
	raw, _ := json.Marshal(before)
	if strings.Contains(string(raw), "sentence") {
		t.Fatalf("the answer holds a plugin's sentence: %s", raw)
	}
	// A later release: nested calls are counted now, compactions are not,
	// the turns hold nothing beyond the main loop.
	*p.items = harness.UsageDeclaration{NotCounted: []string{harness.NotCountedCompactions}}
	*p.turns = harness.UsageDeclaration{NotCounted: []string{harness.NotCountedChildThreads}}
	if again, _ := svc.Usage(ctx, Owner, UsageQuery{}); names(again) != first || again.Declared.AsObserved != 2 {
		t.Fatalf("a changed plugin describes the old rows: %s", names(again))
	}
	usageTurn(t, s, delegate(t, svc, "me", "k2"), p.turnOf(row("model-a", 1, 1)), false)
	reportItems(t, svc, "fake:s1", joinedItem("c", "2026-01-13T10:00:00Z", "model-a", "turn", "", 1, 1))
	// A row without a declaration, and a turn without a row.
	if _, err := s.RecordUsageItems(ctx, task.UsageReport{Session: "other:s1", Harness: "other", Origin: task.OriginCall,
		Items: []harness.UsageItem{{Key: "old", Usage: harness.TurnUsage{Source: harness.SourceUsage, Models: []harness.ModelUsage{row("model-a", 1, 1)}}}}}); err != nil {
		t.Fatal(err)
	}
	usageTurn(t, s, delegate(t, svc, "me", "k3"), nil, true)
	after, err := svc.Usage(ctx, Owner, UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(after); got != "fake/after_turn/1 fake/child_threads/1 fake/compactions/1 fake/nested_calls/2 fake/side_calls/2" {
		t.Fatalf("after = %s", got)
	}
	if d := after.Declared; d.Records != 5 || d.NotRecorded != 2 || d.AsObserved != 2 || d.ModelUnknown[harness.UseCompaction] != 2 {
		t.Fatalf("declared = %+v", d)
	}
	// The selection decides: the later day holds only the new item. The
	// days are fixed and past, so no turn of this run is in the range.
	if late, _ := svc.Usage(ctx, Owner, UsageQuery{Since: "2026-01-13T00:00:00Z", Until: "2026-01-14T00:00:00Z"}); names(late) != "fake/compactions/1" {
		t.Fatalf("the later day = %s", names(late))
	}
}

func TestUsageItemsCoverage(t *testing.T) {
	t.Parallel()
	svc, s, _ := openBoth(t)
	ctx := context.Background()
	machine := func(q UsageQuery) UsageMachine {
		t.Helper()
		a, err := svc.Usage(ctx, Owner, q)
		if err != nil {
			t.Fatal(err)
		}
		return a.Machines[0]
	}
	if m := machine(UsageQuery{Since: "2999-01-01T00:00:00Z"}); m.ItemsSince != "" || m.Coverage != UsageCoveragePartial || len(m.Ranges) != 3 || m.Loss != nil {
		t.Fatalf("no item = %+v", m)
	}
	reportItems(t, svc, "fake:s1", joinedItem("a", "2030-01-02T10:00:00Z", "model-a", "turn", "", 1, 1))
	const first = "2030-01-02T10:00:00.000000000Z"
	m := machine(UsageQuery{Since: "2030-01-01T00:00:00Z"})
	if m.ItemsSince != first || m.Coverage != UsageCoveragePartial || len(m.Ranges) != 4 ||
		m.Ranges[2] != (UsageRange{Source: UsageSourceSessionItems, Since: first}) {
		t.Fatalf("a range before the first item = %+v", m)
	}
	if m = machine(UsageQuery{Since: "2030-01-02T10:00:00Z"}); m.Coverage != UsageCoverageComplete || m.Loss != nil {
		t.Fatalf("from the first item = %+v", m)
	}
	// Loss evidence: an item over the bound (cut), one without a key, a
	// flag of the series, a flag of no series, a file that is no report.
	big := joinedItem("big", "2030-01-03T10:00:00Z", strings.Repeat("m", 2000), "turn", "", 1, 1)
	nokey := json.RawMessage(`{"turn":"t","usage":{"input":1}}`)
	reportItems(t, svc, "fake:s1", big, nokey)
	if err := svc.ApplySpoolLoss(ctx, "lost-1", "fake:s1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplySpoolLoss(ctx, "lost-any", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApplySpoolReport(ctx, spoolName(77), []byte(`not json`), false); err != nil {
		t.Fatal(err)
	}
	m = machine(UsageQuery{Since: "2030-01-02T10:00:00Z"})
	if m.Coverage != UsageCoveragePartial || len(m.Loss) != 5 {
		t.Fatalf("with loss = %+v", m)
	}
	want := []UsageLoss{{Evidence: UsageLossCut, Count: 1, Series: 1}, {Evidence: UsageLossUnkeyed, Count: 1, Series: 1},
		{Evidence: UsageLossLost, Series: 1}, {Evidence: UsageLossLostAny}, {Evidence: UsageLossRefused, Reason: spoolInvalid, Count: 1}}
	for i := range want {
		want[i].Scope = UsageScopeCounted
	}
	for i, l := range m.Loss {
		if (i == 2 || i == 3) && l.Since == "" {
			t.Fatalf("loss %d has no time: %+v", i, l)
		}
		l.Since = ""
		if l != want[i] {
			t.Fatalf("loss %d = %+v, want %+v", i, l, want[i])
		}
	}
	// An agent's read and a task's read select no item and state none.
	tk := delegate(t, svc, "me", "k1")
	usageTurn(t, s, tk, reported(row("model-a", 1, 1)), false)
	captured := machine(UsageQuery{}).CapturedSince
	if a, err := svc.Usage(ctx, Agent, UsageQuery{Originator: "me", Since: captured}); err != nil || a.Machines[0].Loss != nil ||
		a.Machines[0].ItemsSince != "" || a.Machines[0].Coverage != UsageCoverageComplete || a.Total.Records != 1 {
		t.Fatalf("an agent's read = %+v, %v", a.Machines, err)
	}
	// Many refusal reasons: the largest stay, the others are one entry.
	refused := map[task.SpoolRefusal]int{}
	for i := range usageRefusedMax + 3 {
		refused[task.SpoolRefusal{Reason: fmt.Sprintf("reason_%02d", i)}] = 100 - i
	}
	loss := usageLoss(task.UsageItemsRead{Refused: refused})
	if len(loss) != usageRefusedMax+1 || loss[0].Reason != "reason_00" || loss[usageRefusedMax] != (UsageLoss{Evidence: UsageLossRefused, Scope: UsageScopeCounted, Reason: "other", Count: 84 + 83 + 82}) {
		t.Fatalf("refusals = %+v", loss)
	}
	// A refusal outside the scope keeps its plugin; a gap is counted by reason,
	// its plugins summed.
	loss = usageLoss(task.UsageItemsRead{Refused: map[task.SpoolRefusal]int{
		{Reason: task.RefusedNotRegistered, Harness: "codex"}: 47, {Reason: task.RefusedNotRegistered}: 3,
		{Reason: "invalid", Harness: "codex"}: 2, {Reason: "invalid"}: 1}})
	want = []UsageLoss{{Evidence: UsageLossRefused, Scope: UsageScopeCounted, Reason: "invalid", Count: 3},
		{Evidence: UsageLossRefused, Scope: UsageScopeOutside, Reason: task.RefusedNotRegistered, Harness: "codex", Count: 47},
		{Evidence: UsageLossRefused, Scope: UsageScopeOutside, Reason: task.RefusedNotRegistered, Count: 3}}
	if !reflect.DeepEqual(loss, want) {
		t.Fatalf("refusals by plugin = %+v", loss)
	}
}

func TestUsageDayCutKeepsNewest(t *testing.T) {
	t.Parallel()
	svc, _, _ := openBoth(t)
	var items []json.RawMessage
	for day := 1; day <= 9; day++ {
		// The oldest days are the largest.
		items = append(items, joinedItem(fmt.Sprint("d", day), fmt.Sprintf("2026-11-%02dT10:00:00Z", day), "model-a", "turn", "", 1000-day, 1))
	}
	reportItems(t, svc, "fake:s1", items...)
	a, err := svc.Usage(context.Background(), Owner, UsageQuery{By: UsageByDay, Limit: 3})
	if err != nil || len(a.Groups) != 3 || !reflect.DeepEqual(*a.GroupsCut, UsageCut{Shown: 3, Of: 9, Reason: "limit", Kept: "newest", From: "2026-11-07"}) ||
		a.Groups[0].Key != "2026-11-07" || a.Groups[2].Key != "2026-11-09" || a.Rest.Records != 6 || *a.Rest.Input.Tokens != 6000-21 {
		t.Fatalf("days = %+v, cut %+v, rest %+v, %v", a.Groups, a.GroupsCut, a.Rest, err)
	}
	// The size bound keeps the newest too.
	FitUsage(&a, 0, func(u UsageAnswer) int { return len(u.Groups) - 1 })
	if len(a.Groups) != 1 || a.Groups[0].Key != "2026-11-09" || a.GroupsCut.Reason != "size" || a.GroupsCut.Of != 9 || a.Rest.Records != 8 {
		t.Fatalf("after the size cut = %+v, %+v", a.Groups, a.GroupsCut)
	}
	if b, _ := svc.Usage(context.Background(), Owner, UsageQuery{By: UsageBySession, Limit: 1}); b.GroupsCut != nil && b.GroupsCut.Kept != "largest" {
		t.Fatalf("sessions = %+v", b.GroupsCut)
	}
}

func TestUsageOutsideRefusalsKeepCoverage(t *testing.T) {
	t.Parallel()
	svc, _, _ := openBoth(t)
	ctx := context.Background()
	reportItems(t, svc, "fake:s1", joinedItem("a", "2030-01-02T10:00:00Z", "model-a", "turn", "", 1, 1))
	apply := func(name int, session string) {
		t.Helper()
		body, _ := json.Marshal(SpoolReport{Tokens: *tokens(session, joinedItem("x", "2030-01-03T10:00:00Z", "model-a", "turn", "", 5, 5))})
		if wait, err := svc.ApplySpoolReport(ctx, spoolName(name), body, false); err != nil || wait {
			t.Fatal(wait, err)
		}
	}
	apply(1, "fake:unknown")
	apply(2, "fake:unknown-2")
	apply(4, "stub:not-a-reporter")
	a, err := svc.Usage(ctx, Owner, UsageQuery{Since: "2030-01-02T10:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	m := a.Machines[0]
	// A refusal of a known plugin names it; with no plugin, none.
	want := []UsageLoss{{Evidence: UsageLossRefused, Scope: UsageScopeOutside, Reason: task.RefusedNotRegistered, Harness: "fake", Count: 2},
		{Evidence: UsageLossRefused, Scope: UsageScopeOutside, Reason: spoolNotReporter, Count: 1}}
	if m.Coverage != UsageCoverageComplete || len(m.Loss) != 2 || m.Loss[0] != want[0] || m.Loss[1] != want[1] ||
		a.Total.Records != 1 || *a.Total.Input.Tokens != 1 {
		t.Fatalf("only refusals outside the scope: %+v, total %+v", m, a.Total)
	}
	// One gap of the counted scope: a file that is no report. Its session
	// is not known, so it is not outside the scope.
	if _, err := svc.ApplySpoolReport(ctx, spoolName(5), []byte(`not json`), false); err != nil {
		t.Fatal(err)
	}
	for _, since := range []string{"2030-01-02T10:00:00Z", "2999-01-01T00:00:00Z"} {
		b, err := svc.Usage(ctx, Owner, UsageQuery{Since: since})
		if err != nil || b.Machines[0].Coverage != UsageCoveragePartial || len(b.Machines[0].Loss) != 3 ||
			b.Machines[0].Loss[0] != (UsageLoss{Evidence: UsageLossRefused, Scope: UsageScopeCounted, Reason: spoolInvalid, Count: 1}) {
			t.Fatalf("with a gap, since %s: %+v, %v", since, b.Machines[0], err)
		}
	}
	// The classes are a closed list: a reason this daemon does not know
	// is a gap.
	for reason, outside := range map[string]bool{task.RefusedNotRegistered: true, spoolNotReporter: true,
		task.RefusedRetired: false, spoolInvalid: false, "a_later_reason": false} {
		if refusedOutside(reason) != outside {
			t.Fatalf("%s outside = %v", reason, !outside)
		}
	}
}
