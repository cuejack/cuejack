package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// The remote MCP endpoint:
// the daemon's originator MCP server in the join mode over Streamable HTTP
// (spec 2026-07-28, basic/transports/streamable-http), one JSON-RPC
// request per POST, answered with one JSON object. Every request carries a
// bearer token; the token names a grant, and the grant is the caller's
// principal. Authority is always the agent role (AgentService): no owner
// operation is reachable here. The tools, their arguments, results and
// errors are those a relay in the join mode serves; only the transport and
// the grant differ.

// RemotePath is the endpoint's only path.
const RemotePath = "/mcp"

// Principal is who a remote request authenticated as: the grant its
// token names.
type Principal struct {
	Grant string
}

// Tokens checks a bearer token. Any error refuses the request with 401 and
// is not told to the caller. The owner-issued opaque tokens (ServiceTokens)
// implement it today; an OAuth resource-server check can replace them.
type Tokens interface {
	Authenticate(ctx context.Context, token string) (Principal, error)
}

// ServiceTokens checks owner-issued tokens against the ledger
// (service.Authenticate).
func ServiceTokens(s *service.Service) Tokens { return serviceTokens{s} }

type serviceTokens struct{ s *service.Service }

func (t serviceTokens) Authenticate(ctx context.Context, token string) (Principal, error) {
	g, err := t.s.Authenticate(ctx, token)
	return Principal{Grant: g.ID}, err
}

const (
	// maxRemoteBody bounds one request body, as the sockets bound theirs.
	maxRemoteBody = 1 << 20
	// maxRemoteInflight bounds the requests the endpoint serves at once;
	// one more is answered 503 at once.
	maxRemoteInflight = 64
	// CodeHeaderMismatch is HeaderMismatch (streamable-http, "Server
	// Validation").
	CodeHeaderMismatch = -32020
)

// Remote serves the remote MCP endpoint. It holds no state between
// requests: the grant comes from each request's token, and the joined
// binding from its handle argument.
type Remote struct {
	svc     Service
	tokens  Tokens
	plugins *harness.Registry
	version string
	lines   *onceLog
	// hosts are the Host values a request may carry: the endpoint's
	// loopback authorities.
	hosts []string
	// slots admit requests; opens admit events streams until their answer
	// starts (each maxRemoteInflight).
	slots, opens chan struct{}
	// metadata is the Protected Resource Metadata URL a 401 names (RFC
	// 9728 §5.1), when an authorization server serves this endpoint.
	metadata string
	// webhook serves events/subscribe (events.md); nil offers no webhook.
	webhook *events.Webhook
}

// WithWebhook offers webhook delivery of MCP Events through w, the one the
// pusher sends with.
func (rm *Remote) WithWebhook(w *events.Webhook) *Remote {
	rm.webhook = w
	return rm
}

// SetResourceMetadata makes every 401 name the resource's metadata URL, so
// an OAuth client finds the authorization server (remote-oauth.md).
func (rm *Remote) SetResourceMetadata(url string) { rm.metadata = url }

// challenge is the WWW-Authenticate value of a 401.
func (rm *Remote) challenge(invalid bool) string {
	v := `Bearer realm="cuejack"`
	if rm.metadata != "" {
		v += `, resource_metadata="` + rm.metadata + `"`
	}
	if invalid {
		v += `, error="invalid_token"`
	}
	return v
}

// NewRemote serves the originator tools over svc, the daemon's service with
// agent authority (AgentService), to requests whose token tokens accepts.
// port is the endpoint's loopback port: Host must name it.
func NewRemote(svc Service, tokens Tokens, plugins *harness.Registry, version string, log io.Writer, port int) *Remote {
	if log == nil {
		log = io.Discard
	}
	return &Remote{svc: svc, tokens: tokens, plugins: plugins, version: version, lines: newOnceLog(log),
		hosts: []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("localhost:%d", port)},
		slots: make(chan struct{}, maxRemoteInflight), opens: make(chan struct{}, maxRemoteInflight)}
}

// NewIngress serves the same tools to the requests that come through the
// Mac's ingress at the relay: Host must be the relay host of base, the
// ingress's public base URL (local.IngressBase).
func NewIngress(svc Service, tokens Tokens, plugins *harness.Registry, version string, log io.Writer, base string) *Remote {
	rm := NewRemote(svc, tokens, plugins, version, log, 0)
	rm.hosts = nil
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		rm.hosts = []string{u.Host}
	}
	return rm
}

// connection is the joined connection generation of a grant's calls: one
// per grant, so a handle stays bound across requests and daemon restarts,
// and two grants never share one.
func connection(grant string) string { return "grant:" + grant }

func (rm *Remote) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != RemotePath {
		http.NotFound(w, r)
		return
	}
	// DNS rebinding and browsers: only the loopback authority, and no
	// browser origin at all (no browser UI is served).
	if !slices.Contains(rm.hosts, r.Host) {
		plain(w, http.StatusForbidden, "the Host header must be one of "+strings.Join(rm.hosts, ", "))
		return
	}
	if _, ok := r.Header["Origin"]; ok {
		plain(w, http.StatusForbidden, "requests from a browser origin are not accepted")
		return
	}
	token, ok := bearer(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", rm.challenge(false))
		plain(w, http.StatusUnauthorized, "a bearer token is required")
		return
	}
	p, err := rm.tokens.Authenticate(r.Context(), token)
	if err != nil || p.Grant == "" {
		w.Header().Set("WWW-Authenticate", rm.challenge(true))
		plain(w, http.StatusUnauthorized, "the token is not valid")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		plain(w, http.StatusMethodNotAllowed, "the endpoint takes POST only")
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		plain(w, http.StatusUnsupportedMediaType, "the body must be application/json")
		return
	}
	// An events stream is a long request outside the request cap (the
	// spec's "Lifecycle"; Mcp-Method is checked against the body below): it
	// holds one of opens until its answer starts, the stream's first
	// message or its error; the service bounds streams.
	admission := rm.slots
	if r.Header.Get("Mcp-Method") == "events/stream" {
		admission = rm.opens
	}
	select {
	case admission <- struct{}{}:
		// The slot bounds the work: it is free once the answer starts,
		// before its body can reach the client, who may send its next
		// request as soon as it decoded this one.
		var once sync.Once
		free := func() { once.Do(func() { <-admission }) }
		defer free()
		w = &answerWriter{ResponseWriter: w, start: free}
	default:
		plain(w, http.StatusServiceUnavailable, fmt.Sprintf("too many requests in flight (%d); send it again later", maxRemoteInflight))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRemoteBody))
	if err != nil {
		remoteError(w, http.StatusRequestEntityTooLarge, nil, acp.CodeInvalidRequest, fmt.Sprintf("the body exceeds %d bytes", maxRemoteBody))
		return
	}
	f, rpcErr := remoteFrame(body)
	if rpcErr != nil {
		remoteError(w, http.StatusBadRequest, nil, rpcErr.Code, rpcErr.Message)
		return
	}
	if !f.IsRequest() {
		// No client notification is defined on this transport; one is
		// accepted and ignored.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if f, rpcErr = strictFrame(f); rpcErr != nil {
		writeRPC(w, http.StatusBadRequest, f.ID, nil, rpcErr)
		return
	}
	meta, rpcErr := remoteHeaders(r, f, events.Named(f.Method))
	if rpcErr != nil {
		writeRPC(w, http.StatusBadRequest, f.ID, nil, rpcErr)
		return
	}
	// The stage, not the code, sets the status: every check up to here,
	// and the `_meta` check, is 400; a handler's error is 200 with its
	// JSON-RPC error, except an unknown method, 404 (spec 2026-07-28,
	// basic/transports/streamable-http).
	session, rpcErr := modernSession(meta)
	if rpcErr != nil {
		writeRPC(w, http.StatusBadRequest, f.ID, nil, rpcErr)
		return
	}
	s := rm.server(r.Context(), p.Grant)
	byName := map[string]Tool{}
	for _, t := range s.Tools {
		byName[t.Name] = t
	}
	var push *sse
	var notify Notifier
	if f.Method == "events/stream" {
		push = &sse{w: w}
		notify = push.notify
	}
	out, rpcErr := answerModern(r.Context(), f, s, byName, session, Push{Notify: notify})
	if r.Context().Err() != nil {
		return // the client closed the request: it is cancelled, and gets nothing
	}
	if push != nil && push.started {
		// The stream's final frame (the spec's StreamEventsResult).
		_ = push.write(map[string]any{"jsonrpc": "2.0", "id": f.ID, "result": out})
		return
	}
	status := http.StatusOK
	if rpcErr != nil && rpcErr.Code == acp.CodeMethodNotFound {
		status = http.StatusNotFound
	}
	writeRPC(w, status, f.ID, out, rpcErr)
}

// answerWriter runs start before the answer's status or first byte is
// written: the endpoint writes its answer once, after the work.
type answerWriter struct {
	http.ResponseWriter
	start func()
}

func (w *answerWriter) WriteHeader(status int) {
	w.start()
	w.ResponseWriter.WriteHeader(status)
}

func (w *answerWriter) Write(p []byte) (int, error) {
	w.start()
	return w.ResponseWriter.Write(p)
}

func (w *answerWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// server is the join-mode originator server bound to one grant.
func (rm *Remote) server(ctx context.Context, grant string) Server {
	b := &Joined{Connection: connection(grant), Grant: grant, Check: rm.svc.BindJoined, Clients: rm.plugins}
	s := originatorServer(ctx, rm.svc, b, rm.version, rm.lines, nil)
	s.Remote = true
	// The remote events replace the local ones of the same names.
	s.extend(eventMethods(rm.svc, b, rm.webhook, grant, true))
	if s.Capabilities == nil {
		s.Capabilities = map[string]any{}
	}
	for k, v := range channelCapabilities(rm.plugins) {
		if _, set := s.Capabilities[k]; !set {
			s.Capabilities[k] = v
		}
	}
	return s
}

// bearer returns the request's bearer token.
func bearer(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	return token, ok && strings.EqualFold(scheme, "Bearer") && token != ""
}

// remoteFrame parses a body that must hold one JSON-RPC request or
// notification; a batch, a response or anything else is refused.
func remoteFrame(body []byte) (acp.Frame, *acp.RPCError) {
	trimmed := bytes.TrimSpace(body)
	if !json.Valid(trimmed) {
		return acp.Frame{}, &acp.RPCError{Code: acp.CodeParseError, Message: "parse error: the body is not valid JSON"}
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return acp.Frame{}, &acp.RPCError{Code: acp.CodeInvalidRequest, Message: "invalid request: the body must be one JSON-RPC request object"}
	}
	var m struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(trimmed, &m); err != nil || m.JSONRPC != "2.0" || m.Method == "" {
		return acp.Frame{}, &acp.RPCError{Code: acp.CodeInvalidRequest, Message: "invalid request: not a JSON-RPC 2.0 request or notification"}
	}
	f := acp.Frame{Raw: trimmed, Method: m.Method, Params: m.Params}
	if len(m.ID) > 0 && string(m.ID) != "null" {
		if _, ok := requestKey(m.ID); !ok {
			return acp.Frame{}, &acp.RPCError{Code: acp.CodeInvalidRequest, Message: "invalid request: the id must be a string or a number"}
		}
		f.ID = m.ID
	}
	return f, nil
}

// remoteHeaders checks the request metadata headers against the body
// before anything is dispatched (spec 2026-07-28,
// basic/transports/streamable-http: "Protocol Version Header", "Standard
// Request Headers", "Server Validation"). A missing MCP-Protocol-Version,
// Mcp-Method or (for tools/call, prompts/get, resources/read and a channel
// method that is named) Mcp-Name, an invalid value, or one that differs from the body is HeaderMismatch
// -32020. A protocol version this endpoint does not serve is answered first
// with UnsupportedProtocolVersionError -32022 listing the supported ones,
// so a legacy client (whose headers are of its own era) learns the
// version; the body's `_meta` version must then equal the header, and a
// request without one is malformed: invalid params -32602 (basic/index).
func remoteHeaders(r *http.Request, f acp.Frame, named bool) (map[string]json.RawMessage, *acp.RPCError) {
	mismatch := func(msg string) *acp.RPCError {
		return &acp.RPCError{Code: CodeHeaderMismatch, Message: "Header mismatch: " + msg}
	}
	version := r.Header.Get("MCP-Protocol-Version")
	switch {
	case version == "":
		return nil, mismatch("MCP-Protocol-Version is required")
	case !slices.Contains(ModernVersions, version):
		data, _ := json.Marshal(map[string]any{"supported": ModernVersions, "requested": version})
		return nil, &acp.RPCError{Code: CodeUnsupportedProtocolVersion,
			Message: "Unsupported protocol version: this endpoint serves only per-request _meta (2026-07-28); the initialize handshake is not served", Data: data}
	}
	method := r.Header.Get("Mcp-Method")
	switch {
	case method == "":
		return nil, mismatch("Mcp-Method is required")
	case method != f.Method:
		return nil, mismatch("Mcp-Method does not match the body's method")
	}
	p, alias := mirroredParams(f.Params)
	switch {
	case alias == nil:
	case alias.member == "_meta":
		return nil, alias.invalidParams()
	default:
		// The body's mirrored member is ambiguous: no header matches it.
		return nil, mismatch(alias.message())
	}
	// Mcp-Name mirrors params.name or params.uri ("Standard Request Headers").
	var source json.RawMessage
	field := ""
	switch f.Method {
	case "tools/call", "prompts/get":
		source, field = p.Name, "params.name"
	case "resources/read":
		source, field = p.URI, "params.uri"
	default:
		if named {
			source, field = p.Name, "params.name"
		}
	}
	if field != "" {
		header := r.Header.Get("Mcp-Name")
		name, ok := headerValue(header)
		var body string
		switch {
		case header == "":
			return nil, mismatch("Mcp-Name is required for " + f.Method)
		case !ok:
			return nil, mismatch("Mcp-Name is not a valid header value")
		case json.Unmarshal(source, &body) != nil || name != body:
			return nil, mismatch("Mcp-Name does not match the body's " + field)
		}
	}
	raw, set := p.Meta[metaProtocolVersion]
	if !set {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params: _meta must contain " + metaProtocolVersion}
	}
	var bodyVersion string
	if json.Unmarshal(raw, &bodyVersion) != nil || bodyVersion != version {
		return nil, mismatch("MCP-Protocol-Version does not match the body's _meta " + metaProtocolVersion)
	}
	return p.Meta, nil
}

// headerValue decodes a header value that may use the Base64 sentinel
// form "=?base64?...?=" (streamable-http, "Value Encoding").
func headerValue(v string) (string, bool) {
	if strings.HasPrefix(v, "=?base64?") && strings.HasSuffix(v, "?=") && len(v) >= len("=?base64??=") {
		b, err := base64.StdEncoding.DecodeString(v[len("=?base64?") : len(v)-len("?=")])
		return string(b), err == nil
	}
	for _, c := range v {
		if c < 0x20 && c != '\t' || c > 0x7e {
			return "", false
		}
	}
	return v, true
}

// writeRPC writes one JSON-RPC response.
func writeRPC(w http.ResponseWriter, status int, id json.RawMessage, result any, rpcErr *acp.RPCError) {
	if id == nil {
		id = json.RawMessage("null")
	}
	out := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		out["error"] = rpcErr
	} else {
		out["result"] = result
	}
	body, err := json.Marshal(out)
	if err != nil {
		body, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id,
			"error": &acp.RPCError{Code: acp.CodeInternalError, Message: "internal error: the result does not encode"}})
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func remoteError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string) {
	writeRPC(w, status, id, nil, &acp.RPCError{Code: code, Message: message})
}

func plain(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, message+"\n")
}

// sse is the response of an events stream on the endpoint: a Server-Sent
// Events stream, each message one JSON-RPC message in a data frame (the
// spec's "Push-Based Delivery"), opened by the first one. Each message
// must be written in events.StreamWrite.
type sse struct {
	w       http.ResponseWriter
	started bool
	failed  error
}

func (s *sse) notify(ctx context.Context, method string, params any) error {
	if ctx.Err() != nil {
		return acp.ErrNotWritten
	}
	return s.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// write sends one message; after a failure nothing more is written.
func (s *sse) write(msg any) error {
	if s.failed != nil {
		return s.failed
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	rc := http.NewResponseController(s.w)
	if err := rc.SetWriteDeadline(time.Now().Add(events.StreamWrite)); err != nil {
		s.failed = err
		return err
	}
	if !s.started {
		s.w.Header().Set("Content-Type", "text/event-stream")
		s.w.Header().Set("Cache-Control", "no-cache")
		s.w.WriteHeader(http.StatusOK)
		s.started = true
	}
	if _, err := fmt.Fprintf(s.w, "event: message\ndata: %s\n\n", body); err != nil {
		s.failed = err
		return err
	}
	if err := rc.Flush(); err != nil {
		s.failed = err
		return err
	}
	return nil
}
