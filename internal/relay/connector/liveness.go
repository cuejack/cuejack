package connector

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
)

// Liveness of a relay socket: the Mac's, an ingress, a room host's and a
// federation player's socket.
const (
	// PingInterval is how often a socket pings the relay. Protocol pings
	// cost no request at a Durable Object.
	PingInterval = 10 * time.Second
	// Silence ends a socket that received nothing for it: no frame and no
	// pong. A proxy or the edge can drop a socket without a close, and
	// writes keep succeeding on it, so only inbound traffic proves it.
	Silence = 25 * time.Second
	// probeTimeout is how long a socket may stay silent after a wake from
	// sleep before it ends, and how long a dial may still connect after any
	// wake.
	probeTimeout = 2 * time.Second
)

// Live is one WebSocket under the relay socket rules. The Mac's, an
// ingress's and a room host's socket (serveSocket) and a federation
// player's socket use it; so can a direct socket on either end. It is a
// relay.Transport of one binary message per frame.
//
// Live owns the socket's end. Wait returns after the finish and the
// liveness work ended. The cause is the loss line's text.
type Live struct {
	ws   *websocket.Conn
	live liveness
	// writeBound bounds one write (writeTimeout; tests shorten it).
	writeBound time.Duration
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	err        error
	cause      string
	// finishOnce runs the end's finish once; done closes after it.
	finishOnce sync.Once
	done       chan struct{}
	wg         sync.WaitGroup
}

// EndError is the end of a Live socket that no read or write failure
// gave: End, Close, the parent's end, the silence or a wake (an
// errors.Is of net.ErrClosed), or the write bound (an errors.Is of
// context.DeadlineExceeded). A read or write that the end overtook
// returns it.
type EndError struct {
	Cause string
	// Kind is the end's class as typed data: a log reads it, never Cause's
	// text.
	Kind EndKind
	// Quiet is how long the socket had received nothing, for EndSilence.
	Quiet   time.Duration
	timeout bool
}

// An EndKind is which rule ended a Live socket.
type EndKind int

const (
	// EndAsked: its owner called End or Close.
	EndAsked EndKind = iota
	// EndLife: the socket's parent context ended.
	EndLife
	// EndSilence: nothing received for Silence.
	EndSilence
	// EndWakeProbe: no answer in probeTimeout after a wake.
	EndWakeProbe
	// EndRouteMoved: the default route moved to another interface.
	EndRouteMoved
	// EndWriteBound: a write did not finish in time.
	EndWriteBound
)

func (k EndKind) String() string {
	switch k {
	case EndAsked:
		return "asked"
	case EndLife:
		return "life"
	case EndSilence:
		return "silence"
	case EndWakeProbe:
		return "wake-probe"
	case EndRouteMoved:
		return "route-moved"
	case EndWriteBound:
		return "write-bound"
	}
	return "unknown"
}

func (e *EndError) Error() string { return e.Cause }

func (e *EndError) Is(target error) bool {
	if e.timeout {
		return target == context.DeadlineExceeded
	}
	return target == net.ErrClosed
}

// Timeout reports a write past the bound, as a net.Error does.
func (e *EndError) Timeout() bool { return e.timeout }

const (
	causeWriteBound = "a write did not finish in time"
	causeLifeEnded  = "the socket's life ended"
)

// NewLive starts the rules on ws until ctx ends or the socket ends. ctx
// is the socket's life, not a dial's: its end closes the socket.
func NewLive(ctx context.Context, ws *websocket.Conn) *Live {
	return newLive(ctx, ws, time.Now, time.After, PingInterval)
}

func newLive(ctx context.Context, ws *websocket.Conn, now func() time.Time, after func(time.Duration) <-chan time.Time, interval time.Duration) *Live {
	l := &Live{ws: ws, writeBound: writeTimeout, done: make(chan struct{})}
	l.ctx, l.cancel = context.WithCancel(ctx)
	l.live = liveness{now: now, after: after, interval: interval, silence: Silence, ping: ws.Ping,
		end: func(e *EndError) { l.end(e, e.Cause) }}
	ws.SetReadLimit(relay.MaxFrame)
	// The parent's end is an end request. The finish cancels l.ctx too;
	// the hook then finds the end recorded and changes nothing.
	context.AfterFunc(l.ctx, func() { l.end(&EndError{Cause: causeLifeEnded, Kind: EndLife}, causeLifeEnded) })
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		l.live.run(l.ctx, &l.wg)
	}()
	return l
}

// SetWriteBound replaces the 10 s bound of each write, before the first
// write (tests whose claim does not depend on its length).
func (l *Live) SetWriteBound(d time.Duration) { l.writeBound = d }

// end ends the socket with err and cause unless it already ended, and
// returns the first end's error.
func (l *Live) end(err error, cause string) error {
	err = l.publish(err, cause)
	l.finish()
	return err
}

// publish records err and cause unless an end is recorded, and returns
// the recorded error.
func (l *Live) publish(err error, cause string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err == nil {
		l.err, l.cause = err, cause
	}
	return l.err
}

// ended is the recorded end's error, nil while the socket is open.
func (l *Live) ended() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// finish is the end's physical part, once: the socket closes, which
// releases a blocked read or write; Context and the liveness work end.
func (l *Live) finish() {
	l.finishOnce.Do(func() {
		l.cancel()
		l.ws.CloseNow()
		close(l.done)
	})
}

// failed ends the socket after a failed read or write, err, and returns
// the first end's error. A failure that the parent's end caused is that
// end.
func (l *Live) failed(err error, cause string) error {
	if l.ctx.Err() != nil {
		return l.end(&EndError{Cause: causeLifeEnded, Kind: EndLife}, causeLifeEnded)
	}
	return l.end(err, cause)
}

// Context ends when the socket ends.
func (l *Live) Context() context.Context { return l.ctx }

// End ends the socket with cause, unless it already ended.
func (l *Live) End(cause string) { l.end(&EndError{Cause: cause}, cause) }

// Cause is why the socket ended: the first end's, "" before.
func (l *Live) Cause() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cause
}

// Wait waits for the end's finish and for the liveness loop and its
// pings. After it, every read and write returns the first end's error.
func (l *Live) Wait() {
	<-l.done
	l.wg.Wait()
}

// Read reads one message; any message proves the path. A failure ends the
// socket.
func (l *Live) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	if err := l.ended(); err != nil {
		return 0, nil, err
	}
	typ, b, err := l.ws.Read(ctx)
	if err != nil {
		return 0, nil, l.failed(err, transportCause("read", err))
	}
	l.live.heard()
	return typ, b, nil
}

// transportCause names a failed read or write in fixed words: the
// relay's close code, or the stage and the class of the transport's
// error. The error's text is the WebSocket library's or the
// operating system's, never logged.
func transportCause(stage string, err error) string {
	if code := websocket.CloseStatus(err); code != -1 {
		return fmt.Sprintf("the relay closed it (code %d)", code)
	}
	return stage + " failed class=" + transportClass(err)
}

// transportClass is the class of a socket's transport error, of its dial
// or of its reads and writes.
func transportClass(err error) string {
	var (
		dns         *net.DNSError
		record      tls.RecordHeaderError
		certificate *tls.CertificateVerificationError
		alert       tls.AlertError
		no          syscall.Errno
	)
	switch {
	case errors.Is(err, io.EOF):
		return "eof"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected-eof"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, syscall.EPIPE):
		return "broken-pipe"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	case errors.Is(err, net.ErrClosed):
		return "closed"
	case errors.As(err, &dns):
		// Before the deadline: Go's resolver wraps a context's end in it.
		return "resolve"
	case errors.As(err, &record), errors.As(err, &certificate), errors.As(err, &alert):
		return "tls"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &no):
		return fmt.Sprintf("os code=%d", int(no))
	}
	inner := err
	for next := errors.Unwrap(inner); next != nil; next = errors.Unwrap(inner) {
		inner = next
	}
	return fmt.Sprintf("other type=%T", inner)
}

// ReachError is a dial to the relay that failed before an answer. Its
// text is the failure's class (transportClass); Err keeps the error for
// errors.Is and errors.As.
type ReachError struct{ Err error }

func (e *ReachError) Error() string { return "reach the relay: class=" + transportClass(e.Err) }
func (e *ReachError) Unwrap() error { return e.Err }

// Write writes f as one binary message. A write that does not finish in
// 10 s ends the socket with an EndError of the timeout; any
// failure ends it.
func (l *Live) Write(ctx context.Context, f []byte) error {
	if err := l.ended(); err != nil {
		return err
	}
	watchdog := time.AfterFunc(l.writeBound, func() {
		l.end(&EndError{Cause: causeWriteBound, Kind: EndWriteBound, timeout: true}, causeWriteBound)
	})
	defer watchdog.Stop()
	if err := l.ws.Write(ctx, websocket.MessageBinary, f); err != nil {
		return l.failed(err, transportCause("write", err))
	}
	return nil
}

// closeNormal sends a normal close with reason, bounded as a write, and
// ends the socket with cause. The cause is set first, so the peer's
// answering close does not name the end.
func (l *Live) closeNormal(cause, reason string) {
	l.publish(&EndError{Cause: cause}, cause)
	watchdog := time.AfterFunc(l.writeBound, l.finish)
	l.ws.Close(websocket.StatusNormalClosure, reason)
	watchdog.Stop()
	l.finish()
}

// Send is Write: relay.Transport.
func (l *Live) Send(ctx context.Context, f []byte) error { return l.Write(ctx, f) }

// Recv returns the next message; one that is not binary is an error.
func (l *Live) Recv(ctx context.Context) ([]byte, error) {
	typ, b, err := l.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary {
		return nil, errNotBinary
	}
	return b, nil
}

// Close ends the socket: relay.Transport.
func (l *Live) Close() error {
	l.End("closed")
	return nil
}

// lastPong is the loss line's note of the last answered ping:
// an answer within the ping interval before the loss shows that the path
// carried traffic until the end, so no idle timeout ended the socket.
func (l *Live) lastPong() string {
	at := l.live.pong.Load()
	if at == 0 {
		return "; no ping answered"
	}
	return "; last ping answered " + l.live.now().Sub(time.Unix(0, at)).Round(time.Second).String() + " before"
}

var errNotBinary = errors.New("relay: a socket sent a message that is not binary")

// liveness pings beside the writer and ends a silent socket. Every ping
// runs in its own goroutine, so no write waits for a pong.
type liveness struct {
	now      func() time.Time
	after    func(time.Duration) <-chan time.Time
	interval time.Duration
	silence  time.Duration
	ping     func(context.Context) error
	end      func(*EndError)
	// inbound is when the socket last received anything, a pong
	// included, and heardN how many times; pong is the last answered
	// ping, 0 before.
	inbound atomic.Int64
	heardN  atomic.Int64
	pong    atomic.Int64
}

// heard records inbound traffic.
func (l *liveness) heard() {
	l.inbound.Store(l.now().UnixNano())
	l.heardN.Add(1)
}

// run pings every interval until ctx ends, and ends the socket after
// silence without inbound traffic. A wake pings at once: after sleep the
// socket ends when it hears nothing in probeTimeout, after a network
// change only by the silence, and after the default route moved to
// another interface at once. wg counts the pings.
func (l *liveness) run(ctx context.Context, wg *sync.WaitGroup) {
	l.heard()
	wake := wakeAt()
	tick := l.after(l.interval)
	check := l.after(l.silence)
	var probe <-chan time.Time
	var probeAt int64 // heardN at the wake
	ping := func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, l.silence)
			defer cancel()
			if l.ping(pctx) == nil {
				l.pong.Store(l.now().UnixNano())
				l.heard()
			}
		}()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			tick = l.after(l.interval)
			ping()
		case <-check:
			idle := l.now().Sub(time.Unix(0, l.inbound.Load()))
			if idle >= l.silence {
				l.end(&EndError{Cause: "nothing received for " + l.silence.String(), Kind: EndSilence, Quiet: idle})
				return
			}
			check = l.after(l.silence - idle)
		case <-wake.c:
			switch wake.take() {
			case wakeMoved:
				l.end(&EndError{Cause: "the default route moved to another interface", Kind: EndRouteMoved})
				return
			case wakeSleep:
				probeAt, probe = l.heardN.Load(), l.after(probeTimeout)
			}
			ping()
		case <-probe:
			probe = nil
			if l.heardN.Load() == probeAt {
				l.end(&EndError{Cause: "no answer after a wake", Kind: EndWakeProbe})
				return
			}
		}
	}
}

// A wakeKind says what an open socket does on a wake.
type wakeKind int

const (
	// wakeNetwork: the default route's gateway changed, or the network
	// became unreachable or reachable again. The socket pings at once and
	// ends only by the silence.
	wakeNetwork wakeKind = iota + 1
	// wakeSleep: the machine woke. The socket ends when it hears nothing
	// in probeTimeout.
	wakeSleep
	// wakeMoved: the default route moved to another interface, so the
	// socket's path is gone. The socket ends at once.
	wakeMoved
)

// The wakes of this process. Each wake has the next number
// in seq; last holds, per kind, the number of its latest wake; cur is
// the channel that the next wake closes. A reader keeps its position
// (a wakeCursor) and reads the strongest kind since it, so a reader
// that reads late skips no wake, and memory does not grow with the
// wakes.
var wakes = struct {
	sync.Mutex
	seq  uint64
	last [wakeMoved + 1]uint64
	cur  chan struct{}
}{cur: make(chan struct{})}

// Wake tells every relay socket of this process that the machine woke:
// an open socket probes the relay at once, a keeper waiting in its
// backoff dials at once, and a dial still connecting probeTimeout later
// is dropped and starts again.
func Wake() { fire(wakeSleep) }

// fire is a wake of kind.
func fire(kind wakeKind) {
	wakes.Lock()
	defer wakes.Unlock()
	wakes.seq++
	wakes.last[kind] = wakes.seq
	close(wakes.cur)
	wakes.cur = make(chan struct{})
}

// A wakeCursor is a reader's position in the wakes: c closes at the
// first wake after it.
type wakeCursor struct {
	seq uint64
	c   <-chan struct{}
}

// wakeAt is the position now.
func wakeAt() wakeCursor {
	wakes.Lock()
	defer wakes.Unlock()
	return wakeCursor{wakes.seq, wakes.cur}
}

// take gives the strongest kind of the wakes since w's position, 0 when
// none came, and moves w to now.
func (w *wakeCursor) take() (kind wakeKind) {
	wakes.Lock()
	defer wakes.Unlock()
	for k := wakeMoved; k > 0; k-- {
		if wakes.last[k] > w.seq {
			kind = k
			break
		}
	}
	*w = wakeCursor{wakes.seq, wakes.cur}
	return kind
}

// WakeC is the channel that the next wake closes.
func WakeC() <-chan struct{} { return wakeAt().c }

// cutOnWake is ctx, cancelled grace after wake fires.
func cutOnWake(ctx context.Context, wake <-chan struct{}, grace time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		if grace > 0 {
			t := time.NewTimer(grace)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
		cancel()
	}()
	return ctx, cancel
}
