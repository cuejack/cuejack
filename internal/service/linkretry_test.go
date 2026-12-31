package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
)

func TestWorkersRetryHostAwayEverySecond(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		worker func(*Service, context.Context, task.Machine)
	}{
		{"view", func(s *Service, ctx context.Context, m task.Machine) { s.viewWorker(ctx, m, func(string, error) {}) }},
		{"import", func(s *Service, ctx context.Context, m task.Machine) {
			s.importWorker(ctx, m.PairingID, func(string, error) {})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, _, m, _ := viewWorkerFixture(t, true)
				var mu sync.Mutex
				var at []time.Time
				away := true
				svc.fed.Transport = func(http.RoundTripper) http.RoundTripper {
					return viewTransport(func(r *http.Request) (*http.Response, error) {
						mu.Lock()
						defer mu.Unlock()
						at = append(at, time.Now())
						if away {
							return nil, &connector.RoomError{Status: 503, Reason: "host away"}
						}
						return nil, errors.New("link cut")
					})
				}
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() { defer close(done); tc.worker(svc, ctx, m) }()
				time.Sleep(70 * time.Second)
				mu.Lock()
				away = false
				mu.Unlock()
				time.Sleep(10 * time.Second)
				cancel()
				<-done
				start := at[0]
				var fast, slow []time.Duration
				for i := 1; i < len(at); i++ {
					d := at[i].Sub(at[i-1])
					if at[i-1].Sub(start) < hostAwayFast {
						fast = append(fast, d)
					} else {
						slow = append(slow, d)
					}
				}
				for i, d := range fast {
					want := time.Second
					if i < 2 {
						want = 250 * time.Millisecond << i
					}
					if d != want {
						t.Fatalf("away read %d waited %s, want %s (%v)", i, d, want, fast)
					}
				}
				if len(fast) != 62 || len(slow) < 2 || slow[0] != 2*time.Second || slow[1] != 4*time.Second {
					t.Fatalf("%d fast reads; after 60 s away: %v", len(fast), slow)
				}
			})
		})
	}
}

func TestHostAwayThroughTheTransport(t *testing.T) {
	t.Parallel()
	tr := federation.NewTransport(func(context.Context) (net.Conn, error) {
		return nil, &connector.RoomError{Status: 503, Reason: "host away"}
	})
	_, err := federation.NewClient(tr, "mch_b", "mch_a").Health(context.Background())
	if !federation.HostAway(err) {
		t.Fatalf("not host away: %v", err)
	}
	if federation.HostAway(errors.New("link cut")) || federation.HostAway(&connector.RoomError{Status: 429, Reason: "rate"}) {
		t.Fatal("another failure is host away")
	}
}

func TestWakeCutsWorkerWait(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		worker func(*Service, context.Context, task.Machine)
	}{
		{"view", func(s *Service, ctx context.Context, m task.Machine) { s.viewWorker(ctx, m, func(string, error) {}) }},
		{"import", func(s *Service, ctx context.Context, m task.Machine) {
			s.importWorker(ctx, m.PairingID, func(string, error) {})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, _, m, _ := viewWorkerFixture(t, true)
				var mu sync.Mutex
				wake := make(chan struct{})
				svc.fed.Wake = func() <-chan struct{} { mu.Lock(); defer mu.Unlock(); return wake }
				fire := func() { mu.Lock(); defer mu.Unlock(); close(wake); wake = make(chan struct{}) }
				var reads atomic.Int32
				svc.fed.Transport = func(http.RoundTripper) http.RoundTripper {
					return viewTransport(func(*http.Request) (*http.Response, error) {
						reads.Add(1)
						return nil, errors.New("network down")
					})
				}
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() { defer close(done); tc.worker(svc, ctx, m) }()
				defer func() { cancel(); <-done }()
				// 36 s into the outage the waits are 4-8 s long.
				time.Sleep(36 * time.Second)
				synctest.Wait()
				before := reads.Load()
				fire()
				synctest.Wait()
				if got := reads.Load(); got != before+1 {
					t.Fatalf("reads after the wake: %d, want %d", got, before+1)
				}
				// The next wait is the backoff's, not cut again.
				time.Sleep(time.Second)
				synctest.Wait()
				if got := reads.Load(); got != before+1 {
					t.Fatalf("a wake cut two waits: %d reads", got-before)
				}
			})
		})
	}
}

// The status keeps a failure's time whole, so the menu bar's 2 s and
// 30 s count from the failure, not from its second.
func TestUnreachableSinceKeepsSubseconds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var v machineViews
		run := v.open("pai_1", "b", "mch_b")
		time.Sleep(900 * time.Millisecond)
		failed := time.Now()
		v.failed("pai_1", run, errors.New("link cut"), time.Second)
		got, err := time.Parse(time.RFC3339Nano, v.list()[0].UnreachableSince)
		if err != nil || !got.Equal(failed) {
			t.Fatalf("unreachableSince %q (%v), want %s", v.list()[0].UnreachableSince, err, failed.UTC())
		}
	})
}
