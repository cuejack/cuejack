package connector

import (
	"context"
	"fmt"
	"io"
	"time"
)

// The Mac's wake and network watch: a wake from sleep or a
// change of the default route fires a wake, so the sockets of this
// process ping the relay and the keepers redial at once instead of
// waiting for their pings and backoff.

const (
	// clockTick is how often the wake watch reads the clocks; a wall
	// clock that moved more than wakeGap beyond the monotonic clock
	// (which stops while the machine sleeps) is a wake.
	clockTick = 5 * time.Second
	wakeGap   = 5 * time.Second
	// settle merges events that come together into one wake.
	settle = 500 * time.Millisecond
	// coalesce is how long the network watch collects routing messages
	// before it reads the default routes once.
	coalesce = time.Second
)

// An event is a cause of a wake.
type event struct {
	kind wakeKind
	why  string
}

// Watch fires a wake after a wake from sleep or a change of the default
// route until ctx ends, and logs each.
func Watch(ctx context.Context, log io.Writer) {
	events := make(chan event, 1)
	start := time.Now()
	read := func() (time.Time, time.Duration) { n := time.Now(); return n.Round(0), n.Sub(start) }
	tick := time.NewTicker(clockTick)
	defer tick.Stop()
	go watchClock(ctx, read, tick.C, events)
	go func() {
		if err := watchNetwork(ctx, events); err != nil && ctx.Err() == nil {
			fmt.Fprintf(log, "relay: cannot watch network changes: %v\n", err)
		}
	}()
	relayWakes(ctx, events, settle, log)
}

// relayWakes fires one wake for each burst of events that settles, of
// the strongest kind in it.
func relayWakes(ctx context.Context, events <-chan event, settle time.Duration, log io.Writer) {
	var due <-chan time.Time
	var top event
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			if e.kind > top.kind {
				top = e
			}
			due = time.After(settle)
		case <-due:
			fmt.Fprintf(log, "relay: %s; checking the relay connections\n", top.why)
			fire(top.kind)
			due, top = nil, event{}
		}
	}
}

// watchClock sends a wake event when, between two ticks, the wall clock
// moved more than wakeGap beyond the monotonic one. read gives the wall
// time (without its monotonic reading) and the monotonic time.
func watchClock(ctx context.Context, read func() (time.Time, time.Duration), tick <-chan time.Time, events chan<- event) {
	wall, mono := read()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		w, m := read()
		if w.Sub(wall)-(m-mono) > wakeGap {
			notify(ctx, events, event{wakeSleep, "the Mac woke from sleep"})
		}
		wall, mono = w, m
	}
}

// notify sends e unless ctx ends first; relayWakes always reads, so a
// stronger event never drops behind a weaker one.
func notify(ctx context.Context, events chan<- event, e event) {
	select {
	case events <- e:
	case <-ctx.Done():
	}
}
