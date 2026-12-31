package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/service"
)

// The limit cards' document of two real paired daemons, from the owner
// socket.
func TestLimitsViewRoute(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
	b.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
	var old, otherShape atomic.Bool
	var asked atomic.Int32
	base := a.opts.FederationTransport
	a.opts.FederationTransport = func(rt http.RoundTripper) http.RoundTripper {
		wrapped := base(rt)
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == federation.ReadingsPath && old.Load() {
				return &http.Response{StatusCode: 404, Header: http.Header{"Content-Type": {"text/plain"}, federation.HeaderAPI: {"1"}}, Body: io.NopCloser(strings.NewReader("404 page not found"))}, nil
			}
			if r.URL.Path == federation.ReadingsPath && otherShape.Load() {
				// A build of another shape refuses this one.
				asked.Add(1)
				body := `{"error":{"code":"invalid_argument","message":"This machine answers readings in shape 1."},"reason":"shape"}`
				return &http.Response{StatusCode: 400, Header: http.Header{"Content-Type": {"application/json"}, federation.HeaderAPI: {"1"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			return wrapped.RoundTrip(r)
		})
	}
	a.start()
	b.start()
	pairNamed(t, a, b, "b")
	now := time.Now()
	reset := now.Add(2 * time.Hour).Truncate(time.Minute)
	week := now.Add(72 * time.Hour).Truncate(time.Hour)
	// One account on both machines: the same week (Claude's declared
	// longest window) proves it.
	push := func(d *fedDaemon, used float64, at time.Time) {
		raw := fmt.Sprintf(`[{"rateLimitType":"five_hour","utilization":%g,"resetsAt":%d},{"rateLimitType":"seven_day","utilization":0.2,"resetsAt":%d}]`,
			used, reset.Unix(), week.Unix())
		d.svc.Load().ExecutorUsage("claude", "", []byte(raw), at)
	}
	push(a, 0.40, now.Add(-10*time.Minute))
	push(b, 0.68, now.Add(-time.Minute))

	v, err := a.owner().LimitsView(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	if v.Seq != 5 || len(v.Machines) != 2 || len(v.Away) != 0 || len(v.Accounts) != 1 {
		t.Fatalf("view = %+v", v)
	}
	card := v.Accounts[0]
	if card.Machine.ID != b.machineID() || card.Machine.Name != "b" || card.Windows[0].Percent != 68 ||
		card.Freshness != limitsview.Fresh || card.Aged != limitsview.Old {
		t.Fatalf("card = %+v", card)
	}

	otherShape.Store(true)
	v, err = a.owner().LimitsView(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if n := asked.Load(); n != 1 || len(v.Away) != 1 || v.Away[0].Line != "b needs a newer Cuejack" || len(v.Accounts) != 1 || v.Accounts[0].Windows[0].Percent != 40 {
		t.Fatalf("view with a machine of another shape (%d asks) = %+v", n, v)
	}
	otherShape.Store(false)

	old.Store(true)
	v, err = a.owner().LimitsView(ctx, 6)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Away) != 1 || v.Away[0].Line != "b needs a newer Cuejack" || len(v.Accounts) != 1 || v.Accounts[0].Windows[0].Percent != 40 {
		t.Fatalf("view with an older machine = %+v", v)
	}
	var e *service.Error
	if _, err := a.agent().LimitsView(ctx, 1); !errors.As(err, &e) || e.Code != service.PermissionDenied {
		t.Fatalf("the agent socket: %v", err)
	}
}
