package rc_test

import (
	"context"
	"crypto/ecdh"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
)

// The test route of the acceptor tests: another path with its own label.
const (
	testPath  = "/v1/test"
	testLabel = "cuejack-test/v1"
)

// recordingRoute is a route handler that records what the acceptor did:
// "authorize", "served" and "release", in order.
type recordingRoute struct {
	mu     sync.Mutex
	events []string
	refuse error
	serve  func(life context.Context, conn *relay.Conn)
}

func (h *recordingRoute) note(e string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e)
}

func (h *recordingRoute) seen() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.events)
}

func (h *recordingRoute) AuthorizeRelay(context.Context, []byte) (func(), error) {
	h.note("authorize")
	if h.refuse != nil {
		// A release returned with an error must never run.
		return func() { h.note("release") }, h.refuse
	}
	return func() { h.note("release") }, nil
}

func (h *recordingRoute) ServeChannel(life context.Context, conn *relay.Conn) {
	if h.serve != nil {
		h.serve(life, conn)
	}
	h.note("served")
}

// acceptorServer serves rc's listener with h at testPath (budget 4); its
// requests live in base.
func acceptorServer(t *testing.T, h relay.Handler, base context.Context) (*rc.Server, string, *relay.MacKey) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	server := rc.New(plugins, nil, srv.Listener.Addr().(*net.TCPAddr).Port, nil)
	mac := newMacKey(t)
	server.SetMacKey(mac)
	server.SetChannelRoute(testPath, testLabel, 4, h)
	srv.Config.Handler = server
	srv.Config.BaseContext = func(net.Listener) context.Context { return base }
	srv.Start()
	t.Cleanup(srv.Close)
	return server, srv.URL, mac
}

// openWS upgrades path on the listener at url.
func openWS(t *testing.T, url, path string) (*websocket.Conn, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+path, nil)
	if err != nil {
		if resp == nil {
			t.Fatal(err)
		}
		return nil, resp.StatusCode
	}
	ws.SetReadLimit(relay.MaxFrame)
	return ws, http.StatusSwitchingProtocols
}

// hookedWS is a client transport whose sends pass through hook, with
// their count (1: the hello, 2: the confirmation).
type hookedWS struct {
	clientWS
	n    *int
	hook func(n int, f []byte) ([]byte, error)
}

func (t hookedWS) Send(ctx context.Context, f []byte) error {
	*t.n++
	f, err := t.hook(*t.n, f)
	if err != nil {
		return err
	}
	return t.clientWS.Send(ctx, f)
}

// handshake runs the device side over ws with label.
func handshake(ws *websocket.Conn, label string, priv *ecdh.PrivateKey, mac *relay.MacKey, hook func(int, []byte) ([]byte, error)) (*relay.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var t relay.Transport = clientWS{ws}
	if hook != nil {
		t = hookedWS{clientWS{ws}, new(int), hook}
	}
	return relay.Dial(ctx, t, relay.ClientConfig{Key: priv, MacKey: mac.Public(), Protocol: label})
}

// waitFree waits until the route at path holds no count: the acceptor
// frees it last, after the release.
func waitFree(t *testing.T, s *rc.Server, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for rc.BudgetCount(s, path) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the route still holds %d counts", rc.BudgetCount(s, path))
		}
		time.Sleep(time.Millisecond)
	}
}

// Exits: a Noise error, an unconfirmed handshake, the handler's end, the
// peer's close, the daemon's stop, a context cancel, an Authorize error.
func TestAcceptorReleasesOnce(t *testing.T) {
	t.Parallel()
	afterServe := []string{"authorize", "served", "release"}
	cases := []struct {
		name  string
		route *recordingRoute
		// run drives the client side; stop cancels the requests' context.
		run  func(t *testing.T, ws *websocket.Conn, mac *relay.MacKey, h *recordingRoute, stop func())
		want []string
	}{
		{"noise error in the hello", &recordingRoute{}, func(t *testing.T, ws *websocket.Conn, _ *relay.MacKey, _ *recordingRoute, _ func()) {
			ws.Write(context.Background(), websocket.MessageBinary, []byte("not a hello"))
		}, nil},
		{"noise error in the confirmation", &recordingRoute{}, func(t *testing.T, ws *websocket.Conn, mac *relay.MacKey, _ *recordingRoute, _ func()) {
			handshake(ws, testLabel, genKey(t), mac, func(n int, f []byte) ([]byte, error) {
				if n == 2 {
					f = slices.Clone(f)
					f[len(f)-1] ^= 1
				}
				return f, nil
			})
		}, []string{"authorize", "release"}},
		{"unconfirmed", &recordingRoute{}, func(t *testing.T, ws *websocket.Conn, mac *relay.MacKey, _ *recordingRoute, _ func()) {
			handshake(ws, testLabel, genKey(t), mac, func(n int, f []byte) ([]byte, error) {
				if n == 2 {
					ws.CloseNow()
					return nil, errors.New("the loser does not confirm")
				}
				return f, nil
			})
		}, []string{"authorize", "release"}},
		{"authorize error", &recordingRoute{refuse: relay.ErrBusy}, func(t *testing.T, ws *websocket.Conn, mac *relay.MacKey, _ *recordingRoute, _ func()) {
			if _, err := handshake(ws, testLabel, genKey(t), mac, nil); !isReject(err, relay.RejectBusy) {
				t.Errorf("refused hello = %v", err)
			}
		}, []string{"authorize"}},
		{"handler end", &recordingRoute{}, func(t *testing.T, ws *websocket.Conn, mac *relay.MacKey, _ *recordingRoute, _ func()) {
			conn, err := handshake(ws, testLabel, genKey(t), mac, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Recv(context.Background()); err == nil {
				t.Error("the channel outlived its handler")
			}
		}, afterServe},
		{"peer close", &recordingRoute{serve: func(life context.Context, conn *relay.Conn) {
			for {
				if _, err := conn.Recv(life); err != nil {
					return
				}
			}
		}}, func(t *testing.T, ws *websocket.Conn, mac *relay.MacKey, _ *recordingRoute, _ func()) {
			if _, err := handshake(ws, testLabel, genKey(t), mac, nil); err != nil {
				t.Fatal(err)
			}
			ws.CloseNow()
		}, afterServe},
	}
	// The daemon's stop: the handler sees its life end and returns only
	// when the test lets it; until then nothing is released.
	gate, serving, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	cases = append(cases, struct {
		name  string
		route *recordingRoute
		run   func(t *testing.T, ws *websocket.Conn, mac *relay.MacKey, h *recordingRoute, stop func())
		want  []string
	}{"daemon stop", &recordingRoute{serve: func(life context.Context, _ *relay.Conn) {
		close(serving)
		<-life.Done()
		close(stopped)
		<-gate
	}}, func(t *testing.T, ws *websocket.Conn, mac *relay.MacKey, h *recordingRoute, stop func()) {
		if _, err := handshake(ws, testLabel, genKey(t), mac, nil); err != nil {
			t.Fatal(err)
		}
		<-serving
		stop()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Fatalf("the handler's life did not end: %v", h.seen())
		}
		time.Sleep(50 * time.Millisecond)
		if got := h.seen(); slices.Contains(got, "release") {
			t.Errorf("a context cancel released: %v", got)
		}
		close(gate)
	}, afterServe})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			base, stop := context.WithCancel(context.Background())
			defer stop()
			s, url, mac := acceptorServer(t, c.route, base)
			ws, code := openWS(t, url, testPath)
			if code != http.StatusSwitchingProtocols {
				t.Fatalf("upgrade = %d", code)
			}
			defer ws.CloseNow()
			c.run(t, ws, mac, c.route, stop)
			waitFree(t, s, testPath)
			if got := c.route.seen(); !slices.Equal(got, c.want) {
				t.Fatalf("events = %v, want %v", got, c.want)
			}
		})
	}
}

func TestAcceptorLabelByPath(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	priv := genKey(t)
	r.pairKey("phone", priv)
	h := &recordingRoute{}
	r.server.SetChannelRoute(testPath, testLabel, 4, h)
	for _, c := range []struct {
		path, label string
		ok          bool
	}{
		{rc.ChannelPath, testLabel, false}, {testPath, relay.ProtocolV2, false},
		{rc.ChannelPath, relay.ProtocolV2, true}, {testPath, testLabel, true},
	} {
		ws, code := openWS(t, r.url, c.path)
		if code != http.StatusSwitchingProtocols {
			t.Fatalf("%s: upgrade = %d", c.path, code)
		}
		conn, err := handshake(ws, c.label, priv, r.mac, nil)
		if (err == nil) != c.ok {
			t.Fatalf("label %s on %s: %v", c.label, c.path, err)
		}
		if conn != nil {
			conn.Close(context.Background(), relay.CloseNormal)
		}
		ws.CloseNow()
	}
	waitFree(t, r.server, testPath)
	if got := h.seen(); !slices.Equal(got, []string{"authorize", "served", "release"}) {
		t.Fatalf("the test route saw %v", got)
	}
}

// Unfinished handshakes hold the budget; the request slots do not reach it.
func TestChannelBudget(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var held []*websocket.Conn
	for range rc.ChannelBudget {
		ws, code := openWS(t, r.url, rc.ChannelPath)
		if code != http.StatusSwitchingProtocols {
			t.Fatalf("upgrade = %d", code)
		}
		held = append(held, ws) // no hello: the handshake is unfinished
	}
	if _, code := openWS(t, r.url, rc.ChannelPath); code != http.StatusServiceUnavailable {
		t.Fatalf("ninth = %d, want 503", code)
	}
	held[0].CloseNow()
	deadline := time.Now().Add(10 * time.Second)
	for rc.BudgetCount(r.server, rc.ChannelPath) != rc.ChannelBudget-1 {
		if time.Now().After(deadline) {
			t.Fatalf("a closed socket kept its count: %d", rc.BudgetCount(r.server, rc.ChannelPath))
		}
		time.Sleep(time.Millisecond)
	}
	ws, code := openWS(t, r.url, rc.ChannelPath)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("after a close = %d", code)
	}
	ws.CloseNow()
	for _, ws := range held[1:] {
		ws.CloseNow()
	}
	waitFree(t, r.server, rc.ChannelPath)
	// The request slots do not reach the upgrade: all 16 held, it is 101.
	rc.HoldSlots(r.server, 16)
	if ws, code := openWS(t, r.url, rc.ChannelPath); code != http.StatusSwitchingProtocols {
		t.Fatalf("with every slot held = %d", code)
	} else {
		ws.CloseNow()
	}
}

// openRoute is a route handler that serves only while open.
type openRoute struct {
	recordingRoute
	open bool
}

func (o *openRoute) Open() bool { return o.open }

func TestAcceptorClosedRoute(t *testing.T) {
	t.Parallel()
	h := &openRoute{}
	s, url, _ := acceptorServer(t, h, context.Background())
	if _, code := openWS(t, url, testPath); code != http.StatusNotFound {
		t.Fatalf("closed = %d", code)
	}
	if n := rc.BudgetCount(s, testPath); n != 0 {
		t.Fatalf("a closed route took %d counts", n)
	}
}

// transportRoute is a route whose sockets get the handler's own
// transport (rc.Transporter). life gets the state of each socket's life
// as Transport saw it: the handler can return and end that life before
// the test reads, so the test never looks at the life itself.
type transportRoute struct {
	*recordingRoute
	life chan error
}

func (h transportRoute) Transport(life context.Context, ws *websocket.Conn) relay.Transport {
	h.life <- life.Err()
	return &notedTransport{clientWS{ws}, h.recordingRoute}
}

type notedTransport struct {
	clientWS
	h *recordingRoute
}

func (t *notedTransport) Close() error { t.h.note("transport closed"); return t.clientWS.Close() }
func (t *notedTransport) Wait()        { t.h.note("transport waited") }

func TestAcceptorHandlerTransport(t *testing.T) {
	t.Parallel()
	base, stop := context.WithCancel(context.Background())
	defer stop()
	h := transportRoute{&recordingRoute{}, make(chan error, 1)}
	s, url, mac := acceptorServer(t, h, base)
	ws, code := openWS(t, url, testPath)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade = %d", code)
	}
	defer ws.CloseNow()
	conn, err := handshake(ws, testLabel, genKey(t), mac, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-h.life; err != nil {
		t.Fatalf("the transport got a life that had ended: %v", err)
	}
	if _, err := conn.Recv(context.Background()); err == nil {
		t.Error("the channel outlived its handler")
	}
	waitFree(t, s, testPath)
	// The relay channel's own end closes its transport first; the
	// acceptor's close and wait come after the handler and before the
	// release.
	got := h.seen()
	want := []string{"authorize", "served", "transport closed", "transport waited", "release"}
	if n := len(got); n < len(want) || !slices.Equal(got[n-2:], want[3:]) || !slices.Contains(got, "served") ||
		slices.Index(got, "served") > slices.Index(got, "transport waited") {
		t.Fatalf("events = %v, want the order of %v", got, want)
	}
}

func TestServerHTTPSHosts(t *testing.T) {
	t.Parallel()
	s := rc.New(plugins, nil, 7777, []string{"Mini.Example:443", "mini.example", "b.example:8443", "localhost:9"})
	if got, want := s.HTTPSHosts(), []string{"mini.example", "b.example:8443", "localhost:9"}; !slices.Equal(got, want) {
		t.Fatalf("hosts = %v, want %v", got, want)
	}
}
