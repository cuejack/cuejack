// Package connector is the host's side of the relay (docs/modules/
// relay-connector.md): the keeper of one room socket or ingress socket
// (KeepRoom, RunIngress), and the socket itself. A room's socket carries
// the encrypted channels of its players: the package runs the host's side
// of each (relay.Accept) and hands each channel to a Handler.
package connector

import (
	"context"
	"crypto/ecdh"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
)

const (
	// writeQueue bounds the frames that wait for the socket's writer;
	// writeTimeout bounds one write.
	writeQueue   = 16
	writeTimeout = 10 * time.Second
	// inboundFrames and inboundBytes bound the frames a channel has not
	// read yet. A device's normal traffic stays far below them: at most 4
	// calls open of at most 64 KiB of args each, one unacked event per
	// stream, a ping every 15 s. A channel past either bound is overloaded
	// and ended; the demux never waits on it.
	inboundFrames = 32
	inboundBytes  = 512 << 10
)

// Room is how a host socket is served.
type Room struct {
	Key *relay.MacKey
	// Protocol is the channels' Noise label.
	Protocol string
	// MaxChannels bounds the socket's channels, each from its client hello
	// until it ended.
	MaxChannels int
	Handler     relay.Handler
	Log         io.Writer
	// Drain, once closed, makes the writer write the frames already
	// queued (the players' last messages), then close the socket
	// normally with the reason "closed".
	Drain <-chan struct{}

	// ingress serves an ingress socket's requests (RunIngress).
	ingress     http.Handler
	diagnostics *handshakeLog

	// Tests only.
	now          func() time.Time
	pingInterval time.Duration
	after        func(time.Duration) <-chan time.Time
	// opened gets the socket's liveness as it starts.
	opened func(*Live)
	// stall, when set, holds each write until it receives: a relay
	// that does not take the host's frames.
	stall chan struct{}
}

// ServeRoom serves ws until ctx ends, the socket ends or the drain
// closed it; it returns once every channel of the socket ended, with
// the cause of the socket's end.
func ServeRoom(ctx context.Context, ws *websocket.Conn, r Room) string {
	if r.Log == nil {
		r.Log = io.Discard
	}
	wctx, stop := context.WithCancel(ctx)
	defer stop()
	r.diagnostics = newHandshakeLog()
	go r.diagnostics.write(wctx, r.Log)
	return serveSocket(ctx, ws, &r)
}

// socket is one open connection to the relay and its channels.
type socket struct {
	// live is the WebSocket under the relay socket rules: its liveness,
	// write bound and cause of its end.
	live     *Live
	room     *Room
	ctx      context.Context
	mu       sync.Mutex
	channels map[[relay.ChannelIDSize]byte]*channel
	wg       sync.WaitGroup
	// out is the one bounded path to the relay: every frame, data and
	// control, goes through it to the socket's single writer.
	out chan []byte
	// http serves an ingress socket's requests; nil on a room's socket.
	http *exchanges
}

// serveSocket reads the relay's frames until the socket ends, then ends
// every channel and waits for them. It returns why the socket ended.
func serveSocket(ctx context.Context, ws *websocket.Conn, room *Room) string {
	if room.now == nil {
		room.now = time.Now
	}
	after, interval := room.after, room.pingInterval
	if after == nil {
		after = time.After
	}
	if interval == 0 {
		interval = PingInterval
	}
	live := newLive(ctx, ws, room.now, after, interval)
	if room.opened != nil {
		room.opened(live)
	}
	s := &socket{live: live, room: room, ctx: live.Context(), channels: map[[relay.ChannelIDSize]byte]*channel{},
		out: make(chan []byte, writeQueue)}
	if room.ingress != nil {
		s.http = &exchanges{s: s, h: room.ingress, m: map[[relay.ChannelIDSize]byte]*exchange{}}
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.writer()
	}()
	for {
		// Any frame proves the path; a failed read ended the
		// socket.
		typ, frame, err := live.Read(s.ctx)
		if err != nil {
			s.wg.Wait()
			live.Wait()
			return live.Cause() + live.lastPong()
		}
		kind, id, ok := relay.Header(frame)
		if typ != websocket.MessageBinary || !ok {
			continue
		}
		// An ingress socket carries requests and no channel.
		if s.http != nil {
			if kind == relay.KindHTTP {
				s.http.offer(id, frame)
			}
			continue
		}
		s.mu.Lock()
		c := s.channels[id]
		if kind == relay.KindEnd {
			s.mu.Unlock()
			if c != nil {
				c.end(false)
			}
			continue
		}
		if c == nil {
			if kind != relay.KindClientHello {
				s.mu.Unlock()
				continue
			}
			if len(s.channels) >= s.room.MaxChannels {
				s.mu.Unlock()
				s.control(relay.RejectFrame(id, relay.RejectBusy), relay.EndFrame(id))
				if s.room.diagnostics != nil {
					s.room.diagnostics.failed(s.room.now(), causeBusy, "")
				}
				continue
			}
			c = newChannel(s, id)
			s.channels[id] = c
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				c.run()
			}()
		}
		s.mu.Unlock()
		// The demux never waits on one channel.
		c.offer(frame)
	}
}

// control queues control frames (a reject, an end) without waiting: a
// full queue means the relay does not take the Mac's frames, and the
// socket is dropped. A hostile relay can deny relay service; it cannot
// make the daemon keep frames or goroutines for it.
func (s *socket) control(frames ...[]byte) {
	for _, f := range frames {
		select {
		case s.out <- f:
		case <-s.ctx.Done():
			return
		default:
			fmt.Fprintln(s.room.Log, "relay: the relay does not take frames; dropping the connection")
			s.live.End("the relay did not take frames")
			return
		}
	}
}

// writer is the only goroutine that writes frames to the socket; the
// pings go beside it, and the socket bounds each write.
func (s *socket) writer() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case f := <-s.out:
			if s.room.stall != nil {
				select {
				case <-s.room.stall:
				case <-s.ctx.Done():
					return
				}
			}
			// A failed write ended the socket.
			if s.live.Write(s.ctx, f) != nil {
				return
			}
		case <-s.room.Drain:
			// The frames already queued go out first; then the socket
			// closes normally.
			for {
				select {
				case f := <-s.out:
					if s.live.Write(s.ctx, f) != nil {
						return
					}
					continue
				default:
				}
				break
			}
			s.live.closeNormal("the room was closed", "closed")
			return
		}
	}
}

// channel is one device channel: its relay.Transport over the socket
// and its lifetime. It counts against the room's bound from its client hello
// until run returns, which is after every goroutine of the channel has
// exited.
type channel struct {
	s  *socket
	id [relay.ChannelIDSize]byte
	// in holds the frames the channel has not read: at most
	// inboundFrames and inboundBytes (queued, under qmu).
	in         chan []byte
	qmu        sync.Mutex
	queued     int
	overloaded bool
	// relayEnded is diagnostic evidence only; Recv still returns ErrClosed.
	// It never takes the inbound queue lock or delays cancellation.
	relayEnded atomic.Bool
	// serve is the handshake's and the handler's context: an overload
	// cancels it with relay.ErrOverload while life (the transport) stays,
	// so the handler can still send its close.
	serve     context.Context
	stopServe context.CancelCauseFunc
	// key is the device key, set under s.mu once the handshake finished.
	key []byte
	// life is the channel's lifetime: end cancels it, and every wait of
	// the channel observes it.
	life    context.Context
	cancel  context.CancelFunc
	endOnce sync.Once
}

func newChannel(s *socket, id [relay.ChannelIDSize]byte) *channel {
	life, cancel := context.WithCancel(s.ctx)
	serve, stopServe := context.WithCancelCause(life)
	return &channel{s: s, id: id, in: make(chan []byte, inboundFrames), life: life, cancel: cancel, serve: serve, stopServe: stopServe}
}

// offer queues an inbound frame without waiting. A channel past its
// bounds is overloaded: its handler stops with relay.ErrOverload, and
// its later frames are dropped.
func (c *channel) offer(frame []byte) {
	c.qmu.Lock()
	defer c.qmu.Unlock()
	if c.overloaded || c.life.Err() != nil {
		return
	}
	if len(c.in) == cap(c.in) || c.queued+len(frame) > inboundBytes {
		c.overloaded = true
		c.stopServe(relay.ErrOverload)
		if d := c.s.room.diagnostics; d != nil {
			c.s.mu.Lock()
			fp := "unknown"
			if c.key != nil {
				fp = keyFingerprint(c.key)
			}
			c.s.mu.Unlock()
			d.note(fmt.Sprintf("relay: the channel of device %s sent more than it read; it was ended\n", fp))
		}
		return
	}
	c.queued += len(frame)
	c.in <- frame // only the demux sends, and there is room
}

// Send queues a frame on the socket, waiting for room until ctx, the
// channel or the socket ends.
func (c *channel) Send(ctx context.Context, frame []byte) error {
	select {
	case c.s.out <- frame:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.life.Done():
		return relay.ErrClosed
	}
}

// Recv takes the next queued frame. Once the channel ended, it returns
// the end, never a frame still queued: no frame is delivered after its
// channel ended, whichever case select picks.
func (c *channel) Recv(ctx context.Context) ([]byte, error) {
	if c.life.Err() != nil {
		return nil, relay.ErrClosed
	}
	select {
	case f := <-c.in:
		c.qmu.Lock()
		c.queued -= len(f)
		c.qmu.Unlock()
		if c.life.Err() != nil {
			return nil, relay.ErrClosed
		}
		return f, nil
	case <-c.life.Done():
		return nil, relay.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close ends the channel and tells the relay to close the device socket.
func (c *channel) Close() error {
	c.end(true)
	return nil
}

// DiagnosticError preserves the relay layer that ended. A KindEnd says only
// that the device socket ended; the relay does not send its TLS/WS cause.
func (c *channel) DiagnosticError() error {
	if c.relayEnded.Load() {
		return relay.ErrRelayEnd
	}
	if c.s.ctx.Err() != nil {
		return relay.ErrRelaySocketEnd
	}
	return nil
}

// end cancels the channel's lifetime once; tell sends KindEnd to the
// relay. The channel keeps its slot until run returns.
func (c *channel) end(tell bool) {
	c.endOnce.Do(func() {
		if !tell {
			// Publish before cancel so its observers see the relay evidence.
			// No diagnostic lock may precede cancellation.
			c.relayEnded.Store(true)
		}
		// Cancel unconditionally before waiting for queue cleanup.
		c.cancel()
		// The frames still queued are never delivered (Recv): drop them.
		c.qmu.Lock()
		for drained := false; !drained; {
			select {
			case f := <-c.in:
				c.queued -= len(f)
			default:
				drained = true
			}
		}
		c.qmu.Unlock()
		if tell && c.s.ctx.Err() == nil {
			c.s.control(relay.EndFrame(c.id))
		}
	})
}

// run accepts the channel and serves it; when it returns, every
// goroutine of the channel has exited, and only then is its slot free.
func (c *channel) run() {
	var release func()
	defer func() {
		c.end(true)
		if release != nil {
			release()
		}
		c.s.mu.Lock()
		if c.s.channels[c.id] == c {
			delete(c.s.channels, c.id)
		}
		c.s.mu.Unlock()
	}()
	h := c.s.room.Handler
	var fingerprint string
	var refused bool
	conn, err := relay.Accept(c.serve, c, relay.MacConfig{Key: c.s.room.Key, Protocol: c.s.room.Protocol, Authorize: func(k *ecdh.PublicKey) error {
		fingerprint = keyFingerprint(k.Bytes())
		rel, err := h.AuthorizeRelay(c.serve, k.Bytes())
		refused = err != nil
		if err != nil {
			return err // an error reserved nothing
		}
		release = rel
		return nil
	}})
	if err != nil {
		// Recv can observe the channel's lifetime before the handshake's
		// child context. Preserve a parent deadline in that close race.
		if errors.Is(err, relay.ErrClosed) && errors.Is(c.s.ctx.Err(), context.DeadlineExceeded) {
			err = context.DeadlineExceeded
		}
		if c.s.room.diagnostics != nil {
			c.s.room.diagnostics.failed(c.s.room.now(), handshakeCause(err, refused), fingerprint)
		}
		return
	}
	c.s.mu.Lock()
	c.key = conn.PeerKey().Bytes()
	c.s.mu.Unlock()
	h.ServeChannel(c.serve, conn)
}
