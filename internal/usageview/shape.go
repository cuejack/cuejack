package usageview

import (
	"cmp"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/service"
)

// Shape makes the view from the one answer of Query, where now is the time
// on the zone's clock. The main figure, the amount and the kinds are the
// answer's total, the rows its groups, and the chart and the card its day
// series: all of one read. The one sum made here is a figure's tokens
// (sumTokens).
func Shape(sel Selection, seq int64, a service.UsageAnswer, now time.Time) (View, error) {
	today := civil(now)
	from, to, err := span(sel, today)
	if err != nil {
		return View{}, err
	}
	if a.Days == nil || a.Zone == "" || a.Coverage == "" {
		return View{}, &service.Error{Code: service.Unavailable, Message: "The usage read did not give the day series of the view."}
	}
	v := View{Selection: sel, Seq: seq, Zone: a.Zone, AsOf: now.UTC().Format(time.RFC3339),
		Min: today.AddDate(0, 0, -RangeBack).Format(time.DateOnly), Max: today.Format(time.DateOnly),
		Days: []Day{}, Spark: []Day{}, Ticks: []Tick{}, Groups: []Group{}, Machines: []Machine{}}
	switch sel.Period {
	case PeriodToday:
		v.Label, v.When = "Today", dayTip(today)
	case Period7:
		v.Label, v.When = "7 days", daySpan(from, to)
	case Period30:
		v.Label, v.When = "30 days", daySpan(from, to)
	default:
		v.Label, v.When = "Range", daySpan(from, to)
	}
	// The days of the read, by date. One boundary says which days are
	// counted: the first counted day or, when days were cut, by the read or
	// by a machine for its own answer, the first day that is known whole,
	// whichever is later. From it on a date without a group has no record;
	// before it no date is counted, with a group or without one. A group
	// marked lacking has no number either.
	byDay := map[string]service.UsageSum{}
	lacking := map[string]bool{}
	known := countedFrom(a.Machines, a.Days.Groups, now.Location())
	if c := a.Days.GroupsCut; c != nil {
		// A cut that names no day says nothing of any date.
		known = max(known, cmp.Or(c.From, noDay))
	}
	for _, g := range a.Days.Groups {
		if g.Lacking {
			lacking[g.Key] = true
		} else {
			byDay[g.Key] = g.UsageSum
		}
	}
	dayFigure := func(key string) (Figure, *int64) {
		if key < known || lacking[key] {
			return Figure{Compact: "—", Exact: "—", Amount: "—"}, nil
		}
		return figure(byDay[key]), sumTokens(byDay[key])
	}
	day := func(d time.Time, counted bool) Day {
		f, tokens := dayFigure(d.Format(time.DateOnly))
		return Day{Date: d.Format(time.DateOnly), Tip: dayTip(d), Counted: counted, Tokens: tokens, Compact: f.Compact, Amount: f.Amount}
	}
	// A day's value for the average: a known day without a record is 0;
	// a day that is not known, or has records and no number, has none.
	value := func(d time.Time) (float64, bool) {
		_, t := dayFigure(d.Format(time.DateOnly))
		if t == nil {
			return 0, false
		}
		return float64(*t), true
	}
	// Every day of the chart has its place, known or not: a day that is
	// not known has no bar, no amount and no zero. The average of a day
	// is the mean of the 7 days that end with it, and exists only when
	// all 7 are known: the line has no point elsewhere, and never a mean
	// of fewer days.
	series := func(first, last time.Time) ([]Day, float64, string) {
		out, top, lastAvg := []Day{}, 0.0, ""
		labeled := false
		n := int(last.Sub(first)/(24*time.Hour)) + 1
		for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
			t := day(d, !d.Before(from) && !d.After(to))
			t.Label = dayLabel(d, first, last, n, !labeled)
			labeled = labeled || t.Label != ""
			sum, whole := 0.0, true
			for i := 0; i < 7; i++ {
				x, ok := value(d.AddDate(0, 0, -i))
				sum, whole = sum+x, whole && ok
			}
			if whole {
				avg := sum / 7
				t.Average = &avg
				top = math.Max(top, avg)
				lastAvg = compact(int64(math.Round(avg)))
			} else {
				lastAvg = ""
			}
			if t.Tokens != nil {
				top = math.Max(top, float64(*t.Tokens))
			}
			out = append(out, t)
		}
		return out, top, lastAvg
	}
	var top float64
	v.Days, top, v.Average = series(chartFrom(sel, from, today), to)
	if d, err := time.Parse(time.DateOnly, known); err == nil && known != noDay && len(v.Days) > 0 && v.Days[0].Date < known {
		v.Since = &Since{Date: known, Label: dayMonth(d)}
	}
	v.Top = niceTop(top * 1.02)
	if top > 0 {
		v.Ticks = []Tick{{v.Top, axisLabel(v.Top)}, {v.Top / 2, axisLabel(v.Top / 2)}}
	}
	var sparkTop float64
	v.Spark, sparkTop, _ = series(today.AddDate(0, 0, -6), today)
	for i := range v.Spark {
		v.Spark[i].Counted = v.Spark[i].Date == today.Format(time.DateOnly)
	}
	v.SparkTop = niceTop(sparkTop * 1.02)
	v.Today, _ = dayFigure(today.Format(time.DateOnly))

	v.Figure = figure(a.Total)
	v.Kinds = kinds(a.Total)
	// No record in the period and in every day read: the empty state.
	v.Empty = a.Total.Records == 0 && len(a.Days.Groups) == 0 && a.Days.Rest == nil
	// No selected machine answered: the read knows no figure,
	// which is not a known zero and not an empty ledger.
	if answered(a.Machines) == 0 {
		v.Figure, v.Empty = Figure{Compact: "—", Exact: "—", Amount: "—"}, false
		for i := range v.Kinds {
			v.Kinds[i].Exact = "—"
		}
	}
	names := map[string]string{}
	for _, m := range a.Machines {
		names[m.ID] = m.Name
		v.Machines = append(v.Machines, Machine{ID: m.ID, Name: m.Name, State: m.State, Reason: m.Reason})
		if m.State != service.UsageAnswered {
			v.Away = append(v.Away, Absent{Name: m.Name, Line: AbsentLine(m), Reason: m.Reason})
		}
	}
	total := sumTokens(a.Total)
	row := func(key string, u service.UsageSum) Group {
		f := figure(u)
		g := Group{Key: key, Compact: f.Compact, Amount: f.Amount, Kinds: kinds(u), PriceGap: priceGap(u.Amount)}
		g.NoPrice = g.PriceGap && (u.Amount.USD == nil)
		if t := sumTokens(u); t != nil && total != nil && *total > 0 {
			g.Share = math.Min(1, float64(*t)/float64(*total))
		}
		return g
	}
	var unpriced []service.UsageGroup
	var unnamed *Group
	for _, g := range a.Groups {
		r := row(g.Key, g.UsageSum)
		switch sel.By {
		case service.UsageByModel:
			r.Name, r.Mono = g.Key, true
			if g.Key == "" {
				// The records without a model name are a collection, not a
				// model: the last group, marked.
				r.Name, r.Mono, r.Unnamed = "Unknown", false, true
				unnamed = &r
				continue
			} else if a := g.Amount; a != nil && (a.Unpriced["no_price"] > 0 || a.Unpriced["no_kind_price"] > 0) {
				unpriced = append(unpriced, g)
			}
		case service.UsageByHarness:
			// Read gives the key its readable name. A session of a profile without a
			// provider has no harness name: a generic ACP agent.
			if r.Name = g.Key; g.Key == "" {
				r.Name = GenericHarnessName
			}
		default:
			if r.Name = names[g.Key]; r.Name == "" {
				r.Name = g.Key
			}
		}
		v.Groups = append(v.Groups, r)
	}
	if unnamed != nil {
		v.Groups = append(v.Groups, *unnamed)
	}
	if a.Delegation != nil {
		v.Delegation = shapeDelegation(sel, *a.Delegation, a.Machines, names, from, to, now)
	}
	if a.Rest != nil && a.GroupsCut != nil {
		r := row("", *a.Rest)
		r.Name = strconv.Itoa(max(a.GroupsCut.Of-a.GroupsCut.Shown, 1)) + " more"
		v.Rest = &r
	}
	// The mark and its line show only for a price that is missing for known
	// tokens, by the read's typed reasons.
	if amount := a.Total.Amount; priceGap(amount) {
		v.Figure.Partial = true
		for _, r := range priceReasons {
			if amount.Unpriced[r] > 0 {
				v.Figure.Reasons = append(v.Figure.Reasons, r)
			}
		}
		switch {
		case len(unpriced) > 0:
			var list []string
			for _, g := range unpriced {
				list = append(list, g.Key)
			}
			v.Figure.NoteModels = strings.Join(list, ", ")
			// One model with no amount at all: its tokens are the ones
			// without an amount, as the read gives them.
			if t := sumTokens(unpriced[0].UsageSum); len(unpriced) == 1 && unpriced[0].Amount.USD == nil && t != nil {
				v.Figure.Note = compact(*t) + " tokens have no amount."
			}
		case amount.Unpriced["pricing_unavailable"] > 0:
			v.Figure.Note = "The price is not known for a part of these tokens."
		}
	}
	return v, nil
}

// noDay is the boundary when no day is counted: it is after every date.
const noDay = "9999-12-31"

// countedFrom is the first counted day, a date of loc: the earliest day on
// which a machine of the read counted any usage. A machine that answered
// counts every turn of its tasks from capturedSince and the usage that
// sessions report from itemsSince. A turn from before capturedSince is
// counted when it has a row, and no time of the read says since when: a day
// of the series with a record is itself the evidence that the day was
// counted. A time that does not parse gives no day; with no time and no
// record no day is counted (noDay).
func countedFrom(machines []service.UsageMachine, days []service.UsageGroup, loc *time.Location) string {
	first := noDay
	for _, g := range days {
		// A record whose time is no time has the key "".
		if g.Key != "" {
			first = min(first, g.Key)
		}
	}
	for _, m := range machines {
		if m.State != service.UsageAnswered {
			continue
		}
		for _, stamp := range []string{m.CapturedSince, m.ItemsSince} {
			if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
				first = min(first, at.In(loc).Format(time.DateOnly))
			}
		}
	}
	return first
}

// priceReasons are the incompleteness reasons that mean a price is missing
// for tokens that are known. tokens_unknown and model_unknown are token
// incompleteness, which no owner view shows.
var priceReasons = []string{"no_price", "no_kind_price", "pricing_unavailable"}

func priceGap(a *price.Amount) bool {
	if a == nil {
		return false
	}
	for _, r := range priceReasons {
		if a.Unpriced[r] > 0 {
			return true
		}
	}
	return false
}

// AbsentLine words a machine without an answer by its typed state.
func AbsentLine(m service.UsageMachine) string {
	name := m.Name
	if name == "" {
		name = m.ID
	}
	switch m.State {
	case service.UsageSlow:
		return name + " was slow to answer"
	case service.UsageRefused:
		return name + " does not share its usage"
	case service.UsageNotSupported:
		return name + " needs a newer Cuejack"
	case service.UsageNewer:
		return name + " runs a newer Cuejack: update this computer"
	case service.UsageNotAsked:
		return name + " was not asked"
	}
	return name + " did not answer"
}

// sumTokens is the tokens of a sum: input, output, cache write and cache
// read (reasoning is part of output). Null when no kind has a number, or
// when the four do not fit.
func sumTokens(u service.UsageSum) *int64 {
	var n int64
	some := false
	for _, k := range []service.KindSum{u.Input, u.Output, u.CacheWrite, u.CacheRead} {
		if k.Overflow {
			return nil
		}
		if k.Tokens == nil {
			continue
		}
		if *k.Tokens < 0 || *k.Tokens > math.MaxInt64-n {
			return nil
		}
		n, some = n+*k.Tokens, true
	}
	// No record at all is 0 tokens; records without a number are unknown.
	if !some && u.Records > 0 {
		return nil
	}
	return &n
}

func figure(u service.UsageSum) Figure {
	f := Figure{Compact: "—", Exact: "—", Amount: "—"}
	if t := sumTokens(u); t != nil {
		f.Compact, f.Exact = compact(*t), exact(*t)
	}
	switch {
	case u.Amount != nil && u.Amount.USD != nil:
		f.Amount = money(*u.Amount.USD)
	case u.Records == 0:
		f.Amount = "$0.00"
	}
	return f
}

func kinds(u service.UsageSum) []Kind {
	total := 0.0
	if t := sumTokens(u); t != nil {
		total = float64(*t)
	}
	var out []Kind
	for _, r := range []struct {
		key, name string
		sum       service.KindSum
	}{{"in", "Input", u.Input}, {"out", "Output", u.Output}, {"cw", "Cache write", u.CacheWrite}, {"cr", "Cache read", u.CacheRead}} {
		k := Kind{Key: r.key, Name: r.name, Exact: "—"}
		switch {
		case r.sum.Tokens != nil:
			k.Exact = exact(*r.sum.Tokens)
			if n := float64(*r.sum.Tokens); total > 0 {
				k.Share, k.Percent = n/total, percent(n/total)
			}
		case u.Records == 0:
			k.Exact = "0"
		}
		out = append(out, k)
	}
	return out
}

func percent(share float64) string {
	if p := share * 100; p < 10 {
		return strconv.FormatFloat(p, 'f', 1, 64) + "%"
	}
	return strconv.Itoa(int(math.Round(share*100))) + "%"
}

// compact is a count in the short form: 18.83M, 240.5M, 311K, 6.2K.
func compact(n int64) string {
	f := float64(n)
	switch {
	case n >= 1e9:
		return strconv.FormatFloat(f/1e9, 'f', 2, 64) + "B"
	case n >= 1e8:
		return strconv.FormatFloat(f/1e6, 'f', 1, 64) + "M"
	case n >= 1e6:
		return strconv.FormatFloat(f/1e6, 'f', 2, 64) + "M"
	case n >= 1e5:
		return strconv.Itoa(int(math.Round(f/1e3))) + "K"
	case n >= 1e3:
		return strconv.FormatFloat(f/1e3, 'f', 1, 64) + "K"
	}
	return strconv.FormatInt(n, 10)
}

// exact is a count with thousands separators.
func exact(n int64) string { return grouped(strconv.FormatInt(n, 10)) }

func grouped(digits string) string {
	var b strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// money is the read's rounded USD ("1234.50") with the dollar sign.
func money(usd string) string {
	whole, cents, _ := strings.Cut(usd, ".")
	if cents == "" {
		cents = "00"
	}
	return "$" + grouped(whole) + "." + cents
}

func niceTop(v float64) float64 {
	if v <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10} {
		if m*p >= v {
			return m * p
		}
	}
	return 10 * p
}

func axisLabel(v float64) string {
	trim := func(x float64, digits int) string {
		return strconv.FormatFloat(math.Round(x*math.Pow10(digits))/math.Pow10(digits), 'f', -1, 64)
	}
	switch {
	case v >= 1e9:
		return trim(v/1e9, 2) + "B"
	case v >= 1e6:
		return trim(v/1e6, 2) + "M"
	case v >= 1e3:
		return trim(v/1e3, 1) + "K"
	}
	return trim(v, 0)
}

func dayMonth(d time.Time) string { return d.Format("2 Jan") }
func dayTip(d time.Time) string   { return d.Format("Mon 2 Jan") }
func daySpan(a, b time.Time) string {
	if a.Month() == b.Month() && a.Year() == b.Year() {
		return strconv.Itoa(a.Day()) + " – " + dayMonth(b)
	}
	return dayMonth(a) + " – " + dayMonth(b)
}

// dayLabel is a bar's label under the axis, "" for none: every day up to
// 7 days, every second day up to 14, else each Monday and the last day.
// The first label of a chart, and the first of a month, name the month.
func dayLabel(d, first, last time.Time, n int, lead bool) string {
	i := int(d.Sub(first) / (24 * time.Hour))
	switch {
	case n <= 7:
		return d.Format("Mon 2")
	case n <= 14:
		if i%2 != 0 {
			return ""
		}
		if lead || d.Day() <= 2 {
			return dayMonth(d)
		}
	default:
		if d.Weekday() != time.Monday && !(d.Equal(last) && last.Weekday() > time.Wednesday) {
			return ""
		}
		if lead || d.Day() <= 7 && d.Weekday() == time.Monday {
			return dayMonth(d)
		}
	}
	return strconv.Itoa(d.Day())
}

// answered is the number of the read's machines that answered: the typed
// states of the merged answer, which hold the selected machines only.
func answered(machines []service.UsageMachine) int {
	n := 0
	for _, m := range machines {
		if m.State == service.UsageAnswered {
			n++
		}
	}
	return n
}

// GenericHarnessName names the harness group of sessions of profiles
// without a provider: every generic ACP agent is in it.
const GenericHarnessName = "Generic ACP agents"
