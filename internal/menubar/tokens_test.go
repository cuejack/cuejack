package menubar

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/usageview/viewtest"
)

func tokenSel(period, by string) TokenSelection { return TokenSelection{Period: period, By: by} }

// viewDaemon is a synthetic daemon's owner socket that serves the shaped
// usage view from the synthetic record set through usageview.Read, as
// the daemon's route does. It records each request; fail makes the view
// route answer 503.
type viewDaemon struct {
	mu     sync.Mutex
	asked  []string
	fail   bool
	reader *viewtest.Reader
	hold   chan struct{}
}

func (d *viewDaemon) requests() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.asked...)
}

func (d *viewDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !strings.HasPrefix(r.URL.Path, "/v1/usage") {
		w.Write([]byte(`{}`))
		return
	}
	d.mu.Lock()
	d.asked = append(d.asked, r.URL.RequestURI())
	failing := d.fail
	d.mu.Unlock()
	if d.hold != nil {
		select {
		case <-d.hold:
		case <-r.Context().Done():
			return
		}
	}
	if failing || r.URL.Path != "/v1/usage/view" {
		http.Error(w, "fixture failure", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	seq, _ := strconv.ParseInt(q.Get("seq"), 10, 64)
	sel := usageview.Selection{Period: q.Get("period"), From: q.Get("from"), To: q.Get("to"), By: q.Get("by"), Machine: q.Get("machine"), Zone: q.Get("zone")}
	v, err := usageview.Read(r.Context(), d.reader, sel, seq, synthNow)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(err)
		return
	}
	json.NewEncoder(w).Encode(v)
}

func newViewDaemon() *viewDaemon {
	return &viewDaemon{reader: &viewtest.Reader{Rows: viewtest.Base(), Names: plugins}}
}

func TestTokensView(t *testing.T) {
	d := newViewDaemon()
	c := &Controller{clock: func() time.Time { return synthNow }, Client: ownerClient(t, d.ServeHTTP), Plugins: plugins}
	c.Model.Online = true
	ask := func(action string) TokensView {
		t.Helper()
		if err := c.Handle(t.Context(), []byte(action), &fakeUI{}); err != nil {
			t.Fatal(err)
		}
		return *c.readTokens(t.Context()).Tokens
	}
	v := ask(`{"action":"tokens","seq":3,"period":"today","by":"model"}`)
	want, err := usageview.Read(context.Background(), &viewtest.Reader{Rows: viewtest.Base()}, tokenSel(PeriodToday, "model"), 3, synthNow)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(v.View)
	exp, _ := json.Marshal(want)
	if string(got) != string(exp) || !v.Read || v.Failed || v.Seq != 3 || v.Zone != "UTC" || v.At == "" {
		t.Fatalf("the model's view is not the daemon's:\n%s\n%s", got, exp)
	}
	if v.Today.Compact != "18.83M" || v.Today.Amount != "$18.02" || len(v.Spark) != 7 || v.Figure.Exact != "18,826,843" || v.Label != "Today" || v.When != "Fri 13 Nov" ||
		len(v.Days) != 7 || v.Average != "8.71M" || len(v.Kinds) != 4 || len(v.Groups) != 3 || v.Groups[0].Name != "claude-opus-5-5" {
		t.Fatalf("the card and the page: %+v", v)
	}
	// The page reads these members of the model's tokens.
	var page map[string]json.RawMessage
	raw, _ := json.Marshal(v)
	json.Unmarshal(raw, &page)
	for _, member := range []string{"selection", "seq", "asked", "read", "at", "asOf", "today", "spark", "sparkTop", "label", "when", "min", "max", "figure", "days", "average", "top", "ticks", "kinds", "groups", "zone", "machines"} {
		if _, ok := page[member]; !ok {
			t.Fatal("no member", member)
		}
	}
	h := ask(`{"action":"tokens","seq":4,"period":"today","by":"harness"}`)
	m := ask(`{"action":"tokens","seq":5,"period":"today","by":"machine"}`)
	if h.Groups[0].Name != "Claude Code" || h.Groups[0].Key != "claude" || h.Groups[1].Name != "Codex" || m.Groups[0].Name != "Mac mini" || m.Groups[1].Name != "MacBook Pro" {
		t.Fatalf("harness and machine names: %+v %+v", h.Groups, m.Groups)
	}
	asked := d.requests()
	if len(asked) != 3 || d.reader.Asked() != 3 {
		t.Fatalf("%d requests, %d reads: %v", len(asked), d.reader.Asked(), asked)
	}
	for _, uri := range asked {
		if !strings.HasPrefix(uri, "/v1/usage/view?") || strings.Contains(uri, "zone=") || strings.Contains(uri, "since=") {
			t.Fatal("not one view request without a zone:", uri)
		}
	}
	// A machine without an answer: the figure, the
	// bar and the card are one snapshot's, with the line.
	d.reader.Absent = "m_mbp"
	a := ask(`{"action":"tokens","seq":6,"period":"today","by":"model"}`)
	if bar := a.Days[len(a.Days)-1]; a.Figure.Exact != "11,388,189" || a.Today.Exact != a.Figure.Exact || *bar.Tokens != 11388189 || len(a.Away) != 1 || a.Away[0].Line != "MacBook Pro did not answer" {
		t.Fatalf("figure=%s card=%s away=%+v", a.Figure.Exact, a.Today.Exact, a.Away)
	}
}

func TestTokensAction(t *testing.T) {
	for _, ok := range []string{`{"action":"tokens","seq":7,"period":"today","by":"model"}`, `{"action":"tokens","seq":7,"period":"30d","by":"machine","machine":"this"}`,
		`{"action":"tokens","seq":7,"period":"range","from":"2026-10-24","to":"2026-11-06","by":"harness","machine":"m_mbp"}`} {
		if _, err := DecodeAction([]byte(ok)); err != nil {
			t.Fatal(ok, err)
		}
	}
	for _, bad := range []string{`{"action":"tokens","period":"today","by":"model"}`, `{"action":"tokens","seq":-1,"period":"today","by":"model"}`, `{"action":"tokens","seq":7}`, `{"action":"tokens","seq":7,"period":"today"}`, `{"action":"tokens","seq":7,"period":"year","by":"model"}`, `{"action":"tokens","seq":7,"period":"today","by":"task"}`,
		`{"action":"tokens","seq":7,"period":"today","by":"model","from":"2026-10-24","to":"2026-11-06"}`, `{"action":"tokens","seq":7,"period":"range","by":"model","from":"2026-10-24"}`,
		`{"action":"tokens","seq":7,"period":"range","by":"model","from":"24 Oct","to":"2026-11-06"}`, `{"action":"tokens","seq":7,"period":"today","by":"model","machine":"a b"}`,
		`{"action":"tokens","seq":7,"period":"today","by":"model","id":"x"}`} {
		if _, err := DecodeAction([]byte(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestTokensRefresh(t *testing.T) {
	d := newViewDaemon()
	c := &Controller{clock: func() time.Time { return synthNow }, Client: ownerClient(t, d.ServeHTTP), Plugins: plugins}
	ui := &fakeUI{}
	reads := func() int { return len(d.requests()) }
	c.Poll(t.Context(), true)
	if c.tokensDue(true) || reads() != 0 || c.Model.Tokens != nil {
		t.Fatal("a read before the page asked")
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"tokens","seq":7,"period":"7d","by":"harness","machine":"this"}`), ui); err != nil {
		t.Fatal(err)
	}
	if reads() != 0 {
		t.Fatal("the action itself reads")
	}
	if c.tokensDue(false) {
		t.Fatal("a read while the popover is closed")
	}
	if !c.tokensDue(true) {
		t.Fatal("the ask is not due")
	}
	m := c.readTokens(t.Context())
	if reads() != 1 || m.Tokens == nil || !m.Tokens.Read || m.Tokens.Failed || m.Tokens.Figure.Compact != "38.13M" || m.Tokens.Selection.Period != Period7 || m.Tokens.Seq != 7 {
		t.Fatalf("%d reads, %+v", reads(), m.Tokens)
	}
	if q := d.requests()[0]; !strings.Contains(q, "machine=this") || !strings.Contains(q, "period=7d") || !strings.Contains(q, "by=harness") || !strings.Contains(q, "seq=7") {
		t.Fatal("not the asked selection:", q)
	}
	// The poll keeps the view; no second read inside the minute.
	if m, _ := c.Poll(t.Context(), true); m.Tokens == nil || c.tokensDue(true) || reads() != 1 {
		t.Fatal("the view is lost or read again")
	}
	c.tokensAt = time.Now().Add(-tokensEvery)
	if !c.tokensDue(true) || c.tokensDue(false) {
		t.Fatal("the cadence")
	}
	// A failed read: the last good figures, marked.
	d.mu.Lock()
	d.fail = true
	d.mu.Unlock()
	good := *c.Model.Tokens
	m = c.readTokens(t.Context())
	if !m.Tokens.Failed || !m.Tokens.Read || m.Tokens.Figure.Compact != good.Figure.Compact || m.Tokens.AsOf != good.AsOf || m.Tokens.Selection != good.Selection {
		t.Fatalf("a failed read: %+v", m.Tokens)
	}
	// Retry (refresh) and a new ask read at once; a failed first read has no figure.
	if c.tokensDue(true) {
		t.Fatal("due again at once")
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"refresh"}`), ui); err != nil || !c.tokensDue(true) {
		t.Fatal("Retry does not read", err)
	}
	fresh := &Controller{Client: c.Client, clock: c.clock}
	fresh.Model.Online = true
	if err := fresh.Handle(t.Context(), []byte(`{"action":"tokens","seq":7,"period":"today","by":"model"}`), ui); err != nil {
		t.Fatal(err)
	}
	if v := fresh.readTokens(t.Context()).Tokens; v.Read || !v.Failed || v.Figure.Compact != "" || len(v.Days) != 0 || v.Seq != 7 {
		t.Fatalf("a failed first read shows figures: %+v", v)
	}
	// A range that the daemon refuses (it ends after today): a failed
	// view with the ask's number and no figure; it is not asked again.
	d.mu.Lock()
	d.fail = false
	d.mu.Unlock()
	if err := fresh.Handle(t.Context(), []byte(`{"action":"tokens","seq":8,"period":"range","from":"2026-11-10","to":"2026-11-20","by":"model"}`), ui); err != nil {
		t.Fatal(err)
	}
	if v := fresh.readTokens(t.Context()).Tokens; !v.Failed || v.Seq != 8 || v.Read || fresh.tokensDue(true) || fresh.tokensAsked {
		t.Fatalf("a refused ask: %+v", v)
	}
	// With a good view at hand, a refused ask keeps it, carries the
	// refused selection as the asked one, and nothing is read again until
	// the page asks: a read of the old selection would answer a replaced
	// ask, which the page does not publish.
	d.mu.Lock()
	d.fail = false
	d.mu.Unlock()
	c.Handle(t.Context(), []byte(`{"action":"tokens","seq":9,"period":"today","by":"model"}`), ui)
	good = *c.readTokens(t.Context()).Tokens
	c.Handle(t.Context(), []byte(`{"action":"tokens","seq":10,"period":"range","from":"2026-05-01","to":"2026-05-02","by":"model"}`), ui)
	if v := c.readTokens(t.Context()).Tokens; !v.Failed || v.Seq != 10 || !v.Read || v.Figure.Compact != good.Figure.Compact || v.Selection != good.Selection ||
		v.Asked.Period != PeriodRange || v.Asked.From != "2026-05-01" || c.tokensAsked || c.tokensDue(true) {
		t.Fatalf("a refused ask over a good view: %+v, asked %v", v, c.tokensAsked)
	}
}

func TestTokensReadAfterTheList(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := newViewDaemon()
	d.hold = make(chan struct{})
	c := &Controller{clock: func() time.Time { return synthNow }, Client: ownerClient(t, d.ServeHTTP), Plugins: plugins}
	c.Model = Shape(plugins, service.Status{})
	w := StartWorker(ctx, c, &fakeUI{})
	next := func() Update { return <-w.Updates }
	next() // the first poll
	if err := w.Submit([]byte(`{"action":"tokens","seq":7,"period":"today","by":"model"}`)); err != nil {
		t.Fatal(err)
	}
	next() // the action's result
	if u := next(); !u.Model.StatusRead || u.Model.Tokens != nil {
		t.Fatal("the list waits for the tokens", u.Model.Tokens)
	}
	close(d.hold)
	if u := next(); u.Model.Tokens == nil || !u.Model.Tokens.Read || u.Model.Tokens.Today.Compact != "18.83M" {
		t.Fatalf("no tokens after the list: %+v", u.Model.Tokens)
	}
}

// The tokens view in the actual embedded script, in a synthetic DOM
// without WebKit.
func TestWebTokens(t *testing.T) {
	node := webNode(t)
	sel := tokenSel(PeriodToday, service.UsageByModel)
	m := Shape(plugins, service.Status{})
	m.Online = true
	states := map[string]any{"base": m, "today": synthView(t, viewtest.Base(), sel), "partial": synthView(t, viewtest.Scene("partial"), sel),
		"empty": synthView(t, viewtest.Scene("empty"), sel),
		// The records without a model name, with a cut, and
		// as the largest group.
		"unnamed":        synthRead(t, &viewtest.Reader{Rows: viewtest.Scene("unnamed"), Limit: 3}, sel),
		"unnamedLargest": synthView(t, append(viewtest.Scene("unnamed"), viewtest.Row{Day: viewtest.Days - 1, Mach: "m_mbp", CR: 40e6}), sel),
		"week":           polishView(t, false, sel), "week7": polishView(t, false, tokenSel(Period7, service.UsageByModel)), "later": polishView(t, true, sel),
		"7days": synthView(t, viewtest.Base(), tokenSel(Period7, service.UsageByModel)), "30days": synthView(t, viewtest.Base(), tokenSel(Period30, service.UsageByModel)),
		"workWeek": synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Work: "week"}, tokenSel(Period7, service.UsageByModel)),
		"workZero": synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Work: "zero"}, sel),
		"workNone": synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Work: "none"}, sel),
		"noanswer": synthRead(t, &viewtest.Reader{Rows: viewtest.Base(), Absent: "m_mbp"}, TokenSelection{Period: Period7, By: service.UsageByModel, Machine: "m_mbp"})}
	raw, err := json.Marshal(states)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tokens.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/tokens.test.cjs", path).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The controller's half: only the page can know of an ask that is newer
// than a running read; it fences that view (TestWebTokens).
func TestTokensLatestAsk(t *testing.T) {
	d := newViewDaemon()
	c := &Controller{clock: func() time.Time { return synthNow }, Client: ownerClient(t, d.ServeHTTP), Plugins: plugins}
	c.Model.Online = true
	ui := &fakeUI{}
	for _, ask := range []string{`{"action":"tokens","seq":11,"period":"7d","by":"model"}`, `{"action":"tokens","seq":12,"period":"30d","by":"harness","machine":"this"}`} {
		if err := c.Handle(t.Context(), []byte(ask), ui); err != nil {
			t.Fatal(err)
		}
	}
	if c.Model.Tokens != nil {
		t.Fatal("an ask publishes a view")
	}
	v := c.readTokens(t.Context()).Tokens
	if q := d.requests(); len(q) != 1 || !strings.Contains(q[0], "seq=12") || !strings.Contains(q[0], "period=30d") || !strings.Contains(q[0], "by=harness") {
		t.Fatal("not one read of the latest ask:", q)
	}
	if v.Seq != 12 || v.Selection.Period != Period30 || v.Selection.By != service.UsageByHarness || v.Asked != v.Selection || v.Failed {
		t.Fatalf("the published view is not the latest ask's: %+v", v)
	}
}
