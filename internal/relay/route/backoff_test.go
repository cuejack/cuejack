package route_test

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
	"github.com/cuejack/cuejack/internal/relay/route/routetest"
)

// relayAgain runs an upgrade's race that the relay wins while hosts'
// direct attempts still connect (a slow network), as main's owner does
// after a true Upgrade, and returns when that race began.
func relayAgain(t *testing.T, mem *route.Memory, hosts ...string) time.Time {
	t.Helper()
	began := time.Now()
	var faults []*routetest.Fault
	for _, h := range hosts {
		faults = append(faults, direct(h, routetest.Hang))
	}
	res, err := race(context.Background(), mem, append(faults, relay(0))...)
	wantWinner(t, res, err, "relay.example")
	res.Channel.Close()
	return began
}

// wantNextUpgrade checks that hosts give no upgrade before wait after
// began and give one at it.
func wantNextUpgrade(t *testing.T, mem *route.Memory, began time.Time, wait time.Duration, hosts ...string) {
	t.Helper()
	time.Sleep(wait - time.Second - time.Since(began))
	if mem.Upgrade(peer, hosts) {
		t.Fatalf("an upgrade before %s", wait)
	}
	time.Sleep(time.Second)
	if !mem.Upgrade(peer, hosts) {
		t.Fatalf("no upgrade at %s", wait)
	}
}

// The upgrade backoff. With a fixed 5 min a Mac would race its relay
// channel to a peer 12 times an hour.
func TestUpgradeBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		res, err := race(context.Background(), mem, relay(0))
		wantWinner(t, res, err, "relay.example")
		if !mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("no upgrade for a new address")
		}
		for _, wait := range []time.Duration{5, 10, 20, 40, 60, 60} {
			began := relayAgain(t, mem, "a.example")
			wantNextUpgrade(t, mem, began, wait*time.Minute, "a.example")
		}
	})
}

// What ends the backoff.
func TestUpgradeBackoffResets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// grow takes the backoff from 5 min (just checked) to 20 min;
		// the next wait would be 40 min.
		grow := func(mem *route.Memory, hosts ...string) {
			t.Helper()
			for _, wait := range []time.Duration{10, 20} {
				began := relayAgain(t, mem, hosts...)
				wantNextUpgrade(t, mem, began, wait*time.Minute, hosts...)
			}
		}
		mem := route.NewMemory()
		res, err := race(context.Background(), mem, relay(0))
		wantWinner(t, res, err, "relay.example")
		mem.Upgrade(peer, []string{"a.example"})
		began := relayAgain(t, mem, "a.example")
		wantNextUpgrade(t, mem, began, 5*time.Minute, "a.example")
		grow(mem, "a.example")

		// A reconnect that no Upgrade asked for: the relay wins, the
		// backoff stays (the wait after the next upgrade is 40 min).
		began = relayAgain(t, mem, "a.example")
		res, err = race(context.Background(), mem, relay(0))
		wantWinner(t, res, err, "relay.example")
		wantNextUpgrade(t, mem, began, 40*time.Minute, "a.example")

		// An address change: b is new, and a waits 5 min again.
		if !mem.Upgrade(peer, []string{"a.example", "b.example"}) {
			t.Fatal("no upgrade for a new address")
		}
		began = relayAgain(t, mem, "a.example", "b.example")
		wantNextUpgrade(t, mem, began, 5*time.Minute, "a.example", "b.example")

		// A direct win.
		grow(mem, "a.example", "b.example")
		began = time.Now()
		res, err = race(context.Background(), mem, direct("a.example", 10*time.Millisecond), direct("b.example", routetest.Hang), relay(time.Second))
		wantWinner(t, res, err, "a.example")
		res.End(route.EndChosen)
		res, err = race(context.Background(), mem, relay(0))
		wantWinner(t, res, err, "relay.example")
		wantNextUpgrade(t, mem, began, 5*time.Minute, "a.example", "b.example")
		began = relayAgain(t, mem, "a.example", "b.example")
		wantNextUpgrade(t, mem, began, 5*time.Minute, "a.example", "b.example")

		// A wake.
		grow(mem, "a.example", "b.example")
		mem.Reset()
		if !mem.Upgrade(peer, []string{"a.example", "b.example"}) {
			t.Fatal("no upgrade after a reset")
		}
		began = relayAgain(t, mem, "a.example", "b.example")
		wantNextUpgrade(t, mem, began, 5*time.Minute, "a.example", "b.example")
	})
}

func TestUpgradeRetiredRelayIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		old, err := race(context.Background(), mem, relay(0))
		wantWinner(t, old, err, "relay.example")
		if !mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("no upgrade")
		}
		res, err := race(context.Background(), mem, failing(direct("a.example", 10*time.Millisecond)), relay(time.Second))
		wantWinner(t, res, err, "relay.example")
		s := old.End(route.EndBroken)
		if s.Cause != route.EndChosen || !s.Upgrade || !s.AtRace || s.Outcome != route.SettleNotKept {
			t.Fatalf("the retired relay: %+v", s)
		}
		if got := s.String(); got != "not kept (relay) (replaced at an upgrade)" {
			t.Fatalf("the retired relay says %q", got)
		}
		// A race that no Upgrade asked for: as before.
		next, err := race(context.Background(), mem, relay(0))
		wantWinner(t, next, err, "relay.example")
		if s := res.End(route.EndChosen); s.Cause != route.EndBroken || s.Upgrade || !strings.Contains(s.String(), "(at the next race)") {
			t.Fatalf("a channel that a reconnect retired: %+v", s)
		}
	})
}
