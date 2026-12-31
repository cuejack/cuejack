package federation

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
)

// spyConn is a carrier that says when it was closed.
type spyConn struct {
	net.Conn
	closed atomic.Bool
}

func (c *spyConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

func TestBetterRetiresChannel(t *testing.T) {
	hold := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	mux.HandleFunc("/hold", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-hold
		io.WriteString(w, "done")
	})
	l := &oneConn{c: make(chan net.Conn, 4), done: make(chan struct{})}
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: mux, Protocols: &protos}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	var mu sync.Mutex
	var conns []*spyConn
	dialGate := make(chan struct{}, 4)
	dialGate <- struct{}{}
	tr := NewTransport(func(context.Context) (net.Conn, error) {
		<-dialGate
		p, h, _ := channel(t)
		l.c <- NewCarrier(h)
		c := &spyConn{Conn: NewCarrier(p)}
		mu.Lock()
		conns = append(conns, c)
		mu.Unlock()
		return c, nil
	})
	t.Cleanup(tr.CloseIdleConnections)
	var better atomic.Bool
	var asked atomic.Int32
	tr.Better = func() bool { asked.Add(1); return better.Load() }
	client := &http.Client{Transport: tr}
	get := func(path string) *http.Response {
		t.Helper()
		res, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	dials := func() int { mu.Lock(); defer mu.Unlock(); return len(conns) }

	get("/ok").Body.Close()
	held := get("/hold")
	get("/ok").Body.Close()
	if dials() != 1 {
		t.Fatalf("%d dials while Better is false", dials())
	}

	// The retire: this call dials; one that begins while that dial
	// waits does not ask Better.
	better.Store(true)
	before := asked.Load()
	done := make(chan struct{})
	go func() { get("/ok").Body.Close(); close(done) }()
	waitFor(t, "the retire's call", func() bool { return asked.Load() == before+1 })
	second := make(chan struct{})
	go func() { get("/ok").Body.Close(); close(second) }()
	// The second call began (the held call and two more are in flight)
	// and waits for the same dial.
	waitFor(t, "the second call's begin", func() bool { tr.mu.Lock(); defer tr.mu.Unlock(); return tr.calls == 3 })
	if n := asked.Load(); n != before+1 {
		t.Fatalf("Better asked %d times while the retire waits, want 1", n-before)
	}
	better.Store(false)
	dialGate <- struct{}{}
	<-done
	// Both calls end before the test goes on: a call that still ran at the
	// test's end met the cleanup's close of the new channel ("use of
	// closed network connection", a failure under load).
	<-second
	if dials() != 2 {
		t.Fatalf("%d dials after the retire, want 2", dials())
	}

	// The old channel serves its call to the end, then closes.
	mu.Lock()
	old, cur := conns[0], conns[1]
	mu.Unlock()
	if old.closed.Load() {
		t.Fatal("the old channel closed with a call in flight")
	}
	close(hold)
	if b, err := io.ReadAll(held.Body); err != nil || string(b) != "done" {
		t.Fatalf("the call in flight: %q %v", b, err)
	}
	held.Body.Close()
	waitFor(t, "the old channel's close", old.closed.Load)
	get("/ok").Body.Close()
	if dials() != 2 || cur.closed.Load() {
		t.Fatalf("after the drain: %d dials, the new channel closed: %v", dials(), cur.closed.Load())
	}
	if tr.cur.Proxy != nil {
		t.Fatal("a pool uses a proxy")
	}
}

// Health answers keep naming a tried address, or alternate between two
// black-holed addresses. Real HTTP/2 over loopback, with the route race in the
// dial.
func TestAlternatingAddressesRetireOnce(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }), Protocols: &protos}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	mem, addrs := route.NewMemory(), &Addresses{}
	d := &Dialer{Memory: mem, Peer: "p", Addresses: addrs}
	var races atomic.Int32
	tr := NewTransport(func(ctx context.Context) (net.Conn, error) {
		races.Add(1)
		var cands []route.Candidate[net.Conn]
		for _, a := range addrs.Candidates(nil) {
			cands = append(cands, route.Candidate[net.Conn]{Kind: route.KindDirect, Host: a.Host,
				Dial: func(ctx context.Context, _ func() bool) (net.Conn, error) {
					<-ctx.Done()
					return nil, context.Cause(ctx)
				}})
		}
		cands = append(cands, route.Candidate[net.Conn]{Kind: route.KindRelay, Host: "relay",
			Dial: func(ctx context.Context, confirm func() bool) (net.Conn, error) {
				if !confirm() {
					return nil, errors.New("not confirmed")
				}
				return (&net.Dialer{}).DialContext(ctx, "tcp", l.Addr().String())
			}})
		res, err := route.Race(ctx, cands, route.Policy{Memory: mem, Peer: "p"})
		return res.Channel, err
	})
	tr.Better = d.Better
	t.Cleanup(tr.CloseIdleConnections)
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	call := func() {
		t.Helper()
		res, err := client.Get(base + "/health")
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	call() // relay alone: no address known yet
	for range 100 {
		addrs.Learn([]string{"wss://a.example"}, nil)
		call()
	}
	if n := races.Load(); n != 2 {
		t.Fatalf("one address learned 100 times: %d races, want 2", n)
	}
	for i := range 20 {
		addrs.Learn([]string{[]string{"wss://b.example", "wss://a.example"}[i%2]}, nil)
		call()
	}
	if n := races.Load(); n != 3 {
		t.Fatalf("two addresses alternating for 20 calls: %d races, want 3 (one for the new b)", n)
	}
}

// Callers run while Better retires the channel again and again.
func TestRetireUnderCallsLosesNone(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(time.Millisecond)
		io.WriteString(w, "ok")
	})
	l := &oneConn{c: make(chan net.Conn, 64), done: make(chan struct{})}
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: mux, Protocols: &protos}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	var mu sync.Mutex
	var conns []*spyConn
	tr := NewTransport(func(context.Context) (net.Conn, error) {
		p, h, _ := channel(t)
		l.c <- NewCarrier(h)
		c := &spyConn{Conn: NewCarrier(p)}
		mu.Lock()
		conns = append(conns, c)
		mu.Unlock()
		return c, nil
	})
	t.Cleanup(tr.CloseIdleConnections)
	const retires = 20
	var asked, retired atomic.Int32
	tr.Better = func() bool {
		if asked.Add(1)%25 != 0 || retired.Load() >= retires {
			return false
		}
		retired.Add(1)
		return true
	}
	client := &http.Client{Transport: tr}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			for retired.Load() < retires {
				res, err := client.Get(base + "/ok")
				if err == nil {
					var b []byte
					if b, err = io.ReadAll(res.Body); err == nil && string(b) != "ok" {
						err = errors.New("answer " + string(b))
					}
					res.Body.Close()
				}
				if err != nil {
					errs <- err
					return
				}
			}
		})
	}
	wg.Wait()
	select {
	case err := <-errs:
		t.Fatalf("a call during the retires: %v", err)
	default:
	}
	mu.Lock()
	all := append([]*spyConn(nil), conns...)
	mu.Unlock()
	if len(all) != retires+1 {
		t.Fatalf("%d dials for %d retires, want %d", len(all), retires, retires+1)
	}
	for _, c := range all[:retires] {
		waitFor(t, "a retired channel's close", c.closed.Load)
	}
	if all[retires].closed.Load() {
		t.Fatal("the newest channel is closed")
	}
}
