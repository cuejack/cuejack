package connector

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay/devrelay"
)

// The pace is below the budget that devrelay enforces, which
// is the Worker's (room-limits.json).
func TestPaceBelowTheRelayBudget(t *testing.T) {
	if !(paceRate > 0 && paceRate < devrelay.PlayerRate && paceBurst > 0 && paceBurst < devrelay.PlayerBurst) {
		t.Fatalf("pace %v/s up to %v, relay %v/s up to %v", paceRate, paceBurst, devrelay.PlayerRate, devrelay.PlayerBurst)
	}
}

func TestPacerWaitsOnlyPastTheBurst(t *testing.T) {
	now := time.Unix(0, 0)
	p := newPacer(paceRate, paceBurst)
	p.now, p.at = func() time.Time { return now }, now
	var waits []time.Duration
	p.after = func(d time.Duration) <-chan time.Time {
		waits = append(waits, d)
		now = now.Add(d)
		c := make(chan time.Time, 1)
		c <- now
		return c
	}
	ctx := context.Background()
	for i := range paceBurst {
		if err := p.wait(ctx); err != nil || len(waits) != 0 {
			t.Fatalf("frame %d: %v, waits %v", i, err, waits)
		}
	}
	for range 10 {
		if err := p.wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	frame := time.Second / paceRate
	if len(waits) != 10 {
		t.Fatalf("waits %v", waits)
	}
	for _, w := range waits {
		if w < frame-time.Millisecond || w > frame+time.Millisecond {
			t.Fatalf("waits %v, want each about %v", waits, frame)
		}
	}
	// Quiet for longer than a full refill: the burst is back.
	now = now.Add(time.Duration(paceBurst/paceRate+1) * time.Second)
	waits = nil
	for range paceBurst {
		if err := p.wait(ctx); err != nil || len(waits) != 0 {
			t.Fatalf("after the quiet: %v, waits %v", err, waits)
		}
	}
}

func TestPacerWaitEndsWithItsContext(t *testing.T) {
	p := newPacer(0.001, 1)
	if err := p.wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.wait(ctx) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the wait did not end with its context")
	}
}
