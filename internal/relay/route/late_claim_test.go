package route_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
)

// An upgrade's race whose direct claimant fails its confirmation after
// the relay verified still gives the relay (the upgrade backoff changes
// no claim).
func TestLateDirectClaimFailureLeavesRelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mem := route.NewMemory()
		old, err := race(context.Background(), mem, relay(time.Millisecond))
		wantWinner(t, old, err, "relay.example")
		if !mem.Upgrade(peer, []string{"a.example"}) {
			t.Fatal("upgrade did not start")
		}
		defer old.End(route.EndChosen)
		bad := direct("a.example", 3*time.Second)
		bad.Transit = 100 * time.Millisecond
		bad.TransitErr = errors.New("write confirmation: broken pipe")
		ok := relay(time.Second)
		res, err := race(context.Background(), mem, bad, ok)
		t.Logf("route = %v, attempts = %+v, relay = %+v", err, res.Attempts, ok.Stats())
		wantWinner(t, res, err, "relay.example")
		res.End(route.EndChosen)
	})
}
