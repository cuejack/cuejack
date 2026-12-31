package harness

import (
	"encoding/json"
	"time"
)

// The session's own background work.
// A hosted plugin that can read it from its adapter's frames is a Waker. The
// host journals what its reader derives as one neutral record; the plugin
// alone knows the harness's messages.

// Waker is a hosted plugin whose adapter reports the session's pending
// background work or the cycles the session starts by itself.
type Waker interface {
	// SessionMeta is the `_meta` of session/new, session/resume and
	// session/load for launch l: it asks the adapter for the frames the
	// reader needs and, for a LeavesOut plugin that applies its list there,
	// carries l.LeaveOut; nil when none is needed. be is the session's
	// bridge, which a plugin whose BridgeInSession is false may attach
	// here (Claude); nil for a run without a bridge.
	SessionMeta(l Launch, be *BridgeEnv) json.RawMessage
	// WakeReader returns a reader for one adapter process. Its harness
	// state starts empty with that process.
	WakeReader() WakeReader
	// AnnouncesSelfStarts reports whether every cycle the session starts
	// by itself comes after a wake its reader gives. Only such a session
	// may sleep while idle (host-sleep.md): a sleep never interrupts work
	// the agent started on its own.
	AnnouncesSelfStarts() bool
}

// WakeReader folds an adapter's notifications into Wakes.
type WakeReader interface {
	// Notify folds one notification (its method and params) the host
	// received at now, outside any history replay, and reports whether
	// Wakes changed. The result never depends on the order of the
	// harness's messages about one change.
	Notify(method string, params json.RawMessage, now time.Time) bool
	Wakes() Wakes
}

// Cycle edges.
const (
	CycleRunning = "running"
	CycleIdle    = "idle"
)

// Wake kinds.
const (
	WakeShell    = "shell"
	WakeMonitor  = "monitor"
	WakeAgent    = "agent"
	WakeWorkflow = "workflow"
	WakeTask     = "task" // a background task of another or unknown type
	WakeWakeup   = "wakeup"
)

// Wakes is the session's state as its harness reports it: the records
// that it will be woken (the set, as a level) and its last cycle edge.
type Wakes struct {
	Wakes []Wake `json:"wakes,omitempty"`
	// Cycle is the last edge the harness reported (CycleRunning or
	// CycleIdle), at CycleAt; "" before the first.
	Cycle   string    `json:"cycle,omitempty"`
	CycleAt time.Time `json:"cycleAt,omitzero"`
	// Omitted counts the wakes left out: by the host's journal bound, or
	// cut by a reader's bound with their end unknown. While it is not zero
	// the session's background work is never none.
	Omitted int `json:"omitted,omitempty"`
}

// Wake is one record that the session will be woken.
type Wake struct {
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
	// Since is when the host first saw it; Due is the end the agent
	// declared (zero when none).
	Since time.Time `json:"since"`
	Due   time.Time `json:"due,omitzero"`
	// Ended: the work ended and the session is still owed its
	// notification, or the idle that follows it.
	Ended bool `json:"ended,omitempty"`
}

// Zero reports whether w holds no wake, none left out and no cycle edge.
func (w Wakes) Zero() bool { return len(w.Wakes) == 0 && w.Omitted == 0 && w.Cycle == "" }

// ComesBack is a hosted plugin that declares whether its session starts
// work again by itself when background work it left at a turn's end
// ends.
type ComesBack interface {
	// ComesBackAfterBackground is the declared value and its evidence.
	ComesBackAfterBackground() (bool, string)
}
