package relay

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// end is one side of an in-memory transport.
type end struct {
	in   chan []byte
	out  chan []byte
	once sync.Once
	done chan struct{}
}

func (e *end) Send(ctx context.Context, frame []byte) error {
	select {
	case e.out <- bytes.Clone(frame):
		return nil
	case <-e.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *end) Recv(ctx context.Context) ([]byte, error) {
	select {
	case f := <-e.in:
		return f, nil
	case <-e.done:
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (e *end) Close() error {
	e.once.Do(func() { close(e.done) })
	return nil
}

func (e *end) closed() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

// hook is the hostile relay: it sees each frame in one direction (c2m
// is device to Mac) and returns the frames to deliver instead.
type hook func(c2m bool, frame []byte) [][]byte

// relayPair joins a device end and a Mac end through h, which runs in
// one goroutine per direction, in order.
func relayPair(h hook) (device, mac *end) {
	device = &end{in: make(chan []byte, 64), out: make(chan []byte, 64), done: make(chan struct{})}
	mac = &end{in: make(chan []byte, 64), out: make(chan []byte, 64), done: make(chan struct{})}
	// Like a WebSocket, frames sent before a close are still delivered:
	// at the close, what is buffered goes first. (A select that sees the
	// frame and the close ready together picks either, so a Mac's refusal
	// sent just before its close could be lost.)
	forward := func(from, to *end, c2m bool) {
		deliver := func(f []byte) bool {
			out := [][]byte{f}
			if h != nil {
				out = h(c2m, f)
			}
			for _, g := range out {
				select {
				case to.in <- g:
				case <-to.done:
					return false
				}
			}
			return true
		}
		for {
			select {
			case f := <-from.out:
				if !deliver(f) {
					return
				}
			case <-from.done:
				for {
					select {
					case f := <-from.out:
						if !deliver(f) {
							return
						}
					default:
						return
					}
				}
			case <-to.done:
				return
			}
		}
	}
	go forward(device, mac, true)
	go forward(mac, device, false)
	return device, mac
}

type keys struct {
	mac    *MacKey
	device *ecdh.PrivateKey
}

func newKeys(t *testing.T) keys {
	t.Helper()
	mac, err := LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	device, err := ecdh.X25519().GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return keys{mac: mac, device: device}
}

func (k keys) macConfig() MacConfig {
	return MacConfig{Key: k.mac, Authorize: func(d *ecdh.PublicKey) error {
		if !d.Equal(k.device.PublicKey()) {
			return errors.New("unknown")
		}
		return nil
	}}
}

func (k keys) clientConfig() ClientConfig {
	return ClientConfig{Key: k.device, MacKey: k.mac.Public()}
}

type result struct {
	conn *Conn
	err  error
}

// connect runs both handshakes over a relay with h.
func connect(t *testing.T, ccfg ClientConfig, mcfg MacConfig, h hook) (client, mac result, devEnd, macEnd *end) {
	t.Helper()
	devEnd, macEnd = relayPair(h)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan result, 1)
	go func() {
		c, err := Accept(ctx, macEnd, mcfg)
		done <- result{c, err}
	}()
	c, err := Dial(ctx, devEnd, ccfg)
	client = result{c, err}
	if err != nil {
		// A refused handshake leaves the Mac waiting for a Finished.
		devEnd.Close()
		macEnd.Close()
	}
	mac = <-done
	t.Cleanup(func() { devEnd.Close(); macEnd.Close() })
	return client, mac, devEnd, macEnd
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestHandshakeAndMessages(t *testing.T) {
	k := newKeys(t)
	client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), nil)
	if client.err != nil || mac.err != nil {
		t.Fatalf("handshake: %v / %v", client.err, mac.err)
	}
	if !mac.conn.PeerKey().Equal(k.device.PublicKey()) || client.conn.ChannelID() != mac.conn.ChannelID() {
		t.Fatal("peer key or channel id differs")
	}
	ctx := ctxT(t)
	big := bytes.Repeat([]byte("x"), 3*MaxFragment+5)
	for _, msg := range [][]byte{{msgCall, 1}, big, bytes.Repeat([]byte{7}, MaxMessage)} {
		if err := client.conn.Send(ctx, msg); err != nil {
			t.Fatal(err)
		}
		got, err := mac.conn.Recv(ctx)
		if err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("c2m len %d: %v", len(msg), err)
		}
		if err := mac.conn.Send(ctx, msg); err != nil {
			t.Fatal(err)
		}
		if got, err = client.conn.Recv(ctx); err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("m2c len %d: %v", len(msg), err)
		}
	}
	if err := client.conn.Send(ctx, make([]byte, MaxMessage+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversize send: %v", err)
	}
	if err := client.conn.Send(ctx, nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("empty send: %v", err)
	}
	// An authenticated close reaches the peer with its code.
	if err := mac.conn.Close(ctx, CloseRevoked); err != nil {
		t.Fatal(err)
	}
	var ce *CloseError
	if _, err := client.conn.Recv(ctx); !errors.As(err, &ce) || ce.Code != CloseRevoked {
		t.Fatalf("close: %v", err)
	}
	if err := mac.conn.Send(ctx, []byte{1}); !errors.Is(err, ErrClosed) {
		t.Fatalf("send after close: %v", err)
	}
}

// rawDevice runs the device's handshake by hand, so a test can send
// what Dial never sends.
func rawDevice(t *testing.T, k keys, devEnd *end) *Conn {
	t.Helper()
	ctx := ctxT(t)
	h, err := startClient(k.clientConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := devEnd.Send(ctx, h.hello); err != nil {
		t.Fatal(err)
	}
	reply, err := devEnd.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	send, recv, err := h.finish(reply)
	if err != nil {
		t.Fatal(err)
	}
	return newConn(devEnd, h.channel, k.mac.Public(), send, recv)
}

// TestConfirmationBeforeData: Accept returns a channel only after the
// device's confirmation message decrypts; a request in its place, or a
// later confirmation, ends the channel; a device never accepts one.
func TestConfirmationBeforeData(t *testing.T) {
	k := newKeys(t)
	// bound is the Mac's handshake deadline: HandshakeTimeout itself for a
	// case that must end before it, a 500 ms stand-in for the case that
	// waits for it.
	accept := func(macEnd *end, bound time.Duration) chan result {
		done := make(chan result, 1)
		ctx, cancel := context.WithTimeout(context.Background(), bound)
		go func() {
			defer cancel()
			c, err := Accept(ctx, macEnd, k.macConfig())
			done <- result{c, err}
		}()
		return done
	}
	t.Run("call first", func(t *testing.T) {
		devEnd, macEnd := relayPair(nil)
		t.Cleanup(func() { devEnd.Close(); macEnd.Close() })
		done := accept(macEnd, HandshakeTimeout)
		dev := rawDevice(t, k, devEnd)
		req, _ := Call{ID: 1, Op: "status.read"}.Encode()
		if err := dev.Send(ctxT(t), req); err != nil {
			t.Fatal(err)
		}
		if r := <-done; r.conn != nil || !errors.Is(r.err, ErrMalformed) || !macEnd.closed() {
			t.Fatalf("Accept: %v", r.err)
		}
	})
	t.Run("no confirmation", func(t *testing.T) {
		devEnd, macEnd := relayPair(nil)
		t.Cleanup(func() { devEnd.Close(); macEnd.Close() })
		done := accept(macEnd, 500*time.Millisecond)
		rawDevice(t, k, devEnd) // and sends nothing more
		if r := <-done; r.conn != nil || !errors.Is(r.err, context.DeadlineExceeded) {
			t.Fatalf("Accept without confirmation: %v", r.err)
		}
	})
	t.Run("second confirmation", func(t *testing.T) {
		client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), nil)
		if client.err != nil || mac.err != nil {
			t.Fatal(client.err, mac.err)
		}
		if err := client.conn.Send(ctxT(t), []byte{msgConfirm}); err != nil {
			t.Fatal(err)
		}
		if _, err := mac.conn.Recv(ctxT(t)); !errors.Is(err, ErrMalformed) {
			t.Fatalf("second confirmation: %v", err)
		}
	})
	t.Run("confirmation to the device", func(t *testing.T) {
		client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), nil)
		if client.err != nil || mac.err != nil {
			t.Fatal(client.err, mac.err)
		}
		if err := mac.conn.Send(ctxT(t), []byte{msgConfirm}); err != nil {
			t.Fatal(err)
		}
		if _, err := client.conn.Recv(ctxT(t)); !errors.Is(err, ErrMalformed) {
			t.Fatalf("confirmation to the device: %v", err)
		}
	})
}

func TestMacKeyFileFormatting(t *testing.T) {
	dir := t.TempDir()
	k, err := LoadOrCreateMacKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadOrCreateMacKey(dir)
	if err != nil || !again.Public().Equal(k.Public()) {
		t.Fatalf("reload: %v", err)
	}
	raw := k.priv.Bytes()
	for _, s := range []string{k.String(), k.GoString(), sprint("%v", k), sprint("%+v", k), sprint("%#v", k), sprint("%v", *k), sprint("%s", k)} {
		if bytes.Contains([]byte(s), raw) || bytes.Contains([]byte(s), []byte(h(raw))) {
			t.Fatalf("formatting shows the private key: %q", s)
		}
	}
}

// gated pauses a transport call after it returns, until released, so a
// test can end the channel in between.
type gated struct {
	Transport
	onRecv, onSend   bool
	entered, release chan struct{}
	once             sync.Once
}

func newGated(t Transport, recv, send bool) *gated {
	return &gated{Transport: t, onRecv: recv, onSend: send, entered: make(chan struct{}), release: make(chan struct{})}
}

func (g *gated) pause() {
	g.once.Do(func() {
		close(g.entered)
		<-g.release
	})
}

func (g *gated) Recv(ctx context.Context) ([]byte, error) {
	b, err := g.Transport.Recv(ctx)
	if g.onRecv {
		g.pause()
	}
	return b, err
}

func (g *gated) Send(ctx context.Context, f []byte) error {
	err := g.Transport.Send(ctx, f)
	if g.onSend {
		g.pause()
	}
	return err
}

// TestStickyEnd: the end of a channel is ordered against completion. A
// Recv whose frame arrived before the end but which completes after it
// returns the end's error, not the message; a fragmented Send overtaken
// by a failure of the other direction stops and returns that failure;
// after the end, Send returns its error whatever the argument.
func TestStickyEnd(t *testing.T) {
	k := newKeys(t)
	req, _ := Call{ID: 1, Op: "task.cancel", Args: []byte(`{"id":"t","attemptId":"a","generation":1}`)}.Encode()
	pair := func(t *testing.T) (client, mac *Conn, devEnd, macEnd *end) {
		c, m, d, me := connect(t, k.clientConfig(), k.macConfig(), nil)
		if c.err != nil || m.err != nil {
			t.Fatal(c.err, m.err)
		}
		return c.conn, m.conn, d, me
	}

	t.Run("pending Recv, then Close", func(t *testing.T) {
		client, mac, _, _ := pair(t)
		g := newGated(mac.t, true, false)
		mac.t = g
		if err := client.Send(ctxT(t), req); err != nil {
			t.Fatal(err)
		}
		got := make(chan error, 1)
		go func() { _, err := mac.Recv(ctxT(t)); got <- err }()
		<-g.entered
		mac.Close(ctxT(t), CloseRevoked)
		close(g.release)
		if err := <-got; !errors.Is(err, ErrClosed) {
			t.Fatalf("pending Recv after Close: %v", err)
		}
	})
	t.Run("pending Recv, then the send side fails", func(t *testing.T) {
		client, mac, _, _ := pair(t)
		g := newGated(mac.t, true, false)
		mac.t = g
		if err := client.Send(ctxT(t), req); err != nil {
			t.Fatal(err)
		}
		got := make(chan error, 1)
		go func() { _, err := mac.Recv(ctxT(t)); got <- err }()
		<-g.entered
		mac.fail(errNonce) // as a send failure would
		close(g.release)
		if err := <-got; !errors.Is(err, errNonce) {
			t.Fatalf("pending Recv after a send failure: %v", err)
		}
	})
	t.Run("fragmented Send, then the receive side fails", func(t *testing.T) {
		client, mac, devEnd, _ := pair(t)
		g := newGated(client.t, false, true)
		client.t = g
		big := bytes.Repeat([]byte{1}, 3*MaxFragment)
		got := make(chan error, 1)
		go func() { got <- client.Send(ctxT(t), big) }()
		<-g.entered // the first fragment is out
		client.fail(ErrAuth)
		close(g.release)
		if err := <-got; !errors.Is(err, ErrAuth) {
			t.Fatalf("Send after the other direction failed: %v", err)
		}
		if n := client.send.n; n != 2 { // the confirmation and one fragment
			t.Fatalf("%d frames sent", n)
		}
		_, _ = mac, devEnd
	})
	t.Run("Send arguments after the end", func(t *testing.T) {
		for _, end := range []error{ErrAuth, ErrClosed, ErrSequence, &CloseError{Code: CloseRevoked}} {
			client, _, _, _ := pair(t)
			client.fail(end)
			for _, msg := range [][]byte{nil, {}, make([]byte, MaxMessage+1), {msgCall}} {
				if err := client.Send(ctxT(t), msg); err != end {
					t.Fatalf("after %v, Send(len %d) = %v", end, len(msg), err)
				}
			}
			if _, err := client.Recv(ctxT(t)); err != end {
				t.Fatalf("after %v, Recv = %v", end, err)
			}
		}
	})
}

// ChannelID is the connection's channel id (and incarnation).
func (c *Conn) ChannelID() [ChannelIDSize]byte { return c.channel }

func TestConfirmGate(t *testing.T) {
	k := newKeys(t)
	type run struct {
		client, mac result
		asked       int
		hellos      int
	}
	// bound is the handshake deadline: HandshakeTimeout itself for the
	// confirmed handshake, which must finish within it; a 500 ms stand-in
	// that ends the Mac's Accept, which waits for a confirmation that a
	// declining device never sends.
	handshake := func(ccfg ClientConfig, answer bool, bound time.Duration) run {
		var r run
		var sent atomic.Int32
		ccfg.Confirm = func() bool { r.asked++; return answer }
		devEnd, macEnd := relayPair(func(c2m bool, f []byte) [][]byte {
			if c2m {
				sent.Add(1)
			}
			return [][]byte{f}
		})
		t.Cleanup(func() { devEnd.Close(); macEnd.Close() })
		ctx, cancel := context.WithTimeout(context.Background(), bound)
		defer cancel()
		done := make(chan result, 1)
		go func() {
			c, err := Accept(ctx, macEnd, k.macConfig())
			done <- result{c, err}
		}()
		c, err := Dial(ctx, devEnd, ccfg)
		r.client, r.mac = result{c, err}, <-done
		r.hellos = int(sent.Load())
		if !devEnd.closed() && err != nil {
			t.Fatal("a failed Dial left its transport open")
		}
		return r
	}
	no := handshake(k.clientConfig(), false, 500*time.Millisecond)
	if !errors.Is(no.client.err, ErrUnconfirmed) || no.client.conn != nil || no.asked != 1 {
		t.Fatalf("declined: %v, asked %d", no.client.err, no.asked)
	}
	if no.mac.conn != nil || no.mac.err == nil || no.hellos != 1 {
		t.Fatalf("declined: the Mac got %d frames, Accept = %v", no.hellos, no.mac.err)
	}
	yes := handshake(k.clientConfig(), true, HandshakeTimeout)
	if yes.client.err != nil || yes.mac.err != nil || yes.asked != 1 {
		t.Fatalf("confirmed: %v / %v, asked %d", yes.client.err, yes.mac.err, yes.asked)
	}
	wrong := k.clientConfig()
	wrong.MacKey = newKeys(t).mac.Public()
	if r := handshake(wrong, true, 500*time.Millisecond); r.client.err == nil || r.asked != 0 {
		t.Fatalf("wrong Mac key: %v, asked %d", r.client.err, r.asked)
	}
}
