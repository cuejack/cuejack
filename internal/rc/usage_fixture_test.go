package rc_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/usageview/viewtest"
)

// usageFixture is the file of usage view documents that the iOS app's
// tests and shots read.
const usageFixture = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/usage-views.json"

// The committed file must be what the route answers now: a change of the
// view fails here until the file is written again
// (CUEJACK_USAGE_FIXTURE=write), and then the Swift tests read the new
// shape.
func TestUsageViewFixture(t *testing.T) {
	now := viewtest.Now
	u := &usageOwner{}
	r := newRigWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { u.Owner = o; return u }})
	rc.SetClock(r.server, func() time.Time { return now })
	p, _ := r.device("phone")
	sel := func(period, by string) usageview.Selection { return usageview.Selection{Period: period, By: by} }
	type state struct {
		name   string
		reader *viewtest.Reader
		at     time.Time
		sel    usageview.Selection
	}
	base := func(name string, rows []viewtest.Row, s usageview.Selection) state {
		return state{name, &viewtest.Reader{Rows: rows}, viewtest.Now, s}
	}
	polish := func(name string, later bool, s usageview.Selection) state {
		rows, at, counted := viewtest.Polish(later)
		return state{name, &viewtest.Reader{Rows: rows, Counted: counted}, at, s}
	}
	month := sel(usageview.Period30, service.UsageByModel)
	states := []state{
		base("today", viewtest.Base(), sel(usageview.PeriodToday, service.UsageByModel)),
		base("7days", viewtest.Base(), sel(usageview.Period7, service.UsageByModel)),
		base("30days", viewtest.Base(), month),
		base("range", viewtest.Base(), usageview.Selection{Period: usageview.PeriodRange, From: "2026-10-24", To: "2026-11-06", By: service.UsageByModel}),
		base("harness", viewtest.Base(), sel(usageview.PeriodToday, service.UsageByHarness)),
		base("machine", viewtest.Base(), usageview.Selection{Period: usageview.PeriodToday, By: service.UsageByMachine, Machine: "m_mini"}),
		base("empty", viewtest.Scene("empty"), sel(usageview.PeriodToday, service.UsageByModel)),
		base("nodata", viewtest.Scene("nodata"), sel(usageview.PeriodToday, service.UsageByModel)),
		base("partial", viewtest.Scene("partial"), sel(usageview.PeriodToday, service.UsageByModel)),
		{"away", &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, viewtest.Now, month},
		{"cut", &viewtest.Reader{Rows: viewtest.Base(), Limit: 2, DayLimit: 20}, viewtest.Now, month},
		// The records without a model name, last of the groups
		// and before "N more".
		{"unnamed", &viewtest.Reader{Rows: viewtest.Scene("unnamed"), Limit: 3}, viewtest.Now, sel(usageview.PeriodToday, service.UsageByModel)},
		polish("week", false, sel(usageview.PeriodToday, service.UsageByModel)),
		polish("week7", false, sel(usageview.Period7, service.UsageByModel)),
		polish("week30", false, month),
		polish("later", true, sel(usageview.PeriodToday, service.UsageByModel)),
		{"fresh", &viewtest.Reader{Counted: "2026-11-13T08:00:00.000000000Z"}, viewtest.Now, sel(usageview.PeriodToday, service.UsageByModel)},
		// The one selected machine did not answer.
		{"noanswer", &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, viewtest.Now, usageview.Selection{Period: usageview.Period30, By: service.UsageByModel, Machine: "m_mbp"}},
		// The delegated work's own states: the first week, no task today, a ledger with no task.
		{"work-week", &viewtest.Reader{Rows: viewtest.Base(), Work: "week"}, viewtest.Now, sel(usageview.Period7, service.UsageByModel)},
		{"work-zero", &viewtest.Reader{Rows: viewtest.Base(), Work: "zero"}, viewtest.Now, sel(usageview.PeriodToday, service.UsageByModel)},
		{"work-none", &viewtest.Reader{Rows: viewtest.Base(), Work: "none"}, viewtest.Now, sel(usageview.Period7, service.UsageByModel)},
	}
	var doc bytes.Buffer
	doc.WriteString("{\n")
	views := map[string]usageview.View{}
	for i, s := range states {
		u.reader, now = s.reader, s.at
		args, _ := json.Marshal(map[string]any{"period": s.sel.Period, "from": s.sel.From, "to": s.sel.To, "by": s.sel.By, "machine": s.sel.Machine, "zone": "UTC", "seq": i + 1})
		body := p.expect(s.name, "usage.view", string(args), 200)
		var v usageview.View
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(s.name, err)
		}
		views[s.name] = v
		name, _ := json.Marshal(s.name)
		doc.Write(name)
		doc.WriteString(": ")
		doc.WriteString(body[:len(body)-1]) // the encoder ends a document with a line end
		if i < len(states)-1 {
			doc.WriteString(",")
		}
		doc.WriteString("\n")
	}
	doc.WriteString("}\n")
	if !json.Valid(doc.Bytes()) {
		t.Fatal("the fixture is not one JSON document")
	}
	// The states are the canvases'.
	if v := views["today"]; v.Figure.Compact != "18.83M" || v.Figure.Amount != "$18.02" || v.Average != "8.71M" || len(v.Days) != 7 || len(v.Machines) != 2 {
		t.Fatalf("today: %+v %q", v.Figure, v.Average)
	}
	if w := views["week"]; w.Since == nil || w.Since.Label != "12 Nov" || w.Days[3].Tokens != nil || w.Average != "" || w.Kinds[3].Percent != "99%" {
		t.Fatalf("the first week: %+v", w.Since)
	}
	if v := views["partial"]; !v.Figure.Partial || v.Figure.NoteModels == "" || !views["empty"].Empty || len(views["away"].Away) != 1 || views["cut"].Rest == nil ||
		views["later"].Since != nil || !views["fresh"].Empty || views["machine"].Selection.Machine != "m_mini" {
		t.Fatalf("partial %+v, away %+v, rest %+v", v.Figure, views["away"].Away, views["cut"].Rest)
	}
	if g := views["unnamed"].Groups; len(g) != 3 || !g[2].Unnamed || g[2].Name != "Unknown" || views["unnamed"].Rest == nil {
		t.Fatalf("unnamed: %+v", g)
	}
	if v := views["noanswer"]; v.Empty || v.Figure.Exact != "—" || v.Delegation.Figure.Tasks != nil || v.Delegation.Empty || len(v.Away) != 1 {
		t.Fatalf("no answer: %+v %+v", v.Figure, v.Delegation.Figure)
	}
	if w, z, n := views["work-week"].Delegation, views["work-zero"].Delegation, views["work-none"].Delegation; w.Since == nil || *z.Today != 0 || !n.Empty || n.Today != nil ||
		*views["7days"].Delegation.Today != 36 || views["noanswer"].Delegation.Today != nil {
		t.Fatalf("the delegated work's states: %+v %v %v", w.Since, z.Today, n.Empty)
	}
	testenv.PhoneApp(t, usageFixture)
	if testenv.FixtureOption(t, "CUEJACK_USAGE_FIXTURE") == "write" {
		if err := os.MkdirAll(filepath.Dir(usageFixture), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(usageFixture, doc.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	committed, err := os.ReadFile(usageFixture)
	if err != nil || !bytes.Equal(committed, doc.Bytes()) {
		t.Fatalf("%s is not what the route answers now (%v). Write it again: CUEJACK_USAGE_FIXTURE=write make test PKGS=./internal/rc RUN=TestUsageViewFixture GATE_FRESH=1; then run the checks of the phone app.", usageFixture, err)
	}
}
