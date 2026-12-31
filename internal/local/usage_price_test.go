package local

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestPriceLoopLifecycle(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	freshLedger(t, dir)
	entered, exited := make(chan struct{}), make(chan struct{})
	opt := price.Options{Fetch: func(ctx context.Context) (safehttp.Response, error) {
		close(entered)
		<-ctx.Done()
		close(exited)
		return safehttp.Response{}, ctx.Err()
	}}
	var svc *service.Service
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := testenv.NewReady()
	go func() {
		done <- ServeWithOptions(ctx, dir, ready, Options{Price: &opt, MCP: func(s *service.Service) MCPRelay { svc = s; return nil }})
	}()
	defer cancel()
	ready.Wait(t, done)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no asynchronous fetch")
	}
	c := NewClient(dir, service.Owner)
	defer c.Close()
	a, err := c.Usage(context.Background(), service.UsageQuery{Prices: true})
	if err != nil || a.Total.Amount == nil || a.Machines[0].Prices.State != "embedded" {
		t.Fatal(a, err)
	}
	s, err := c.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	no := false
	if _, err = c.UpdateSettings(ctx, service.SettingsPatch{Revision: &s.Revision, PriceRefresh: &no}); err != nil {
		t.Fatal(err)
	}
	view, err := svc.OwnerSettings(ctx, service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	f := view.Fields["priceRefresh"]
	if string(f.Stored) != "false" || string(f.Running) != "true" || !f.AppliesAfterRestart || f.Class != "This Mac" {
		t.Fatal(f)
	}
	select {
	case <-exited:
		t.Fatal("start setting applied live")
	default:
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("daemon did not join fetch")
	}
	select {
	case <-exited:
	default:
		t.Fatal("returned before joining fetch")
	}
	if _, err := os.Stat(filepath.Join(dir, "prices-fetched.json")); !os.IsNotExist(err) {
		t.Fatal("cancelled request wrote cache", err)
	}
	// The next start reads the stored false. No fetch runs, saved data still work.
	calls := atomic.Int32{}
	opt.Fetch = func(context.Context) (safehttp.Response, error) { calls.Add(1); return safehttp.Response{}, nil }
	ctx, cancel = context.WithCancel(context.Background())
	ready = testenv.NewReady()
	go func() { done <- ServeWithOptions(ctx, dir, ready, Options{Price: &opt}) }()
	ready.Wait(t, done)
	a, err = c.Usage(ctx, service.UsageQuery{Prices: true})
	if err != nil || a.Machines[0].Prices.State != "disabled" {
		t.Fatal(a, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("disabled startup fetched")
	}
}

func addPriceTurn(t *testing.T, d *fedDaemon) { t.Helper(); addTurnOf(t, d, "gpt-6.1-sol") }

// addTurnOf records one ended turn of 1250 input tokens of model.
func addTurnOf(t *testing.T, d *fedDaemon, model string) {
	t.Helper()
	ctx := context.Background()
	st, err := task.Open(filepath.Join(d.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tk, err := d.agent().Delegate(ctx, service.DelegateRequest{Originator: "price-fixture", Key: "price", Profile: "fake", Cwd: d.dir, Brief: "synthetic only", Worktree: &off})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	st.SetIncarnation(ctx, c.SessionID, "inc_price")
	a, err := st.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	count := func(n int64) harness.TokenCount { return harness.TokenCount{State: harness.TokensReported, Value: n} }
	u := &task.ObservedUsage{State: task.UsageReported, Provider: "fake", TurnUsage: harness.TurnUsage{Decoder: "fake.1", Source: harness.SourceModelUsage, Models: []harness.ModelUsage{{Model: model, ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn, Input: count(1250), Output: count(0), CacheRead: count(0), CacheWrite: count(0), Reasoning: count(0)}}}}
	if err := st.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Seq: 1, Turn: 1}, {Kind: task.ObsTurnEnd, Seq: 2, Turn: 1, At: "2026-11-14T00:00:00Z", StopReason: "end_turn", Usage: u}}); err != nil {
		t.Fatal(err)
	}
}

// Real paired runtimes, one priced call.
// Serial: it asserts an upper elapsed-time bound.
func TestPriceMixedRuntimes(t *testing.T) {
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	b.opts.Config = a.opts.Config
	var mode, priceCalls, tokenCalls atomic.Int32
	base := a.opts.FederationTransport
	a.opts.FederationTransport = func(rt http.RoundTripper) http.RoundTripper {
		wrapped := base(rt)
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != federation.UsagePath {
				return wrapped.RoundTrip(r)
			}
			priced := r.URL.Query().Get("shape") == "2"
			if priced {
				priceCalls.Add(1)
			} else {
				tokenCalls.Add(1)
			}
			reply := func(status int, body string) (*http.Response, error) {
				return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			// A machine of an older build: a token-only one, or one before
			// the route.
			older := func(status int, body string) (*http.Response, error) {
				return &http.Response{StatusCode: status, Header: http.Header{federation.HeaderAPI: {"1"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			switch mode.Load() {
			case 1:
				if priced {
					return older(400, `{"error":{"code":"invalid_argument","message":"token-only fixture"},"reason":"shape"}`)
				}
			case 2:
				if priced {
					return reply(200, `{"shape":2,"answer":{}}`)
				}
			case 3:
				if priced {
					return reply(200, strings.Repeat("x", federation.MaxUsage+1))
				}
			case 4:
				if priced {
					return older(404, `{}`)
				}
			case 5:
				if priced {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
			}
			return wrapped.RoundTrip(r)
		})
	}
	a.start()
	b.start()
	pairNamed(t, a, b, "b")
	addPriceTurn(t, a)
	addPriceTurn(t, b)
	full := a.usage(service.UsageQuery{Prices: true})
	if full.Total.Amount == nil || full.Total.Amount.PicoUSD == nil || int64(*full.Total.Amount.PicoUSD) != 5000000000 || *full.Total.Amount.USD != "0.01" || full.Total.Records != 2 {
		t.Fatal(full)
	}
	if priceCalls.Load() != 1 || tokenCalls.Load() != 0 {
		t.Fatal(priceCalls.Load(), tokenCalls.Load())
	}
	// Earlier callers read the old shape on both local and federation routes.
	old := a.usage(service.UsageQuery{})
	raw, _ := json.Marshal(old)
	if strings.Contains(string(raw), `"amount"`) || strings.Contains(string(raw), `"prices"`) {
		t.Fatal(string(raw))
	}
	if tokenCalls.Load() != 1 {
		t.Fatal("old caller did not ask token shape")
	}
	for _, tc := range []struct {
		mode  int32
		state string
	}{{1, service.UsageNotSupported}, {2, service.UsageUnreadable}, {3, service.UsageTooLarge}, {4, service.UsageNotSupported}, {5, service.UsageSlow}} {
		mode.Store(tc.mode)
		priceCalls.Store(0)
		tokenCalls.Store(0)
		// Only the slow peer (mode 5) is cut by the 250 ms budget; the
		// others answer, so their bound is only a failure stop.
		budget := 30 * time.Second
		if tc.mode >= 5 {
			budget = 250 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		// Only the peer keeps the deadline assertion independent of local work.
		start := time.Now()
		got, err := a.owner().Usage(ctx, service.UsageQuery{Prices: true, Machines: true, Machine: "b"})
		cancel()
		if tc.mode >= 5 {
			// A socket can end with its caller before the daemon writes its bounded
			// result. The transport counters still prove no second budget or downgrade.
			if err == nil && got.Machines[0].State != tc.state {
				t.Fatal(tc.mode, got)
			}
			if time.Since(start) > 5*time.Second {
				t.Fatal("the call outlived its budget")
			}
		} else if err != nil || len(got.Machines) != 1 || got.Machines[0].State != tc.state {
			t.Fatal(tc.mode, got, err)
		}
		if priceCalls.Load() != 1 || tokenCalls.Load() != 0 {
			t.Fatalf("mode %d: price %d token %d", tc.mode, priceCalls.Load(), tokenCalls.Load())
		}
	}
	// A price body with wrong required members was refused whole above; it never
	// made a successful token retry merely because prices were malformed.
}

// A model that models.dev quotes since the last daily check: one owner read
// on a makes each machine's own loop check once, so both records get their
// price without `price refresh`.
func TestNewModelIsPricedOnBothMachines(t *testing.T) {
	a, b := newFedDaemon(t), newFedDaemon(t)
	rates := `"cost":{"input":2,"output":10,"cache_read":0.1,"cache_write":2.5}`
	quotes := func(ids ...string) []byte {
		var rows []string
		for _, id := range ids {
			rows = append(rows, `"`+id+`":{"id":"`+id+`","release_date":"2026-11-13",`+rates+`}`)
		}
		return []byte(`{"openai":{"models":{` + strings.Join(rows, ",") + `}}}`)
	}
	var calls [2]atomic.Int32
	for i, d := range []*fedDaemon{a, b} {
		d.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
		// The last daily check, a minute before the start, had no such model.
		saved := price.New(d.dir, true, price.Options{Now: func() time.Time { return time.Now().Add(-time.Minute) },
			Fetch: func(context.Context) (safehttp.Response, error) {
				return safehttp.Response{Status: 200, Body: quotes("gpt-6.1-sol")}, nil
			}})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { saved.Run(ctx); close(done) }()
		_, err := saved.Refresh(ctx)
		cancel()
		<-done
		if err != nil {
			t.Fatal(err)
		}
		// Anthropic is missing in the synthetic answers, so the saved check is
		// partial and has no full time: write one, as a full check has.
		path := filepath.Join(d.dir, "prices-fetched.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var file map[string]any
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatal(err)
		}
		file["state"], file["checkedAt"] = "checked", time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
		raw, _ = json.Marshal(file)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		d.opts.Price = &price.Options{Fetch: func(context.Context) (safehttp.Response, error) {
			calls[i].Add(1)
			return safehttp.Response{Status: 200, Body: quotes("gpt-6.1-sol", "gpt-6.2-sol")}, nil
		}}
	}
	a.start()
	b.start()
	pairNamed(t, a, b, "b")
	addTurnOf(t, a, "gpt-6.2-sol")
	addTurnOf(t, b, "gpt-6.2-sol")
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got := a.usage(service.UsageQuery{Prices: true, By: service.UsageByModel})
		if got.Total.Records == 2 && got.Total.Amount.UnpricedRecords == 0 {
			if int64(*got.Total.Amount.PicoUSD) != 5000000000 {
				t.Fatal(got.Total.Amount)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no price after the reads: %+v, fetches %d and %d", got.Total.Amount, calls[0].Load(), calls[1].Load())
		}
	}
	if calls[0].Load() != 1 || calls[1].Load() != 1 {
		t.Fatal("each machine must fetch once", calls[0].Load(), calls[1].Load())
	}
}
