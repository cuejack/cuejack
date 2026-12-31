package service_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
)

// The two probes of the usage view review, kept as tests: the real merge
// and the real fit of this package, then the view's real shaping. Both failed
// before the fix: a date that a machine hid in its rest, with no group of another
// machine, was drawn as 0 and $0.00 and counted in a 7-day average.

func probeSum(n int64, records int) service.UsageSum {
	return service.UsageSum{Records: records, Input: service.KindSum{Tokens: &n}}
}

func probeMachine(id string, total service.UsageSum, days ...service.UsageGroup) service.UsageAnswer {
	return service.UsageAnswer{By: service.UsageByModel, Zone: "UTC", Total: total, NotCounted: []service.NotCounted{},
		Groups:   []service.UsageGroup{{Key: "model-a", UsageSum: total}},
		Days:     &service.UsageDays{Groups: days},
		Machines: []service.UsageMachine{{ID: id, Name: id, State: service.UsageAnswered, Coverage: service.UsageCoverageComplete}}}
}

func probeDay(key string, n int64) service.UsageGroup {
	return service.UsageGroup{Key: key, UsageSum: probeSum(n, 1)}
}

func dayOf(t *testing.T, v usageview.View, date string) usageview.Day {
	t.Helper()
	for _, d := range v.Days {
		if d.Date == date {
			return d
		}
	}
	t.Fatalf("no day %s in %+v", date, v.Days)
	return usageview.Day{}
}

// The sparse case: A has records on 7 and 13 Nov. B has records on 8, 9, 12
// and 13 Nov and cuts its series to its newest two days. The merge says one
// boundary, 12 Nov, the first day B kept, and B's entry says it. In the view
// of 7 days that ends on 14 Nov, every date before 12 Nov is not known: 8 Nov
// (a group of A only, marked) and 9 to 11 Nov (no group at all) have no bar,
// no amount and no zero. 12 and 13 Nov are known, and 14 Nov, with no group,
// is a known zero. No day has an average, since each window of 7 holds a day
// that is not known. The period's figure is the read's total, which no cut of
// days touches. The control, with B not cut, has every bar and the average.
func TestSparseMachineCutView(t *testing.T) {
	t.Parallel()
	a := probeMachine("mch_a", probeSum(200, 2), probeDay("2026-11-07", 100), probeDay("2026-11-13", 100))
	b := probeMachine("mch_b", probeSum(400, 4), probeDay("2026-11-08", 100), probeDay("2026-11-09", 100), probeDay("2026-11-12", 100), probeDay("2026-11-13", 100))
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	sel := usageview.Selection{Period: usageview.Period7, By: service.UsageByModel}

	control := service.MergeForTest(service.UsageByModel, "UTC", a, b)
	v, err := usageview.Shape(sel, 1, control, now)
	if err != nil {
		t.Fatal(err)
	}
	if d := dayOf(t, v, "2026-11-08"); d.Tokens == nil || *d.Tokens != 100 || v.Days[6].Average == nil || *v.Days[6].Average != 500.0/7 || control.Days.GroupsCut != nil {
		t.Fatalf("the control: 8 Nov %+v, last %+v", d, v.Days[6])
	}

	service.BoundDaysForTest(&b, 2)
	if c := b.Days.GroupsCut; c == nil || c.From != "2026-11-12" || b.Days.Rest.Records != 2 {
		t.Fatalf("B's own cut: %+v", b.Days.GroupsCut)
	}
	m := service.MergeForTest(service.UsageByModel, "UTC", a, b)
	var keys []string
	for _, g := range m.Days.Groups {
		keys = append(keys, fmt.Sprintf("%s=%d lacking=%v", g.Key, *g.Input.Tokens, g.Lacking))
	}
	if c := m.Days.GroupsCut; strings.Join(keys, ", ") != "2026-11-07=100 lacking=true, 2026-11-12=100 lacking=false, 2026-11-13=200 lacking=false" ||
		c == nil || c.From != "2026-11-12" || c.Reason != "machine" || !m.Machines[1].DaysCut || m.Machines[1].DaysFrom != "2026-11-12" || m.Machines[0].DaysFrom != "" || m.Days.Rest.Records != 2 {
		t.Fatalf("the merge: %v, cut %+v, machines %+v", keys, m.Days.GroupsCut, m.Machines)
	}
	if v, err = usageview.Shape(sel, 1, m, now); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2026-11-08", "2026-11-09", "2026-11-10", "2026-11-11"} {
		if d := dayOf(t, v, date); d.Tokens != nil || d.Compact != "—" || d.Amount != "—" || d.Average != nil {
			t.Fatalf("%s is before the boundary and is drawn as known: %+v", date, d)
		}
	}
	if d12, d13, d14 := dayOf(t, v, "2026-11-12"), dayOf(t, v, "2026-11-13"), dayOf(t, v, "2026-11-14"); d12.Tokens == nil || *d12.Tokens != 100 || *d13.Tokens != 200 || d14.Tokens == nil || *d14.Tokens != 0 || d14.Amount != "$0.00" {
		t.Fatalf("the known days: %+v %+v %+v", d12, d13, d14)
	}
	for _, d := range v.Days {
		if d.Average != nil {
			t.Fatalf("%s has an average of a window with a day that is not known: %v", d.Date, *d.Average)
		}
	}
	// The figure of the period is whole: 600 tokens of 6 records, also
	// though four of its seven days are not known in the chart.
	if len(v.Days) != 7 || v.Average != "" || v.Figure.Exact != "600" || v.Today.Exact != "0" {
		t.Fatalf("%d days, average %q, figure %+v, today %+v", len(v.Days), v.Average, v.Figure, v.Today)
	}
	// The card's 7 days are the same series.
	for _, d := range v.Spark {
		if (d.Date < "2026-11-12") != (d.Tokens == nil) || d.Average != nil {
			t.Fatalf("the card's %s: %+v", d.Date, d)
		}
	}
}

// Through the real fit: B's answer has 200 groups and 187 days with every
// member of every sum at its largest. The federation document's own fit, with
// its encoder and the 256 KiB bound, cuts both lists and says the first day it
// kept. A shows 11 May and 13 Nov only. In the view of 17 and 18 May, which
// are before B's first kept day and have no group of any machine, both days
// are not known: no bar, no amount, no average. The figure of that period is
// the read's total. The days after the boundary are known.
func TestActualBoundSparseMachineCutView(t *testing.T) {
	t.Parallel()
	var full service.UsageSum
	service.FillSumForTest(&full)
	b := probeMachine("mch_b", full)
	b.Groups = nil
	for i := range 200 {
		b.Groups = append(b.Groups, service.UsageGroup{Key: fmt.Sprintf("model-%03d", i), UsageSum: full})
	}
	for d := time.Date(2026, 5, 11, 0, 0, 0, 0, time.UTC); len(b.Days.Groups) < 187; d = d.AddDate(0, 0, 1) {
		b.Days.Groups = append(b.Days.Groups, service.UsageGroup{Key: d.Format(time.DateOnly), UsageSum: full})
	}
	if last := b.Days.Groups[186].Key; last != "2026-11-13" {
		t.Fatal(last)
	}
	body, err := service.FitLinkUsageForTest(&b, service.UsageGroupsMax)
	if err != nil || len(body) > federation.MaxUsage {
		t.Fatalf("%d bytes, %v", len(body), err)
	}
	// The document as the asking machine gets it.
	var doc federation.Usage
	var sent service.UsageAnswer
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(doc.Answer, &sent); err != nil {
		t.Fatal(err)
	}
	cut := sent.Days.GroupsCut
	if cut == nil || cut.Reason != "size" || cut.From == "" || cut.From != sent.Days.Groups[0].Key || cut.From <= "2026-05-18" || sent.GroupsCut == nil {
		t.Fatalf("the fit: %d bytes, days %+v, groups %+v", len(body), cut, sent.GroupsCut)
	}
	t.Logf("the federation fit kept %d groups and %d days in %d bytes; first day kept %s", len(sent.Groups), len(sent.Days.Groups), len(body), cut.From)
	a := probeMachine("mch_a", probeSum(200, 2), probeDay("2026-05-11", 100), probeDay("2026-11-13", 100))
	a.Groups = nil
	m := service.MergeForTest(service.UsageByModel, "UTC", a, sent)
	if c := m.Days.GroupsCut; c == nil || c.From != cut.From || m.Machines[1].DaysFrom != cut.From {
		t.Fatalf("the merge: %+v %+v", m.Days.GroupsCut, m.Machines[1])
	}
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	// The period's sums are of the selection and are not cut: here the
	// figure of the two days as that read gives it.
	m.Total = probeSum(7, 3)
	v, err := usageview.Shape(usageview.Selection{Period: usageview.PeriodRange, From: "2026-05-17", To: "2026-05-18", By: service.UsageByModel}, 1, m, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Days) != 2 || v.Figure.Exact != "7" || v.Average != "" {
		t.Fatalf("%d days, figure %+v, average %q", len(v.Days), v.Figure, v.Average)
	}
	for _, d := range v.Days {
		if d.Tokens != nil || d.Compact != "—" || d.Amount != "—" || d.Average != nil {
			t.Fatalf("%s is hidden in B's rest and is drawn as known: %+v", d.Date, d)
		}
	}
	// After the boundary the days are known: each has its number.
	if v, err = usageview.Shape(usageview.Selection{Period: usageview.Period7, By: service.UsageByModel}, 1, m, now); err != nil {
		t.Fatal(err)
	}
	for _, d := range v.Days {
		if d.Tokens == nil || d.Average == nil {
			t.Fatalf("%s is after the boundary and is not known: %+v", d.Date, d)
		}
	}
}
