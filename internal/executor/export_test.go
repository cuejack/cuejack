package executor

import (
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// Compose is the turn text builder, for tests.
var Compose = compose

// Observe is the journal-record converter, for tests.
var Observe = observe

// SetBeforeClaim gives the driver run with opt a hook that runs between a
// cleanup listing and its claim; no other driver sees it.
func SetBeforeClaim(opt *Options, f func(listed task.Workspace)) { opt.beforeClaim = f }

// SetLookedAgain gives the driver run with opt a hook that runs as each
// look at kept branches ends.
func SetLookedAgain(opt *Options, f func(repository string)) { opt.lookedAgain = f }

// SetSetupTimeout gives the driver run with opt a shorter bound of a
// worktree's setup script.
func SetSetupTimeout(opt *Options, d time.Duration) { opt.setupTimeout = d }

// SetSetupStartWait gives the driver run with opt a shorter wait for a
// setup supervisor's ready.
func SetSetupStartWait(opt *Options, d time.Duration) { opt.setupStartWait = d }

// SetStepped gives the driver run with opt a hook that runs as each
// session step starts, so a step counted before a window never started in
// it.
func SetStepped(opt *Options, f func(sessionID string)) { opt.stepped = f }

// SetWaited gives the driver run with opt a hook that runs as a session
// starts to wait after a step, with whether a ledger wake is already
// pending: the step's writes are published before it.
func SetWaited(opt *Options, f func(sessionID string, pending bool)) { opt.waited = f }

// SetAfterTry gives the driver run with opt a hook that runs after each
// automatic delete try ended, before its session is queued again or
// dropped.
func SetAfterTry(opt *Options, f func(sessionID string)) { opt.afterTry = f }

// SetRunning gives the driver run with opt a hook that runs as each
// goroutine that Run waits for starts and ends, with its kind and id.
func SetRunning(opt *Options, f func(kind, id string, started bool)) { opt.running = f }

// SetSleepUnit gives the driver run with opt another unit of the sleep
// setting and period of its check than a minute.
func SetSleepUnit(opt *Options, d time.Duration) { opt.sleepUnit = d }

// AutoPending is the driver's reader of the cleanup state, for tests.
var AutoPending = autoPending

// SetSharedTick sets the shared import's tick.
func SetSharedTick(opt *Options, d time.Duration) { opt.sharedTick = d }
