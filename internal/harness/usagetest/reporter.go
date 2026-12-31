package usagetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// RunReporter runs the conformance cases of harness.UsageReporter for r with
// the item fixtures in dir: each file one item as the integration forwards
// it, from a live probe for a real plugin. want holds, by file name, each
// fixture's decoded item and its omission expectations (ReporterFixture). The
// same cases hold for every implementation: no kind is 0 when it is missing;
// the declaration is what the decoder gives; every row has its use; a value
// it cannot read is unreadable, never guessed.
func RunReporter(t *testing.T, r harness.UsageReporter, dir string, want map[string]ReporterFixture) {
	cases, err := ReporterCases(r, dir, want)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if err := c.Check(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// ReporterFixture is what a plugin's test states of one fixture file.
type ReporterFixture struct {
	// Item is the item the fixture decodes to. It has one token row: the
	// table's omission check is for items of one row.
	Item harness.UsageItem
	// Depends maps every count the fixture keeps (by its projection path)
	// to the token kinds (TokenKinds names) that must not stay reported
	// when that count is absent: the kind it is, and every kind computed
	// from it (an input that subtracts a cache count depends on that
	// count too). The plugin's author writes it from the decoder's
	// mapping; the table checks it exactly.
	Depends map[string][]string
}

// ReporterCase is one case of the reporter conformance table; Check
// returns why the reporter fails it.
type ReporterCase struct {
	Name  string
	Check func() error
}

// Declared checks the stored form of a declaration: it is valid for the
// ledger and every name is in a vocabulary of the harness package, so a read
// gives it without a harness's own words.
func Declared(d harness.UsageDeclaration) error {
	stored := d.Recorded()
	if !stored.Valid() {
		return fmt.Errorf("the declaration's stored form is not valid: %+v", stored)
	}
	if name := stored.Known(); name != "" {
		return fmt.Errorf("the declaration names %q, which is in no vocabulary", name)
	}
	return nil
}

// Kinds the table names in its messages.
func kindName(i int) string { return harness.TokenKinds[i] }

// ReporterCases are the conformance cases of RunReporter, for a test that
// checks the table itself against a faulty reporter.
func ReporterCases(r harness.UsageReporter, dir string, want map[string]ReporterFixture) ([]ReporterCase, error) {
	projection, declared := r.ReportProjection(), r.ReportDeclares()
	if err := projection.Validate(); err != nil {
		return nil, err
	}
	if declared.Projection != projection.ID {
		return nil, fmt.Errorf("the declaration's projection %q is not %q", declared.Projection, projection.ID)
	}
	for _, k := range declared.Kinds {
		if !slices.Contains(harness.TokenKinds[:], k) {
			return nil, fmt.Errorf("declared kind %q is not a token kind", k)
		}
	}
	if err := Declared(declared); err != nil {
		return nil, err
	}
	if len(want) == 0 {
		return nil, errors.New("no fixture")
	}
	env := harness.ReportEnvelope{Session: r.Name() + ":s", Integration: "conformance", Projection: projection.ID}
	decode := func(kept []harness.UsageValue) (harness.UsageItem, bool) { return r.DecodeUsageReport(env, kept) }
	var cases []ReporterCase
	add := func(name string, check func() error) { cases = append(cases, ReporterCase{name, check}) }
	for _, name := range slices.Sorted(maps.Keys(want)) {
		expected, depends := want[name].Item, want[name].Depends
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if len(raw) > harness.MaxReportItemBytes {
			return nil, fmt.Errorf("%s is over %d bytes", name, harness.MaxReportItemBytes)
		}
		kept, _, cut := projection.Keep(raw, harness.MaxReportKept)
		if cut {
			return nil, fmt.Errorf("%s is cut", name)
		}
		add(name+": the item", func() error {
			item, ok := decode(kept)
			if !ok || !item.Valid() || item.Usage.Check() != "" {
				return fmt.Errorf("item %+v (ok %v): %s", item, ok, item.Usage.Check())
			}
			if item.Key != expected.Key || item.Agent != expected.Agent || item.Turn != expected.Turn || !item.At.Equal(expected.At) ||
				!slices.Equal(item.Usage.Models, expected.Usage.Models) {
				return fmt.Errorf("item\n %+v\nwant\n %+v", item, expected)
			}
			return nil
		})
		add(name+": the declaration is the decoder's output", func() error {
			item, _ := decode(kept)
			for _, m := range item.Usage.Models {
				// Admission: every row has its use, from the vocabulary.
				if m.Use == "" || !harness.ValidUse(m.Use) {
					return fmt.Errorf("row %+v has no use of the vocabulary", m)
				}
				if m.Model != "" && (!declared.PerModel || m.ModelFrom != harness.ModelFromAdapter) {
					return fmt.Errorf("row %+v: the declaration says per model %v", m, declared.PerModel)
				}
				for i, k := range m.Kinds() {
					given := slices.Contains(declared.Kinds, kindName(i))
					if given != (k.State == harness.TokensReported) || (!given && k.State != harness.TokensNotGiven) {
						return fmt.Errorf("row %+v, %s: state %s against the declaration", m, kindName(i), k.State)
					}
				}
			}
			return nil
		})
		// A missing count is never a reported number, 0 included: leaving
		// out each kept count makes exactly the kinds that depend on it
		// not reported, and changes no other kind; for the recorded
		// values and for the same values all 0.
		if err := checkDepends(kept, depends); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, variant := range []struct {
			name string
			kept []harness.UsageValue
		}{{"recorded", kept}, {"zeros", withNumbers(kept, "0")}} {
			add(name+": a missing count is never a number ("+variant.name+")", func() error {
				return checkOmissions(decode, variant.kept, depends)
			})
		}
		add(name+": an unreadable count", func() error {
			for _, bad := range []string{"-1", "1.5", "1e400"} {
				item, _ := decode(withNumbers(kept, bad))
				for _, m := range item.Usage.Models {
					for _, k := range m.Kinds() {
						if k.State == harness.TokensReported {
							return fmt.Errorf("a count of %s is reported: %+v", bad, m)
						}
					}
				}
				if item.Usage.Check() == "" {
					return fmt.Errorf("counts of %s are usable", bad)
				}
			}
			return nil
		})
		add(name+": an unknown projection", func() error {
			other := env
			other.Projection += ".unknown"
			if item, ok := r.DecodeUsageReport(other, kept); ok && item.Usage.Check() == "" {
				return fmt.Errorf("an unknown projection is read: %+v", item)
			}
			return nil
		})
	}
	add("no values", func() error {
		if item, ok := decode(nil); ok && item.Usage.Check() == "" {
			return fmt.Errorf("an empty item is usable: %+v", item)
		}
		return nil
	})
	return cases, nil
}

// withNumbers is kept with every number replaced by number.
func withNumbers(kept []harness.UsageValue, number string) []harness.UsageValue {
	out := slices.Clone(kept)
	for i := range out {
		if out[i].Number != nil {
			n := json.Number(number)
			out[i].Number = &n
		}
	}
	return out
}

// checkDepends checks that depends names every kept count, and only
// those, with token kind names.
func checkDepends(kept []harness.UsageValue, depends map[string][]string) error {
	counts := map[string]bool{}
	for _, v := range kept {
		if v.Number != nil {
			counts[v.Path] = true
			if len(depends[v.Path]) == 0 {
				return fmt.Errorf("the count %s has no dependent kinds", v.Path)
			}
		}
	}
	for path, kinds := range depends {
		if !counts[path] {
			return fmt.Errorf("%s is not a count the fixture keeps", path)
		}
		for _, k := range kinds {
			if !slices.Contains(harness.TokenKinds[:], k) {
				return fmt.Errorf("%s: %q is not a token kind", path, k)
			}
		}
	}
	return nil
}

// checkOmissions leaves out each kept count in turn. The item keeps its
// identity and its one row; exactly the kinds that depend on the count
// are not reported, and every other kind is as it was.
func checkOmissions(decode func([]harness.UsageValue) (harness.UsageItem, bool), kept []harness.UsageValue, depends map[string][]string) error {
	full, _ := decode(kept)
	if len(full.Usage.Models) != 1 {
		return fmt.Errorf("the item has %d rows; the omission check is for one", len(full.Usage.Models))
	}
	was := full.Usage.Models[0].Kinds()
	for i, v := range kept {
		if v.Number == nil {
			continue
		}
		item, ok := decode(slices.Delete(slices.Clone(kept), i, i+1))
		if !ok || len(item.Usage.Models) != 1 {
			return fmt.Errorf("without %s: ok %v, %d rows", v.Path, ok, len(item.Usage.Models))
		}
		for k, c := range item.Usage.Models[0].Kinds() {
			switch {
			case slices.Contains(depends[v.Path], kindName(k)):
				if c.State == harness.TokensReported || c.Value != 0 {
					return fmt.Errorf("without %s: %s = %+v; a missing count reads as a number", v.Path, kindName(k), c)
				}
			case c != was[k]:
				return fmt.Errorf("without %s: %s = %+v, was %+v; it does not depend on %s", v.Path, kindName(k), c, was[k], v.Path)
			}
		}
	}
	return nil
}

// Synthetic is a harness plugin for tests whose sessions report usage items.
// Its kind sets the check: a Pull plugin's sessions have waiters, and their
// spool reports carry the load; a Push one's have none. Its forwarded item:
//
//	{"key", "agent"?, "turn"?, "at"?, "model"?, "kind": "turn"|"compaction",
//	 "usage": {"input", "output", "cacheRead", "cacheWrite"}}
//
// A row is a subagent's when the item names an agent, a compaction's by its
// kind, else the turn's. A missing model is unknown.
type Synthetic struct {
	PluginName string
	PluginKind harness.Kind
}

// SyntheticProjection is the synthetic reporter's projection id.
const SyntheticProjection = "synthetic.1"

func (s Synthetic) Name() string                     { return s.PluginName }
func (s Synthetic) Kind() harness.Kind               { return s.PluginKind }
func (Synthetic) CheckAddress(json.RawMessage) error { return nil }
func (Synthetic) Open(context.Context, harness.Target) (harness.Session, error) {
	return nil, errors.New("a synthetic session takes no deliveries")
}

func (Synthetic) ReportProjection() harness.UsageProjection {
	p := harness.UsageProjection{ID: SyntheticProjection}
	for _, path := range []string{"key", "agent", "turn", "at", "model", "kind"} {
		p.Paths = append(p.Paths, harness.UsagePath{Path: path, Type: harness.SlotString})
	}
	for _, path := range []string{"usage.input", "usage.output", "usage.cacheRead", "usage.cacheWrite"} {
		p.Paths = append(p.Paths, harness.UsagePath{Path: path, Type: harness.SlotNumber})
	}
	return p
}

func (Synthetic) ReportDeclares() harness.UsageDeclaration {
	return harness.UsageDeclaration{Projection: SyntheticProjection, Kinds: []string{"input", "output", "cache_read", "cache_write"}, PerModel: true}
}

func (Synthetic) DecodeUsageReport(env harness.ReportEnvelope, kept []harness.UsageValue) (harness.UsageItem, bool) {
	text, numbers := map[string]string{}, map[string]*json.Number{}
	for _, v := range kept {
		switch {
		case v.String != nil:
			text[v.Path] = *v.String
		case v.Number != nil:
			numbers[v.Path] = v.Number
		}
	}
	item := harness.UsageItem{Key: text["key"], Agent: text["agent"], Turn: text["turn"]}
	if item.Key == "" {
		return harness.UsageItem{}, false
	}
	if env.Projection != SyntheticProjection {
		item.Usage.Reason = harness.ReasonUnknownProjection
		return item, true
	}
	if at, err := time.Parse(time.RFC3339Nano, text["at"]); err == nil {
		item.At = at
	}
	m := harness.ModelUsage{Model: text["model"], ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn}
	switch {
	case text["kind"] == "compaction":
		m.Use = harness.UseCompaction
	case item.Agent != "":
		m.Use = harness.UseSubagent
	}
	if m.Model == "" {
		m.ModelFrom = harness.ModelFromUnknown
	}
	counts := []*harness.TokenCount{&m.Input, &m.Output, &m.CacheRead, &m.CacheWrite}
	for i, path := range []string{"usage.input", "usage.output", "usage.cacheRead", "usage.cacheWrite"} {
		n := numbers[path]
		v, err := int64(0), errors.New("missing")
		if n != nil {
			v, err = strconv.ParseInt(n.String(), 10, 64)
		}
		if err != nil || v < 0 {
			counts[i].State = harness.TokensUnreadable
			continue
		}
		*counts[i] = harness.TokenCount{State: harness.TokensReported, Value: v}
	}
	m.Reasoning.State = harness.TokensNotGiven
	item.Usage = harness.TurnUsage{Decoder: SyntheticProjection, Source: harness.SourceUsage, Models: []harness.ModelUsage{m}}
	return item, true
}
