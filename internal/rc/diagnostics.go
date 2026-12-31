package rc

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

type channelLogBucket struct {
	next       time.Time
	suppressed uint64
}

// channelLog has only fixed route/cause buckets, not buckets per device. Its
// bounded queue and one sink writer keep logging off the channel's I/O path.
type channelLog struct {
	mu      sync.Mutex
	w       io.Writer
	buckets map[string]channelLogBucket
	lines   []string
	writing bool
}

func (l *channelLog) note(now time.Time, route, cause, line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := route + ":" + cause
	b := l.buckets[key]
	if now.Before(b.next) || len(l.lines) == 8 {
		b.suppressed++
		l.buckets[key] = b
		return
	}
	l.lines = append(l.lines, fmt.Sprintf("%s; suppressed %d\n", line, b.suppressed))
	l.buckets[key] = channelLogBucket{next: now.Add(10 * time.Second)}
	if !l.writing {
		l.writing = true
		go l.write()
	}
}

func (l *channelLog) write() {
	for {
		l.mu.Lock()
		if len(l.lines) == 0 {
			l.writing = false
			l.mu.Unlock()
			return
		}
		line := l.lines[0]
		l.lines = l.lines[1:]
		l.mu.Unlock()
		io.WriteString(l.w, line)
	}
}

func (s *Server) loggedChannel(ctx context.Context, conn *relay.Conn, route string) {
	start := time.Now()
	device := relay.Fingerprint(conn.PeerKey().Bytes())
	if s.log != nil {
		s.log.note(start, route, "opened", fmt.Sprintf("rc: %s channel opened at %s: device key %s", route, start.UTC().Format(time.RFC3339Nano), device))
	}
	ended := s.serveChannel(ctx, conn, route)
	if s.log != nil {
		end := time.Now()
		// The bucket uses only the class, never the peer's close code.
		cause := ended
		for i, c := range cause {
			if c == ' ' {
				cause = cause[:i]
				break
			}
		}
		s.log.note(end, route, cause, fmt.Sprintf("rc: %s channel ended at %s after %s: device key %s, cause=%s", route, end.UTC().Format(time.RFC3339Nano), end.Sub(start).Round(time.Millisecond), device, ended))
	}
}
