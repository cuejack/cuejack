package federation

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/route"
)

// A Dialer opens the one channel of a pairing's kept transport: it races
// the machine's direct addresses against its room and returns the winner
// as one carrier. It is the owner of the channels its races hand over:
// each returned carrier keeps its race's result and ends it at every
// close.
type Dialer struct {
	// Room is the machine's federation room, the relay route.
	Room Room
	// Addresses holds the machine's learned direct addresses; nil is
	// none.
	Addresses *Addresses
	// Typed, when set, reads the addresses that the owner typed for the
	// machine, at the start of each race.
	Typed func(context.Context) ([]TypedAddress, error)
	// Memory is the service's route memory; Peer names the pairing in it.
	Memory *route.Memory
	Peer   string
	// Client makes a direct address's upgrade request; nil is the
	// client of DirectClient (tests give one that reaches their
	// listener).
	Client *http.Client
	// Raced, when set, hears each race's record.
	Raced func(RaceRecord)
	// Ended, when set, hears how each channel the dialer returned ended,
	// once per channel.
	Ended func(ChannelEnd)
	// Logf gets the race's line about a panic in a dial; nil is
	// log.Printf.
	Logf func(format string, args ...any)

	// typed is the typed addresses that the last race read.
	typed atomic.Pointer[[]TypedAddress]
	// writeBound, when set, replaces the direct sockets' 10 s write bound
	// (tests).
	writeBound time.Duration
}

// Better is the kept transport's Better: whether a new race could give
// the pairing's new requests a direct channel in place of its relay
// channel.
func (d *Dialer) Better() bool {
	if d.Memory == nil {
		return false
	}
	var typed []TypedAddress
	if p := d.typed.Load(); p != nil {
		typed = *p
	}
	var hosts []string
	for _, a := range d.Addresses.Candidates(typed) {
		hosts = append(hosts, a.Host)
	}
	return len(hosts) > 0 && d.Memory.Upgrade(d.Peer, hosts)
}

// Dial runs one race and returns its channel. It is the transport's
// DialContext: one call asks for the channel of the pairing's new
// requests, and never races twice. After an error the caller waits by
// its own backoff.
func (d *Dialer) Dial(ctx context.Context) (net.Conn, error) {
	var typed []TypedAddress
	if d.Typed != nil {
		var err error
		if typed, err = d.Typed(ctx); err != nil {
			return nil, fmt.Errorf("federation: read the typed addresses: %w", err)
		}
		d.typed.Store(&typed)
	}
	var cands []route.Candidate[*Carrier]
	hinted := &hintUse{}
	for _, a := range d.Addresses.Candidates(typed) {
		c := route.Candidate[*Carrier]{Kind: route.KindDirect, Host: a.Host, Dial: route.Phased(d.connect(a, hinted), d.noise)}
		if a.Dial.IsValid() {
			// The pin is part of the candidate that runs; the record reads
			// it from that candidate's attempt.
			c.Via = "dial " + a.Dial.String()
		}
		cands = append(cands, c)
	}
	cands = append(cands, route.Candidate[*Carrier]{Kind: route.KindRelay, Host: "relay", Dial: d.Room.dial})
	began := time.Now()
	res, err := route.Race(ctx, cands, route.Policy{Memory: d.Memory, Peer: d.Peer, Logf: d.Logf})
	if d.Raced != nil {
		d.Raced(RaceRecord{Kind: res.Kind, Host: res.Host, Took: time.Since(began), Err: err, Attempts: res.Attempts,
			Hints: hinted.used()})
	}
	if err != nil {
		return nil, err
	}
	if res.Kind == route.KindDirect {
		d.Addresses.won(res.Host)
	}
	c := &Routed{Carrier: res.Channel, res: res, born: time.Now(), ended: d.Ended}
	for _, a := range res.Attempts {
		if a.Outcome == route.Won {
			c.via = a.Via
		}
	}
	// The channel's own end is an end too: its reader stopped. It is
	// settled with its cause before a read sees the end.
	res.Channel.whenEnded(func() { c.end(false) })
	return c, nil
}

// connect is a direct candidate's first step: the upgrade at the
// address, and the socket under the relay socket rules. It notes the
// hint it dialed in hinted.
func (d *Dialer) connect(a Address, hinted *hintUse) func(context.Context) (*connector.Live, error) {
	return func(ctx context.Context) (*connector.Live, error) {
		client := d.Client
		if client == nil {
			client = directClient
		}
		var err error
		switch {
		case a.Dial.IsValid():
			client, err = pinned(client, a.dialAddr())
		case len(a.Hints) > 0:
			// The transport's dial context does not carry the request's
			// deadline, so the bound to share is given here.
			deadline, _ := ctx.Deadline()
			client, err = withHints(client, a, hinted, deadline)
		}
		if err != nil {
			return nil, err
		}
		ws, resp, err := websocket.Dial(ctx, a.URL+DirectPath, &websocket.DialOptions{HTTPClient: client})
		if err != nil {
			if resp != nil {
				// The answer's body is not read further and not kept.
				return nil, &DirectError{Status: resp.StatusCode}
			}
			return nil, fmt.Errorf("reach the address: %w", err)
		}
		// The socket's life is the channel's, not this dial's.
		live := connector.NewLive(context.Background(), ws)
		if d.writeBound > 0 {
			live.SetWriteBound(d.writeBound)
		}
		return live, nil
	}
}

// noise is a direct candidate's second step: Noise IK to the pinned key
// with the federation label and the race's confirm gate. relay.Dial
// closes the socket on any error.
func (d *Dialer) noise(ctx context.Context, live *connector.Live, confirm func() bool) (*Carrier, error) {
	conn, err := relay.Dial(ctx, live, relay.ClientConfig{Key: d.Room.Key, MacKey: d.Room.HostKey, Protocol: Protocol, Confirm: confirm})
	if err != nil {
		return nil, fmt.Errorf("open the channel at the address: %w", err)
	}
	return NewCarrier(conn), nil
}

// A DirectError is a direct address's refusal of the upgrade: an HTTP
// answer that is not the switch. Nothing of its body is kept.
type DirectError struct{ Status int }

func (e *DirectError) Error() string {
	return fmt.Sprintf("the address refused the upgrade (%d)", e.Status)
}

// directClient is the client of a direct address's upgrade request.
var directClient = DirectClient(DirectTransport())

// DirectTransport is the transport of a direct address's upgrade
// request: the address comes from the paired machine, so the request
// uses no proxy and no kept connection, speaks HTTP/1.1 and reads at
// most 16 KiB of response headers.
func DirectTransport() *http.Transport {
	var p http.Protocols
	p.SetHTTP1(true)
	return &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10, Protocols: &p}
}

// pinned is client with one change: its transport opens each connection to
// addr, the dial IP and the address's port, in place of the request's host.
// The request's Host, the TLS server name and the certificate check stay the
// URL's name: the transport takes them from the request, not from the
// connection. Nothing else of the transport changes.
func pinned(client *http.Client, addr string) (*http.Client, error) {
	return redial(client, func(ctx context.Context, network, _ string, dial dialFunc) (net.Conn, error) {
		return dial(ctx, network, addr)
	})
}

// withHints is client with one change: its transport dials the request's
// host:port as before, and when that gives no TCP connection (a lookup
// that did not find the name, a fake address that refuses or does not
// answer, any connect error), a's hints in order with the port of the
// request, inside the same context. A failure after the TCP connection
// exists (TLS, the certificate, the upgrade, Noise) is the name's own
// answer and tries no hint: the transport calls this dial only for the
// TCP connection. The connect bound (deadline) is shared (see share), so
// a black-holed address cannot use all of it. The request's Host, the
// TLS server name and the certificate check stay the name's, as with a
// pin. Each hint it dials is noted in hinted under a's host.
func withHints(client *http.Client, a Address, hinted *hintUse, deadline time.Time) (*http.Client, error) {
	return redial(client, func(ctx context.Context, network, addr string, dial dialFunc) (net.Conn, error) {
		conn, err := share(ctx, deadline, 2, func(ctx context.Context) (net.Conn, error) { return dial(ctx, network, addr) })
		if err == nil || ctx.Err() != nil {
			return conn, err
		}
		_, port, perr := net.SplitHostPort(addr)
		if perr != nil {
			return nil, err
		}
		for i, ip := range a.Hints {
			hinted.note(a.Host, ip)
			target := net.JoinHostPort(ip.String(), port)
			if conn, err = share(ctx, deadline, len(a.Hints)-i+1, func(ctx context.Context) (net.Conn, error) { return dial(ctx, network, target) }); err == nil || ctx.Err() != nil {
				return conn, err
			}
		}
		return nil, err
	})
}

// share runs one TCP connect of a hinted candidate with 1/parts of what
// is left until deadline, the candidate's connect bound. The name's own
// connect gets half; hint i of n gets 1/(n-i+1) of the rest, so the
// hints after it, and the TLS handshake and upgrade after the last, keep
// a part. With the 4 s connect bound and one hint: 2 s for the name, 1 s
// for the hint, at least 1 s for TLS and the upgrade. A connect that
// works ends in milliseconds, so a part only cuts a connect that would
// not end (a black-holed fake address). Without a deadline the connect
// has the whole context.
func share(ctx context.Context, deadline time.Time, parts int, connect func(context.Context) (net.Conn, error)) (net.Conn, error) {
	if deadline.IsZero() {
		return connect(ctx)
	}
	sub, cancel := context.WithDeadline(ctx, time.Now().Add(time.Until(deadline)/time.Duration(parts)))
	defer cancel()
	return connect(sub)
}

type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// redial is client with its transport's DialContext replaced by f, which
// gets the transport's own dial: nothing else of the transport changes.
func redial(client *http.Client, f func(ctx context.Context, network, addr string, dial dialFunc) (net.Conn, error)) (*http.Client, error) {
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		return nil, errors.New("federation: a dial IP needs an http.Transport")
	}
	tr = tr.Clone()
	dial := tr.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return f(ctx, network, addr, dial)
	}
	c := *client
	c.Transport = tr
	return &c, nil
}

// hintUse is the hint that each candidate of one race dialed last, by
// its host: the candidates dial at once.
type hintUse struct {
	mu sync.Mutex
	ip map[string]netip.Addr
}

func (h *hintUse) note(host string, ip netip.Addr) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ip == nil {
		h.ip = map[string]netip.Addr{}
	}
	h.ip[host] = ip
}

// used is a copy of the hints dialed so far.
func (h *hintUse) used() map[string]netip.Addr {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ip == nil {
		return nil
	}
	out := make(map[string]netip.Addr, len(h.ip))
	for k, v := range h.ip {
		out[k] = v
	}
	return out
}

// DirectClient is the client of a direct address's upgrade request over
// tr: it follows no redirect and has no cookie jar.
func DirectClient(tr *http.Transport) *http.Client {
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// A Routed is a carrier that a race handed over, with the race's result:
// closing it ends the result, which settles the route's record in the
// memory once and closes the channel.
type Routed struct {
	*Carrier
	res  route.Result[*Carrier]
	via  string
	born time.Time
	// owner is the kept transport that holds the channel.
	owner atomic.Pointer[Transport]
	ended func(ChannelEnd)
	once  sync.Once
}

// Close ends the channel: a local close, the transport's idle close and
// its close of a drained or failed connection all come here. The
// carrier tells which of them the route caused.
func (c *Routed) Close() error {
	c.end(true)
	return nil
}

// end ends the result with the carrier's cause and, the first time,
// tells Ended how the channel ended. own: this side's close; else the
// reader stopped.
func (c *Routed) end(own bool) {
	cause := c.Carrier.endCause()
	settled := c.res.End(cause)
	if c.ended == nil {
		return
	}
	e := ChannelEnd{Kind: c.res.Kind, Host: c.res.Host, Via: c.via, Age: time.Since(c.born), Cause: settled.Cause, Memory: settled}
	if err := c.Carrier.cause(); err != nil {
		// The end this side did not cause, also when it closed later.
		e.Diagnosis = Diagnose(err)
	} else if own {
		e.Own = c.ownReason(settled)
	} else {
		// The reader stopped after this side closed: Close told it.
		return
	}
	c.once.Do(func() { c.ended(e) })
}

// ownReason is why this side closed a channel that saw no end it did not
// cause, from typed state. A channel this side never wrote to was not
// used: net/http closes a dialed connection that its pool does not need
// before it writes to it.
func (c *Routed) ownReason(settled route.Settled) string {
	t := c.owner.Load()
	switch {
	case c.Carrier.silentFor(PingWait):
		return "liveness"
	case settled.AtRace, t != nil && t.draining.Load() > 0:
		return "drain"
	case t != nil && t.closing.Load() > 0:
		return "local close"
	case t != nil && t.idling.Load() > 0:
		return "idle"
	case !c.Carrier.wrote.Load():
		return "unused"
	}
	return "http/2 close"
}

// ownedBy records the kept transport that holds the channel.
func (c *Routed) ownedBy(t *Transport) { c.owner.Store(t) }

// A ChannelEnd is how one channel of a pairing ended, from typed state
// only: its route, its age, the cause the route memory got, how it
// ended, and what the memory did with it.
type ChannelEnd struct {
	Kind route.Kind
	// Host is the direct address's host; Via its dial IP, as the race
	// line shows it.
	Host, Via string
	Age       time.Duration
	// Cause is the cause the route memory got: the carrier's, or the
	// route's when the next race settled the record first.
	Cause route.EndCause
	// Own is this side's reason when it closed a channel that saw no end
	// it did not cause: liveness, drain, local close, idle, unused,
	// http/2 close. "" when the
	// channel ended otherwise: Diagnosis then says how (the peer's close,
	// the relay's close, the socket's end, a protocol failure, a failed
	// write's error).
	Own       string
	Diagnosis Diagnosis
	Memory    route.Settled
}

// String is the end as the log line says it.
func (e ChannelEnd) String() string {
	var b strings.Builder
	b.WriteString(e.Kind.String())
	if e.Kind == route.KindDirect {
		b.WriteString(" " + e.Host)
		if e.Via != "" {
			b.WriteString(" (" + e.Via + ")")
		}
	}
	fmt.Fprintf(&b, ", age %s, ", e.Age.Round(time.Second))
	if e.Own != "" {
		fmt.Fprintf(&b, "closed here (%s)", e.Own)
	} else {
		b.WriteString(e.Diagnosis.String())
	}
	fmt.Fprintf(&b, ", %s; memory: %s", e.Cause, e.Memory)
	return b.String()
}

// Route is the route this channel uses: its kind, and the address's host
// for a direct one.
func (c *Routed) Route() (route.Kind, string) {
	if c.res.Kind == route.KindDirect {
		return c.res.Kind, c.res.Host
	}
	return c.res.Kind, ""
}

// A RaceRecord is one race as the log names it: typed fields from the
// race's attempts, never an error's text.
type RaceRecord struct {
	// Kind and Host are the winner's; Kind is zero without one.
	Kind route.Kind
	Host string
	// Took is the whole race.
	Took time.Duration
	Err  error
	// Attempts has one entry per candidate, in the race's order; a
	// pinned one has its dial IP in Via.
	Attempts []route.Attempt
	// Hints is the hint that a candidate dialed last, by its host, when its
	// name did not resolve on this Mac. A host has one candidate in a race
	// (Candidates), so it is that candidate's.
	Hints map[string]netip.Addr
}

// String is the record as one log line's text: the winner, then each
// attempt with its outcome, its handshake time when the handshake
// verified, and its failure class when it failed.
func (r RaceRecord) String() string { return r.text(true) }

// Shape is String without the times: two races with one shape ended the
// same way.
func (r RaceRecord) Shape() string { return r.text(false) }

func (r RaceRecord) text(timed bool) string {
	var b strings.Builder
	switch {
	case r.Err == nil && r.Kind == route.KindDirect:
		fmt.Fprintf(&b, "winner direct %s", r.Host)
		for _, a := range r.Attempts {
			if a.Outcome == route.Won {
				r.via(&b, a)
			}
		}
	case r.Err == nil:
		b.WriteString("winner relay")
	default:
		fmt.Fprintf(&b, "no winner (%s)", raceClass(r.Err))
	}
	if timed {
		fmt.Fprintf(&b, " in %s", r.Took.Round(time.Millisecond))
	}
	for _, a := range r.Attempts {
		b.WriteString("; ")
		b.WriteString(a.Kind.String())
		if a.Kind == route.KindDirect {
			b.WriteString(" " + a.Host)
			r.via(&b, a)
		}
		b.WriteString(" " + a.Outcome.String())
		if a.Cooled {
			b.WriteString(" (in cooldown)")
		}
		if timed && a.RTT > 0 {
			fmt.Fprintf(&b, " handshake %s", a.RTT.Round(time.Millisecond))
		}
		if a.Outcome == route.Failed {
			fmt.Fprintf(&b, " (%s)", Diagnose(a.Err))
		}
	}
	return b.String()
}

// via writes how a direct attempt connected when not by its name: its
// pin (the candidate's Via), or the hint it dialed.
func (r RaceRecord) via(b *strings.Builder, a route.Attempt) {
	if a.Via != "" {
		b.WriteString(" (" + a.Via + ")")
	} else if ip, ok := r.Hints[a.Host]; ok {
		b.WriteString(" (hint " + ip.String() + ")")
	}
}

// A RaceLog decides which races of one pairing get a log line.
type RaceLog struct {
	mu      sync.Mutex
	shape   string
	repeats int
}

// Line is the log text for r, or false when r repeats the failure before
// it.
func (l *RaceLog) Line(r RaceRecord) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	shape := ""
	if r.Err != nil {
		if shape = r.Shape(); shape == l.shape {
			l.repeats++
			return "", false
		}
	}
	line := r.String()
	if l.repeats > 0 {
		line += fmt.Sprintf("; the failure before this line repeated %d more times", l.repeats)
	}
	l.shape, l.repeats = shape, 0
	return line, true
}

// raceClass names why a race has no winner.
func raceClass(err error) string {
	switch {
	case errors.Is(err, route.ErrTimeout):
		return "race timeout"
	case errors.Is(err, route.ErrSuperseded):
		return "superseded"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "caller ended"
	}
	return "every attempt failed"
}
