package federation

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/wire"
)

// Protocol is the Noise prologue label of a federation channel: a table
// or phone peer never completes a federation handshake, nor one of it.
const Protocol = "cuejack-federation/v1"

// DirectPath is the federation channel's path on B's direct listener: a
// WebSocket of relay frames, as the room's.
const DirectPath = "/v1/federation"

// A Client is A's connection to one machine B: the federation API as
// HTTP/2 without TLS over the pairing's kept transport, no redirect.
// Every request names the machine A expects (target) and A's own machine
// id (source).
type Client struct {
	http   *http.Client
	target string
	source string
}

// ErrRedirect: B answered with a redirect, which is never followed.
var ErrRedirect = errors.New("the machine answered with a redirect; federation follows none")

// A StatusError is B's refusal of a request that reached it: its body
// was exactly one whole refusal document (refusalOf, the only maker of
// one). A body that is not is an *AnswerError.
type StatusError struct {
	Status int
	Refusal
	// Reason is a refusal's stable reason: a pairing's (expired, revoked,
	// conflict), an owner document's (OwnerReasonTooLarge) or a file's
	// (ReasonFilesMissing).
	Reason string
}

// FilesMissing says whether err is B's whole refusal files_missing with
// the status and code its route gives (404 not_found for a pull, 409
// conflict for a request): nothing of the request was written, or B
// gives the file no longer. Any other failure says nothing of either.
func FilesMissing(err error, status int, code string) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Reason == ReasonFilesMissing && se.Status == status && se.Code == code
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("the machine refused the request (%d %s)", e.Status, e.Code)
	}
	return fmt.Sprintf("the machine refused the request (%d %s): %s", e.Status, e.Code, e.Message)
}

// A VersionError is an answer of another wire version: B runs another
// build, and nothing of its answer was read. It is no proof of what B did
// with the request: a write that got it has an unknown outcome. Only the
// health read, before any byte of a write, decides that a forward waits.
type VersionError struct {
	// Peer is B's version as its answer named it, "" for none.
	Peer string
}

// PeerOlder says whether B is the older side: it needs a newer Cuejack;
// else this machine does.
func (e *VersionError) PeerOlder() bool { return wire.Older(e.Peer) }

func (e *VersionError) Error() string {
	if e.PeerOlder() {
		return fmt.Sprintf("the machine runs an older Cuejack (wire version %s, this computer %s): it needs a newer Cuejack", cmp.Or(e.Peer, "none"), API)
	}
	return fmt.Sprintf("the machine runs a newer Cuejack (wire version %s, this computer %s): this computer needs a newer Cuejack", e.Peer, API)
}

// HostAway says whether err is the relay's answer that the machine's
// Cuejack is not connected to its room: a dial refused 503 or a channel
// closed with the reason "host away".
func HostAway(err error) bool {
	var re *connector.RoomError
	return errors.As(err, &re) && re.Reason == "host away"
}

// A Room is B's federation room as A dials it: the room's URL at B's
// relay, B's key (the pin) and A's key of the pairing.
type Room struct {
	URL     string
	HostKey *ecdh.PublicKey
	Key     *ecdh.PrivateKey
}

// dial opens one federation channel to the room: a player socket that
// pings the relay, Noise IK to the pinned key, and the carrier. confirm
// is the gate of the relay candidate of a race; nil confirms.
func (r Room) dial(ctx context.Context, confirm func() bool) (*Carrier, error) {
	ctx, cancel := context.WithTimeout(ctx, relay.HandshakeTimeout)
	defer cancel()
	conn, err := connector.DialRoom(ctx, connector.Player{URL: r.URL, HostKey: r.HostKey, Key: r.Key, Protocol: Protocol,
		KeepAlive: true, Confirm: confirm})
	if err != nil {
		return nil, err
	}
	return NewCarrier(conn), nil
}

// Bounds of one channel's calls.
const (
	// MaxWork is the most requests B's federation API works on at once,
	// over all its channels; one more is 503.
	MaxWork = 64
	// MaxCalls is the most calls one pairing has in flight on its kept
	// transport; one more waits, with its own context. It is what B can
	// work on at once: a call past it could only get B's 503. It must
	// stay below both stream limits the transport knows: B's MaxStreams
	// and the 100 streams Go assumes before B's SETTINGS arrive
	// (preSettingsStreams), so the callers alone never fill a limit
	// (Transport).
	MaxCalls = MaxWork
	// MaxStreams is the stream limit B's federation server advertises
	// for one channel (SETTINGS_MAX_CONCURRENT_STREAMS).
	MaxStreams = 250
	// preSettingsStreams is a connection's stream limit in Go's HTTP/2
	// client until the peer's SETTINGS arrive
	// (net/http/internal/http2, initialMaxConcurrentStreams).
	preSettingsStreams = 100
)

// HTTP/2 liveness of the kept transport's connection, by Live's numbers:
// Live pings every connector.PingInterval and ends a socket that received
// nothing for connector.Silence. The socket's pongs prove only the socket
// (on the relay route they come from the relay, not from B), so the
// connection on it has the same rule for B's HTTP/2 layer.
const (
	// PingAfter is how long the connection may receive no frame before
	// the transport sends an HTTP/2 PING.
	PingAfter = connector.PingInterval
	// PingWait is how long that PING may stay unanswered before the
	// connection ends: with PingAfter, connector.Silence after the last
	// frame.
	PingWait = connector.Silence - connector.PingInterval
)

// A Transport is the kept transport of one pairing: HTTP/2 without TLS on
// one channel that its dial opens (Dialer.Dial: a direct address or the
// room), again after a drop; no proxy. A connection that received no
// frame for PingAfter sends an HTTP/2 PING and ends when B does not
// answer it in PingWait: B's HTTP/2 layer is then gone, whatever the
// socket below still answers.
//
// It holds one connection that takes new requests, and dials only when it
// has none: at the first call, after its connection ended, or while that
// one drains after a GOAWAY. The route race's owner contract rests on
// this: a dial is one race, and a race retires the channel before it.
// Three things give it. MaxConnsPerHost makes requests that find no
// connection wait for one dial. StrictMaxConcurrentRequests makes a
// request that finds the connection at the peer's stream limit wait for a
// free stream on it; without it the transport opens a second connection
// for load and later sends new requests on the first one again. And
// RoundTrip admits at most MaxCalls calls at once: Go's queue at the
// stream limit stops while the callers that hold the connection, plus the
// cancelled streams whose PING B did not answer yet, fill the limit, so
// the callers alone never do. With such unanswered resets past the rest
// of the limit the callers wait for B's PING answer; a B that answers no
// PING loses the connection by the liveness rule (PingAfter, PingWait),
// and the next request dials.
//
// The idle close is the Transport's own (Idle), from its count of calls
// in flight. The http.Transport's IdleConnTimeout must stay zero:
// net/http reads it also against the time an HTTP/2 connection entered
// its idle list, which a shared connection never leaves, so
// IdleConnTimeout after a channel's birth every new request dials again
// while the old channel still serves. The new channel is then closed
// unused at once, and each new request waits for a race.
//
// A retire (Better) is the one other way its connection stops taking new
// requests, as after a GOAWAY: new calls go to a new pool, whose first
// call dials (one race), and the old pool's connection is closed when its
// last call ended.
type Transport struct {
	// Idle closes the channel when no call was in flight for that long;
	// zero never closes it for idleness. Set it before the first call.
	Idle time.Duration
	// Better, when set, is asked as a call begins, unless a retire still
	// waits for its race: true retires the channel for new requests. It
	// must not block. Set it before the first call.
	Better func() bool
	// slots holds one entry per call in flight.
	slots chan struct{}
	dial  func(context.Context) (net.Conn, error)
	// closing counts CloseIdleConnections calls in progress: a channel
	// they close says "local close"; idling counts the idle closes: a
	// channel they close says "idle"; draining counts the closes of a
	// retired pool: "drain".
	closing, idling, draining atomic.Int32

	// mu guards calls, period, timer, cur and retiring, and is held
	// through the idle close, so a call that starts meanwhile finds the
	// channel closed, not one that net/http forgot while it still
	// serves. period numbers the idle periods: a call's begin ends the
	// current one, and a callback closes only for the period that armed
	// it (a started AfterFunc survives Stop and Reset).
	mu     sync.Mutex
	calls  int
	period uint64
	timer  *time.Timer
	// cur is the pool that takes new calls; retiring: a retire's new
	// pool did not finish its first dial yet.
	cur      *pool
	retiring bool

	// beforeIdleClose, when set, runs as an idle callback starts, before
	// it takes mu: a test's scheduling barrier.
	beforeIdleClose func()
}

// A pool is one http.Transport of the kept transport: at most one
// connection that takes new requests. A retired pool takes no new call;
// its connections close when its last call ended.
type pool struct {
	*http.Transport
	// calls, retired, drained and conn are guarded by the Transport's
	// mu. drained: retired and its last call ended; a dial that returns
	// later is closed at once. conn is its newest connection: with
	// MaxConnsPerHost 1 an older one took no new request and ended with
	// its streams.
	calls            int
	retired, drained bool
	conn             net.Conn
}

// CloseIdleConnections closes the idle connection, a local close.
func (t *Transport) CloseIdleConnections() {
	t.closing.Add(1)
	defer t.closing.Add(-1)
	t.mu.Lock()
	cur := t.cur
	t.mu.Unlock()
	cur.CloseIdleConnections()
}

// begin counts a call in flight: it ends the idle period. It retires
// the current pool when Better says so, and returns the pool of the
// call.
func (t *Transport) begin() *pool {
	t.mu.Lock()
	t.calls++
	t.period++
	if t.timer != nil {
		t.timer.Stop()
	}
	var drained net.Conn
	if t.Better != nil && !t.retiring && t.Better() {
		old := t.cur
		old.retired = true
		t.cur, t.retiring = t.newPool(), true
		drained = old.drainLocked()
	}
	p := t.cur
	p.calls++
	t.mu.Unlock()
	t.drain(drained)
	return p
}

// end counts a call's end on p: the last one starts an idle period and
// its bound, and the last one on a retired pool closes its connections.
func (t *Transport) end(p *pool) {
	t.mu.Lock()
	t.calls--
	p.calls--
	drained := p.drainLocked()
	if t.calls == 0 && t.Idle > 0 {
		t.period++
		n := t.period
		t.timer = time.AfterFunc(t.Idle, func() { t.idleClose(n) })
	}
	t.mu.Unlock()
	t.drain(drained)
}

// drainLocked marks a retired pool without calls drained and returns
// its connection to close; nil when it is not. The caller holds mu.
func (p *pool) drainLocked() net.Conn {
	if !p.retired || p.drained || p.calls > 0 {
		return nil
	}
	p.drained = true
	c := p.conn
	p.conn = nil
	return c
}

// drain closes the connection of a drained pool; nil is nothing. No
// call runs on it and none can begin, so nothing waits for it.
func (t *Transport) drain(c net.Conn) {
	if c == nil {
		return
	}
	t.draining.Add(1)
	defer t.draining.Add(-1)
	c.Close()
}

// idleClose closes the channel when the idle period p is still the
// current one. A call that begins meanwhile waits for it: at most the
// carrier's close bound.
func (t *Transport) idleClose(p uint64) {
	if t.beforeIdleClose != nil {
		t.beforeIdleClose()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if p != t.period {
		// A call began after this period started.
		return
	}
	t.idling.Add(1)
	defer t.idling.Add(-1)
	t.cur.CloseIdleConnections()
}

// NewTransport is the kept transport of one pairing over dial.
func NewTransport(dial func(context.Context) (net.Conn, error)) *Transport {
	t := &Transport{slots: make(chan struct{}, MaxCalls), dial: dial}
	t.cur = t.newPool()
	return t
}

// newPool is a new http.Transport over the transport's dial. Its first
// dial that returns ends a retire's wait.
func (t *Transport) newPool() *pool {
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	p := &pool{}
	p.Transport = &http.Transport{
		Protocols:       &protos,
		Proxy:           nil,
		MaxConnsPerHost: 1,
		HTTP2: &http.HTTP2Config{StrictMaxConcurrentRequests: true,
			SendPingTimeout: PingAfter, PingTimeout: PingWait},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := t.dial(ctx)
			if o, ok := c.(interface{ ownedBy(*Transport) }); ok {
				o.ownedBy(t)
			}
			t.mu.Lock()
			late := err == nil && p.drained
			if err == nil && !late {
				p.conn = c
			}
			if p == t.cur {
				t.retiring = false
			}
			t.mu.Unlock()
			if late {
				// A dial of a pool that drained meanwhile: nothing would
				// close its connection.
				t.drain(c)
				return nil, errDrained
			}
			return c, err
		},
		MaxResponseHeaderBytes: 16 << 10,
	}
	return p
}

// errDrained: a retired pool's dial returned after its last call ended.
var errDrained = errors.New("federation: the channel was retired")

// RoundTrip sends req when fewer than MaxCalls calls are in flight, and
// else waits for one to end or for req's context: a waiting call holds
// nothing of the connection. A call is in flight from its admission
// until its round trip failed, its response body is closed, or its
// context ended, whichever is first; the context's end also ends its
// stream, so a reader that never closes holds its place no longer than
// its own deadline.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	select {
	case t.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	p := t.begin()
	var once sync.Once
	free := func() { once.Do(func() { <-t.slots; t.end(p) }) }
	res, err := p.RoundTrip(req)
	if err != nil {
		free()
		return nil, err
	}
	stop := context.AfterFunc(ctx, free)
	res.Body = &callBody{ReadCloser: res.Body, end: func() { stop(); free() }}
	return res, nil
}

// callBody ends its call's place when the body is closed.
type callBody struct {
	io.ReadCloser
	end func()
}

func (b *callBody) Close() error {
	err := b.ReadCloser.Close()
	b.end()
	return err
}

// NewClient calls B through rt. target is B's machine id, source A's.
func NewClient(rt http.RoundTripper, target, source string) *Client {
	return &Client{
		http:   &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { return ErrRedirect }},
		target: target, source: source,
	}
}

// base is the URL every request names: the channel decides where it
// goes, so the host is a constant.
const base = "http://federation"

// Pair calls B's pair route. A refusal with a reason (expired, revoked,
// conflict) is an answer with Reason set, not an error.
func (c *Client) Pair(ctx context.Context, in PairRequest) (PairAnswer, error) {
	var out PairAnswer
	err := c.Call(ctx, http.MethodPost, PairPath, "", "", in, &out)
	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusConflict && se.Reason != "" {
		return PairAnswer{Reason: se.Reason}, nil
	}
	return out, err
}

// PairBack sends A's invitation to pair back under epoch.
func (c *Client) PairBack(ctx context.Context, runtime, epoch string, in PairBack) (Receipt, error) {
	var out Receipt
	return out, c.Call(ctx, http.MethodPost, PairBackPath, runtime, epoch, in, &out)
}

// Health reads B's identity: machine id, epoch and runtime id.
func (c *Client) Health(ctx context.Context) (Health, error) {
	var out Health
	if err := c.Call(ctx, http.MethodGet, HealthPath, "", "", nil, &out); err != nil {
		return Health{}, err
	}
	if out.MachineID != c.target {
		return Health{}, fmt.Errorf("the machine answered as %s, not %s", out.MachineID, c.target)
	}
	return out, nil
}

// Owner reads B's owner document: all of it with since 0, else Unchanged
// while it is at since. An answer body over MaxOwner bytes, or B's refusal
// with the reason OwnerReasonTooLarge, is ErrOwnerTooLarge. The body must be
// exactly one document: a positive revision, or Unchanged at a nonzero since
// that it matches; anything else is ErrOwnerInvalid.
func (c *Client) Owner(ctx context.Context, runtime string, since int64) (OwnerDocument, error) {
	var raw []byte
	err := c.call(ctx, http.MethodGet, OwnerPath+"?since="+strconv.FormatInt(since, 10), runtime, "", nil, &raw, MaxOwner)
	var se *StatusError
	if errors.Is(err, errAnswerTooLarge) || errors.As(err, &se) && se.Reason == OwnerReasonTooLarge {
		return OwnerDocument{}, ErrOwnerTooLarge
	}
	if err != nil {
		return OwnerDocument{}, err
	}
	var out OwnerDocument
	if err := json.Unmarshal(raw, &out); err != nil {
		return OwnerDocument{}, fmt.Errorf("%w: %w", ErrOwnerInvalid, err)
	}
	valid := out.Revision > 0
	if out.Unchanged {
		valid = since > 0 && out.Revision == since && len(out.Entries) == 0
	}
	if !valid {
		return OwnerDocument{}, ErrOwnerInvalid
	}
	return out, nil
}

// errAnswerTooLarge: an answer body is over its limit.
var errAnswerTooLarge = errors.New("the answer is larger than its limit")

// Call sends one request with the admission headers: the target machine
// always, the runtime and epoch when given. in, when not nil, is the JSON
// body; out receives a 200 answer.
func (c *Client) Call(ctx context.Context, method, path, runtime, epoch string, in, out any) error {
	return c.call(ctx, method, path, runtime, epoch, in, out, MaxBody)
}

// call is Call with an answer of at most limit bytes: a longer one does
// not decode.
func (c *Client) call(ctx context.Context, method, path, runtime, epoch string, in, out any, limit int64) error {
	var body io.Reader
	raw, isRaw := in.([]byte)
	if isRaw {
		body = bytes.NewReader(raw)
	} else if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	ctx, sample := WithSample(ctx)
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	if isRaw {
		req.Header.Set("Content-Type", "application/octet-stream")
	} else if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(HeaderAPI, API)
	req.Header.Set(HeaderTargetMachine, c.target)
	req.Header.Set(HeaderSourceMachine, c.source)
	if runtime != "" {
		req.Header.Set(HeaderTargetRuntime, runtime)
	}
	if epoch != "" {
		req.Header.Set(HeaderEpoch, epoch)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	// Before any part of the answer is read.
	if v := res.Header.Get(HeaderAPI); v != API {
		return &VersionError{Peer: v}
	}
	if res.StatusCode != http.StatusOK {
		body, err := readBody(res.Body, MaxBody)
		return refusalOf(res.StatusCode, body, err)
	}
	// The span ends at the header: a 200 admits the round trip, whatever
	// the body then does.
	sample.Commit()
	if out == nil {
		return nil
	}
	if raw, ok := out.(*[]byte); ok {
		// The whole body, for the caller to decode.
		b, err := readBody(res.Body, limit)
		*raw = b
		return err
	}
	switch out.(type) {
	case *FilesHeld, *FileHeld:
		// What B holds of a file decides whether A sends a request: one
		// whole document read to a clean end, never a value before a cut.
		b, err := readBody(res.Body, limit)
		if err != nil {
			return err
		}
		return Decode(bytes.NewReader(b), out)
	}
	// The value only: B frees its slot when the answer starts, and the
	// caller goes on once it decoded it, before the stream's end.
	return json.NewDecoder(io.LimitReader(res.Body, limit)).Decode(out)
}

// readBody reads a whole answer body: at most limit bytes, to a clean
// end. A read that fails or is cut is an error; so is a body past limit
// (errAnswerTooLarge). Nothing of a failed read is returned.
func readBody(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errAnswerTooLarge
	}
	return b, nil
}

// An AnswerError is a refusal whose body is not one whole refusal
// document: a read that failed or was cut, a body past MaxBody, extra
// data, or fields of another form, twice or in conflict. Its status says
// nothing of what B did.
type AnswerError struct {
	Status int
	Err    error
}

func (e *AnswerError) Error() string {
	return fmt.Sprintf("the machine answered %d with a body that is not one whole refusal: %v", e.Status, e.Err)
}

func (e *AnswerError) Unwrap() error { return e.Err }

// refusalOf is the one reader of a refusal (a status other than 200):
// a *StatusError only when its whole body, read to a clean end within
// MaxBody (readErr nil), is exactly one refusal document; else an
// *AnswerError.
func refusalOf(status int, body []byte, readErr error) error {
	if readErr != nil {
		return &AnswerError{Status: status, Err: readErr}
	}
	r, err := parseRefusal(body)
	if err != nil {
		return &AnswerError{Status: status, Err: err}
	}
	r.Status = status
	return r
}

// parseRefusal reads exactly one refusal document: an object of "error"
// (an object of a non-empty string "code" and a string "message") and
// an optional string "reason", each key once, in exactly that spelling,
// and nothing after it.
func parseRefusal(body []byte) (*StatusError, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	var out StatusError
	var hasError bool
	err := walkObject(dec, func(key string) error {
		switch key {
		case "error":
			hasError = true
			var hasCode bool
			return walkObject(dec, func(key string) error {
				switch key {
				case "code":
					hasCode = true
					return readString(dec, &out.Code)
				case "message":
					return readString(dec, &out.Message)
				}
				return fmt.Errorf("unknown refusal field %q", key)
			}, func() error {
				if !hasCode || out.Code == "" {
					return errors.New("a refusal without a code")
				}
				return nil
			})
		case "reason":
			return readString(dec, &out.Reason)
		}
		return fmt.Errorf("unknown refusal field %q", key)
	}, func() error {
		if !hasError {
			return errors.New("a refusal without an error")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the refusal")
	}
	return &out, nil
}

// walkObject reads one JSON object from dec, calling field for each key
// with dec at its value; a key twice is an error. end checks the whole.
func walkObject(dec *json.Decoder, field func(string) error, end func() error) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return errors.New("a refusal that is not an object")
	}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := t.(string)
		if seen[key] {
			return fmt.Errorf("refusal field %q twice", key)
		}
		seen[key] = true
		if err := field(key); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	return end()
}

func readString(dec *json.Decoder, v *string) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	s, ok := t.(string)
	if !ok {
		return errors.New("a refusal field that is not a string")
	}
	*v = s
	return nil
}

// Providers reads what B offers to delegate with, and the grant's roots.
func (c *Client) Providers(ctx context.Context, runtime string) (Providers, error) {
	var out Providers
	return out, c.Call(ctx, http.MethodGet, ProvidersPath, runtime, "", nil, &out)
}

// Delegate sends a delegate request under the history epoch A accepts.
func (c *Client) Delegate(ctx context.Context, runtime, epoch string, in Delegate) (Receipt, error) {
	var out Receipt
	return out, c.Call(ctx, http.MethodPost, DelegatePath, runtime, epoch, in, &out)
}

// Tasks reads the link's tasks with these ids.
func (c *Client) Tasks(ctx context.Context, runtime string, ids []string, head bool) (Tasks, error) {
	var out Tasks
	q := url.Values{"ids": {strings.Join(ids, ",")}}
	if head {
		// A peer that does not know it ignores it and answers without heads.
		q.Set("head", "true")
	}
	return out, c.Call(ctx, http.MethodGet, TasksPath+"?"+q.Encode(), runtime, "", nil, &out)
}

// Settle resolves a request key under epoch: its receipt, or a refusal
// that the original can no longer pass.
func (c *Client) Settle(ctx context.Context, runtime, epoch, key string) (Receipt, error) {
	var out Receipt
	return out, c.Call(ctx, http.MethodPost, SettlePath(url.PathEscape(key)), runtime, epoch, nil, &out)
}

// Notices pulls the link's stream after a sequence under epoch, waiting up
// to wait seconds on B for the first notice.
func (c *Client) Notices(ctx context.Context, runtime, epoch string, after int64, wait int) (NoticePage, error) {
	var out NoticePage
	return out, c.Call(ctx, http.MethodPost, NoticesPath, runtime, epoch, Pull{After: after, WaitSeconds: wait}, &out)
}

// Ack acknowledges the stream's prefix through a sequence under epoch.
func (c *Client) Ack(ctx context.Context, runtime, epoch string, through int64) (Acked, error) {
	var out Acked
	return out, c.Call(ctx, http.MethodPost, AckPath, runtime, epoch, Ack{Through: through}, &out)
}

// Control sends a control of one of the link's tasks under epoch.
func (c *Client) Control(ctx context.Context, runtime, epoch string, in Control) (Receipt, error) {
	var out Receipt
	return out, c.Call(ctx, http.MethodPost, ControlPath, runtime, epoch, in, &out)
}

// Send sends a peer message to one of B's sessions under epoch.
func (c *Client) Send(ctx context.Context, runtime, epoch string, in Send) (Receipt, error) {
	var out Receipt
	return out, c.Call(ctx, http.MethodPost, SendPath, runtime, epoch, in, &out)
}

// View reads B's status: at once without since, else when its revision
// differs from since or after wait seconds (at most MaxPullWait).
func (c *Client) View(ctx context.Context, runtime, since string, wait int) (View, error) {
	var out View
	q := url.Values{"since": {since}, "wait": {strconv.Itoa(wait)}}
	return out, c.Call(ctx, http.MethodGet, StatusPath+"?"+q.Encode(), runtime, "", nil, &out)
}

// Usage reads B's own token usage for the selection: the whole answer
// document, at most MaxUsage bytes (ErrUsageTooLarge past it), for the caller
// to decode whole or not at all.
func (c *Client) Usage(ctx context.Context, runtime string, in UsageQuery) ([]byte, error) {
	shape := UsageShape
	if in.Prices {
		shape = UsagePriceShape
	}
	q := url.Values{"shape": {strconv.Itoa(shape)}}
	for k, v := range map[string]string{"since": in.Since, "until": in.Until, "by": in.By, "zone": in.Zone} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if in.Limit != 0 {
		q.Set("limit", strconv.Itoa(in.Limit))
	}
	if d := in.Days; d != nil {
		q.Set("days", "true")
		if d.Since != "" {
			q.Set("daysSince", d.Since)
		}
		if d.Until != "" {
			q.Set("daysUntil", d.Until)
		}
	}
	if in.Delegation {
		q.Set("delegation", "true")
	}
	var out []byte
	err := c.call(ctx, http.MethodGet, UsagePath+"?"+q.Encode(), runtime, "", nil, &out, MaxUsage)
	if errors.Is(err, errAnswerTooLarge) {
		err = ErrUsageTooLarge
	}
	return out, err
}

// Readings reads B's own provider readings and active usage limits in
// shape: the whole answer document, at most MaxReadings bytes
// (ErrReadingsTooLarge past it), for the caller to decode whole or not
// at all.
func (c *Client) Readings(ctx context.Context, runtime string, shape int) ([]byte, error) {
	q := url.Values{"shape": {strconv.Itoa(shape)}}
	var out []byte
	err := c.call(ctx, http.MethodGet, ReadingsPath+"?"+q.Encode(), runtime, "", nil, &out, MaxReadings)
	if errors.Is(err, errAnswerTooLarge) {
		err = ErrReadingsTooLarge
	}
	return out, err
}

// Agent reads one of B's sessions by its handle on B, live: B's agent
// view as JSON, at most MaxAgentAnswer bytes.
func (c *Client) Agent(ctx context.Context, runtime, handle string) (json.RawMessage, error) {
	var out json.RawMessage
	return out, c.call(ctx, http.MethodGet, AgentPath+"?"+url.Values{"handle": {handle}}.Encode(), runtime, "", nil, &out, MaxAgentAnswer)
}

// FilesHave asks B what it holds of files, under epoch.
func (c *Client) FilesHave(ctx context.Context, runtime, epoch string, in FilesHave) (FilesHeld, error) {
	var out FilesHeld
	if err := c.Call(ctx, http.MethodPost, FilesHavePath, runtime, epoch, in, &out); err != nil {
		return FilesHeld{}, err
	}
	if len(out.Files) != len(in.Files) {
		return FilesHeld{}, ErrFilesAnswer
	}
	for i, f := range in.Files {
		if !out.Files[i].Fits(f) {
			return FilesHeld{}, ErrFilesAnswer
		}
	}
	return out, nil
}

// FilesPush sends one chunk (at most files.Chunk bytes) of a file at
// offset, under epoch. B answers how much it holds after.
func (c *Client) FilesPush(ctx context.Context, runtime, epoch string, f FileRef, offset int64, chunk []byte) (FileHeld, error) {
	q := url.Values{"sha256": {f.SHA256}, "size": {strconv.FormatInt(f.Size, 10)}, "offset": {strconv.FormatInt(offset, 10)}}
	var out FileHeld
	if chunk == nil {
		chunk = []byte{}
	}
	if err := c.Call(ctx, http.MethodPost, FilesPushPath+"?"+q.Encode(), runtime, epoch, chunk, &out); err != nil {
		return FileHeld{}, err
	}
	if !out.Fits(f) {
		return FileHeld{}, ErrFilesAnswer
	}
	return out, nil
}

// ErrFilesAnswer: B answered for another file, or a length the file
// cannot have. Nothing of it is used.
var ErrFilesAnswer = errors.New("the machine answered for another file or a length it cannot have")

// Fits says whether h answers for file f: its hash, and a length within
// its size (0 when complete).
func (h FileHeld) Fits(f FileRef) bool {
	return h.SHA256 == f.SHA256 && h.Offset >= 0 && h.Offset <= f.Size && (!h.Complete || h.Offset == 0)
}

// FilesPull reads at most limit bytes of a file of a report of the link's
// task, from offset.
func (c *Client) FilesPull(ctx context.Context, runtime, taskID, sha string, offset, limit int64) ([]byte, error) {
	q := url.Values{"task": {taskID}, "sha256": {sha}, "offset": {strconv.FormatInt(offset, 10)}}
	var out []byte
	err := c.call(ctx, http.MethodGet, FilesPullPath+"?"+q.Encode(), runtime, "", nil, &out, limit)
	return out, err
}

// RoomLabel is the label of a federation room's secret: HMAC-SHA256 under
// the Mac key, so no second secret is stored.
const RoomLabel = "cuejack-federation-room/v1"

// RoomSecret opens the federation room of the machine whose Mac key is
// key; it goes only to the relay.
func RoomSecret(key *relay.MacKey) string { return connector.RoomSecret(key, RoomLabel) }

// RoomID is the federation room of the machine whose Mac key is key.
func RoomID(key *relay.MacKey) string { return connector.RoomID(RoomSecret(key)) }
