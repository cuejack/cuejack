package federation

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/relay/route"
)

// testMachine is a synthetic machine B for the dialer's tests: a
// loopback direct listener and a federation room at a local relay, both
// with one Mac key, serving HTTP/2 on their channels.
type testMachine struct {
	t   *testing.T
	key *relay.MacKey
	// own is A's key.
	own    *ecdh.PrivateKey
	direct *httptest.Server
	room   string

	mu sync.Mutex
	// directKey answers the direct path's handshake (the pin test gives
	// another key).
	directKey *relay.MacKey
	// silent: after the handshake the direct path reads nothing more.
	silent bool
	// raw, when set, gets the direct path's carriers in place of the
	// HTTP/2 server.
	raw chan *Carrier
	// accepted are the direct path's carriers; refused its failed
	// handshakes.
	accepted []*Carrier
	sockets  []*websocket.Conn
	refused  []error
	lis      *oneConn
}

type rawSocket struct{ ws *websocket.Conn }

func (s rawSocket) Send(ctx context.Context, f []byte) error {
	return s.ws.Write(ctx, websocket.MessageBinary, f)
}
func (s rawSocket) Recv(ctx context.Context) ([]byte, error) {
	_, b, err := s.ws.Read(ctx)
	return b, err
}
func (s rawSocket) Close() error { return s.ws.CloseNow() }

func newTestMachine(t *testing.T) *testMachine {
	t.Helper()
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own, err := ecdh.X25519().GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &testMachine{t: t, key: key, own: own, directKey: key, lis: &oneConn{c: make(chan net.Conn, 64), done: make(chan struct{})}}
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: mux, Protocols: &protos}
	go srv.Serve(m.lis)
	t.Cleanup(func() { srv.Close() })
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	m.direct = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != DirectPath {
			http.NotFound(w, r)
			return
		}
		m.serveDirect(ctx, w, r)
	}))
	t.Cleanup(m.direct.Close)
	relaySrv := httptest.NewServer(&devrelay.Server{})
	t.Cleanup(relaySrv.Close)
	base := "ws://" + relaySrv.Listener.Addr().String()
	m.room = connector.RoomURL(base, RoomID(key))
	done := make(chan struct{})
	go func() {
		defer close(done)
		connector.KeepRoom(ctx, connector.Host{Name: "test", URL: func(context.Context) (string, error) { return base, nil },
			Key: func() (*relay.MacKey, error) { return key, nil }, Label: RoomLabel,
			Room: connector.Room{Protocol: Protocol, MaxChannels: 48, Handler: roomHandler{m}}})
	}()
	t.Cleanup(func() { stop(); <-done })
	deadline := time.Now().Add(20 * time.Second)
	for {
		c, err := (Room{URL: m.room, HostKey: key.Public(), Key: own}).dial(context.Background(), nil)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the room is not at the relay: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return m
}

type roomHandler struct{ m *testMachine }

func (roomHandler) AuthorizeRelay(context.Context, []byte) (func(), error) { return nil, nil }
func (h roomHandler) ServeChannel(life context.Context, conn *relay.Conn) {
	c := NewCarrier(conn)
	defer c.Close()
	h.m.lis.c <- c
	select {
	case <-c.Done():
	case <-life.Done():
	}
}

func (m *testMachine) serveDirect(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(relay.MaxFrame)
	m.mu.Lock()
	key, silent, raw := m.directKey, m.silent, m.raw
	m.mu.Unlock()
	var t relay.Transport = rawSocket{ws}
	if !silent {
		live := connector.NewLive(ctx, ws)
		defer live.Wait()
		defer live.Close()
		t = live
	}
	conn, err := relay.Accept(ctx, t, relay.MacConfig{Key: key, Protocol: Protocol, Authorize: func(*ecdh.PublicKey) error { return nil }})
	if err != nil {
		m.mu.Lock()
		m.refused = append(m.refused, err)
		m.mu.Unlock()
		return
	}
	if silent {
		<-ctx.Done() // the socket stays open and is never read
		return
	}
	c := NewCarrier(conn)
	defer c.Close()
	m.mu.Lock()
	m.accepted = append(m.accepted, c)
	m.sockets = append(m.sockets, ws)
	m.mu.Unlock()
	if raw != nil {
		raw <- c
	} else {
		m.lis.c <- c
	}
	select {
	case <-c.Done():
	case <-ctx.Done():
	}
}

func (m *testMachine) address() string { return "ws://" + m.direct.Listener.Addr().String() }

func (m *testMachine) directCarrier(i int) *Carrier {
	m.t.Helper()
	var c *Carrier
	waitFor(m.t, "a direct channel on the machine", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.accepted) > i {
			c = m.accepted[i]
		}
		return c != nil
	})
	return c
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// races records a dialer's race records.
type races struct {
	mu  sync.Mutex
	all []RaceRecord
}

func (r *races) add(rec RaceRecord) { r.mu.Lock(); r.all = append(r.all, rec); r.mu.Unlock() }
func (r *races) last(t *testing.T) RaceRecord {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.all) == 0 {
		t.Fatal("no race was recorded")
	}
	return r.all[len(r.all)-1]
}
func (r *races) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.all) }

// deadRoom is a room URL where no relay listens.
func deadRoom(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return "ws://" + addr + "/v1/table/none"
}

func (m *testMachine) dialer(rec *races, mem *route.Memory, addresses ...string) *Dialer {
	a := &Addresses{}
	a.Learn(addresses, nil)
	return &Dialer{Room: Room{URL: m.room, HostKey: m.key.Public(), Key: m.own}, Addresses: a, Memory: mem, Peer: "pair_test",
		Raced: rec.add, Logf: m.t.Logf}
}

func get(t *testing.T, tr http.RoundTripper, path string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func attempt(t *testing.T, r RaceRecord, kind route.Kind) route.Attempt {
	t.Helper()
	for _, a := range r.Attempts {
		if a.Kind == kind {
			return a
		}
	}
	t.Fatalf("no %s attempt in %s", kind, r)
	return route.Attempt{}
}

// A pairing without an address, then with a good address.
func TestDialerDirectOrRelay(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	var rec races
	// No address: one relay attempt.
	var lat Latency
	tr := NewTransport(lat.Dial(m.dialer(&rec, route.NewMemory()).Dial, nil))
	defer tr.CloseIdleConnections()
	mrt := lat.Measure(tr)
	call := func(rt http.RoundTripper) {
		t.Helper()
		ctx, sample := WithSample(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/ok", nil)
		res, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		sample.Commit()
	}
	call(mrt)
	if r := rec.last(t); r.Kind != route.KindRelay || len(r.Attempts) != 1 || r.Err != nil {
		t.Fatalf("no address: %s", r)
	}
	if r := lat.Read(); r.Kind != route.KindRelay || r.Host != "" || r.Relay.Calls != 1 || r.Direct.Calls != 0 || r.Connects != 1 {
		t.Fatalf("relay record: %+v", r)
	}
	// A good address: the direct attempt wins inside its head start.
	var lat2 Latency
	d := m.dialer(&rec, route.NewMemory(), m.address())
	tr2 := NewTransport(lat2.Dial(d.Dial, nil))
	defer tr2.CloseIdleConnections()
	mrt2 := lat2.Measure(tr2)
	call(mrt2)
	call(mrt2)
	host := strings.TrimPrefix(m.address(), "ws://")
	r := rec.last(t)
	if r.Kind != route.KindDirect || r.Host != host || attempt(t, r, route.KindDirect).Outcome != route.Won || attempt(t, r, route.KindDirect).RTT <= 0 {
		t.Fatalf("a good address: %s", r)
	}
	if !strings.HasPrefix(r.String(), "winner direct "+host+" in ") || !strings.Contains(r.String(), "; direct "+host+" won handshake ") {
		t.Fatalf("race line: %s", r)
	}
	if got := lat2.Read(); got.Kind != route.KindDirect || got.Host != host || got.Direct.Calls != 2 || got.Relay.Calls != 0 {
		t.Fatalf("direct record: %+v", got)
	}
	if rec.count() != 2 {
		t.Fatalf("%d races for two transports", rec.count())
	}
}

func TestDirectWhenRelayDown(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, route.NewMemory(), m.address())
	d.Room.URL = deadRoom(t)
	tr := NewTransport(d.Dial)
	defer tr.CloseIdleConnections()
	if got := get(t, tr, "/ok"); got != "ok" {
		t.Fatalf("answer %q", got)
	}
	if r := rec.last(t); r.Kind != route.KindDirect || r.Err != nil {
		t.Fatalf("race: %s", r)
	}
	// Both down: one race, one error, no second race in the request.
	m.direct.Close()
	tr.CloseIdleConnections()
	before := rec.count()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/ok", nil)
	if _, err := tr.RoundTrip(req); err == nil {
		t.Fatal("a call with no route succeeded")
	}
	r := rec.last(t)
	if rec.count() != before+1 || r.Err == nil || !strings.HasPrefix(r.String(), "no winner (every attempt failed)") {
		t.Fatalf("%d races, last %s", rec.count()-before, r)
	}
}

// An address where nothing answers.
func TestStaleAddressFallsBack(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	var rec races
	stale := strings.Replace(deadRoom(t), "/v1/table/none", "", 1)
	d := m.dialer(&rec, route.NewMemory(), stale)
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r := rec.last(t)
	if kind, _ := c.(*Routed).Route(); kind != route.KindRelay || attempt(t, r, route.KindDirect).Outcome != route.Failed {
		t.Fatalf("race: %s", r)
	}
	if !strings.Contains(r.String(), "failed (network") {
		t.Fatalf("the line has no failure class: %s", r)
	}
	c.Close()
	c, err = d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r = rec.last(t)
	if a := attempt(t, r, route.KindDirect); !a.Cooled || a.Outcome != route.NotStarted || r.Kind != route.KindRelay {
		t.Fatalf("second race: %s", r)
	}
	if !strings.Contains(r.String(), "not started (in cooldown)") {
		t.Fatalf("second line: %s", r)
	}
}

// Four typed addresses, the first three dead; then a failed read of the
// typed addresses.
func TestTypedAddressRaces(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	var rec races
	dead := []string{}
	for range 3 {
		dead = append(dead, strings.Replace(deadRoom(t), "/v1/table/none", "", 1))
	}
	good := m.address()
	var mu sync.Mutex
	typed := append(slices.Clone(dead), good)
	var readErr error
	d := m.dialer(&rec, route.NewMemory())
	d.Typed = func(context.Context) ([]TypedAddress, error) {
		mu.Lock()
		defer mu.Unlock()
		var out []TypedAddress
		for _, u := range typed {
			out = append(out, TypedAddress{URL: u})
		}
		return out, readErr
	}
	hostOf := func(u string) string { return strings.TrimPrefix(u, "ws://") }
	dial := func() RaceRecord {
		t.Helper()
		c, err := d.Dial(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		return rec.last(t)
	}
	r := dial()
	if r.Kind != route.KindRelay {
		t.Fatalf("first race: %s", r)
	}
	var hosts []string
	for _, a := range r.Attempts {
		if a.Kind == route.KindDirect {
			hosts = append(hosts, a.Host)
			if a.Outcome != route.Failed {
				t.Fatalf("a dead typed address did not fail: %s", r)
			}
		}
	}
	if !slices.Equal(hosts, []string{hostOf(dead[0]), hostOf(dead[1]), hostOf(dead[2])}) {
		t.Fatalf("the first race tried %v, not the first 3 typed: %s", hosts, r)
	}
	r = dial()
	if r.Kind != route.KindDirect || r.Host != hostOf(good) {
		t.Fatalf("second race: the fourth typed address did not win: %s", r)
	}
	// A change takes effect at the next race: without typed addresses
	// the relay races alone.
	mu.Lock()
	typed = nil
	mu.Unlock()
	if r = dial(); r.Kind != route.KindRelay || len(r.Attempts) != 1 {
		t.Fatalf("after the owner removed them: %s", r)
	}
	mu.Lock()
	readErr = errors.New("the ledger is closed")
	mu.Unlock()
	before := rec.count()
	if _, err := d.Dial(context.Background()); err == nil || !strings.Contains(err.Error(), "the ledger is closed") || rec.count() != before {
		t.Fatalf("a failed read: %v, %d races", err, rec.count()-before)
	}
}

func TestDirectWrongKeyFails(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	other, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.directKey = other
	m.mu.Unlock()
	var rec races
	// Without the relay, no channel exists.
	d := m.dialer(&rec, route.NewMemory(), m.address())
	d.Room.URL = deadRoom(t)
	if c, err := d.Dial(context.Background()); err == nil {
		c.Close()
		t.Fatal("a channel to another key")
	}
	if a := attempt(t, rec.last(t), route.KindDirect); a.Outcome != route.Failed || a.RTT != 0 {
		t.Fatalf("attempt: %+v", a)
	}
	d = m.dialer(&rec, route.NewMemory(), m.address())
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if kind, _ := c.(*Routed).Route(); kind != route.KindRelay || !c.(*Routed).PeerKey().Equal(m.key.Public()) {
		t.Fatalf("race: %s", rec.last(t))
	}
}

// A verified handshake that does not get the claim.
func TestUnconfirmedCause(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, nil, m.address())
	addr, err := ParseAddress(m.address())
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	dial := route.Phased(d.connect(addr, nil), d.noise)
	c, err := dial(context.Background(), func() bool { asked++; return false })
	if err == nil {
		c.Close()
	}
	if !errors.Is(err, relay.ErrUnconfirmed) || asked != 1 || Diagnose(err).Kind != "unconfirmed" {
		t.Fatalf("an attempt without the claim: %v (asked %d, %s)", err, asked, Diagnose(err))
	}
	waitFor(t, "the machine's failed accept", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return len(m.refused) == 1
	})
	m.mu.Lock()
	n := len(m.accepted)
	m.mu.Unlock()
	if n != 0 {
		t.Fatal("an unconfirmed handshake gave the machine a channel")
	}
	// The race line names a loser by its outcome and gives it no failure
	// class.
	line := RaceRecord{Kind: route.KindRelay, Took: 310 * time.Millisecond, Attempts: []route.Attempt{
		{Kind: route.KindDirect, Host: "b.example", Outcome: route.Lost, RTT: 320 * time.Millisecond, Err: err},
		{Kind: route.KindRelay, Host: "relay", Outcome: route.Won, Claimed: true, RTT: 12 * time.Millisecond}}}.String()
	if line != "winner relay in 310ms; direct b.example lost handshake 320ms; relay won handshake 12ms" {
		t.Fatalf("line: %s", line)
	}
}

func TestDirectDialNoProxyNoRedirect(t *testing.T) {
	var proxied, elsewhere, asked atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxied.Add(1) }))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	status := http.StatusFound
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.URL.Path != DirectPath {
			t.Errorf("request: %s %v", r.URL.Path, r.Header)
		}
		if status == http.StatusFound {
			http.Redirect(w, r, other.URL+DirectPath, status)
			return
		}
		w.WriteHeader(status)
		w.Write(bytes.Repeat([]byte("x"), 2<<10))
	}))
	defer srv.Close()
	if tr := DirectTransport(); tr.Proxy != nil || !tr.DisableKeepAlives || tr.MaxResponseHeaderBytes != 16<<10 {
		t.Fatalf("transport: %+v", tr)
	}
	// A name that is not loopback, so the environment's proxy would
	// apply: the test's transport only maps the name to the listener.
	tr := DirectTransport()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	d := &Dialer{Client: DirectClient(tr)}
	connect := d.connect(Address{URL: "ws://b.example", Host: "b.example"}, nil)
	for _, st := range []int{http.StatusFound, http.StatusForbidden} {
		status = st
		_, err := connect(context.Background())
		var de *DirectError
		if !errors.As(err, &de) || de.Status != st || Diagnose(err).String() != fmt.Sprintf("direct refusal code=%d", st) {
			t.Fatalf("status %d: %v (%s)", st, err, Diagnose(err))
		}
		if strings.Contains(err.Error(), "xxx") {
			t.Fatalf("the error keeps the refusal's body: %v", err)
		}
	}
	if asked.Load() != 2 || proxied.Load() != 0 || elsewhere.Load() != 0 {
		t.Fatalf("%d requests, %d through the proxy, %d after a redirect", asked.Load(), proxied.Load(), elsewhere.Load())
	}
	// An answer with more than 16 KiB of headers is refused.
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Large", strings.Repeat("h", 20<<10))
		w.WriteHeader(http.StatusOK)
	}))
	defer big.Close()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, big.Listener.Addr().String())
	}
	if _, err := connect(context.Background()); err == nil {
		t.Fatal("an answer with 20 KiB of headers was read")
	}
}

// A local close, the transport's idle close, the machine's orderly close
// and the machine's socket cut. Each end comes at 10 s and the next race
// at 20 s, both before the dwell: without a close the next race retires
// the record as the route's end, so a chosen end that left no cooldown
// was settled at the close.
func TestDialerEndsAtEveryClose(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		path   string
		cooled bool
		line   string
	}{
		{"local close", false, "closed here (local close), chosen; memory: neutral"},
		{"idle close", false, "closed here (idle), chosen; memory: neutral"},
		{"peer close", false, "peer close code=0, chosen; memory: neutral"},
		// The kernel reports a cut as an end of file, or as a reset when
		// the cut socket still held bytes this side had sent: both are the
		// route's end.
		{"socket cut", true, "eof, broken; memory: failure, streak 1, cooldown 5m0s"},
		{"no close", true, "closed here (drain), broken; memory: failure, streak 1, cooldown 5m0s (at the next race)"},
	} {
		t.Run(c.path, func(t *testing.T) {
			t.Parallel()
			m := newTestMachine(t)
			var mu sync.Mutex
			now := time.Now()
			advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
			mem := route.NewMemoryAt(func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
			var rec races
			d := m.dialer(&rec, mem, m.address())
			var ends []ChannelEnd
			d.Ended = func(e ChannelEnd) { mu.Lock(); ends = append(ends, e); mu.Unlock() }
			// Without a relay, a cooled address is still tried: every
			// race gives a direct channel.
			d.Room.URL = deadRoom(t)
			var first *Routed
			dial := func(ctx context.Context) (net.Conn, error) {
				c, err := d.Dial(ctx)
				if r, ok := c.(*Routed); ok && first == nil {
					first = r
				}
				return c, err
			}
			tr := NewTransport(dial)
			defer tr.CloseIdleConnections()
			if c.path == "idle close" {
				tr.Idle = 100 * time.Millisecond
			}
			if got := get(t, tr, "/ok"); got != "ok" {
				t.Fatalf("answer %q", got)
			}
			advance(10 * time.Second)
			switch c.path {
			case "local close":
				tr.CloseIdleConnections()
			case "peer close":
				m.directCarrier(0).Close()
			case "socket cut":
				m.directCarrier(0)
				m.mu.Lock()
				m.sockets[0].CloseNow()
				m.mu.Unlock()
			}
			if c.path != "no close" {
				waitFor(t, "the channel's close", func() bool { return isClosed(first.Carrier.closed) })
				// Its end reached the machine too.
				<-m.directCarrier(0).Done()
			}
			advance(10 * time.Second)
			conn, err := d.Dial(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if cooled := attempt(t, rec.last(t), route.KindDirect).Cooled; cooled != c.cooled {
				t.Fatalf("cooled = %v, want %v: %s", cooled, c.cooled, rec.last(t))
			}
			if c.path == "no close" {
				first.Close()
			}
			mu.Lock()
			defer mu.Unlock()
			if len(ends) != 1 {
				t.Fatalf("%d end lines: %v", len(ends), ends)
			}
			line := ends[0].String()
			if c.path == "socket cut" {
				line = strings.Replace(line, ", reset, broken;", ", eof, broken;", 1)
			}
			prefix := "direct " + strings.TrimPrefix(m.address(), "ws://") + ", age "
			if !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, ", "+c.line) {
				t.Fatalf("end line %q, want %q…%q", line, prefix, c.line)
			}
		})
	}
}

// h2Raw speaks just enough HTTP/2 on a carrier to send a GOAWAY while a
// response is open.
type h2Raw struct {
	c       net.Conn
	mu      sync.Mutex
	headers chan uint32
}

func (s *h2Raw) frame(typ, flags byte, id uint32, p []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := make([]byte, 9, 9+len(p))
	h[0], h[1], h[2], h[3], h[4] = byte(len(p)>>16), byte(len(p)>>8), byte(len(p)), typ, flags
	binary.BigEndian.PutUint32(h[5:], id)
	_, err := s.c.Write(append(h, p...))
	return err
}

func (s *h2Raw) read() {
	defer close(s.headers)
	if _, err := io.ReadFull(s.c, make([]byte, 24)); err != nil { // the client preface
		return
	}
	for {
		h := make([]byte, 9)
		if _, err := io.ReadFull(s.c, h); err != nil {
			return
		}
		p := make([]byte, int(h[0])<<16|int(h[1])<<8|int(h[2]))
		if _, err := io.ReadFull(s.c, p); err != nil {
			return
		}
		switch {
		case h[3] == 4 && h[4]&1 == 0: // SETTINGS: acknowledge
			go s.frame(4, 1, 0, nil)
		case h[3] == 1: // HEADERS
			s.headers <- binary.BigEndian.Uint32(h[5:]) & 0x7fffffff
		}
	}
}

// The machine sends a GOAWAY while a response is still open.
func TestGoawayDrainsOldChannel(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	m.raw = make(chan *Carrier, 4)
	var rec races
	d := m.dialer(&rec, route.NewMemory(), m.address())
	d.Room.URL = deadRoom(t)
	var mu sync.Mutex
	var handed []*Routed
	tr := NewTransport(func(ctx context.Context) (net.Conn, error) {
		c, err := d.Dial(ctx)
		if r, ok := c.(*Routed); ok {
			mu.Lock()
			handed = append(handed, r)
			mu.Unlock()
		}
		return c, err
	})
	defer tr.CloseIdleConnections()
	goaway, sent, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		for n := 1; ; n++ {
			var c *Carrier
			select {
			case c = <-m.raw:
			case <-finish:
				return
			}
			go func(n int) {
				s := &h2Raw{c: c, headers: make(chan uint32, 8)}
				go s.read()
				s.frame(4, 0, 0, nil) // SETTINGS
				id, ok := <-s.headers
				if !ok || s.frame(1, 4, id, []byte{0x88}) != nil { // :status 200
					return
				}
				if n > 1 {
					s.frame(0, 1, id, []byte("new"))
					return
				}
				s.frame(0, 0, id, []byte("a"))
				<-goaway
				last := make([]byte, 8)
				binary.BigEndian.PutUint32(last, id)
				s.frame(7, 0, 0, last) // GOAWAY, no error
				close(sent)
				<-finish
				s.frame(0, 1, id, []byte("b"))
			}(n)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := &http.Client{Transport: tr}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/old", nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		b   []byte
		err error
	}
	old := make(chan answer, 1)
	go func() {
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		old <- answer{b, err}
	}()
	close(goaway)
	<-sent
	// The next request goes to a new channel, by one more race. The
	// transport may read the GOAWAY a moment after it was sent.
	waitFor(t, "a request on a new channel", func() bool {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/new", nil)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		return err == nil && string(b) == "new"
	})
	if rec.count() != 2 {
		t.Fatalf("%d races", rec.count())
	}
	mu.Lock()
	first := handed[0]
	mu.Unlock()
	// The old channel is retired, not closed: its response is open.
	if isClosed(first.Carrier.closed) || isClosed(first.Carrier.readDone) {
		t.Fatal("the new race closed the old channel while its response was open")
	}
	close(finish)
	if got := <-old; got.err != nil || string(got.b) != "ab" {
		t.Fatalf("the old response: %q %v", got.b, got.err)
	}
	waitFor(t, "the drained channel's end", func() bool { return isClosed(first.Carrier.closed) })
	<-m.directCarrier(0).Done()
}

// silentChannel is A's direct channel to a machine that completed the
// handshake and then reads nothing: no pong, no data.
func silentChannel(t *testing.T, writeBound time.Duration) (*Routed, <-chan error) {
	t.Helper()
	m := newTestMachine(t)
	m.silent = true
	var rec races
	d := m.dialer(&rec, route.NewMemory(), m.address())
	d.Room.URL = deadRoom(t)
	d.writeBound = writeBound
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r := c.(*Routed)
	if kind, _ := r.Route(); kind != route.KindDirect {
		t.Fatalf("race: %s", rec.last(t))
	}
	ended := make(chan error, 1)
	r.OnEnd(func(err error) { ended <- err })
	return r, ended
}

// The write bound is 1 s here: the claim does not depend on its length.
func TestDirectWriteBound(t *testing.T) {
	if testing.Short() {
		t.Skip("waits the write bound")
	}
	t.Parallel()
	c, _ := silentChannel(t, time.Second)
	defer c.Close()
	// The machine reads nothing, so the socket's buffers fill and a
	// write blocks.
	chunk := make([]byte, 1<<20)
	start := time.Now()
	var err error
	for i := 0; i < 256 && err == nil; i++ {
		_, err = c.Write(chunk)
	}
	if !errors.Is(err, context.DeadlineExceeded) || Diagnose(err).Kind != "deadline" {
		t.Fatalf("write: %v after %s", err, time.Since(start))
	}
	if time.Since(start) > 22*time.Second {
		t.Fatalf("the write bound took %s: the silence ended the socket, not the bound", time.Since(start))
	}
}

// Not parallel: the wake is the process's.
func TestDirectWakeProbe(t *testing.T) {
	c, ended := silentChannel(t, 0)
	defer c.Close()
	// The liveness loop takes the wake signal when it starts.
	time.Sleep(200 * time.Millisecond)
	connector.Wake()
	select {
	case err := <-ended:
		if !strings.Contains(err.Error(), "no answer after a wake") {
			t.Fatalf("end: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a direct channel that did not answer after a wake stayed open")
	}
}

func TestCarrierCloseKeepsCause(t *testing.T) {
	p, h, _ := channel(t)
	c := NewCarrier(p)
	h.Close(context.Background(), relay.CloseShutdown)
	<-c.readDone
	c.Close()
	var ce *relay.CloseError
	if _, err := c.Read(make([]byte, 1)); !errors.As(err, &ce) || ce.Code != relay.CloseShutdown {
		t.Fatalf("read after the close: %v", err)
	}
	if _, err := c.Write([]byte("x")); !errors.As(err, &ce) {
		t.Fatalf("write after the close: %v", err)
	}
	// A carrier that this side closed first is closed, no more.
	p2, _, _ := channel(t)
	c2 := NewCarrier(p2)
	c2.Close()
	<-c2.readDone
	if _, err := c2.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read after an own close: %v", err)
	}
}

func TestRaceLogCountsRepeats(t *testing.T) {
	away := &connector.RoomError{Status: 503, Reason: "host away"}
	fail := func(took time.Duration) RaceRecord {
		return RaceRecord{Took: took, Err: errors.New("no route"), Attempts: []route.Attempt{
			{Kind: route.KindDirect, Host: "b.example", Outcome: route.Failed, Cooled: true, Err: &DirectError{Status: 502}},
			{Kind: route.KindRelay, Host: "relay", Outcome: route.Failed, Err: away}}}
	}
	win := RaceRecord{Kind: route.KindRelay, Took: 20 * time.Millisecond, Attempts: []route.Attempt{
		{Kind: route.KindRelay, Host: "relay", Outcome: route.Won, Claimed: true, RTT: 19 * time.Millisecond}}}
	var l RaceLog
	line, ok := l.Line(fail(time.Millisecond))
	if want := `no winner (every attempt failed) in 1ms; direct b.example failed (in cooldown) (direct refusal code=502); relay failed (relay refusal code=503 reason="host away")`; !ok || line != want {
		t.Fatalf("first failure: %q %v", line, ok)
	}
	for i := range 3 {
		if line, ok := l.Line(fail(time.Duration(i) * time.Second)); ok {
			t.Fatalf("a repeated failure got a line: %s", line)
		}
	}
	if line, ok := l.Line(win); !ok || line != "winner relay in 20ms; relay won handshake 19ms; the failure before this line repeated 3 more times" {
		t.Fatalf("the win after them: %q %v", line, ok)
	}
	if line, ok := l.Line(win); !ok || line != "winner relay in 20ms; relay won handshake 19ms" {
		t.Fatalf("a second win: %q %v", line, ok)
	}
	// The same failure after a win is a new line.
	if _, ok := l.Line(fail(0)); !ok {
		t.Fatal("a failure after a win got no line")
	}
	other := fail(0)
	other.Attempts[0].Err = &DirectError{Status: 404}
	if line, ok := l.Line(other); !ok || !strings.Contains(line, "code=404") {
		t.Fatalf("another failure: %q %v", line, ok)
	}
}

func TestDialerEndsWhenChannelEnds(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, route.NewMemory(), m.address())
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r := c.(*Routed)
	if kind, host := r.Route(); kind != route.KindDirect || host == "" {
		t.Fatalf("race: %s", rec.last(t))
	}
	// Nobody on A reads or closes the channel; the machine closes it.
	m.directCarrier(0).Close()
	waitFor(t, "the end of the result", func() bool { return isClosed(r.Carrier.closed) })
	var ce *relay.CloseError
	if _, err := r.Read(make([]byte, 1)); !errors.As(err, &ce) || ce.Code != relay.CloseNormal {
		t.Fatalf("read after the end: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

// The machine allows one stream at a time and holds a response open.
func TestStreamLimitQueuesOnOneChannel(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	m.raw = make(chan *Carrier, 4)
	var rec races
	d := m.dialer(&rec, route.NewMemory(), m.address())
	d.Room.URL = deadRoom(t)
	tr := NewTransport(d.Dial)
	defer tr.CloseIdleConnections()
	finish, stop := make(chan struct{}), make(chan struct{})
	defer close(stop)
	go func() {
		for n := 1; ; n++ {
			var c *Carrier
			select {
			case c = <-m.raw:
			case <-stop:
				return
			}
			go func(n int) {
				s := &h2Raw{c: c, headers: make(chan uint32, 16)}
				go s.read()
				// SETTINGS: MAX_CONCURRENT_STREAMS (3) = 1.
				s.frame(4, 0, 0, []byte{0, 3, 0, 0, 0, 1})
				first := n == 1
				for id := range s.headers {
					s.frame(1, 4, id, []byte{0x88}) // :status 200
					if first {
						first = false
						s.frame(0, 0, id, []byte("a"))
						go func() {
							<-finish
							s.frame(0, 1, id, []byte("b"))
						}()
						continue
					}
					s.frame(0, 1, id, fmt.Appendf(nil, "channel %d", n))
				}
			}(n)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/held", nil)
	res, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(res.Body, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	// The channel is at its stream limit: a request waits for a stream,
	// and ends with its own deadline when none comes in time.
	short, cancelShort := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancelShort()
	req, _ = http.NewRequestWithContext(short, http.MethodGet, base+"/short", nil)
	if res, err := tr.RoundTrip(req); !errors.Is(err, context.DeadlineExceeded) {
		if err == nil {
			res.Body.Close()
		}
		t.Fatalf("a request with a deadline at the stream limit: %v after %d races", err, rec.count())
	}
	second := make(chan string, 1)
	go func() { second <- get(t, tr, "/second") }()
	select {
	case got := <-second:
		t.Fatalf("a request at the stream limit did not wait: it got %q after %d races", got, rec.count())
	case <-time.After(500 * time.Millisecond):
	}
	if rec.count() != 1 {
		t.Fatalf("%d races while the channel was at its stream limit", rec.count())
	}
	close(finish)
	rest, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || string(rest) != "b" {
		t.Fatalf("the held response: %q %v", rest, err)
	}
	if got := <-second; got != "channel 1" {
		t.Fatalf("the waiting request: %q", got)
	}
	if got := get(t, tr, "/third"); got != "channel 1" {
		t.Fatalf("the next request: %q", got)
	}
	if rec.count() != 1 {
		t.Fatalf("%d races", rec.count())
	}
}

// rawPeer serves one direct carrier of m with raw HTTP/2: it counts the
// requests and answers "ok" to each while answer says so.
type rawPeer struct {
	seen   atomic.Int32
	answer atomic.Bool
	mu     sync.Mutex
	s      *h2Raw
	// waiting are the requests that came while a late peer was not open.
	waiting []uint32
	late    bool
}

// serveRaw starts a rawPeer that advertises limit streams. A late peer
// sends no SETTINGS and no answer until open; without open it is a
// machine whose SETTINGS never come.
func serveRaw(t *testing.T, m *testMachine, limit uint32, late bool) *rawPeer {
	t.Helper()
	m.raw = make(chan *Carrier, 4)
	p := &rawPeer{late: late}
	p.answer.Store(!late)
	settings := []byte{0, 3, byte(limit >> 24), byte(limit >> 16), byte(limit >> 8), byte(limit)}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		var c *Carrier
		select {
		case c = <-m.raw:
		case <-stop:
			return
		}
		s := &h2Raw{c: c, headers: make(chan uint32, 1024)}
		go s.read()
		p.mu.Lock()
		p.s = s
		if !p.late {
			s.frame(4, 0, 0, settings)
		}
		p.mu.Unlock()
		for id := range s.headers {
			p.mu.Lock()
			p.seen.Add(1)
			switch {
			case p.answer.Load():
				s.frame(1, 4, id, []byte{0x88})
				s.frame(0, 1, id, []byte("ok"))
			case p.late:
				p.waiting = append(p.waiting, id)
			}
			p.mu.Unlock()
		}
	}()
	return p
}

// open makes a late peer send its SETTINGS with limit streams and answer
// the requests that wait, and each one after them.
func (p *rawPeer) open(limit uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.late = false
	p.s.frame(4, 0, 0, []byte{0, 3, byte(limit >> 24), byte(limit >> 16), byte(limit >> 8), byte(limit)})
	p.answer.Store(true)
	for _, id := range p.waiting {
		p.s.frame(1, 4, id, []byte{0x88})
		p.s.frame(0, 1, id, []byte("ok"))
	}
	p.waiting = nil
}

// A burst of more callers than MaxCalls and than the machine's stream
// limit, on a warmed connection. Without the bound, 251 callers that
// hold a connection of 250 streams send nothing until their contexts
// end.
func TestCallBurstCompletesOnOneChannel(t *testing.T) {
	t.Parallel()
	// A warmed connection with the machine's limit; and a new connection
	// whose SETTINGS come late, so the burst meets the 100 streams that
	// Go's client assumes before them.
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late SETTINGS %v", late), func(t *testing.T) {
			t.Parallel()
			callBurst(t, late)
		})
	}
}

func callBurst(t *testing.T, late bool) {
	m := newTestMachine(t)
	peer := serveRaw(t, m, MaxStreams, late)
	var rec races
	d := m.dialer(&rec, route.NewMemory(), m.address())
	d.Room.URL = deadRoom(t)
	tr := NewTransport(d.Dial)
	defer tr.CloseIdleConnections()
	warm := 0
	if !late {
		warm = 1
		if got := get(t, tr, "/warm"); got != "ok" {
			t.Fatalf("warm: %q", got)
		}
	}
	const n = MaxStreams + 50
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// On the warmed connection each caller stops when it has the
	// connection, so the callers that hold it at one time can be counted.
	holding := make(chan struct{}, n)
	release := make(chan struct{})
	var wg sync.WaitGroup
	var done, failed atomic.Int32
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
				if !late {
					holding <- struct{}{}
					<-release
				}
			}}
			req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, base+"/burst", nil)
			res, err := tr.RoundTrip(req)
			if err == nil {
				_, err = io.Copy(io.Discard, res.Body)
				res.Body.Close()
			}
			if err != nil {
				failed.Add(1)
				return
			}
			done.Add(1)
		}()
	}
	if late {
		// On a new connection the callers wait for one dial, so they are
		// counted at the machine: MaxCalls requests reach it before its
		// SETTINGS, and no more while none of them is answered.
		waitFor(t, "the requests before SETTINGS", func() bool { return peer.seen.Load() == MaxCalls })
		time.Sleep(300 * time.Millisecond)
		if got := peer.seen.Load(); got != MaxCalls {
			t.Fatalf("%d requests in flight at once", got)
		}
		peer.open(MaxStreams)
	} else {
		for range MaxCalls {
			select {
			case <-holding:
			case <-ctx.Done():
				t.Fatal("fewer than MaxCalls callers got the connection")
			}
		}
		select {
		case <-holding:
			t.Fatalf("more than %d callers hold the connection at once", MaxCalls)
		case <-time.After(300 * time.Millisecond):
		}
		close(release)
	}
	wg.Wait()
	if done.Load() != n || failed.Load() != 0 {
		t.Fatalf("%d of %d calls completed, %d failed", done.Load(), n, failed.Load())
	}
	if got := peer.seen.Load(); int(got) != n+warm || rec.count() != 1 || len(tr.slots) != 0 {
		t.Fatalf("the machine saw %d requests, %d races, %d places still held", got, rec.count(), len(tr.slots))
	}
}

func TestCallPlaceEndsWithBodyOrContext(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	peer := serveRaw(t, m, MaxStreams, false)
	var rec races
	d := m.dialer(&rec, route.NewMemory(), m.address())
	d.Room.URL = deadRoom(t)
	tr := NewTransport(d.Dial)
	defer tr.CloseIdleConnections()
	if got := get(t, tr, "/warm"); got != "ok" {
		t.Fatalf("warm: %q", got)
	}
	places := func(want int) {
		t.Helper()
		waitFor(t, fmt.Sprintf("%d places held", want), func() bool { return len(tr.slots) == want })
	}
	places(0)
	// MaxCalls calls wait for answers that do not come.
	peer.answer.Store(false)
	held, cancelHeld := context.WithCancel(context.Background())
	defer cancelHeld()
	var wg sync.WaitGroup
	for range MaxCalls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(held, http.MethodGet, base+"/held", nil)
			if res, err := tr.RoundTrip(req); err == nil {
				res.Body.Close()
			}
		}()
	}
	waitFor(t, "the held requests at the machine", func() bool { return peer.seen.Load() == 1+MaxCalls })
	places(MaxCalls)
	// One more waits for a place, with its deadline, outside the connection.
	short, cancelShort := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelShort()
	got := false
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { got = true }}
	req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(short, trace), http.MethodGet, base+"/waits", nil)
	if _, err := tr.RoundTrip(req); !errors.Is(err, context.DeadlineExceeded) || got {
		t.Fatalf("a call past the bound: %v, had the connection: %v", err, got)
	}
	if len(tr.slots) != MaxCalls || peer.seen.Load() != 1+MaxCalls {
		t.Fatalf("after the wait ended: %d places, %d requests at the machine", len(tr.slots), peer.seen.Load())
	}
	// The held calls' contexts end: their round trips fail, their places
	// are free.
	cancelHeld()
	wg.Wait()
	places(0)
	// An answered call holds its place while its body is open.
	peer.answer.Store(true)
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, base+"/open", nil)
	res, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(res.Body); string(b) != "ok" || len(tr.slots) != 1 {
		t.Fatalf("an open body: %q, %d places", b, len(tr.slots))
	}
	res.Body.Close()
	res.Body.Close()
	places(0)
	// A reader that never closes holds its place until its context ends.
	lazy, cancelLazy := context.WithCancel(context.Background())
	defer cancelLazy()
	req, _ = http.NewRequestWithContext(lazy, http.MethodGet, base+"/lazy", nil)
	if _, err := tr.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	places(1)
	cancelLazy()
	places(0)
	if rec.count() != 1 {
		t.Fatalf("%d races", rec.count())
	}
}

// The limit Go's client assumes before B's SETTINGS arrive is read from
// the transport itself, so a Go that changes it fails here.
func TestCallBoundBelowStreamLimits(t *testing.T) {
	t.Parallel()
	if MaxCalls >= MaxStreams || MaxCalls >= preSettingsStreams || MaxCalls > MaxWork {
		t.Fatalf("MaxCalls %d, MaxStreams %d, before SETTINGS %d, MaxWork %d", MaxCalls, MaxStreams, preSettingsStreams, MaxWork)
	}
	m := newTestMachine(t)
	peer := serveRaw(t, m, MaxStreams, true) // its SETTINGS never come
	var rec races
	d := m.dialer(&rec, route.NewMemory(), m.address())
	d.Room.URL = deadRoom(t)
	tr := NewTransport(d.Dial)
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	// Past the transport's own bound, on purpose, so on the inner
	// transport; one call at a time, so each is the only one that waits
	// for the connection.
	call := func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/pending", nil)
			if res, err := tr.cur.RoundTrip(req); err == nil {
				res.Body.Close()
			}
		}()
	}
	for i := range preSettingsStreams {
		call()
		waitFor(t, "a stream before SETTINGS", func() bool { return peer.seen.Load() == int32(i+1) })
	}
	call()
	time.Sleep(300 * time.Millisecond)
	if got := peer.seen.Load(); got != preSettingsStreams {
		t.Errorf("Go's client opened %d streams before SETTINGS, not %d", got, preSettingsStreams)
	}
	cancel()
	wg.Wait()
}

// h2Frame is one HTTP/2 frame a framePeer read.
type h2Frame struct {
	typ, flags byte
	id         uint32
	data       []byte
}

// readFrames reads the client preface and then every frame of c.
func readFrames(c net.Conn, out chan<- h2Frame) {
	defer close(out)
	if _, err := io.ReadFull(c, make([]byte, 24)); err != nil {
		return
	}
	for {
		h := make([]byte, 9)
		if _, err := io.ReadFull(c, h); err != nil {
			return
		}
		b := make([]byte, int(h[0])<<16|int(h[1])<<8|int(h[2]))
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		out <- h2Frame{h[3], h[4], binary.BigEndian.Uint32(h[5:]) & 0x7fffffff, b}
	}
}

// Cancelled streams whose PING the machine did not answer count against
// the stream limit beside the callers. With that debt at the rest of the
// limit (MaxStreams - MaxCalls + 1) and the machine's HTTP/2 layer
// answering no PING, MaxCalls callers hold the connection and none can
// send. With one reset less the callers progress on the first channel.
// The test's two timeouts are short.
func TestHTTP2LivenessEndsStalledChannel(t *testing.T) {
	t.Parallel()
	const after, wait = 2 * time.Second, time.Second
	for _, c := range []struct {
		name  string
		debt  int
		races int
	}{{"debt below the rest of the limit", MaxStreams - MaxCalls, 1}, {"debt at the rest of the limit", MaxStreams - MaxCalls + 1, 2}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newTestMachine(t)
			m.raw = make(chan *Carrier, 4)
			var rec races
			d := m.dialer(&rec, route.NewMemory(), m.address())
			d.Room.URL = deadRoom(t)
			tr := NewTransport(d.Dial)
			defer tr.CloseIdleConnections()
			if tr.cur.HTTP2.SendPingTimeout != PingAfter || tr.cur.HTTP2.PingTimeout != PingWait ||
				PingAfter != connector.PingInterval || PingAfter+PingWait != connector.Silence {
				t.Fatalf("liveness %s and %s", tr.cur.HTTP2.SendPingTimeout, tr.cur.HTTP2.PingTimeout)
			}
			tr.cur.HTTP2.SendPingTimeout, tr.cur.HTTP2.PingTimeout = after, wait

			// The first channel answers while answer is set, never
			// answers a PING, and sends a frame of its own when asked
			// (alive), so the test can build the debt without the
			// liveness rule ending the channel first. Later channels
			// answer everything.
			var answer atomic.Bool
			answer.Store(true)
			var seen [3]atomic.Int32
			headers, resets := make(chan uint32, 4096), make(chan uint32, 4096)
			alive, stop := make(chan struct{}), make(chan struct{})
			defer close(stop)
			pings := make(chan struct{}, 64)
			// acks gets the first channel's PING answers: the client
			// read the machine's own PING.
			acks := make(chan struct{}, 64)
			go func() {
				for n := 1; n < len(seen); n++ {
					var c *Carrier
					select {
					case c = <-m.raw:
					case <-stop:
						return
					}
					go func(n int) {
						s := &h2Raw{c: c}
						frames := make(chan h2Frame, 4096)
						go readFrames(c, frames)
						s.frame(4, 0, 0, []byte{0, 3, 0, 0, 0, MaxStreams})
						for {
							var f h2Frame
							var ok bool
							select {
							case f, ok = <-frames:
							case <-alive:
								if n == 1 {
									s.frame(6, 0, 0, make([]byte, 8)) // the machine's own PING
								}
								continue
							}
							if !ok {
								return
							}
							switch {
							case f.typ == 4 && f.flags&1 == 0:
								s.frame(4, 1, 0, nil)
							case f.typ == 1:
								seen[n].Add(1)
								if n == 1 {
									headers <- f.id
								}
								if n > 1 || answer.Load() {
									s.frame(1, 4, f.id, []byte{0x88})
									s.frame(0, 1, f.id, []byte("ok"))
								}
							case f.typ == 3:
								resets <- f.id
							case f.typ == 6 && f.flags&1 == 0:
								if n > 1 {
									s.frame(6, 1, 0, f.data)
								} else {
									pings <- struct{}{}
								}
							case f.typ == 6 && n == 1:
								acks <- struct{}{}
							}
						}
					}(n)
				}
			}()
			if got := get(t, tr, "/warm"); got != "ok" {
				t.Fatalf("warm: %q", got)
			}
			<-headers
			take := func(c <-chan uint32, n int, what string) {
				t.Helper()
				for range n {
					select {
					case <-c:
					case <-time.After(20 * time.Second):
						t.Fatalf("the machine did not get %d %s", n, what)
					}
				}
			}
			// The debt: requests that are cancelled before any frame came
			// after them, MaxCalls at a time.
			answer.Store(false)
			for left := c.debt; left > 0; {
				n := min(left, MaxCalls)
				left -= n
				alive <- struct{}{}
				select { // the machine's frame is read
				case <-acks:
				case <-time.After(20 * time.Second):
					t.Fatal("the client did not answer the machine's PING")
				}
				ctx, cancel := context.WithCancel(context.Background())
				var wg sync.WaitGroup
				for range n {
					wg.Add(1)
					go func() {
						defer wg.Done()
						req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/cancelled", nil)
						if res, err := tr.RoundTrip(req); err == nil {
							res.Body.Close()
						}
					}()
				}
				take(headers, n, "requests")
				cancel()
				wg.Wait()
				take(resets, n, "resets")
			}
			answer.Store(true)
			if got := get(t, tr, "/single"); got != "ok" {
				t.Fatalf("one call with the debt: %q", got)
			}
			<-headers
			if rec.count() != 1 {
				t.Fatalf("%d races before the burst", rec.count())
			}
			// MaxCalls callers take the connection together.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			holding, release := make(chan struct{}, 2*MaxCalls), make(chan struct{})
			var wg sync.WaitGroup
			var done atomic.Int32
			start := time.Now()
			for range MaxCalls {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var once sync.Once
					trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
						// Only on the first channel: after it ended,
						// each caller gets the next one by itself.
						once.Do(func() {
							holding <- struct{}{}
							<-release
						})
					}}
					req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, base+"/burst", nil)
					res, err := tr.RoundTrip(req)
					if err != nil {
						t.Errorf("a call of the burst: %v", err)
						return
					}
					io.Copy(io.Discard, res.Body)
					res.Body.Close()
					done.Add(1)
				}()
			}
			for range MaxCalls {
				select {
				case <-holding:
				case <-ctx.Done():
					t.Fatal("the callers did not get the connection")
				}
			}
			close(release)
			wg.Wait()
			took := time.Since(start)
			if done.Load() != MaxCalls || rec.count() != c.races || len(tr.slots) != 0 {
				t.Fatalf("%d calls completed, %d races, %d places held, after %s", done.Load(), rec.count(), len(tr.slots), took)
			}
			if c.races == 1 {
				if seen[2].Load() != 0 || took > after {
					t.Fatalf("below the threshold: %d requests on a second channel, %s", seen[2].Load(), took)
				}
				return
			}
			// The stalled burst sent nothing on the first channel; the
			// transport's PING went out and was not answered; the calls
			// completed on the second channel, inside the liveness bound.
			if got := seen[2].Load(); got != MaxCalls {
				t.Fatalf("%d requests on the second channel", got)
			}
			if got := int(seen[1].Load()); got != 1+c.debt+1 {
				t.Fatalf("%d requests on the first channel, want %d: the stalled callers sent on it", got, 1+c.debt+1)
			}
			if len(pings) < 2 {
				t.Fatalf("%d PINGs reached the first channel, want the reset's and the liveness PING", len(pings))
			}
			if took < wait || took > after+wait+10*time.Second {
				t.Fatalf("the stalled calls completed after %s; the liveness bound is %s", took, after+wait)
			}
		})
	}
}

// An upgrade retires the relay channel while a call is still on it. The
// upgrade's race begins before the channel drained, so the race settles
// it. The direct address answers no connect, so the relay wins the race
// again.
func TestUpgradeRelayEndLine(t *testing.T) {
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, route.NewMemory())
	ends := make(chan ChannelEnd, 8)
	d.Ended = func(e ChannelEnd) { ends <- e }
	direct := DirectTransport()
	direct.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, context.Cause(ctx)
	}
	d.Client = DirectClient(direct)
	tr := NewTransport(d.Dial)
	tr.Better = d.Better
	t.Cleanup(tr.CloseIdleConnections)
	if got := get(t, tr, "/ok"); got != "ok" || rec.last(t).Kind != route.KindRelay {
		t.Fatalf("initial call = %q, race = %s", got, rec.last(t))
	}
	// A call in flight: its body stays open.
	req, _ := http.NewRequest(http.MethodGet, base+"/ok", nil)
	held, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	d.Addresses.Learn([]string{m.address()}, nil)
	if got := get(t, tr, "/ok"); got != "ok" || rec.count() != 2 || rec.last(t).Kind != route.KindRelay {
		t.Fatalf("the upgrade's call = %q, race %s", got, rec.last(t))
	}
	held.Body.Close()
	select {
	case e := <-ends:
		line := e.String()
		if e.Kind != route.KindRelay || strings.Contains(line, "broken") ||
			!strings.HasSuffix(line, "closed here (drain), chosen; memory: not kept (relay) (replaced at an upgrade)") {
			t.Fatalf("the retired relay's end line: %s", line)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the retired relay channel did not end")
	}
}
