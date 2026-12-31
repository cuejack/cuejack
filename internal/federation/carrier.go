package federation

import (
	"context"
	"crypto/ecdh"
	"errors"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/route"
)

// The carrier is a net.Conn over a relay channel, for the federation API as
// HTTP/2 without TLS. relay.Conn reserves a message's first byte (4 is a
// close, 5 the confirmation), and an HTTP/2 write can start with any byte, so
// every message of the carrier is Marker and 1 to MaxChunk bytes of the
// stream. relay.Conn and the relay are not changed: the envelope is this
// adapter's.

// Marker starts every message of a carrier: 'F', federation data v1.
const Marker = 0x46

// MaxChunk is the most stream bytes one message carries.
const MaxChunk = relay.MaxMessage - 1

// ErrEnvelope: a message of the channel is not federation data. The
// carrier closed the channel with a protocol error.
var ErrEnvelope = errors.New("federation: a channel message is not federation data")

// closeWait bounds the send of the channel's close message.
const closeWait = 2 * time.Second

// A Carrier is one federation channel as a stream. Read and Write each
// serialize their callers; one Write's chunks are contiguous.
type Carrier struct {
	conn *relay.Conn
	life context.Context
	stop context.CancelFunc

	msgs     chan []byte
	readDone chan struct{}
	// heard is when the peer's last message came (Unix ns).
	heard atomic.Int64
	// wrote: a Write sent a message.
	wrote atomic.Bool

	// emu guards the end's record: stopped is set before atEnd runs and
	// readDone closes.
	emu     sync.Mutex
	stopped bool
	atEnd   func()
	// seen is the first end that this side did not cause, as the reader
	// or a write saw it. It is recorded before the error can reach a
	// caller, so a close after it never hides it.
	seen error

	rmu  sync.Mutex
	rest []byte
	wmu  sync.Mutex

	mu     sync.Mutex
	err    error
	closed chan struct{}
	once   sync.Once

	rdl, wdl *deadline
}

// NewCarrier makes a carrier of an established channel. It reads the
// channel from now on: a message is read ahead only while Read wants it.
func NewCarrier(conn *relay.Conn) *Carrier {
	life, stop := context.WithCancel(context.Background())
	c := &Carrier{conn: conn, life: life, stop: stop, msgs: make(chan []byte), readDone: make(chan struct{}),
		closed: make(chan struct{}), rdl: newDeadline(), wdl: newDeadline()}
	c.heard.Store(time.Now().UnixNano())
	go c.reader()
	return c
}

// PeerKey is the peer's static key that Noise authenticated.
func (c *Carrier) PeerKey() *ecdh.PublicKey { return c.conn.PeerKey() }

// Done closes when the carrier ended: closed, or its channel ended.
func (c *Carrier) Done() <-chan struct{} {
	done := make(chan struct{})
	go func() {
		select {
		case <-c.closed:
		case <-c.readDone:
		}
		close(done)
	}()
	return done
}

func (c *Carrier) reader() {
	defer close(c.readDone)
	for {
		msg, err := c.conn.Recv(c.life)
		if err == nil && (len(msg) < 2 || msg[0] != Marker) {
			// Recorded before fail publishes it to Read and Write.
			c.saw(ErrEnvelope)
			err = c.fail(ErrEnvelope)
		}
		if err != nil {
			if !isClosed(c.closed) {
				c.saw(err)
			}
			c.readerEnded()
			return
		}
		c.heard.Store(time.Now().UnixNano())
		select {
		case c.msgs <- msg[1:]:
		case <-c.life.Done():
			c.readerEnded()
			return
		}
	}
}

// saw records err as the end that this side did not cause, unless one
// is recorded.
func (c *Carrier) saw(err error) {
	c.emu.Lock()
	if c.seen == nil {
		c.seen = err
	}
	c.emu.Unlock()
}

// readerEnded marks the reader stopped and runs the end hook (whenEnded)
// before readDone closes, so before a read can see the end.
func (c *Carrier) readerEnded() {
	c.emu.Lock()
	c.stopped = true
	f := c.atEnd
	c.emu.Unlock()
	if f != nil {
		f()
	}
}

// whenEnded runs f once the reader stopped, before a read sees the end;
// at once when it stopped already. The dialer settles the route's record
// with it: the transport sees the end only by a read or a write, so the
// record is settled before the transport dials again.
func (c *Carrier) whenEnded(f func()) {
	c.emu.Lock()
	if !c.stopped {
		c.atEnd = f
		c.emu.Unlock()
		return
	}
	c.emu.Unlock()
	f()
}

// endCause is why the carrier ends, for the route memory, from what the
// carrier saw.
func (c *Carrier) endCause() route.EndCause {
	if seen := c.cause(); seen != nil {
		var ce *relay.CloseError
		if errors.As(seen, &ce) && orderly(ce.Code) {
			return route.EndChosen
		}
		return route.EndBroken
	}
	if c.silentFor(PingWait) {
		return route.EndBroken
	}
	return route.EndChosen
}

// silentFor reports whether the peer sent nothing for d.
func (c *Carrier) silentFor(d time.Duration) bool {
	return time.Since(time.Unix(0, c.heard.Load())) >= d
}

// orderly reports whether the peer's close code is its own choice, not
// a fault: it ends the channel, stops, or revoked this side.
func orderly(code relay.CloseCode) bool {
	return code == relay.CloseNormal || code == relay.CloseShutdown || code == relay.CloseRevoked
}

// fail ends the carrier with err unless it already ended: an envelope
// error closes the channel with CloseProtocol.
func (c *Carrier) fail(err error) error {
	c.mu.Lock()
	first := c.err == nil
	if first {
		c.err = err
	}
	err = c.err
	c.mu.Unlock()
	if first && errors.Is(err, ErrEnvelope) {
		ctx, cancel := context.WithTimeout(context.Background(), closeWait)
		c.conn.Close(ctx, relay.CloseProtocol)
		cancel()
	}
	return err
}

func (c *Carrier) failed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Read gives the stream's next bytes: the rest of the last message
// first, then the next message.
func (c *Carrier) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if len(c.rest) == 0 {
		if err := c.failed(); err != nil {
			return 0, err
		}
		select {
		case msg := <-c.msgs:
			c.rest = msg
		case <-c.readDone:
			return 0, c.closedErr()
		case <-c.closed:
			return 0, c.closedErr()
		case <-c.rdl.wait():
			return 0, os.ErrDeadlineExceeded
		}
	}
	n := copy(p, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

// OnEnd calls f once the channel ended, with why, when this side did not
// close it first; at once when it ended already.
func (c *Carrier) OnEnd(f func(error)) {
	go func() {
		<-c.readDone
		if err := c.cause(); err != nil {
			f(err)
		}
	}()
}

// cause is the first end that this side did not cause, as the reader
// or a write saw it: nil when this side closed the channel first.
func (c *Carrier) cause() error {
	c.emu.Lock()
	defer c.emu.Unlock()
	return c.seen
}

// closedErr is a closed carrier's error. A close that came after the
// channel ended by itself does not hide why it ended: an owner closes
// such a carrier to end its route's record, and the caller still reads
// the cause (a host away).
func (c *Carrier) closedErr() error {
	if err := c.cause(); err != nil {
		return err
	}
	return net.ErrClosed
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// Write sends p as messages of Marker and at most MaxChunk bytes, in
// order, under one lock.
func (c *Carrier) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if err := c.failed(); err != nil {
		return 0, err
	}
	select {
	case <-c.closed:
		return 0, c.closedErr()
	case <-c.wdl.wait():
		return 0, os.ErrDeadlineExceeded
	default:
	}
	ctx := c.life
	if at := c.wdl.at(); !at.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, at)
		defer cancel()
	}
	n := 0
	for n < len(p) {
		chunk := p[n:min(len(p), n+MaxChunk)]
		msg := make([]byte, 1+len(chunk))
		msg[0] = Marker
		copy(msg[1:], chunk)
		if err := c.conn.Send(ctx, msg); err != nil {
			if e := c.failed(); e != nil {
				err = e
			}
			c.writeFailed(err)
			return n, err
		}
		c.wrote.Store(true)
		n += len(chunk)
	}
	return n, nil
}

// writeFailed records a write failure that this side's close did not
// cause.
func (c *Carrier) writeFailed(err error) {
	if !isClosed(c.closed) {
		c.saw(err)
	}
}

// Close sends the channel's close and ends the carrier.
func (c *Carrier) Close() error {
	c.once.Do(func() {
		close(c.closed)
		sent := make(chan struct{})
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), closeWait)
			c.conn.Close(ctx, relay.CloseNormal)
			cancel()
			close(sent)
		}()
		select {
		case <-sent:
		case <-time.After(closeWait):
		}
		c.stop()
	})
	return nil
}

func (c *Carrier) LocalAddr() net.Addr  { return carrierAddr{} }
func (c *Carrier) RemoteAddr() net.Addr { return carrierAddr{key: c.conn.PeerKey()} }

func (c *Carrier) SetDeadline(t time.Time) error {
	c.rdl.set(t)
	c.wdl.set(t)
	return nil
}
func (c *Carrier) SetReadDeadline(t time.Time) error  { c.rdl.set(t); return nil }
func (c *Carrier) SetWriteDeadline(t time.Time) error { c.wdl.set(t); return nil }

type carrierAddr struct{ key *ecdh.PublicKey }

func (carrierAddr) Network() string { return "relay" }
func (a carrierAddr) String() string {
	if a.key == nil {
		return "relay"
	}
	return "relay:" + relay.Fingerprint(a.key.Bytes())
}

// deadline is a net.Conn deadline: wait's channel closes when it
// passes; a change applies to a wait in progress.
type deadline struct {
	mu    sync.Mutex
	timer *time.Timer
	ch    chan struct{}
	when  time.Time
}

func newDeadline() *deadline { return &deadline{ch: make(chan struct{})} }

func (d *deadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil && !d.timer.Stop() {
		<-d.ch // the timer fired: wait for its close
	}
	d.timer, d.when = nil, t
	select {
	case <-d.ch:
		d.ch = make(chan struct{})
	default:
	}
	if t.IsZero() {
		return
	}
	ch := d.ch
	if wait := time.Until(t); wait > 0 {
		d.timer = time.AfterFunc(wait, func() { close(ch) })
		return
	}
	close(ch)
}

func (d *deadline) wait() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ch
}

func (d *deadline) at() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.when
}
