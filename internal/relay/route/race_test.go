package route_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
	"github.com/cuejack/cuejack/internal/relay/route/routetest"
)

const peer = "pairing-1"

type result = route.Result[*routetest.Channel]

func direct(host string, connect time.Duration) *routetest.Fault {
	return &routetest.Fault{Kind: route.KindDirect, Host: host, Connect: connect}
}

func relay(connect time.Duration) *routetest.Fault {
	return &routetest.Fault{Kind: route.KindRelay, Host: "relay.example", Connect: connect}
}

func failing(f *routetest.Fault) *routetest.Fault {
	f.Err = errors.New("connection refused")
	return f
}

func race(ctx context.Context, mem *route.Memory, faults ...*routetest.Fault) (result, error) {
	var cands []route.Candidate[*routetest.Channel]
	for _, f := range faults {
		cands = append(cands, f.Candidate())
	}
	return route.Race(ctx, cands, route.Policy{Memory: mem, Peer: peer})
}

// outcome is the outcome of host's attempt.
func outcome(t *testing.T, res result, host string) route.Outcome {
	t.Helper()
	for _, a := range res.Attempts {
		if a.Host == host {
			return a.Outcome
		}
	}
	t.Fatalf("no attempt for %s in %+v", host, res.Attempts)
	return 0
}

func wantOutcome(t *testing.T, res result, host string, want route.Outcome) {
	t.Helper()
	if got := outcome(t, res, host); got != want {
		t.Fatalf("%s: outcome %s, want %s", host, got, want)
	}
}

func wantWinner(t *testing.T, res result, err error, host string) {
	t.Helper()
	if err != nil {
		t.Fatalf("race: %v", err)
	}
	if res.Channel == nil || res.Host != host || res.Channel.Host() != host {
		t.Fatalf("winner %q (channel %v), want %s", res.Host, res.Channel, host)
	}
	wantOutcome(t, res, host, route.Won)
}

func wantElapsed(t *testing.T, start time.Time, want time.Duration) {
	t.Helper()
	if got := time.Since(start); got != want {
		t.Fatalf("elapsed %s, want %s", got, want)
	}
}

func wantStreak(t *testing.T, mem *route.Memory, host string, streak int, cooldown time.Duration) {
	t.Helper()
	if s, d := mem.Streak(peer, host); s != streak || d != cooldown {
		t.Fatalf("%s: streak %d with %s of cooldown, want %d with %s", host, s, d, streak, cooldown)
	}
}

// installed counts, over the faults, the channels the peer installed and
// the ones still open.
func installed(faults ...*routetest.Fault) (confirmed, open int) {
	for _, f := range faults {
		s := f.Stats()
		confirmed += s.Confirmed
		open += s.Open
	}
	return confirmed, open
}

// Two handshakes that verify in the same tick.
func TestRaceOneWinner(t *testing.T) {
	check := func(t *testing.T, faults []*routetest.Fault, res result, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		confirmed, open := installed(faults...)
		if confirmed != 1 || open != 1 {
			t.Fatalf("the peer installed %d channels, %d open; want 1 and 1", confirmed, open)
		}
		won, verified := 0, 0
		for i, a := range res.Attempts {
			s := faults[i].Stats()
			if s.Started != s.Ended {
				t.Fatalf("%s: %d started, %d ended", a.Host, s.Started, s.Ended)
			}
			verified += s.Verified
			switch {
			case a.Outcome == route.Won:
				won++
				if s.Confirmed != 1 || res.Channel.Host() != a.Host {
					t.Fatalf("the winner %s is not the confirmed one", a.Host)
				}
			case s.Verified == 1 && (a.Outcome != route.Lost || s.Unconfirmed != 1):
				t.Fatalf("%s verified: outcome %s, %d unconfirmed; want lost and 1", a.Host, a.Outcome, s.Unconfirmed)
			}
		}
		if won != 1 {
			t.Fatalf("%d winners", won)
		}
		if verified < 1 {
			t.Fatal("no handshake verified")
		}
	}
	// All four handshakes verify at 1 s. A shared fake instant does not
	// order the goroutines: the first to run takes the claim and cancels
	// the others, so an attempt that the scheduler runs later sees its
	// context end and does not verify (the "claim first" model below).
	// To have all four verified before any claim, each one waits at the
	// confirm gate until the four are there.
	t.Run("one tick", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			faults := []*routetest.Fault{direct("a.example", time.Second), direct("b.example", time.Second),
				direct("c.example", time.Second), relay(700 * time.Millisecond)}
			begin := time.Now()
			var mu sync.Mutex
			arrived, all := 0, make(chan struct{})
			var cands []route.Candidate[*routetest.Channel]
			for _, f := range faults {
				c := f.Candidate()
				dial := c.Dial
				c.Dial = func(ctx context.Context, confirm func() bool) (*routetest.Channel, error) {
					return dial(ctx, func() bool {
						mu.Lock()
						if arrived++; arrived == len(faults) {
							close(all)
						}
						mu.Unlock()
						<-all
						if got := time.Since(begin); got != time.Second {
							t.Errorf("a handshake verified at %s, want 1s", got)
						}
						return confirm()
					})
				}
				cands = append(cands, c)
			}
			res, err := route.Race(context.Background(), cands, route.Policy{Memory: route.NewMemory(), Peer: peer})
			check(t, faults, res, err)
			if v := faults[0].Stats().Verified + faults[1].Stats().Verified + faults[2].Stats().Verified + faults[3].Stats().Verified; v != 4 {
				t.Fatalf("%d handshakes verified, want all 4 in the one tick", v)
			}
		})
	})
	// The model of the order that once failed a nightly run:
	// a.example's handshake ends and takes the claim before b.example's,
	// which ends in the same instant, is seen. b.example is cancelled
	// without a verified handshake; the race still has one winner.
	t.Run("claim first", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a, b := direct("a.example", time.Second), direct("b.example", 0)
			claimed := make(chan struct{})
			ca, cb := a.Candidate(), b.Candidate()
			dialA, dialB := ca.Dial, cb.Dial
			ca.Dial = func(ctx context.Context, confirm func() bool) (*routetest.Channel, error) {
				return dialA(ctx, func() bool {
					defer close(claimed)
					return confirm()
				})
			}
			cb.Dial = func(ctx context.Context, confirm func() bool) (*routetest.Channel, error) {
				time.Sleep(time.Second) // b's handshake ends at 1 s too
				<-claimed               // but the scheduler runs a first
				return dialB(ctx, confirm)
			}
			begin := time.Now()
			res, err := route.Race(context.Background(), []route.Candidate[*routetest.Channel]{ca, cb}, route.Policy{Memory: route.NewMemory(), Peer: peer})
			check(t, []*routetest.Fault{a, b}, res, err)
			wantElapsed(t, begin, time.Second)
			wantOutcome(t, res, "b.example", route.Cancelled)
			if s := b.Stats(); s.Verified != 0 {
				t.Fatalf("b.example: %+v; want cancelled before it verified", s)
			}
		})
	})
	// Real goroutines without a delay: the scheduler picks the order.
	t.Run("no delay", func(t *testing.T) {
		for range 200 {
			faults := []*routetest.Fault{direct("a.example", 0), direct("b.example", 0), direct("c.example", 0)}
			res, err := race(context.Background(), route.NewMemory(), faults...)
			check(t, faults, res, err)
		}
	})
}

// A stalled attempt of an older race verifies after a newer race began.
func TestRaceCrossGeneration(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		name := "superseded only"
		if cancelled {
			name = "cancelled by its owner"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mem := route.NewMemory()
				start := time.Now()
				// Race 1: one address fails at 0.5 s; one stalls and
				// verifies at 2 s, whatever its context says.
				bad := failing(direct("bad.example", 500*time.Millisecond))
				stalled := direct("a.example", 2*time.Second)
				stalled.Late = true
				relay1 := relay(routetest.Hang)
				ctx1, cancel1 := context.WithCancel(context.Background())
				defer cancel1()
				type ended struct {
					res result
					err error
				}
				done := make(chan ended, 1)
				go func() {
					res, err := race(ctx1, mem, bad, stalled, relay1)
					done <- ended{res, err}
				}()

				time.Sleep(time.Second)
				if cancelled {
					cancel1()
				}
				fresh := direct("a.example", 100*time.Millisecond)
				res2, err := race(context.Background(), mem, fresh)
				wantWinner(t, res2, err, "a.example")

				first := <-done
				wantElapsed(t, start, 2*time.Second)
				want := route.ErrSuperseded
				if cancelled {
					want = context.Canceled
				}
				if !errors.Is(first.err, want) || first.res.Channel != nil {
					t.Fatalf("race 1: channel %v, error %v; want no channel and %v", first.res.Channel, first.err, want)
				}
				wantOutcome(t, first.res, "a.example", route.Lost)
				if s := stalled.Stats(); s.Verified != 1 || s.Unconfirmed != 1 || s.Confirmed != 0 {
					t.Fatalf("the stalled attempt: %+v; want verified and unconfirmed", s)
				}
				if s := relay1.Stats(); s.Started != s.Ended {
					t.Fatalf("race 1 left its relay attempt: %+v", s)
				}
				// Race 1 was not the newest at its end: its failure of
				// bad.example is not written.
				wantOutcome(t, first.res, "bad.example", route.Failed)
				wantStreak(t, mem, "bad.example", 0, 0)
				if confirmed, open := installed(stalled, fresh); confirmed != 1 || open != 1 {
					t.Fatalf("%d channels installed, %d open; want race 2's one", confirmed, open)
				}
			})
		})
	}
}

// The confirmation of race 1 reaches the peer after race 2
// installed its channel. The peer then holds two channels (allowed);
// this side holds one, because race 1 closes its late channel, and race 1
// writes nothing to the memory.
func TestDelayedConfirmOverlap(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		name := "superseded only"
		if cancelled {
			name = "cancelled by its owner"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mem := route.NewMemory()
				// Race 1 takes the claim at 0.1 s; its confirmation is in
				// transit until 3.1 s.
				slow := direct("a.example", 100*time.Millisecond)
				slow.Transit, slow.Late = 3*time.Second, true
				ctx1, cancel1 := context.WithCancel(context.Background())
				defer cancel1()
				var res1 result
				var err1 error
				done := make(chan struct{})
				go func() {
					defer close(done)
					res1, err1 = race(ctx1, mem, slow)
				}()

				time.Sleep(time.Second)
				if cancelled {
					cancel1()
				}
				other := relay(100 * time.Millisecond)
				res2, err := race(context.Background(), mem, other)
				wantWinner(t, res2, err, "relay.example")

				<-done
				if err1 == nil || res1.Channel != nil {
					t.Fatalf("race 1: channel %v, error %v; want no channel", res1.Channel, err1)
				}
				wantOutcome(t, res1, "a.example", route.Cancelled)
				if s := slow.Stats(); s.Confirmed != 1 || s.Open != 0 {
					t.Fatalf("race 1's channel: %+v; want installed at the peer and closed here", s)
				}
				if s := other.Stats(); s.Confirmed != 1 || s.Open != 1 {
					t.Fatalf("race 2's channel: %+v; want the one open channel", s)
				}
				wantStreak(t, mem, "a.example", 0, 0)
				res1.End(route.EndChosen) // nothing to settle
				wantStreak(t, mem, "a.example", 0, 0)
			})
		})
	}
}

func TestRaceClaimIsFinal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		a := direct("a.example", 100*time.Millisecond)
		a.Transit, a.TransitErr = 100*time.Millisecond, errors.New("broken pipe")
		b := direct("b.example", 150*time.Millisecond)
		r := relay(10 * time.Millisecond)
		start := time.Now()
		res, err := race(context.Background(), mem, a, b, r)
		if !errors.Is(err, a.TransitErr) || res.Channel != nil {
			t.Fatalf("channel %v, error %v; want the claimant's failure", res.Channel, err)
		}
		wantElapsed(t, start, 200*time.Millisecond)
		wantOutcome(t, res, "a.example", route.Failed)
		wantOutcome(t, res, "b.example", route.Cancelled)
		wantOutcome(t, res, "relay.example", route.NotStarted)
		if confirmed, _ := installed(a, b, r); confirmed != 0 {
			t.Fatalf("%d channels installed, want none", confirmed)
		}
		wantStreak(t, mem, "a.example", 1, route.Cooldown)
		wantStreak(t, mem, "b.example", 0, 0)
	})
}

func TestRaceClosesUnclaimedChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		forgot := direct("a.example", 100*time.Millisecond)
		forgot.NoGate = true
		good := direct("b.example", 50*time.Millisecond)
		res, err := race(context.Background(), nil, forgot)
		if !errors.Is(err, route.ErrNoClaim) || res.Channel != nil {
			t.Fatalf("alone: channel %v, error %v; want ErrNoClaim", res.Channel, err)
		}
		forgot.Late = true
		res, err = race(context.Background(), nil, forgot, good)
		wantWinner(t, res, err, "b.example")
		if s := forgot.Stats(); s.Confirmed != 2 || s.Open != 0 {
			t.Fatalf("the unclaimed channels: %+v; want both closed", s)
		}
	})
}

func TestRaceRelayStart(t *testing.T) {
	const relayTime = 50 * time.Millisecond
	cases := []struct {
		name   string
		direct []*routetest.Fault
		winner string
		after  time.Duration
	}{
		{"head start", []*routetest.Fault{direct("a.example", routetest.Hang)}, "relay.example", route.HeadStart + relayTime},
		{"every direct failed", []*routetest.Fault{failing(direct("a.example", 100*time.Millisecond)),
			failing(direct("b.example", 20*time.Millisecond))}, "relay.example", 100*time.Millisecond + relayTime},
		{"one direct failed, one runs", []*routetest.Fault{failing(direct("a.example", 20*time.Millisecond)),
			direct("b.example", routetest.Hang)}, "relay.example", route.HeadStart + relayTime},
		{"no direct", nil, "relay.example", relayTime},
		{"direct wins in the head start", []*routetest.Fault{direct("a.example", 200*time.Millisecond)}, "a.example", 200 * time.Millisecond},
		{"direct wins after the relay started", []*routetest.Fault{direct("a.example", 320*time.Millisecond)}, "a.example", 320 * time.Millisecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := relay(relayTime)
				start := time.Now()
				res, err := race(context.Background(), nil, append(c.direct, r)...)
				wantWinner(t, res, err, c.winner)
				wantElapsed(t, start, c.after)
				if c.name == "direct wins in the head start" {
					if s := r.Stats(); s.Started != 0 {
						t.Fatalf("the relay started in the head start: %+v", s)
					}
					wantOutcome(t, res, "relay.example", route.NotStarted)
				}
				if confirmed, open := installed(append(c.direct, r)...); confirmed != 1 || open != 1 {
					t.Fatalf("%d channels installed, %d open", confirmed, open)
				}
			})
		})
	}
	t.Run("the relay is down", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := direct("a.example", time.Second)
			start := time.Now()
			res, err := race(context.Background(), nil, a, failing(relay(10*time.Millisecond)))
			wantWinner(t, res, err, "a.example")
			wantElapsed(t, start, time.Second)
			wantOutcome(t, res, "relay.example", route.Failed)
		})
	})
	t.Run("all failed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a, r := failing(direct("a.example", time.Second)), failing(relay(10*time.Millisecond))
			res, err := race(context.Background(), nil, a, r)
			if !errors.Is(err, a.Err) || !errors.Is(err, r.Err) || res.Channel != nil {
				t.Fatalf("channel %v, error %v; want both failures", res.Channel, err)
			}
		})
	})
	t.Run("no candidate", func(t *testing.T) {
		if _, err := race(context.Background(), nil); !errors.Is(err, route.ErrNoCandidate) {
			t.Fatalf("error %v, want ErrNoCandidate", err)
		}
	})
}

func TestRaceSlowDirectLosesToRelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		slow, r := direct("a.example", 2*time.Second), relay(50*time.Millisecond)
		start := time.Now()
		res, err := race(context.Background(), mem, slow, r)
		wantWinner(t, res, err, "relay.example")
		wantElapsed(t, start, route.HeadStart+50*time.Millisecond)
		wantOutcome(t, res, "a.example", route.Cancelled)
		if s := slow.Stats(); s.Started != 1 || s.Ended != 1 || s.Verified != 0 {
			t.Fatalf("the direct attempt: %+v; want ended before it verified", s)
		}
		wantStreak(t, mem, "a.example", 0, 0)
	})
}

// A race of black holes. A goroutine left in the bubble fails
// synctest.Test.
func TestRaceLeavesNoAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		var faults []*routetest.Fault
		for i := range 5 {
			faults = append(faults, direct(fmt.Sprintf("d%d.example", i), routetest.Hang))
		}
		// A repeated address is one candidate.
		faults = append(faults[:1], append([]*routetest.Fault{direct("d0.example", routetest.Hang)}, faults[1:]...)...)
		faults = append(faults, relay(routetest.Hang), relay(routetest.Hang))
		start := time.Now()
		res, err := race(context.Background(), mem, faults...)
		if !errors.Is(err, route.ErrTimeout) || res.Channel != nil {
			t.Fatalf("channel %v, error %v; want ErrTimeout", res.Channel, err)
		}
		wantElapsed(t, start, route.RaceTimeout)
		started := 0
		for _, f := range faults {
			s := f.Stats()
			if s.Started != s.Ended {
				t.Fatalf("%s: %d started, %d ended", f.Host, s.Started, s.Ended)
			}
			started += s.Started
		}
		if started != 4 || len(res.Attempts) != 4 {
			t.Fatalf("%d attempts started, %d recorded; want 4", started, len(res.Attempts))
		}
		for _, h := range []string{"d0.example", "d1.example", "d2.example"} {
			wantOutcome(t, res, h, route.Failed)
			wantStreak(t, mem, h, 1, route.Cooldown)
		}
		wantOutcome(t, res, "relay.example", route.Failed)
		wantStreak(t, mem, "d3.example", 0, 0)
	})
}

type conn struct{ closed bool }

func (c *conn) Close() error { c.closed = true; return nil }

func TestRaceBounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var start time.Time
		var mu sync.Mutex
		ends := map[string]time.Duration{}
		ended := func(host string) {
			mu.Lock()
			defer mu.Unlock()
			ends[host] = time.Since(start)
		}
		hang := func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}
		phased := func(host string, connect time.Duration) route.Candidate[*routetest.Channel] {
			return route.Candidate[*routetest.Channel]{Kind: route.KindDirect, Host: host, Dial: route.Phased(
				func(ctx context.Context) (*conn, error) {
					if connect == 0 {
						err := hang(ctx)
						ended(host)
						return nil, err
					}
					time.Sleep(connect)
					return &conn{}, nil
				},
				func(ctx context.Context, c *conn, confirm func() bool) (*routetest.Channel, error) {
					err := hang(ctx)
					c.closed = true
					ended(host)
					return nil, err
				})}
		}
		cands := []route.Candidate[*routetest.Channel]{
			phased("connect.example", 0),           // connect never ends
			phased("noise.example", 3*time.Second), // Noise never ends
			phased("late.example", 3900*time.Millisecond),
			relay(routetest.Hang).Candidate(),
		}
		mem := route.NewMemory()
		start = time.Now()
		res, err := route.Race(context.Background(), cands, route.Policy{Memory: mem, Peer: peer})
		if !errors.Is(err, route.ErrTimeout) {
			t.Fatalf("error %v, want ErrTimeout", err)
		}
		wantElapsed(t, start, route.RaceTimeout)
		want := map[string]time.Duration{
			"connect.example": route.ConnectTimeout,
			"noise.example":   3*time.Second + route.NoiseTimeout,
			"late.example":    3900*time.Millisecond + route.NoiseTimeout,
		}
		for host, d := range want {
			if ends[host] != d {
				t.Fatalf("%s ended at %s, want %s", host, ends[host], d)
			}
			wantOutcome(t, res, host, route.Failed)
			wantStreak(t, mem, host, 1, route.Cooldown)
			for _, a := range res.Attempts {
				if a.Host == host && !errors.Is(a.Err, context.DeadlineExceeded) {
					t.Fatalf("%s: error %v, want its timer's", host, a.Err)
				}
			}
		}
	})
}

func TestNoRaceWithoutRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		a, b, r := direct("a.example", 400*time.Millisecond), failing(direct("b.example", 10*time.Millisecond)), relay(10*time.Millisecond)
		res, err := race(context.Background(), mem, a, b, r)
		wantWinner(t, res, err, "relay.example") // the direct route was slower
		before := []routetest.Stats{a.Stats(), b.Stats(), r.Stats()}
		time.Sleep(3 * time.Hour) // past every cooldown and the dwell
		mem.Reset()
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		for i, f := range []*routetest.Fault{a, b, r} {
			if f.Stats() != before[i] {
				t.Fatalf("%s changed with no race: %+v, was %+v", f.Host, f.Stats(), before[i])
			}
		}
		if s := r.Stats(); s.Open != 1 {
			t.Fatalf("the live channel was closed: %+v", s)
		}
	})
}

// The winner returned its channel at 0.1 s, but the race still waits for
// a loser's cleanup.
func TestRaceFinalStep(t *testing.T) {
	cases := []struct {
		name    string
		cleanup time.Duration
		want    error
	}{
		{"control", 2 * time.Second, nil},
		{"superseded", 2 * time.Second, route.ErrSuperseded},
		{"caller", 2 * time.Second, context.Canceled},
		{"bound", 11 * time.Second, route.ErrTimeout},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mem := route.NewMemory()
				winner := direct("a.example", 100*time.Millisecond)
				loser := direct("slow.example", routetest.Hang)
				loser.Cleanup = c.cleanup
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				start := time.Now()
				var res result
				var err error
				done := make(chan struct{})
				go func() {
					defer close(done)
					res, err = race(ctx, mem, winner, loser)
				}()
				time.Sleep(time.Second)
				fresh := relay(10 * time.Millisecond)
				switch c.name {
				case "superseded":
					res2, err2 := race(context.Background(), mem, fresh)
					wantWinner(t, res2, err2, "relay.example")
				case "caller":
					cancel()
				}
				<-done
				wantElapsed(t, start, 100*time.Millisecond+c.cleanup)
				if s := loser.Stats(); s.Ended != 1 {
					t.Fatalf("the race returned before its loser: %+v", s)
				}
				if c.want == nil {
					wantWinner(t, res, err, "a.example")
					if s := winner.Stats(); s.Open != 1 {
						t.Fatalf("the installed channel: %+v", s)
					}
					return
				}
				if !errors.Is(err, c.want) || res.Channel != nil {
					t.Fatalf("channel %v, error %v; want no channel and %v", res.Channel, err, c.want)
				}
				if s := winner.Stats(); s.Confirmed != 1 || s.Open != 0 {
					t.Fatalf("the stale winner's channel: %+v; want closed", s)
				}
				wantOutcome(t, res, "a.example", route.Cancelled)
				if !res.Attempts[0].Claimed {
					t.Fatal("the record does not name the claimant")
				}
				wantStreak(t, mem, "a.example", 0, 0)
				res.End(route.EndChosen) // no channel: nothing happens
				if c.name == "superseded" {
					if s := fresh.Stats(); s.Open != 1 {
						t.Fatalf("the newer race's channel: %+v; want open", s)
					}
				}
			})
		})
	}
}

func TestRaceJoinsRejectedClose(t *testing.T) {
	for _, closeTime := range []time.Duration{0, 2 * time.Second} {
		t.Run(fmt.Sprint("close takes ", closeTime), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				forgot := direct("forgot.example", 50*time.Millisecond)
				forgot.NoGate, forgot.CloseTime = true, closeTime
				good := direct("b.example", 100*time.Millisecond)
				start := time.Now()
				res, err := race(context.Background(), nil, forgot, good)
				wantWinner(t, res, err, "b.example")
				wantElapsed(t, start, max(100*time.Millisecond, 50*time.Millisecond+closeTime))
				if s := forgot.Stats(); s.Confirmed != 1 || s.Open != 0 {
					t.Fatalf("the rejected channel at the race's return: %+v; want closed", s)
				}
			})
		})
	}
}

func TestRaceDialPanicIsFailure(t *testing.T) {
	logged := func(lines *[]string) func(string, ...any) {
		return func(format string, args ...any) { *lines = append(*lines, fmt.Sprintf(format, args...)) }
	}
	t.Run("the race goes on", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			bad := direct("a.example", 50*time.Millisecond)
			bad.Panic = runtimePanic()
			r := relay(20 * time.Millisecond)
			var lines []string
			start := time.Now()
			res, err := route.Race(context.Background(), []route.Candidate[*routetest.Channel]{bad.Candidate(), r.Candidate()},
				route.Policy{Memory: mem, Peer: peer, Logf: logged(&lines)})
			wantWinner(t, res, err, "relay.example")
			wantElapsed(t, start, 70*time.Millisecond) // the relay started when the direct attempt failed
			wantOutcome(t, res, "a.example", route.Failed)
			if !errors.Is(res.Attempts[0].Err, route.ErrPanic) {
				t.Fatalf("error %v, want ErrPanic", res.Attempts[0].Err)
			}
			wantStreak(t, mem, "a.example", 1, route.Cooldown) // written at the race's end
			if len(lines) != 1 || !strings.Contains(lines[0], "PANIC") || !strings.Contains(lines[0], "direct a.example") ||
				!strings.Contains(lines[0], "index out of range") || !strings.Contains(lines[0], "routetest") {
				t.Fatalf("log lines: %q; want one with the host, the value and the stack", lines)
			}
			if s := bad.Stats(); s.Started != 1 || s.Ended != 1 {
				t.Fatalf("the attempt: %+v", s)
			}
		})
	})
	t.Run("alone, with a large value", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			bad := direct("a.example", 0)
			bad.Panic = strings.Repeat("x", 1<<20)
			var lines []string
			res, err := route.Race(context.Background(), []route.Candidate[*routetest.Channel]{bad.Candidate()},
				route.Policy{Logf: logged(&lines)})
			if !errors.Is(err, route.ErrPanic) || res.Channel != nil {
				t.Fatalf("channel %v, error %v; want ErrPanic", res.Channel, err)
			}
			if len(lines) != 1 || len(lines[0]) > 8192 || len(err.Error()) > 1024 {
				t.Fatalf("%d lines, a line of %d bytes, an error of %d bytes; want them cut", len(lines), len(lines[0]), len(err.Error()))
			}
		})
	})
	t.Run("the handshake step: its connection is closed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := &conn{}
			cand := route.Candidate[*routetest.Channel]{Kind: route.KindDirect, Host: "a.example", Dial: route.Phased(
				func(context.Context) (*conn, error) { return c, nil },
				func(context.Context, *conn, func() bool) (*routetest.Channel, error) {
					var frame []byte
					_ = frame[7]
					return nil, nil
				})}
			var lines []string
			_, err := route.Race(context.Background(), []route.Candidate[*routetest.Channel]{cand}, route.Policy{Logf: logged(&lines)})
			if !errors.Is(err, route.ErrPanic) || !c.closed || len(lines) != 1 {
				t.Fatalf("error %v, connection closed %v, %d lines; want ErrPanic, closed, 1", err, c.closed, len(lines))
			}
		})
	})
	t.Run("a value with the dial's bytes: only its type", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const secret = "ticket-key-5f2a9c"
			cand := route.Candidate[*routetest.Channel]{Kind: route.KindDirect, Host: "a.example", Dial: route.Phased(
				func(context.Context) (*conn, error) { return &conn{}, nil },
				func(context.Context, *conn, func() bool) (*routetest.Channel, error) {
					panicWith(secret, []byte(secret))
					return nil, nil
				})}
			var lines []string
			_, err := route.Race(context.Background(), []route.Candidate[*routetest.Channel]{cand}, route.Policy{Logf: logged(&lines)})
			if !errors.Is(err, route.ErrPanic) || len(lines) != 1 {
				t.Fatalf("error %v, %d lines; want ErrPanic, 1 line", err, len(lines))
			}
			for _, s := range []string{err.Error(), lines[0]} {
				if strings.Contains(s, secret) || !strings.Contains(s, "a value of type string") {
					t.Fatalf("%q: want the type, not the value", s)
				}
			}
			if !strings.Contains(lines[0], "panicWith") {
				t.Fatalf("log line %q: want the stack with the panicking function", lines[0])
			}
		})
	})
}

// runtimePanic returns the value of a real index panic.
func runtimePanic() (p any) {
	defer func() { p = recover() }()
	var frame []byte
	i := 7
	_ = frame[i]
	return nil
}

// panicWith panics with a value built from bytes it holds, as a parser
// that formats what it read would.
//
//go:noinline
func panicWith(s string, b []byte) {
	panic(s + string(b))
}

// The owner may still drain a retired channel (HTTP/2 after a GOAWAY: new
// requests go to a new connection, accepted streams end on the old one).
func TestRetiredChannelStaysOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		a, r := direct("a.example", 10*time.Millisecond), relay(20*time.Millisecond)
		old, err := race(context.Background(), mem, a, r)
		wantWinner(t, old, err, "a.example")
		time.Sleep(30 * time.Second)

		// The owner needs a channel for new requests while a response is
		// still open on the old one. The accepted cost: the address was the
		// peer's channel for 30 s only, so it is in cooldown although its
		// streams drain well, and the relay carries the new requests.
		next, err := race(context.Background(), mem, a, r)
		wantWinner(t, next, err, "relay.example")
		wantOutcome(t, next, "a.example", route.NotStarted)
		wantStreak(t, mem, "a.example", 1, route.Cooldown-20*time.Millisecond)
		if !old.Channel.Usable() || !next.Channel.Usable() {
			t.Fatal("the replacement race closed a handed-over channel")
		}
		if a.Stats().Open != 1 || r.Stats().Open != 1 {
			t.Fatalf("channels: %+v, %+v; want the retired and the installed one open", a.Stats(), r.Stats())
		}

		// The drain can take longer than the dwell, and more races.
		time.Sleep(2 * route.Dwell)
		third, err := race(context.Background(), mem, a, r)
		wantWinner(t, third, err, "relay.example")
		if !old.Channel.Usable() || !next.Channel.Usable() {
			t.Fatal("a later race closed a retired channel")
		}
		streak, cooldown := mem.Streak(peer, "a.example")

		old.End(route.EndChosen) // the drain ended: the owner closes it
		if old.Channel.Usable() || !next.Channel.Usable() || !third.Channel.Usable() {
			t.Fatal("End must close its own channel and no other")
		}
		// It was settled when it was retired: End counts nothing more, and
		// an End of a retired channel does not settle the installed one.
		old.End(route.EndChosen)
		next.End(route.EndChosen)
		wantStreak(t, mem, "a.example", streak, cooldown)
		if a.Stats().Open != 0 || r.Stats().Open != 1 || !third.Channel.Usable() {
			t.Fatalf("channels: %+v, %+v; want only the installed one open", a.Stats(), r.Stats())
		}
		third.End(route.EndChosen)
		if r.Stats().Open != 0 {
			t.Fatalf("channels at the end: %+v", r.Stats())
		}
	})
}

// quietCtx is a caller's context that the race's loop does not see end:
// Done never fires, Err says cancelled once cancel ran. It stands for a
// cancel that comes while the loop is busy with the last attempt's end.
type quietCtx struct {
	context.Context
	cancelled atomic.Bool
}

func (c *quietCtx) Done() <-chan struct{} { return nil }
func (c *quietCtx) Err() error {
	if c.cancelled.Load() {
		return context.Canceled
	}
	return nil
}

// A cancel that the race's loop did not see before the last attempt
// ended. (TestInstallAtTheBound is the same for the race's bound.)
func TestRaceLastLook(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprint("cancelled ", cancelled), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := direct("a.example", time.Second)
				ctx := &quietCtx{Context: context.Background()}
				cand := a.Candidate()
				dial := cand.Dial
				cand.Dial = func(dctx context.Context, confirm func() bool) (*routetest.Channel, error) {
					c, err := dial(dctx, confirm)
					ctx.cancelled.Store(cancelled) // the caller gives up as the channel comes
					return c, err
				}
				res, err := route.Race(ctx, []route.Candidate[*routetest.Channel]{cand}, route.Policy{})
				if !cancelled {
					wantWinner(t, res, err, "a.example")
					return
				}
				if !errors.Is(err, context.Canceled) || res.Channel != nil {
					t.Fatalf("channel %v, error %v; want the caller's cancel", res.Channel, err)
				}
				if s := a.Stats(); s.Confirmed != 1 || s.Open != 0 {
					t.Fatalf("the channel: %+v; want closed", s)
				}
			})
		})
	}
}

func TestRaceBoundIsExclusive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := direct("a.example", route.RaceTimeout)
		res, err := race(context.Background(), route.NewMemory(), a)
		if !errors.Is(err, route.ErrTimeout) || res.Channel != nil {
			t.Fatalf("channel %v, error %v; want ErrTimeout", res.Channel, err)
		}
		if s := a.Stats(); s.Open != 0 {
			t.Fatalf("the channel: %+v; want closed", s)
		}
	})
}

func TestRaceClaimEndsWithTheRace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var first, again bool
		cand := route.Candidate[*routetest.Channel]{Kind: route.KindDirect, Host: "a.example",
			Dial: func(dctx context.Context, confirm func() bool) (*routetest.Channel, error) {
				first = confirm()
				cancel()
				<-dctx.Done()
				again = confirm()
				return nil, dctx.Err()
			}}
		_, err := route.Race(ctx, []route.Candidate[*routetest.Channel]{cand}, route.Policy{})
		if !errors.Is(err, context.Canceled) || !first || again {
			t.Fatalf("error %v, first claim %v, the claim after the stop %v; want cancelled, true, false", err, first, again)
		}
	})
}

// Two candidates with one host; the first has no Via.
func TestRaceAttemptVia(t *testing.T) {
	first, dropped := direct("a.example", 0), direct("a.example", 0)
	a, b := first.Candidate(), dropped.Candidate()
	b.Via = "dial 127.0.0.2"
	res, err := route.Race(context.Background(), []route.Candidate[*routetest.Channel]{a, b}, route.Policy{Memory: route.NewMemory(), Peer: peer})
	wantWinner(t, res, err, "a.example")
	res.Channel.Close()
	if len(res.Attempts) != 1 || res.Attempts[0].Via != "" || dropped.Stats().Started != 0 {
		t.Fatalf("attempts %+v, the dropped one started %d", res.Attempts, dropped.Stats().Started)
	}
	only := direct("b.example", 0).Candidate()
	only.Via = "dial 100.64.0.1"
	res, err = route.Race(context.Background(), []route.Candidate[*routetest.Channel]{only}, route.Policy{Memory: route.NewMemory(), Peer: peer})
	wantWinner(t, res, err, "b.example")
	res.Channel.Close()
	if res.Attempts[0].Via != "dial 100.64.0.1" {
		t.Fatalf("attempt %+v", res.Attempts[0])
	}
}
