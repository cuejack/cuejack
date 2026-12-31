package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(command{"usage", "", "Owner only: the tokens used on this machine and its paired machines (--since, --until, --by, --limit, --machine, --json)", tokenUsage})
}

// tokenUsage prints the token usage of this machine and its paired
// machines: the owner's read.
func tokenUsage(ctx context.Context, e *env, args []string) error {
	f := e.flags("usage", ownerOnly)
	since := f.String("since", "", "from this time: a date (YYYY-MM-DD, the start of that day in the zone), an RFC 3339 time or a duration back such as 7d")
	until := f.String("until", "", "before this time, in the same forms")
	by := f.String("by", "", "also list groups: day (in the zone), repository, harness, model, use, task, session or machine")
	limit := f.Int("limit", 0, "with --by: show this many groups (default 50, at most 200); the rest is one row")
	machine := f.String("machine", "", "only this machine: a paired machine's name or a machine id; this machine is \"this\"")
	zone := f.String("zone", "", "the time zone of days and dates: an IANA name such as Europe/Berlin or an offset such as +08:00 (default: this machine's zone)")
	if err := f.parse(args); err != nil {
		return err
	}
	q := service.UsageQuery{Since: *since, Until: *until, By: *by, Limit: *limit, Zone: *zone, Prices: true, Machines: true, Machine: *machine}
	c := f.client()
	defer c.Close()
	out, err := c.Usage(ctx, q)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { showTokenUsage(w, out) })
}

var usageColumns = []string{"INPUT", "OUTPUT", "CACHE READ", "CACHE WRITE", "REASONING", "RECORDS", "UNKNOWN", "REFERENCE USD"}

// showTokenUsage prints a table of the groups, the rest and the total,
// then what the numbers do not hold.
func showTokenUsage(w io.Writer, a service.UsageAnswer) {
	key := ""
	if a.By != "" {
		key = strings.ToUpper(a.By)
		if a.By == service.UsageByDay {
			// The zone the read cut its days in.
			key = "DAY (" + a.Zone + ")"
		}
	}
	names := machineNames(a)
	tw := table(w, append([]string{key}, usageColumns...)...)
	for _, g := range a.Groups {
		label := cmpOrDash(g.Key)
		switch {
		case a.By == service.UsageByMachine:
			label = names(g.Key)
		case g.AllOfMachine:
			// A machine gives its sessions to no other machine.
			label = names(g.Machine) + ":(all its sessions)"
		case g.Machine != "" && len(a.Machines) > 1:
			// A key of one machine: its machine leads it when the answer
			// covers more than one.
			label = names(g.Machine) + ":" + label
		}
		if g.Lacking {
			// The row is not the whole of its key.
			label += " (part)"
		}
		usageRow(tw, label, g.UsageSum)
	}
	if a.Rest != nil {
		usageRow(tw, "rest", *a.Rest)
	}
	usageRow(tw, "total", a.Total)
	tw.Flush()
	for _, line := range usageNotes(a, true) {
		fmt.Fprintln(w, line)
	}
}

func usageRow(w io.Writer, key string, u service.UsageSum) {
	cells := []string{key}
	for _, k := range usageKinds(u) {
		cells = append(cells, tokens(k.sum))
	}
	usd := "-"
	if u.Amount != nil && u.Amount.USD != nil {
		usd = *u.Amount.USD
	}
	row(w, append(cells, strconv.Itoa(u.Records), strconv.Itoa(sumOf(u.UnknownRecords)), usd)...)
}

type namedKind struct {
	name string
	sum  service.KindSum
}

func usageKinds(u service.UsageSum) []namedKind {
	return []namedKind{{"input", u.Input}, {"output", u.Output}, {"cache read", u.CacheRead}, {"cache write", u.CacheWrite}, {"reasoning", u.Reasoning}}
}

// tokens is a kind's sum, or "-" when it has no number: no record
// reported the kind, or the sum is too large.
func tokens(k service.KindSum) string {
	if k.Tokens == nil {
		return "-"
	}
	return strconv.FormatInt(*k.Tokens, 10)
}

func sumOf(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// counted lists a map's counts by name, names in order, "_" as a space.
func counted(m map[string]int) string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(m)) {
		parts = append(parts, fmt.Sprintf("%s %d", plain(name), m[name]))
	}
	return strings.Join(parts, ", ")
}

func plain(name string) string { return strings.ReplaceAll(name, "_", " ") }

func cmpOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// maxUnpricedNames bounds the models that unpricedModels names.
const maxUnpricedNames = 10

// unpricedModels names the models without a price for some of their tokens.
// Only an answer by model knows them; another one says how to ask.
func unpricedModels(a service.UsageAnswer) string {
	if u := a.Total.Amount.Unpriced; u["no_price"]+u["no_kind_price"] == 0 {
		return ""
	}
	if a.By != service.UsageByModel {
		return "; `cuejack usage --by model` names the models without a price"
	}
	var names []string
	for _, g := range a.Groups {
		if p := g.Amount; g.Key != "" && p != nil && p.Unpriced["no_price"]+p.Unpriced["no_kind_price"] > 0 {
			names = append(names, strconv.Quote(g.Key))
		}
	}
	if len(names) == 0 {
		return ""
	}
	more := ""
	if n := len(names) - maxUnpricedNames; n > 0 {
		names, more = names[:maxUnpricedNames], fmt.Sprintf(" and %d more", n)
	}
	return "; no price for " + strings.Join(names, ", ") + more
}

// usageNotes says what the total does not hold, one short line each.
// sessions says that the read includes the items sessions reported (the
// owner's read); a task's read has none by design, so it states
// no session coverage.
func usageNotes(a service.UsageAnswer, sessions bool) []string {
	var out []string
	machine := machineNames(a)
	t := a.Total
	if p := t.Amount; p != nil {
		if p.Overflow {
			out = append(out, "reference USD: too large to sum")
		}
		if p.Partial {
			out = append(out, fmt.Sprintf("reference USD: partial; %d unpriced records (%s)", p.UnpricedRecords, counted(p.Unpriced))+unpricedModels(a))
		}
	}
	if n := sumOf(t.UnknownRecords); n > 0 {
		out = append(out, fmt.Sprintf("records without usage: %d (%s); their tokens are unknown", n, counted(t.UnknownRecords)))
	}
	var unreadable, notGiven, overflow []string
	for _, k := range usageKinds(t) {
		if k.sum.Incomplete > 0 {
			unreadable = append(unreadable, fmt.Sprintf("%s in %d rows", k.name, k.sum.Incomplete))
		}
		if k.sum.NotGiven > 0 {
			notGiven = append(notGiven, fmt.Sprintf("%s in %d rows", k.name, k.sum.NotGiven))
		}
		if k.sum.Overflow {
			overflow = append(overflow, k.name)
		}
	}
	if len(unreadable) > 0 {
		out = append(out, "unreadable: "+strings.Join(unreadable, ", "))
	}
	if len(notGiven) > 0 {
		out = append(out, "not reported: "+strings.Join(notGiven, ", "))
	}
	if len(overflow) > 0 {
		out = append(out, "too large to sum: "+strings.Join(overflow, ", "))
	}
	if len(t.Caveats) > 0 {
		out = append(out, "caveats: "+counted(t.Caveats)+" records")
	}
	if t.FallbackModelRecords > 0 {
		out = append(out, fmt.Sprintf("model taken from the turn end: %d records", t.FallbackModelRecords))
	}
	if n := sumOf(t.PartialRecords); n > 0 {
		out = append(out, fmt.Sprintf("partly counted: %d records (%s)", n, counted(t.PartialRecords)))
	}
	if len(a.NotCounted) > 0 {
		// One name once, whatever harness declared it.
		var names []string
		for _, n := range a.NotCounted {
			p := plain(n.Source)
			if n.Machine != "" {
				p += " to " + machine(n.Machine)
				if slices.ContainsFunc(a.Machines, func(m service.UsageMachine) bool { return m.ID == n.Machine && m.HistoryChanged }) {
					p += " (its earlier history)"
				}
			}
			if n.Count != nil {
				p += " " + strconv.Itoa(*n.Count)
			}
			if !slices.Contains(names, p) {
				names = append(names, p)
			}
		}
		out = append(out, "not counted: "+strings.Join(names, ", "))
	}
	if d := a.Declared; d.NotRecorded > 0 {
		out = append(out, fmt.Sprintf("declaration not recorded: %d records; what they do not count is unknown", d.NotRecorded))
	}
	if n := a.Declared.AsObserved; n > 0 {
		out = append(out, fmt.Sprintf("as observed: %d records; each observation is counted once", n))
	}
	if c := a.GroupsCut; c != nil {
		out = append(out, fmt.Sprintf("groups: the %s %d of %d shown; the rest row holds the others", c.Kept, c.Shown, c.Of))
		if a.By == service.UsageByDay && c.From != "" {
			out = append(out, "days: known from "+c.From+"; before it a day can have no row or lack a part, and its usage is in the rest row")
		}
	}
	for _, m := range a.Machines {
		// One machine: the lines as they are. More: each line names its
		// machine.
		lead := ""
		if len(a.Machines) > 1 {
			lead = "machine " + machine(m.ID) + ": "
		}
		if m.State != service.UsageAnswered {
			line := "machine " + machine(m.ID) + ": no answer (" + plain(m.State) + "); its usage is not in the total"
			if m.Reason != "" {
				line += ". " + m.Reason
			}
			out = append(out, line)
			continue
		}
		if p := m.Prices; p != nil {
			checked := "never fully checked"
			if p.CheckedAt != "" {
				checked = "last fully checked " + p.CheckedAt
			}
			line := lead + "reference prices: " + p.State + "; " + checked
			if p.State == "partial" {
				line += "; `cuejack price refresh` on the machine names the models"
			}
			out = append(out, line)
		}
		if m.GroupsCut {
			out = append(out, "machine "+machine(m.ID)+": cut its own groups; the rest row holds what it cut, and a row marked (part) lacks it")
		}
		if m.HistoryChanged {
			out = append(out, "machine "+machine(m.ID)+": its history changed; work given to its earlier history is not in its answer and stays not counted")
		}
		for _, line := range coverageNotes(a, m, sessions) {
			out = append(out, lead+line)
		}
	}
	return out
}

// machineNames gives a machine's name in the text: the name the answer
// has for its id, else the id.
func machineNames(a service.UsageAnswer) func(id string) string {
	return func(id string) string {
		for _, m := range a.Machines {
			if m.ID == id && m.Name != "" {
				return m.Name
			}
		}
		return id
	}
}

// coverageNotes says why a machine's coverage is partial. The reports
// refused from sessions that are not counted are one line each, with or
// without a partial coverage.
func coverageNotes(a service.UsageAnswer, m service.UsageMachine, sessions bool) []string {
	var out, gaps, outside []string
	for _, l := range m.Loss {
		if l.Scope == service.UsageScopeOutside {
			outside = append(outside, outsideNote(l))
			continue
		}
		p := plain(l.Evidence)
		if l.Reason != "" {
			p = strings.TrimSpace(p + " " + plain(l.Reason))
		}
		if l.Count > 0 {
			p += " " + strconv.Itoa(l.Count)
		}
		if l.Series > 0 {
			p += fmt.Sprintf(" in %d sessions", l.Series)
		}
		gaps = append(gaps, p)
	}
	if m.Coverage == service.UsageCoveragePartial {
		items := false
		for _, r := range m.Ranges {
			switch {
			case r.Source == service.UsageSourceRecovered && r.Since != a.Since:
				out = append(out, "coverage: every turn of a task is counted since "+when(m.CapturedSince)+
					"; before that, only turns with usage are counted and others are unknown")
			case r.Source == service.UsageSourceSessionItems:
				if items = true; r.Since != a.Since {
					out = append(out, "coverage: sessions report usage since "+when(m.ItemsSince)+"; before that, their usage is unknown")
				}
			}
		}
		if !items && sessions {
			out = append(out, "coverage: no session reported usage; the usage of sessions is unknown")
		}
		if len(gaps) > 0 {
			out = append(out, "loss: "+strings.Join(gaps, ", ")+"; these observations are in no record, in any range")
		}
	}
	return append(out, outside...)
}

// outsideNote is the line of reports refused from sessions outside the
// counted scope.
func outsideNote(l service.UsageLoss) string {
	sessions := "sessions"
	if l.Harness != "" {
		sessions = strings.ToUpper(l.Harness[:1]) + l.Harness[1:] + " sessions"
	}
	what := "sessions refused as " + plain(l.Reason)
	switch l.Reason {
	case service.UsageRefusedNotRegistered:
		what = sessions + " that Cuejack does not manage"
	case service.UsageRefusedNotReporter:
		what = sessions + " that no plugin counts"
	}
	return fmt.Sprintf("reports from %s: %d, not counted", what, l.Count)
}

// taskUsageLines is a task's usage in the task view: its tokens by kind,
// then its reference cost at list price, marked as a floor when spend is not
// counted, then what the numbers do not hold (usageNotes). A kind or an
// amount without a number is "-", never 0.
func taskUsageLines(a service.UsageAnswer) []string {
	t := a.Total
	var kinds []string
	for _, k := range usageKinds(t) {
		kinds = append(kinds, k.name+" "+tokens(k.sum))
	}
	out := []string{fmt.Sprintf("%s; %d records", strings.Join(kinds, ", "), t.Records)}
	cost := "reference cost -"
	if t.Amount != nil && t.Amount.USD != nil {
		cost = "reference cost USD " + *t.Amount.USD + " at list price"
		if t.Amount.Partial {
			cost += ", partial"
		}
		if len(a.NotCounted) > 0 {
			cost += ", at least: some spend is not counted"
		}
	}
	return append(append(out, cost), usageNotes(a, false)...)
}
