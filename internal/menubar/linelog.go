package menubar

import (
	"strconv"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/supervisor"
)

// LineLogQueue is how many lines LineLog holds for its writer.
const LineLogQueue = 256

// LineLog writes the menu bar's play log off the AppKit event loop: Line
// never waits on the sink; one goroutine writes the queued lines to the
// sink, each with the time it was given. The queue holds size lines (one
// more may be in the writer's hands); a line given while it is full is
// dropped (the newest goes, the queued older ones stay) and counted, and
// once the writer finds the queue empty it writes one line that says how
// many were lost. One lock covers a submission and the writer's look at
// the queue and the loss count, so no drop goes untold; the lock is never
// held over sink I/O. Close stops taking lines and waits a bounded time
// for the writer.
type LineLog struct {
	mu     sync.Mutex
	queue  []stampedLine
	size   int
	lost   int64
	closed bool
	wake   chan struct{}
	done   chan struct{}
	now    func() time.Time
}

type stampedLine struct {
	at   time.Time
	text string
}

// NewLineLog starts the writer of a LineLog of size lines that writes to
// sink.
func NewLineLog(sink interface{ Write([]byte) (int, error) }, size int, now func() time.Time) *LineLog {
	l := &LineLog{size: size, wake: make(chan struct{}, 1), done: make(chan struct{}), now: now}
	go func() {
		defer close(l.done)
		for {
			x, ok, stop := l.take()
			switch {
			case stop:
				return
			case ok:
				write(sink, x)
			default:
				<-l.wake
			}
		}
	}()
	return l
}

// take is the writer's one look at the queue, under the lock: the oldest
// line, else the loss line when lines were lost, else nothing (ok false;
// stop once closed).
func (l *LineLog) take() (x stampedLine, ok, stop bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.queue) > 0 {
		x = l.queue[0]
		l.queue = l.queue[1:]
		return x, true, false
	}
	if l.lost > 0 {
		x = stampedLine{l.now(), "menubar: play log lost " + strconv.FormatInt(l.lost, 10) + " lines: its writer was slow"}
		l.lost = 0
		return x, true, false
	}
	return x, false, l.closed
}

func write(sink interface{ Write([]byte) (int, error) }, x stampedLine) {
	b := x.at.UTC().AppendFormat(nil, supervisor.StampLayout)
	b = append(append(append(b, ' '), x.text...), '\n')
	sink.Write(b)
}

// Line queues one line without waiting on the sink; a full queue or a
// closed log drops it and counts it.
func (l *LineLog) Line(text string) {
	l.mu.Lock()
	switch {
	case l.closed || len(l.queue) >= l.size:
		l.lost++
	default:
		l.queue = append(l.queue, stampedLine{l.now(), text})
	}
	l.mu.Unlock()
	l.signal()
}

// signal wakes the writer without waiting.
func (l *LineLog) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Close stops taking lines and waits at most wait for the writer to write
// the queued ones; it reports whether the writer finished.
func (l *LineLog) Close(wait time.Duration) bool {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	l.signal()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-l.done:
		return true
	case <-t.C:
		return false
	}
}
