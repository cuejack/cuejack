package usageview

import (
	"math"
	"strconv"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// Delegation is the view's delegated work: the "Delegated" page and its
// entry card, from the same read as the tokens. Every count is of tasks, a
// task counted on the machine whose ledger holds it.
type Delegation struct {
	// Figure is the tasks created in the period.
	Figure Count `json:"figure"`
	// Today and Spark are the entry card: today's tasks and the last 7
	// days; Today is null when today is not counted. TodayExact is Today
	// as a screen writes it ("1,204"), absent when Today is null.
	Today      *int      `json:"today"`
	TodayExact string    `json:"todayExact,omitempty"`
	Spark      []TaskDay `json:"spark"`
	SparkTop   float64   `json:"sparkTop"`
	// Days is the chart of tasks, the same days as the tokens' chart;
	// Since is set when a day of it is before the first task.
	Days  []TaskDay `json:"days"`
	Since *Since    `json:"since,omitempty"`
	Top   float64   `json:"top"`
	Ticks []Tick    `json:"ticks"`
	// Outcomes are succeeded, failed, canceled and open, in that order.
	Outcomes []Outcome `json:"outcomes"`
	Hours    Hours     `json:"hours"`
	// Profiles are the groups by executor profile, the largest first;
	// ProfilesRest is "N more". Machines are the groups by machine.
	Profiles     []TaskGroup `json:"profiles"`
	ProfilesRest *TaskGroup  `json:"profilesRest,omitempty"`
	Machines     []TaskGroup `json:"machines"`
	// Notes say what the other counts do not hold: each is one sentence.
	// The sentences about the hours are Hours.Notes. A screen
	// draws every sentence of both lists.
	Notes []string `json:"notes"`
	// Empty: no task in the period and in the days read.
	Empty bool `json:"empty,omitempty"`
}

// Count is a number of tasks and its exact form ("1,204"). Tasks is null
// and Exact "—" when no selected machine answered.
type Count struct {
	Tasks *int   `json:"tasks"`
	Exact string `json:"exact"`
}

// TaskDay is one day of the tasks' chart. Tasks is null when the day is
// not counted: it is before the first task of every machine that
// answered.
type TaskDay struct {
	Date    string `json:"date"`
	Label   string `json:"label"`
	Tip     string `json:"tip"`
	Tasks   *int   `json:"tasks"`
	Counted bool   `json:"counted,omitempty"`
}

// Outcome is one part of the outcomes' bar: Share is 0 to 1 of the
// figure.
type Outcome struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	Tasks   int     `json:"tasks"`
	Exact   string  `json:"exact"`
	Percent string  `json:"percent"`
	Share   float64 `json:"share"`
}

// Hours is the agents at work by hour: a row for each day of the period, 24
// values in Unit (session-seconds: one session gives an hour at most 3600),
// by the hour of the zone's clock. A screen divides a value by 3600 for the
// sessions at work in that hour. Top is the scale's top, a whole number of
// agents in seconds. LeftOut counts the attempts with no known end, which
// are in no value. Now is the time of the read on the zone's clock, in
// hours (14.5 is 14:30), when the last row is today: the place of the "now"
// mark. Notes are the sentences about what the hours do not hold.
type Hours struct {
	Unit    string    `json:"unit"`
	Rows    []HourRow `json:"rows"`
	Top     float64   `json:"top"`
	LeftOut int       `json:"leftOut"`
	Now     *float64  `json:"now,omitempty"`
	Notes   []string  `json:"notes"`
}

// HourRow is one day's 24 values. A value is null for an hour after now,
// an hour that the zone's clock skips, or a day that is not counted.
type HourRow struct {
	Date    string   `json:"date"`
	Label   string   `json:"label"`
	Tip     string   `json:"tip"`
	Seconds []*int64 `json:"seconds"`
}

// TaskGroup is one group: Share is its part of the figure (0 to 1).
// Session marks the delegations to a connected session.
type TaskGroup struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	Session bool    `json:"session,omitempty"`
	Tasks   int     `json:"tasks"`
	Exact   string  `json:"exact"`
	Share   float64 `json:"share"`
}

// Names of groups that have no key of their own.
const (
	SessionGroupName   = "Connected sessions"
	NoProfileGroupName = "No profile"
)

// shapeDelegation shapes the read's delegated work for the view's period
// [from, to] at now; names are the machines' display names.
func shapeDelegation(sel Selection, d service.UsageDelegation, machines []service.UsageMachine, names map[string]string, from, to time.Time, now time.Time) *Delegation {
	today := civil(now)
	out := &Delegation{Figure: count(d.Tasks), Spark: []TaskDay{}, Days: []TaskDay{}, Ticks: []Tick{},
		Outcomes: []Outcome{}, Hours: Hours{Unit: d.Hours.Unit, Rows: []HourRow{}, LeftOut: d.Hours.LeftOut, Notes: []string{}},
		Profiles: []TaskGroup{}, Machines: []TaskGroup{}, Notes: []string{}}
	// The first counted day: the earliest first task of a machine that
	// answered. Before it no task was created on any of them; with no
	// task on any, no day is counted.
	known := noDay
	for _, m := range machines {
		if at, err := time.Parse(time.RFC3339Nano, m.TasksSince); err == nil && m.State == service.UsageAnswered {
			known = min(known, at.In(now.Location()).Format(time.DateOnly))
		}
	}
	byDay := map[string]int{}
	for _, x := range d.Days {
		byDay[x.Date] = x.Tasks
	}
	if to.Equal(today) {
		at := float64(now.Hour()) + float64(now.Minute())/60
		out.Hours.Now = &at
	}
	tasks := func(day time.Time) *int {
		key := day.Format(time.DateOnly)
		if key < known {
			return nil
		}
		n := byDay[key]
		return &n
	}
	series := func(first, last time.Time, counted func(time.Time) bool) ([]TaskDay, float64) {
		out, top := []TaskDay{}, 0.0
		labeled := false
		n := int(last.Sub(first)/(24*time.Hour)) + 1
		for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
			t := TaskDay{Date: day.Format(time.DateOnly), Tip: dayTip(day), Tasks: tasks(day), Counted: counted(day)}
			t.Label = dayLabel(day, first, last, n, !labeled)
			labeled = labeled || t.Label != ""
			if t.Tasks != nil {
				top = math.Max(top, float64(*t.Tasks))
			}
			out = append(out, t)
		}
		return out, top
	}
	var top float64
	out.Days, top = series(chartFrom(sel, from, today), to, func(day time.Time) bool { return !day.Before(from) && !day.After(to) })
	if day, err := time.Parse(time.DateOnly, known); err == nil && known != noDay && len(out.Days) > 0 && out.Days[0].Date < known {
		out.Since = &Since{Date: known, Label: dayMonth(day)}
	}
	out.Top = niceTop(top * 1.02)
	if top > 0 {
		out.Ticks = []Tick{{out.Top, axisLabel(out.Top)}, {out.Top / 2, axisLabel(out.Top / 2)}}
	}
	var sparkTop float64
	out.Spark, sparkTop = series(today.AddDate(0, 0, -6), today, func(day time.Time) bool { return day.Equal(today) })
	out.SparkTop = niceTop(sparkTop * 1.02)
	out.Today = tasks(today)
	if out.Today != nil {
		out.TodayExact = exact(int64(*out.Today))
	}
	out.Empty = d.Tasks == 0 && len(d.Days) == 0
	if answered(machines) == 0 {
		// No selected machine answered: no figure, no bar and no group.
		// The days and the card are not counted already: no
		// machine gave a first task.
		out.Figure, out.Empty = Count{Exact: "—"}, false
		out.Today, out.TodayExact = nil, ""
		out.Notes = append(out.Notes, "No selected machine answered, so no figure is known.")
		for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
			out.Hours.Rows = append(out.Hours.Rows, HourRow{Date: day.Format(time.DateOnly), Label: day.Format("Mon 2"), Tip: dayTip(day), Seconds: make([]*int64, 24)})
		}
		out.Hours.Top = 3600
		return out
	}

	for _, o := range []struct {
		key, name string
		n         int
	}{{service.DelegationSucceeded, "Succeeded", d.Outcomes.Succeeded}, {service.DelegationFailed, "Failed", d.Outcomes.Failed},
		{service.DelegationCanceled, "Canceled", d.Outcomes.Canceled}, {service.DelegationOpen, "Open", d.Outcomes.Open}} {
		x := Outcome{Key: o.key, Name: o.name, Tasks: o.n, Exact: exact(int64(o.n)), Percent: "0%"}
		if d.Tasks > 0 {
			x.Share = float64(o.n) / float64(d.Tasks)
			x.Percent = percent(x.Share)
		}
		out.Outcomes = append(out.Outcomes, x)
	}

	// The hours of each day of the period, as the read cut them in the
	// view's zone. A day that is not counted, and an hour after now on
	// the view's clock, have no value, whatever a machine sent.
	hours := map[string][]*int64{}
	for _, x := range d.Hours.Days {
		hours[x.Date] = x.Seconds
	}
	var most int64
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		key := day.Format(time.DateOnly)
		row := HourRow{Date: key, Label: day.Format("Mon 2"), Tip: dayTip(day), Seconds: make([]*int64, 24)}
		if got := hours[key]; key >= known && len(got) == 24 {
			for h, v := range got {
				if v == nil || day.After(today) || day.Equal(today) && h > now.Hour() {
					continue
				}
				n := *v
				row.Seconds[h] = &n
				most = max(most, n)
			}
		}
		out.Hours.Rows = append(out.Hours.Rows, row)
	}
	out.Hours.Top = float64(max(1, (most+3599)/3600) * 3600)

	group := func(key, name string, session bool, n int) TaskGroup {
		g := TaskGroup{Key: key, Name: name, Session: session, Tasks: n, Exact: exact(int64(n))}
		if d.Tasks > 0 {
			g.Share = math.Min(1, float64(n)/float64(d.Tasks))
		}
		return g
	}
	for _, g := range d.Profiles {
		name := g.Key
		switch {
		case g.Session:
			name = SessionGroupName
		case g.Key == "":
			name = NoProfileGroupName
		}
		out.Profiles = append(out.Profiles, group(g.Key, name, g.Session, g.Tasks))
	}
	if r := d.ProfilesRest; r != nil {
		g := group("", strconv.Itoa(max(r.Groups, 1))+" more", false, r.Tasks)
		out.ProfilesRest = &g
		out.Notes = append(out.Notes, "A group can be low: a machine listed only its largest groups, and the others are in the last row.")
	}
	for _, g := range d.Machines {
		name := names[g.Key]
		if name == "" {
			name = g.Key
		}
		out.Machines = append(out.Machines, group(g.Key, name, false, g.Tasks))
	}

	if d.Connected > 0 {
		out.Hours.Notes = append(out.Hours.Notes, "Tasks given to connected sessions are counted, but they have no hours: the hours are the executors that Cuejack runs.")
	}
	switch n := d.Hours.LeftOut; {
	case n == 1:
		out.Hours.Notes = append(out.Hours.Notes, "1 attempt has no known end and is not in the hours.")
	case n > 1:
		out.Hours.Notes = append(out.Hours.Notes, exact(int64(n))+" attempts have no known end and are not in the hours.")
	}
	for _, m := range machines {
		if m.State != service.UsageAnswered {
			out.Notes = append(out.Notes, "The tasks of a machine that did not answer are not counted.")
			break
		}
	}
	return out
}

func count(n int) Count { return Count{Tasks: &n, Exact: exact(int64(n))} }
