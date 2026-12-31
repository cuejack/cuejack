package harness

import (
	"context"
	"encoding/json"
	"io"
)

// Call is one MCP tools/call as a binder sees it: the client's request
// metadata and the tool's arguments.
type Call struct {
	Arguments json.RawMessage
	Meta      json.RawMessage
}

// A Binder names the originator of one tools/call from the client's request
// metadata or a field the client's host wrote into the arguments, and returns
// the arguments the tool decodes, without any field the binder consumed. The
// name is same-account routing metadata, never authority: the agent socket's
// role is the only authority a call carries. A call it cannot bind fails with a
// *BindError.
type Binder interface {
	Bind(ctx context.Context, c Call) (originator string, arguments json.RawMessage, err error)
}

// A PushChecker is a binder whose originators take pushed notices.
// PushDelivery says plainly why pushes cannot reach the caller's session
// now, and what to do, or "" when they can.
type PushChecker interface {
	PushDelivery(ctx context.Context, originator string) string
}

// BindError refuses a call the binder cannot bind. Invalid marks malformed
// arguments; otherwise the caller is not bound. Message is shown to the
// agent.
type BindError struct {
	Invalid bool
	Message string
}

func (e *BindError) Error() string { return e.Message }

// Binding is an attached plugin whose sessions' MCP calls it binds itself
// (`cuejack mcp --client NAME` in the harness's configuration).
type Binding interface {
	Plugin
	Binder(o BindOptions) (Binder, error)
	// TakesHome reports whether the binder takes a harness home
	// (BindOptions.Home); a home given to another binding is refused.
	TakesHome() bool
}

// BindOptions are what a binder may use: the MCP server's environment and
// the agent socket's calls.
type BindOptions struct {
	// Home is the harness home the server was configured with; empty
	// when not given. Only a binding that TakesHome gets one.
	Home   string
	Getenv func(string) string
	// Log receives failures that do not fail the call (the server's
	// stderr).
	Log io.Writer
	// Register reports an originator's delivery address.
	Register func(ctx context.Context, originator string, address json.RawMessage) error
	// Join puts the session on the agent roster; nil joins nothing (an
	// executor's own session is an executor on the roster).
	Join func(ctx context.Context, originator string, address json.RawMessage) error
	// Load is the connection's load, for a Loader's binder; nil for none
	// (an executor's session, a child that said nothing of itself).
	Load LoadLink
	// CallSession takes the session key (`claude:<session id>`) that the
	// harness's integration named for a tool call id: once. named with no
	// session is an id that two sessions named.
	CallSession func(call string) (session string, named bool)
	// Liveness reports whether the waiter that serves the session is live, and
	// why not. A session that continued in another one is an error that names
	// its successor.
	Liveness func(ctx context.Context, session string) (Live, error)
}

// Live is the daemon's liveness answer for one session key.
type Live struct {
	Live   bool
	Reason string
	// Registered: a waiter registered for the session once; not live, it
	// is late or was released, so the harness's integration is installed.
	Registered bool
}

// Continuations is an attached plugin that can find a native continuation: one
// session of its harness went on in a new session id, as Claude Code's agent
// view and /bg do.
type Continuations interface {
	// ContinuedFrom finds the session whose own record says that its
	// conversation continued in child (child's address locates the
	// records). ok is false when no record says so, or more than one does,
	// or the records cannot be read.
	ContinuedFrom(ctx context.Context, child Target) (parent string, ok bool, err error)
}

// SessionEnv is an attached plugin whose harness names the session in the
// environment of the shell commands that the session runs.
type SessionEnv interface {
	Attached
	// SessionEnv is that variable; its value is the session's native id.
	SessionEnv() string
}

// ShellSessions are the session keys that the environment of this shell names.
// They are routing, not authentication. Shells inherit: of more than one,
// nothing says which session runs the command.
func (r *Registry) ShellSessions(getenv func(string) string) []string {
	var keys []string
	for _, name := range r.Names() {
		if p, ok := r.plugins[name].(SessionEnv); ok && getenv(p.SessionEnv()) != "" {
			keys = append(keys, name+":"+getenv(p.SessionEnv()))
		}
	}
	return keys
}
