package service

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"github.com/cuejack/cuejack/internal/harness"
)

// maxCallSessions bounds the tool calls whose session is kept: the oldest
// go first. A call can wait long for a permission, so no clock ends one.
const maxCallSessions = 4096

// callSessions are the sessions that Claude Code's Mod named for its MCP
// tool calls: tool-use id -> session key, in memory; "" for an id that two
// sessions named. A call whose pair is lost (a daemon restart between the
// two) is refused, never guessed.
type callSessions struct {
	mu    sync.Mutex
	of    map[string]string
	order []string
}

// CallSessionRequest tells which session makes a tool call, before the call comes.
type CallSessionRequest struct {
	Call    string `json:"call"`
	Session string `json:"session"`
}

// UnmarshalJSON takes each of the two members once, by its exact name.
func (r *CallSessionRequest) UnmarshalJSON(b []byte) error {
	m, err := harness.Members(b)
	if err != nil || len(m) != 2 || json.Unmarshal(m["call"], &r.Call) != nil || json.Unmarshal(m["session"], &r.Session) != nil {
		return fail(InvalidArgument, "give call and session, each once and as text")
	}
	return nil
}

// NameCall keeps the session of one tool call. Routing metadata of the same
// account: the call that comes with the id binds to the session, which must
// be live then. An id that a second session names binds nothing from then on.
func (s *Service) NameCall(_ context.Context, role Role, in CallSessionRequest) (struct{}, error) {
	if err := require(role, Agent, "naming a tool call's session"); err != nil {
		return struct{}{}, err
	}
	if in.Call == "" || harness.SessionNative(in.Session) == "" || len(in.Call) > 256 || len(in.Session) > 256 {
		return struct{}{}, fail(InvalidArgument, "call must be 1 to 256 bytes, and session a whole session key of at most 256")
	}
	c := &s.calls
	c.mu.Lock()
	defer c.mu.Unlock()
	if have, ok := c.of[in.Call]; ok {
		if have != in.Session {
			c.of[in.Call] = ""
			return struct{}{}, fail(Conflict, "another session named this tool call")
		}
		return struct{}{}, nil
	}
	if c.of == nil {
		c.of = map[string]string{}
	}
	if len(c.order) == maxCallSessions {
		delete(c.of, c.order[0])
		c.order = c.order[1:]
	}
	c.of[in.Call] = in.Session
	c.order = append(c.order, in.Call)
	return struct{}{}, nil
}

// TakeCallSession gives the session key that NameCall kept for a tool call,
// once: the call that takes it ends the pair. named with no session is an id
// that two sessions named, which stays.
func (s *Service) TakeCallSession(call string) (session string, named bool) {
	c := &s.calls
	c.mu.Lock()
	defer c.mu.Unlock()
	session, named = c.of[call]
	if session != "" {
		delete(c.of, call)
		c.order = slices.DeleteFunc(c.order, func(id string) bool { return id == call })
	}
	return session, named
}
