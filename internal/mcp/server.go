// Package mcp serves the few Model Context Protocol methods Cuejack needs over
// stdio (newline-delimited JSON-RPC). It is dual-era: a request with the
// modern per-request `_meta` (spec 2026-07-28) is served statelessly
// (server/discover, tools/list, tools/call and, behind a relay,
// subscriptions/listen; modern.go), and initialize
// selects the legacy handshake for the process (initialize, ping,
// tools/list, tools/call). It is hand-written; no MCP SDK is used.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/events"
)

// Versions this server accepts at initialize, newest first. A client asking
// for another version is answered with the newest, as the legacy MCP
// handshake specifies. ModernVersions are the per-request versions.
var Versions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	// Annotations and Meta are the tool's annotations and `_meta`, nil for none.
	Annotations map[string]any                           `json:"annotations,omitempty"`
	Meta        map[string]any                           `json:"_meta,omitempty"`
	Call        func(ctx context.Context, c Call) Result `json:"-"`
}

// Call is one tools/call request: the model's arguments, the client's
// request metadata (`_meta`), which the model does not write, and the
// connection's session.
type Call struct {
	Arguments json.RawMessage
	Meta      json.RawMessage
	Session   *Session
	// Complete is the result as this connection's era sends it: the one
	// function the answer path uses to finish a tool's result (callTool).
	// nil is the bare result (Result.wire).
	Complete func(Result) map[string]any
}

// completed is r as the answer path sends it on c's connection.
func (c Call) completed(r Result) map[string]any {
	if c.Complete == nil {
		return r.wire()
	}
	return c.Complete(r)
}

// size is the size of r as the answer path sends it on c's connection,
// encoded with json.Marshal: the remote endpoint's encoder; it escapes
// HTML characters that the stdio peer's encoder leaves as they are, so no
// wire sends more.
func (c Call) size(r Result) int {
	b, err := json.Marshal(c.completed(r))
	if err != nil {
		return math.MaxInt
	}
	return len(b)
}

// Session is what a tool knows of its client. In the legacy era it is the
// connection: what the client said about itself at initialize, and a way to
// ask it for its roots. A modern request has its own Session, made from its
// `_meta`, with no roots and no way to send the client a request.
type Session struct {
	mu       sync.Mutex
	era      string
	protocol string
	client   acp.Implementation
	roots    bool
	peer     *acp.Peer
}

// MCP eras.
const (
	EraLegacy = "legacy"
	EraModern = "modern"
)

// Era is how the client talks: EraModern for a request with per-request
// metadata, else EraLegacy. Protocol is the version in use: the one
// initialize settled, or the request's own.
func (s *Session) Era() (era, protocol string) {
	if s == nil {
		return "", ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.era, s.protocol
}

// ClientLabel is the client's self-reported name and version on one line,
// for display.
func (s *Session) ClientLabel() string {
	c := s.Client()
	label := strings.Join(strings.Fields(c.Name+" "+c.Version), " ")
	if r := []rune(label); len(r) > 128 {
		label = string(r[:128])
	}
	return label
}

// Client is the clientInfo the client sent at initialize, or in the
// request's `_meta` for a modern request. It is self-reported: for display
// and for the join surface, never for authority.
func (s *Session) Client() acp.Implementation {
	if s == nil {
		return acp.Implementation{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

// Roots asks the client for its roots (roots/list) and returns the local
// directories among them, in the client's order. A client that did not
// declare the roots capability has none.
func (s *Session) Roots(ctx context.Context) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	declared, peer := s.roots, s.peer
	s.mu.Unlock()
	if !declared || peer == nil {
		return nil, nil
	}
	var out struct {
		Roots []struct {
			URI string `json:"uri"`
		} `json:"roots"`
	}
	if err := peer.Call(ctx, "roots/list", map[string]any{}, &out); err != nil {
		return nil, err
	}
	var dirs []string
	for _, r := range out.Roots {
		if u, err := url.Parse(r.URI); err == nil && u.Scheme == "file" && (u.Host == "" || u.Host == "localhost") && u.Path != "" {
			dirs = append(dirs, u.Path)
		}
	}
	return dirs, nil
}

// Result is a tool result. IsError results are shown to the model, which may
// correct and retry; they are not protocol errors.
type Result struct {
	Text       string
	IsError    bool
	Structured any
}

func (r Result) wire() map[string]any {
	out := map[string]any{"content": []any{map[string]any{"type": "text", "text": r.Text}}}
	if r.IsError {
		out["isError"] = true
	}
	if r.Structured != nil {
		out["structuredContent"] = r.Structured
	}
	return out
}

// Server describes one MCP server: who it is, optional usage instructions for
// the model (sent in the initialize result), and its tools. Log, when set,
// gets one line per era and client the server sees (stderr). Relayed marks
// the daemon's server behind a relay (relay.go): its catalog can change
// under a client that keeps its process, so clients are told listChanged
// (the relay sends the notification), modern clients can subscribe
// (subscriptions/listen), modern lists carry ttlMs 0, and requests in
// flight are bounded.
type Server struct {
	Info         acp.Implementation
	Instructions string
	Tools        []Tool
	// Unlisted tools answer tools/call but are never in tools/list, so the
	// model never sees them: a harness's own hooks call them.
	Unlisted []Tool
	// Log takes the server's state lines, each once (onceLog).
	Log     *onceLog
	Relayed bool
	// Remote marks the daemon's server on the remote MCP endpoint
	// (remote.go): its catalog can change at a daemon update under the same
	// URL, so modern lists carry ttlMs 0; it has no list subscriptions.
	Remote bool
	// Extensions are the modern methods beside the core cases (the MCP
	// Events methods, events.go), and Capabilities what they and, on the
	// remote endpoint, the channel plugins add to the server's
	// capabilities.
	Extensions   map[string]Extension
	Capabilities map[string]any
}

// Extension serves one modern method beside the core cases.
type Extension func(ctx context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError)

// ExtensionRequest is one request of an Extension: its id and params, and
// what its connection gives a long request (Push).
type ExtensionRequest struct {
	ID     json.RawMessage
	Params json.RawMessage
	Push
}

// Push is what a connection gives a long request: Notify sends a
// notification on it (nil where the transport has none: a single-answer
// HTTP request), and Opened, once the request carries a stream, frees its
// admission (nil where it holds none).
type Push struct {
	Notify Notifier
	Opened func()
}

// opened runs p.Opened, if set.
func (p Push) opened() {
	if p.Opened != nil {
		p.Opened()
	}
}

// Notifier sends one notification while ctx lives. An error says it was
// not written, or not all of it: one that could not start (its turn and
// its first byte) within events.StreamWrite, or before ctx ended, is not
// written at all (acp.ErrNotWritten).
type Notifier func(ctx context.Context, method string, params any) error

// maxRelayedInflight bounds the requests one relay has in flight; one more
// is answered with an error at once, so a cancellation is still read.
const maxRelayedInflight = 64

// onceLog writes each of its lines once: an expected state a server sees (the
// era and client of a connection, an executor's hidden tools), not one line
// per connection. The daemon's relayed and remote servers share one per
// process; a server without one gets its own. It keeps at most onceKept lines
// and then starts again, so a stream of distinct lines cannot grow it.
type onceLog struct {
	w    io.Writer
	mu   sync.Mutex
	seen map[string]bool
}

const onceKept = 256

// newOnceLog writes to w; nil is no log.
func newOnceLog(w io.Writer) *onceLog {
	if w == nil {
		w = io.Discard
	}
	return &onceLog{w: w}
}

func (l *onceLog) print(line string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen[line] {
		return
	}
	if l.seen == nil || len(l.seen) >= onceKept {
		l.seen = map[string]bool{}
	}
	l.seen[line] = true
	fmt.Fprintln(l.w, line)
}

// era writes the line for a session's era and client: the legacy
// handshake, and the first modern request of each client.
func (l *onceLog) era(s *Session) {
	era, protocol := s.Era()
	client := s.ClientLabel()
	if client == "" {
		client = "unnamed"
	}
	l.print(fmt.Sprintf("cuejack mcp: %s era, protocol %s, client %s", era, protocol, client))
}

// Serve answers requests until r ends or ctx is done. A line that is not JSON
// is answered with a parse error and one that is not a JSON-RPC message with
// an invalid-request error; reading goes on. A frame over acp.MaxFrame is
// answered with an error and ends Serve with that error, as does any read
// error other than the end of r. Answers already started are written first.
// When ctx ends, Serve writes no more answers and returns once the requests
// in flight have ended. The first answer that cannot be written ends the
// session: nothing more is written, the requests in flight are cancelled, no
// new frame is handled, and Serve returns that error. A relayed server admits
// at most maxRelayedInflight requests, each from when it is read until its
// answer starts to be written or is dropped.
func Serve(ctx context.Context, r io.Reader, w io.Writer, s Server) error {
	byName := s.callable()
	var peer *acp.Peer
	var answering sync.WaitGroup
	ready := make(chan struct{})
	session := &Session{era: EraLegacy}
	eras := s.Log
	if eras == nil {
		eras = newOnceLog(nil)
	}
	running := inflight{}
	// Admissions of a relayed server: slots for requests, opens for events
	// streams until they carry a stream or their answer starts (a stream
	// is a long request outside the request cap, the spec's "Lifecycle").
	var slots, opens chan struct{}
	if s.Relayed {
		slots = make(chan struct{}, maxRelayedInflight)
		opens = make(chan struct{}, maxRelayedInflight)
	}
	// Answers are written one at a time (turn); failed holds the first
	// write error, which the reader checks without waiting for a write.
	turn := make(chan struct{}, 1)
	var failed atomic.Pointer[error]
	broken := func() error {
		if err := failed.Load(); err != nil {
			return *err
		}
		return nil
	}
	// write sends one answer, unless an earlier one failed; the first
	// failure cancels every request in flight.
	write := func(send func() error) {
		turn <- struct{}{}
		defer func() { <-turn }()
		if broken() != nil {
			return
		}
		if err := send(); err != nil {
			err = fmt.Errorf("mcp: writing answers: %w", err)
			failed.Store(&err)
			running.cancelAll()
		}
	}
	// notify sends a notification the way answers are sent: a subscription's
	// acknowledgment, an events stream's messages. One that cannot start in
	// events.StreamWrite is not written and fails only its caller; any other
	// failure ends the session as an answer's does.
	notify := func(ctx context.Context, method string, params any) error {
		deadline := time.Now().Add(events.StreamWrite)
		wait := time.NewTimer(events.StreamWrite)
		defer wait.Stop()
		// Its turn, bounded too.
		select {
		case turn <- struct{}{}:
		case <-wait.C:
			return acp.ErrNotWritten
		case <-ctx.Done():
			return acp.ErrNotWritten
		}
		defer func() { <-turn }()
		if err := broken(); err != nil {
			return err
		}
		err := peer.NotifyIf(method, params, func() bool { return ctx.Err() == nil && time.Now().Before(deadline) })
		if err != nil && !errors.Is(err, acp.ErrNotWritten) {
			err = fmt.Errorf("mcp: writing answers: %w", err)
			failed.Store(&err)
			running.cancelAll()
		}
		return err
	}
	peer = acp.NewPeer(r, w, func(f acp.Frame) error {
		<-ready
		if err := broken(); err != nil {
			return err // stops the reads: the session ended
		}
		switch {
		case f.Invalid != nil:
			write(func() error { return peer.RespondError(invalidID(f.Raw), invalidFrame(f.Raw)) })
		case f.IsRequest():
			// An events stream is a long request outside the request cap
			// (the spec's "Lifecycle"): it holds one of opens until it
			// carries a stream or its answer starts; the service bounds
			// streams.
			admission := slots
			if f.Method == "events/stream" {
				admission = opens
			}
			admitted := admission != nil
			if admitted {
				select {
				case admission <- struct{}{}:
				default:
					write(func() error {
						return peer.RespondError(f.ID, &acp.RPCError{Code: acp.CodeInternalError,
							Message: fmt.Sprintf("too many requests in flight (%d); wait for an answer, then send it again", maxRelayedInflight)})
					})
					return nil
				}
			}
			answering.Add(1)
			rctx, done := running.start(ctx, f.ID)
			go func() {
				defer answering.Done()
				// The slot is free before the first byte of the answer is
				// written, so a client that read the answer can send the
				// next request at once.
				freed := !admitted
				free := func() {
					if !freed {
						freed = true
						<-admission
					}
				}
				defer free() // the answer is dropped or not written
				out, rpcErr := answer(rctx, f, s, byName, session, eras, Push{Notify: notify, Opened: free})
				if done() || ctx.Err() != nil {
					return // cancelled, or the server stops: the client gets no answer
				}
				write(func() error {
					free()
					if rpcErr != nil {
						return peer.RespondError(f.ID, rpcErr)
					}
					return peer.Respond(f.ID, out)
				})
			}()
		case f.IsNotification() && f.Method == "notifications/cancelled":
			var p struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			if json.Unmarshal(f.Params, &p) == nil && len(p.RequestID) > 0 {
				running.cancel(p.RequestID)
			}
		}
		return nil
	})
	session.peer = peer
	close(ready)
	select {
	case <-peer.Done():
	case <-ctx.Done():
		answering.Wait()
		return nil
	}
	if s.Relayed {
		// The relay is gone and has answered its client: nothing waits for
		// these answers.
		running.cancelAll()
	}
	answering.Wait()
	if err := broken(); err != nil {
		return err
	}
	err := peer.Err()
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case errors.Is(err, acp.ErrFrameTooLarge):
		write(func() error {
			return peer.RespondError(nil, &acp.RPCError{Code: acp.CodeInvalidRequest, Message: fmt.Sprintf("message exceeds %d bytes; closing", acp.MaxFrame)})
		})
	}
	return fmt.Errorf("mcp: reading requests: %w", err)
}

// invalidFrame classifies a line the peer could not parse as JSON-RPC.
func invalidFrame(raw json.RawMessage) *acp.RPCError {
	if !json.Valid(raw) {
		return &acp.RPCError{Code: acp.CodeParseError, Message: "parse error: the line is not valid JSON"}
	}
	return &acp.RPCError{Code: acp.CodeInvalidRequest, Message: "invalid request: not a JSON-RPC 2.0 message"}
}

// invalidID is the id of a valid JSON object that is not a JSON-RPC message,
// when it has a usable one; otherwise the answer carries a null id.
func invalidID(raw json.RawMessage) json.RawMessage {
	var m struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(raw, &m) != nil || len(m.ID) == 0 {
		return nil
	}
	switch m.ID[0] {
	case '"', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return m.ID
	}
	return nil
}

// inflight holds the cancel function of each request being answered, by
// request id, for notifications/cancelled.
type inflight struct {
	mu sync.Mutex
	m  map[string]*request
}

type request struct {
	cancel    context.CancelFunc
	cancelled bool
}

// start gives a request its own context. done ends it and reports whether
// the client cancelled it.
func (in *inflight) start(ctx context.Context, id json.RawMessage) (context.Context, func() bool) {
	rctx, cancel := context.WithCancel(ctx)
	r := &request{cancel: cancel}
	key, _ := requestKey(id) // the peer only hands on string or number ids
	in.mu.Lock()
	if in.m == nil {
		in.m = map[string]*request{}
	}
	in.m[key] = r
	in.mu.Unlock()
	return rctx, func() bool {
		in.mu.Lock()
		defer in.mu.Unlock()
		if in.m[key] == r {
			delete(in.m, key)
		}
		cancel()
		return r.cancelled
	}
}

// cancel stops the request with this id. An id that is not a string or a
// number, or an unknown or finished request, is ignored, as the
// cancellation pattern specifies.
// cancelAll stops every request in flight.
func (in *inflight) cancelAll() {
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, r := range in.m {
		r.cancel()
	}
}

func (in *inflight) cancel(id json.RawMessage) {
	key, ok := requestKey(id)
	if !ok {
		return
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if r := in.m[key]; r != nil {
		r.cancelled = true
		r.cancel()
	}
}

// requestKey is the identity of a request id: a string by its value, an
// integer by its exact digits (2^53 and 2^53+1 are two ids), and another
// number by its float64 value with integral values below 2^53 written as
// integers (7 and 7.0 are one id). Any other JSON value is not a request id.
func requestKey(id json.RawMessage) (string, bool) {
	id = bytes.TrimSpace(id)
	if len(id) > 0 && id[0] == '"' {
		var str string
		if err := json.Unmarshal(id, &str); err != nil {
			return "", false
		}
		return strconv.Quote(str), true
	}
	var n json.Number
	if len(id) == 0 || (id[0] != '-' && (id[0] < '0' || id[0] > '9')) || json.Unmarshal(id, &n) != nil {
		return "", false
	}
	text := n.String()
	if !strings.ContainsAny(text, ".eE") {
		if text == "-0" {
			return "0", true
		}
		return text, true
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return "", false
	}
	if f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		return strconv.FormatFloat(f, 'f', 0, 64), true
	}
	return strconv.FormatFloat(f, 'g', -1, 64), true
}

// requestParams are the params members that select a request's era and
// that the endpoint's Mcp-Name header mirrors, each read under its exact
// name (mirroredParams).
type requestParams struct {
	Name json.RawMessage
	URI  json.RawMessage
	Meta map[string]json.RawMessage
}

// paramsAlias is a params member sent under a case variant of a member
// name mirroredParams reads ("Name" for "name", "_Meta" for "_meta").
type paramsAlias struct {
	member, variant string
}

// invalidParams is the alias as an invalid-params error.
func (a *paramsAlias) invalidParams() *acp.RPCError {
	return &acp.RPCError{Code: acp.CodeInvalidParams, Message: a.message()}
}

func (a *paramsAlias) message() string {
	return fmt.Sprintf("params has %q, a case variant of %q; send it only as %q", a.variant, a.member, a.member)
}

// mirroredParams reads params member by member under the exact names. A
// struct decoder matches names without case, so a handler would read
// "Name" or "_Meta" where the checks read "name" or "_meta": a case
// variant of one of these members is refused, so every later decoder
// reads the values checked here. Params that are absent or not an
// object, and a `_meta` that is not an object, read as empty.
func mirroredParams(raw json.RawMessage) (requestParams, *paramsAlias) {
	var p requestParams
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return p, nil
	}
	for k := range m {
		for _, member := range []string{"name", "uri", "_meta"} {
			if k != member && strings.EqualFold(k, member) {
				return requestParams{}, &paramsAlias{member: member, variant: k}
			}
		}
	}
	p.Name, p.URI = m["name"], m["uri"]
	_ = json.Unmarshal(m["_meta"], &p.Meta)
	return p, nil
}

// answer serves one request in the era its params select: modern when its
// `_meta` carries the protocol version key, else legacy.
func answer(ctx context.Context, f acp.Frame, s Server, byName map[string]Tool, session *Session, eras *onceLog, push Push) (any, *acp.RPCError) {
	f, rpcErr := strictFrame(f)
	if rpcErr != nil {
		return nil, rpcErr
	}
	p, alias := mirroredParams(f.Params)
	if alias != nil {
		return nil, alias.invalidParams()
	}
	if _, ok := p.Meta[metaProtocolVersion]; ok {
		modern, rpcErr := modernSession(p.Meta)
		if rpcErr != nil {
			return nil, rpcErr
		}
		eras.era(modern)
		return answerModern(ctx, f, s, byName, modern, push)
	}
	return answerLegacy(ctx, f, s, byName, session, eras)
}

func answerLegacy(ctx context.Context, f acp.Frame, s Server, byName map[string]Tool, session *Session, eras *onceLog) (any, *acp.RPCError) {
	switch f.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string             `json:"protocolVersion"`
			ClientInfo      acp.Implementation `json:"clientInfo"`
			Capabilities    struct {
				Roots json.RawMessage `json:"roots"`
			} `json:"capabilities"`
		}
		_ = json.Unmarshal(f.Params, &p)
		version := Versions[0]
		for _, v := range Versions {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		session.mu.Lock()
		session.client, session.roots = p.ClientInfo, len(p.Capabilities.Roots) > 0 && string(p.Capabilities.Roots) != "null"
		session.protocol = version
		session.mu.Unlock()
		eras.era(session)
		out := map[string]any{
			"protocolVersion": version,
			"capabilities":    capabilities(s.Relayed),
			"serverInfo":      s.Info,
		}
		if s.Instructions != "" {
			out["instructions"] = s.Instructions
		}
		return out, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.Tools}, nil
	case "tools/call":
		return callTool(ctx, f, byName, session, Result.wire)
	default:
		return nil, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "method not found: " + f.Method}
	}
}

// callable maps every tool tools/call answers, listed and unlisted, by name.
func (s Server) callable() map[string]Tool {
	byName := map[string]Tool{}
	for _, t := range append(slices.Clone(s.Tools), s.Unlisted...) {
		byName[t.Name] = t
	}
	return byName
}

// capabilities are the server's capabilities. listChanged is true only where
// a list change is delivered: behind a relay, which sends
// notifications/tools/list_changed to a legacy client and on a modern
// client's subscription.
func capabilities(listChanged bool) map[string]any {
	return map[string]any{"tools": map[string]any{"listChanged": listChanged}}
}

// callTool runs tools/call in either era; complete finishes a tool's result
// as the era sends it, and the tool gets the same function (Call.Complete).
func callTool(ctx context.Context, f acp.Frame, byName map[string]Tool, session *Session, complete func(Result) map[string]any) (map[string]any, *acp.RPCError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(f.Params, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	t, ok := byName[p.Name]
	if !ok {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "unknown tool " + p.Name}
	}
	return complete(t.Call(ctx, Call{Arguments: p.Arguments, Meta: p.Meta, Session: session, Complete: complete})), nil
}
