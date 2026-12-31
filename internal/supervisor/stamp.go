package supervisor

import (
	"bytes"
	"io"
	"sync"
	"time"
)

// StampLayout is the time stamp at the start of each daemon.log line.
const StampLayout = "2006-01-02T15:04:05.000Z"

// Stamped writes to w with the UTC time at the start of each line, so the log
// of a daemon under the service tells when each line was written. A line
// written in parts gets the time of its first part. Each Write is one Write
// to w.
func Stamped(w io.Writer, now func() time.Time) io.Writer {
	return &stamped{w: w, now: now}
}

type stamped struct {
	mu  sync.Mutex
	w   io.Writer
	now func() time.Time
	mid bool // the last Write ended inside a line
}

func (s *stamped) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(p)
	b := make([]byte, 0, n+32)
	for len(p) > 0 {
		if !s.mid {
			b = s.now().UTC().AppendFormat(b, StampLayout)
			b = append(b, ' ')
		}
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			b, s.mid = append(b, p...), true
			break
		}
		b, p, s.mid = append(b, p[:i+1]...), p[i+1:], false
	}
	if _, err := s.w.Write(b); err != nil {
		return 0, err
	}
	return n, nil
}
