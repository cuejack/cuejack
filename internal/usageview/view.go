// Package usageview shapes the owner's token usage view (usage-view.md): a
// selection in, one document out that an owner screen draws without
// computing a figure. It makes one usage read for a view, so every figure
// of the view is of one snapshot.
package usageview

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// Periods of a selection.
const (
	PeriodToday = "today"
	Period7     = "7d"
	Period30    = "30d"
	PeriodRange = "range"
)

// Bounds of a Range: its days, and how far back it starts, so
// that the day series of at most 200 days holds the range, the
// 6 days before it and every day up to today.
const (
	RangeDays = 90
	RangeBack = 180
)

// Max bounds a view document, in bytes of the local API's encoder.
const Max = 256 << 10

// Selection is what a screen asks for. From and To are dates of a Range
// (YYYY-MM-DD, To included) in the view's zone. By is model, harness or
// machine. Machine is "" for every machine, "this" or a machine id. Zone
// is the asker's time zone; "" is the local zone of the daemon
// that answers.
type Selection struct {
	Period  string `json:"period"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	By      string `json:"by"`
	Machine string `json:"machine,omitempty"`
	Zone    string `json:"zone,omitempty"`
}

// View is the shaped usage view. Selection and Seq are the asker's, as it
// sent them; Zone is the zone the view used, and every date of the view is
// a local date of it.
type View struct {
	Selection Selection `json:"selection"`
	Seq       int64     `json:"seq"`
	Zone      string    `json:"zone"`
	AsOf      string    `json:"asOf"`
	// Today is the entry card: today's figure and the last 7 days.
	Today    Figure  `json:"today"`
	Spark    []Day   `json:"spark"`
	SparkTop float64 `json:"sparkTop"`
	// Label and When head the page; Min and Max bound the dates of a
	// Range.
	Label string `json:"label"`
	When  string `json:"when"`
	Min   string `json:"min"`
	Max   string `json:"max"`
	// Empty: no record in the period and in the days read.
	Empty  bool   `json:"empty,omitempty"`
	Figure Figure `json:"figure"`
	// Days is the chart; Average names its last 7-day average; Top and
	// Ticks are its axis. Since is set when a day of the chart is not
	// counted: the first counted day.
	Days    []Day   `json:"days"`
	Since   *Since  `json:"since,omitempty"`
	Average string  `json:"average,omitempty"`
	Top     float64 `json:"top"`
	Ticks   []Tick  `json:"ticks"`
	Kinds   []Kind  `json:"kinds"`
	Groups  []Group `json:"groups"`
	Rest    *Group  `json:"rest,omitempty"`
	// Machines are the machines of the read with their typed states;
	// Away words those that gave no answer.
	Machines []Machine `json:"machines"`
	Away     []Absent  `json:"away,omitempty"`
	// Delegation is the delegated work of the same read.
	Delegation *Delegation `json:"delegation,omitempty"`
}

// Figure is a main figure: the tokens in the compact and the exact form,
// and the amount. Partial is the "Partial" mark at the amount, and Reasons
// the typed reasons for it; Note and NoteModels word them.
type Figure struct {
	Compact    string   `json:"compact"`
	Exact      string   `json:"exact"`
	Amount     string   `json:"amount"`
	Partial    bool     `json:"partial,omitempty"`
	Reasons    []string `json:"reasons,omitempty"`
	Note       string   `json:"note,omitempty"`
	NoteModels string   `json:"noteModels,omitempty"`
}

// Since is the first counted day, a local date of the view's
// zone, and its short form ("12 Nov"). Every day before it is not counted.
type Since struct {
	Date  string `json:"date"`
	Label string `json:"label"`
}

// Day is one day of a chart, a local date of the view's zone. Counted days
// are in the main figure, the others are context. Tokens is null when the
// day is not counted (it is before the first counted day) or its records
// have no number. Average is the mean of the 7 days that end with this
// one, null when one of them has no tokens.
type Day struct {
	Date    string   `json:"date"`
	Label   string   `json:"label"`
	Tip     string   `json:"tip"`
	Tokens  *int64   `json:"tokens"`
	Compact string   `json:"compact"`
	Amount  string   `json:"amount"`
	Counted bool     `json:"counted,omitempty"`
	Average *float64 `json:"average"`
}

type Tick struct {
	Value float64 `json:"value"`
	Label string  `json:"label"`
}

// Kind is one of the four kinds, which a view lists in the order Input,
// Output, Cache write, Cache read: its exact count ("—" when no record
// gave one) and its share of the tokens (0 to 1).
type Kind struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	Exact   string  `json:"exact"`
	Percent string  `json:"percent"`
	Share   float64 `json:"share"`
}

// Group is one row of the groups: Share is its part of the main figure (0
// to 1). NoPrice replaces the amount when no token of it has a price;
// PriceGap marks an amount that lacks a price for a part. Name is the
// key for a model, and a harness's and a machine's display name. Unnamed
// marks the records without a model name: a collection, not
// a model, always the last group.
type Group struct {
	Key      string  `json:"key"`
	Name     string  `json:"name"`
	Mono     bool    `json:"mono,omitempty"`
	Unnamed  bool    `json:"unnamed,omitempty"`
	Compact  string  `json:"compact"`
	Amount   string  `json:"amount"`
	NoPrice  bool    `json:"noPrice,omitempty"`
	PriceGap bool    `json:"priceGap,omitempty"`
	Share    float64 `json:"share"`
	Kinds    []Kind  `json:"kinds"`
}

// Machine is a machine of the read: State is its typed state
// (service.UsageAnswered and the read's states), Reason the read's
// line for a machine without an answer.
type Machine struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// Absent words a machine that gave no answer: one quiet line.
type Absent struct {
	Name   string `json:"name"`
	Line   string `json:"line"`
	Reason string `json:"reason,omitempty"`
}

// Reader is the owner's usage read that a view is made from: the service
// under the owner's authority. UsageZone resolves a zone to
// its canonical name and location; a zone that the machine does not know
// is its error.
type Reader interface {
	UsageZone(zone string) (string, *time.Location, error)
	Usage(ctx context.Context, q service.UsageQuery) (service.UsageAnswer, error)
	// HarnessName is a harness's name on the owner's screens, its key when
	// no plugin names it.
	HarnessName(key string) string
}

func invalid(format string, args ...any) error {
	return &service.Error{Code: service.InvalidArgument, Message: fmt.Sprintf(format, args...)}
}

// Read makes the view of a selection at now: it resolves the
// zone, makes one query, calls the read once and shapes the answer. There
// is no second read, so the main figure, the chart and the card are of
// one snapshot of each machine and of one set of machines.
func Read(ctx context.Context, r Reader, sel Selection, seq int64, now time.Time) (View, error) {
	zone, loc, err := r.UsageZone(sel.Zone)
	if err != nil {
		return View{}, err
	}
	q, err := Query(sel, zone, now.In(loc))
	if err != nil {
		return View{}, err
	}
	a, err := r.Usage(ctx, q)
	if err != nil {
		return View{}, err
	}
	if a.Delegation == nil {
		return View{}, &service.Error{Code: service.Unavailable, Message: "The usage read did not give the delegated work of the view."}
	}
	v, err := Shape(sel, seq, a, now.In(loc))
	if err != nil {
		return View{}, err
	}
	if sel.By == service.UsageByHarness {
		for i := range v.Groups {
			if g := &v.Groups[i]; g.Key != "" {
				g.Name = r.HarnessName(g.Key)
			}
		}
	}
	var b bytes.Buffer
	if err := service.EncodeJSON(&b, v); err != nil || b.Len() > Max {
		return View{}, &service.Error{Code: service.Unavailable, Message: "The usage view is larger than 256 KiB, so it is not sent."}
	}
	return v, nil
}

// civil is the calendar date of a time on its own clock, as a UTC
// midnight: dates are counted in days without a zone's clock changes.
func civil(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// span gives the days the main figure counts, first and last, for a
// selection on the day today.
func span(sel Selection, today time.Time) (from, to time.Time, err error) {
	switch sel.Period {
	case PeriodToday:
		return today, today, nil
	case Period7:
		return today.AddDate(0, 0, -6), today, nil
	case Period30:
		return today.AddDate(0, 0, -29), today, nil
	case PeriodRange:
		from, err1 := time.Parse(time.DateOnly, sel.From)
		to, err2 := time.Parse(time.DateOnly, sel.To)
		if err1 != nil || err2 != nil || to.Before(from) || to.After(today) ||
			from.Before(today.AddDate(0, 0, -RangeBack)) || to.Sub(from) >= RangeDays*24*time.Hour {
			return from, to, invalid("A range is at most %d days, starts at most %d days back and ends today or before.", RangeDays, RangeBack)
		}
		return from, to, nil
	}
	return from, to, invalid("period must be today, 7d, 30d or range.")
}

// chartFrom is the chart's first day: Today shows the 6 days before it as
// context; the other periods show their own days.
func chartFrom(sel Selection, from, today time.Time) time.Time {
	if sel.Period == PeriodToday {
		return today.AddDate(0, 0, -6)
	}
	return from
}

// Query is the one read of a view, for a selection in the resolved zone,
// where now is the time on that zone's clock: the owner's read across
// machines with prices and the delegated work, the period by the shown
// grouping, and the day series from 6 days before the chart's first day
// (the 7-day average needs them) or 12 days back, whichever is earlier, up
// to today. Every bound is a date of the zone, which the read turns into
// instants.
func Query(sel Selection, zone string, now time.Time) (service.UsageQuery, error) {
	today := civil(now)
	from, to, err := span(sel, today)
	if err != nil {
		return service.UsageQuery{}, err
	}
	switch sel.By {
	case service.UsageByModel, service.UsageByHarness, service.UsageByMachine:
	default:
		return service.UsageQuery{}, invalid("by must be model, harness or machine.")
	}
	since := chartFrom(sel, from, today).AddDate(0, 0, -6)
	if spark := today.AddDate(0, 0, -12); spark.Before(since) {
		since = spark
	}
	date := func(t time.Time) string { return t.Format(time.DateOnly) }
	return service.UsageQuery{Prices: true, Machines: true, Delegation: true, Machine: sel.Machine, Zone: zone, By: sel.By,
		Since: date(from), Until: date(to.AddDate(0, 0, 1)),
		Days: &service.UsageSpan{Since: date(since), Until: date(today.AddDate(0, 0, 1))}}, nil
}
