package connector

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/testenv"
)

// fakeClock drives the liveness timers: After fires only when Advance
// passes its time.
type fakeClock struct {
	mu    sync.Mutex
	t     time.Time
	waits []fakeWait
}

type fakeWait struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{t: time.Unix(1e9, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// waitTimers waits until n timers are set.
func (c *fakeClock) waitTimers(t *testing.T, n int) {
	t.Helper()
	waitFor(t, "the timers", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.waits) >= n })
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.t
		return ch
	}
	c.waits = append(c.waits, fakeWait{at: c.t.Add(d), ch: ch})
	return ch
}

// Advance moves the clock by d in steps of one second, letting the
// liveness loop take each timer that fires.
func (c *fakeClock) Advance(d time.Duration) {
	for d > 0 {
		step := min(d, time.Second)
		d -= step
		c.mu.Lock()
		c.t = c.t.Add(step)
		before, kept := len(c.waits), c.waits[:0]
		var fired []chan time.Time
		for _, w := range c.waits {
			if !w.at.After(c.t) {
				w.ch <- c.t
				fired = append(fired, w.ch)
			} else {
				kept = append(kept, w)
			}
		}
		c.waits = kept
		c.mu.Unlock()
		// The loop took each and set its next timer, or it ends: a next timer
		// set late would fire late. The bound is for the last firings.
		pending := func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return len(c.waits) < before || slices.ContainsFunc(fired, func(ch chan time.Time) bool { return len(ch) > 0 })
		}
		for end := time.Now().Add(500 * time.Millisecond); len(fired) > 0 && pending() && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// rawRelay is one WebSocket peer written by hand, so that it can take
// the Mac's frames and never answer a ping: a half-open path. It
// answers pings only while pong is set.
type rawRelay struct {
	conn   net.Conn
	pong   atomic.Bool
	wmu    sync.Mutex
	binary chan []byte
	pings  chan struct{}
	// ping is the payload of the last ping, for a late pong.
	ping atomic.Value
}

// dialRaw opens a client socket to a rawRelay.
func dialRaw(t *testing.T) (*websocket.Conn, *rawRelay) {
	t.Helper()
	got := make(chan *rawRelay, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
			base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n")
		rw.Flush()
		rr := &rawRelay{conn: c, binary: make(chan []byte, 64), pings: make(chan struct{}, 64)}
		got <- rr
		rr.read(rw.Reader)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	rr := <-got
	t.Cleanup(func() { rr.conn.Close() })
	return ws, rr
}

// read decodes the client's masked frames.
func (r *rawRelay) read(br *bufio.Reader) {
	for {
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			return
		}
		op, n := h[0]&0x0f, uint64(h[1]&0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(br, b[:]); err != nil {
				return
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(br, b[:]); err != nil {
				return
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		var mask [4]byte
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(br, p); err != nil {
			return
		}
		for i := range p {
			p[i] ^= mask[i%4]
		}
		switch op {
		case 0x2:
			r.binary <- p
		case 0x9:
			r.ping.Store(p)
			r.pings <- struct{}{}
			if r.pong.Load() {
				r.write(0xA, p)
			}
		}
	}
}

// write sends one unmasked frame of op (payload under 126 bytes).
func (r *rawRelay) write(op byte, p []byte) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.conn.Write(append([]byte{0x80 | op, byte(len(p))}, p...))
}

// serveRaw serves ws with the fake clock and returns the socket's cause
// once it ends.
func serveRaw(t *testing.T, ws *websocket.Conn, clock *fakeClock) (<-chan string, *Live) {
	t.Helper()
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	opened := make(chan *Live, 1)
	cfg := &Room{Key: key, MaxChannels: 2, Handler: allowAll{}, Log: io.Discard, now: clock.Now, after: clock.After,
		opened: func(l *Live) { opened <- l }}
	cause, finished := make(chan string, 1), make(chan struct{})
	go func() { defer close(finished); cause <- serveSocket(ctx, ws, cfg) }()
	t.Cleanup(func() { cancel(); <-finished })
	// The ping and the silence timers.
	clock.waitTimers(t, 2)
	return cause, <-opened
}

// waitHeard waits until the socket recorded inbound traffic more than n
// times, so the clock moves only after the socket has the event.
func waitHeard(t *testing.T, l *Live, n int64) {
	t.Helper()
	waitFor(t, "the inbound traffic", func() bool { return l.live.heardN.Load() > n })
}

func socketEnd(c <-chan string, within time.Duration) (string, bool) {
	select {
	case s := <-c:
		return s, true
	case <-time.After(within):
		return "", false
	}
}

func TestSilenceEndsSocket(t *testing.T) {
	ws, rr := dialRaw(t)
	clock := newFakeClock()
	cause, l := serveRaw(t, ws, clock)
	clock.Advance(20 * time.Second)
	// A frame from the relay (any frame) proves the path.
	n := l.live.heardN.Load()
	rr.write(0x2, []byte("x"))
	waitHeard(t, l, n)
	clock.Advance(20 * time.Second)
	if c, done := socketEnd(cause, 50*time.Millisecond); done {
		t.Fatalf("ended 20 s after an inbound frame: %s", c)
	}
	clock.Advance(5 * time.Second)
	c, done := socketEnd(cause, 20*time.Second)
	if !done || !strings.HasPrefix(c, "nothing received for 25s") {
		t.Fatalf("after 25 s of silence: ended %v, cause %q", done, c)
	}
	select {
	case <-rr.pings:
	default:
		t.Fatal("the socket never pinged")
	}
}

func TestPongsKeepSocket(t *testing.T) {
	ws, rr := dialRaw(t)
	rr.pong.Store(true)
	clock := newFakeClock()
	cause, l := serveRaw(t, ws, clock)
	for range 6 {
		n := l.live.heardN.Load()
		clock.Advance(10 * time.Second) // one ping, at its end
		waitHeard(t, l, n)
	}
	if c, done := socketEnd(cause, 50*time.Millisecond); done {
		t.Fatalf("a socket with pongs ended: %s", c)
	}
}

func TestPingDoesNotBlockWrites(t *testing.T) {
	ws, rr := dialRaw(t)
	clock := newFakeClock()
	serveRaw(t, ws, clock)
	clock.Advance(10 * time.Second)
	select {
	case <-rr.pings:
	case <-time.After(20 * time.Second):
		t.Fatal("no ping")
	}
	// The ping waits for a pong that never comes. A bad client hello
	// makes the Mac's writer answer (a reject or an end): it goes out.
	hello := append([]byte{relay.Version, relay.KindClientHello}, make([]byte, relay.ChannelIDSize)...)
	hello[2] = 1
	rr.write(0x2, append(hello, "not a handshake"...))
	select {
	case <-rr.binary:
	case <-time.After(20 * time.Second):
		t.Fatal("the writer waited for the pong")
	}
}

func TestWakeProbe(t *testing.T) {
	for _, answers := range []bool{false, true} {
		ws, rr := dialRaw(t)
		rr.pong.Store(answers)
		clock := newFakeClock()
		cause, l := serveRaw(t, ws, clock)
		time.Sleep(20 * time.Millisecond)
		n := l.live.heardN.Load()
		Wake()
		select {
		case <-rr.pings:
		case <-time.After(20 * time.Second):
			t.Fatal("no probe ping after the wake")
		}
		clock.waitTimers(t, 3) // the probe's timer too
		if answers {
			waitHeard(t, l, n)
		}
		clock.Advance(2 * time.Second)
		within := 20 * time.Second
		if answers {
			within = 500 * time.Millisecond
		}
		c, done := socketEnd(cause, within)
		if answers && done {
			t.Fatalf("a live socket ended after a wake: %s", c)
		}
		if !answers && (!done || !strings.HasPrefix(c, "no answer after a wake")) {
			t.Fatalf("a silent socket after a wake: ended %v, cause %q", done, c)
		}
	}
}

func TestNetworkChangeSlowPong(t *testing.T) {
	ws, rr := dialRaw(t)
	clock := newFakeClock()
	cause, l := serveRaw(t, ws, clock)
	time.Sleep(20 * time.Millisecond)
	n := l.live.heardN.Load()
	fire(wakeNetwork)
	select {
	case <-rr.pings:
	case <-time.After(20 * time.Second):
		t.Fatal("no ping after the network change")
	}
	clock.Advance(5 * time.Second)
	if c, done := socketEnd(cause, 50*time.Millisecond); done {
		t.Fatalf("a socket ended 5 s after a network change: %s", c)
	}
	rr.write(0xA, rr.ping.Load().([]byte)) // the late pong
	waitHeard(t, l, n)
	clock.Advance(20 * time.Second)
	if c, done := socketEnd(cause, 50*time.Millisecond); done {
		t.Fatalf("a socket with a late pong ended: %s", c)
	}
	clock.Advance(5 * time.Second)
	if c, done := socketEnd(cause, 20*time.Second); !done || !strings.HasPrefix(c, "nothing received for 25s") {
		t.Fatalf("after 25 s of silence: ended %v, cause %q", done, c)
	}
}

func TestDefaultRouteMovedEndsSocket(t *testing.T) {
	ws, rr := dialRaw(t)
	rr.pong.Store(true)
	clock := newFakeClock()
	cause, _ := serveRaw(t, ws, clock)
	time.Sleep(20 * time.Millisecond)
	fire(wakeMoved)
	if c, done := socketEnd(cause, 20*time.Second); !done || !strings.HasPrefix(c, "the default route moved to another interface") {
		t.Fatalf("after the default route moved: ended %v, cause %q", done, c)
	}
}

func TestWakeCutsBackoff(t *testing.T) {
	for _, tc := range []struct {
		name       string
		retryAfter string
		kind       wakeKind
		cut        bool
	}{
		{"backoff", "", wakeSleep, true},
		{"backoff network", "", wakeNetwork, true},
		{"backoff moved", "", wakeMoved, true},
		{"retry-after", "30", wakeSleep, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dials atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				dials.Add(1)
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				http.Error(w, "busy", http.StatusServiceUnavailable)
			}))
			defer srv.Close()
			key, err := relay.LoadOrCreateMacKey(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			h := testHost("ws"+strings.TrimPrefix(srv.URL, "http"), key, &fakeHandler{})
			go func() { defer close(done); KeepRoom(ctx, h) }()
			defer func() { cancel(); <-done }()
			waitFor(t, "the first dial", func() bool { return dials.Load() == 1 })
			// The keeper took its wake cursor before the dial, so a wake
			// fired now is seen however late its wait starts.
			fire(tc.kind)
			if tc.cut {
				testenv.Eventually(t, "the dial after the wake", 10*time.Second, func() bool { return dials.Load() == 2 })
				return
			}
			time.Sleep(200 * time.Millisecond)
			if n := dials.Load(); n != 1 {
				t.Fatalf("dials after the wake: %d", n)
			}
		})
	}
	t.Run("stale dial", func(t *testing.T) {
		// The relay takes the TCP connection and never answers the upgrade.
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		var accepts atomic.Int32
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				accepts.Add(1)
				defer c.Close()
			}
		}()
		key, err := relay.LoadOrCreateMacKey(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		h := testHost("ws://"+l.Addr().String(), key, &fakeHandler{})
		go func() { defer close(done); KeepRoom(ctx, h) }()
		defer func() { cancel(); <-done }()
		waitFor(t, "the first dial", func() bool { return accepts.Load() == 1 })
		start := time.Now()
		Wake()
		testenv.Eventually(t, "a second dial", 5*time.Second, func() bool { return accepts.Load() == 2 })
		if d := time.Since(start); d < probeTimeout-100*time.Millisecond || d > probeTimeout+time.Second {
			t.Fatalf("the stale dial was dropped after %s, want about %s", d, probeTimeout)
		}
	})
}

func TestWakeBroadcast(t *testing.T) {
	a, b := WakeC(), WakeC()
	Wake()
	for _, c := range []<-chan struct{}{a, b} {
		select {
		case <-c:
		default:
			t.Fatal("a listener missed the wake")
		}
	}
	select {
	case <-WakeC():
		t.Fatal("a new listener heard an old wake")
	default:
	}
}

func TestWakeFencesPlayerUpgrade(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var accepts atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			defer c.Close()
		}
	}()
	done := make(chan error, 1)
	go func() {
		_, err := DialRoom(context.Background(), Player{URL: "ws://" + l.Addr().String() + "/v1/table/x"})
		done <- err
	}()
	// DialRoom takes its wake cursor before it connects.
	waitFor(t, "the upgrade's connection", func() bool { return accepts.Load() == 1 })
	start := time.Now()
	Wake()
	select {
	case <-done:
		if d := time.Since(start); d < probeTimeout-100*time.Millisecond {
			t.Fatalf("the upgrade ended %s after the wake, before its %s", d, probeTimeout)
		}
	case <-time.After(probeTimeout + time.Second):
		t.Fatal("the upgrade outlived the wake's bound")
	}
}

// wsPair is a dialed and an accepted WebSocket on loopback.
func wsPair(t *testing.T) (client, server *websocket.Conn) {
	t.Helper()
	got := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		got <- ws
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	server = <-got
	t.Cleanup(func() { client.CloseNow(); server.CloseNow() })
	return client, server
}

func TestLiveEitherEnd(t *testing.T) {
	for _, dialer := range []bool{true, false} {
		client, server := wsPair(t)
		own, peer := server, client
		if dialer {
			own, peer = client, server
		}
		clock := newFakeClock()
		l := newLive(context.Background(), own, clock.Now, clock.After, PingInterval)
		clock.waitTimers(t, 2)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := l.Send(ctx, []byte("frame")); err != nil {
			t.Fatal(err)
		}
		if _, b, err := peer.Read(ctx); err != nil || string(b) != "frame" {
			t.Fatalf("peer read %q, %v", b, err)
		}
		if err := peer.Write(ctx, websocket.MessageBinary, []byte("back")); err != nil {
			t.Fatal(err)
		}
		if b, err := l.Recv(ctx); err != nil || string(b) != "back" {
			t.Fatalf("live read %q, %v", b, err)
		}
		cancel()
		// The peer now reads nothing: no pong, no frame.
		go l.Recv(context.Background())
		clock.Advance(24 * time.Second)
		if l.Context().Err() != nil {
			t.Fatalf("dialer %v: ended before the silence: %s", dialer, l.Cause())
		}
		clock.Advance(2 * time.Second)
		waitFor(t, "the end by silence", func() bool { return l.Context().Err() != nil })
		if c := l.Cause(); !strings.HasPrefix(c, "nothing received for 25s") {
			t.Fatalf("dialer %v: cause %q", dialer, c)
		}
		l.Wait()
		var ee *EndError
		if _, err := l.Recv(context.Background()); !errors.As(err, &ee) || ee.Kind != EndSilence || ee.Quiet < Silence {
			t.Fatalf("dialer %v: the silence's end %#v", dialer, err)
		}
	}
}

func TestLiveWriteBound(t *testing.T) {
	client, _ := wsPair(t) // the server reads nothing
	l := NewLive(context.Background(), client)
	defer l.Close()
	l.writeBound = 200 * time.Millisecond
	big := make([]byte, relay.MaxFrame)
	start := time.Now()
	for l.Context().Err() == nil && time.Since(start) < 10*time.Second {
		if l.Write(context.Background(), big) != nil {
			break
		}
	}
	waitFor(t, "the end", func() bool { return l.Context().Err() != nil })
	if c := l.Cause(); c != "a write did not finish in time" {
		t.Fatalf("cause %q", c)
	}
}

// On a dialed and on an accepted end.
func TestLiveOwnsItsEnd(t *testing.T) {
	for _, dialer := range []bool{true, false} {
		for _, how := range []string{"parent", "peer"} {
			client, server := wsPair(t)
			own, peer := server, client
			if dialer {
				own, peer = client, server
			}
			parent, cancelParent := context.WithCancel(context.Background())
			l := NewLive(parent, own)
			read := make(chan error, 1)
			go func() {
				_, err := l.Recv(context.Background())
				read <- err
			}()
			time.Sleep(20 * time.Millisecond)
			switch how {
			case "parent":
				cancelParent()
			case "peer":
				peer.CloseNow()
			}
			var rerr error
			select {
			case rerr = <-read:
			case <-time.After(20 * time.Second):
				t.Fatalf("dialer %v, %s: the pending read did not end", dialer, how)
			}
			waitFor(t, "the end", func() bool { return l.Context().Err() != nil })
			werr := l.Send(context.Background(), []byte("late"))
			if werr == nil || werr != rerr {
				t.Fatalf("dialer %v, %s: write after the end = %v, read = %v", dialer, how, werr, rerr)
			}
			cause := l.Cause()
			switch how {
			case "parent":
				if cause != "the socket's life ended" || !errors.Is(rerr, net.ErrClosed) {
					t.Fatalf("dialer %v, parent: cause %q, error %v", dialer, cause, rerr)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				_, _, err := peer.Read(ctx)
				cancel()
				// The peer sees the close (a close frame or the transport's
				// EOF); its own deadline is no close.
				if websocket.CloseStatus(err) == -1 && !errors.Is(err, io.EOF) {
					t.Fatalf("dialer %v: the peer did not see the parent's end: %v", dialer, err)
				}
			case "peer":
				if !strings.HasPrefix(cause, "read failed class=") && !strings.HasPrefix(cause, "the relay closed it") {
					t.Fatalf("dialer %v, peer: cause %q", dialer, cause)
				}
			}
			done := make(chan struct{})
			go func() { l.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatalf("dialer %v, %s: the liveness work outlived the end", dialer, how)
			}
			cancelParent()
		}
	}
}

// The parent's end, then Wait, then a Send and a Read with their own
// contexts. On a dialed and on an accepted end.
func TestLiveParentEndFencesLaterIO(t *testing.T) {
	for _, dialer := range []bool{true, false} {
		client, server := wsPair(t)
		own, peer := server, client
		if dialer {
			own, peer = client, server
		}
		parent, cancelParent := context.WithCancel(context.Background())
		l := NewLive(parent, own)
		cancelParent()
		l.Wait()
		werr := l.Send(context.Background(), []byte("after the end"))
		_, rerr := l.Recv(context.Background())
		var ee *EndError
		if !errors.As(werr, &ee) || ee.Kind != EndLife || werr != rerr || !errors.Is(werr, net.ErrClosed) || l.Cause() != "the socket's life ended" {
			t.Fatalf("dialer %v: send %v, read %v, cause %q", dialer, werr, rerr, l.Cause())
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if _, b, err := peer.Read(ctx); err == nil {
			t.Fatalf("dialer %v: the peer got %q after the end", dialer, b)
		}
		cancel()
	}
}

// A peer that drops the socket without a close ends it with the read's
// class; the WebSocket library's text stays out of the cause.
func TestReadEndIsClassed(t *testing.T) {
	client, server := wsPair(t)
	l := NewLive(context.Background(), client)
	defer l.Close()
	server.CloseNow()
	waitFor(t, "the end", func() bool {
		l.Recv(context.Background())
		return l.Context().Err() != nil
	})
	if c := l.Cause(); c != "read failed class=eof" {
		t.Fatalf("cause %q", c)
	}
}

// Each transport error is a fixed class, as the WebSocket library and
// the network wrap it; any other is its innermost type.
func TestTransportCause(t *testing.T) {
	canary := "secret-canary"
	wrap := func(err error) error {
		return fmt.Errorf("failed to get reader: %w", fmt.Errorf("failed to read frame header: %w", err))
	}
	for _, c := range []struct {
		stage string
		err   error
		want  string
	}{
		{"read", wrap(io.EOF), "read failed class=eof"},
		{"read", wrap(io.ErrUnexpectedEOF), "read failed class=unexpected-eof"},
		{"read", wrap(&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)}), "read failed class=reset"},
		{"write", wrap(&net.OpError{Op: "write", Err: os.NewSyscallError("write", syscall.EPIPE)}), "write failed class=broken-pipe"},
		{"write", wrap(net.ErrClosed), "write failed class=closed"},
		{"write", wrap(os.ErrDeadlineExceeded), "write failed class=deadline"},
		{"read", wrap(context.Canceled), "read failed class=canceled"},
		{"read", wrap(errors.New(canary)), "read failed class=other type=*errors.errorString"},
		{"dial", wrap(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), "dial failed class=refused"},
		{"dial", wrap(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)}), "dial failed class=unreachable"},
		{"dial", wrap(&net.DNSError{Err: canary, Name: canary, IsTimeout: true}), "dial failed class=resolve"},
		{"dial", wrap(tls.RecordHeaderError{Msg: canary}), "dial failed class=tls"},
		{"dial", wrap(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.EACCES)}), "dial failed class=os code=13"},
		{"read", wrap(websocket.CloseError{Code: websocket.StatusGoingAway, Reason: canary}), "the relay closed it (code 1001)"},
	} {
		if got := transportCause(c.stage, c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}

// A dial that no relay answers is a class in the host's log line and in a
// room's error, never the WebSocket library's text; the error keeps its
// cause for errors.Is.
func TestDialFailureIsClassed(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close() // nothing listens: the dial is refused
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var log lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h := testHost("ws://"+addr, key, &fakeHandler{})
	logTo(&log)(&h)
	go func() { defer close(done); KeepRoom(ctx, h) }()
	waitFor(t, "the failed dial's line", func() bool { return strings.Contains(log.String(), "cannot connect") })
	cancel()
	<-done
	if out := log.String(); !strings.Contains(out, "mac: cannot connect: class=refused\n") || strings.Contains(out, "failed to") {
		t.Fatalf("log:\n%s", out)
	}
	_, err = DialRoom(context.Background(), Player{URL: "ws://" + addr + "/room"})
	if err == nil || err.Error() != "reach the relay: class=refused" || !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("room dial: %v", err)
	}
}

func TestWakeCursor(t *testing.T) {
	w := wakeAt()
	if w.take() != 0 {
		t.Fatal("a wake before any fired")
	}
	fire(wakeNetwork)
	fire(wakeSleep)
	fire(wakeNetwork)
	select {
	case <-w.c:
	default:
		t.Fatal("the cursor's channel is open after wakes")
	}
	if kind := w.take(); kind != wakeSleep {
		t.Fatalf("kind %d, want the wake from sleep", kind)
	}
	select {
	case <-w.c:
		t.Fatal("the channel after take is closed")
	default:
	}
	if w.take() != 0 {
		t.Fatal("a wake read twice")
	}
	fire(wakeNetwork)
	if kind := w.take(); kind != wakeNetwork {
		t.Fatalf("kind %d after the next wake", kind)
	}
}
