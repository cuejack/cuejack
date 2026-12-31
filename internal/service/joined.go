package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Surfaces of a joined client: a desktop app, which must name its cwd,
// or any other MCP client, which may join at machine scope only.
const (
	SurfaceDesktop = "desktop"
	SurfaceGeneric = "generic"
)

// JoinRequest joins one conversation of an MCP client that cannot bind on
// its own. Client and Surface come from the MCP clientInfo and Connection
// names the MCP connection; the MCP server sets them, never the model.
// Handle rebinds an existing joined handle to this connection instead.
type JoinRequest struct {
	Client     string `json:"client"`
	Surface    string `json:"surface"`
	Connection string `json:"connection"`
	Key        string `json:"key,omitempty"`
	Handle     string `json:"handle,omitempty"`
	Name       string `json:"name,omitempty"`
	// Cwd is the absolute directory the conversation works in.
	Cwd string `json:"cwd,omitempty"`
	// Grant is the remote grant the call authenticated as (remote.md); the
	// remote MCP endpoint sets it and no request body can. "" is a local
	// caller.
	Grant string `json:"-"`
}

// BindRequest names a joined handle and the MCP connection that calls with
// it, and the call's remote grant ("" for a local caller; never decoded
// from a request).
type BindRequest struct {
	Handle     string `json:"handle"`
	Connection string `json:"connection"`
	Grant      string `json:"-"`
	// NoContact marks a check that is not the conversation's call (a
	// channel method, such as a subscription renewal): it does not show a
	// hidden handle again. Never decoded from a request.
	NoContact bool `json:"-"`
}

// Joined is a joined handle: the address the conversation passes in every
// later call. Deduplicated marks a keyed repeat on the same connection;
// Rebound a handle bound to this connection after a reconnect.
type Joined struct {
	Handle       string `json:"handle"`
	Originator   string `json:"originator"`
	Name         string `json:"name,omitempty"`
	State        string `json:"state"`
	Cwd          string `json:"cwd,omitempty"`
	Repository   string `json:"repository,omitempty"`
	Deduplicated bool   `json:"deduplicated,omitempty"`
	Rebound      bool   `json:"rebound,omitempty"`
}

// WithJoined makes every operation under ctx hold only while the joined
// handle is bound to the connection and has not left: each ledger write
// checks it in its own transaction, and a long poll before each re-read.
// The agent socket sets it from the call's joined binding.
func WithJoined(ctx context.Context, in BindRequest) context.Context {
	return task.WithFence(ctx, task.Fence{Handle: in.Handle, Connection: in.Connection, Grant: in.Grant})
}

// JoinedFrom returns the joined binding ctx carries.
func JoinedFrom(ctx context.Context) (BindRequest, bool) {
	f, ok := task.FenceFrom(ctx)
	return BindRequest{Handle: f.Handle, Connection: f.Connection, Grant: f.Grant}, ok
}

func joined(a task.Agent) Joined {
	return Joined{Handle: a.Handle, Originator: a.Originator, Name: a.Name.Name, State: a.State, Cwd: a.Cwd, Repository: a.Repository}
}

// Join puts a conversation on the roster as a joined handle, or with
// Handle binds an existing one to this connection (a reconnect; same-user
// trust, boundary 7). With a key it is idempotent per (connection, key).
// A desktop client needs a cwd; a generic one without it is placed
// at machine scope only.
func (s *Service) Join(ctx context.Context, role Role, in JoinRequest) (Joined, error) {
	if err := require(role, Agent, "joining"); err != nil {
		return Joined{}, err
	}
	if in.Connection == "" || in.Client == "" {
		return Joined{}, fail(InvalidArgument, "client and connection are required")
	}
	if in.Handle != "" {
		if in.Key != "" || in.Name != "" || in.Cwd != "" {
			return Joined{}, fail(InvalidArgument, "To bind a handle again, give only handle.")
		}
		a, err := s.store.BindJoined(ctx, in.Handle, in.Connection, in.Grant, true, true)
		if err != nil {
			return Joined{}, joinedError(err, in.Handle)
		}
		out := joined(a)
		out.Rebound = true
		return out, nil
	}
	if in.Surface != SurfaceDesktop && in.Surface != SurfaceGeneric {
		return Joined{}, fail(InvalidArgument, "surface must be desktop or generic")
	}
	if strings.ContainsAny(in.Name, "\n\r") || len(in.Name) > 128 {
		return Joined{}, fail(InvalidArgument, "The name must be one line of at most 128 bytes.")
	}
	if len(in.Key) > 128 {
		return Joined{}, fail(InvalidArgument, "The key must be at most 128 bytes.")
	}
	r := task.JoinIn{Client: in.Client, Surface: in.Surface, Connection: in.Connection, Key: in.Key, Name: in.Name, Grant: in.Grant}
	switch {
	case in.Cwd != "":
		if !filepath.IsAbs(in.Cwd) || filepath.Clean(in.Cwd) != in.Cwd {
			return Joined{}, fail(InvalidArgument, "The cwd must be an absolute, clean path to a directory.")
		}
		if st, err := os.Stat(in.Cwd); err != nil || !st.IsDir() {
			return Joined{}, fail(InvalidArgument, "The cwd "+quote(in.Cwd)+" is not a directory on this computer.")
		}
		r.Cwd, r.Repository = in.Cwd, worktree.Repository(ctx, in.Cwd)
	case in.Surface == SurfaceDesktop:
		return Joined{}, fail(InvalidArgument, "Give cwd: the absolute path of the directory that you work in. "+
			"A desktop client must name it, because Cuejack cannot see it.")
	}
	a, created, err := s.store.JoinAgent(ctx, r)
	if err != nil {
		return Joined{}, joinedError(err, "")
	}
	out := joined(a)
	out.Deduplicated = !created
	return out, nil
}

// BindJoined checks that a joined handle may serve a call from this
// connection, and returns its originator binding.
func (s *Service) BindJoined(ctx context.Context, role Role, in BindRequest) (Joined, error) {
	if err := require(role, Agent, "using a joined handle"); err != nil {
		return Joined{}, err
	}
	a, err := s.store.BindJoined(ctx, in.Handle, in.Connection, in.Grant, false, !in.NoContact)
	if err != nil {
		return Joined{}, joinedError(err, in.Handle)
	}
	return joined(a), nil
}

// Leave marks a joined handle left. Messages it did not acknowledge become
// undeliverable, and each sender is told once. A later call with the
// handle fails.
func (s *Service) Leave(ctx context.Context, role Role, in BindRequest) (Joined, error) {
	if err := require(role, Agent, "leaving"); err != nil {
		return Joined{}, err
	}
	a, err := s.store.LeaveAgent(ctx, in.Handle, in.Connection, in.Grant)
	if err != nil {
		return Joined{}, joinedError(err, in.Handle)
	}
	return joined(a), nil
}

// HiddenSweep is how often the daemon hides idle connected agents'
// handles and ends long-hidden ones.
const HiddenSweep = time.Hour

// RunHiddenSweep sweeps at the start and every HiddenSweep until ctx
// ends; report gets each sweep's hidden and ended handles, or its error.
func (s *Service) RunHiddenSweep(ctx context.Context, report func(hidden, ended []string, err error)) {
	for {
		report(s.store.SweepHidden(ctx, time.Now()))
		select {
		case <-ctx.Done():
			return
		case <-time.After(HiddenSweep):
		}
	}
}

func joinedError(err error, handle string) error {
	out := joinedCause(err, handle)
	var r *task.HandleRefusal
	var e *Error
	if errors.As(err, &r) && errors.As(out, &e) && e.Code != Internal && e.Code != Unavailable {
		marked := *e
		marked.HandleRefused = true
		return &marked
	}
	return out
}

func joinedCause(err error, handle string) error {
	switch {
	case errors.Is(err, task.ErrGrantRevoked):
		return fail(PermissionDenied, grantRevoked)
	case errors.Is(err, task.ErrOtherGrant):
		return fail(NotFound, "No agent has handle "+quote(handle)+" for this caller. Call join first, then pass the handle that it returns.")
	case errors.Is(err, task.ErrJoinKeyReused):
		return fail(Conflict, "This key belongs to another conversation on this connection, with another name or cwd. Use a new key.")
	case errors.Is(err, task.ErrLeft) && handle == "":
		return fail(Conflict, "The conversation with this key left. Use a new key, or join without a key.")
	case errors.Is(err, task.ErrLeft):
		return fail(Conflict, "Handle "+handle+" left, so it takes no more calls. Call join to get a new handle.")
	case errors.Is(err, task.ErrBoundElsewhere):
		return fail(Conflict, "Handle "+handle+" is bound to another MCP connection now. To use it here, call join with handle "+handle+".")
	case errors.Is(err, task.ErrNotJoined):
		return fail(InvalidArgument, "Handle "+handle+" did not join. Give the handle that join returned.")
	}
	return translate(err, messages{
		invalid:  "Give a handle from join. A name must be one line of at most 128 bytes, and a key at most 128 bytes.",
		notFound: "No agent has handle " + quote(handle) + ". Call join first, then pass the handle that it returns.",
	})
}
