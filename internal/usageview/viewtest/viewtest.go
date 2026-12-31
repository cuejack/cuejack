// Package viewtest is the synthetic record set of the usage view's tests
// and of the menu bar's shots, and a reader that answers the view's one
// query from it. No ledger, transcript or daemon is read.
package viewtest

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
)

// The synthetic record set of the usage canvas:
// 37 days up to 13 Nov 2026, three models, two machines, made from the
// canvas's fixed seed, so the screens show the canvas's numbers. Prices
// are invented for the picture. No ledger, transcript or daemon is read.
type Row struct {
	Day                    int
	Model, Harness, Mach   string
	In, Out, CW, CR        int64
	PIn, POut, PCR, PCW    int64 // picoUSD a token; Priced false: no price
	Priced                 bool
	Unknown, ZeroOrMissing bool
}

const Days = 37

// Start is the first day of the set, Now the time of its views, both in
// UTC: the set's days are UTC days, and its reader's zone is UTC.
var (
	Start    = time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	Now      = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	Machines = []service.UsageMachine{{ID: "m_mini", Name: "Mac mini"}, {ID: "m_mbp", Name: "MacBook Pro"}}
)

func Base() []Row {
	s := uint32(20261113)
	r := func() float64 { s = s*1664525 + 1013904223; return float64(s) / 4294967296 }
	round := func(x float64) int64 { return int64(math.Floor(x + 0.5)) }
	models := []struct {
		id, harness     string
		w               float64
		in, out, cr, cw int64
		hasWrite        bool
	}{{"claude-opus-5-5", "claude", 1, 5e6, 25e6, 5e5, 10e6, true}, {"claude-fable-5-2", "claude", .34, 10e6, 50e6, 1e6, 20e6, true}, {"gpt-5.5-codex", "codex", .52, 125e4, 10e6, 125e3, 0, false}}
	machines := []struct {
		id string
		w  float64
	}{{"m_mini", .62}, {"m_mbp", .38}}
	var rows []Row
	end := Days - 1
	for d := 0; d < Days; d++ {
		wd := Start.AddDate(0, 0, d).Weekday()
		var base float64
		if wd == time.Sunday || wd == time.Saturday {
			base = 1.1e6 + r()*1.4e6
		} else {
			base = 3.8e6 + r()*3.1e6
		}
		if d == end {
			base = 9.2e6
		}
		if d == end-2 {
			base = 2.3e6
		}
		for _, m := range models {
			for _, mc := range machines {
				skip, j, pi, po, pw := r() < .1, .78+r()*.44, .004+r()*.004, .008+r()*.006, 0.0
				if m.hasWrite {
					pw = .018 + r()*.008
				}
				if skip && d != end {
					continue
				}
				t := base * m.w / 1.86 * mc.w * j / .5
				row := Row{Day: d, Model: m.id, Harness: m.harness, Mach: mc.id, In: round(t * pi), Out: round(t * po), CW: round(t * pw),
					PIn: m.in, POut: m.out, PCR: m.cr, PCW: m.cw, Priced: true}
				row.CR = round(t * (1 - pi - po - pw))
				rows = append(rows, row)
			}
		}
	}
	return rows
}

// Counted is the time from which the set's machines count usage
// (capturedSince) unless a Reader names another: before every
// day that a view of the set can show.
const Counted = "2026-01-01T00:00:00.000000000Z"

// Polish is an invented record set of a first week: counting begins on Thu
// 12 Nov 2026 with two large days, then a small one on 14 Nov, over three
// models on one machine. With later, more days up to 25 Nov follow and 14
// Nov is larger. It returns the rows, the time of their views and the time from
// which the machines count (a Reader's Counted).
func Polish(later bool) (rows []Row, now time.Time, counted string) {
	type day struct {
		date   int // of November
		kinds  [4]int64
		amount float64
	}
	today, all := [4]int64{326418, 117052, 43981, 40776129}, [4]int64{21054390, 7812645, 46903118, 2606895944}
	// Of all kinds, with the last one taking the rest, so the day's
	// tokens are exact.
	scaled := func(tokens int64, of [4]int64) (k [4]int64) {
		sum := of[0] + of[1] + of[2] + of[3]
		k[3] = tokens
		for i := 0; i < 3; i++ {
			k[i] = int64(math.Round(float64(tokens) * float64(of[i]) / float64(sum)))
			k[3] -= k[i]
		}
		return k
	}
	var two [4]int64
	for i := range two {
		two[i] = all[i] - today[i]
	}
	d12 := scaled(1386471905, two)
	var d13 [4]int64
	for i := range d13 {
		d13[i] = two[i] - d12[i]
	}
	days := []day{{12, d12, 331.17}, {13, d13, 299.75}, {14, today, 9.86}}
	now = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	if later {
		days = days[:2]
		for i, x := range []struct {
			tokens int64
			amount float64
		}{{886300412, 211.9}, {412507300, 98.2}, {1108904551, 263.1}, {640216008, 151.7}, {1312700940, 310.4}, {905113276, 214.6},
			{1187440019, 281.3}, {322908114, 77.5}, {268400730, 64.1}, {1254061882, 297.8}, {978335406, 232.0}, {420611095, 101.2}} {
			days = append(days, day{14 + i, scaled(x.tokens, all), x.amount})
		}
		now = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	}
	models := []struct {
		id, harness string
		share       float64
	}{{"claude-fable-5-2", "claude", .79}, {"claude-opus-5-5", "claude", .18}, {"gpt-5.6-codex", "codex", .03}}
	for _, d := range days {
		tokens := d.kinds[0] + d.kinds[1] + d.kinds[2] + d.kinds[3]
		// One price for every kind, so the day's amount is exact.
		p := int64(math.Round(d.amount * 1e12 / float64(tokens)))
		left := d.kinds
		for i, m := range models {
			k := left
			if i < len(models)-1 {
				for j := range k {
					k[j] = int64(math.Round(float64(d.kinds[j]) * m.share))
					left[j] -= k[j]
				}
			}
			rows = append(rows, Row{Day: int(time.Date(2026, 11, d.date, 0, 0, 0, 0, time.UTC).Sub(Start) / (24 * time.Hour)), Model: m.id, Harness: m.harness, Mach: "m_mini",
				In: k[0], Out: k[1], CW: k[2], CR: k[3], PIn: p, POut: p, PCW: p, PCR: p, Priced: true})
		}
	}
	return rows, now, "2026-11-12T09:30:00.000000000Z"
}

// Scene is a scenario of the canvas: empty, nodata (no record today
// and on 9 Nov), partial (a model without a price today), unnamed (4.67M
// tokens today without a model name, which the read ranks third, between
// two models).
func Scene(name string) []Row {
	end := Days - 1
	switch name {
	case "empty":
		return nil
	case "nodata":
		return slices.DeleteFunc(Base(), func(r Row) bool { return r.Day == end || r.Day == end-4 })
	case "partial":
		return append(Base(), Row{Day: end, Model: "gpt-5.6-codex", Harness: "codex", Mach: "m_mini", In: 6184, Out: 11326, CR: 1014870})
	case "unnamed":
		return append(Base(), Row{Day: end, Harness: "claude", Mach: "m_mini", In: 18406, Out: 61822, CW: 120417, CR: 4471390})
	}
	return Base()
}

// Reader answers the view's query from Rows, as the owner's read across
// machines does (usageview.Reader), in the zone UTC. Absent names a machine
// that gives no answer. Limit cuts the groups and DayLimit the day series
// (0: no cut). Edit changes an answer before it is returned. Work names the
// delegated work (Work). Counted is the time from which every machine
// counts ("": the set's Counted). Names are the plugins that name the
// harnesses, nil for none. Queries are the queries asked.
type Reader struct {
	Rows     []Row
	Work     string
	Absent   string
	Limit    int
	DayLimit int
	Counted  string
	Edit     func(*service.UsageAnswer)
	Names    *harness.Registry

	mu      sync.Mutex
	Queries []service.UsageQuery
}

func (r *Reader) UsageZone(zone string) (string, *time.Location, error) {
	if zone != "" && zone != "UTC" {
		return "", nil, &service.Error{Code: service.InvalidArgument, Message: "the synthetic set is in UTC"}
	}
	return "UTC", time.UTC, nil
}

func (r *Reader) HarnessName(key string) string { return r.Names.DisplayName(key) }

func (r *Reader) Usage(_ context.Context, q service.UsageQuery) (service.UsageAnswer, error) {
	r.mu.Lock()
	r.Queries = append(r.Queries, q)
	r.mu.Unlock()
	a := Answer(r.Rows, Work(r.Work), q, r.Absent, r.Limit, r.DayLimit)
	for i := range a.Machines {
		if a.Machines[i].State == service.UsageAnswered {
			a.Machines[i].CapturedSince = cmp.Or(r.Counted, Counted)
		}
	}
	if r.Edit != nil {
		r.Edit(&a)
	}
	return a, nil
}

// Asked is the number of reads made.
func (r *Reader) Asked() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.Queries)
}

// Largest edits an answer to the largest that a view takes:
// 50 groups with keys of key characters and a rest, 17 machines of which
// 16 gave no answer, 201 days, every number near the largest and every
// price reason.
func Largest(key int) func(*service.UsageAnswer) {
	big := int64(1) << 60
	sum := func() service.UsageSum {
		k := func() service.KindSum { n := big; return service.KindSum{Tokens: &n} }
		a := price.Amount{}
		a.Add(big/1e6, 1)
		a.Missing("no_price")
		a.Missing("no_kind_price")
		a.Missing("pricing_unavailable")
		return service.UsageSum{Amount: &a, Input: k(), Output: k(), CacheRead: k(), CacheWrite: k(), Records: 1}
	}
	return func(a *service.UsageAnswer) {
		a.Total, a.Groups, a.Machines = sum(), nil, a.Machines[:1]
		for i := range 50 {
			a.Groups = append(a.Groups, service.UsageGroup{Key: fmt.Sprintf("%0*d", key, i), UsageSum: sum()})
		}
		rest := sum()
		a.Rest, a.GroupsCut = &rest, &service.UsageCut{Shown: 50, Of: 5000, Reason: "limit", Kept: "largest"}
		for i := range 16 {
			a.Machines = append(a.Machines, service.UsageMachine{ID: fmt.Sprintf("mch_%032d", i), Name: strings.Repeat("N", 64), State: service.UsageUnreachable, Reason: strings.Repeat("r", 256)})
		}
		a.Days.Groups = nil
		for d := Now.AddDate(0, 0, -200); !d.After(Now); d = d.AddDate(0, 0, 1) {
			a.Days.Groups = append(a.Days.Groups, service.UsageGroup{Key: d.Format(time.DateOnly), UsageSum: sum()})
		}
		// The delegated work at its largest: 50 profiles of
		// 64 characters and a rest, a group for each of the 17 machines,
		// 201 days, and the hours of 90 days, with every count near a
		// billion tasks and every hour near 2^53 seconds.
		tasks, seconds := 999_999_999, int64(1)<<53
		d := &service.UsageDelegation{Tasks: tasks, Connected: tasks, Outcomes: service.DelegationOutcomes{Succeeded: tasks, Failed: tasks, Canceled: tasks, Open: tasks},
			ProfilesRest: &service.DelegationRest{Groups: 5000, Tasks: tasks}, Hours: service.DelegationHours{Unit: service.DelegationUnit, LeftOut: tasks}}
		for i := range 50 {
			d.Profiles = append(d.Profiles, service.DelegationGroup{Key: fmt.Sprintf("%064d", i), Tasks: tasks})
		}
		for _, m := range a.Machines {
			d.Machines = append(d.Machines, service.DelegationGroup{Key: m.ID, Tasks: tasks})
		}
		for _, g := range a.Days.Groups {
			d.Days = append(d.Days, service.DelegationDay{Date: g.Key, Tasks: tasks})
		}
		for day := Now.AddDate(0, 0, -89); !day.After(Now); day = day.AddDate(0, 0, 1) {
			row := service.DelegationHourDay{Date: day.Format(time.DateOnly)}
			for range 24 {
				row.Seconds = append(row.Seconds, &seconds)
			}
			d.Hours.Days = append(d.Hours.Days, row)
		}
		a.Delegation = d
		a.Machines[0].TasksSince = Counted
	}
}

// LargestSelection is the selection of the largest view: a range of 90
// days that ends at Now.
var LargestSelection = usageview.Selection{Period: usageview.PeriodRange, From: "2026-08-16", To: "2026-11-13", By: service.UsageByModel}

// View is the view of a selection over the rows at Now, through the real
// query and shaping.
func View(rows []Row, sel usageview.Selection) (usageview.View, error) {
	return usageview.Read(context.Background(), &Reader{Rows: rows}, sel, 0, Now)
}

// add folds a row into a usage sum as the read does: each kind's sum and
// the amount with its typed reasons.
func add(u *service.UsageSum, r Row) {
	u.Records++
	if u.Amount == nil {
		u.Amount = &price.Amount{}
	}
	one := price.Amount{}
	if r.Unknown {
		one.Missing("tokens_unknown")
		u.Amount.Merge(one)
		if u.UnknownRecords == nil {
			u.UnknownRecords = map[string]int{}
		}
		u.UnknownRecords["absent"]++
		for _, k := range []*service.KindSum{&u.Input, &u.Output, &u.CacheRead, &u.CacheWrite} {
			k.Partial = true
		}
		return
	}
	for _, k := range []struct {
		sum  *service.KindSum
		n, p int64
	}{{&u.Input, r.In, r.PIn}, {&u.Output, r.Out, r.POut}, {&u.CacheRead, r.CR, r.PCR}, {&u.CacheWrite, r.CW, r.PCW}} {
		n := k.n
		if k.sum.Tokens != nil {
			n += *k.sum.Tokens
		}
		k.sum.Tokens = &n
		if r.Priced {
			one.Add(k.n, k.p)
		}
	}
	switch {
	case !r.Priced && r.Model == "":
		one.Missing("model_unknown")
	case !r.Priced:
		one.Missing("no_price")
	}
	if r.ZeroOrMissing {
		one.Missing("tokens_unknown")
	}
	u.Amount.Merge(one)
}

func tokens(u service.UsageSum) int64 {
	var n int64
	for _, k := range []service.KindSum{u.Input, u.Output, u.CacheRead, u.CacheWrite} {
		if k.Tokens != nil {
			n += *k.Tokens
		}
	}
	return n
}

// bound orders groups and cuts them to limit: days keep the newest and are
// listed by date, others keep the largest.
func bound(groups []service.UsageGroup, day bool, limit int) ([]service.UsageGroup, *service.UsageSum, *service.UsageCut) {
	slices.SortFunc(groups, func(x, y service.UsageGroup) int {
		if day {
			return cmp.Compare(y.Key, x.Key)
		}
		return cmp.Or(cmp.Compare(tokens(y.UsageSum), tokens(x.UsageSum)), cmp.Compare(x.Key, y.Key))
	})
	var rest *service.UsageSum
	var cut *service.UsageCut
	if limit > 0 && len(groups) > limit {
		rest = &service.UsageSum{Amount: &price.Amount{}}
		for _, g := range groups[limit:] {
			for _, k := range []struct{ to, from *service.KindSum }{{&rest.Input, &g.Input}, {&rest.Output, &g.Output}, {&rest.CacheRead, &g.CacheRead}, {&rest.CacheWrite, &g.CacheWrite}} {
				if k.from.Tokens != nil {
					n := *k.from.Tokens
					if k.to.Tokens != nil {
						n += *k.to.Tokens
					}
					k.to.Tokens = &n
				}
			}
			rest.Records += g.Records
			rest.Amount.Merge(*g.Amount)
		}
		kept := "largest"
		if day {
			kept = "newest"
		}
		cut = &service.UsageCut{Shown: limit, Of: len(groups), Reason: "limit", Kept: kept}
		groups = groups[:limit]
		if day {
			// The first day known whole: the oldest kept.
			cut.From = groups[limit-1].Key
		}
	}
	if day {
		slices.Reverse(groups)
	}
	return groups, rest, cut
}

// Answer folds the rows as the owner's read answers the view's query:
// the total and the groups of the selection's range, and the
// day series of the wider range, from one pass over the rows. The bounds
// of the query are dates, read in UTC. absent names a machine that gave no
// answer; limit and dayLimit cut the groups and the days. tasks are the
// delegated work.
func Answer(rows []Row, tasks []Task, q service.UsageQuery, absent string, limit, dayLimit int) service.UsageAnswer {
	date := func(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }
	since, until := date(q.Since), date(q.Until)
	machine := q.Machine
	if machine == "this" {
		machine = "m_mini"
	}
	a := service.UsageAnswer{Since: q.Since, Until: q.Until, By: q.By, Zone: "UTC", Machine: machine, Coverage: service.UsageCoverageComplete, NotCounted: []service.NotCounted{}}
	for _, m := range Machines {
		if machine != "" && m.ID != machine {
			continue
		}
		m.State = service.UsageAnswered
		if m.ID == absent {
			m.State, m.Reason, a.Coverage = service.UsageUnreachable, "dial: connection refused", service.UsageCoveragePartial
		}
		a.Machines = append(a.Machines, m)
	}
	groups, days := map[string]*service.UsageSum{}, map[string]*service.UsageSum{}
	fold := func(to map[string]*service.UsageSum, key string, r Row) {
		if to[key] == nil {
			to[key] = &service.UsageSum{}
		}
		add(to[key], r)
	}
	for _, r := range rows {
		at := Start.AddDate(0, 0, r.Day)
		if machine != "" && r.Mach != machine || r.Mach == absent {
			continue
		}
		if q.Days != nil && !at.Before(date(q.Days.Since)) && at.Before(date(q.Days.Until)) {
			fold(days, at.Format(time.DateOnly), r)
		}
		if at.Before(since) || !at.Before(until) {
			continue
		}
		add(&a.Total, r)
		fold(groups, map[string]string{service.UsageByModel: r.Model, service.UsageByHarness: r.Harness, service.UsageByMachine: r.Mach}[q.By], r)
	}
	if a.Total.Amount == nil {
		a.Total.Amount = &price.Amount{}
	}
	list := func(m map[string]*service.UsageSum) []service.UsageGroup {
		out := []service.UsageGroup{}
		for k, u := range m {
			out = append(out, service.UsageGroup{Key: k, UsageSum: *u})
		}
		return out
	}
	if q.Delegation {
		var first map[string]string
		a.Delegation, first = delegation(tasks, q, func(m string) bool { return (machine == "" || m == machine) && m != absent })
		for i := range a.Machines {
			a.Machines[i].TasksSince = first[a.Machines[i].ID]
		}
	}
	a.Groups, a.Rest, a.GroupsCut = bound(list(groups), false, limit)
	if q.Days != nil {
		a.Days = &service.UsageDays{Since: q.Days.Since, Until: q.Days.Until}
		a.Days.Groups, a.Days.Rest, a.Days.GroupsCut = bound(list(days), true, dayLimit)
	}
	return a
}

// Task is a synthetic delegated task of the set: its day, the minute it
// was created, its minutes of agent time, its machine, profile (a
// connected session has none) and outcome.
type Task struct {
	Day, Minute, Minutes int
	Mach, Profile        string
	Session              bool
	Outcome              string
}

// Tasks is the delegated work of the delegation canvas: its 30 daily task counts, on the last 30 days of the set, over two machines and four
// profiles, at the canvas's hours of the day. All of it is invented.
func Tasks() []Task {
	return tasksOf([]int{41, 63, 22, 8, 57, 72, 88, 49, 66, 30, 12, 95, 104, 71, 58, 83, 27, 14, 61, 77, 7, 8, 43, 13, 4, 51, 112, 93, 70, 36})
}

// Work is a named set of delegated work, for the states of the canvas's
// section 4: "week" is a ledger whose first task is 5 days old, with a
// day without a task; "zero" has no task today; "none" has no task;
// another name is Tasks.
func Work(name string) []Task {
	switch name {
	case "week":
		return tasksOf([]int{3, 14, 9, 0, 6})
	case "zero":
		all := Tasks()
		return slices.DeleteFunc(all, func(t Task) bool { return t.Day == Days-1 })
	case "none":
		return nil
	}
	return Tasks()
}

// tasksOf makes the tasks of the last len(counts) days of the set: counts
// tasks a day.
func tasksOf(counts []int) []Task {
	shape := []float64{.3, .2, .1, .05, 0, 0, 0, .05, .2, .6, .9, 1, .7, .8, 1, 1, .9, .7, .5, .6, .8, .9, .7, .5}
	var hours []int // the hours of the day, each as often as its weight
	for h, w := range shape {
		for range int(w * 20) {
			hours = append(hours, h)
		}
	}
	profiles := []string{"claude-impl", "claude-impl", "codex-review", "claude-impl", "codex-review", "claude-design", "claude-impl", "codex-review", "claude-impl", "claude-impl", "claude-design", "codex-review", "claude-impl", "codex-review", "claude-impl", "codex-impl", ""}
	var out []Task
	first := Days - len(counts)
	for i, n := range counts {
		for j := range n {
			t := Task{Day: first + i, Minute: hours[(j*7+i*3)%len(hours)]*60 + (j*13)%60, Minutes: 8 + (j*37+i)%55, Mach: "m_mini", Profile: profiles[j%len(profiles)], Outcome: service.DelegationSucceeded}
			if j%5 >= 3 {
				t.Mach = "m_mbp"
			}
			if t.Profile == "" {
				t.Session = true
			}
			switch {
			case i == len(counts)-1 && j >= n-4:
				t.Outcome = service.DelegationOpen
			case j%11 == 5:
				t.Outcome = service.DelegationFailed
			case j%23 == 7:
				t.Outcome = service.DelegationCanceled
			}
			out = append(out, t)
		}
	}
	return out
}

// delegation folds the set's tasks as the read does for the query, in UTC
// at Now: the period's counts, the day series' days and the hours of the
// period, of the machines kept; and each machine's first task.
func delegation(tasks []Task, q service.UsageQuery, keep func(string) bool) (*service.UsageDelegation, map[string]string) {
	date := func(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }
	since, until := date(q.Since), date(q.Until)
	d := &service.UsageDelegation{Profiles: []service.DelegationGroup{}, Machines: []service.DelegationGroup{}, Days: []service.DelegationDay{},
		Hours: service.DelegationHours{Unit: service.DelegationUnit, Days: []service.DelegationHourDay{}}}
	first := map[string]string{}
	days, profiles, machines := map[string]int{}, map[service.DelegationGroup]int{}, map[string]int{}
	hours := map[string][]*int64{}
	for day := since; day.Before(until); day = day.AddDate(0, 0, 1) {
		hours[day.Format(time.DateOnly)] = make([]*int64, 24)
	}
	for key, row := range hours {
		for h := range row {
			if at := date(key).Add(time.Duration(h) * time.Hour); at.Before(Now) {
				row[h] = new(int64)
			}
		}
	}
	for _, t := range tasks {
		if !keep(t.Mach) {
			continue
		}
		at := Start.AddDate(0, 0, t.Day).Add(time.Duration(t.Minute) * time.Minute)
		if _, ok := first[t.Mach]; !ok {
			first[t.Mach] = at.Format(time.RFC3339Nano)
		}
		if q.Days != nil && !at.Before(date(q.Days.Since)) && at.Before(date(q.Days.Until)) {
			days[at.Format(time.DateOnly)]++
		}
		if !at.Before(since) && at.Before(until) {
			d.Tasks++
			switch t.Outcome {
			case service.DelegationSucceeded:
				d.Outcomes.Succeeded++
			case service.DelegationFailed:
				d.Outcomes.Failed++
			case service.DelegationCanceled:
				d.Outcomes.Canceled++
			default:
				d.Outcomes.Open++
			}
			profiles[service.DelegationGroup{Key: t.Profile, Session: t.Session}]++
			machines[t.Mach]++
			if t.Session {
				d.Connected++
			}
		}
		// A connected session's task has no hours.
		if t.Session {
			continue
		}
		// The task's agent time, cut at the hours, up to Now.
		end := at.Add(time.Duration(t.Minutes) * time.Minute)
		if t.Outcome == service.DelegationOpen {
			end = Now
		}
		for s := at; s.Before(end) && s.Before(Now); {
			next := s.Truncate(time.Hour).Add(time.Hour)
			stop := min(next.Unix(), end.Unix(), Now.Unix())
			if row := hours[s.Format(time.DateOnly)]; row != nil && row[s.Hour()] != nil {
				*row[s.Hour()] += stop - s.Unix()
			}
			s = next
		}
	}
	for _, k := range slices.Sorted(maps.Keys(days)) {
		d.Days = append(d.Days, service.DelegationDay{Date: k, Tasks: days[k]})
	}
	for g, n := range profiles {
		g.Tasks = n
		d.Profiles = append(d.Profiles, g)
	}
	slices.SortFunc(d.Profiles, func(a, b service.DelegationGroup) int {
		return cmp.Or(cmp.Compare(b.Tasks, a.Tasks), cmp.Compare(a.Key, b.Key))
	})
	for _, m := range Machines {
		if n := machines[m.ID]; n > 0 {
			d.Machines = append(d.Machines, service.DelegationGroup{Key: m.ID, Tasks: n})
		}
	}
	for _, k := range slices.Sorted(maps.Keys(hours)) {
		d.Hours.Days = append(d.Hours.Days, service.DelegationHourDay{Date: k, Seconds: hours[k]})
	}
	return d, first
}
