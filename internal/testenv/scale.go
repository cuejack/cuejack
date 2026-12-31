//go:build !race

package testenv

import "time"

// Race reports a -race build.
const Race = false

// Scale returns d for a bound measured without -race.
func Scale(d time.Duration) time.Duration { return d }
