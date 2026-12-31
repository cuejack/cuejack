package connector

import "time"

// Bounds of the keepers' dials.
const (
	baseDelay = time.Second
	maxDelay  = 60 * time.Second
	// healthyAfter is how long a socket stays open before it counts as a
	// success; one that ends earlier is a failure.
	healthyAfter = 60 * time.Second
	// maxRetryAfter caps a relay's Retry-After.
	maxRetryAfter = 15 * time.Minute
)

// delay is the wait before the n-th dial in a row: baseDelay doubling to
// maxDelay, times 0.5 + jitter (jitter in [0, 1)).
func delay(n int, jitter float64) time.Duration {
	d := maxDelay
	if n <= 7 {
		d = min(maxDelay, baseDelay<<(n-1))
	}
	return time.Duration(float64(d) * (0.5 + jitter))
}
