package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestPriceRefresh(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-price-now-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	body := `{"openai":{"models":{"gpt-6.2-sol":{"id":"gpt-6.2-sol","cost":{"input":2,"output":10}}}}}`
	var calls atomic.Int32
	// started closes when the start check fetches. Run takes one event at a
	// time and picks at random between its due start timer and an ask that
	// already waits, so the command asks only after the start check began.
	started := make(chan struct{})
	opt := price.Options{Now: func() time.Time { return time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC) },
		Fetch: func(context.Context) (safehttp.Response, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			return safehttp.Response{Status: 200, Body: []byte(body)}, nil
		}}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := testenv.NewReady()
	go func() { done <- local.ServeWithOptions(ctx, dir, ready, local.Options{Price: &opt}) }()
	defer func() { stop(); <-done }()
	ready.Wait(t, done)
	testenv.Await(t, "the start price check", 30*time.Second, started, "cuejack/internal/price")

	out, stderr, err := run(dir, "price", "refresh")
	if err != nil {
		t.Fatal(err, stderr)
	}
	// The start check (no saved check) ran; the command answered it.
	for _, want := range []string{"No new fetch", "prices: partial", `quotes not used for`, `new prices for 1 model: "gpt-6.2-sol"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("the command fetched within the floor", calls.Load())
	}
	agent := local.NewClient(dir, service.Agent)
	defer agent.Close()
	if _, err := agent.RefreshPrices(ctx); err == nil || !strings.Contains(err.Error(), "owner-only") {
		t.Fatal("agent socket refreshed prices", err)
	}
	if _, stderr, err := run(dir, "admin", "settings", "--price-refresh", "false"); err != nil {
		t.Fatal(err, stderr)
	}
	if _, _, err := run(dir, "price", "refresh"); err == nil || !strings.Contains(err.Error(), "--price-refresh false") {
		t.Fatal("disabled refresh not refused with its reason", err)
	}
}

func TestPriceResultText(t *testing.T) {
	got := priceResultText(price.Result{At: "t", State: "failed", Reason: "models.dev answered HTTP 503"})
	if !strings.Contains(got, "price refresh failed: models.dev answered HTTP 503") || !strings.Contains(got, "last prices stay") {
		t.Fatal(got)
	}
	got = priceResultText(price.Result{State: "checked", CheckedAt: "c", Changed: []string{"a", "b\x1b[31m"}})
	if !strings.Contains(got, `rates changed for 2 models: "a", "b\x1b[31m"`) || strings.Contains(got, "\x1b") || strings.Contains(got, "new prices") {
		t.Fatal(got)
	}
	if got := priceResultText(price.Result{State: "checked"}); !strings.Contains(got, "no rate changed") {
		t.Fatal(got)
	}
}

func TestPriceIDIsOneLine(t *testing.T) {
	got := priceResultText(price.Result{State: "checked", Admitted: []string{"sample-model\nordinary fixture line"}})
	if !strings.Contains(got, `new prices for 1 model: "sample-model\nordinary fixture line"`) {
		t.Fatal(got)
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "ordinary fixture line") {
			t.Fatal("the id added a line", got)
		}
	}
}

func TestPricePartialNamesModels(t *testing.T) {
	got := priceResultText(price.Result{State: "partial", Changed: []string{"review-sample"}, Unread: []string{"a", "b\nline"}, UnreadCount: 5})
	if !strings.Contains(got, "prices: partial (some quotes in the answer could not be used)") || strings.Contains(got, "stay in effect") ||
		!strings.Contains(got, `quotes not used for 5 models: "a", "b\nline" and 3 more`+"\n") {
		t.Fatal(got)
	}
}
