//go:build race

package testenv

import "time"

// raceFactor scales a step bound for -race, which makes the ledger and JSON
// paths 7 (an import of large approvals) to 27 (a fresh ledger's
// migrations) times slower. With other agents testing on the machine, one
// journal page of large approvals took 8.5 s at load 16 and over 20 s at
// load 19; 3 keeps a 20 s bound above twice that.
const raceFactor = 3

// Race reports a -race build.
const Race = true

// Scale returns a bound measured without -race, scaled for -race.
func Scale(d time.Duration) time.Duration { return d * raceFactor }
