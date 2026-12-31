package usageview_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/usageview/viewtest"
)

func sel(period, by string) usageview.Selection { return usageview.Selection{Period: period, By: by} }

func view(t *testing.T, rows []viewtest.Row, s usageview.Selection) usageview.View {
	t.Helper()
	v, err := viewtest.View(rows, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func read(t *testing.T, r *viewtest.Reader, s usageview.Selection) usageview.View {
	t.Helper()
	v, err := usageview.Read(context.Background(), r, s, 0, viewtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func isCode(err error, code service.Code) bool {
	var e *service.Error
	return errors.As(err, &e) && e.Code == code
}

// A record arrives after the read started, also with a machine that gave
// no answer.
func TestViewOneRead(t *testing.T) {
	for _, c := range []struct {
		sel                              usageview.Selection
		since, until, daysSince, zoneAsk string
	}{
		{sel(usageview.PeriodToday, "model"), "2026-11-13", "2026-11-14", "2026-11-01", ""},
		{sel(usageview.Period7, "harness"), "2026-11-07", "2026-11-14", "2026-11-01", ""},
		{sel(usageview.Period30, "machine"), "2026-10-15", "2026-11-14", "2026-10-09", ""},
		{usageview.Selection{Period: usageview.PeriodRange, From: "2026-10-24", To: "2026-11-06", By: "model", Machine: "m_mbp", Zone: "UTC"}, "2026-10-24", "2026-11-07", "2026-10-18", "UTC"},
	} {
		r := &viewtest.Reader{Rows: viewtest.Base()}
		v, err := usageview.Read(context.Background(), r, c.sel, 41, viewtest.Now)
		if err != nil {
			t.Fatal(err)
		}
		if r.Asked() != 1 {
			t.Fatalf("%+v: %d reads", c.sel, r.Asked())
		}
		q := r.Queries[0]
		if !q.Machines || !q.Prices || q.Machine != c.sel.Machine || q.By != c.sel.By || q.Zone != "UTC" || q.Since != c.since || q.Until != c.until || q.Limit != 0 ||
			q.Days == nil || q.Days.Since != c.daysSince || q.Days.Until != "2026-11-14" {
			t.Fatalf("%+v: query %+v days %+v", c.sel, q, q.Days)
		}
		if v.Selection != c.sel || v.Seq != 41 || v.Zone != "UTC" || v.Selection.Zone != c.zoneAsk || v.AsOf != "2026-11-13T12:00:00Z" {
			t.Fatalf("%+v: echo %+v seq %d zone %q asOf %s", c.sel, v.Selection, v.Seq, v.Zone, v.AsOf)
		}
	}
	// The probe: a record arrives after every read. With one read the
	// view has it everywhere or nowhere.
	end := viewtest.Days - 1
	r := &viewtest.Reader{Rows: viewtest.Base()}
	r.Edit = func(*service.UsageAnswer) {
		r.Rows = append(r.Rows, viewtest.Row{Day: end, Model: "claude-opus-5-5", Harness: "claude", Mach: "m_mini", In: 1_000_000, Priced: true})
	}
	for i, want := range []string{"18,826,843", "19,826,843", "20,826,843"} {
		v := read(t, r, sel(usageview.PeriodToday, "model"))
		bar := v.Days[len(v.Days)-1]
		if v.Figure.Exact != want || v.Today.Exact != want || *bar.Tokens != *v.Spark[6].Tokens || fmt.Sprint(*bar.Tokens) != strings.ReplaceAll(want, ",", "") || r.Asked() != i+1 {
			t.Fatalf("read %d: figure %s card %s bar %d, %d reads", i, v.Figure.Exact, v.Today.Exact, *bar.Tokens, r.Asked())
		}
	}
	// A machine without an answer: the figure, the bar and the card are
	// of the machines that answered, all three.
	v := read(t, &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, sel(usageview.PeriodToday, "model"))
	if bar := v.Days[len(v.Days)-1]; v.Figure.Exact != "11,388,189" || v.Today.Exact != v.Figure.Exact || *bar.Tokens != 11388189 || len(v.Away) != 1 {
		t.Fatalf("figure=%s bar=%d card=%s away=%+v", v.Figure.Exact, *bar.Tokens, v.Today.Exact, v.Away)
	}
	// A zone that the answering machine does not know is its refusal.
	if _, err := usageview.Read(context.Background(), &viewtest.Reader{}, usageview.Selection{Period: "today", By: "model", Zone: "Mars/Olympus"}, 0, viewtest.Now); !isCode(err, service.InvalidArgument) {
		t.Fatalf("an unknown zone: %v", err)
	}
	// An answer without the day series is no view.
	old := &viewtest.Reader{Rows: viewtest.Base(), Edit: func(a *service.UsageAnswer) { a.Days = nil }}
	if _, err := usageview.Read(context.Background(), old, sel(usageview.PeriodToday, "model"), 0, viewtest.Now); !isCode(err, service.Unavailable) {
		t.Fatalf("an answer without days: %v", err)
	}
}

func TestViewPeriods(t *testing.T) {
	for _, c := range []struct {
		sel           usageview.Selection
		days, counted int
		when          string
	}{
		{sel(usageview.PeriodToday, "model"), 7, 1, "Fri 13 Nov"},
		{sel(usageview.Period7, "harness"), 7, 7, "7 – 13 Nov"},
		{sel(usageview.Period30, "machine"), 30, 30, "15 Oct – 13 Nov"},
		{usageview.Selection{Period: usageview.PeriodRange, From: "2026-10-24", To: "2026-11-06", By: "model", Machine: "m_mbp"}, 14, 14, "24 Oct – 6 Nov"},
	} {
		v := view(t, viewtest.Base(), c.sel)
		n := 0
		for _, day := range v.Days {
			if day.Counted {
				n++
			}
		}
		if len(v.Days) != c.days || n != c.counted || v.When != c.when || len(v.Spark) != 7 || v.Today.Compact != map[bool]string{true: "7.44M", false: "18.83M"}[c.sel.Machine != ""] ||
			v.Min != "2026-05-17" || v.Max != "2026-11-13" {
			t.Fatalf("%+v: %d days, %d counted, %q, today %s, %s to %s", c.sel, len(v.Days), n, v.When, v.Today.Compact, v.Min, v.Max)
		}
	}
	// The main figure is the read's total of the period.
	if v := view(t, viewtest.Base(), sel(usageview.Period30, "model")); v.Figure.Compact != "240.5M" || v.Figure.Amount != "$233.25" {
		t.Fatalf("30 days: %+v", v.Figure)
	}
	for _, bad := range []usageview.Selection{
		{Period: usageview.PeriodRange, From: "2026-11-10", To: "2026-11-14", By: "model"}, // ends after today
		{Period: usageview.PeriodRange, From: "2026-11-10", To: "2026-11-09", By: "model"},
		{Period: usageview.PeriodRange, From: "2026-05-01", To: "2026-05-02", By: "model"}, // more than 180 days back
		{Period: usageview.PeriodRange, From: "2026-08-01", To: "2026-11-13", By: "model"}, // more than 90 days
		{Period: usageview.PeriodRange, From: "24 Oct", To: "2026-11-06", By: "model"},
		{Period: usageview.PeriodToday, By: "task"}, {Period: "week", By: "model"},
	} {
		r := &viewtest.Reader{Rows: viewtest.Base()}
		if _, err := usageview.Read(context.Background(), r, bad, 0, viewtest.Now); !isCode(err, service.InvalidArgument) || r.Asked() != 0 {
			t.Fatalf("accepted %+v: %v, %d reads", bad, err, r.Asked())
		}
	}
	// Today is the day on the zone's clock: at 12:00 UTC on 13 Nov it is
	// 14 Nov in Kiritimati (UTC+14), and the query's dates follow.
	q, err := usageview.Query(sel(usageview.PeriodToday, "model"), "Pacific/Kiritimati", viewtest.Now.In(time.FixedZone("", 14*3600)))
	if err != nil || q.Since != "2026-11-14" || q.Until != "2026-11-15" || q.Days.Since != "2026-11-02" || q.Days.Until != "2026-11-15" || q.Zone != "Pacific/Kiritimati" {
		t.Fatalf("%+v %+v %v", q, q.Days, err)
	}
}

func TestViewShape(t *testing.T) {
	v := view(t, viewtest.Base(), sel(usageview.PeriodToday, service.UsageByModel))
	if v.Today.Compact != "18.83M" || v.Today.Amount != "$18.02" || len(v.Spark) != 7 || !v.Spark[6].Counted || v.Spark[5].Counted {
		t.Fatalf("the card: %+v %+v", v.Today, v.Spark)
	}
	if v.Label != "Today" || v.When != "Fri 13 Nov" || v.Figure.Compact != "18.83M" || v.Figure.Exact != "18,826,843" || v.Figure.Amount != "$18.02" || v.Figure.Partial || v.Empty {
		t.Fatalf("the figure: %+v", v)
	}
	// Today shows 6 context days and today; only today is counted.
	if len(v.Days) != 7 || v.Days[0].Date != "2026-11-07" || v.Days[0].Counted || !v.Days[6].Counted || v.Days[0].Label != "Sat 7" || v.Days[6].Tip != "Fri 13 Nov" {
		t.Fatalf("the days: %+v", v.Days)
	}
	// The line: each day's mean of the 7 days that end with it, from the
	// 6 days before the chart.
	var sum int64
	for _, d := range v.Days {
		if d.Average == nil {
			t.Fatal("a known day has no average", d)
		}
		sum += *d.Tokens
	}
	if got := *v.Days[6].Average; got != float64(sum)/7 || v.Average != "8.71M" {
		t.Fatal("the last average", got, float64(sum)/7, v.Average)
	}
	if v.Top != 2e7 || len(v.Ticks) != 2 || v.Ticks[0].Label != "20M" || v.Ticks[1].Label != "10M" {
		t.Fatalf("the axis: %v %+v", v.Top, v.Ticks)
	}
	var names, counts []string
	for _, k := range v.Kinds {
		names, counts = append(names, k.Name), append(counts, k.Exact)
	}
	if strings.Join(names, ",") != "Input,Output,Cache write,Cache read" || strings.Join(counts, " ") != "103,937 206,521 311,016 18,205,369" ||
		v.Kinds[3].Percent != "97%" || v.Kinds[0].Percent != "0.6%" {
		t.Fatalf("the kinds: %+v", v.Kinds)
	}
	if len(v.Groups) != 3 || v.Groups[0].Name != "claude-opus-5-5" || !v.Groups[0].Mono || v.Groups[0].Compact != "9.91M" || v.Groups[0].Amount != "$10.24" ||
		v.Groups[0].Share < 0.52 || v.Groups[0].Share > 0.53 || len(v.Groups[0].Kinds) != 4 || v.Rest != nil {
		t.Fatalf("the groups: %+v", v.Groups)
	}
	// A harness keeps its key as its name (a screen words it); a machine
	// has its display name.
	h := view(t, viewtest.Base(), sel(usageview.PeriodToday, service.UsageByHarness))
	m := view(t, viewtest.Base(), sel(usageview.PeriodToday, service.UsageByMachine))
	if h.Groups[0].Name != "claude" || h.Groups[0].Key != "claude" || h.Groups[0].Mono || m.Groups[0].Name != "Mac mini" || m.Groups[1].Name != "MacBook Pro" {
		t.Fatalf("harness and machine names: %+v %+v", h.Groups, m.Groups)
	}
	// A session of a profile without a provider has no harness name: its
	// group is the generic ACP agents'.
	generic := append(viewtest.Base(), viewtest.Row{Day: viewtest.Days - 1, Model: "agent-model", Mach: "m_mini", In: 5200, Out: 40, CR: 14800})
	if g := view(t, generic, sel(usageview.PeriodToday, service.UsageByHarness)).Groups; !slices.ContainsFunc(g, func(x usageview.Group) bool {
		return x.Key == "" && x.Name == usageview.GenericHarnessName
	}) {
		t.Fatalf("generic harness group: %+v", g)
	}
	labels := func(s usageview.Selection) string {
		var out []string
		for _, d := range view(t, viewtest.Base(), s).Days {
			if d.Label != "" {
				out = append(out, d.Label)
			}
		}
		return strings.Join(out, ",")
	}
	if got := labels(sel(usageview.Period30, "model")); got != "19 Oct,26,2 Nov,9,13" {
		t.Fatal(got)
	}
	if got := labels(usageview.Selection{Period: usageview.PeriodRange, From: "2026-10-24", To: "2026-11-06", By: "model"}); got != "24 Oct,26,28,30,1 Nov,3,5" {
		t.Fatal(got)
	}
	if got := labels(sel(usageview.Period7, "model")); got != "Sat 7,Sun 8,Mon 9,Tue 10,Wed 11,Thu 12,Fri 13" {
		t.Fatal(got)
	}
}

// Cut groups and days, and a day that lacks a machine's part.
func TestViewCutAndLackingDays(t *testing.T) {
	s := sel(usageview.Period30, service.UsageByModel)
	v := read(t, &viewtest.Reader{Rows: viewtest.Base(), Limit: 2, DayLimit: 20}, s)
	if len(v.Groups) != 2 || v.Rest == nil || v.Rest.Name != "1 more" || v.Rest.Compact != "46.22M" || v.Rest.Amount != "$93.50" {
		t.Fatalf("groups %+v rest %+v", v.Groups, v.Rest)
	}
	// The figure stays the read's total: groups and rest are its parts.
	if v.Figure.Compact != "240.5M" {
		t.Fatal(v.Figure)
	}
	// Every day of the period has its place. The 10 days before the
	// first day kept (25 Oct) are not known: no bar, no amount, no zero.
	// The line starts where 7 known days end, on 31 Oct.
	if len(v.Days) != 30 || v.Days[0].Date != "2026-10-15" || v.Days[10].Date != "2026-10-25" || v.Average != "8.71M" {
		t.Fatalf("days %d first %+v", len(v.Days), v.Days[0])
	}
	for i, d := range v.Days {
		if (i < 10) != (d.Tokens == nil) || (i < 10) != (d.Compact == "—" && d.Amount == "—") || (i < 16) != (d.Average == nil) || !d.Counted {
			t.Fatalf("day %d %s: %+v", i, d.Date, d)
		}
	}
	lack := func(dates ...string) func(*service.UsageAnswer) {
		return func(a *service.UsageAnswer) {
			for i := range a.Days.Groups {
				if slices.Contains(dates, a.Days.Groups[i].Key) {
					a.Days.Groups[i].Lacking = true
				}
			}
		}
	}
	v = read(t, &viewtest.Reader{Rows: viewtest.Base(), Edit: lack("2026-11-09")}, sel(usageview.PeriodToday, "model"))
	if d := v.Days[2]; d.Date != "2026-11-09" || d.Tokens != nil || d.Compact != "—" || d.Average != nil || v.Days[1].Average == nil || v.Days[6].Average != nil || v.Average != "" || v.Today.Compact != "18.83M" {
		t.Fatalf("a lacking day: %+v, today %+v", d, v.Today)
	}
	v = read(t, &viewtest.Reader{Rows: viewtest.Base(), Edit: lack("2026-11-13")}, sel(usageview.PeriodToday, "model"))
	if v.Today.Compact != "—" || v.Today.Amount != "—" || v.Days[6].Tokens != nil || v.Figure.Compact != "18.83M" {
		t.Fatalf("a lacking today: %+v %+v", v.Today, v.Days[6])
	}
}

// No record, a day without one, records without a number, and a sum over
// the largest number.
func TestViewEmptyNoDataOverflow(t *testing.T) {
	s := sel(usageview.PeriodToday, service.UsageByModel)
	v := view(t, viewtest.Scene("empty"), s)
	if !v.Empty || len(v.Groups) != 0 || len(v.Ticks) != 0 {
		t.Fatalf("empty: %+v", v)
	}
	v = view(t, viewtest.Scene("nodata"), s)
	if v.Empty || v.Figure.Compact != "0" || v.Figure.Amount != "$0.00" || *v.Days[6].Tokens != 0 || *v.Days[2].Tokens != 0 || v.Days[2].Date != "2026-11-09" ||
		v.Average != "4.24M" || v.Kinds[0].Exact != "0" || len(v.Groups) != 0 || v.Today.Compact != "0" {
		t.Fatalf("no data: %+v %+v", v.Figure, v.Days)
	}
	v = read(t, &viewtest.Reader{Rows: viewtest.Base(), Edit: func(a *service.UsageAnswer) {
		a.Total.CacheRead = service.KindSum{Partial: true, Overflow: true}
		a.Total.Amount.PicoUSD, a.Total.Amount.USD, a.Total.Amount.Overflow = nil, nil, true
		last := &a.Days.Groups[len(a.Days.Groups)-1]
		last.Input, last.Output, last.CacheRead, last.CacheWrite = service.KindSum{}, service.KindSum{}, service.KindSum{}, service.KindSum{}
	}}, s)
	if v.Figure.Compact != "—" || v.Figure.Exact != "—" || v.Figure.Amount != "—" || v.Kinds[3].Exact != "—" || v.Kinds[0].Exact != "103,937" {
		t.Fatalf("overflow: %+v %+v", v.Figure, v.Kinds)
	}
	// Today has records and no number: no bar, no average, "—" on the card.
	if v.Days[6].Tokens != nil || v.Days[6].Average != nil || v.Days[5].Average == nil || v.Today.Compact != "—" || v.Average != "" {
		t.Fatalf("a day without a number: %+v today %+v", v.Days[6], v.Today)
	}
}

func TestViewMachines(t *testing.T) {
	s := sel(usageview.PeriodToday, service.UsageByMachine)
	v := read(t, &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, s)
	if len(v.Away) != 1 || v.Away[0].Line != "MacBook Pro did not answer" || v.Away[0].Reason == "" || v.Figure.Compact != "11.39M" || len(v.Groups) != 1 || v.Figure.Partial {
		t.Fatalf("%+v %+v", v.Away, v.Figure)
	}
	if len(v.Machines) != 2 || v.Machines[0] != (usageview.Machine{ID: "m_mini", Name: "Mac mini", State: service.UsageAnswered}) ||
		v.Machines[1].State != service.UsageUnreachable || v.Machines[1].Reason == "" {
		t.Fatalf("machines: %+v", v.Machines)
	}
	for state, want := range map[string]string{service.UsageSlow: "MacBook Pro was slow to answer", service.UsageRefused: "MacBook Pro does not share its usage",
		service.UsageNotSupported: "MacBook Pro needs a newer Cuejack", service.UsageUnreadable: "MacBook Pro did not answer", service.UsageNotAsked: "MacBook Pro was not asked"} {
		v := read(t, &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp", Edit: func(a *service.UsageAnswer) { a.Machines[1].State = state }}, s)
		if v.Away[0].Line != want || v.Machines[1].State != state {
			t.Fatal(state, v.Away[0].Line)
		}
	}
	if v := view(t, viewtest.Base(), s); len(v.Away) != 0 || len(v.Machines) != 2 {
		t.Fatalf("every machine answered: %+v %+v", v.Away, v.Machines)
	}
}

// tokens_unknown, model_unknown, a missing price, and partly counted
// turns.
func TestViewPriceMark(t *testing.T) {
	end := viewtest.Days - 1
	// tokens_unknown only: a turn without usage and a zero-or-missing count.
	rows := append(viewtest.Base(), viewtest.Row{Day: end, Harness: "claude", Mach: "m_mini", Unknown: true})
	rows[len(rows)-2].ZeroOrMissing = true
	s := sel(usageview.PeriodToday, service.UsageByModel)
	v := read(t, &viewtest.Reader{Rows: rows, Edit: func(a *service.UsageAnswer) {
		a.Total.PartialRecords, a.Total.Output.Partial = map[string]int{"nested_calls": 3}, true
		a.Total.Amount.Unpriced["model_unknown"] = 1
		if !a.Total.Amount.Partial || a.Total.Amount.Unpriced["tokens_unknown"] != 2 {
			t.Errorf("the synthetic amount is not partial: %+v", a.Total.Amount)
		}
	}}, s)
	if v.Figure.Partial || v.Figure.Note != "" || v.Figure.NoteModels != "" || v.Figure.Reasons != nil {
		t.Fatalf("tokens_unknown alone shows a mark: %+v", v.Figure)
	}
	for _, g := range v.Groups {
		if g.PriceGap || g.NoPrice {
			t.Fatalf("a group without a price reason is marked: %+v", g)
		}
	}
	raw, _ := json.Marshal(v)
	for _, word := range []string{"nested", "partialRecords", "unknownRecords", "incomplete", "tokens_unknown", "model_unknown"} {
		if strings.Contains(string(raw), word) {
			t.Fatal("the view carries", word)
		}
	}
	// no_price: the mark, its typed reason and the line that names the model.
	v = view(t, viewtest.Scene("partial"), s)
	if !v.Figure.Partial || !slices.Equal(v.Figure.Reasons, []string{"no_price"}) || v.Figure.NoteModels != "gpt-5.6-codex" || v.Figure.Note != "1.03M tokens have no amount." || v.Figure.Compact != "19.86M" || v.Figure.Amount != "$18.02" {
		t.Fatalf("no_price: %+v", v.Figure)
	}
	if g := v.Groups[3]; g.Name != "gpt-5.6-codex" || !g.NoPrice || !g.PriceGap || v.Groups[0].PriceGap {
		t.Fatalf("the group row: %+v", g)
	}
	// Another grouping: the mark only; the group that holds the model
	// has its amount and the mark.
	v = view(t, viewtest.Scene("partial"), sel(usageview.PeriodToday, service.UsageByHarness))
	if !v.Figure.Partial || v.Figure.Note != "" || v.Figure.NoteModels != "" || !v.Groups[1].PriceGap || v.Groups[1].NoPrice || v.Groups[0].PriceGap {
		t.Fatalf("by harness: %+v %+v", v.Figure, v.Groups)
	}
	// A model with a price for a part of its records is named without a
	// token count: the read gives no sum of the unpriced part.
	rows = append(viewtest.Scene("partial"), viewtest.Row{Day: end, Model: "gpt-5.6-codex", Harness: "codex", Mach: "m_mini", In: 10, PIn: 1e6, Priced: true})
	if v = view(t, rows, s); !v.Figure.Partial || v.Figure.NoteModels != "gpt-5.6-codex" || v.Figure.Note != "" {
		t.Fatalf("partly priced: %+v", v.Figure)
	}
	// No price table: one quiet line.
	for _, reason := range []string{"pricing_unavailable"} {
		v = read(t, &viewtest.Reader{Rows: viewtest.Base(), Edit: func(a *service.UsageAnswer) {
			a.Total.Amount.Partial, a.Total.Amount.Unpriced = true, map[string]int{reason: 2}
		}}, s)
		if !v.Figure.Partial || !slices.Equal(v.Figure.Reasons, []string{reason}) || v.Figure.Note != "The price is not known for a part of these tokens." || v.Figure.NoteModels != "" {
			t.Fatalf("%s: %+v", reason, v.Figure)
		}
	}
}

// Every member at its largest: 50 groups (the read's default) with keys of
// 128 bytes (the ledger's bound of a model) that all lack a price, a rest
// row, a Range of 90 days, 17 machines of which 16 gave no answer with
// reasons of 256 bytes, and the delegated work at its largest (50 profiles
// and a rest, 17 machine groups, 90 chart days and 90 rows of 24 hours,
// every number near its largest).
func TestViewBounds(t *testing.T) {
	largest, s := viewtest.Largest, viewtest.LargestSelection
	v := read(t, &viewtest.Reader{Edit: largest(128)}, s)
	var b strings.Builder
	if err := service.EncodeJSON(&b, v); err != nil {
		t.Fatal(err)
	}
	d := v.Delegation
	if len(v.Groups) != 50 || v.Rest == nil || len(v.Days) != 90 || len(v.Spark) != 7 || len(v.Away) != 16 || len(v.Machines) != 17 || !v.Figure.Partial || len(v.Figure.Reasons) != 3 ||
		d == nil || len(d.Profiles) != 50 || d.ProfilesRest == nil || len(d.Machines) != 17 || len(d.Days) != 90 || len(d.Hours.Rows) != 90 ||
		b.Len() > usageview.Max*5/8 {
		t.Fatalf("%d groups, %d days, %d away, %d bytes", len(v.Groups), len(v.Days), len(v.Away), b.Len())
	}
	t.Logf("the largest view is %d bytes of %d", b.Len(), usageview.Max)
	// Keys that no ledger holds: the document is refused, not cut.
	if _, err := usageview.Read(context.Background(), &viewtest.Reader{Edit: largest(4096)}, s, 0, viewtest.Now); !isCode(err, service.Unavailable) {
		t.Fatalf("a view over the bound: %v", err)
	}
}

// A minimal case: the merged days of a machine that cut its series, 7 Nov
// marked, 12 and 13 Nov whole, 8 and 9 Nov hidden in the rest with no
// group. The hidden days must not be known values, and no average may count
// them. As written the cut names no first day, so no date is known at all;
// with the first day that the fixed merge gives (12 Nov), the days from it
// on are known and 14 Nov, with no group, is a known zero.
func TestHiddenDayMustStayUnknown(t *testing.T) {
	sum := func(n int64, records int) service.UsageSum {
		return service.UsageSum{Records: records, Input: service.KindSum{Tokens: &n}}
	}
	answer := func(from string) service.UsageAnswer {
		a := service.UsageAnswer{
			Zone: "UTC", Coverage: service.UsageCoverageComplete,
			Machines: []service.UsageMachine{{ID: "m_mini", State: service.UsageAnswered, CapturedSince: viewtest.Counted}},
			Total:    sum(500, 5),
			Days: &service.UsageDays{
				Groups: []service.UsageGroup{
					{Key: "2026-11-07", Lacking: true, UsageSum: sum(100, 1)},
					{Key: "2026-11-12", UsageSum: sum(100, 1)},
					{Key: "2026-11-13", UsageSum: sum(200, 2)},
				},
				GroupsCut: &service.UsageCut{Shown: 3, Of: 5, Reason: "machine", Kept: "newest", From: from},
			},
		}
		rest := sum(200, 2)
		a.Days.Rest = &rest
		return a
	}
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	v, err := usageview.Shape(usageview.Selection{Period: "7d", By: "model"}, 17, answer(""), now)
	if err != nil {
		t.Fatal(err)
	}
	if v.Days[0].Tokens != nil || v.Days[6].Average != nil {
		t.Fatalf("hidden 8 Nov became a known value: %+v", v.Days)
	}
	for _, d := range v.Days {
		if d.Tokens != nil || d.Average != nil {
			t.Fatalf("a cut that names no day: %s is known: %+v", d.Date, d)
		}
	}
	if v, err = usageview.Shape(usageview.Selection{Period: "7d", By: "model"}, 17, answer("2026-11-12"), now); err != nil {
		t.Fatal(err)
	}
	for i, d := range v.Days {
		if (i < 4) != (d.Tokens == nil) || d.Average != nil {
			t.Fatalf("day %d %s: %+v", i, d.Date, d)
		}
	}
	if *v.Days[4].Tokens != 100 || *v.Days[5].Tokens != 200 || *v.Days[6].Tokens != 0 || v.Days[6].Amount != "$0.00" || v.Figure.Exact != "500" || v.Average != "" {
		t.Fatalf("the known days: %+v, figure %+v", v.Days[4:], v.Figure)
	}
}

// polish reads a view of the polish canvas's record set (viewtest.Polish)
// at now, with the machines counting from counted.
func polish(t *testing.T, rows []viewtest.Row, now time.Time, counted string, s usageview.Selection, edit func(*service.UsageAnswer)) usageview.View {
	t.Helper()
	v, err := usageview.Read(context.Background(), &viewtest.Reader{Rows: rows, Counted: counted, Edit: edit}, s, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// shown is the chart's days in one line: a count, or "-" for a day that is
// not counted.
func shown(days []usageview.Day) string {
	var out []string
	for _, d := range days {
		if d.Tokens == nil {
			if d.Compact != "—" || d.Amount != "—" {
				t := fmt.Sprintf("a day without tokens has a text: %+v", d)
				panic(t)
			}
			out = append(out, "-")
		} else {
			out = append(out, d.Compact)
		}
	}
	return strings.Join(out, " ")
}

func averages(days []usageview.Day) (n int) {
	for _, d := range days {
		if d.Average != nil {
			n++
		}
	}
	return n
}

// The first week: counting began on 12 Nov.
func TestViewFirstWeek(t *testing.T) {
	rows, now, counted := viewtest.Polish(false)
	for _, period := range []string{usageview.PeriodToday, usageview.Period7} {
		v := polish(t, rows, now, counted, sel(period, service.UsageByModel), nil)
		if got := shown(v.Days); got != "- - - - 1.39B 1.25B 41.26M" || shown(v.Spark) != got {
			t.Fatal(period, "the days:", got, "the card:", shown(v.Spark))
		}
		if averages(v.Days) != 0 || averages(v.Spark) != 0 || v.Average != "" {
			t.Fatal(period, "an average of fewer than 7 counted days", v.Average)
		}
		if v.Since == nil || *v.Since != (usageview.Since{Date: "2026-11-12", Label: "12 Nov"}) {
			t.Fatalf("%s: the first counted day: %+v", period, v.Since)
		}
		if v.Top != 1.5e9 || v.SparkTop != 1.5e9 || v.Today.Compact != "41.26M" || v.Today.Amount != "$9.86" || v.Empty {
			t.Fatalf("%s: the axis and the card: %v %v %+v", period, v.Top, v.SparkTop, v.Today)
		}
		if period == usageview.Period7 && (v.Figure.Exact != "2,682,666,097" || v.Figure.Amount != "$640.78") {
			t.Fatalf("the figure of 7 days is the read's total: %+v", v.Figure)
		}
	}
	v := polish(t, rows, now, counted, sel(usageview.Period30, service.UsageByModel), nil)
	if n := strings.Count(shown(v.Days), "-"); len(v.Days) != 30 || n != 27 || averages(v.Days) != 0 || v.Figure.Exact != "2,682,666,097" || v.Since == nil {
		t.Fatalf("30 days: %d days, %d not counted, figure %+v", len(v.Days), n, v.Figure)
	}
	// A period with no day before the first counted day names no date.
	v = polish(t, rows, now, counted, usageview.Selection{Period: usageview.PeriodRange, From: "2026-11-12", To: "2026-11-14", By: service.UsageByModel}, nil)
	if v.Since != nil || shown(v.Days) != "1.39B 1.25B 41.26M" || shown(v.Spark) != "- - - - 1.39B 1.25B 41.26M" {
		t.Fatalf("a range of counted days: %+v %s", v.Since, shown(v.Days))
	}
	// The first counted day is a date of the view's zone: 23:30 UTC on
	// 11 Nov is 12 Nov at +08:00 and 11 Nov in UTC.
	late := "2026-11-11T23:30:00.000000000Z"
	if v = polish(t, rows, now, late, sel(usageview.Period7, service.UsageByModel), nil); v.Since.Date != "2026-11-11" || shown(v.Days) != "- - - 0 1.39B 1.25B 41.26M" {
		t.Fatalf("UTC: %+v %s", v.Since, shown(v.Days))
	}
	var a service.UsageAnswer
	r := &viewtest.Reader{Rows: rows, Counted: late, Edit: func(x *service.UsageAnswer) { a = *x }}
	if _, err := usageview.Read(context.Background(), r, sel(usageview.Period7, service.UsageByModel), 0, now); err != nil {
		t.Fatal(err)
	}
	a.Zone = "+08:00"
	east, err := usageview.Shape(sel(usageview.Period7, service.UsageByModel), 0, a, now.In(time.FixedZone("", 8*3600)))
	if err != nil || east.Since == nil || east.Since.Date != "2026-11-12" {
		t.Fatalf("+08:00: %+v %v", east.Since, err)
	}
}

// The 7th counted day, and a day earlier.
func TestViewSeventhCountedDay(t *testing.T) {
	rows, _, counted := viewtest.Polish(true)
	at := func(day int) usageview.View {
		return polish(t, rows, time.Date(2026, 11, day, 12, 0, 0, 0, time.UTC), counted, sel(usageview.Period7, service.UsageByModel), nil)
	}
	if v := at(17); averages(v.Days) != 0 || v.Average != "" || shown(v.Days)[:2] != "- " || v.Since == nil {
		t.Fatalf("6 counted days: %d points, %q, %s", averages(v.Days), v.Average, shown(v.Days))
	}
	v := at(18)
	if strings.Contains(shown(v.Days), "-") || v.Since != nil || averages(v.Days) != 1 || v.Days[6].Average == nil || averages(v.Spark) != 1 {
		t.Fatalf("7 counted days: %s, %d points, since %+v", shown(v.Days), averages(v.Days), v.Since)
	}
	var sum int64
	for _, d := range v.Days {
		sum += *d.Tokens
	}
	if *v.Days[6].Average != float64(sum)/7 || v.Average == "" {
		t.Fatal("the first point is the mean of the 7 counted days", *v.Days[6].Average, float64(sum)/7, v.Average)
	}
	if v = at(25); averages(v.Days) != 7 || averages(v.Spark) != 7 {
		t.Fatal("two weeks: every day of the card has its point", averages(v.Days))
	}
}

// A machine added later, and a machine without an answer.
func TestViewCountedSinceMachines(t *testing.T) {
	rows, now, _ := viewtest.Polish(false)
	facts := func(mini, miniItems, mbp, mbpItems string) func(*service.UsageAnswer) {
		return func(a *service.UsageAnswer) {
			a.Machines[0].CapturedSince, a.Machines[0].ItemsSince = mini, miniItems
			a.Machines[1].CapturedSince, a.Machines[1].ItemsSince = mbp, mbpItems
		}
	}
	s := sel(usageview.Period7, service.UsageByModel)
	const nov9, nov10, nov12, nov14 = "2026-11-09T08:00:00.000000000Z", "2026-11-10T08:00:00.000000000Z", "2026-11-12T08:00:00.000000000Z", "2026-11-14T08:00:00.000000000Z"
	// The MacBook Pro was paired today; the Mac mini counts from 12 Nov.
	if v := polish(t, rows, now, "", s, facts(nov12, "", nov14, "")); v.Since.Date != "2026-11-12" || shown(v.Days) != "- - - - 1.39B 1.25B 41.26M" {
		t.Fatalf("a machine added later: %+v %s", v.Since, shown(v.Days))
	}
	// Sessions reported usage before the turns were captured.
	if v := polish(t, rows, now, "", s, facts(nov12, nov10, nov14, nov14)); v.Since.Date != "2026-11-10" || shown(v.Days) != "- - 0 0 1.39B 1.25B 41.26M" {
		t.Fatalf("itemsSince before capturedSince: %+v %s", v.Since, shown(v.Days))
	}
	// A turn with a row from before capturedSince is counted:
	// its day is shown with what is known and is the first counted day.
	early := append(slices.Clone(rows), viewtest.Row{Day: 33, Model: "claude-opus-5-5", Harness: "claude", Mach: "m_mini", In: 1500, Priced: true})
	if v := polish(t, early, now, "", s, facts(nov12, "", nov14, "")); v.Since.Date != "2026-11-10" || shown(v.Days) != "- - 1.5K 0 1.39B 1.25B 41.26M" {
		t.Fatalf("a record before capturedSince: %+v %s", v.Since, shown(v.Days))
	}
	// A machine without an answer has no part in the boundary.
	v, err := usageview.Read(context.Background(), &viewtest.Reader{Rows: rows, Absent: "m_mbp", Edit: func(a *service.UsageAnswer) {
		a.Machines[0].CapturedSince, a.Machines[1].CapturedSince = nov12, nov9
	}}, s, 0, now)
	if err != nil || v.Since == nil || v.Since.Date != "2026-11-12" {
		t.Fatalf("an absent machine: %+v %v", v.Since, err)
	}
}

// A cut that names no day.
func TestViewCountedSinceWithDayCut(t *testing.T) {
	rows, now, counted := viewtest.Polish(false)
	cut := func(from string) func(*service.UsageAnswer) {
		return func(a *service.UsageAnswer) {
			a.Days.Rest, a.Days.GroupsCut = &service.UsageSum{}, &service.UsageCut{Shown: 1, Of: 3, Reason: "machine", Kept: "newest", From: from}
		}
	}
	s := sel(usageview.Period7, service.UsageByModel)
	for _, c := range []struct{ from, since, days string }{
		{"2026-11-10", "2026-11-12", "- - - - 1.39B 1.25B 41.26M"},
		{"2026-11-13", "2026-11-13", "- - - - - 1.25B 41.26M"},
	} {
		if v := polish(t, rows, now, counted, s, cut(c.from)); v.Since == nil || v.Since.Date != c.since || shown(v.Days) != c.days || averages(v.Days) != 0 || v.Figure.Exact != "2,682,666,097" {
			t.Fatalf("cut from %s: %+v %s %+v", c.from, v.Since, shown(v.Days), v.Figure)
		}
	}
	if v := polish(t, rows, now, counted, s, cut("")); v.Since != nil || shown(v.Days) != "- - - - - - -" || v.Figure.Exact != "2,682,666,097" {
		t.Fatalf("a cut that names no day: %+v %s", v.Since, shown(v.Days))
	}
}

// No machine answered, or its times do not parse; then no record either.
func TestViewNoCoverageFact(t *testing.T) {
	rows, now, _ := viewtest.Polish(false)
	none := func(a *service.UsageAnswer) { a.Machines[0].CapturedSince, a.Machines[1].CapturedSince = "", "" }
	if v := polish(t, nil, now, "", sel(usageview.Period7, service.UsageByModel), none); v.Since != nil || shown(v.Days) != "- - - - - - -" ||
		shown(v.Spark) != "- - - - - - -" || v.Today.Compact != "—" || len(v.Ticks) != 0 || !v.Empty {
		t.Fatalf("no time and no record: %+v %s", v.Since, shown(v.Days))
	}
	for name, edit := range map[string]func(*service.UsageAnswer){
		"no time": none,
		"not a time": func(a *service.UsageAnswer) {
			a.Machines[0].CapturedSince, a.Machines[1].CapturedSince = "soon", "12 Nov"
		},
		"no answerer": func(a *service.UsageAnswer) {
			a.Machines[0].State, a.Machines[1].State = service.UsageSlow, service.UsageSlow
		},
	} {
		v := polish(t, rows, now, "", sel(usageview.Period7, service.UsageByModel), edit)
		// With no machine that answered there is no figure.
		figure := "2,682,666,097"
		if name == "no answerer" {
			figure = "—"
		}
		if v.Since == nil || v.Since.Date != "2026-11-12" || shown(v.Days) != "- - - - 1.39B 1.25B 41.26M" || shown(v.Spark) != shown(v.Days) || averages(v.Days) != 0 ||
			v.Figure.Exact != figure {
			t.Fatalf("%s: %+v %s %+v", name, v.Since, shown(v.Days), v.Figure)
		}
	}
	// One machine with a usable time is enough for a boundary.
	v := polish(t, rows, now, "", sel(usageview.Period7, service.UsageByModel), func(a *service.UsageAnswer) {
		a.Machines[0].CapturedSince, a.Machines[1].CapturedSince = "2026-11-10T09:30:00.000000000Z", ""
	})
	if v.Since == nil || v.Since.Date != "2026-11-10" {
		t.Fatalf("one usable time: %+v", v.Since)
	}
}

func TestViewKindsHaveNoEnlargedBar(t *testing.T) {
	rows, now, counted := viewtest.Polish(false)
	v := polish(t, rows, now, counted, sel(usageview.PeriodToday, service.UsageByModel), nil)
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{`"enlarged"`, `"small"`} {
		if strings.Contains(string(raw), member) {
			t.Fatal("the view has the member", member)
		}
	}
	var doc struct {
		Kinds  []map[string]any `json:"kinds"`
		Groups []struct {
			Kinds []map[string]any `json:"kinds"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Kinds) != 4 || len(doc.Groups) != 3 || len(doc.Groups[0].Kinds) != 4 || len(doc.Kinds[0]) != 5 {
		t.Fatalf("the kinds of the document: %v %+v", err, doc)
	}
	if k := v.Kinds; k[0].Name != "Input" || k[3].Name != "Cache read" || k[3].Percent != "99%" || k[2].Percent != "0.1%" || k[2].Exact != "43,981" {
		t.Fatalf("the kinds: %+v", k)
	}
}

// Also an answered empty ledger and a partial answer.
func TestViewNoMachineAnswered(t *testing.T) {
	month := usageview.Selection{Period: usageview.Period30, By: service.UsageByModel}
	only := month
	only.Machine = "m_mbp"
	v := read(t, &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, only)
	d := v.Delegation
	if v.Empty || v.Figure.Compact != "—" || v.Figure.Exact != "—" || v.Figure.Amount != "—" || v.Kinds[0].Exact != "—" || v.Today.Exact != "—" || len(v.Away) != 1 ||
		d.Figure.Tasks != nil || d.Figure.Exact != "—" || d.Today != nil || d.TodayExact != "" || d.Empty || len(d.Outcomes) != 0 || len(d.Hours.Rows) != 30 ||
		d.Since != nil || !slices.Contains(d.Notes, "No selected machine answered, so no figure is known.") {
		t.Fatalf("no answer: %+v %+v %+v", v.Figure, v.Today, d)
	}
	for _, r := range d.Hours.Rows {
		for _, x := range r.Seconds {
			if x != nil {
				t.Fatalf("an hour with no answer: %+v", r)
			}
		}
	}
	// A partial answer keeps the sum of the machine that answered.
	if v := read(t, &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, month); v.Figure.Exact == "—" || v.Delegation.Figure.Tasks == nil || *v.Delegation.Figure.Tasks == 0 || len(v.Away) != 1 {
		t.Fatalf("partial: %+v %+v", v.Figure, v.Delegation.Figure)
	}
	// An answered machine with no record is a known zero, and empty.
	if v := read(t, &viewtest.Reader{}, only); !v.Empty || v.Figure.Exact != "0" || v.Figure.Amount != "$0.00" {
		t.Fatalf("an answered empty ledger: %+v empty=%v", v.Figure, v.Empty)
	}
}

// Periods with and without such a task.
func TestViewConnectedNote(t *testing.T) {
	const note = "Tasks given to connected sessions are counted, but they have no hours: the hours are the executors that Cuejack runs."
	month := usageview.Selection{Period: usageview.Period30, By: service.UsageByModel}
	if v := read(t, &viewtest.Reader{Rows: viewtest.Base()}, month); !slices.Contains(v.Delegation.Hours.Notes, note) || slices.Contains(v.Delegation.Notes, note) {
		t.Fatalf("a period with such tasks: %v %v", v.Delegation.Hours.Notes, v.Delegation.Notes)
	}
	none := &viewtest.Reader{Rows: viewtest.Base(), Edit: func(a *service.UsageAnswer) { a.Delegation.Connected = 0 }}
	if v := read(t, none, month); len(v.Delegation.Hours.Notes) != 0 {
		t.Fatalf("a period without such tasks: %v", v.Delegation.Hours.Notes)
	}
}

// Periods that end today and earlier, with no task, and with no machine
// that answered.
func TestViewDelegationToday(t *testing.T) {
	sel := func(period string) usageview.Selection {
		return usageview.Selection{Period: period, By: service.UsageByModel}
	}
	for _, period := range []string{usageview.PeriodToday, usageview.Period7, usageview.Period30} {
		d := read(t, &viewtest.Reader{Rows: viewtest.Base()}, sel(period)).Delegation
		if d.Today == nil || *d.Today != 36 || d.TodayExact != "36" {
			t.Fatalf("%s: today %v", period, d.Today)
		}
		if d.Hours.Now == nil || *d.Hours.Now != 12 {
			t.Fatalf("%s: now %v", period, d.Hours.Now)
		}
	}
	// A range that ends before today: today's count stays, and no "now".
	past := usageview.Selection{Period: usageview.PeriodRange, From: "2026-10-24", To: "2026-11-06", By: service.UsageByModel}
	if d := read(t, &viewtest.Reader{Rows: viewtest.Base()}, past).Delegation; d.Today == nil || *d.Today != 36 || d.Hours.Now != nil {
		t.Fatalf("a past range: %v now %v", d.Today, d.Hours.Now)
	}
	// No task today is a known 0; a ledger with no task has none.
	if d := read(t, &viewtest.Reader{Rows: viewtest.Base(), Work: "zero"}, sel(usageview.PeriodToday)).Delegation; d.Today == nil || *d.Today != 0 || d.TodayExact != "0" || d.Empty {
		t.Fatalf("no task today: %v", d.Today)
	}
	if d := read(t, &viewtest.Reader{Rows: viewtest.Base(), Work: "none"}, sel(usageview.PeriodToday)).Delegation; d.Today != nil || d.TodayExact != "" || !d.Empty || d.Since != nil {
		t.Fatalf("no task: %v since %+v", d.Today, d.Since)
	}
	// The first week: the days before the first task are not counted.
	w := read(t, &viewtest.Reader{Rows: viewtest.Base(), Work: "week"}, sel(usageview.Period7)).Delegation
	if w.Since == nil || w.Since.Label != "9 Nov" || *w.Figure.Tasks != 32 || w.Hours.Rows[1].Seconds[0] != nil || w.Hours.Rows[2].Seconds[0] == nil {
		t.Fatalf("the first week: %+v %+v", w.Since, w.Figure)
	}
}

// Also a group that the read cut.
func TestViewUnnamedLast(t *testing.T) {
	s := sel(usageview.PeriodToday, service.UsageByModel)
	names := func(v usageview.View) []string {
		var out []string
		for _, g := range v.Groups {
			out = append(out, g.Name)
		}
		return out
	}
	// The read ranks it third (4.67M), between two models; the view puts
	// it last.
	v := view(t, viewtest.Scene("unnamed"), s)
	if got := names(v); !slices.Equal(got, []string{"claude-opus-5-5", "gpt-5.5-codex", "claude-fable-5-2", "Unknown"}) {
		t.Fatalf("the groups: %v", got)
	}
	last := v.Groups[3]
	if !last.Unnamed || last.Mono || last.Key != "" || last.Compact != "4.67M" || last.Amount != "—" || last.Share == 0 || v.Groups[0].Unnamed {
		t.Fatalf("the unnamed group: %+v", last)
	}
	if v.Figure.Partial || v.Figure.NoteModels != "" {
		t.Fatalf("a model without a name is no missing price: %+v", v.Figure)
	}
	// Cut groups: it stays last of the shown ones, before "N more".
	v = read(t, &viewtest.Reader{Rows: viewtest.Scene("unnamed"), Limit: 3}, s)
	if got := names(v); !slices.Equal(got, []string{"claude-opus-5-5", "gpt-5.5-codex", "Unknown"}) || v.Rest == nil || v.Rest.Name != "1 more" || v.Rest.Unnamed {
		t.Fatalf("cut: %v %+v", got, v.Rest)
	}
	// The largest group of all is still last.
	rows := append(viewtest.Scene("unnamed"), viewtest.Row{Day: viewtest.Days - 1, Mach: "m_mbp", CR: 40e6})
	v = view(t, rows, s)
	if got := names(v); got[len(got)-1] != "Unknown" || !v.Groups[len(got)-1].Unnamed || v.Groups[len(got)-1].Share < .5 {
		t.Fatalf("the largest: %v", got)
	}
	// Another grouping has no such collection: a harness without a name
	// is the generic ACP agents, ranked as any harness.
	v = view(t, viewtest.Scene("unnamed"), sel(usageview.PeriodToday, service.UsageByHarness))
	for _, g := range v.Groups {
		if g.Unnamed {
			t.Fatalf("by harness: %+v", g)
		}
	}
}

func TestViewHasNoOwnerCount(t *testing.T) {
	for _, s := range []usageview.Selection{sel(usageview.PeriodToday, service.UsageByModel), sel(usageview.Period30, service.UsageByModel)} {
		b, err := json.Marshal(read(t, &viewtest.Reader{Rows: viewtest.Base()}, s).Delegation)
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]json.RawMessage
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "eededOwner") {
			t.Fatalf("%s: %s", s.Period, b)
		}
	}
}
