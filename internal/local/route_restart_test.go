package local_test

import (
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/relay/route"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// retarget points the gate at a new listener (b restarted on a new port).
func (g *gate) retarget(target string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.target = target
}

// restartB stops b, leaves it away for away, and starts it again on its
// state directory. The gate still points at the listener that is gone.
func (r *routeRig) restartB(away time.Duration) {
	r.t.Helper()
	if err := r.b.stop(); err != nil {
		r.t.Logf("stop b: %v", err)
	}
	time.Sleep(away)
	r.b = startDirectWith(r.t, directConfig{dir: r.b.dir, relay: r.url, hosts: []string{routeName}, set: func(o *local.Options) {
		o.Config = host.ProfilesConfig(plugins, []host.Profile{routeProfile})
	}})
}

// The paired machine restarts: while b is away, A's
// failures on the cooled direct address do not grow the cooldown, and A
// takes the direct route again with no cut of the relay channel.
func TestDirectAfterPeerRestart(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t)
	r.channel("direct")
	r.restartB(4 * time.Second)
	var m service.ChannelHealth
	testenv.Eventually(t, "a relay channel to the restarted b", 60*time.Second, func() bool {
		m = channelOf(t, r.a, "b")
		return m.Route == "relay" && !m.Connected.IsZero() && m.Ended.IsZero()
	})
	// Only now: b's direct listener can be up before its relay room, and a race
	// with no other winner takes the cooled address.
	r.gate.retarget(strings.TrimPrefix(r.b.url, "http://"))
	away := 0
	for _, l := range r.log.raceLines("b") {
		if strings.Contains(l, "direct "+routeName+" failed (in cooldown)") {
			away++
		}
	}
	if away == 0 && !strings.Contains(r.log.String(), "the failure before this line repeated") {
		t.Fatalf("no race tried the cooled address while b was away:\n%s", strings.Join(r.log.raceLines("b"), "\n"))
	}
	connects := m.Connects
	// Before the cooldown's end the relay channel stays.
	r.advance(route.Cooldown - 10*time.Second)
	time.Sleep(2 * time.Second)
	if m = channelOf(t, r.a, "b"); m.Route != "relay" || m.Connects != connects {
		t.Fatalf("before the cooldown's end: %+v", m)
	}
	r.advance(11 * time.Second)
	testenv.Eventually(t, "the direct channel 5 min after the restart", 30*time.Second, func() bool {
		m = channelOf(t, r.a, "b")
		return m.Route == "direct" && m.Ended.IsZero()
	})
	if m.Connects != connects+1 {
		t.Fatalf("after the cooldown: %d connects, want %d\n%s", m.Connects, connects+1, strings.Join(r.log.raceLines("b"), "\n"))
	}
}
