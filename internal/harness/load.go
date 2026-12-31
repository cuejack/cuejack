package harness

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

// A Loader is a binding plugin whose MCP child acts as its session's
// driver: the child's relay connection is the session's load. A Loader's
// delivery stays what its Kind says.
type Loader interface {
	Binding
	// UnboundLoad is the name and the status text of a load that is bound
	// to no session yet.
	UnboundLoad() (name, why string)
	// LoadAddress is the session address of the harness home a child
	// serves, where its sessions are enumerated; nil without a home.
	LoadAddress(home string) json.RawMessage
	// ListsLoad reports whether the process that hosts the load is the one
	// whose sessions this request enumerated, all of them, at address: they
	// have their own rows, and what that process says of them is exact.
	ListsLoad(pass *Pass, address json.RawMessage, p LoadProcess) bool
}

// LoadProcess is what an MCP child says of itself when its relay connects:
// its own process and its parent's (the harness process that hosts the
// session), each a pid and its start time as harness.ProcessStart gives
// it, and its working directory, which is the session's. It is display and
// end evidence, never authority.
type LoadProcess struct {
	Pid       int    `json:"pid"`
	Start     string `json:"start,omitempty"`
	Host      int    `json:"host"`
	HostStart string `json:"hostStart,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
}

// HostKey names the hosting process: its pid, with its start when known;
// "" when the pid is unknown. Among open loads the pid alone is enough:
// a host's children end with it, so its pid is not reused while they run.
func (p LoadProcess) HostKey() string {
	if p.Host <= 1 {
		return ""
	}
	return strconv.Itoa(p.Host) + "#" + p.HostStart
}

// A LoadLink is the daemon side of one load, which a Loader's binder uses
// (BindOptions.Load).
type LoadLink interface {
	// Process is what the child said of itself.
	Process() LoadProcess
	// OpenedAt is when the load opened.
	OpenedAt() time.Time
	// Bind binds the load to the session: the session's waiter registers
	// under the load, and the session joins the roster with cwd and the
	// address its plugin reads it at. With delivery, the session's push
	// delivery address is recorded under that registration; a Bind of the
	// same session again retries it until it succeeds. A load binds one
	// session; a Bind with another originator is refused.
	Bind(ctx context.Context, originator, cwd string, address, delivery json.RawMessage) error
	// Report records the session's state under the load's waiter, in the
	// order of the calls, in the background; a newer report replaces one
	// not sent yet. Nothing is recorded before Bind.
	Report(observation json.RawMessage)
}

// A HookObserver is a binder that observes its session's own hooks: each
// hook call, after any handoff it made, so the binder can bind its load
// and report the state the event gives.
type HookObserver interface {
	ObserveHook(ctx context.Context, c Call, h HookEvent)
}

// HookEvent is one hook call as its input gave it. A field the hook's
// entry does not pass is empty; NullTranscript says the entry passed a
// transcript path and Codex gave null (a session without a local
// transcript, such as a helper).
type HookEvent struct {
	Event          string
	TurnID         string
	SessionID      string
	Cwd            string
	Source         string
	ToolName       string
	Transcript     string
	NullTranscript bool
	// Handed says the call handed a digest: at Stop the turn goes on.
	Handed bool
}

// TurnHookCommand is the hidden cuejack command that a TurnHook's harness runs:
// `cuejack __turn-hook --client NAME`.
const TurnHookCommand = "__turn-hook"

// TakeNotices takes one digest of the session's waiting notices for the turn
// that starts, and records it as delivered; "" when none waits.
type TakeNotices func(ctx context.Context, session string) (string, error)

// A TurnHook is an attached plugin whose harness runs a command in a turn, and
// not a tool of Cuejack's MCP server as Codex does. The plugin alone knows the
// hook's form: it always writes an answer that the harness can read.
type TurnHook interface {
	Attached
	RunTurnHook(ctx context.Context, hook HookIO, take TakeNotices) error
}
