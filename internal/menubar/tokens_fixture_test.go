package menubar

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/usageview/viewtest"
)

// The Tokens states of the shots and of the page tests come from the
// synthetic record set of the usage canvas (viewtest), through the view's
// real query and shaping. No ledger, transcript or daemon is read.

var synthNow = viewtest.Now

// synthRead is a good read of the reader's view at the set's time.
func synthRead(t *testing.T, r *viewtest.Reader, sel TokenSelection) TokensView {
	t.Helper()
	r.Names = plugins
	v, err := usageview.Read(context.Background(), r, sel, 0, synthNow)
	if err != nil {
		t.Fatal(err)
	}
	out := TokensView{View: v, Read: true}
	out.At = synthNow.UTC().Format(time.RFC3339Nano)
	return out
}

func synthView(t *testing.T, rows []viewtest.Row, sel TokenSelection) TokensView {
	t.Helper()
	return synthRead(t, &viewtest.Reader{Rows: rows}, sel)
}

// polishView is a good read of the polish canvas's record set
// (viewtest.Polish) at its own time: counting began on 12 Nov, and with
// later it has 14 counted days.
func polishView(t *testing.T, later bool, sel TokenSelection) TokensView {
	t.Helper()
	rows, now, counted := viewtest.Polish(later)
	v, err := usageview.Read(context.Background(), &viewtest.Reader{Rows: rows, Counted: counted}, sel, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	out := TokensView{View: v, Read: true}
	out.At = now.UTC().Format(time.RFC3339Nano)
	return out
}

// TestTokensFixture writes the Tokens states for the render script
// (render.cjs) when CUEJACK_TOKENS_FIXTURE names a file. It always checks
// that the canvas's record set shapes into the canvas's figures.
func TestTokensFixture(t *testing.T) {
	sel := func(period, by string) TokenSelection { return TokenSelection{Period: period, By: by} }
	today := synthView(t, viewtest.Base(), sel(PeriodToday, service.UsageByModel))
	if today.Figure.Compact != "18.83M" || today.Figure.Amount != "$18.02" || today.Average != "8.71M" || today.Kinds[3].Exact != "18,205,369" {
		t.Fatalf("the canvas's Today: %+v %s %+v", today.Figure, today.Average, today.Kinds)
	}
	path := testenv.FixtureOption(t, "CUEJACK_TOKENS_FIXTURE")
	if path == "" {
		return
	}
	states := map[string]TokensView{
		"today":   today,
		"7days":   synthView(t, viewtest.Base(), sel(Period7, service.UsageByModel)),
		"30days":  synthView(t, viewtest.Base(), sel(Period30, service.UsageByModel)),
		"range":   synthView(t, viewtest.Base(), TokenSelection{Period: PeriodRange, From: "2026-10-24", To: "2026-11-06", By: service.UsageByModel}),
		"harness": synthView(t, viewtest.Base(), sel(PeriodToday, service.UsageByHarness)),
		"machine": synthView(t, viewtest.Base(), sel(PeriodToday, service.UsageByMachine)),
		"empty":   synthView(t, viewtest.Scene("empty"), sel(PeriodToday, service.UsageByModel)),
		"nodata":  synthView(t, viewtest.Scene("nodata"), sel(PeriodToday, service.UsageByModel)),
		"partial": synthView(t, viewtest.Scene("partial"), sel(PeriodToday, service.UsageByModel)),
	}
	// A machine without an answer, cut groups, and a failed read over the
	// last good figures.
	s := sel(Period30, service.UsageByModel)
	states["away"] = synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, s)
	states["cut"] = synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Limit: 2, DayLimit: 20}, s)
	// The records without a model name; the read ranks them between two
	// models.
	states["unnamed"] = synthRead(t, &viewtest.Reader{Rows: viewtest.Scene("unnamed"), Limit: 3}, sel(PeriodToday, service.UsageByModel))
	// A machine that cut its own days: before the first day it kept, a day
	// with a group (8 Nov, marked) or without one (7 and 9 Nov).
	states["unknown"] = synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Edit: func(a *service.UsageAnswer) {
		var kept []service.UsageGroup
		for _, g := range a.Days.Groups {
			if g.Key == "2026-11-08" {
				g.Lacking = true
			}
			if g.Key >= "2026-11-10" || g.Lacking {
				kept = append(kept, g)
			}
		}
		a.Days.Rest, a.Days.GroupsCut = &service.UsageSum{}, &service.UsageCut{Shown: len(kept), Of: len(a.Days.Groups), Reason: "machine", Kept: "newest", From: "2026-11-10"}
		a.Days.Groups = kept
		a.Machines[1].DaysCut, a.Machines[1].DaysFrom = true, "2026-11-10"
	}}, sel(Period7, service.UsageByModel))
	if u := states["unknown"]; len(u.Days) != 7 || u.Days[0].Tokens != nil || u.Days[1].Tokens != nil || u.Days[2].Tokens != nil || u.Days[3].Tokens == nil || u.Days[6].Average != nil || u.Figure.Compact != "60.97M" {
		t.Fatalf("the unknown days: %+v figure %+v", u.Days, u.Figure)
	}
	// The states of the polish canvas. In the first week 4
	// days are not counted; two weeks later every day of the card has its
	// average.
	states["week"] = polishView(t, false, sel(PeriodToday, service.UsageByModel))
	states["week7"] = polishView(t, false, sel(Period7, service.UsageByModel))
	states["week30"] = polishView(t, false, sel(Period30, service.UsageByModel))
	states["later"] = polishView(t, true, sel(PeriodToday, service.UsageByModel))
	if w := states["week"]; w.Since == nil || w.Since.Label != "12 Nov" || w.Spark[3].Tokens != nil || w.Spark[4].Tokens == nil || w.Average != "" ||
		w.Kinds[3].Percent != "99%" || states["later"].Since != nil || states["later"].Spark[0].Average == nil {
		t.Fatalf("the first week: %+v %+v", w.Since, w.Spark)
	}
	// A ledger that began today, with no record: today is a counted 0 and
	// the days before it are not counted.
	states["fresh"] = synthRead(t, &viewtest.Reader{Counted: "2026-11-13T08:00:00.000000000Z"}, sel(PeriodToday, service.UsageByModel))
	if f := states["fresh"]; !f.Empty || f.Spark[5].Tokens != nil || f.Spark[6].Tokens == nil || f.Today.Compact != "0" {
		t.Fatalf("a fresh ledger: %+v", f.Spark)
	}
	// The delegated work's own states: the first week, no task today, a
	// ledger with no task, and no selected machine that answered.
	work := func(name string, s TokenSelection) TokensView {
		return synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Work: name}, s)
	}
	states["work-week"] = work("week", sel(Period7, service.UsageByModel))
	states["work-week-today"] = work("week", sel(PeriodToday, service.UsageByModel))
	states["work-zero"] = work("zero", sel(PeriodToday, service.UsageByModel))
	states["work-none"] = work("none", sel(Period7, service.UsageByModel))
	states["noanswer"] = synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, TokenSelection{Period: Period7, By: service.UsageByModel, Machine: "m_mbp"})
	if d, w, z, n, na := today.Delegation, states["work-week"].Delegation, states["work-zero"].Delegation, states["work-none"].Delegation, states["noanswer"].Delegation; d.TodayExact != "36" || len(d.Hours.Rows) != 1 || d.Hours.Now == nil ||
		len(d.Hours.Notes) != 1 || w.Since == nil || w.Since.Label != "9 Nov" || *z.Today != 0 || z.Empty || !n.Empty || n.Today != nil || na.Figure.Tasks != nil || na.Today != nil {
		t.Fatalf("the delegated work: %+v", d)
	}
	failed := today
	failed.Failed, failed.AsOf = true, synthNow.Add(-4*time.Minute).Format(time.RFC3339)
	states["failed"] = failed
	unread := unreadTokens(sel(PeriodToday, service.UsageByModel))
	unread.Failed = true
	states["unread"] = unread
	raw, err := json.MarshalIndent(states, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
