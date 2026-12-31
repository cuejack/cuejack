package rc

import (
	"strings"
	"sync"
	"testing"
	"time"
)

type diagnosticSink struct {
	entered chan string
	release chan struct{}
}

func (s diagnosticSink) Write(b []byte) (int, error) {
	s.entered <- string(b)
	<-s.release
	return len(b), nil
}

// A stuck sink cannot hold channels; fresh device keys cannot grow buckets.
// Rate limits are per route and class, with exact suppression accounting.
func TestChannelLogBound(t *testing.T) {
	t.Parallel()
	sink := diagnosticSink{make(chan string, 16), make(chan struct{})}
	defer close(sink.release)
	l := &channelLog{w: sink, buckets: make(map[string]channelLogBucket)}
	now := time.Unix(100, 0)
	l.note(now, "relay", "opened", "first")
	<-sink.entered
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				l.note(now, "relay", "opened", "fresh key")
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("sink blocked producer")
	}
	l.note(now, "direct", "opened", "direct")
	l.note(now, "relay", "sequence", "sequence")
	l.note(now.Add(10*time.Second), "relay", "opened", "later")
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) != 3 || len(l.lines) != 3 || !strings.Contains(l.lines[2], "suppressed 10000") {
		t.Fatalf("buckets=%d lines=%v", len(l.buckets), l.lines)
	}
	l.mu.Unlock()
	for i := 1; i <= 5; i++ {
		l.note(now.Add(time.Duration(i)*10*time.Second), "relay", "protocol", "fill")
	}
	l.note(now.Add(time.Minute), "relay", "protocol", "overflow")
	l.mu.Lock()
	if len(l.lines) != 8 || l.buckets["relay:protocol"].suppressed != 1 {
		t.Fatal("queue bound or drop count failed")
	}
}
