package rc

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/wire"
)

// The native channel:
// one long-lived Noise channel per device key and Mac on either route,
// carrying typed calls, two push streams with acks, and pings.
const (
	// MaxChannels bounds the live channels of both routes.
	MaxChannels = 4
	// ChannelSilence ends a channel with no message from its device for
	// this long; the device pings every 15 s.
	ChannelSilence = 45 * time.Second
	// channelCalls bounds a channel's calls not yet answered.
	channelCalls = relay.MaxInFlight
	// CallTimeout bounds one call; a later answer is 504.
	CallTimeout = relay.MaxDeadline
	// streamWorkers bounds a stream's places: the workers that can still
	// be inside a service read.
	streamWorkers = 4
	// outQueue holds what the writer has not taken yet, and never fills:
	// the open calls' replies, one wake per stream and one pong.
	outQueue = channelCalls + 2 + 1
	// channelCloseTimeout bounds the terminal close write.
	channelCloseTimeout = 10 * time.Second
	// endDeviceWait bounds the wait of a revocation for the close's write.
	endDeviceWait = 2 * time.Second
)

// channel is one live native channel. Its goroutines are the reader
// (ServeChannel's own), the writer, the closer, one per open call and
// one per stream worker; ServeChannel returns after all of them.
type channel struct {
	s    *Server
	conn *relay.Conn
	key  string
	// deviceID is the device that the channel acts for, "" while none; chMu
	// guards it.
	deviceID string
	// pairMu holds one pair call of the channel at a time.
	pairMu sync.Mutex
	// route is relay or direct.
	route string
	// work ends at the terminal close: calls, streams and the writer stop.
	// sendCtx ends after the close, or at its deadline: it bounds the one
	// message in transmission.
	work     context.Context
	stopWork context.CancelFunc
	sendCtx  context.Context
	stopSend context.CancelFunc
	once     sync.Once
	code     relay.CloseCode
	wg       sync.WaitGroup
	// closed closes when the terminal close was written, or could not be.
	closed chan struct{}

	mu sync.Mutex
	// pairing: the key was no device's when the channel began, and no
	// pair call paired it yet. Only the reader changes it.
	pairing bool
	last    uint64 // the last call id
	open    int    // calls not yet answered
	// part closes when the newest files.push ended.
	part    chan struct{}
	lastIn  time.Time
	silence *time.Timer
	// gone is a fixed end class for diagnostics; empty when the Mac ended it.
	gone    string
	ping    uint64
	ponging bool // a pong is queued
	streams map[relay.Stream]*stream
	// out is the writer's queue.
	out chan outgoing
}

// outgoing is one message for the writer: a reply as it is, of an
// admitted call (call: its place is free once the writer takes it) or
// with done when its send ended (sent: the whole reply went out); a
// wake for a stream's next event; or a pong.
type outgoing struct {
	reply  []byte
	call   bool
	done   func(sent bool)
	stream relay.Stream
	pong   bool
}

// stream is one subscription's state. gen names the current sub (the
// count of sub and unsub messages read). seq counts the stream's events
// on the channel; unacked is the one event in flight (0: none). next is
// the current sub's event the writer has not taken. workers counts the
// places held (streamWorkers). woken: a wake for next is in the writer's
// queue.
type stream struct {
	gen     uint64
	cancel  context.CancelFunc
	workers int
	next    *relay.Event
	woken   bool
	seq     uint64
	unacked uint64
	acked   chan struct{}
}

// A worker is one sub's stream worker: its sub, its ack signal, and
// whether it holds one of the stream's places (c.mu guards held).
type worker struct {
	gen   uint64
	acked <-chan struct{}
	held  bool
}

// ServeChannel serves one native channel of either route until it ends
// (relay.Handler; the direct route calls it too).
func (s *Server) ServeChannel(life context.Context, conn *relay.Conn) {
	s.loggedChannel(life, conn, "relay")
}

// serveChannel is ServeChannel; it returns how the channel ended.
func (s *Server) serveChannel(life context.Context, conn *relay.Conn, route string) (ended string) {
	base := context.WithoutCancel(life)
	c := &channel{s: s, conn: conn, key: hex.EncodeToString(conn.PeerKey().Bytes()), route: route, out: make(chan outgoing, outQueue), closed: make(chan struct{}),
		streams: map[relay.Stream]*stream{relay.StreamStatus: {}, relay.StreamConversation: {}}}
	c.work, c.stopWork = context.WithCancel(base)
	c.sendCtx, c.stopSend = context.WithCancel(base)
	c.wg.Add(1)
	go c.closer()
	stop := context.AfterFunc(life, func() {
		// The connector stops an overloaded channel; any other
		// end of life is the daemon's stop.
		if errors.Is(context.Cause(life), relay.ErrOverload) {
			c.end(relay.CloseLimit)
			return
		}
		c.end(relay.CloseShutdown)
	})
	defer func() {
		stop()
		c.end(relay.CloseNormal)
		c.wg.Wait()
		c.stopSend()
		c.mu.Lock()
		ended = c.gone
		c.mu.Unlock()
		if ended == "" {
			ended = fmt.Sprintf("local_close code=%d", c.code)
			if c.code == relay.CloseShutdown {
				cause := conn.DiagnosticEndCause()
				if cause == "relay_channel_end" || cause == "relay_socket_end" {
					ended = cause + " code=4"
				}
			}
			if c.code == relay.CloseLimit && errors.Is(context.Cause(life), relay.ErrOverload) {
				ended = "inbound_overload code=2"
			}
		}
	}()
	peer, err := c.peer(c.work)
	if err != nil {
		return // close 3 for a key that may do nothing; else the check failed
	}
	if peer.Device == nil {
		c.pairing = true
	} else {
		c.deviceID = peer.Device.ID
	}
	if !s.register(c) {
		c.end(relay.CloseLimit)
		return
	}
	defer s.unregister(c)
	c.mu.Lock()
	c.lastIn = time.Now()
	c.silence = time.AfterFunc(s.silence, c.silenceCheck)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.silence.Stop()
		c.mu.Unlock()
	}()
	c.wg.Add(1)
	go c.writer()
	c.read(base)
	return
}

// register admits c: it replaces a channel of its key, or takes a free
// place of MaxChannels.
func (s *Server) register(c *channel) bool {
	s.chMu.Lock()
	old := s.channels[c.key]
	if old == nil && len(s.channels) >= MaxChannels {
		s.chMu.Unlock()
		return false
	}
	s.channels[c.key] = c
	s.seen.opened(c.key, c.route, time.Now())
	s.chMu.Unlock()
	if old != nil {
		old.end(relay.CloseNormal)
	}
	return true
}

func (s *Server) unregister(c *channel) {
	s.chMu.Lock()
	defer s.chMu.Unlock()
	if s.channels[c.key] == c {
		delete(s.channels, c.key)
		s.seen.ended(c.key, time.Now())
	}
}

// EndDevice ends the live channel that acts for the device id with close 3
// (it was revoked) and waits until its last frame is on its way, at most
// endDeviceWait. The choice of the channel and its end are one step: a key
// that pairs again acts for another device, whose channel stays.
func (s *Server) EndDevice(id string) {
	var c *channel
	s.chMu.Lock()
	for _, o := range s.channels {
		if o.deviceID == id {
			c = o
			c.end(relay.CloseRevoked)
		}
	}
	s.chMu.Unlock()
	if c == nil {
		return
	}
	t := time.NewTimer(endDeviceWait)
	defer t.Stop()
	select {
	case <-c.closed:
	case <-t.C:
	}
}

// channelRoom says whether a channel of key could be registered now: a
// hint for the handshake, which register decides again.
func (s *Server) channelRoom(key string) bool {
	s.chMu.Lock()
	defer s.chMu.Unlock()
	return s.channels[key] != nil || len(s.channels) < MaxChannels
}

// end is the channel's terminal operation: the first code wins, and the
// work stops; the closer then writes the close.
func (c *channel) end(code relay.CloseCode) {
	c.once.Do(func() {
		c.code = code
		c.stopWork()
	})
}

// closer writes the close once the work ended, within the close
// timeout, at whose deadline a message in transmission is cut. The
// close ends the transport, which ends the reader.
func (c *channel) closer() {
	defer c.wg.Done()
	defer close(c.closed)
	<-c.work.Done()
	ctx, cancel := context.WithTimeout(c.sendCtx, channelCloseTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, c.stopSend)
	defer stop()
	c.conn.Close(ctx, c.code)
}

func (c *channel) silenceCheck() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.work.Err() != nil {
		return
	}
	quiet := time.Since(c.lastIn)
	if quiet >= c.s.silence {
		c.gone = "device_silence"
		c.end(relay.CloseNormal)
		return
	}
	c.silence.Reset(c.s.silence - quiet)
}

// read takes the device's messages until the channel ends. It never
// waits on work, so a relay socket's demux is never held by it.
func (c *channel) read(ctx context.Context) {
	for {
		msg, err := c.conn.Recv(ctx)
		if err != nil {
			cause := c.conn.DiagnosticEndCause()
			// Conn.fail can cancel the connector's handler while closing its
			// transport. Keep the sticky integrity/peer evidence in that race;
			// an ordinary ErrClosed after our own close is not new evidence.
			peerEvidence := cause == "noise_auth" || cause == "sequence" || cause == "protocol" || cause == "size_limit" || cause == "peer_close"
			c.mu.Lock()
			if c.gone == "" && (c.work.Err() == nil || peerEvidence) {
				var closed *relay.CloseError
				c.gone = cause
				if errors.As(err, &closed) {
					c.gone = fmt.Sprintf("peer_close code=%d", closed.Code)
				}
			}
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		c.lastIn = time.Now()
		c.mu.Unlock()
		if c.work.Err() != nil {
			return // a message after the end is never dispatched
		}
		v, err := relay.DecodeChannelFromDevice(msg)
		if err != nil {
			c.end(relay.CloseProtocol)
			return
		}
		var code relay.CloseCode
		ok := true
		c.mu.Lock()
		pairing := c.pairing
		c.mu.Unlock()
		switch m := v.(type) {
		case relay.Call:
			if pairing {
				code, ok = c.pairFirst(m)
			} else {
				code, ok = c.call(m)
			}
		case relay.Sub:
			code, ok = c.subscribe(m)
		case relay.Unsub:
			c.unsubscribe(m.Stream)
		case relay.Ack:
			code, ok = c.ack(m)
		case relay.Ping:
			c.mu.Lock()
			c.ping = m.N
			queue := !c.ponging
			c.ponging = true
			c.mu.Unlock()
			if queue {
				c.enqueue(outgoing{pong: true})
			}
		}
		if !ok {
			c.end(code)
			return
		}
	}
}

// peer checks what the channel's key may do now.
func (c *channel) peer(ctx context.Context) (service.RelayPeer, error) {
	peer, err := c.s.owner.RelayPeer(ctx, c.key)
	if errors.Is(err, service.ErrDeviceUnknown) {
		c.end(relay.CloseRevoked)
	}
	return peer, err
}

// device checks the channel's key again.
func (c *channel) device(ctx context.Context) (service.Device, error) {
	peer, err := c.peer(ctx)
	if err == nil && peer.Device == nil {
		err = service.ErrDeviceUnknown
		c.end(relay.CloseRevoked)
	}
	if err != nil {
		return service.Device{}, err
	}
	return *peer.Device, nil
}

// enqueue gives o to the writer. The queue never fills (outQueue), so
// the reader is never held by it.
func (c *channel) enqueue(o outgoing) {
	select {
	case c.out <- o:
	case <-c.work.Done():
	}
}

// writer is the one sender of replies, events and pongs.
func (c *channel) writer() {
	defer c.wg.Done()
	for {
		var o outgoing
		select {
		case <-c.work.Done():
			return
		case o = <-c.out:
		}
		if o.reply != nil {
			// The call's place is free before the first byte of its reply
			// is written: a device that read the reply may send another
			// call.
			if o.call {
				c.answered()
			}
			err := c.conn.Send(c.sendCtx, o.reply)
			if c.s.replySent != nil {
				c.s.replySent()
			}
			if o.done != nil {
				o.done(err == nil)
			}
			if err != nil {
				return
			}
			continue
		}
		// A pong of a channel that pairs needs only a key that may pair.
		c.mu.Lock()
		pairing := o.pong && c.pairing
		if !o.pong && c.streams[o.stream].next == nil {
			// The event was dropped by a newer sub or an unsub; a later
			// one wakes the writer again.
			c.streams[o.stream].woken = false
			c.mu.Unlock()
			continue
		}
		c.mu.Unlock()
		check := func() error { _, err := c.device(c.work); return err }
		if pairing {
			check = func() error { _, err := c.peer(c.work); return err }
		}
		if err := check(); err != nil {
			c.end(relay.CloseNormal) // after close 3 for a revoked key; else the check failed
			return
		}
		var b []byte
		c.mu.Lock()
		if o.pong {
			b, _ = relay.Pong{N: c.ping}.Encode()
			c.ponging = false
		} else {
			st := c.streams[o.stream]
			st.woken = false
			if ev := st.next; ev != nil {
				st.next = nil
				st.seq++
				ev.Seq, ev.Sub, st.unacked = st.seq, st.gen, st.seq
				b, _ = ev.Encode() // emit checked that it encodes
			}
		}
		c.mu.Unlock()
		if b != nil && c.conn.Send(c.sendCtx, b) != nil {
			return
		}
	}
}

// call admits one call: ids strictly increase (else close 1), and at most
// channelCalls are open (else close 2).
func (c *channel) call(m relay.Call) (relay.CloseCode, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m.ID <= c.last {
		return relay.CloseProtocol, false
	}
	c.last = m.ID
	if c.open >= channelCalls {
		return relay.CloseLimit, false
	}
	c.open++
	// Calls run side by side, but a file's parts in their order: one that
	// passed the part before it would have to come again.
	var before, now chan struct{}
	if m.Op == "files.push" {
		before, now = c.part, make(chan struct{})
		c.part = now
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		if now != nil {
			defer close(now)
		}
		if before != nil {
			select {
			case <-before:
			case <-c.work.Done():
			}
		}
		c.answer(m)
	}()
	return 0, true
}

// answered frees a call's place once the writer takes its reply, or the
// call ends without one.
func (c *channel) answered() {
	c.mu.Lock()
	c.open--
	c.mu.Unlock()
}

// answer runs one call and queues its reply once.
func (c *channel) answer(m relay.Call) {
	ctx, cancel := context.WithTimeout(c.work, c.s.callTimeout)
	defer cancel()
	if status, body, other := otherBuild(c.conn.PeerWire()); other {
		// Before the key's check and any read.
		b, _ := replyFrame(ctx, m.ID, status, body)
		c.enqueue(outgoing{reply: b, call: true})
		return
	}
	if m.Op == "pair" {
		c.pair(ctx, m)
		return
	}
	var status int
	var body []byte
	d, err := c.device(ctx)
	switch {
	case errors.Is(err, service.ErrDeviceUnknown):
		c.answered()
		return
	case err != nil:
		status, body = errorReply(errorStatus(err))
	default:
		select {
		case c.s.slots <- struct{}{}:
			status, body = c.s.op(ctx, d, m.Op, m.Args)
			<-c.s.slots
		default:
			status, body = errorReply(http.StatusServiceUnavailable, "Too many requests at once. Try again.")
		}
	}
	b, _ := replyFrame(ctx, m.ID, status, body)
	c.enqueue(outgoing{reply: b, call: true})
}

// replyFrame encodes a call's reply and returns it with the status it
// carries: 504 after the call's deadline, and 500, never cut, for a reply
// that does not fit.
func replyFrame(ctx context.Context, id uint64, status int, body []byte) ([]byte, int) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		status, body = errorReply(http.StatusGatewayTimeout, "The Mac did not answer in time.")
	}
	b, err := relay.Reply{ID: id, Status: status, Body: body}.Encode()
	if err != nil {
		status = http.StatusInternalServerError
		b, _ = relay.Reply{ID: id, Status: status, Body: tooLarge()}.Encode()
	}
	return b, status
}

// pairArgs are a pair call's: the one-time code and the device's own
// name.
type pairArgs struct {
	Code string `json:"code"`
	Name string `json:"name,omitempty"`
}

// pairFirst is the first call of a channel that pairs, run by the
// reader itself.
func (c *channel) pairFirst(m relay.Call) (relay.CloseCode, bool) {
	if m.ID <= c.last {
		return relay.CloseProtocol, false
	}
	c.last = m.ID
	if m.Op != "pair" {
		return relay.CloseRevoked, false
	}
	ctx, cancel := context.WithTimeout(c.work, c.s.callTimeout)
	defer cancel()
	status, body, other := otherBuild(c.conn.PeerWire())
	if !other {
		status, body = c.pairOp(ctx, m.Args)
	}
	b, status := replyFrame(ctx, m.ID, status, body)
	sent := make(chan bool, 1)
	c.enqueue(outgoing{reply: b, done: func(ok bool) { sent <- ok }})
	wait := time.NewTimer(channelCloseTimeout)
	defer wait.Stop()
	select {
	case ok := <-sent:
		if ok && status == http.StatusOK {
			c.mu.Lock()
			c.pairing = false
			c.mu.Unlock()
			return 0, true
		}
	case <-c.work.Done():
	case <-wait.C:
	}
	return relay.CloseNormal, false
}

// pair is a pair call on a device's channel: the phone pairs again, and the
// channel is the new device's.
func (c *channel) pair(ctx context.Context, m relay.Call) {
	if _, err := c.peer(ctx); errors.Is(err, service.ErrDeviceUnknown) {
		c.answered()
		return
	}
	status, body := c.pairOp(ctx, m.Args)
	b, _ := replyFrame(ctx, m.ID, status, body)
	c.enqueue(outgoing{reply: b, call: true})
}

// actsFor makes the channel act for the device id, "" for none, and returns
// the device before.
func (c *channel) actsFor(id string) (before string) {
	c.s.chMu.Lock()
	defer c.s.chMu.Unlock()
	before, c.deviceID = c.deviceID, id
	return before
}

// pairOp runs a pair call for the channel's key. The relay identity comes
// before the code is spent: a failure there spends nothing. The channel acts
// for no device while the ledger decides, so the end of the key's earlier
// device never ends the channel of its new one.
func (c *channel) pairOp(ctx context.Context, args []byte) (int, []byte) {
	var in pairArgs
	if !decodeArgs(args, &in) {
		return badArgs("a code")
	}
	select {
	case c.s.slots <- struct{}{}:
		defer func() { <-c.s.slots }()
	default:
		return errorReply(http.StatusServiceUnavailable, "Too many requests at once. Try again.")
	}
	at, err := c.s.owner.PhoneRelay(ctx)
	if err != nil {
		return errorReply(errorStatus(err))
	}
	c.pairMu.Lock()
	defer c.pairMu.Unlock()
	before := c.actsFor("")
	d, err := c.s.owner.Pair(ctx, service.PairRequest{Code: in.Code, Key: c.key, Name: in.Name})
	if err != nil {
		c.actsFor(before)
	} else {
		c.actsFor(d.ID)
	}
	if errors.Is(err, service.ErrDeviceUnknown) {
		return errorReply(http.StatusUnauthorized, "The code is not valid or has expired. Make a new one on the Mac.")
	}
	if err != nil {
		return errorReply(errorStatus(err))
	}
	return http.StatusOK, encodeBody(paired{Device: d.Name, RelayKeyFingerprint: d.RelayKeyFingerprint, Relay: at})
}

// subscribe starts the stream's worker for m, after the current one is
// told to stop.
func (c *channel) subscribe(m relay.Sub) (relay.CloseCode, bool) {
	st := c.streams[m.Stream]
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pairing {
		return relay.CloseRevoked, false // only a device subscribes
	}
	if st.workers >= streamWorkers {
		return relay.CloseLimit, false
	}
	if st.cancel != nil {
		st.cancel()
	}
	st.gen++
	st.next = nil
	st.unacked = 0
	st.acked = make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(c.work)
	st.cancel = cancel
	st.workers++
	w := &worker{gen: st.gen, acked: st.acked, held: true}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer cancel()
		if m.Stream == relay.StreamStatus {
			c.followStatus(ctx, w, m)
		} else {
			c.followConversation(ctx, w, m)
		}
		if c.s.workerDone != nil {
			c.s.workerDone()
		}
		c.mu.Lock()
		if w.held {
			w.held = false
			st.workers--
		}
		c.mu.Unlock()
	}()
	return 0, true
}

func (c *channel) unsubscribe(k relay.Stream) {
	st := c.streams[k]
	c.mu.Lock()
	defer c.mu.Unlock()
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.gen++
	st.next = nil
	st.unacked = 0
}

// ack frees the stream's window when it names the event in flight. An
// older seq is ignored (an event of an earlier sub); one never sent ends
// the channel with close 1.
func (c *channel) ack(m relay.Ack) (relay.CloseCode, bool) {
	st := c.streams[m.Stream]
	c.mu.Lock()
	defer c.mu.Unlock()
	if m.Seq > st.seq {
		return relay.CloseProtocol, false
	}
	if m.Seq == st.unacked {
		st.unacked = 0
		select {
		case st.acked <- struct{}{}:
		default:
		}
	}
	return 0, true
}

// emit makes ev the stream's next event of w's sub and wakes the writer,
// then waits for its ack (window 1). While it waits, w holds no place.
// It reports whether a 200 event was acked while w's sub is still
// current; then w holds its place again. An error event ends the worker,
// and the device subscribes again. A newer sub cancels ctx and drops the
// event if the writer has not taken it.
func (c *channel) emit(ctx context.Context, w *worker, ev relay.Event) bool {
	// Never cut: an event that does not encode or fit is an error event.
	probe := ev
	probe.Seq, probe.Sub = 1, w.gen
	if _, err := probe.Encode(); err != nil {
		ev.Status, ev.Cursor, ev.Body = http.StatusInternalServerError, "", tooLarge()
	}
	c.mu.Lock()
	st := c.streams[ev.Stream]
	if st.gen != w.gen || ctx.Err() != nil {
		c.mu.Unlock()
		return false
	}
	st.next = &ev
	wake := !st.woken
	st.woken = true
	w.held = false
	st.workers--
	c.mu.Unlock()
	if wake {
		c.enqueue(outgoing{stream: ev.Stream})
	}
	select {
	case <-ctx.Done():
		return false
	case <-w.acked:
	}
	if ev.Status != http.StatusOK {
		return false
	}
	// Only the current sub takes a place again: when its sub was read,
	// the places held were at most streamWorkers with w's, and none is
	// taken since but w's own.
	c.mu.Lock()
	defer c.mu.Unlock()
	if st.gen != w.gen || ctx.Err() != nil {
		return false
	}
	w.held = true
	st.workers++
	return true
}

// otherBuild is the refusal of every call and stream of a device of
// another wire version, from the version its confirmation named (0: an
// app before the version).
func otherBuild(device int) (int, []byte, bool) {
	switch {
	case device == wire.Version:
		return 0, nil, false
	case device < wire.Version:
		status, body := errorReply(http.StatusUpgradeRequired, "Update the app: this Mac runs a newer Cuejack.")
		return status, body, true
	}
	status, body := errorReply(http.StatusUpgradeRequired, "This Mac needs a newer Cuejack: update Cuejack on this Mac.")
	return status, body, true
}

// refuseOtherBuild answers a stream's sub of a device of another wire
// version with the refusal's event, and says so.
func (c *channel) refuseOtherBuild(ctx context.Context, w *worker, k relay.Stream) bool {
	status, body, other := otherBuild(c.conn.PeerWire())
	if other {
		c.emit(ctx, w, relay.Event{Stream: k, Status: status, Epoch: c.s.epoch, Answer: true, Body: body})
	}
	return other
}

// fail sends a stream's error event (the first answers the sub), for an
// error that is not the end of the worker's own context.
func (c *channel) fail(ctx context.Context, w *worker, k relay.Stream, first bool, err error) {
	if ctx.Err() != nil {
		return
	}
	status, body := errorReply(errorStatus(err))
	c.emit(ctx, w, relay.Event{Stream: k, Status: status, Epoch: c.s.epoch, Answer: first, Body: body})
}

// A conversationAnswer is the body of the event that answers a
// conversation sub: the conversation, and the machine's advertised
// routes.
type conversationAnswer struct {
	service.Conversation
	Routes []string `json:"routes,omitempty"`
}

// followStatus is the status stream, read with today's long poll after
// the last event's ack.
func (c *channel) followStatus(ctx context.Context, w *worker, sub relay.Sub) {
	if c.refuseOtherBuild(ctx, w, relay.StreamStatus) {
		return
	}
	reset := sub.Epoch != c.s.epoch
	rev := ""
	for first := true; ; first = false {
		// The view's cursor is the delivery cursor: a
		// new now line or activity minute is delivered without a ledger
		// change, and a sub at the current cursor gets no body.
		in := service.StatusRequest{Delivery: true}
		if !first {
			in.Since, in.Wait = rev, MaxWait
		}
		st, err := c.s.owner.Status(ctx, in)
		if err != nil {
			c.fail(ctx, w, relay.StreamStatus, first, err)
			return
		}
		cursor := service.DeliveryCursor(st)
		if !first && cursor == rev {
			continue
		}
		d, err := c.device(ctx)
		if err != nil {
			c.fail(ctx, w, relay.StreamStatus, first, err)
			return
		}
		ev := relay.Event{Stream: relay.StreamStatus, Status: http.StatusOK, Epoch: c.s.epoch, Cursor: cursor, Reset: first && reset, Answer: first}
		if !first || reset || sub.Cursor != cursor {
			var routes []string
			if first {
				routes = c.s.advertised
			}
			ev.Body = encodeBody(c.s.view(d, st, routes, relay.MaxMessage-eventHeader(ev)))
		}
		if !c.emit(ctx, w, ev) {
			return
		}
		rev = cursor
	}
}

// followConversation is one agent's conversation stream.
func (c *channel) followConversation(ctx context.Context, w *worker, sub relay.Sub) {
	if c.refuseOtherBuild(ctx, w, relay.StreamConversation) {
		return
	}
	reset := sub.Epoch != c.s.epoch || sub.Cursor == ""
	in := service.ConversationRequest{Handle: sub.Handle, Epoch: c.s.epoch}
	if !reset {
		in.After = sub.Cursor
	}
	for first := true; ; first = false {
		cv, err := c.s.owner.Conversation(ctx, in)
		if err != nil {
			c.fail(ctx, w, relay.StreamConversation, first, err)
			return
		}
		if !first && len(cv.Items) == 0 && !cv.Reset && cv.After == in.After {
			continue
		}
		if _, err := c.device(ctx); err != nil {
			c.fail(ctx, w, relay.StreamConversation, first, err)
			return
		}
		ev := relay.Event{Stream: relay.StreamConversation, Status: http.StatusOK, Epoch: c.s.epoch, Cursor: cv.After,
			Reset: (first && reset) || cv.Reset, Answer: first}
		if first {
			ev.Body = encodeBody(conversationAnswer{cv, c.s.advertised})
		} else {
			ev.Body = encodeBody(cv)
		}
		if !c.emit(ctx, w, ev) || cv.After == "" {
			return
		}
		in = service.ConversationRequest{Handle: sub.Handle, Epoch: c.s.epoch, After: cv.After, Wait: service.MaxConversationWait}
	}
}

// Channel call arguments: each op's fields, with the id or handle of
// what it acts on.
type (
	idArgs struct {
		ID string `json:"id"`
	}
	handleArgs struct {
		Handle string `json:"handle"`
	}
	cancelArgs struct {
		ID string `json:"id"`
		cancelRequest
	}
	// acceptArgs: the attempt id is a pointer, so an absent or null one
	// is told from a parent's explicit empty attempt id.
	acceptArgs struct {
		ID         string  `json:"id"`
		AttemptID  *string `json:"attemptId"`
		Generation *int64  `json:"generation"`
	}
	decideArgs struct {
		ID string `json:"id"`
		decideRequest
	}
	answerArgs struct {
		ID string `json:"id"`
		answerRequest
	}
	inputArgs struct {
		Handle string `json:"handle"`
		inputRequest
	}
	// filePart is one part of a file, in base64.
	filePart struct {
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
		Offset int64  `json:"offset"`
		Data   []byte `json:"data"`
	}
	stopArgs struct {
		Handle string `json:"handle"`
		stopRequest
	}
	conversationArgs struct {
		Handle string `json:"handle"`
		Before string `json:"before,omitempty"`
	}
	inputsArgs struct {
		Handle string   `json:"handle"`
		Keys   []string `json:"keys,omitempty"`
	}
	itemArgs struct {
		Handle string `json:"handle"`
		ID     string `json:"id"`
	}
	imageArgs struct {
		Handle string `json:"handle"`
		Ref    string `json:"ref"`
		Size   string `json:"size"`
	}
	relayKeyArgs struct {
		Key string `json:"key"`
	}
	promptArgs struct {
		Handle   string                `json:"handle"`
		PromptID string                `json:"promptId"`
		Choice   *harness.PromptChoice `json:"choice"`
	}
)

// op runs one call for device d through rc.Owner.
func (s *Server) op(ctx context.Context, d service.Device, op string, args []byte) (int, []byte) {
	var v any
	var err error
	switch op {
	case "status.read":
		if !decodeArgs(args, &struct{}{}) {
			return badArgs("no fields")
		}
		var st service.Status
		if st, err = s.owner.Status(ctx, service.StatusRequest{}); err == nil {
			v = s.view(d, st, nil, relay.MaxMessage-replyHeader)
		}
	case "task.read":
		var in idArgs
		if !decodeArgs(args, &in) {
			return badArgs("an id")
		}
		var t service.TaskDetail
		if t, err = s.owner.Task(ctx, in.ID); err == nil {
			tv := taskView(t.Task, t.Activity)
			tv.DeletedActivity = t.DeletedActivity
			page := ownerview.PageOf(s.plugins, t)
			tv.Page = &page
			if t.Page != nil {
				tv.Executor = t.Page.Executor
			}
			if t.Report == nil {
				tv.AskedAt = t.AskedAt
			}
			if tv.Now, err = s.owner.TaskNow(ctx, in.ID); err == nil {
				v = tv
			}
		}
	case "task.cancel":
		var in cancelArgs
		if !decodeArgs(args, &in) {
			return badArgs("the attemptId and generation the page shows")
		}
		if in.Generation == nil {
			return errorReply(http.StatusBadRequest, "A cancel names the task's attemptId and generation.")
		}
		var t service.Task
		if t, err = s.owner.Cancel(ctx, d.ID, in.ID, in.AttemptID, *in.Generation); err == nil {
			v = taskView(t, nil)
		}
	case "task.accept":
		var in acceptArgs
		if !decodeArgs(args, &in) || !uniqueFields(args) {
			return badArgs("the attemptId and generation the page shows, each once")
		}
		if in.AttemptID == nil || in.Generation == nil {
			return errorReply(http.StatusBadRequest, "An accept names the task's attemptId and generation.")
		}
		var t service.Task
		if t, err = s.owner.Accept(ctx, in.ID, *in.AttemptID, *in.Generation); err == nil {
			v = taskView(t, nil)
		}
	case "approval.read":
		var in idArgs
		if !decodeArgs(args, &in) {
			return badArgs("an id")
		}
		v, err = s.owner.Approval(ctx, in.ID)
	case "approval.decide":
		var in decideArgs
		if !decodeArgs(args, &in) {
			return badArgs("an option")
		}
		v, err = s.owner.Decide(ctx, d.ID, in.ID, in.Option)
	case "question.read":
		var in idArgs
		if !decodeArgs(args, &in) {
			return badArgs("an id")
		}
		var q service.Question
		q, err = s.owner.Question(ctx, in.ID)
		v = fitQuestion(q)
	case "question.answer":
		var in answerArgs
		if !decodeArgs(args, &in) {
			return badArgs("inputs, content or decline")
		}
		var q service.Question
		q, err = s.owner.Answer(ctx, d.ID, in.ID, service.AnswerRequest{Content: in.Content, Inputs: in.Inputs, Decline: in.Decline})
		v = fitQuestion(q)
	case "agent.input":
		var in inputArgs
		if !decodeArgs(args, &in) {
			return badArgs("text and key")
		}
		v, err = s.owner.Input(ctx, d.ID, service.InputRequest{To: in.Handle, Text: in.Text, Key: in.Key, Timing: in.Timing, TurnID: in.TurnID, Files: in.Files})
	case "files.have":
		var in federation.FilesHave
		if !decodeArgs(args, &in) {
			return badArgs("files, each with its sha256 and size")
		}
		v, err = s.owner.FilesHave(ctx, d.ID, in)
	case "files.push":
		var in filePart
		if !decodeArgs(args, &in) {
			return badArgs("a file's sha256 and size, an offset and data")
		}
		v, err = s.owner.FilesPush(ctx, d.ID, federation.FileRef{SHA256: in.SHA256, Size: in.Size}, in.Offset, in.Data)
	case "agent.stop":
		var in stopArgs
		if !decodeArgs(args, &in) {
			return badArgs("turnId and key")
		}
		v, err = s.owner.Stop(ctx, d.ID, in.Handle, in.TurnID, in.Key)
	case "agent.inputs":
		var in inputsArgs
		if !decodeArgs(args, &in) {
			return badArgs("a handle")
		}
		v, err = s.owner.Inputs(ctx, service.InputsRequest{Handle: in.Handle, Keys: in.Keys, Epoch: s.epoch})
	case "conversation.read":
		var in conversationArgs
		if !decodeArgs(args, &in) {
			return badArgs("a handle")
		}
		v, err = s.owner.Conversation(ctx, service.ConversationRequest{Handle: in.Handle, Before: in.Before, Epoch: s.epoch})
	case "conversation.item":
		var in itemArgs
		if !decodeArgs(args, &in) {
			return badArgs("a handle and an id")
		}
		v, err = s.owner.ConversationItem(ctx, in.Handle, in.ID)
	case "conversation.image":
		var in imageArgs
		if !decodeArgs(args, &in) {
			return badArgs("a handle, a ref and a size")
		}
		edge, ok := imageSizes[in.Size]
		if !ok {
			return errorReply(http.StatusBadRequest, "The size is thumb, large or full.")
		}
		v, err = s.owner.ConversationImage(ctx, service.ConversationImageRequest{Handle: in.Handle, Ref: in.Ref, Longest: edge, MaxBytes: imageBytes})
	case "prompt.answer":
		var in promptArgs
		if !decodeArgs(args, &in) || in.Choice == nil {
			return badArgs("a handle, a promptId and a choice")
		}
		v, err = s.owner.AnswerPrompt(ctx, d.ID, service.PromptAnswerRequest{Handle: in.Handle, PromptID: in.PromptID, Choice: *in.Choice})
	case "relay.key":
		var in relayKeyArgs
		if !decodeArgs(args, &in) {
			return badArgs("a key")
		}
		var reg service.RelayKeyRegistration
		if reg, err = s.owner.RegisterRelayKey(ctx, d.ID, in.Key); err == nil {
			if reg.Relay, err = s.owner.PhoneRelay(ctx); err == nil {
				v = reg
			}
		}
	case "settings.get":
		if !decodeArgs(args, &struct{}{}) {
			return badArgs("no fields")
		}
		v, err = s.owner.Settings(ctx)
	case "settings.update":
		var in service.SettingsPatch
		if !decodeArgs(args, &in) {
			return badArgs("the revision and settings to change")
		}
		v, err = s.owner.UpdateSettings(ctx, in)
	case "push.register":
		// The device is the channel key's own: args name none.
		var in service.PushRegistration
		if !decodeArgs(args, &in) {
			return badArgs("a token, an environment and seq")
		}
		v, err = s.owner.RegisterPush(ctx, d.ID, in)
	case "push.unregister":
		var in service.PushUnregistration
		if !decodeArgs(args, &in) {
			return badArgs("seq")
		}
		v, err = s.owner.UnregisterPush(ctx, d.ID, in)
	case "push.activity":
		var in service.PushActivityRegistration
		if !decodeArgs(args, &in) {
			return badArgs("an activity, a token, an environment and seq")
		}
		v, err = s.owner.RegisterActivity(ctx, d.ID, in)
	case "push.activityEnd":
		var in service.PushActivityEnd
		if !decodeArgs(args, &in) {
			return badArgs("an activity and seq")
		}
		v, err = s.owner.EndActivity(ctx, d.ID, in)
	case "push.state":
		if !decodeArgs(args, &struct{}{}) {
			return badArgs("no fields")
		}
		v, err = s.owner.PushState(ctx, d.ID)
	case "phone.connections":
		// The device is the channel key's own here too.
		var in service.PhoneConnections
		if !decodeArgs(args, &in) {
			return badArgs("connections, each a record")
		}
		v, err = struct{}{}, s.owner.KeepPhoneConnections(ctx, d.ID, in)
	case "relay.room":
		if !decodeArgs(args, &struct{}{}) {
			return badArgs("no fields")
		}
		var at *service.PhoneRelay
		if at, err = s.owner.PhoneRelay(ctx); err == nil && at == nil {
			return errorReply(http.StatusNotFound, "The Mac hosts no room at a relay.")
		}
		v = relayAnswer{at}
	default:
		if status, body, ok := s.usageOp(ctx, op, args); ok {
			return status, body
		}
		if status, body, ok := s.limitsOp(ctx, op, args); ok {
			return status, body
		}
		if status, body, ok := s.tableOp(ctx, op, args); ok {
			return status, body
		}
		if status, body, ok := s.connectionOp(ctx, op, args); ok {
			return status, body
		}
		return errorReply(http.StatusNotFound, "This operation does not exist.")
	}
	if err != nil {
		status, message := errorStatus(err)
		// A refused answer also names its field, by position.
		var e *service.Error
		if errors.As(err, &e) && e.Field != nil {
			return status, encodeBody(map[string]any{"error": message, "field": e.Field})
		}
		// The phone then sends the files again, and the same input.
		if errors.Is(err, service.ErrFilesMissing) {
			return status, encodeBody(map[string]any{"error": message, "reason": federation.ReasonFilesMissing})
		}
		return errorReply(status, message)
	}
	return http.StatusOK, encodeBody(v)
}

// Image sizes a device asks for: the longest edge in pixels.
// imageBytes is what an image may take so that its answer, base64 in JSON
// with its envelope, fits one relay message.
var imageSizes = map[string]int{"thumb": 512, "large": 1024, "full": 2048}

const imageBytes = (relay.MaxMessage - 1024) / 4 * 3

// decodeArgs reads a call's args: one object with only v's fields and
// nothing after it; no args is an empty object.
func decodeArgs(args []byte, v any) bool {
	if len(args) == 0 {
		args = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(&struct{}{}) == io.EOF
}

// uniqueFields reports whether args, one JSON object, names each field
// once, compared as the decoder matches names (case-insensitively): a
// repeated field would let one value pass the check and another act.
func uniqueFields(args []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(args))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		k, ok := t.(string)
		k = strings.ToLower(k)
		if err != nil || !ok || seen[k] {
			return false
		}
		seen[k] = true
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return false
		}
	}
	return true
}

func badArgs(what string) (int, []byte) {
	return errorReply(http.StatusBadRequest, "The body must be one JSON object with "+what+".")
}

func errorReply(status int, message string) (int, []byte) {
	return status, encodeBody(map[string]string{"error": message})
}

// fitQuestion leaves out what the owner's view adds to a question when the
// reply would pass the channel's bound: without controls it is still read,
// and answered elsewhere.
func fitQuestion(q service.Question) service.Question {
	fits := func() bool { return len(encodeBody(q)) <= relay.MaxMessage-replyHeader }
	if !fits() {
		q.Controls = nil
	}
	if !fits() {
		q.Answered = nil
	}
	return q
}

func tooLarge() []byte {
	return encodeBody(map[string]string{"error": "The answer is too large for the relay."})
}

// encodeBody encodes as writeJSON does.
func encodeBody(v any) []byte {
	var b bytes.Buffer
	_ = service.EncodeJSON(&b, v)
	return b.Bytes()
}
