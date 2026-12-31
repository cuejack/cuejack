package federation

import (
	"context"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
)

// LatencyWindow is how many of a channel's newest calls a Latency keeps.
const LatencyWindow = 64

// Latency is one pairing's in-memory record of its kept channel.
type Latency struct {
	mu        sync.Mutex
	relay     window
	direct    window
	connects  int
	connected time.Time
	ended     time.Time
	// kind and host are the newest channel's route.
	kind route.Kind
	host string
}

// A window is the round trips of the newest calls on one route kind.
type window struct {
	ring    [LatencyWindow]time.Duration
	n, next int
	last    time.Duration
}

// A Window is a route kind's window as read now. Calls is the number of
// calls in it (at most LatencyWindow); Last, P50 and P95 are zero
// without calls.
type Window struct {
	Calls          int
	Last, P50, P95 time.Duration
}

// LatencyRecord is a Latency as read now.
type LatencyRecord struct {
	// Kind is the newest channel's route, zero before the first; Host is
	// a direct route's address host.
	Kind route.Kind
	Host string
	// Relay and Direct are the windows of the calls that each route kind
	// carried.
	Relay, Direct Window
	// Connects counts the channels opened; Connected is the newest's
	// open; Ended is its end when this side did not close it (zero: open,
	// or closed by this side).
	Connects  int
	Connected time.Time
	Ended     time.Time
}

// window is the window of kind: every route that is not direct is the
// relay's.
func (l *Latency) window(kind route.Kind) *window {
	if kind == route.KindDirect {
		return &l.direct
	}
	return &l.relay
}

// Observe adds one call's round trip on a route of kind; the oldest
// leaves a full window.
func (l *Latency) Observe(kind route.Kind, d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.window(kind)
	w.ring[w.next] = d
	w.next = (w.next + 1) % LatencyWindow
	w.n = min(w.n+1, LatencyWindow)
	w.last = d
}

// Connected notes a channel opened at t on the route kind and host, and
// returns its number.
func (l *Latency) Connected(t time.Time, kind route.Kind, host string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.connects++
	l.connected, l.kind, l.host = t, kind, host
	return l.connects
}

// Ended notes that channel n ended at t and this side did not close it.
// The end of an older channel, heard after a newer one opened, is not
// noted.
func (l *Latency) Ended(n int, t time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n == l.connects {
		l.ended = t
	}
}

// Read is the record now: p50 and p95 by nearest rank over each window.
func (l *Latency) Read() LatencyRecord {
	l.mu.Lock()
	r := LatencyRecord{Kind: l.kind, Host: l.host, Connects: l.connects, Connected: l.connected}
	if !l.ended.Before(l.connected) {
		r.Ended = l.ended
	}
	relay, direct := slices.Clone(l.relay.ring[:l.relay.n]), slices.Clone(l.direct.ring[:l.direct.n])
	r.Relay.Last, r.Direct.Last = l.relay.last, l.direct.last
	l.mu.Unlock()
	r.Relay.read(relay)
	r.Direct.read(direct)
	return r
}

// read fills the window's count and percentiles from its round trips s.
func (w *Window) read(s []time.Duration) {
	if w.Calls = len(s); w.Calls == 0 {
		return
	}
	slices.Sort(s)
	w.P50, w.P95 = rank(s, 50), rank(s, 95)
}

// rank is the nearest-rank percentile p of sorted s.
func rank(s []time.Duration, p int) time.Duration {
	i := (p*len(s)+99)/100 - 1
	return s[max(i, 0)]
}

// routeOf is the route of a channel that a dial returned: a Dialer's
// channel names it; any other is the room's.
func routeOf(c any) (route.Kind, string) {
	if r, ok := c.(interface{ Route() (route.Kind, string) }); ok {
		return r.Route()
	}
	return route.KindRelay, ""
}

// Dial wraps dial so each channel it opens is counted with its route, and its
// end is told to ended. The number is published before the end is watched, so
// an end that comes during the open is kept.
func (l *Latency) Dial(dial func(context.Context) (net.Conn, error), ended func(error)) func(context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		c, err := dial(ctx)
		if err != nil {
			return nil, err
		}
		kind, host := routeOf(c)
		n := l.Connected(time.Now(), kind, host)
		if w, ok := c.(interface{ OnEnd(func(error)) }); ok {
			w.OnEnd(func(err error) {
				l.Ended(n, time.Now())
				if ended != nil {
					ended(err)
				}
			})
		}
		return c, nil
	}
}

// Measure wraps rt so a call that does not wait on purpose measures its round
// trip into its pending sample (WithSample); the caller adds it to the window.
func (l *Latency) Measure(rt http.RoundTripper) http.RoundTripper {
	return measured{rt: rt, l: l}
}

type measured struct {
	rt http.RoundTripper
	l  *Latency
}

func (m measured) RoundTrip(req *http.Request) (*http.Response, error) {
	p, _ := req.Context().Value(sampleKey{}).(*Sample)
	if p == nil || req.URL.Path == NoticesPath || req.URL.Path == StatusPath {
		return m.rt.RoundTrip(req)
	}
	var mu sync.Mutex
	var start time.Time
	var kind route.Kind
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		mu.Lock()
		// The channel that carries the call names its route kind.
		start, kind = time.Now(), route.KindRelay
		if info.Conn != nil {
			kind, _ = routeOf(info.Conn)
		}
		mu.Unlock()
	}}
	res, err := m.rt.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	mu.Lock()
	s, k := start, kind
	mu.Unlock()
	if err == nil && !s.IsZero() {
		p.set(m.l, k, time.Since(s))
	}
	return res, err
}

// A Sample is one call's measured round trip, not yet in a window: the
// transport fills it with the route kind that carried the call, the call
// commits it at a 200 status.
type Sample struct {
	mu   sync.Mutex
	l    *Latency
	kind route.Kind
	d    time.Duration
}

type sampleKey struct{}

// WithSample gives ctx a pending sample for one call.
func WithSample(ctx context.Context) (context.Context, *Sample) {
	p := &Sample{}
	return context.WithValue(ctx, sampleKey{}, p), p
}

func (p *Sample) set(l *Latency, kind route.Kind, d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.l, p.kind, p.d = l, kind, d
}

// Commit adds the measured round trip, if any, to its window.
func (p *Sample) Commit() {
	p.mu.Lock()
	l, kind, d := p.l, p.kind, p.d
	p.mu.Unlock()
	if l != nil {
		l.Observe(kind, d)
	}
}
