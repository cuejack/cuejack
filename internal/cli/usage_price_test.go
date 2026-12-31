package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

type priceProbeKey struct{}
type priceLoopProbe struct {
	calls           atomic.Int32
	entered, exited chan struct{}
}

// Exercise the real Run -> daemonServe composition root, with only fetch I/O
// replaced by TestMain. Removing Options.Price at that root makes this fail: a
// local.Options injection test alone would not catch it.
func TestPriceCompositionRoot(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-price-root-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	probe := &priceLoopProbe{entered: make(chan struct{}), exited: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), priceProbeKey{}, probe))
	defer cancel()
	ready := testenv.NewReady()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, []string{"--state-dir", dir, "daemon", "serve"}, ready, io.Discard, "test-version")
	}()
	ready.Wait(t, done)
	select {
	case <-probe.entered:
	case <-time.After(20 * time.Second):
		cancel()
		<-done
		t.Fatal("normal CLI did not start the reference-price loop")
	}
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	a, err := c.Usage(ctx, service.UsageQuery{Prices: true})
	if err != nil || a.Total.Amount == nil {
		t.Fatal(a, err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("normal CLI did not join the reference-price loop")
	}
	select {
	case <-probe.exited:
	default:
		t.Fatal("CLI returned before its fetch stopped")
	}
	if probe.calls.Load() != 1 {
		t.Fatal("CLI owned more than one price loop", probe.calls.Load())
	}
}

// gpt-6.2-sol has no reviewed entry; at the base band 10000 input at 2 and
// 1000 output at 10 USD/MTok is 0.03 USD.
func TestUsageByModelPricesAdmittedQuote(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-price-model-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	db := freshPath(t, filepath.Join(dir, "tasks.db"))
	body := `{"openai":{"models":{"gpt-6.2-sol":{"id":"gpt-6.2-sol","release_date":"2026-11-17","cost":{"input":2,"output":10,"cache_read":0.1,"cache_write":2.5,` +
		`"tiers":[{"input":4,"output":15,"tier":{"type":"context","size":272000}}],"context_over_200k":{"input":4,"output":15}}}}}}`
	observed := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	opt := price.Options{Now: func() time.Time { return observed },
		Fetch: func(context.Context) (safehttp.Response, error) {
			return safehttp.Response{Status: 200, Body: []byte(body)}, nil
		}}
	profile := host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
		Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Adjust: host.Adjustments{Models: []string{"small"}}}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := testenv.NewReady()
	go func() {
		done <- local.ServeWithOptions(ctx, dir, ready, local.Options{Config: host.ProfilesConfig(harnesses, []host.Profile{profile}), Price: &opt})
	}()
	defer func() { stop(); <-done }()
	ready.Wait(t, done)
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		a, err := owner.Usage(ctx, service.UsageQuery{Prices: true, Machines: true})
		if err == nil && a.Machines[0].Prices != nil && a.Machines[0].Prices.State != "embedded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the refresh did not publish", a, err)
		}
	}
	agent := local.NewClient(dir, service.Agent)
	defer agent.Close()
	off := false
	tk, err := agent.Delegate(ctx, service.DelegateRequest{Originator: "price-fixture", Key: "price", Profile: "fake", Cwd: dir, Brief: "synthetic only", Worktree: &off})
	if err != nil {
		t.Fatal(err)
	}
	st, err := task.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c, err := st.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	st.SetIncarnation(ctx, c.SessionID, "inc_price")
	att, err := st.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || att == nil {
		t.Fatal(att, err)
	}
	count := func(n int64) harness.TokenCount { return harness.TokenCount{State: harness.TokensReported, Value: n} }
	turn := func(seq int64, at string) []task.Observation {
		u := &task.ObservedUsage{State: task.UsageReported, Provider: "fake", TurnUsage: harness.TurnUsage{Decoder: "fake.1", Source: harness.SourceModelUsage,
			Models: []harness.ModelUsage{{Model: "gpt-6.2-sol", ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn,
				Input: count(10000), Output: count(1000), CacheRead: count(0), CacheWrite: count(0), Reasoning: count(0)}}}}
		return []task.Observation{{Kind: task.ObsTurnEnd, Seq: seq, Turn: 1, At: at, StopReason: "end_turn", Usage: u}}
	}
	obs := append([]task.Observation{{Kind: task.ObsPrompt, AttemptID: att.ID, Seq: 1, Turn: 1}}, turn(2, "2026-11-18T13:00:00Z")...)
	if err := st.Import(ctx, c.SessionID, 0, 2, obs); err != nil {
		t.Fatal(err)
	}
	args := []string{"usage", "--by", "model", "--since", "2026-11-18", "--until", "2026-11-19", "--zone", "UTC"}
	out, stderr, err := run(dir, args...)
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "gpt-6.2-sol ") {
			line = l
		}
	}
	if err != nil || !strings.Contains(out, "REFERENCE USD") || !strings.HasSuffix(strings.TrimSpace(line), " 0.03") || strings.Contains(out, "unpriced") {
		t.Fatalf("%v\n%s%s", err, out, stderr)
	}
	t.Logf("cuejack %s\n%s", strings.Join(args, " "), out)
	// From the release day on, before the first observation: the preset.
	if err := st.Import(ctx, c.SessionID, 2, 3, turn(3, "2026-11-17T09:00:00Z")); err != nil {
		t.Fatal(err)
	}
	backfill := []string{"usage", "--by", "model", "--since", "2026-11-17T00:00:00Z", "--until", "2026-11-18T12:00:00Z"}
	if out, stderr, err := run(dir, backfill...); err != nil || !strings.Contains(out, " 0.03\n") || strings.Contains(out, "unpriced") {
		t.Fatalf("%v\n%s%s", err, out, stderr)
	}
	// Before the release day the model has no price.
	if err := st.Import(ctx, c.SessionID, 3, 4, turn(4, "2026-11-16T12:00:00Z")); err != nil {
		t.Fatal(err)
	}
	before := []string{"usage", "--by", "model", "--since", "2026-11-16T00:00:00Z", "--until", "2026-11-17T00:00:00Z"}
	if out, stderr, err := run(dir, before...); err != nil || !strings.Contains(out, "1 unpriced records (no price 1)") {
		t.Fatalf("%v\n%s%s", err, out, stderr)
	}
}
