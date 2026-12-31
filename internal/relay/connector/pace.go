package connector

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

// A player socket paces its writes below the relay's budget.
const (
	paceRate  = relay.PlayerRate * 9 / 10
	paceBurst = relay.PlayerBurst * 9 / 10
)

// pacer is a token bucket that waits for a token instead of refusing.
type pacer struct {
	rate, burst float64
	now         func() time.Time
	after       func(time.Duration) <-chan time.Time

	mu     sync.Mutex
	tokens float64
	at     time.Time
}

func newPacer(rate, burst float64) *pacer {
	return &pacer{rate: rate, burst: burst, now: time.Now, after: time.After, tokens: burst, at: time.Now()}
}

// wait takes one token. It returns at once while the bucket has one,
// and otherwise waits for the refill or for ctx to end.
func (p *pacer) wait(ctx context.Context) error {
	for {
		p.mu.Lock()
		now := p.now()
		p.tokens = min(p.burst, p.tokens+max(0, now.Sub(p.at).Seconds())*p.rate)
		p.at = now
		if p.tokens >= 1 {
			p.tokens--
			p.mu.Unlock()
			return nil
		}
		// Rounded up, so the wait always refills the whole token.
		need := time.Duration(math.Ceil((1 - p.tokens) / p.rate * float64(time.Second)))
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.after(need):
		}
	}
}
