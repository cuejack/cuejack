package menubar

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// stalled is a log sink whose writes wait until release closes; each
// write first tells entered that it began.
type stalled struct {
	release chan struct{}
	entered chan struct{}
	mu      sync.Mutex
	lines   []string
}

func newStalled() *stalled {
	return &stalled{release: make(chan struct{}), entered: make(chan struct{}, 1)}
}

func (s *stalled) Write(p []byte) (int, error) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-s.release
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, strings.TrimSuffix(string(p), "\n"))
	return len(p), nil
}

func (s *stalled) written() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lines...)
}

// The play log never makes its caller wait: once the writer holds line 0
// in a stalled sink, 9,999 more lines are given at once; eight are
// queued, the rest dropped and counted, and once the sink moves again
// lines 0-8 are written and one line says 9,991 were lost. Close waits for a
// stalled writer as long as it was asked and says that it did not finish, then
// that it did. The clock moves only when everything waits.
func TestLineLogStalledSink(t *testing.T) { synctest.Test(t, lineLogStalledSink) }

func lineLogStalledSink(t *testing.T) {
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	sink := newStalled()
	l := NewLineLog(sink, 8, func() time.Time { return at })
	l.Line("menubar: play 0")
	<-sink.entered
	began := time.Now()
	for i := 1; i < 10000; i++ {
		l.Line(fmt.Sprintf("menubar: play %d", i))
	}
	if d := time.Since(began); d != 0 {
		t.Errorf("9,999 lines to a stalled sink waited %v", d)
	}
	began = time.Now()
	if finished, d := l.Close(50*time.Millisecond), time.Since(began); finished || d != 50*time.Millisecond {
		t.Errorf("Close with a stalled writer: finished %v after %v", finished, d)
	}
	close(sink.release)
	began = time.Now()
	if finished, d := l.Close(2*time.Second), time.Since(began); !finished || d != 0 {
		t.Errorf("Close once the sink moved: finished %v after %v", finished, d)
	}
	var want []string
	for i := range 9 {
		want = append(want, fmt.Sprintf("2026-12-21T09:00:00.000Z menubar: play %d", i))
	}
	want = append(want, "2026-12-21T09:00:00.000Z menubar: play log lost 9991 lines: its writer was slow")
	if got := sink.written(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("written:\n%s", strings.Join(got, "\n"))
	}
}

// A drop given while the writer drains the queue, with no call after it
// (no line, no Close), is still told: in every run the writer writes all
// accepted lines and reports every lost one before any time passes, so
// accepted plus lost is all the lines given.
func TestLineLogFinalDropIsTold(t *testing.T) { synctest.Test(t, lineLogFinalDropIsTold) }

func lineLogFinalDropIsTold(t *testing.T) {
	count := func(lines []string) (accepted, lost int) {
		for _, line := range lines {
			if _, n, ok := strings.Cut(line, "lost "); ok {
				fmt.Sscanf(n, "%d", &lost)
				continue
			}
			accepted++
		}
		return accepted, lost
	}
	for run := range 500 {
		sink := newStalled()
		l := NewLineLog(sink, 1, time.Now)
		l.Line("a") // in the writer's hands
		<-sink.entered
		l.Line("b") // queued
		go close(sink.release)
		l.Line("c") // dropped or queued while the writer drains
		synctest.Wait()
		if a, n := count(sink.written()); a+n != 3 {
			t.Errorf("run %d: written %q", run, sink.written())
			l.Close(time.Second)
			return
		}
		l.Close(time.Second)
	}
}
