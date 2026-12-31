package connector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

func keyFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:8])
}

// causeBusy is a hello refused because the host has no free channel.
const causeBusy = "busy"

// These fixed classes never include an underlying error's text, which
// may contain credentials or key material from a handler or transport.
func handshakeCause(err error, refused bool) string {
	switch {
	case errors.Is(err, relay.ErrBusy):
		return causeBusy
	case refused:
		return "authorization refused"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, relay.ErrClosed), errors.Is(err, context.Canceled), errors.Is(err, io.EOF):
		return "transport closed"
	default:
		return "handshake decrypt or protocol error"
	}
}

type handshakeBucket struct {
	next       time.Time     // when the class may log again
	last       time.Time     // the class's last failure, logged or not
	gap        time.Duration // the window after the last line
	suppressed uint64
}

// A class's window: its first and its largest.
const (
	handshakeGap    = 10 * time.Second
	handshakeGapMax = 10 * time.Minute
)

// One limiter per socket. Five fixed
// classes bound both memory and output, even with fresh hostile keys.
// A refused flood cannot hide the other failure classes. A channel only
// decides and queues a line; the connector's one writer does the sink
// I/O, so a blocked sink cannot hold a channel or its cancellation.
type handshakeLog struct {
	mu      sync.Mutex
	buckets [5]handshakeBucket
	lines   chan string
}

func newHandshakeLog() *handshakeLog {
	return &handshakeLog{lines: make(chan string, 8)}
}

func (l *handshakeLog) failed(now time.Time, cause, fingerprint string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := 0
	switch cause {
	case "authorization refused":
		i = 1
	case "timeout":
		i = 2
	case "transport closed":
		i = 3
	case causeBusy:
		i = 4
	}
	b := &l.buckets[i]
	quiet := b.last.IsZero() || now.Sub(b.last) > b.gap
	b.last = now
	if !quiet && now.Before(b.next) {
		b.suppressed++
		return
	}
	if fingerprint == "" {
		fingerprint = "unknown"
	}
	verb := "handshake failed"
	if cause == causeBusy {
		verb = "channel refused"
	}
	gap := handshakeGap
	if !quiet {
		gap = min(2*b.gap, handshakeGapMax)
	}
	select {
	case l.lines <- fmt.Sprintf("relay: %s: %s; device fingerprint %s; suppressed %d\n", verb, cause, fingerprint, b.suppressed):
		b.next, b.gap, b.suppressed = now.Add(gap), gap, 0
	default:
		// The queue is full: the sink is slow. Count the line as
		// suppressed; the class's next failure tries again.
		b.suppressed++
	}
}

// note queues one line that is not a failure, without waiting: a line the
// full queue cannot take is dropped.
func (l *handshakeLog) note(line string) {
	select {
	case l.lines <- line:
	default:
	}
}

// write copies queued lines to w until ctx ends. A Write that blocks
// holds only this goroutine.
func (l *handshakeLog) write(ctx context.Context, w io.Writer) {
	for {
		select {
		case <-ctx.Done():
			return
		case line := <-l.lines:
			io.WriteString(w, line)
		}
	}
}
