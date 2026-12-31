package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A Binder names the originator of one tools/call (harness.Binder). A
// harness plugin's binder (harness.Binding) binds its own sessions' calls;
// Explicit, Joined and Nested are the harness-neutral ones. A
// *harness.BindError it returns fails the call as permission_denied, or
// invalid_argument when it marks the arguments.
type Binder interface {
	Bind(ctx context.Context, c harness.Call) (originator string, arguments json.RawMessage, err error)
}

// Explicit binds every call to one originator id, for generic MCP clients
// configured with `cuejack mcp --originator ID`.
type Explicit string

func (e Explicit) Bind(_ context.Context, c harness.Call) (string, json.RawMessage, error) {
	return string(e), c.Arguments, nil
}

// Checked applies the identity-entry rule to the originator of the
// explicit mode at each call. A harness plugin's binder is not checked: it
// binds its own sessions.
type Checked struct {
	Inner Binder
	Check func(ctx context.Context, originator string) error
}

func (c Checked) Bind(ctx context.Context, call harness.Call) (string, json.RawMessage, error) {
	who, args, err := c.Inner.Bind(ctx, call)
	if err == nil {
		err = c.Check(ctx, who)
	}
	if err != nil {
		return "", nil, err
	}
	return who, args, nil
}

// Nested refuses every call made from inside a Cuejack executor session
// (host.EnvRole) unless the owner's nestedDelegation setting allows it. The
// setting is read per call, so the owner's switch takes effect at once; when
// it cannot be read, the call is refused.
type Nested struct {
	Inner   Binder
	Allowed func(ctx context.Context) (bool, error)
	// Incarnation names the executor session the calls come from (its
	// host incarnation): their work keeps that session's context origin
	// (service-grants.md). Without it every call is refused.
	Incarnation string
}

// Fence returns ctx carrying the executor session of the call, so the
// daemon applies its context's origin to the work it starts.
func (n Nested) Fence(ctx context.Context, _ string) context.Context {
	return service.WithExecutorSession(ctx, n.Incarnation)
}

func (n Nested) Bind(ctx context.Context, c harness.Call) (string, json.RawMessage, error) {
	if _, ok := n.Inner.(*Joined); ok {
		// Nested delegation never lifts this: a joined handle would make the
		// executor a peer that takes messages.
		return "", nil, &service.Error{Code: service.PermissionDenied,
			Message: "this Cuejack MCP server runs inside a Cuejack executor session (CUEJACK_ROLE=executor), where join is not available. " +
				"Report your result with task_done instead"}
	}
	allowed, err := n.Allowed(ctx)
	if err != nil {
		return "", nil, err
	}
	if !allowed {
		return "", nil, &service.Error{Code: service.PermissionDenied,
			Message: "nested delegation is disabled: this Cuejack MCP server runs inside a Cuejack executor session (CUEJACK_ROLE=executor), " +
				"and nested delegation is off for executors. Report your result with task_done; if the work needs delegation, " +
				"say so in the report, so your originator or the owner decides."}
	}
	if n.Incarnation == "" {
		return "", nil, &service.Error{Code: service.PermissionDenied,
			Message: "this Cuejack MCP server runs inside a Cuejack executor session but does not name the session (CUEJACK_SESSION_INCARNATION), " +
				"so Cuejack cannot keep the limits of the work. Report this with task_done; your originator or the owner repairs the integration"}
	}
	return n.Inner.Bind(ctx, c)
}

// hiddenWait bounds the read of the nested-delegation setting at startup,
// below the clients' MCP startup timeouts.
const hiddenWait = 3 * time.Second

// Hidden says why the server lists no originator tools in this executor
// session, or "" when it lists them. It reads the setting once, when the
// server starts: tools/list is fixed for the process (and cached by its
// ttlMs), so a change applies to sessions that start after it. An unreadable
// setting hides the tools, as it refuses calls: the daemon starts executor
// sessions, so it is normally reachable then, and listing tools that every
// call refuses would cost every executor turn their schema.
func (n Nested) Hidden(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, hiddenWait)
	defer cancel()
	allowed, err := n.Allowed(ctx)
	switch {
	case err != nil:
		return "this is an executor session and the nested delegation setting cannot be read (" + err.Error() + ")"
	case !allowed:
		return "this is an executor session and nested delegation is off"
	}
	return ""
}

// PushDelivery forwards the inner binder's push diagnostics, so an
// executor allowed to delegate is told about its own session as any other.
func (n Nested) PushDelivery(ctx context.Context, originator string) string {
	if p, ok := n.Inner.(harness.PushChecker); ok {
		return p.PushDelivery(ctx, originator)
	}
	return ""
}

// HandleField is the argument through which a joined conversation names
// its handle in every call (`cuejack mcp --originator` without an id).
const HandleField = "handle"

// Joined binds each call of a client that cannot bind on its own (a desktop
// app, a generic MCP client) to the joined handle the call names: one MCP
// connection can carry several conversations, so the conversation itself
// says who it is. Connection names this server's connection, the handle's
// connection generation; the daemon refuses a handle that left or that a
// newer connection took over. Same-user trust applies (boundary 7): the
// handle is routing metadata, never authority.
type Joined struct {
	Connection string
	Check      func(ctx context.Context, in service.BindRequest) (service.Joined, error)
	// Clients are the harness plugins that may recognise the joining
	// client by its clientInfo name; nil recognises none.
	Clients *harness.Registry
	// Grant is the remote grant every call of this binder authenticated
	// as (remote.md); "" for a local relay. Handles it joins belong to it,
	// and it binds no other grant's handle.
	Grant string
}

func (j *Joined) Bind(ctx context.Context, call harness.Call) (string, json.RawMessage, error) {
	args := map[string]json.RawMessage{}
	if trimmed := bytes.TrimSpace(call.Arguments); len(trimmed) > 0 && string(trimmed) != "null" {
		if err := json.Unmarshal(trimmed, &args); err != nil {
			return "", nil, invalid("arguments must be a JSON object")
		}
	}
	var handle string
	if raw, ok := args[HandleField]; ok {
		if json.Unmarshal(raw, &handle) != nil {
			return "", nil, invalid("argument handle has the wrong type; see the tool's input schema")
		}
	}
	delete(args, HandleField)
	if handle == "" {
		return "", nil, &service.Error{Code: service.PermissionDenied,
			Message: "Give handle. Call join first, then pass the handle that join returns in every call."}
	}
	a, err := j.Check(ctx, service.BindRequest{Handle: handle, Connection: j.Connection, Grant: j.Grant})
	if err != nil {
		return "", nil, err
	}
	rest, err := json.Marshal(args)
	return a.Originator, rest, err
}

// Fence returns ctx carrying the call's joined binding, so the daemon
// checks it inside every transaction the operation makes and at every
// re-read of a long poll, not only here.
func (j *Joined) Fence(ctx context.Context, originator string) context.Context {
	return service.WithJoined(ctx, service.BindRequest{Handle: strings.TrimPrefix(originator, task.JoinedPrefix), Connection: j.Connection, Grant: j.Grant})
}

// joinedOf returns b as a Joined binder. A Nested binder is never one: an
// executor never enters the join mode, whatever nestedDelegation says.
func joinedOf(b Binder) (*Joined, bool) {
	j, ok := b.(*Joined)
	return j, ok
}
