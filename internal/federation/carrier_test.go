package federation

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/route"
)

// memEnd is one end of an in-memory relay: whole frames in order.
type memEnd struct {
	in, out chan []byte
	done    chan struct{}
	peer    *memEnd
	once    sync.Once
	frames  *atomic.Int64
}

func memPair() (*memEnd, *memEnd) {
	ab, ba := make(chan []byte, 4096), make(chan []byte, 4096)
	n := &atomic.Int64{}
	a := &memEnd{in: ba, out: ab, done: make(chan struct{}), frames: n}
	b := &memEnd{in: ab, out: ba, done: make(chan struct{}), frames: n}
	a.peer, b.peer = b, a
	return a, b
}

func (e *memEnd) Send(ctx context.Context, f []byte) error {
	select {
	case e.out <- bytes.Clone(f):
		e.frames.Add(1)
		return nil
	case <-e.done:
		return net.ErrClosed
	case <-e.peer.done:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *memEnd) Recv(ctx context.Context) ([]byte, error) {
	// Frames sent before the peer closed arrive first.
	select {
	case f := <-e.in:
		return f, nil
	default:
	}
	select {
	case f := <-e.in:
		return f, nil
	case <-e.done:
		return nil, net.ErrClosed
	case <-e.peer.done:
		// A frame and the close can be ready together: the frame first.
		select {
		case f := <-e.in:
			return f, nil
		default:
			return nil, io.EOF
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (e *memEnd) Close() error {
	e.once.Do(func() { close(e.done) })
	return nil
}

// channel opens a federation channel over an in-memory relay: the
// player's and the host's relay.Conn, and the frame counter.
func channel(t *testing.T) (player, host *relay.Conn, frames *atomic.Int64) {
	t.Helper()
	player, host, a, _ := channelEnds(t)
	return player, host, a.frames
}

// channelEnds is channel with the two ends of the in-memory relay.
func channelEnds(t *testing.T) (player, host *relay.Conn, a, b *memEnd) {
	t.Helper()
	mac, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own, err := ecdh.X25519().GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b = memPair()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	accepted := make(chan *relay.Conn, 1)
	go func() {
		c, err := relay.Accept(ctx, b, relay.MacConfig{Key: mac, Protocol: Protocol, Authorize: func(*ecdh.PublicKey) error { return nil }})
		if err != nil {
			t.Error(err)
		}
		accepted <- c
	}()
	player, err = relay.Dial(ctx, a, relay.ClientConfig{Key: own, MacKey: mac.Public(), Protocol: Protocol})
	if err != nil {
		t.Fatal(err)
	}
	host = <-accepted
	if host == nil {
		t.FailNow()
	}
	if !host.PeerKey().Equal(own.PublicKey()) {
		t.Fatal("the host has another peer key")
	}
	t.Cleanup(func() { a.Close(); b.Close() })
	return player, host, a, b
}

func carriers(t *testing.T) (*Carrier, *Carrier) {
	p, h, _ := channel(t)
	a, b := NewCarrier(p), NewCarrier(h)
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

func TestCarrierEveryFirstByte(t *testing.T) {
	a, b := carriers(t)
	got := make([]byte, 3)
	for v := range 256 {
		want := []byte{byte(v), 0x04, 0x05}
		if _, err := a.Write(want); err != nil {
			t.Fatalf("write %#x: %v", v, err)
		}
		if _, err := io.ReadFull(b, got); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("first byte %#x: %x %v", v, got, err)
		}
	}
}

// Random binary of 1 B to 3 MiB in random Write sizes reads back the same
// with random Read sizes: the rest of a message waits for the next Read.
func TestCarrierRandomStream(t *testing.T) {
	a, b := carriers(t)
	r := rand.New(rand.NewPCG(1, 2))
	for _, size := range []int{1, 2, 1000, MaxChunk, MaxChunk + 1, 3 << 20} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(r.Uint32())
		}
		errc := make(chan error, 1)
		go func() {
			rest := data
			for len(rest) > 0 {
				n := min(len(rest), 1+r.IntN(3*MaxChunk/2))
				if _, err := a.Write(rest[:n]); err != nil {
					errc <- err
					return
				}
				rest = rest[n:]
			}
			errc <- nil
		}()
		got := make([]byte, 0, size)
		rr := rand.New(rand.NewPCG(3, uint64(size)))
		for len(got) < size {
			buf := make([]byte, 1+rr.IntN(70000))
			n, err := b.Read(buf)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, buf[:n]...)
		}
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("%d bytes came back changed", size)
		}
	}
}

// A Write is cut into messages of the marker and at most MaxChunk bytes.
func TestCarrierChunks(t *testing.T) {
	p, h, _ := channel(t)
	a := NewCarrier(p)
	defer a.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, c := range []struct {
		size   int
		chunks []int
	}{
		{relay.MaxMessage - 1, []int{relay.MaxMessage - 1}},
		{relay.MaxMessage, []int{relay.MaxMessage - 1, 1}},
		{2*relay.MaxMessage + 3, []int{relay.MaxMessage - 1, relay.MaxMessage - 1, 5}},
	} {
		go a.Write(bytes.Repeat([]byte{7}, c.size))
		for _, n := range c.chunks {
			msg, err := h.Recv(ctx)
			if err != nil || len(msg) != n+1 || msg[0] != Marker {
				t.Fatalf("write of %d: a message of %d bytes (%v), want %d", c.size, len(msg), err, n+1)
			}
		}
	}
}

// Concurrent Writes keep each Write contiguous, chunks included.
func TestCarrierConcurrentWrites(t *testing.T) {
	a, b := carriers(t)
	const writers, size = 6, MaxChunk + MaxChunk/2
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.Write(bytes.Repeat([]byte{byte('a' + i)}, size))
		}()
	}
	got := make([]byte, writers*size)
	if _, err := io.ReadFull(b, got); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	seen := map[byte]bool{}
	for i := 0; i < len(got); i += size {
		block := got[i : i+size]
		if seen[block[0]] || !bytes.Equal(block, bytes.Repeat(block[:1], size)) {
			t.Fatalf("the write at %d is not contiguous", i)
		}
		seen[block[0]] = true
	}
}

// A message without the marker, the marker alone and an unknown marker
// end the channel with a protocol close; every later Read and Write
// returns the error.
func TestCarrierRefusesOtherMessages(t *testing.T) {
	for name, msg := range map[string][]byte{
		"no marker":      {0x00, 1, 2},
		"marker alone":   {Marker},
		"unknown marker": {Marker + 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			p, h, _ := channel(t)
			b := NewCarrier(h)
			defer b.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := p.Send(ctx, msg); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Read(make([]byte, 8)); !errors.Is(err, ErrEnvelope) {
				t.Fatalf("read: %v", err)
			}
			if _, err := b.Read(make([]byte, 8)); !errors.Is(err, ErrEnvelope) {
				t.Fatalf("a later read: %v", err)
			}
			if _, err := b.Write([]byte("x")); !errors.Is(err, ErrEnvelope) {
				t.Fatalf("a later write: %v", err)
			}
			var ce *relay.CloseError
			if _, err := p.Recv(ctx); !errors.As(err, &ce) || ce.Code != relay.CloseProtocol {
				t.Fatalf("the peer saw %v, not a protocol close", err)
			}
		})
	}
}

// A read deadline ends a Read in progress without ending the carrier;
// Close sends the channel's close.
func TestCarrierDeadlineAndClose(t *testing.T) {
	p, h, _ := channel(t)
	a, b := NewCarrier(p), NewCarrier(h)
	b.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if _, err := b.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	b.SetReadDeadline(time.Time{})
	go a.Write([]byte("ok"))
	got := make([]byte, 2)
	if _, err := io.ReadFull(b, got); err != nil || string(got) != "ok" {
		t.Fatalf("after the deadline: %q %v", got, err)
	}
	a.Close()
	if _, err := b.Read(got); err == nil {
		t.Fatal("a read after the peer's close")
	}
	select {
	case <-b.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the carrier did not end with its channel")
	}
}

// oneConn is a listener that gives one connection.
type oneConn struct {
	c    chan net.Conn
	done chan struct{}
}

func (l *oneConn) Accept() (net.Conn, error) {
	select {
	case c := <-l.c:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *oneConn) Close() error   { close(l.done); return nil }
func (l *oneConn) Addr() net.Addr { return carrierAddr{} }

// A 512 KiB answer while three long polls wait on the same connection.
// It logs the relay frames per request.
func TestHTTP2OverCarrier(t *testing.T) {
	p, h, frames := channel(t)
	l := &oneConn{c: make(chan net.Conn, 1), done: make(chan struct{})}
	l.c <- NewCarrier(h)
	big := bytes.Repeat([]byte("0123456789abcdef"), 512<<10/16)
	mux := http.NewServeMux()
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) { w.Write(big) })
	mux.HandleFunc("/wait", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		w.Write([]byte(r.URL.Query().Get("n")))
	})
	mux.HandleFunc("/small", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) })
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) })
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: mux, Protocols: &protos}
	go srv.Serve(l)
	defer srv.Close()
	var dials atomic.Int32
	tr := NewTransport(func(context.Context) (net.Conn, error) {
		if dials.Add(1) > 1 {
			return nil, errors.New("a second dial")
		}
		return NewCarrier(p), nil
	})
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr}
	get := func(path string) ([]byte, error) {
		res, err := c.Get(base + path)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.ProtoMajor != 2 {
			return nil, errors.New("not HTTP/2: " + res.Proto)
		}
		return io.ReadAll(res.Body)
	}
	if _, err := get("/small"); err != nil {
		t.Fatal(err)
	}
	before := frames.Load()
	if _, err := get("/small"); err != nil {
		t.Fatal(err)
	}
	t.Logf("relay frames for one small request on a kept channel: %d", frames.Load()-before)
	before = frames.Load()
	if res, err := c.Post(base+"/upload", "application/json", bytes.NewReader(make([]byte, 1<<20))); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
	}
	t.Logf("relay frames for a 1 MiB request: %d", frames.Load()-before)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for _, n := range []string{"notices", "status", "delegate"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := get("/wait?n=" + n)
			if err == nil && string(b) != n {
				err = errors.New("long poll " + n + " answered " + string(b))
			}
			errs <- err
		}()
	}
	before = frames.Load()
	b, err := get("/big")
	if err != nil || !bytes.Equal(b, big) {
		t.Fatalf("512 KiB answer: %d bytes, %v", len(b), err)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("relay frames for a 512 KiB answer beside three long polls: %d", frames.Load()-before)
	if dials.Load() != 1 {
		t.Fatalf("%d dials", dials.Load())
	}
}

func TestFederationClientRefusesRedirects(t *testing.T) {
	p, h, _ := channel(t)
	l := &oneConn{c: make(chan net.Conn, 1), done: make(chan struct{})}
	l.c <- NewCarrier(h)
	var hits atomic.Int64
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Protocols: &protos, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, base+"/elsewhere", http.StatusTemporaryRedirect)
	})}
	go srv.Serve(l)
	defer srv.Close()
	tr := NewTransport(func(context.Context) (net.Conn, error) { return NewCarrier(p), nil })
	defer tr.CloseIdleConnections()
	c := NewClient(tr, "mch_00000000000000000000000000000000", "mch_11111111111111111111111111111111")
	if _, err := c.Health(context.Background()); !errors.Is(err, ErrRedirect) || hits.Load() != 1 {
		t.Fatalf("redirect: %v, %d requests", err, hits.Load())
	}
}

func TestTransportDialsOneChannel(t *testing.T) {
	l := &oneConn{c: make(chan net.Conn, 4), done: make(chan struct{})}
	release := make(chan struct{})
	var waiting atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/wait", func(w http.ResponseWriter, r *http.Request) {
		waiting.Add(1)
		<-release
		w.Write([]byte("ok"))
	})
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: mux, Protocols: &protos}
	go srv.Serve(l)
	defer srv.Close()
	var dials atomic.Int32
	var mu sync.Mutex
	var hosts, clients []*Carrier
	tr := NewTransport(func(context.Context) (net.Conn, error) {
		dials.Add(1)
		p, h, _ := channel(t)
		hc, cc := NewCarrier(h), NewCarrier(p)
		mu.Lock()
		hosts = append(hosts, hc)
		clients = append(clients, cc)
		mu.Unlock()
		l.c <- hc
		return cc, nil
	})
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr}
	polls := func(n int) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := c.Get(base + "/wait")
				if err == nil {
					_, err = io.ReadAll(res.Body)
					res.Body.Close()
				}
				errs <- err
			}()
		}
		// Every request waits at the machine, so they all wanted a
		// channel at once.
		waitFor(t, "the requests at the machine", func() bool { return waiting.Load() == int32(n) })
		waiting.Store(0)
		release <- struct{}{}
		for range n - 1 {
			release <- struct{}{}
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	polls(3)
	if n := dials.Load(); n != 1 {
		t.Fatalf("cold: %d dials", n)
	}
	// The channel drops; the next concurrent requests dial once again.
	mu.Lock()
	hosts[0].Close()
	dropped := clients[0]
	mu.Unlock()
	// net/http closes the connection after it marked it dead.
	waitFor(t, "the client's end of the dropped channel", func() bool { return isClosed(dropped.closed) })
	dials.Store(0)
	polls(3)
	if n := dials.Load(); n != 1 {
		t.Fatalf("after the drop: %d dials", n)
	}
}

func TestCarrierEndCause(t *testing.T) {
	ended := func(t *testing.T, c *Carrier) {
		t.Helper()
		select {
		case <-c.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("the carrier did not end")
		}
	}
	cases := []struct {
		name string
		end  func(t *testing.T, a *Carrier, host *relay.Conn, b *memEnd)
		want route.EndCause
	}{
		{"open", func(*testing.T, *Carrier, *relay.Conn, *memEnd) {}, route.EndChosen},
		{"this side's close", func(t *testing.T, a *Carrier, _ *relay.Conn, _ *memEnd) { a.Close(); ended(t, a) }, route.EndChosen},
		{"silent for PingWait", func(_ *testing.T, a *Carrier, _ *relay.Conn, _ *memEnd) {
			a.heard.Store(time.Now().Add(-PingWait).UnixNano())
		}, route.EndBroken},
		{"a write failed", func(_ *testing.T, a *Carrier, _ *relay.Conn, _ *memEnd) { a.writeFailed(net.ErrClosed) }, route.EndBroken},
		{"the socket ended", func(t *testing.T, a *Carrier, _ *relay.Conn, b *memEnd) { b.Close(); ended(t, a) }, route.EndBroken},
	}
	for _, code := range []relay.CloseCode{relay.CloseNormal, relay.CloseShutdown, relay.CloseRevoked, relay.CloseProtocol, relay.CloseLimit} {
		want := route.EndBroken
		if code == relay.CloseNormal || code == relay.CloseShutdown || code == relay.CloseRevoked {
			want = route.EndChosen
		}
		cases = append(cases, struct {
			name string
			end  func(t *testing.T, a *Carrier, host *relay.Conn, b *memEnd)
			want route.EndCause
		}{fmt.Sprint("the peer's close ", code), func(t *testing.T, a *Carrier, host *relay.Conn, _ *memEnd) {
			host.Close(context.Background(), code)
			ended(t, a)
		}, want})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			player, host, _, b := channelEnds(t)
			a := NewCarrier(player)
			t.Cleanup(func() { a.Close() })
			var hook atomic.Int32
			a.whenEnded(func() { hook.Add(1) })
			c.end(t, a, host, b)
			if got := a.endCause(); got != c.want {
				t.Fatalf("cause %s, want %s (seen %#v)", got, c.want, a.cause())
			}
			if isClosed(a.readDone) && hook.Load() != 1 {
				t.Fatalf("the end hook ran %d times", hook.Load())
			}
		})
	}
	// The hook runs before a read sees the end, and at once when the
	// reader stopped already.
	player, host, _, _ := channelEnds(t)
	a := NewCarrier(player)
	defer a.Close()
	var ran atomic.Bool
	a.whenEnded(func() { ran.Store(true) })
	host.Close(context.Background(), relay.CloseNormal)
	if _, err := a.Read(make([]byte, 1)); err == nil || !ran.Load() {
		t.Fatalf("read %v; the hook ran before it: %v", err, ran.Load())
	}
	var late atomic.Bool
	a.whenEnded(func() { late.Store(true) })
	if !late.Load() {
		t.Fatal("a hook after the end did not run at once")
	}
}

// The protocol-close send waits for the socket writer, and this side
// closes the carrier after a read saw the error, before the reader's end.
func TestEnvelopeBeforeReaderEnd(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		name := "protocol close sends at once"
		if blocked {
			name = "protocol close send is held"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				player, host, a, _ := channelEnds(t)
				c := NewCarrier(player)
				mem := route.NewMemory()
				res, err := route.Race(context.Background(), []route.Candidate[*Carrier]{{Kind: route.KindDirect, Host: "loopback", Dial: func(ctx context.Context, confirm func() bool) (*Carrier, error) {
					if !confirm() {
						return nil, relay.ErrUnconfirmed
					}
					return c, nil
				}}}, route.Policy{Memory: mem, Peer: "p"})
				if err != nil {
					t.Fatal(err)
				}
				r := &Routed{Carrier: c, res: res, born: time.Now()}
				ends := make(chan ChannelEnd, 1)
				r.ended = func(e ChannelEnd) { ends <- e }
				c.whenEnded(func() { r.end(false) })
				if blocked {
					// Fill only the synthetic outgoing queue. The peer no longer reads.
					// The protocol close now waits in Send, as on a slow socket write.
					for len(a.out) < cap(a.out) {
						a.out <- []byte{0}
					}
					go func() { <-c.closed; <-a.out }()
				}
				if err := host.Send(context.Background(), []byte{0x7f}); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				_, err = r.Read(make([]byte, 1))
				if !errors.Is(err, ErrEnvelope) {
					t.Fatalf("read: %v", err)
				}
				r.Close() // Same close the HTTP/2 transport makes after a read error.
				synctest.Wait()
				e := <-ends
				streak := e.Memory.Streak
				t.Logf("cause=%s memory=%s streak=%d line=%s", e.Cause, e.Memory, streak, e)
				if e.Cause != route.EndBroken || streak != 1 {
					t.Errorf("protocol failure settled as %s, streak %d; want broken, streak 1", e.Cause, streak)
				}
				if e.Own != "" || e.Diagnosis.Kind != "envelope" {
					t.Errorf("end line %q does not name the protocol failure", e)
				}
			})
		})
	}
}
