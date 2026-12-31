package local

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
)

// The shaped usage view of two real paired daemons, from the owner socket.
func TestUsageViewRoute(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	b.opts.Config = a.opts.Config
	var old atomic.Bool
	var mu sync.Mutex
	var asked []string
	base := a.opts.FederationTransport
	a.opts.FederationTransport = func(rt http.RoundTripper) http.RoundTripper {
		wrapped := base(rt)
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != federation.UsagePath {
				return wrapped.RoundTrip(r)
			}
			mu.Lock()
			asked = append(asked, r.URL.RawQuery)
			mu.Unlock()
			if old.Load() && r.URL.Query().Has("delegation") {
				body := `{"error":{"code":"invalid_argument","message":"This machine answers usage in token shape 1 or price shape 2."},"reason":"shape"}`
				return &http.Response{StatusCode: 400, Header: http.Header{"Content-Type": {"application/json"}, federation.HeaderAPI: {"1"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			return wrapped.RoundTrip(r)
		})
	}
	a.start()
	b.start()
	if err := errors.Join(a.svc.Load().SetLocalZone("UTC"), b.svc.Load().SetLocalZone("Etc/GMT+12")); err != nil {
		t.Fatal(err)
	}
	paired := pairNamed(t, a, b, "b")
	idb := b.machineID()
	now := time.Now().UTC()
	at := now.Format(time.RFC3339)
	addTurnAt(t, a, "a0", at)
	addTurnAt(t, b, "b0", at)
	addTurnAt(t, b, "b1", now.AddDate(0, 0, -2).Format(time.RFC3339))
	queries := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := asked
		asked = nil
		return out
	}
	// The sum of the bars from a day on. A day before the first counted
	// day has no number; every other day has one.
	tokens := func(v usageview.View, first int) int64 {
		var n int64
		for _, d := range v.Days[first:] {
			switch {
			case d.Tokens != nil:
				n += *d.Tokens
			case v.Since == nil || d.Date >= v.Since.Date:
				t.Fatalf("day %s has no number", d.Date)
			}
		}
		return n
	}
	sel := usageview.Selection{Period: usageview.Period7, By: service.UsageByMachine}
	v, err := a.owner().UsageView(ctx, sel, 12)
	if err != nil {
		t.Fatal(err)
	}
	q := queries()
	if len(q) != 1 || !strings.Contains(q[0], "days=true") || !strings.Contains(q[0], "zone=UTC") || !strings.Contains(q[0], "daysSince=") || !strings.Contains(q[0], "by=machine") || !strings.Contains(q[0], "shape=2") ||
		!strings.Contains(q[0], "delegation=true") || strings.Contains(q[0], "dayOwners") {
		t.Fatalf("the calls to b: %v", q)
	}
	if v.Seq != 12 || v.Selection != sel || v.Zone != "UTC" || v.Max != now.Format(time.DateOnly) || len(v.Machines) != 2 || v.Machines[1].ID != idb || v.Machines[1].State != service.UsageAnswered || len(v.Away) != 0 {
		t.Fatalf("the view: seq %d sel %+v zone %q max %s machines %+v", v.Seq, v.Selection, v.Zone, v.Max, v.Machines)
	}
	// The figure of 7 days is the sum of its bars: both are one read's.
	if v.Figure.Exact != "3,000" || len(v.Days) != 7 || tokens(v, 0) != 3000 || len(v.Groups) != 2 || v.Groups[0].Name != "b" || v.Groups[0].Compact != "2.0K" {
		t.Fatalf("7 days: figure %s, bars %d, groups %+v", v.Figure.Exact, tokens(v, 0), v.Groups)
	}
	// The delegated work of the same read. Each machine counts the tasks of
	// its own ledger: a has one, b two, all created today.
	if d := v.Delegation; d == nil || d.Figure.Tasks == nil || *d.Figure.Tasks != 3 || len(d.Machines) != 2 || d.Machines[0].Tasks+d.Machines[1].Tasks != 3 ||
		len(d.Profiles) != 1 || d.Profiles[0].Key != "fake" || d.Profiles[0].Tasks != 3 || d.Outcomes[3].Tasks != 3 || len(d.Hours.Rows) != 7 ||
		v.Max == now.Format(time.DateOnly) && (d.Today == nil || *d.Today != 3) {
		t.Fatalf("the delegated work: %+v", v.Delegation)
	}
	// Both ledgers began today, and b has a turn with a row from 2 days ago.
	// That day is the first counted day; the 4 days before it are not counted
	// and have no number.
	if first := now.AddDate(0, 0, -2).Format(time.DateOnly); v.Max == now.Format(time.DateOnly) &&
		(v.Since == nil || v.Since.Date != first || v.Days[3].Tokens != nil || v.Days[4].Tokens == nil || *v.Days[4].Tokens != 1000 || *v.Days[5].Tokens != 0) {
		t.Fatalf("the first counted day: %+v %+v", v.Since, v.Days)
	}
	// Today: the figure, today's bar and the card agree (unless the day
	// changed while the test ran).
	if v, err = a.owner().UsageView(ctx, usageview.Selection{Period: usageview.PeriodToday, By: service.UsageByModel}, 13); err != nil {
		t.Fatal(err)
	}
	if queries(); v.Max == now.Format(time.DateOnly) && (v.Figure.Exact != "2,000" || v.Today.Exact != "2,000" || tokens(v, 6) != 2000 || tokens(v, 0) != 3000 || v.Groups[0].Name != "model-a") {
		t.Fatalf("today: figure %s card %s bar %d", v.Figure.Exact, v.Today.Exact, tokens(v, 6))
	}
	// The asker's zone: it is the view's, and goes to the paired machine.
	named := sel
	named.Zone = "+14:00"
	if v, err = a.owner().UsageView(ctx, named, 14); err != nil || v.Zone != "+14:00" || v.Selection.Zone != "+14:00" || v.Max != now.Add(14*time.Hour).Format(time.DateOnly) || v.Figure.Exact != "3,000" {
		t.Fatalf("a named zone: %+v %v", v, err)
	}
	if q := queries(); len(q) != 1 || !strings.Contains(q[0], "zone=%2B14%3A00") {
		t.Fatalf("the calls to b: %v", q)
	}
	isCode := func(err error, code service.Code) bool {
		var e *service.Error
		return errors.As(err, &e) && e.Code == code
	}
	for _, bad := range []usageview.Selection{{Period: usageview.Period7, By: service.UsageByModel, Zone: "Mars/Olympus"}, {Period: usageview.Period7, By: service.UsageByModel, Zone: "Local"},
		{Period: "week", By: service.UsageByModel}, {Period: usageview.Period7, By: service.UsageByTask}, {Period: usageview.PeriodRange, From: "2020-01-01", To: "2020-01-02", By: service.UsageByModel}} {
		if _, err := a.owner().UsageView(ctx, bad, 1); !isCode(err, service.InvalidArgument) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	if q := queries(); len(q) != 0 {
		t.Fatalf("a refused selection asked b: %v", q)
	}
	// The agent socket has no view.
	if _, err := a.agent().UsageView(ctx, sel, 1); !isCode(err, service.PermissionDenied) {
		t.Fatalf("the agent socket: %v", err)
	}
	// B on a build before the delegated work (it knows zones and refuses
	// the parameter by its rule for an unknown one, as the deployed build
	// does): its state is in the view, its numbers are not.
	old.Store(true)
	if v, err = a.owner().UsageView(ctx, sel, 15); err != nil || v.Figure.Exact != "1,000" || tokens(v, 0) != 1000 || v.Machines[1].State != service.UsageNotSupported || len(v.Away) != 1 || v.Away[0].Line != "b needs a newer Cuejack" || len(v.Groups) != 1 {
		t.Fatalf("an older paired machine: %+v %v", v, err)
	}
	// Its tasks are not counted, and a note says so: low, never high.
	if d := v.Delegation; d == nil || d.Figure.Tasks == nil || *d.Figure.Tasks != 1 || len(d.Machines) != 1 || !slices.Contains(d.Notes, "The tasks of a machine that did not answer are not counted.") {
		t.Fatalf("the delegated work without b: %+v", v.Delegation)
	}
	if q := queries(); len(q) != 1 {
		t.Fatalf("the calls to an older machine: %v", q)
	}
	// Only that machine: no number at all, and still a view, which says
	// so.
	only := sel
	only.Machine = "b"
	// No selected machine answered, so no figure is known: no zero tokens,
	// no $0.00, no zero tasks, and not the empty ledger.
	if v, err = a.owner().UsageView(ctx, only, 16); err != nil || v.Empty || len(v.Machines) != 1 || v.Machines[0].State != service.UsageNotSupported || len(v.Away) != 1 || len(v.Days) != 7 ||
		v.Figure.Exact != "—" || v.Figure.Amount != "—" || v.Today.Exact != "—" || v.Delegation.Figure.Tasks != nil || v.Delegation.Figure.Exact != "—" || v.Delegation.Today != nil || v.Delegation.Empty ||
		len(v.Delegation.Outcomes) != 0 || v.Days[6].Tokens != nil {
		t.Fatalf("only a machine without an answer: token=%q amount=%q delegated=%+v empty=%v away=%+v %v", v.Figure.Exact, v.Figure.Amount, v.Delegation.Figure, v.Empty, v.Away, err)
	}
	queries()
	old.Store(false)
	// The federation route's day series parameters.
	client := linkClient(t, a, b, paired)
	h, err := client.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"?shape=1&days=yes&zone=UTC", "?shape=1&daysSince=2026-11-01T00:00:00Z&zone=UTC", "?shape=1&days=true", "?shape=1&days=true&zone=UTC&by=day"} {
		var out json.RawMessage
		err := client.Call(ctx, http.MethodGet, federation.UsagePath+query, h.RuntimeID, "", nil, &out)
		var se *federation.StatusError
		if !errors.As(err, &se) || se.Status != http.StatusBadRequest || se.Reason != "" {
			t.Fatalf("usage%s = %s %v", query, out, err)
		}
	}
	var doc federation.Usage
	if err := client.Call(ctx, http.MethodGet, federation.UsagePath+"?shape=1&days=true&zone=UTC", h.RuntimeID, "", nil, &doc); err != nil || !strings.Contains(string(doc.Answer), `"days":{`) || !strings.Contains(string(doc.Answer), `"zone":"UTC"`) {
		t.Fatalf("a day series: %s %v", doc.Answer, err)
	}
	// The delegated work's parameter: true only, with the day series and a
	// closed range.
	since, until := url.QueryEscape(now.Add(-time.Hour).Format(time.RFC3339)), url.QueryEscape(now.Add(time.Hour).Format(time.RFC3339))
	for _, query := range []string{"?shape=1&days=true&zone=UTC&delegation=yes", "?shape=1&delegation=true&since=" + since + "&until=" + until,
		"?shape=1&days=true&zone=UTC&delegation=true"} {
		var out json.RawMessage
		err := client.Call(ctx, http.MethodGet, federation.UsagePath+query, h.RuntimeID, "", nil, &out)
		var se *federation.StatusError
		if !errors.As(err, &se) || se.Status != http.StatusBadRequest || se.Reason != "" {
			t.Fatalf("usage%s = %s %v", query, out, err)
		}
	}
	doc = federation.Usage{}
	if err := client.Call(ctx, http.MethodGet, federation.UsagePath+"?shape=1&days=true&zone=UTC&delegation=true&since="+since+"&until="+until+"&daysSince="+since+"&daysUntil="+until, h.RuntimeID, "", nil, &doc); err != nil ||
		!strings.Contains(string(doc.Answer), `"delegation":{`) || !strings.Contains(string(doc.Answer), `"tasksSince":`) {
		t.Fatalf("the delegated work: %s %v", doc.Answer, err)
	}
	// The answer has no owner count. A parameter that this build does not
	// know (dayOwners too) is the typed refusal, which an asker shows as
	// "needs a newer Cuejack".
	if strings.Contains(string(doc.Answer), "neededOwner") {
		t.Fatalf("an owner count: %s", doc.Answer)
	}
	for _, name := range []string{"laterMember", "dayOwners"} {
		var se *federation.StatusError
		if err := client.Call(ctx, http.MethodGet, federation.UsagePath+"?shape=1&"+name+"=true", h.RuntimeID, "", nil, &doc); !errors.As(err, &se) || se.Reason != federation.UsageReasonShape {
			t.Fatalf("parameter %s: %v", name, err)
		}
	}
}
