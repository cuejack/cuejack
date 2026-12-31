package harness

import (
	"slices"
	"testing"
)

func TestDeclaredUsage(t *testing.T) {
	d := UsageDeclaration{Adapters: []string{"a"}, Projection: "p.1", Kinds: []string{"input"}, PerModel: true,
		NotCounted: []string{NotCountedSideCalls, NotCountedCompactions, NotCountedSideCalls}, Includes: []string{IncludesSubagents},
		ModelUnknown: map[string]string{UseTurn: "A sentence of one harness.", UseCompaction: "Another."}, AsObserved: true}
	got := d.Recorded()
	if !slices.Equal(got.NotCounted, []string{NotCountedCompactions, NotCountedSideCalls}) || !slices.Equal(got.Includes, []string{IncludesSubagents}) ||
		!slices.Equal(got.ModelUnknown, []string{UseCompaction, UseTurn}) || !got.AsObserved || !got.Valid() || got.Known() != "" {
		t.Fatalf("stored form = %+v", got)
	}
	if e := (UsageDeclaration{}).Recorded(); e.NotCounted == nil || e.Includes == nil || e.ModelUnknown == nil || !e.Valid() {
		t.Fatalf("an empty declaration = %+v", e)
	}
	many := make([]string, MaxDeclaredNames+1)
	for i := range many {
		many[i] = string(rune('a'+i)) + "x"
	}
	for name, bad := range map[string]DeclaredUsage{
		"a nil list":    {NotCounted: nil, Includes: []string{}, ModelUnknown: []string{}},
		"not sorted":    {NotCounted: []string{"b", "a"}, Includes: []string{}, ModelUnknown: []string{}},
		"a repeat":      {NotCounted: []string{"a", "a"}, Includes: []string{}, ModelUnknown: []string{}},
		"a sentence":    {NotCounted: []string{"Not a name."}, Includes: []string{}, ModelUnknown: []string{}},
		"too many":      {NotCounted: many, Includes: []string{}, ModelUnknown: []string{}},
		"an empty name": {NotCounted: []string{}, Includes: []string{""}, ModelUnknown: []string{}},
	} {
		if bad.Valid() {
			t.Fatalf("%s is valid: %+v", name, bad)
		}
	}
	all := UsageDeclaration{NotCounted: []string{NotCountedAfterTurn, NotCountedChildThreads, NotCountedSideCalls,
		NotCountedCompactions, NotCountedNestedCalls, NotCountedCacheWritePremium}}
	if s := all.Recorded(); s.Known() != "" {
		t.Fatalf("%q is not known", s.Known())
	}
	for _, d := range []UsageDeclaration{{NotCounted: []string{"advisor"}}, {Includes: []string{"everything"}}, {ModelUnknown: map[string]string{"request": "x"}}} {
		if s := d.Recorded(); !s.Valid() || s.Known() == "" {
			t.Fatalf("%+v is known", s)
		}
	}
}
