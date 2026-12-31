package local

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// TestMeasureReconnect is a measurement, not a check: with two daemons
// through devrelay, it cuts every relay socket (B's room socket and A's
// channel to it) and times A's view of B, from the cut to its next good
// read. With MEASURE_RECONNECT_HOLD (a duration) the relay stays cut
// that long (every new socket is cut at once: the host is away), and the
// times count from the end of the hold. It runs only with
// MEASURE_RECONNECT=1 and prints the times.
func TestMeasureReconnect(t *testing.T) {
	pairParallel(t)
	if os.Getenv("MEASURE_RECONNECT") == "" {
		t.Skip("a measurement: set MEASURE_RECONNECT=1")
	}
	ctx := context.Background()
	r := newFedRun(t)
	view := func() service.MachineView {
		st, err := r.a.owner().Status(ctx, service.StatusRequest{})
		if err != nil || len(st.Machines) != 1 {
			return service.MachineView{}
		}
		return st.Machines[0]
	}
	eventually(t, "b's view", func() bool { m := view(); return m.Reachable && m.View != nil })
	hold, _ := time.ParseDuration(os.Getenv("MEASURE_RECONNECT_HOLD"))
	rounds := 8
	if hold > 0 {
		rounds = 5
	}
	var down, up []time.Duration
	for range rounds {
		// Each socket lives past the 60 s that make it healthy, so every
		// cut starts from a fresh backoff.
		time.Sleep(61 * time.Second)
		start := time.Now()
		dropRelay(t)
		for time.Since(start) < hold {
			time.Sleep(10 * time.Millisecond)
			dropRelay(t)
		}
		start = time.Now()
		var sawDown time.Duration
		for time.Since(start) < 2*time.Minute {
			m := view()
			if !m.Reachable && sawDown == 0 {
				sawDown = max(time.Since(start), time.Nanosecond)
			}
			if m.Reachable && sawDown != 0 {
				up = append(up, time.Since(start))
				down = append(down, sawDown)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if sawDown == 0 || len(up) < len(down) || len(down) == 0 {
			t.Fatalf("no drop or no recovery seen (down %v)", sawDown)
		}
	}
	slices.Sort(up)
	t.Logf("cut -> A sees B unreachable: %v", down)
	t.Logf("cut -> A's next good view of B (sorted): %v; median %v, max %v", up, up[len(up)/2], up[len(up)-1])
}
