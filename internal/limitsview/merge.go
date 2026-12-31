package limitsview

import (
	"cmp"
	"slices"
	"time"
)

// unordered is how close two readings' times may be for neither to count as
// the newer one: the Macs' clocks are compared as they are.
const unordered = 2 * time.Minute

// decrease is the drop of a used percent, from the older reading to the
// newer one, that shows two accounts: less is two roundings of one figure.
const decrease = 2

// resetTolerance is how far apart two resets of one window id may be and
// still match.
const resetTolerance = 2 * time.Second

// running is a window of a reading that is evidence of its account: a known
// reset after now, so it runs, that the read's time did not set (the
// unstarted shape) and that is not the epoch (which is before now).
type running struct {
	reset   time.Time
	used    int
	minutes int
}

// runningWindows are a reading's running windows by id at now.
func runningWindows(c candidate, now time.Time) map[string]running {
	out := map[string]running{}
	for _, w := range c.reading.Windows {
		at, err := time.Parse(time.RFC3339Nano, w.ResetsAt)
		if err != nil || !at.After(now) || unstarted(c.observed, w, at) {
			continue
		}
		out[w.ID] = running{reset: at, used: w.UsedPercent, minutes: w.WindowMinutes}
	}
	return out
}

// relate says what two readings of one key show of their accounts. The
// evidence windows are the ids that run on both. A conflict is an evidence
// window whose resets differ by more than resetTolerance, or whose used
// percent on the newer reading is lower by decrease or more (readings within
// unordered of each other have no newer one). A merge needs at least one
// evidence window, no conflict, on each reading one of its longest running
// windows among the evidence, and, when the provider declares its longest
// window (longest minutes), an evidence window of that length on both
// readings: a match of short windows alone (Claude's 5 h resets fall on whole
// hours) never merges, also when neither reading carries the long window's
// reset.
func relate(a, b candidate, ra, rb map[string]running, longest int) (merge, conflict bool) {
	evidence, long := 0, longest <= 0
	for id, x := range ra {
		y, ok := rb[id]
		if !ok {
			continue
		}
		evidence++
		if x.reset.Sub(y.reset).Abs() > resetTolerance || decreased(a.observed, b.observed, x.used, y.used) {
			return false, true
		}
		long = long || x.minutes >= longest && y.minutes >= longest
	}
	return evidence > 0 && long && longestShared(ra, rb) && longestShared(rb, ra), false
}

// decreased says whether the used percent fell by decrease or more from the
// older reading to the newer one; a at time ta, b at tb.
func decreased(ta, tb time.Time, a, b int) bool {
	d := tb.Sub(ta)
	switch {
	case d.Abs() < unordered:
		return false
	case d > 0:
		return a-b >= decrease
	default:
		return b-a >= decrease
	}
}

// longestShared says whether one of the longest running windows of ra runs
// on the other reading too.
func longestShared(ra, rb map[string]running) bool {
	longest := -1
	for _, x := range ra {
		longest = max(longest, x.minutes)
	}
	for id, x := range ra {
		if _, ok := rb[id]; ok && x.minutes == longest {
			return true
		}
	}
	return false
}

// groups splits the readings of one provider and account key into cards.
// Readings stay apart by default; merge pairs join them and the groups are
// the connected components. A component with any conflicting pair becomes
// one card per reading (per machine): no order of the machines decides.
// Nothing is kept between documents. longest is the provider's declared
// longest window in minutes, 0 for none.
func groups(cs []candidate, now time.Time, longest int) [][]candidate {
	cs = slices.Clone(cs)
	slices.SortFunc(cs, func(a, b candidate) int { return cmp.Compare(a.machine.ID, b.machine.ID) })
	rs := make([]map[string]running, len(cs))
	for i, c := range cs {
		rs[i] = runningWindows(c, now)
	}
	parent := make([]int, len(cs))
	for i := range parent {
		parent[i] = i
	}
	var root func(int) int
	root = func(i int) int {
		for parent[i] != i {
			i = parent[i]
		}
		return i
	}
	conflict := map[[2]int]bool{}
	for i := range cs {
		for j := i + 1; j < len(cs); j++ {
			m, c := relate(cs[i], cs[j], rs[i], rs[j], longest)
			if c {
				conflict[[2]int{i, j}] = true
			}
			if m {
				parent[root(j)] = root(i)
			}
		}
	}
	var out [][]candidate
	byRoot := map[int][]int{}
	var roots []int
	for i := range cs {
		r := root(i)
		if byRoot[r] == nil {
			roots = append(roots, r)
		}
		byRoot[r] = append(byRoot[r], i)
	}
	for _, r := range roots {
		members := byRoot[r]
		if vetoed(members, conflict) {
			for _, i := range members {
				out = append(out, []candidate{cs[i]})
			}
			continue
		}
		g := make([]candidate, 0, len(members))
		for _, i := range members {
			g = append(g, cs[i])
		}
		out = append(out, g)
	}
	return out
}

// vetoed says whether two members of a component conflict.
func vetoed(members []int, conflict map[[2]int]bool) bool {
	for x, i := range members {
		for _, j := range members[x+1:] {
			if conflict[[2]int{i, j}] {
				return true
			}
		}
	}
	return false
}
