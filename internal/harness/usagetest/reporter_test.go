package usagetest

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestReporterConformance(t *testing.T) {
	t.Parallel()
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	// The synthetic decoder maps each count to its own kind.
	depends := map[string][]string{"usage.input": {"input"}, "usage.output": {"output"}, "usage.cacheRead": {"cache_read"}, "usage.cacheWrite": {"cache_write"}}
	want := map[string]ReporterFixture{
		"item.json": {Depends: depends, Item: harness.UsageItem{Key: "t1", Turn: "t1", At: at("2026-11-12T10:00:00Z"), Usage: harness.TurnUsage{Models: []harness.ModelUsage{{
			Model: "model-a", ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn, Input: Reported(100), Output: Reported(20),
			CacheRead: Reported(300), CacheWrite: Reported(40), Reasoning: NotGiven}}}}},
		"compaction.json": {Depends: depends, Item: harness.UsageItem{Key: "c1", At: at("2026-11-12T10:05:00Z"), Usage: harness.TurnUsage{Models: []harness.ModelUsage{{
			ModelFrom: harness.ModelFromUnknown, Use: harness.UseCompaction, Input: Reported(10), Output: Reported(2),
			CacheRead: Reported(0), CacheWrite: Reported(0), Reasoning: NotGiven}}}}},
	}
	for _, kind := range []harness.Kind{harness.Pull, harness.Push} {
		r := Synthetic{PluginName: "synthetic", PluginKind: kind}
		t.Run(string(kind), func(t *testing.T) { RunReporter(t, r, "testdata/synthetic", want) })
		reg, err := harness.NewRegistry(r)
		if err != nil {
			t.Fatal(err)
		}
		for key, found := range map[string]bool{"synthetic:s1": true, "synthetic:": false, "synthetic": false, "other:s1": false, "": false} {
			if _, ok := reg.UsageReporterOf(key); ok != found {
				t.Fatalf("%q: found %v", key, ok)
			}
		}
	}
	// The use vocabulary is closed.
	for _, use := range []string{harness.UseTurn, harness.UseSubagent, harness.UseCompaction, harness.UseFollowUp} {
		if !harness.ValidUse(use) {
			t.Fatal(use)
		}
	}
	if harness.ValidUse("side_call") || harness.ValidUse("") {
		t.Fatal("a use outside the vocabulary")
	}
	// An item's identity has its bounds.
	long := string(make([]byte, harness.MaxUsageKey+1))
	for _, it := range []harness.UsageItem{{}, {Key: long}, {Key: "k", Agent: long}, {Key: "k", Turn: long}} {
		if it.Valid() {
			t.Fatalf("%+v is valid", it)
		}
	}
}

// fiveKinds is a reporter for the table's own test: one count per kind,
// all five given. fault, when set, changes its decoded row given which
// counts were kept.
type fiveKinds struct {
	Synthetic
	fault func(row *harness.ModelUsage, kept map[string]bool)
}

var fivePaths = [5]string{"n.input", "n.output", "n.cacheRead", "n.cacheWrite", "n.reasoning"}

func (fiveKinds) ReportProjection() harness.UsageProjection {
	p := harness.UsageProjection{ID: "five.1", Paths: []harness.UsagePath{{Path: "key", Type: harness.SlotString}}}
	for _, path := range fivePaths {
		p.Paths = append(p.Paths, harness.UsagePath{Path: path, Type: harness.SlotNumber})
	}
	return p
}

func (fiveKinds) ReportDeclares() harness.UsageDeclaration {
	return harness.UsageDeclaration{Projection: "five.1", Kinds: harness.TokenKinds[:]}
}

func (f fiveKinds) DecodeUsageReport(env harness.ReportEnvelope, kept []harness.UsageValue) (harness.UsageItem, bool) {
	item := harness.UsageItem{}
	numbers, have := map[string]string{}, map[string]bool{}
	for _, v := range kept {
		if v.String != nil && v.Path == "key" {
			item.Key = *v.String
		}
		if v.Number != nil {
			numbers[v.Path], have[v.Path] = v.Number.String(), true
		}
	}
	if item.Key == "" {
		return item, false
	}
	if env.Projection != "five.1" {
		item.Usage.Reason = harness.ReasonUnknownProjection
		return item, true
	}
	m := harness.ModelUsage{ModelFrom: harness.ModelFromUnknown, Use: harness.UseTurn}
	counts := [5]*harness.TokenCount{&m.Input, &m.Output, &m.CacheRead, &m.CacheWrite, &m.Reasoning}
	for i, path := range fivePaths {
		n, err := strconv.ParseInt(numbers[path], 10, 64)
		if !have[path] || err != nil || n < 0 {
			counts[i].State = harness.TokensUnreadable
			continue
		}
		*counts[i] = Reported(n)
	}
	if f.fault != nil {
		f.fault(&m, have)
	}
	item.Usage = harness.TurnUsage{Decoder: "five.1", Source: harness.SourceUsage, Models: []harness.ModelUsage{m}}
	return item, true
}

// The table checks each omission against the fixture's stated dependents. For
// each of the five kinds, a decoder that reads that missing count as a
// reported 0 and makes another kind unreadable passes every other case, and
// fails the omission cases; so does one that reads a missing count as 0
// alone. The correct decoder passes.
func TestReporterTableCatchesMissingAsZero(t *testing.T) {
	t.Parallel()
	depends := map[string][]string{}
	for i, path := range fivePaths {
		depends[path] = []string{harness.TokenKinds[i]}
	}
	want := map[string]ReporterFixture{"zero.json": {Depends: depends, Item: harness.UsageItem{Key: "z1", Usage: harness.TurnUsage{Models: []harness.ModelUsage{{
		ModelFrom: harness.ModelFromUnknown, Use: harness.UseTurn, Input: Reported(0), Output: Reported(0), CacheRead: Reported(0),
		CacheWrite: Reported(0), Reasoning: Reported(0)}}}}}}
	verdicts := func(r harness.UsageReporter) (omissions, others []error) {
		cases, err := ReporterCases(r, "testdata/five", want)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cases {
			if strings.Contains(c.Name, "a missing count") {
				omissions = append(omissions, c.Check())
			} else {
				others = append(others, c.Check())
			}
		}
		return omissions, others
	}
	plain := Synthetic{PluginName: "five", PluginKind: harness.Pull}
	omissions, others := verdicts(fiveKinds{Synthetic: plain})
	for _, err := range append(omissions, others...) {
		if err != nil {
			t.Fatalf("the correct decoder fails: %v", err)
		}
	}
	for i, path := range fivePaths {
		other := (i + 1) % 5
		for name, fault := range map[string]func(*harness.ModelUsage, map[string]bool){
			"zero, and another kind unreadable": func(m *harness.ModelUsage, have map[string]bool) {
				if !have[path] {
					*kindOf(m, i) = Reported(0)
					*kindOf(m, other) = harness.TokenCount{State: harness.TokensUnreadable}
				}
			},
			"zero": func(m *harness.ModelUsage, have map[string]bool) {
				if !have[path] {
					*kindOf(m, i) = Reported(0)
				}
			},
		} {
			omissions, others := verdicts(fiveKinds{Synthetic: plain, fault: fault})
			for _, err := range others {
				if err != nil {
					t.Fatalf("%s, %s: a case other than omission fails: %v", harness.TokenKinds[i], name, err)
				}
			}
			for _, err := range omissions {
				if err == nil {
					t.Fatalf("%s, %s: an omission case passes a missing count read as 0", harness.TokenKinds[i], name)
				}
			}
		}
	}
	// A fixture whose dependents miss a count, or name a count it does not
	// keep, is refused before any case runs.
	short := map[string][]string{"n.input": {"input"}}
	if _, err := ReporterCases(fiveKinds{Synthetic: plain}, "testdata/five", map[string]ReporterFixture{"zero.json": {Item: want["zero.json"].Item, Depends: short}}); err == nil {
		t.Fatal("a count without dependents is taken")
	}
	extra := map[string][]string{"n.other": {"input"}}
	for k, v := range depends {
		extra[k] = v
	}
	if _, err := ReporterCases(fiveKinds{Synthetic: plain}, "testdata/five", map[string]ReporterFixture{"zero.json": {Item: want["zero.json"].Item, Depends: extra}}); err == nil {
		t.Fatal("a dependent of a count the fixture does not keep is taken")
	}
}

func kindOf(m *harness.ModelUsage, i int) *harness.TokenCount {
	return [5]*harness.TokenCount{&m.Input, &m.Output, &m.CacheRead, &m.CacheWrite, &m.Reasoning}[i]
}

func TestDeclarationsAreKnown(t *testing.T) {
	if err := Declared(Synthetic{}.ReportDeclares()); err != nil {
		t.Fatal(err)
	}
	if err := Declared(harness.UsageDeclaration{NotCounted: []string{harness.NotCountedSideCalls, harness.NotCountedNestedCalls},
		ModelUnknown: map[string]string{harness.UseCompaction: "why"}, AsObserved: true}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []harness.UsageDeclaration{{NotCounted: []string{"advisor_messages"}}, {NotCounted: []string{"Not A Name"}},
		{ModelUnknown: map[string]string{"request": "why"}}} {
		if Declared(d) == nil {
			t.Fatalf("%+v passed", d)
		}
	}
}
