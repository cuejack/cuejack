package federation

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
	"github.com/cuejack/cuejack/internal/relay/route/routetest"
)

// Races on the one dial path: retires, late results, a close during a dial, a
// direct confirmation that fails after the claim, and a reconnect of a retired
// pool.
func TestUpgradeRaceReadsTypedAddresses(t *testing.T) {
	m := newTestMachine(t)
	var rec races
	var updated atomic.Bool
	d := m.dialer(&rec, route.NewMemory())
	d.Typed = func(context.Context) ([]TypedAddress, error) {
		if updated.Load() {
			return []TypedAddress{{URL: m.address()}}, nil
		}
		return nil, nil
	}
	bad := deadRoom(t)
	bad = bad[:len(bad)-len("/v1/table/none")]
	d.Client = DirectClient(DirectTransport())
	tr := NewTransport(d.Dial)
	tr.Better = d.Better
	t.Cleanup(tr.CloseIdleConnections)
	if got := get(t, tr, "/ok"); got != "ok" || rec.last(t).Kind != route.KindRelay {
		t.Fatalf("initial call = %q, race = %s", got, rec.last(t))
	}

	// Owner changes the stored typed addresses while the relay is live.
	// A health answer also gives a fresh, unreachable learned address,
	// so Better triggers an upgrade in both revisions.
	updated.Store(true)
	d.Addresses.Learn([]string{bad}, nil)
	if got := get(t, tr, "/ok"); got != "ok" {
		t.Fatalf("upgrade trigger = %q", got)
	}
	waitFor(t, "the next race", func() bool { return rec.count() == 2 })
	got := rec.last(t)
	t.Logf("second race: %s", got)
	if got.Kind != route.KindDirect || got.Err != nil {
		t.Fatalf("the second race omitted the working typed address: %s", got)
	}
}

func TestCloseWhileUpgradeDialsLeavesNoChannel(t *testing.T) {
	for _, idle := range []bool{false, true} {
		name := "explicit"
		if idle {
			name = "timer"
		}
		t.Run(name, func(t *testing.T) { closeWhileUpgradeDials(t, idle) })
	}
}

func closeWhileUpgradeDials(t *testing.T, idle bool) {
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, route.NewMemory())
	idleClosed := make(chan struct{}, 1)
	d.Ended = func(e ChannelEnd) {
		if e.Own == "idle" {
			idleClosed <- struct{}{}
		}
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	dialReturned := make(chan struct{})
	direct := DirectTransport()
	direct.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		started <- struct{}{}
		defer close(dialReturned)
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-release:
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
	}
	d.Client = DirectClient(direct)
	tr := NewTransport(d.Dial)
	if idle {
		tr.Idle = 100 * time.Millisecond
	}
	tr.Better = d.Better
	t.Cleanup(tr.CloseIdleConnections)
	if got := get(t, tr, "/ok"); got != "ok" || rec.last(t).Kind != route.KindRelay {
		t.Fatalf("initial call = %q, race = %s", got, rec.last(t))
	}
	d.Addresses.Learn([]string{m.address()}, nil)
	if got := get(t, tr, "/ok"); got != "ok" {
		t.Fatalf("upgrade trigger = %q", got)
	}
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("no direct dial started")
	}
	// The only request has ended. Close the idle transport before the
	// address is reachable, then let the address answer. Make no more calls.
	if idle {
		select {
		case <-idleClosed:
		case <-time.After(20 * time.Second):
			t.Fatal("the idle timer did not close the relay")
		}
	} else {
		tr.CloseIdleConnections()
	}
	close(release)
	select {
	case <-dialReturned:
	case <-time.After(20 * time.Second):
		t.Fatal("direct dial did not return after release")
	}
	waitFor(t, "the second race", func() bool { return rec.count() == 2 })
	last := rec.last(t)
	t.Logf("second race: %s", last)
	if last.Kind == route.KindDirect {
		c := m.directCarrier(0)
		select {
		case <-c.Done():
		case <-time.After(20 * time.Second):
			t.Fatal("a direct channel opened after CloseIdleConnections and stayed open without a request")
		}
	}
}

func TestDirectEndBeforeNextCallKeepsPost(t *testing.T) {
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, route.NewMemory())
	release := make(chan struct{})
	directEnded := make(chan struct{}, 1)
	d.Ended = func(e ChannelEnd) {
		if e.Kind == route.KindDirect {
			directEnded <- struct{}{}
		}
	}
	var cut atomic.Bool
	direct := DirectTransport()
	direct.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if cut.Load() {
			return nil, errors.New("the direct path is down")
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-release:
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
	}
	d.Client = DirectClient(direct)
	var directConn atomic.Pointer[seenClose]
	tr := NewTransport(func(ctx context.Context) (net.Conn, error) {
		c, err := d.Dial(ctx)
		if err != nil {
			return nil, err
		}
		w := newSeenClose(c)
		if kind, _ := w.Route(); kind == route.KindDirect {
			directConn.Store(w)
		}
		return w, nil
	})
	tr.Better = d.Better
	t.Cleanup(tr.CloseIdleConnections)
	get(t, tr, "/ok")
	d.Addresses.Learn([]string{m.address()}, nil)
	get(t, tr, "/ok")
	close(release)
	waitFor(t, "the second race", func() bool { return rec.count() == 2 })
	last := rec.last(t)
	t.Logf("second race: %s", last)
	cut.Store(true)
	if last.Kind == route.KindDirect {
		c := m.directCarrier(0)
		c.Close()
		select {
		case <-directEnded:
		case <-time.After(20 * time.Second):
			t.Fatal("dialer did not learn the direct channel had ended")
		}
		directConn.Load().wait(t)
	}
	ctx, cancel := context.WithTimeout(context.Background(), route.ConnectTimeout-time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/ok", strings.NewReader("write"))
	response, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("first POST after direct path cut: %v", err)
	}
	defer response.Body.Close()
	if b, err := io.ReadAll(response.Body); err != nil || string(b) != "ok" {
		t.Fatalf("first POST after direct path cut = %q, %v", b, err)
	}
}

func TestLateUpgradeKeepsNewerRelay(t *testing.T) {
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, route.NewMemory())
	releaseConnect := make(chan struct{})
	releaseResult := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseResult) })
	d.Raced = func(r RaceRecord) {
		rec.add(r)
		// Delay after route.Race committed its direct winner, but before
		// Transport can accept the result. Relay races can still complete.
		if r.Kind == route.KindDirect {
			<-releaseResult
		}
	}
	var cut atomic.Bool
	direct := DirectTransport()
	direct.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if cut.Load() {
			return nil, errors.New("new direct connects are down")
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-releaseConnect:
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
	}
	d.Client = DirectClient(direct)
	var lastNormal atomic.Pointer[Routed]
	tr := NewTransport(func(ctx context.Context) (net.Conn, error) {
		c, err := d.Dial(ctx)
		if err == nil {
			lastNormal.Store(c.(*Routed))
		}
		return c, err
	})
	tr.Better = d.Better
	t.Cleanup(tr.CloseIdleConnections)
	get(t, tr, "/ok")
	d.Addresses.Learn([]string{m.address()}, nil)
	get(t, tr, "/ok")
	close(releaseConnect)
	waitFor(t, "the second race", func() bool { return rec.count() == 2 })
	second := rec.last(t)
	cut.Store(true)
	old := lastNormal.Load()
	old.Close()
	waitFor(t, "the relay's normal reconnect", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"/ok", nil)
		res, err := tr.RoundTrip(req)
		if err == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		return err == nil && lastNormal.Load() != old
	})
	relay := lastNormal.Load()
	if relay == old || rec.last(t).Kind != route.KindRelay {
		t.Fatalf("normal reconnect did not use a new relay: %s", rec.last(t))
	}
	releaseOnce.Do(func() { close(releaseResult) })
	var kind route.Kind
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		kind, _ = routeOf(info.Conn)
	}}
	ctx, cancel := context.WithTimeout(context.Background(), route.ConnectTimeout-time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), "POST", base+"/ok", strings.NewReader("write"))
	if second.Kind == route.KindDirect {
		// The relayed connection stays open unless the late result retires it.
		select {
		case <-relay.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if kind != route.KindRelay {
		t.Fatalf("the late upgrade displaced the newer relay; next call used %s", kind)
	}
}

func TestRetiredPoolReconnectDoesNotWaitForUpgrade(t *testing.T) {
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, route.NewMemory())
	direct := DirectTransport()
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	direct.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return nil, errors.New("blocked path does not answer")
		}
	}
	d.Client = DirectClient(direct)
	var original atomic.Pointer[seenClose]
	tr := NewTransport(func(ctx context.Context) (net.Conn, error) {
		c, err := d.Dial(ctx)
		if err != nil {
			return nil, err
		}
		w := newSeenClose(c)
		original.CompareAndSwap(nil, w)
		return w, nil
	})
	tr.Better = d.Better
	t.Cleanup(tr.CloseIdleConnections)
	get(t, tr, "/ok")

	// Pause two calls between Transport.begin and pool.RoundTrip. The
	// old call was admitted to the old pool before the new call asked
	// for an upgrade and was admitted to the new pool. Stop the old
	// relay so the old pool must dial again before the new pool dials.
	old := tr.begin()
	defer tr.end(old)
	d.Addresses.Learn([]string{m.address()}, nil)
	upgrade := tr.begin()
	defer tr.end(upgrade)
	if old == upgrade {
		t.Fatal("the upgrade did not retire the old pool")
	}
	c := original.Load()
	c.Routed.Close()
	c.wait(t)
	// Below route.ConnectTimeout, which would end the blocked upgrade.
	ctx, cancel := context.WithTimeout(context.Background(), route.ConnectTimeout-time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", base+"/ok", nil)
	r, err := old.RoundTrip(req)
	releaseOnce.Do(func() { close(release) })
	if err != nil {
		t.Fatalf("the normal reconnect of the old pool did not get its relay: %v", err)
	}
	defer r.Body.Close()
	if b, err := io.ReadAll(r.Body); err != nil || string(b) != "ok" {
		t.Fatalf("old pool call = %q, %v", b, err)
	}
}

func TestLateDirectConfirmationFailureKeepsPost(t *testing.T) {
	m := newTestMachine(t)
	d := m.dialer(&races{}, route.NewMemory())
	var upgraded atomic.Bool
	tr := NewTransport(func(ctx context.Context) (net.Conn, error) {
		good := routetest.Fault{Kind: route.KindRelay, Host: "relay", Connect: time.Millisecond}
		cands := []route.Candidate[*routetest.Channel]{good.Candidate()}
		if upgraded.Load() {
			bad := routetest.Fault{
				Kind: route.KindDirect, Host: "direct.example", Connect: 900 * time.Millisecond,
				Transit: time.Millisecond, TransitErr: errors.New("write confirmation: broken pipe"),
			}
			cands = append(cands, bad.Candidate())
		}
		res, err := route.Race(ctx, cands, route.Policy{Memory: d.Memory, Peer: d.Peer})
		if err != nil {
			return nil, err
		}
		defer res.Channel.Close()
		if res.Kind != route.KindRelay {
			return nil, errors.New("the test direct candidate cannot complete")
		}
		return d.Room.dial(ctx, nil)
	})
	tr.Better = func() bool {
		return upgraded.Load() && d.Memory.Upgrade(d.Peer, []string{"direct.example"})
	}
	t.Cleanup(tr.CloseIdleConnections)
	get(t, tr, "/ok")

	upgraded.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/ok", strings.NewReader("write"))
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("POST with a working relay: %v", err)
	}
	defer resp.Body.Close()
	if b, err := io.ReadAll(resp.Body); err != nil || string(b) != "ok" {
		t.Fatalf("POST body = %q, %v", b, err)
	}
}

// seenClose is a channel whose close by net/http the test can wait for.
// The HTTP/2 connection closes its conn only after it marked itself
// unusable: a call that begins later dials a new channel. A call that
// begins after the channel ended but before the connection's read loop
// saw that end is written to the dead connection and fails ("use of
// closed network connection"); HTTP/2 does not retry it.
type seenClose struct {
	*Routed
	once   sync.Once
	closed chan struct{}
}

func newSeenClose(c net.Conn) *seenClose {
	return &seenClose{Routed: c.(*Routed), closed: make(chan struct{})}
}

func (c *seenClose) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Routed.Close()
}

// wait returns when net/http closed the channel.
func (c *seenClose) wait(t *testing.T) {
	t.Helper()
	select {
	case <-c.closed:
	case <-time.After(20 * time.Second):
		t.Fatal("net/http did not close the ended channel")
	}
}
