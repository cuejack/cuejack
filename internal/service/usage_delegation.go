package service

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// The delegated work of the owner's usage read. It is folded from the usage
// read's own snapshot, so it is of the same moment and the same machines as the
// token figures.

// Bounds of the delegated work.
const (
	// DelegationHoursMax bounds the selection's range: its hours are
	// sent, 24 a day.
	DelegationHoursMax = 92 * 24 * time.Hour
	// DelegationDaysMax bounds the range of the day series.
	DelegationDaysMax = 201 * 24 * time.Hour
	// DelegationProfilesMax bounds the profile groups of an answer; the
	// others are in ProfilesRest.
	DelegationProfilesMax = 50
	// DelegationUnit is the unit of the hours.
	DelegationUnit = "second"
)

// Outcomes of a delegated task.
const (
	DelegationSucceeded = "succeeded"
	DelegationFailed    = "failed"
	DelegationCanceled  = "canceled"
	DelegationOpen      = "open"
)

// UsageDelegation is the delegated work of a read. Tasks, Outcomes and the
// groups are of the tasks created in the selection's range; Days of those of
// the day series' range; Hours of the attempts' time in the selection's range.
type UsageDelegation struct {
	Tasks    int                `json:"tasks"`
	Outcomes DelegationOutcomes `json:"outcomes"`
	// Connected counts the tasks given to a connected session: they are in
	// every count, and in no hour.
	Connected int `json:"connected"`
	// Profiles are the tasks by executor profile, the largest first, at
	// most DelegationProfilesMax; ProfilesRest holds the others.
	Profiles     []DelegationGroup `json:"profiles"`
	ProfilesRest *DelegationRest   `json:"profilesRest,omitempty"`
	// Machines are the tasks of each machine that answered, in the
	// merged answer only.
	Machines []DelegationGroup `json:"machines,omitempty"`
	// Days are the dates of the day series with a task, in date order.
	Days  []DelegationDay `json:"days"`
	Hours DelegationHours `json:"hours"`
}

// DelegationOutcomes counts tasks by outcome.
type DelegationOutcomes struct {
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Canceled  int `json:"canceled"`
	Open      int `json:"open"`
}

// DelegationGroup is the tasks of one group. By profile, Key is the
// profile and Session marks the delegations to a connected session (a
// peer context: no profile). By machine, Key is the machine id.
type DelegationGroup struct {
	Key     string `json:"key"`
	Session bool   `json:"session,omitempty"`
	Tasks   int    `json:"tasks"`
}

// DelegationRest is the groups that an answer did not list: how many
// (an upper bound across machines) and their tasks.
type DelegationRest struct {
	Groups int `json:"groups"`
	Tasks  int `json:"tasks"`
}

// DelegationDay is the tasks created on one date of the zone.
type DelegationDay struct {
	Date  string `json:"date"`
	Tasks int    `json:"tasks"`
}

// DelegationHours is the agents' time by hour: for each date of the selection's
// range, 24 values in Unit, session-seconds, by the hour of the zone's clock.
// LeftOut counts the attempts that have no trusted end and are in no value.
type DelegationHours struct {
	Unit    string              `json:"unit"`
	Days    []DelegationHourDay `json:"days"`
	LeftOut int                 `json:"leftOut"`
	// Sessions is the number of sessions with time in the range: no value is
	// over 3600 times it.
	Sessions int `json:"sessions"`
}

// DelegationHourDay is one date's 24 values.
type DelegationHourDay struct {
	Date    string   `json:"date"`
	Seconds []*int64 `json:"seconds"`
}

// delegationOutcome maps a task's state and its current attempt's outcome to
// one outcome.
func delegationOutcome(state, outcome string) string {
	switch state {
	case task.Completed:
		if outcome == "failed" {
			return DelegationFailed
		}
		return DelegationSucceeded
	case task.Failed, task.Rejected:
		return DelegationFailed
	case task.Canceled:
		return DelegationCanceled
	}
	return DelegationOpen
}

// hourCell is one hour of the zone's clock: its date, its hour of the
// clock and its time, cut to the range. sum is in nanoseconds; known is
// false for an hour after now.
type hourCell struct {
	date       string
	hour       int
	start, end time.Time
	sum        int64
	known      bool
	dateIndex  int
}

// delegationFold folds the delegated work of one ledger read.
type delegationFold struct {
	zone         usageZone
	since, until string // the selection's range, ledger stamps
	now          time.Time
	out          UsageDelegation
	days         map[string]int
	profiles     map[DelegationGroup]int
	cells        []hourCell
	dates        []string
	from, to     time.Time
	// spans are the hosted attempts' times in the range by the executor session
	// that runs them, for the union of each session.
	spans map[string][]span
}

// span is one attempt's time in the range: [start, end).
type span struct{ start, end time.Time }

// newDelegationFold makes the fold of a selection's range [since, until)
// (both set) in a zone, at now: the hour cells of every date of the
// range, each cut to the range.
func newDelegationFold(zone usageZone, since, until string, now time.Time) *delegationFold {
	f := &delegationFold{zone: zone, since: since, until: until, now: now, days: map[string]int{}, profiles: map[DelegationGroup]int{}, spans: map[string][]span{},
		out: UsageDelegation{Profiles: []DelegationGroup{}, Days: []DelegationDay{}, Hours: DelegationHours{Unit: DelegationUnit, Days: []DelegationHourDay{}}}}
	from, err1 := time.Parse(task.TimeLayout, since)
	to, err2 := time.Parse(task.TimeLayout, until)
	if err1 != nil || err2 != nil || !from.Before(to) {
		return f
	}
	f.from, f.to = from, to
	// Walk the hours of the zone's clock: each step ends at the next
	// boundary of the clock's hour, so a day the clock goes back has two
	// cells of one hour, and a day it goes forward has none for the hour
	// it skips.
	for t := from; t.Before(to); {
		local := t.In(zone.loc)
		into := time.Duration(local.Minute())*time.Minute + time.Duration(local.Second())*time.Second + time.Duration(local.Nanosecond())
		end := t.Add(time.Hour - into)
		date := local.Format(time.DateOnly)
		if len(f.dates) == 0 || f.dates[len(f.dates)-1] != date {
			f.dates = append(f.dates, date)
		}
		c := hourCell{date: date, hour: local.Hour(), start: t, end: earliest(end, to), dateIndex: len(f.dates) - 1}
		c.known = c.start.Before(now)
		f.cells = append(f.cells, c)
		t = end
	}
	return f
}

// task folds one task: its day, and, when it was created in the
// selection's range, the period's counts. A task whose time does not
// parse has no day and is in no count.
func (f *delegationFold) task(t task.DelegatedTask) error {
	d := f.zone.day(t.CreatedAt)
	if d == "" {
		return nil
	}
	f.days[d]++
	if t.CreatedAt < f.since || t.CreatedAt >= f.until {
		return nil
	}
	f.out.Tasks++
	switch delegationOutcome(t.State, t.Outcome) {
	case DelegationSucceeded:
		f.out.Outcomes.Succeeded++
	case DelegationFailed:
		f.out.Outcomes.Failed++
	case DelegationCanceled:
		f.out.Outcomes.Canceled++
	default:
		f.out.Outcomes.Open++
	}
	if t.Session {
		f.out.Connected++
	}
	key := DelegationGroup{Key: t.Profile, Session: t.Session}
	if t.Session {
		key.Key = ""
	}
	f.profiles[key]++
	return nil
}

// span takes one hosted attempt's time for the hours. A time with no trust is
// left out and counted.
func (f *delegationFold) span(a task.AttemptSpan) error {
	start, err := time.Parse(task.TimeLayout, a.CreatedAt)
	if err != nil {
		f.out.Hours.LeftOut++
		return nil
	}
	end := f.now
	switch a.Phase {
	case task.PhaseUncertain, task.PhaseResolved:
		f.out.Hours.LeftOut++
		return nil
	case task.PhasePending, task.PhaseRunning, task.PhaseCancelling, task.PhaseDraining:
		if a.EndedAt != "" {
			if end, err = time.Parse(task.TimeLayout, a.EndedAt); err != nil {
				f.out.Hours.LeftOut++
				return nil
			}
		}
	default:
		if end, err = time.Parse(task.TimeLayout, a.EndedAt); err != nil {
			f.out.Hours.LeftOut++
			return nil
		}
	}
	start, end = latest(start, f.from), earliest(earliest(end, f.to), f.now)
	if !start.Before(end) {
		return nil
	}
	f.spans[a.SessionID] = append(f.spans[a.SessionID], span{start, end})
	return nil
}

// cut adds the union of each executor session's times to the hour
// cells: one session is one agent, so it gives a cell at most the cell's
// length, however many of its attempts overlap there (a queued attempt).
// Sessions add. It gives the
// number of sessions with time in the range.
func (f *delegationFold) cut() int {
	for _, list := range f.spans {
		slices.SortFunc(list, func(a, b span) int { return a.start.Compare(b.start) })
		merged := list[:1]
		for _, s := range list[1:] {
			if last := &merged[len(merged)-1]; !s.start.After(last.end) {
				last.end = latest(last.end, s.end)
			} else {
				merged = append(merged, s)
			}
		}
		for _, s := range merged {
			i := sort.Search(len(f.cells), func(i int) bool { return f.cells[i].end.After(s.start) })
			for ; i < len(f.cells) && f.cells[i].start.Before(s.end); i++ {
				c := &f.cells[i]
				c.sum += int64(earliest(s.end, c.end).Sub(latest(s.start, c.start)))
			}
		}
	}
	return len(f.spans)
}

// done gives the folded answer: the days with a task in date order, the
// profiles bounded, and the hours of each date, in whole seconds rounded
// down.
func (f *delegationFold) done() UsageDelegation {
	out := f.out
	for _, d := range slices.Sorted(maps.Keys(f.days)) {
		out.Days = append(out.Days, DelegationDay{Date: d, Tasks: f.days[d]})
	}
	for k, n := range f.profiles {
		k.Tasks = n
		out.Profiles = append(out.Profiles, k)
	}
	boundProfiles(&out, nil)
	out.Hours.Sessions = f.cut()
	for _, d := range f.dates {
		out.Hours.Days = append(out.Hours.Days, DelegationHourDay{Date: d, Seconds: make([]*int64, 24)})
	}
	for _, c := range f.cells {
		if !c.known {
			continue
		}
		slot := &out.Hours.Days[c.dateIndex].Seconds[c.hour]
		// Two cells of one hour (the clock went back): the slot holds the
		// larger, so a session gives a slot at most 3600 seconds. That is
		// low by the smaller one, never high. Rounded down.
		if n := c.sum / int64(time.Second); *slot == nil || n > **slot {
			*slot = &n
		}
	}
	return out
}

// boundProfiles orders the profile groups, the largest first, and keeps
// DelegationProfilesMax; the others go to the rest with rest (a machine's own
// rest).
func boundProfiles(d *UsageDelegation, rest *DelegationRest) {
	slices.SortFunc(d.Profiles, func(a, b DelegationGroup) int {
		return cmp.Or(cmp.Compare(b.Tasks, a.Tasks), cmp.Compare(a.Key, b.Key), func() int {
			if a.Session == b.Session {
				return 0
			}
			if a.Session {
				return 1
			}
			return -1
		}())
	})
	if len(d.Profiles) > DelegationProfilesMax {
		if rest == nil {
			rest = &DelegationRest{}
		}
		for _, g := range d.Profiles[DelegationProfilesMax:] {
			rest.Groups++
			rest.Tasks += g.Tasks
		}
		d.Profiles = d.Profiles[:DelegationProfilesMax]
	}
	d.ProfilesRest = rest
}

// mergeDelegation merges the delegated work of the machines that answered: each
// machine's tasks are of its own ledger, so the sums add and nothing is counted
// twice. A machine without an answer adds nothing: the figures can be low,
// never high.
func mergeDelegation(parts []peerUsage) *UsageDelegation {
	out := &UsageDelegation{Profiles: []DelegationGroup{}, Machines: []DelegationGroup{}, Days: []DelegationDay{},
		Hours: DelegationHours{Unit: DelegationUnit, Days: []DelegationHourDay{}}}
	profiles := map[DelegationGroup]int{}
	days := map[string]int{}
	hours := map[string][]*int64{}
	var rest *DelegationRest
	for _, p := range parts {
		if p.answer == nil || p.answer.Delegation == nil {
			continue
		}
		d := p.answer.Delegation
		out.Tasks += d.Tasks
		out.Connected += d.Connected
		out.Outcomes.Succeeded += d.Outcomes.Succeeded
		out.Outcomes.Failed += d.Outcomes.Failed
		out.Outcomes.Canceled += d.Outcomes.Canceled
		out.Outcomes.Open += d.Outcomes.Open
		out.Machines = append(out.Machines, DelegationGroup{Key: p.machine.ID, Tasks: d.Tasks})
		for _, g := range d.Profiles {
			n := g.Tasks
			g.Tasks = 0
			profiles[g] += n
		}
		if r := d.ProfilesRest; r != nil {
			if rest == nil {
				rest = &DelegationRest{}
			}
			rest.Groups += r.Groups
			rest.Tasks += r.Tasks
		}
		for _, x := range d.Days {
			days[x.Date] += x.Tasks
		}
		for _, x := range d.Hours.Days {
			to := hours[x.Date]
			if to == nil {
				to = make([]*int64, 24)
				hours[x.Date] = to
			}
			for i, v := range x.Seconds {
				if v == nil {
					continue
				}
				if to[i] == nil {
					to[i] = new(int64)
				}
				*to[i] += *v
			}
		}
		out.Hours.LeftOut += d.Hours.LeftOut
		out.Hours.Sessions += d.Hours.Sessions
	}
	for g, n := range profiles {
		g.Tasks = n
		out.Profiles = append(out.Profiles, g)
	}
	boundProfiles(out, rest)
	for _, d := range slices.Sorted(maps.Keys(days)) {
		out.Days = append(out.Days, DelegationDay{Date: d, Tasks: days[d]})
	}
	for _, d := range slices.Sorted(maps.Keys(hours)) {
		out.Hours.Days = append(out.Hours.Days, DelegationHourDay{Date: d, Seconds: hours[d]})
	}
	return out
}

// checkDelegation checks a machine's delegated work at the boundary of the read
// across machines, against the query asked (q, with its zone and ranges). It
// refuses a malformed or impossible answer whole, and checks only form, bounds
// and identities that hold for every valid answer at any selection. Otherwise a
// machine's figures are its own statement, as its tokens are.
func checkDelegation(d *UsageDelegation, q federation.UsageQuery) error {
	switch {
	case (d != nil) != q.Delegation:
		return fmt.Errorf("its delegated work is not the one asked for")
	case d == nil:
		return nil
	}
	o := d.Outcomes
	bad := d.Tasks < 0 || d.Connected < 0 || d.Connected > d.Tasks ||
		o.Succeeded < 0 || o.Failed < 0 || o.Canceled < 0 || o.Open < 0 || o.Succeeded+o.Failed+o.Canceled+o.Open != d.Tasks ||
		d.Hours.LeftOut < 0 || d.Hours.Sessions < 0 || d.Hours.Unit != DelegationUnit ||
		len(d.Profiles) > DelegationProfilesMax || len(d.Machines) != 0 || d.Profiles == nil || d.Days == nil || d.Hours.Days == nil
	sum := 0
	for _, g := range d.Profiles {
		bad = bad || g.Tasks <= 0 || len(g.Key) > 64 || g.Session && g.Key != ""
		sum += g.Tasks
	}
	if r := d.ProfilesRest; r != nil {
		bad = bad || r.Groups <= 0 || r.Tasks <= 0
		sum += r.Tasks
	}
	if bad || sum != d.Tasks {
		return fmt.Errorf("its delegated work is not well formed")
	}
	// The ranges asked, as dates of the zone asked.
	zone, err := parseZone(q.Zone)
	if err != nil || q.Days == nil {
		return fmt.Errorf("its delegated work has no zone and no days asked")
	}
	since, err1 := time.Parse(time.RFC3339Nano, q.Since)
	until, err2 := time.Parse(time.RFC3339Nano, q.Until)
	daysSince, err3 := time.Parse(time.RFC3339Nano, q.Days.Since)
	daysUntil, err4 := time.Parse(time.RFC3339Nano, q.Days.Until)
	if err := errors.Join(err1, err2, err3, err4); err != nil || !since.Before(until) || !daysSince.Before(daysUntil) {
		return fmt.Errorf("its delegated work answers no closed range")
	}
	date := func(t time.Time) string { return t.In(zone.loc).Format(time.DateOnly) }
	for i, x := range d.Days {
		_, err := time.Parse(time.DateOnly, x.Date)
		if err != nil || x.Tasks <= 0 || i > 0 && d.Days[i-1].Date >= x.Date || x.Date < date(daysSince) || x.Date > date(daysUntil.Add(-time.Nanosecond)) {
			return fmt.Errorf("its delegated days are not dates of the range asked")
		}
	}
	// Every date of the selection, in order, each with 24 values.
	var want []string
	for t := since; t.Before(until); t = t.Add(time.Hour) {
		if k := date(t); len(want) == 0 || want[len(want)-1] != k {
			want = append(want, k)
		}
	}
	if k := date(until.Add(-time.Nanosecond)); want[len(want)-1] != k {
		want = append(want, k)
	}
	if len(d.Hours.Days) != len(want) {
		return fmt.Errorf("its hours are not the dates of the range asked")
	}
	most := int64(3600) * int64(d.Hours.Sessions)
	for i, x := range d.Hours.Days {
		if x.Date != want[i] || len(x.Seconds) != 24 {
			return fmt.Errorf("its hours are not the dates of the range asked")
		}
		for _, v := range x.Seconds {
			if v != nil && (*v < 0 || *v > most) {
				return fmt.Errorf("an hour of its delegated work is over its sessions")
			}
		}
	}
	return nil
}

// delegationBounds checks the ranges of a read with the delegated work: the
// selection's range is closed and at most DelegationHoursMax, since its hours
// are sent; the day series' range is set, closed and at most DelegationDaysMax.
func delegationBounds(sel task.UsageSelection) error {
	span := func(since, until string, most time.Duration) bool {
		a, err1 := time.Parse(task.TimeLayout, since)
		b, err2 := time.Parse(task.TimeLayout, until)
		return err1 == nil && err2 == nil && b.Sub(a) <= most
	}
	if !span(sel.Since, sel.Until, DelegationHoursMax) || sel.Wider == nil || !span(sel.Wider.Since, sel.Wider.Until, DelegationDaysMax) {
		return fail(InvalidArgument, "The delegated work needs the day series, a range of at most 92 days and days of at most 201 days, each with since and until.")
	}
	return nil
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// validStamp says whether a text is an RFC 3339 time.
func validStamp(s string) bool {
	_, err := time.Parse(time.RFC3339Nano, s)
	return err == nil
}
