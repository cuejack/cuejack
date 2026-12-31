package federation

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
)

// churnRig is a pairing's kept transport over the relay route of a
// synthetic machine, with its races and channel ends counted.
type churnRig struct {
	tr   *Transport
	d    *Dialer
	rec  races
	mu   sync.Mutex
	ends []ChannelEnd
}

func newChurnRig(t *testing.T) *churnRig {
	t.Helper()
	m := newTestMachine(t)
	r := &churnRig{}
	r.d = m.dialer(&r.rec, route.NewMemory())
	r.d.Ended = func(e ChannelEnd) { r.mu.Lock(); r.ends = append(r.ends, e); r.mu.Unlock() }
	r.tr = NewTransport(r.d.Dial)
	t.Cleanup(r.tr.CloseIdleConnections)
	return r
}

func (r *churnRig) endLines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.ends {
		out = append(out, e.String())
	}
	return out
}

// burst sends n calls at once and waits for their answers.
func (r *churnRig) burst(t *testing.T, n int) {
	t.Helper()
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() { defer wg.Done(); get(t, r.tr, "/ok") }()
	}
	wg.Wait()
}

// Single calls and bursts for many idle bounds, then no call for the
// bound.
func TestBusyChannelKeepsOneRace(t *testing.T) {
	t.Parallel()
	r := newChurnRig(t)
	const idle = 300 * time.Millisecond
	r.tr.Idle = idle
	for stop := time.Now().Add(6 * idle); time.Now().Before(stop); {
		get(t, r.tr, "/ok")
		r.burst(t, 8)
		time.Sleep(idle / 6)
	}
	if n, ends := r.rec.count(), r.endLines(); n != 1 || len(ends) != 0 {
		t.Fatalf("busy: %d races, ends %q", n, ends)
	}
	waitFor(t, "the idle close", func() bool { return len(r.endLines()) == 1 })
	if line := r.endLines()[0]; !strings.Contains(line, "relay, age ") || !strings.Contains(line, ", closed here (idle), chosen;") {
		t.Fatalf("end line %q", line)
	}
	r.burst(t, 8)
	if n := r.rec.count(); n != 2 {
		t.Fatalf("after the idle close: %d races", n)
	}
}

func TestUnusedChannelEnd(t *testing.T) {
	t.Parallel()
	r := newChurnRig(t)
	c, err := r.d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	ends := r.endLines()
	if len(ends) != 1 || !strings.HasPrefix(ends[0], "relay, age 0s, closed here (unused), chosen;") {
		t.Fatalf("ends %q", ends)
	}
}

// The barrier holds the old callback before it takes the lock.
func TestStaleIdleCallbackClosesNothing(t *testing.T) {
	t.Parallel()
	r := newChurnRig(t)
	const idle = 300 * time.Millisecond
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.tr.beforeIdleClose = func() {
		once.Do(func() { close(entered); <-release; defer close(done) })
	}
	r.tr.Idle = idle
	get(t, r.tr, "/ok")
	<-entered
	// The old callback runs and waits; this call reuses the channel and
	// its end starts a new idle period.
	get(t, r.tr, "/ok")
	endedAt := time.Now()
	close(release)
	<-done
	time.Sleep(idle / 3)
	if ends := r.endLines(); len(ends) != 0 {
		t.Fatalf("the old callback closed the channel %s after the last call, bound %s: %q", time.Since(endedAt).Round(time.Millisecond), idle, ends)
	}
	if n := r.rec.count(); n != 1 {
		t.Fatalf("%d races", n)
	}
	// The current period's callback still closes it.
	waitFor(t, "the idle close", func() bool { return len(r.endLines()) == 1 })
}
