package mcp

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// clientIdentity names a joining client from its MCP clientInfo: the
// client part of its handle and its surface. A client a harness plugin
// recognises is named by it (harness.ClientRecognizer); otherwise any
// client whose name says desktop is a desktop app, which must name its
// cwd, and every other client is generic.
func clientIdentity(info acp.Implementation, plugins *harness.Registry) (client, surface string) {
	if client, desktop, ok := plugins.RecognizeClient(info.Name); ok {
		if desktop {
			return client, service.SurfaceDesktop
		}
		return client, service.SurfaceGeneric
	}
	name := strings.ToLower(info.Name)
	var b strings.Builder
	dash := false
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	client = strings.Trim(b.String(), "-")
	surface = service.SurfaceGeneric
	if strings.Contains(client, "desktop") {
		surface = service.SurfaceDesktop
		client = strings.Trim(strings.ReplaceAll(strings.ReplaceAll(client, "desktop", ""), "--", "-"), "-")
	}
	if len(client) > 24 {
		client = strings.TrimRight(client[:24], "-")
	}
	if client == "" {
		client = "mcp"
	}
	return client, surface
}

// joinView is the result of join.
type joinView struct {
	Handle string `json:"handle"`
	Name   string `json:"name,omitempty"`
	// Cwd is the directory the conversation joined with; Scope is
	// repository with one and machine without.
	Cwd          string `json:"cwd,omitempty"`
	Scope        string `json:"scope"`
	Deduplicated bool   `json:"deduplicated,omitempty"`
	Rebound      bool   `json:"rebound,omitempty"`
	Next         string `json:"next"`
}

// joinTools are join and leave, which bind no caller: join makes or binds
// the handle, and leave ends it.
func joinTools(c Service, j *Joined) []Tool {
	joinSchema := schema(map[string]any{
		"name": str("A short name that other agents see next to your handle. It does not identify you."),
		"cwd": str("The absolute path of the directory that you work in. A desktop app must give it, " +
			"unless the app shares its roots. Without it, you join for this computer only."),
		"key": str("A new key for this conversation. If the call fails or its reply is lost, " +
			"call again with the same key to get the same handle. Two conversations must not share a key."),
		"handle": str("Your handle from an earlier join. Give only handle to use it again after a reconnect."),
	})
	leaveSchema := schema(map[string]any{"handle": str("Your handle from join.")}, "handle")
	return []Tool{
		{Name: "join", Description: "Join Cuejack as this conversation and get a handle. Call join once, at the start. " +
			"Then pass the handle in every other Cuejack call. Each conversation needs its own handle: do not share it. " +
			"Other agents see your handle and name, and can send you messages. You get messages and results when you read notices. " +
			"After a reconnect, call join with only your handle to use it again.",
			InputSchema: joinSchema, Call: func(ctx context.Context, call Call) Result {
				var a struct{ Name, Cwd, Key, Handle string }
				if err := decodeArgs(call.Arguments, &a, joinSchema); err != nil {
					return failure(err)
				}
				client, surface := clientIdentity(call.Session.Client(), j.Clients)
				in := service.JoinRequest{Client: client, Surface: surface, Connection: j.Connection,
					Key: a.Key, Handle: a.Handle, Name: a.Name, Cwd: a.Cwd, Grant: j.Grant}
				if a.Handle == "" && a.Cwd == "" {
					// The client's first local root names the directory. A
					// client that cannot list them, such as any modern
					// client, joins without one.
					rctx, cancel := context.WithTimeout(ctx, rootsTimeout)
					roots, err := call.Session.Roots(rctx)
					cancel()
					if err == nil && len(roots) > 0 {
						in.Cwd = filepath.Clean(roots[0])
					}
				}
				out, err := c.Join(ctx, in)
				if err != nil {
					if a.Key != "" {
						err = retry{err: err, key: a.Key}
					}
					return failure(err)
				}
				v := joinView{Handle: out.Handle, Name: out.Name, Cwd: out.Cwd, Scope: service.ScopeMachine, Deduplicated: out.Deduplicated,
					Rebound: out.Rebound, Next: "Pass handle " + out.Handle + " in every other Cuejack call."}
				if out.Cwd != "" {
					v.Scope = service.ScopeRepository
				}
				return structured(v)
			}},
		{Name: "leave", Description: "Leave Cuejack when this conversation ends. After this, calls with the handle fail. " +
			"Messages to you that you did not acknowledge are not delivered, and their senders are told.",
			InputSchema: leaveSchema, Call: func(ctx context.Context, call Call) Result {
				var a struct{ Handle string }
				if err := decodeArgs(call.Arguments, &a, leaveSchema); err != nil {
					return failure(err)
				}
				if err := need("handle", a.Handle); err != nil {
					return failure(err)
				}
				out, err := c.Leave(ctx, service.BindRequest{Handle: a.Handle, Connection: j.Connection, Grant: j.Grant})
				if err != nil {
					return failure(err)
				}
				return structured(map[string]string{"handle": out.Handle, "state": out.State})
			}},
	}
}

// rootsTimeout bounds the roots request join makes.
const rootsTimeout = 3 * time.Second
