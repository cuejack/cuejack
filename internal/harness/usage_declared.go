package harness

import (
	"maps"
	"regexp"
	"slices"
)

// DeclaredUsage is the part of a UsageDeclaration that a reader needs to
// read a stored number honestly. The ledger stores it by value with the
// rows that were captured under it, so a later change of a plugin does not
// describe old rows with new words.
type DeclaredUsage struct {
	// NotCounted names the spend that no row of the source holds
	// (NotCounted* names).
	NotCounted []string `json:"notCounted"`
	// Includes names what a row holds beyond the main loop's own calls
	// (Includes* names).
	Includes []string `json:"includes"`
	// ModelUnknown names the uses (Use* names) whose rows can have no
	// model.
	ModelUnknown []string `json:"modelUnknown"`
	// AsObserved says that a row is an observation of an integration, not
	// of an upstream event: a total of such rows is not proved complete
	// and is not a lower bound.
	AsObserved bool `json:"asObserved"`
}

// MaxDeclaredNames bounds each list of a DeclaredUsage.
const MaxDeclaredNames = 16

var declaredName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Recorded is the declaration's stored form.
func (d UsageDeclaration) Recorded() DeclaredUsage {
	list := func(names []string) []string {
		out := slices.Clone(names)
		slices.Sort(out)
		out = slices.Compact(out)
		if out == nil {
			out = []string{}
		}
		return out
	}
	return DeclaredUsage{NotCounted: list(d.NotCounted), Includes: list(d.Includes),
		ModelUnknown: list(slices.Collect(maps.Keys(d.ModelUnknown))), AsObserved: d.AsObserved}
}

// Valid reports whether d is a stored form: each list is not nil, sorted
// without a repeat, of at most MaxDeclaredNames lowercase names of 1 to 32
// bytes. It does not check that a name is known: the ledger keeps a name
// of a later vocabulary; the conformance tables check the plugins.
func (d DeclaredUsage) Valid() bool {
	for _, names := range [][]string{d.NotCounted, d.Includes, d.ModelUnknown} {
		if names == nil || len(names) > MaxDeclaredNames {
			return false
		}
		for i, n := range names {
			if !declaredName.MatchString(n) || (i > 0 && names[i-1] >= n) {
				return false
			}
		}
	}
	return true
}

// Known returns the first name of d that is in no vocabulary of this
// package, or "": a plugin declares only names that a read can give
// without a harness's own words.
func (d DeclaredUsage) Known() string {
	for _, n := range d.NotCounted {
		switch n {
		case NotCountedAfterTurn, NotCountedChildThreads, NotCountedSideCalls, NotCountedCompactions, NotCountedNestedCalls,
			NotCountedCacheWritePremium:
		default:
			return n
		}
	}
	for _, n := range d.Includes {
		if n != IncludesSubagents && n != IncludesSideCalls {
			return n
		}
	}
	for _, n := range d.ModelUnknown {
		if !ValidUse(n) {
			return n
		}
	}
	return ""
}
