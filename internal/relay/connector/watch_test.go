package connector

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestWatchClockWake(t *testing.T) {
	wall, mono := time.Unix(1e9, 0), time.Duration(0)
	reads := make(chan struct{}, 1)
	read := func() (time.Time, time.Duration) { w, m := wall, mono; reads <- struct{}{}; return w, m }
	tick := make(chan time.Time)
	events := make(chan event, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchClock(ctx, read, tick, events)
	<-reads
	step := func(w, m time.Duration) {
		wall, mono = wall.Add(w), mono+m
		tick <- time.Time{}
		<-reads
	}
	step(5*time.Second, 5*time.Second)
	step(9*time.Second, 5*time.Second) // 4 s beyond: not a wake
	select {
	case e := <-events:
		t.Fatalf("an ordinary tick was a wake: %v", e)
	case <-time.After(20 * time.Millisecond):
	}
	step(time.Hour, 5*time.Second) // the machine slept
	select {
	case e := <-events:
		if e != (event{wakeSleep, "the Mac woke from sleep"}) {
			t.Fatalf("event %v", e)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no wake after the clocks parted")
	}
}

func TestRelayWakesSettle(t *testing.T) {
	events := make(chan event)
	log := &lockedBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go relayWakes(ctx, events, time.Second, log) // the burst comes well within it
	first := wakeAt()
	events <- event{wakeNetwork, "the default route changed"}
	events <- event{wakeSleep, "the Mac woke from sleep"}
	events <- event{wakeNetwork, "the default route changed"}
	select {
	case <-first.c:
	case <-time.After(20 * time.Second):
		t.Fatal("no wake")
	}
	if kind := first.take(); kind != wakeSleep {
		t.Fatalf("wake kind %d, want the sleep wake", kind)
	}
	select {
	case <-first.c:
		t.Fatal("the burst woke twice")
	case <-time.After(150 * time.Millisecond):
	}
	if got := strings.Count(log.String(), "relay: the Mac woke from sleep; checking the relay connections\n"); got != 1 {
		t.Fatalf("log:\n%s", log)
	}
}
