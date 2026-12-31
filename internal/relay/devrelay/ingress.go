package devrelay

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
)

// The ingress, as the Cloudflare relay serves it: an open service,
// nothing is registered. The Mac opens its ingress with the secret whose
// SHA-256 is the id; public HTTPS requests under /o/{id}/ go to it as
// KindHTTP frames. The limits are those of relay/src/protocol.ts; both
// tests read internal/relay/testdata/ingress-limits.json.
const (
	IngressMaxBody     = 1 << 20
	IngressMaxHead     = 16 << 10
	IngressMaxInFlight = 32
	// Requests per minute, per ingress id and per client address (token
	// buckets of that burst, refilled over a minute).
	IngressPerID      = 600
	IngressPerAddress = 300
	// The Mac's head must come within IngressHeadTimeout; a request
	// lives at most IngressMaxRequest (an SSE stream then ends).
	IngressHeadTimeout = 120 * time.Second
	IngressMaxRequest  = 600 * time.Second
	// IngressMaxBacklog bounds the answer's bytes the relay holds for a
	// client that reads slower than the Mac sends.
	IngressMaxBacklog = 1 << 20
)

// ingressBacklogFrames bounds the frames the relay holds for one answer.
const ingressBacklogFrames = 256

var (
	ingressSocketPath = regexp.MustCompile(`^/v1/ingress/([0-9a-f]{64})$`)
	ingressPublicPath = regexp.MustCompile(`^/o/([0-9a-f]{64})(/.*)?$`)
	ingressWellKnown  = regexp.MustCompile(`^/\.well-known/(oauth-protected-resource|oauth-authorization-server|openid-configuration)/o/([0-9a-f]{64})(/.*)?$`)
)

// IngressPath reads a public request's path: the ingress id and the path
// the Mac gets. `/o/{id}/rest` gives `/rest`; the well-known forms that
// RFC 8414 and RFC 9728 build for an issuer or a resource under the prefix,
// `/.well-known/{name}/o/{id}/rest`, give `/.well-known/{name}/rest`.
func IngressPath(path string) (id, forward string, ok bool) {
	if m := ingressPublicPath.FindStringSubmatch(path); m != nil {
		return m[1], "/" + strings.TrimPrefix(m[2], "/"), true
	}
	if m := ingressWellKnown.FindStringSubmatch(path); m != nil {
		return m[2], "/.well-known/" + m[1] + m[3], true
	}
	return "", "", false
}

// hopByHop are the fields of one connection (RFC 9110 7.6.1), which a
// proxy does not forward.
var hopByHop = []string{"connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "proxy-connection", "te", "trailer", "transfer-encoding", "upgrade"}

// ForwardRequest gives the request fields the Mac gets, in
// lower case and name order: no hop-by-hop field or one that Connection
// names; no host (the head's own field) or content-length (the Mac counts
// the body); no cookie, since the relay's origin is shared by every
// owner; and none of the relay's own (cf-*, x-forwarded-*, x-real-ip,
// forwarded, cdn-loop, cuejack-*).
func ForwardRequest(fields []relay.Field) []relay.Field {
	drop := dropped(fields)
	out := []relay.Field{}
	for _, f := range fields {
		n := f[0]
		if drop[n] || n == "host" || n == "content-length" || n == "cookie" || n == "x-real-ip" || n == "forwarded" || n == "cdn-loop" ||
			strings.HasPrefix(n, "cf-") || strings.HasPrefix(n, "x-forwarded-") || strings.HasPrefix(n, "cuejack-") {
			continue
		}
		out = append(out, f)
	}
	return out
}

// IngressSandbox is the policy every answer gets: the relay's origin
// serves every owner's pages, so a page runs in an opaque origin and
// reaches no other owner's.
const IngressSandbox = "sandbox allow-forms allow-scripts"

// ForwardResponse gives the answer's fields the client gets: no
// hop-by-hop field or one that Connection names, no content-length (the
// relay streams), no set-cookie; and the sandbox policy.
func ForwardResponse(fields []relay.Field) []relay.Field {
	drop := dropped(fields)
	out := []relay.Field{}
	for _, f := range fields {
		if n := strings.ToLower(f[0]); !drop[n] && n != "content-length" && n != "set-cookie" {
			out = append(out, relay.Field{n, f[1]})
		}
	}
	return append(out, relay.Field{"content-security-policy", IngressSandbox})
}

func dropped(fields []relay.Field) map[string]bool {
	drop := map[string]bool{}
	for _, n := range hopByHop {
		drop[n] = true
	}
	for _, f := range fields {
		if strings.EqualFold(f[0], "connection") {
			for _, n := range strings.Split(f[1], ",") {
				drop[strings.ToLower(strings.TrimSpace(n))] = true
			}
		}
	}
	return drop
}

// fieldsOf gives a request's fields as the Workers runtime does: lower
// case, in name order, repeats joined by ", ".
func fieldsOf(h http.Header) []relay.Field {
	out := []relay.Field{}
	for name, values := range h {
		out = append(out, relay.Field{strings.ToLower(name), strings.Join(values, ", ")})
	}
	slices.SortFunc(out, func(a, b relay.Field) int { return strings.Compare(a[0], b[0]) })
	return out
}

// ingressMac is the live ingress socket of an id and its requests. Its
// upgrade runs as a candidate, as a room's host.
type ingressMac struct {
	seq     uint64 // its candidate's
	conn    *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	pending map[[relay.ChannelIDSize]byte]*exchange
}

// exchange is one request in flight. It holds a slot from its
// admission until the Mac's last frame for it (end or reset) or the end
// of the socket. events are the Mac's frames of its answer, bounded; fail
// ends the client's side with status and reason when it ends before the
// head. timer is the Mac's deadline: for its head, or for its answer to
// the relay's reset; past it the Mac is stalled.
type exchange struct {
	events    chan event
	queued    int
	head      bool
	fail      chan struct{}
	failed    bool
	status    int
	reason    string
	resetSent bool
	timer     *time.Timer
}

type event struct {
	op      byte
	payload []byte
}

// failLocked ends x's client side without an answer: before its head the
// client gets status and reason.
func (x *exchange) failLocked(status int, reason string) {
	if !x.failed {
		x.failed, x.status, x.reason = true, status, reason
		close(x.fail)
	}
}

// ConsentPath is the consent page's path at the Mac (oauth.PathAuthorize).
// While the Mac is away, a GET of it gets ReconnectingPage instead of the
// plain refusal. The page is that of relay/src/protocol.ts.
const ConsentPath = "/authorize"

const ReconnectingPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="2">
<title>Reconnecting to your computer</title>
<style>body{margin:0;font-family:-apple-system,system-ui,sans-serif;color:#111;text-align:center;padding:56px 28px}p{color:#555}</style>
</head><body><h1>Reconnecting to your computer…</h1><p>This page tries again every 2 seconds.</p></body></html>
`

const (
	macAway  = "the computer is not connected"
	macEnded = "the computer's connection ended"
)

// refuseAway refuses a request the Mac cannot take: a page's GET whose Mac
// is away (not connected, or its socket ended before the answer) gets
// ReconnectingPage.
func refuseAway(w http.ResponseWriter, page bool, status int, reason string) {
	if !page || reason != macAway && reason != macEnded {
		refuse(w, status, reason, 0)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "2")
	w.Header().Set("Content-Security-Policy", IngressSandbox)
	w.WriteHeader(http.StatusServiceUnavailable)
	io.WriteString(w, ReconnectingPage)
}

func refuse(w http.ResponseWriter, status int, reason string, retryAfter int) {
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
	http.Error(w, reason, status)
}

// serveIngressMac admits a Mac's ingress socket: the secret
// must prove the id, and its address is within the limits of room opens,
// which it shares.
func (s *Server) serveIngressMac(w http.ResponseWriter, r *http.Request, id string) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		refuse(w, http.StatusUpgradeRequired, "WebSocket upgrade required", 0)
		return
	}
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(RoomOf(secret)), []byte(id)) != 1 {
		refuse(w, http.StatusUnauthorized, "ingress secret refused", 0)
		return
	}
	addr := addressOf(r.RemoteAddr)
	if reason, retry := s.open(addr); reason != "" {
		refuse(w, http.StatusTooManyRequests, reason, retry)
		return
	}
	defer s.release(addr)
	key := "ingress/" + id
	c := s.propose(key)
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		s.mu.Lock()
		s.settleLocked(key, c)
		s.mu.Unlock()
		return
	}
	conn.SetReadLimit(relay.MaxFrame)
	ctx, cancel := context.WithCancel(context.Background())
	m := &ingressMac{seq: c.seq, conn: conn, ctx: ctx, cancel: cancel, pending: map[[relay.ChannelIDSize]byte]*exchange{}}
	s.mu.Lock()
	if s.ingress == nil {
		s.ingress = map[string]*ingressMac{}
	}
	old := s.ingress[id]
	live := old == nil || old.seq < m.seq
	if live {
		s.ingress[id] = m
	}
	s.settleLocked(key, c)
	s.mu.Unlock()
	if !live {
		// A later ingress socket is live already: it replaced this one.
		cancel()
		conn.Close(websocket.StatusPolicyViolation, "replaced")
		return
	}
	if old != nil {
		s.endIngress(id, old, websocket.StatusPolicyViolation, "replaced")
	}
	defer s.endIngress(id, m, websocket.StatusNormalClosure, "")
	age := time.AfterFunc(s.socketAge(), func() { s.endIngress(id, m, websocket.StatusNormalClosure, "socket age limit") })
	defer age.Stop()
	budget := newBucket(true, s.now())
	for {
		typ, frame, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if !budget.spend(s.now()) {
			conn.Close(websocket.StatusPolicyViolation, "frame rate limit")
			return
		}
		if typ != websocket.MessageBinary {
			conn.Close(websocket.StatusUnsupportedData, "binary frames only")
			return
		}
		rid, op, payload, ok := relay.ParseHTTP(frame)
		if !ok {
			conn.Close(websocket.StatusPolicyViolation, "bad ingress frame")
			return
		}
		s.fromMac(m, rid, op, payload)
	}
}

// fromMac hands one of the Mac's frames to its request without waiting.
// The Mac's head stops its deadline; its end or reset frees the slot. A
// frame out of order or past the backlog fails the request and resets it
// at the Mac; a frame of no request, or of a request whose client side
// ended, is dropped.
func (s *Server) fromMac(m *ingressMac, id [relay.ChannelIDSize]byte, op byte, payload []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := m.pending[id]
	if x == nil {
		return
	}
	if op == relay.HTTPEnd || op == relay.HTTPReset {
		x.timer.Stop()
		delete(m.pending, id)
	}
	if x.failed {
		return
	}
	bad := (op == relay.HTTPHead) == x.head && op != relay.HTTPReset
	if bad || len(x.events) == cap(x.events) || x.queued+len(payload) > IngressMaxBacklog {
		x.failLocked(http.StatusBadGateway, "the computer failed the request")
		if m.pending[id] == x {
			s.resetLocked(m, id, x)
		}
		return
	}
	if op == relay.HTTPHead {
		x.head = true
		x.timer.Stop()
	}
	x.queued += len(payload)
	x.events <- event{op, payload}
}

// resetLocked tells the Mac that x ended without its answer, once, and
// waits for the Mac's reset (its slot stays until then) for the head
// timeout; the write has the same deadline. The request's handler does
// not wait for the write.
func (s *Server) resetLocked(m *ingressMac, id [relay.ChannelIDSize]byte, x *exchange) {
	if x.resetSent {
		return
	}
	x.resetSent = true
	x.timer.Reset(s.ingressHeadTimeout())
	go func() {
		ctx, cancel := context.WithTimeout(m.ctx, s.ingressHeadTimeout())
		defer cancel()
		_ = m.conn.Write(ctx, websocket.MessageBinary, relay.HTTPFrame(id, relay.HTTPReset, nil))
	}()
}

// stalled ends a Mac that did not answer a request in time: its head, or
// its reset after the relay's. The socket closes at once, and with it
// every frame still queued for it; the Mac opens it again.
func (s *Server) stalled(sid string, m *ingressMac, x *exchange) {
	s.mu.Lock()
	x.failLocked(http.StatusGatewayTimeout, "the computer did not answer in time")
	s.mu.Unlock()
	s.endIngress(sid, m, websocket.StatusNormalClosure, "")
}

// endIngress ends an ingress socket and fails its requests.
func (s *Server) endIngress(id string, m *ingressMac, code websocket.StatusCode, reason string) {
	s.mu.Lock()
	if s.ingress[id] == m {
		delete(s.ingress, id)
	}
	for rid, x := range m.pending {
		x.timer.Stop()
		x.failLocked(http.StatusBadGateway, macEnded)
		delete(m.pending, rid)
	}
	s.mu.Unlock()
	if code == websocket.StatusNormalClosure && reason == "" {
		m.cancel()
		m.conn.CloseNow()
		return
	}
	// The socket's reader ends with the close, then ends it normally.
	go m.conn.Close(code, reason)
}

// spendRate takes one request from the bucket of key in rates.
func (s *Server) spendRate(rates map[string]*bucket, key string, perMinute float64) bool {
	b := rates[key]
	if b == nil {
		b = &bucket{rate: perMinute / 60, burst: perMinute, tokens: perMinute, at: s.now()}
		rates[key] = b
	}
	return b.spend(s.now())
}

// serveIngressRequest forwards one public request to the Mac's ingress
// socket and its answer back.
func (s *Server) serveIngressRequest(w http.ResponseWriter, r *http.Request, sid, forward string) {
	s.mu.Lock()
	if s.addressRates == nil {
		s.addressRates, s.idRates = map[string]*bucket{}, map[string]*bucket{}
	}
	byAddress := s.spendRate(s.addressRates, addressOf(r.RemoteAddr), IngressPerAddress)
	byID := byAddress && s.spendRate(s.idRates, sid, IngressPerID)
	s.mu.Unlock()
	if byID && !s.waitHost(r.Context(), "ingress/"+sid) {
		return
	}
	s.mu.Lock()
	m := s.ingress[sid]
	s.mu.Unlock()
	page := r.Method == http.MethodGet && forward == ConsentPath
	switch {
	case !byAddress:
		refuse(w, http.StatusTooManyRequests, "too many requests from this address", 60)
		return
	case !byID:
		refuse(w, http.StatusTooManyRequests, "too many requests for this computer", 60)
		return
	case m == nil:
		refuseAway(w, page, http.StatusServiceUnavailable, macAway)
		return
	}
	path := forward
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	head, err := json.Marshal(relay.RequestHead{Method: r.Method, Host: r.Host, Path: path, Header: ForwardRequest(fieldsOf(r.Header))})
	if err != nil || len(head) > IngressMaxHead {
		refuse(w, http.StatusRequestHeaderFieldsTooLarge, "request header fields too large", 0)
		return
	}
	if r.ContentLength > IngressMaxBody {
		refuse(w, http.StatusRequestEntityTooLarge, "request body too large", 0)
		return
	}
	// Admission first: the request holds a slot while its body is read.
	var rid [relay.ChannelIDSize]byte
	rand.Read(rid[:])
	x := &exchange{events: make(chan event, ingressBacklogFrames), fail: make(chan struct{})}
	s.mu.Lock()
	switch {
	case s.ingress[sid] != m:
		s.mu.Unlock()
		refuseAway(w, page, http.StatusServiceUnavailable, macAway)
		return
	case len(m.pending) >= IngressMaxInFlight:
		s.mu.Unlock()
		refuse(w, http.StatusServiceUnavailable, "too many requests in flight", 5)
		return
	}
	// The Mac's deadline starts when the request is sent; until then the
	// timer is stopped.
	x.timer = time.AfterFunc(time.Hour, func() { s.stalled(sid, m, x) })
	x.timer.Stop()
	m.pending[rid] = x
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		if m.pending[rid] == x {
			delete(m.pending, rid)
		}
		s.mu.Unlock()
	}
	// The body is read under the head timeout from the admission, and its
	// limit holds while it is read.
	start := time.Now()
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(start.Add(s.ingressHeadTimeout()))
	body, err := io.ReadAll(io.LimitReader(r.Body, IngressMaxBody+1))
	switch {
	case err != nil:
		// The deadline stays, so the server does not wait for the rest.
		release()
		w.Header().Set("Connection", "close")
		refuse(w, http.StatusRequestTimeout, "request body too slow", 0)
		return
	case len(body) > IngressMaxBody:
		release()
		w.Header().Set("Connection", "close")
		refuse(w, http.StatusRequestEntityTooLarge, "request body too large", 0)
		return
	}
	_ = rc.SetReadDeadline(time.Time{})
	life, cancel := context.WithDeadline(r.Context(), start.Add(s.ingressMaxRequest()))
	defer cancel()
	s.mu.Lock()
	if x.failed {
		s.mu.Unlock()
		refuseAway(w, page, x.status, x.reason)
		return
	}
	x.timer.Reset(s.ingressHeadTimeout())
	s.mu.Unlock()
	// The writes of the request have their own bound, the head timeout
	// within the request's life, kept by the handler: the Mac's answer
	// stops x's timer and frees x, and it can come before every frame is
	// written. A Mac that does not read past it is stalled, which fails
	// the request (504) before it ends the socket (its context), so the
	// write fails after the stall is recorded. Any other failed write
	// ends the socket and fails the request, also one the Mac's answer
	// already freed.
	frames := []event{{relay.HTTPHead, head}}
	for b := body; len(b) > 0; b = b[min(len(b), relay.MaxHTTPChunk):] {
		frames = append(frames, event{relay.HTTPBody, b[:min(len(b), relay.MaxHTTPChunk)]})
	}
	frames = append(frames, event{relay.HTTPEnd, nil})
	sending := time.AfterFunc(min(s.ingressHeadTimeout(), time.Until(start.Add(s.ingressMaxRequest()))), func() { s.stalled(sid, m, x) })
	for _, f := range frames {
		if m.conn.Write(m.ctx, websocket.MessageBinary, relay.HTTPFrame(rid, f.op, f.payload)) != nil {
			sending.Stop()
			s.endIngress(sid, m, websocket.StatusNormalClosure, "")
			s.mu.Lock()
			x.failLocked(http.StatusBadGateway, macEnded)
			s.mu.Unlock()
			refuseAway(w, page, x.status, x.reason)
			return
		}
	}
	sending.Stop()
	// abandon ends the client's side and resets the request at the Mac.
	abandon := func(status int, reason string) {
		s.mu.Lock()
		x.failLocked(status, reason)
		if m.pending[rid] == x {
			s.resetLocked(m, rid, x)
		}
		s.mu.Unlock()
	}
	var e event
	select {
	case e = <-x.events:
	case <-x.fail:
		refuseAway(w, page, x.status, x.reason)
		return
	case <-life.Done():
		// The client left (it reads nothing more) or the request's life
		// ended before the Mac's head.
		abandon(http.StatusGatewayTimeout, "the computer did not answer in time")
		refuse(w, http.StatusGatewayTimeout, "the computer did not answer in time", 0)
		return
	}
	var rh relay.ResponseHead
	if e.op != relay.HTTPHead || json.Unmarshal(e.payload, &rh) != nil || rh.Status < 200 || rh.Status > 599 {
		abandon(http.StatusBadGateway, "the computer failed the request")
		refuse(w, http.StatusBadGateway, "the computer failed the request", 0)
		return
	}
	s.taken(x, e)
	for _, f := range ForwardResponse(rh.Header) {
		w.Header().Add(f[0], f[1])
	}
	w.WriteHeader(rh.Status)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	for {
		select {
		case e = <-x.events:
		case <-x.fail:
			panic(http.ErrAbortHandler)
		case <-life.Done():
			abandon(http.StatusGatewayTimeout, "the computer did not answer in time")
			panic(http.ErrAbortHandler)
		}
		s.taken(x, e)
		switch e.op {
		case relay.HTTPBody:
			if _, err := w.Write(e.payload); err != nil {
				abandon(http.StatusBadGateway, "the client left")
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		case relay.HTTPEnd:
			return
		default:
			panic(http.ErrAbortHandler)
		}
	}
}

// taken releases an event's bytes from the backlog.
func (s *Server) taken(x *exchange, e event) {
	s.mu.Lock()
	x.queued -= len(e.payload)
	s.mu.Unlock()
}

func (s *Server) ingressHeadTimeout() time.Duration {
	if s.IngressHeadTimeout > 0 {
		return s.IngressHeadTimeout
	}
	return IngressHeadTimeout
}

func (s *Server) ingressMaxRequest() time.Duration {
	if s.IngressMaxRequest > 0 {
		return s.IngressMaxRequest
	}
	return IngressMaxRequest
}
