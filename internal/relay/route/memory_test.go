package route_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
	"github.com/cuejack/cuejack/internal/relay/route/routetest"
)

// cool gives host one failure: streak 1, in cooldown for 5 min.
func cool(t *testing.T, mem *route.Memory, host string) {
	t.Helper()
	if _, err := race(context.Background(), mem, failing(direct(host, 10*time.Millisecond))); err == nil {
		t.Fatal("the failing race gave a channel")
	}
	wantStreak(t, mem, host, 1, route.Cooldown)
}

// A route with a fast handshake and a short life.
func TestFlapKeepsStreak(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		flappy, r := direct("a.example", 20*time.Millisecond), relay(40*time.Millisecond)
		cooldowns := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute}
		for i, cooldown := range cooldowns {
			res, err := race(context.Background(), mem, flappy, r)
			wantWinner(t, res, err, "a.example")
			time.Sleep(5 * time.Second)
			res.End(route.EndBroken)
			wantStreak(t, mem, "a.example", i+1, cooldown)

			// In the cooldown the address is not tried while the relay works.
			time.Sleep(cooldown - time.Second)
			started := flappy.Stats().Started
			res, err = race(context.Background(), mem, flappy, r)
			wantWinner(t, res, err, "relay.example")
			wantOutcome(t, res, "a.example", route.NotStarted)
			if flappy.Stats().Started != started {
				t.Fatalf("round %d: the cooled address was dialed", i+1)
			}
			res.End(route.EndBroken)
			wantStreak(t, mem, "a.example", i+1, time.Second-40*time.Millisecond)
			time.Sleep(time.Second)
		}
	})
}

// The owner's End of a short-lived win comes after the next race began.
func TestFlapSeenByNextRace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		flappy, r := direct("a.example", 20*time.Millisecond), relay(40*time.Millisecond)
		first, err := race(context.Background(), mem, flappy, r)
		wantWinner(t, first, err, "a.example")
		time.Sleep(5 * time.Second)
		first.Channel.Close()

		start := time.Now()
		res, err := race(context.Background(), mem, flappy, r)
		wantWinner(t, res, err, "relay.example")
		wantElapsed(t, start, 40*time.Millisecond) // no head start for a cooled address
		wantOutcome(t, res, "a.example", route.NotStarted)
		first.End(route.EndChosen)
		first.End(route.EndBroken)
		wantStreak(t, mem, "a.example", 1, route.Cooldown-40*time.Millisecond)
	})
}

func TestCooldownRelayFirst(t *testing.T) {
	cases := []struct {
		name    string
		relay   *routetest.Fault
		other   *routetest.Fault
		winner  string
		after   time.Duration
		cooledA route.Outcome
	}{
		{"the relay works", relay(50 * time.Millisecond), nil, "relay.example", 50 * time.Millisecond, route.NotStarted},
		{"the relay failed", failing(relay(50 * time.Millisecond)), nil, "a.example", 60 * time.Millisecond, route.Won},
		{"no relay", nil, nil, "a.example", 10 * time.Millisecond, route.Won},
		// Another address that is not cooled keeps its head start.
		{"with a ready address", relay(400 * time.Millisecond), direct("b.example", time.Second), "relay.example",
			route.HeadStart + 400*time.Millisecond, route.NotStarted},
		{"with a ready address, the relay failed", failing(relay(50 * time.Millisecond)), direct("b.example", time.Second), "a.example",
			route.HeadStart + 60*time.Millisecond, route.Won},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mem := route.NewMemory()
				cool(t, mem, "a.example")
				faults := []*routetest.Fault{direct("a.example", 10*time.Millisecond)}
				if c.other != nil {
					faults = append(faults, c.other)
				}
				if c.relay != nil {
					faults = append(faults, c.relay)
				}
				start := time.Now()
				res, err := race(context.Background(), mem, faults...)
				wantWinner(t, res, err, c.winner)
				wantElapsed(t, start, c.after)
				if got := outcome(t, res, "a.example"); got != c.cooledA {
					t.Fatalf("the cooled address: %s, want %s", got, c.cooledA)
				}
				if !res.Attempts[0].Cooled {
					t.Fatal("the attempt does not say it was cooled")
				}
				if confirmed, open := installed(faults...); confirmed != 1 || open != 1 {
					t.Fatalf("%d channels installed, %d open", confirmed, open)
				}
			})
		})
	}
	t.Run("a failure in the cooldown changes nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			cool(t, mem, "a.example")
			if _, err := race(context.Background(), mem, failing(direct("a.example", 10*time.Millisecond))); err == nil {
				t.Fatal("a channel")
			}
			wantStreak(t, mem, "a.example", 1, route.Cooldown-10*time.Millisecond)
		})
	})
	t.Run("after the cooldown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			cool(t, mem, "a.example")
			time.Sleep(route.Cooldown)
			a := direct("a.example", 10*time.Millisecond)
			res, err := race(context.Background(), mem, a, relay(5*time.Millisecond))
			wantWinner(t, res, err, "a.example") // it has its head start again
			if res.Attempts[0].Cooled {
				t.Fatal("still cooled")
			}
		})
	})
}

func TestLostRaceIsNeutral(t *testing.T) {
	neutral := func(t *testing.T, mem *route.Memory, hosts ...string) {
		t.Helper()
		for _, h := range hosts {
			wantStreak(t, mem, h, 0, 0)
		}
		// No address is cooled: the relay waits for the head start.
		var faults []*routetest.Fault
		for _, h := range hosts {
			faults = append(faults, direct(h, routetest.Hang))
		}
		start := time.Now()
		res, err := race(context.Background(), mem, append(faults, relay(0))...)
		wantWinner(t, res, err, "relay.example")
		wantElapsed(t, start, route.HeadStart)
	}
	t.Run("verified, lost the claim", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			a, b := direct("a.example", time.Second), direct("b.example", time.Second)
			res, err := race(context.Background(), mem, a, b)
			if err != nil {
				t.Fatal(err)
			}
			lost := 0
			for _, at := range res.Attempts {
				if at.Outcome == route.Lost {
					lost++
					if at.RTT != time.Second {
						t.Fatalf("the lost attempt's RTT is %s", at.RTT)
					}
				}
			}
			if lost != 1 {
				t.Fatalf("%d lost attempts, want 1", lost)
			}
			res.Channel.Close()
			time.Sleep(route.Dwell)
			res.End(route.EndBroken)
			neutral(t, mem, "a.example", "b.example")
		})
	})
	t.Run("cancelled by the win", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			res, err := race(context.Background(), mem, direct("a.example", routetest.Hang), direct("b.example", time.Second))
			wantWinner(t, res, err, "b.example")
			wantOutcome(t, res, "a.example", route.Cancelled)
			time.Sleep(route.Dwell)
			res.End(route.EndBroken)
			neutral(t, mem, "a.example", "b.example")
		})
	})
	t.Run("cancelled by the caller", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			a, r := direct("a.example", routetest.Hang), relay(routetest.Hang)
			start := time.Now()
			res, err := race(ctx, mem, a, r)
			if err != context.DeadlineExceeded || res.Channel != nil {
				t.Fatalf("channel %v, error %v; want the caller's deadline", res.Channel, err)
			}
			wantElapsed(t, start, time.Second)
			wantOutcome(t, res, "a.example", route.Cancelled)
			wantOutcome(t, res, "relay.example", route.Cancelled)
			if a.Stats().Ended != 1 || r.Stats().Ended != 1 {
				t.Fatal("an attempt was left")
			}
			neutral(t, mem, "a.example")
		})
	})
}

func TestDwellClearsStreak(t *testing.T) {
	for _, life := range []time.Duration{route.Dwell, route.Dwell - time.Second} {
		for _, cause := range []route.EndCause{route.EndBroken, route.EndChosen} {
			t.Run(fmt.Sprint("lived ", life, ", ", cause), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					mem := route.NewMemory()
					cool(t, mem, "a.example")
					time.Sleep(route.Cooldown)
					res, err := race(context.Background(), mem, direct("a.example", 10*time.Millisecond), relay(routetest.Hang))
					wantWinner(t, res, err, "a.example")
					wantStreak(t, mem, "a.example", 1, 0) // the win cleared nothing
					time.Sleep(life)
					wantStreak(t, mem, "a.example", 1, 0) // nor does time alone
					res.End(cause)
					switch {
					case life >= route.Dwell:
						wantStreak(t, mem, "a.example", 0, 0)
					case cause == route.EndBroken:
						wantStreak(t, mem, "a.example", 2, 10*time.Minute)
					default:
						wantStreak(t, mem, "a.example", 1, 0)
					}
				})
			})
		}
	}
}

// A direct channel that won and that its owner chose to end before the
// dwell (an idle close, a local close).
func TestChosenEndIsNeutral(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		d, r := direct("a.example", 20*time.Millisecond), relay(40*time.Millisecond)
		for i := range 3 {
			res, err := race(context.Background(), mem, d, r)
			wantWinner(t, res, err, "a.example")
			if res.Attempts[0].Cooled {
				t.Fatalf("round %d: the address is in cooldown after a chosen end", i)
			}
			time.Sleep(5 * time.Second)
			res.End(route.EndChosen)
			wantStreak(t, mem, "a.example", 0, 0)
		}
		res, err := race(context.Background(), mem, d, r)
		wantWinner(t, res, err, "a.example")
		time.Sleep(5 * time.Second)
		res.End(route.EndBroken)
		wantStreak(t, mem, "a.example", 1, route.Cooldown)
		res, err = race(context.Background(), mem, d, r)
		wantWinner(t, res, err, "relay.example")
		wantOutcome(t, res, "a.example", route.NotStarted)
		res.End(route.EndChosen)
	})
}

func TestWakeFencesMemory(t *testing.T) {
	t.Run("clears the cooldowns", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			cool(t, mem, "a.example")
			mem.Reset()
			wantStreak(t, mem, "a.example", 0, 0)
			res, err := race(context.Background(), mem, direct("a.example", 10*time.Millisecond), relay(0))
			wantWinner(t, res, err, "a.example")
			if res.Attempts[0].Cooled {
				t.Fatal("cooled after the wake")
			}
		})
	})
	t.Run("drops a race's failure", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			done := make(chan error)
			go func() {
				_, err := race(context.Background(), mem, failing(direct("a.example", time.Second)))
				done <- err
			}()
			time.Sleep(500 * time.Millisecond)
			mem.Reset()
			if err := <-done; err == nil {
				t.Fatal("a channel")
			}
			wantStreak(t, mem, "a.example", 0, 0)
		})
	})
	t.Run("drops a channel's end", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			res, err := race(context.Background(), mem, direct("a.example", 10*time.Millisecond))
			wantWinner(t, res, err, "a.example")
			time.Sleep(time.Second)
			mem.Reset()
			time.Sleep(time.Second)
			res.End(route.EndBroken) // died at 2 s, but before a wake: not this epoch's failure
			wantStreak(t, mem, "a.example", 0, 0)
			// The next race does not count it either.
			res, err = race(context.Background(), mem, direct("a.example", 10*time.Millisecond), relay(0))
			wantWinner(t, res, err, "a.example")
		})
	})
	t.Run("drops a win from before it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem := route.NewMemory()
			var res result
			done := make(chan struct{})
			go func() {
				defer close(done)
				res, _ = race(context.Background(), mem, direct("a.example", time.Second))
			}()
			time.Sleep(500 * time.Millisecond)
			mem.Reset()
			<-done
			if res.Channel == nil {
				t.Fatal("no channel") // the wake does not take a race's channel
			}
			time.Sleep(time.Second)
			res.End(route.EndBroken)
			wantStreak(t, mem, "a.example", 0, 0)
		})
	})
}

func TestMemoryBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		n := 0
		for mem.Addresses(peer) < route.MaxAddresses {
			var faults []*routetest.Fault
			for range route.MaxDirect {
				faults = append(faults, failing(direct(fmt.Sprintf("h%d.example", n), time.Millisecond)))
				n++
			}
			race(context.Background(), mem, faults...)
			if n > 10*route.MaxAddresses {
				t.Fatal("the memory does not fill")
			}
		}
		for range 4 {
			var faults []*routetest.Fault
			for range route.MaxDirect {
				faults = append(faults, failing(direct(fmt.Sprintf("h%d.example", n), time.Millisecond)))
				n++
			}
			race(context.Background(), mem, faults...)
		}
		if got := mem.Addresses(peer); got != route.MaxAddresses {
			t.Fatalf("%d addresses kept, want the bound %d", got, route.MaxAddresses)
		}
		wantStreak(t, mem, fmt.Sprintf("h%d.example", n-1), 1, route.Cooldown) // the newest stay
		wantStreak(t, mem, "h0.example", 0, 0)

		time.Sleep(route.Cooldown)
		race(context.Background(), mem, failing(direct("only.example", time.Millisecond)))
		if got := mem.Addresses(peer); got != 1 {
			t.Fatalf("%d addresses kept after the cooldowns ended, want 1", got)
		}
	})
}

func TestChannelSettledOnce(t *testing.T) {
	type want struct {
		streak   int
		cooldown time.Duration
	}
	for _, life := range []time.Duration{5 * time.Second, route.Dwell} {
		// The address had one failure. Then a channel lived `life`, and
		// the next channel on it died at 5 s. The young first channel is
		// the second failure; the next one died in that failure's
		// cooldown and changes nothing.
		expect := want{2, 10*time.Minute - 5*time.Second}
		if life >= route.Dwell {
			expect = want{1, route.Cooldown}
		}
		for _, order := range []string{"End, then the next race", "the next race, then End", "no End", "End twice, then once more late"} {
			t.Run(fmt.Sprintf("lived %s/%s", life, order), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					mem := route.NewMemory()
					cool(t, mem, "a.example")
					time.Sleep(route.Cooldown)
					a := direct("a.example", 0)
					old, err := race(context.Background(), mem, a)
					wantWinner(t, old, err, "a.example")
					time.Sleep(life)
					ended := order == "End, then the next race" || order == "End twice, then once more late"
					if ended {
						old.End(route.EndBroken)
					}
					if order == "End twice, then once more late" {
						old.End(route.EndBroken)
					}
					// A cooled address with no relay is tried at once.
					next, err := race(context.Background(), mem, a)
					wantWinner(t, next, err, "a.example")
					if old.Channel.Usable() == ended || !next.Channel.Usable() {
						t.Fatalf("after the next race: the old channel usable %v, the new one %v; only End closes", old.Channel.Usable(), next.Channel.Usable())
					}
					if order != "no End" {
						old.End(route.EndBroken)
					}
					if !next.Channel.Usable() {
						t.Fatal("a late End closed the new channel")
					}
					time.Sleep(5 * time.Second)
					next.End(route.EndBroken)
					wantStreak(t, mem, "a.example", expect.streak, expect.cooldown)
					// A channel without End stays open: it is its owner's.
					if got := old.Channel.Usable(); got != (order == "no End") {
						t.Fatalf("at the end the old channel is usable: %v", got)
					}
				})
			})
		}
	}
	// With a wake (Reset) in every place: the old channel lived 5 s, the
	// next one 5 s. A channel installed before the wake counts nothing;
	// the wake also cleared the first failure.
	orders := map[string]want{
		"Reset, End, race": {1, route.Cooldown},
		"Reset, race, End": {1, route.Cooldown},
		"End, Reset, race": {1, route.Cooldown},
		"race, Reset, End": {0, 0},
		"race, End, Reset": {0, 0},
		"End, race, Reset": {0, 0},
	}
	for order, expect := range orders {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mem := route.NewMemory()
				cool(t, mem, "a.example")
				time.Sleep(route.Cooldown)
				a := direct("a.example", 0)
				old, err := race(context.Background(), mem, a)
				wantWinner(t, old, err, "a.example")
				time.Sleep(5 * time.Second)
				var next result
				for _, step := range strings.Split(order, ", ") {
					switch step {
					case "Reset":
						mem.Reset()
					case "End":
						old.End(route.EndBroken)
					case "race":
						next, err = race(context.Background(), mem, a)
						wantWinner(t, next, err, "a.example")
					}
				}
				old.End(route.EndBroken)
				time.Sleep(5 * time.Second)
				next.End(route.EndBroken)
				next.End(route.EndBroken)
				wantStreak(t, mem, "a.example", expect.streak, expect.cooldown)
				if s := a.Stats(); s.Open != 0 {
					t.Fatalf("channels at the end: %+v", s)
				}
			})
		})
	}
}

// Four addresses whose first three are cooled.
func TestRacePicksPastCooled(t *testing.T) {
	names := []string{"a.example", "b.example", "c.example", "d.example"}
	setup := func(t *testing.T) (*route.Memory, []*routetest.Fault) {
		mem := route.NewMemory()
		var faults []*routetest.Fault
		for _, n := range names[:3] {
			cool(t, mem, n)
			faults = append(faults, direct(n, 10*time.Millisecond))
		}
		return mem, faults
	}
	t.Run("the fourth wins", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem, faults := setup(t)
			d := direct("d.example", 20*time.Millisecond)
			rel := relay(50 * time.Millisecond)
			faults = append(faults, d, rel)
			start := time.Now()
			res, err := race(context.Background(), mem, faults...)
			wantWinner(t, res, err, "d.example")
			wantElapsed(t, start, 20*time.Millisecond)
			if res.Kind != route.KindDirect || len(res.Attempts) != 4 {
				t.Fatalf("kind %s, %d attempts: %+v", res.Kind, len(res.Attempts), res.Attempts)
			}
			for _, n := range names[:2] {
				wantOutcome(t, res, n, route.NotStarted)
			}
			for _, a := range res.Attempts {
				if a.Host == "c.example" {
					t.Fatal("a third cooled address took a fourth direct place")
				}
				if a.Kind == route.KindDirect && a.Cooled != (a.Host != "d.example") {
					t.Fatalf("cooled flag of %s: %v", a.Host, a.Cooled)
				}
			}
			if s := rel.Stats(); s.Started != 0 {
				t.Fatal("the relay started inside the head start of an address that is not cooled")
			}
			for _, f := range faults[:3] {
				if f.Stats().Started != 0 {
					t.Fatalf("the cooled address %s started", f.Host)
				}
			}
		})
	})
	t.Run("the bound holds", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			mem, faults := setup(t)
			faults[0].Err = errors.New("still stale")
			faults = append(faults, failing(direct("d.example", 20*time.Millisecond)), failing(relay(50*time.Millisecond)))
			res, err := race(context.Background(), mem, faults...)
			wantWinner(t, res, err, "b.example")
			started := 0
			for _, f := range faults[:4] {
				started += f.Stats().Started
			}
			if started != route.MaxDirect || faults[2].Stats().Started != 0 || len(res.Attempts) != 4 {
				t.Fatalf("%d direct attempts started, c started %d, %d attempts", started, faults[2].Stats().Started, len(res.Attempts))
			}
		})
	})
}

func TestEndSaysWhatTheMemoryDid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		d, r := direct("a.example", 20*time.Millisecond), relay(40*time.Millisecond)
		want := func(got, want route.Settled) {
			t.Helper()
			if got != want {
				t.Fatalf("settled %+v (%s), want %+v", got, got, want)
			}
		}
		res, err := race(context.Background(), mem, d, r)
		wantWinner(t, res, err, "a.example")
		time.Sleep(5 * time.Second)
		want(res.End(route.EndChosen), route.Settled{Outcome: route.SettleNeutral, Cause: route.EndChosen})
		want(res.End(route.EndBroken), route.Settled{Outcome: route.SettleNeutral, Cause: route.EndChosen}) // a repeat changes nothing

		res, _ = race(context.Background(), mem, d, r)
		time.Sleep(5 * time.Second)
		got := res.End(route.EndBroken)
		want(got, route.Settled{Outcome: route.SettleFailure, Cause: route.EndBroken, Streak: 1, Cooldown: route.Cooldown})
		if s := got.String(); s != "failure, streak 1, cooldown 5m0s" {
			t.Fatalf("line %q", s)
		}

		res, _ = race(context.Background(), mem, d, r)
		want(res.End(route.EndBroken), route.Settled{Outcome: route.SettleNotKept, Cause: route.EndBroken})

		time.Sleep(route.Cooldown)
		first, _ := race(context.Background(), mem, d, r)
		wantWinner(t, first, nil, "a.example")
		time.Sleep(route.Dwell)
		next, _ := race(context.Background(), mem, d, r)
		got = first.End(route.EndChosen)
		want(got, route.Settled{Outcome: route.SettleSuccess, Cause: route.EndBroken, AtRace: true})
		if s := got.String(); s != "success (at the next race)" {
			t.Fatalf("line %q", s)
		}
		next.End(route.EndChosen)
	})
}

func TestUpgradeBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		if mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("an upgrade without a channel")
		}
		// A race of the relay alone: a fresh owner knew no address.
		res, err := race(context.Background(), mem, relay(10*time.Millisecond))
		wantWinner(t, res, err, "relay.example")
		if mem.Upgrade(peer, nil) {
			t.Fatal("an upgrade without a direct host")
		}
		if !mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("a host learned after the race gives no upgrade")
		}

		// The host was a candidate and failed: cooled for 5 min.
		res, err = race(context.Background(), mem, failing(direct("a.example", 10*time.Millisecond)), relay(10*time.Millisecond))
		wantWinner(t, res, err, "relay.example")
		if mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("a cooled host gives an upgrade")
		}
		if !mem.Upgrade(peer, []string{"a.example", "b.example"}) {
			t.Fatal("a new host beside a cooled one gives no upgrade")
		}
		time.Sleep(route.Cooldown)
		if !mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("no upgrade at the cooldown's end")
		}

		// A host that lost to the relay without a failure (neutral): not
		// cooled, so the bound is the race's age.
		res, err = race(context.Background(), mem, direct("a.example", routetest.Hang), relay(0))
		wantWinner(t, res, err, "relay.example")
		wantOutcome(t, res, "a.example", route.Cancelled)
		if mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("an upgrade at once after a neutral loss")
		}
		time.Sleep(route.Cooldown - time.Second)
		if mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("an upgrade before the bound")
		}
		time.Sleep(time.Second)
		if !mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("no upgrade at the bound")
		}

		// A wake: at once.
		res, err = race(context.Background(), mem, direct("a.example", routetest.Hang), relay(0))
		wantWinner(t, res, err, "relay.example")
		mem.Reset()
		if !mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("no upgrade after a reset")
		}

		// A direct channel gives way to nothing.
		res, err = race(context.Background(), mem, direct("a.example", 10*time.Millisecond), relay(time.Second))
		wantWinner(t, res, err, "a.example")
		time.Sleep(route.Cooldown)
		if mem.Upgrade(peer, []string{"a.example", "b.example"}) {
			t.Fatal("an upgrade of a direct channel")
		}
	})
}

// On the fake clock: two black-holed hosts that alternate as the owner's
// only host.
func TestUpgradeAlternatingHosts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		races := 0
		for i := range 40 {
			host := []string{"a.example", "b.example"}[i%2]
			if i > 0 && !mem.Upgrade(peer, []string{host}) {
				time.Sleep(time.Second)
				continue
			}
			res, err := race(context.Background(), mem, direct(host, routetest.Hang), relay(0))
			wantWinner(t, res, err, "relay.example")
			wantOutcome(t, res, host, route.Cancelled)
			res.Channel.Close()
			races++
			time.Sleep(time.Second)
		}
		if races != 2 {
			t.Fatalf("%d races in 40 s of alternation, want 2", races)
		}
		wantStreak(t, mem, "a.example", 0, 0)
		time.Sleep(route.Cooldown)
		if !mem.Upgrade(peer, []string{"a.example"}) || !mem.Upgrade(peer, []string{"b.example"}) {
			t.Fatal("no try after Cooldown")
		}
		if mem.Upgrade(peer, []string{"a.example", "b.example"}) {
			t.Fatal("a second try in the same Cooldown")
		}
	})
}

// A peer that is away is raced once a second, and its
// relay fails.
func TestAwayPeerKeepsCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		start := time.Now()
		for range 60 {
			res, err := race(context.Background(), mem, failing(direct("a.example", 0)), failing(relay(0)))
			if err == nil || outcome(t, res, "a.example") != route.Failed {
				t.Fatalf("a race to a peer that is away: %+v %v", res.Attempts, err)
			}
			time.Sleep(time.Second)
		}
		wantStreak(t, mem, "a.example", 1, route.Cooldown-time.Since(start))
		// The peer is back before the cooldown's end: the relay carries it.
		a, r := direct("a.example", 10*time.Millisecond), relay(20*time.Millisecond)
		res, err := race(context.Background(), mem, a, r)
		wantWinner(t, res, err, "relay.example")
		// The upgrade comes 5 min after that race, the address's last
		// candidacy, not 30 min after the last failure.
		time.Sleep(route.Cooldown - time.Second)
		if mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("an upgrade sooner than 5 min after the last candidacy")
		}
		time.Sleep(time.Second)
		if !mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("no upgrade 5 min after the peer came back")
		}
		res, err = race(context.Background(), mem, a, r)
		wantWinner(t, res, err, "a.example")
		// A young broken end after the cooldown is the second failure.
		res.End(route.EndBroken)
		wantStreak(t, mem, "a.example", 2, 10*time.Minute)
	})
}
