package connector

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

func TestHandshakeDiagnostics(t *testing.T) {
	mac, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	device := newDevice(t)
	cap := &captureHello{first: make(chan []byte, 1), stop: make(chan struct{})}
	dialDone := make(chan struct{})
	go func() {
		defer close(dialDone)
		relay.Dial(context.Background(), cap, relay.ClientConfig{Key: device, MacKey: mac.Public()})
	}()
	hello := <-cap.first
	cap.Close()
	<-dialDone
	for _, test := range []struct{ name, cause, fp string }{
		{"refused", "authorization refused", keyFingerprint(device.PublicKey().Bytes())},
		{"decrypt", "handshake decrypt or protocol error", "unknown"},
		{"timeout", "timeout", keyFingerprint(device.PublicKey().Bytes())},
		{"closed", "transport closed", "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Only the timeout case waits for its deadline; the others end
			// on their own, so their bound is only a failure stop.
			bound := 10 * time.Second
			if test.name == "timeout" {
				bound = 30 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), bound)
			defer cancel()
			h := &fakeHandler{keys: map[string]bool{}}
			if test.name == "timeout" {
				h.allow(device)
			}
			cfg := &Room{Key: mac, Handler: h, now: time.Now, diagnostics: newHandshakeLog()}
			s := &socket{room: cfg, ctx: ctx, channels: map[[relay.ChannelIDSize]byte]*channel{}, out: make(chan []byte, 8)}
			c := newChannel(s, [relay.ChannelIDSize]byte{})
			if test.name == "closed" {
				c.end(false)
			} else {
				f := bytes.Clone(hello)
				if test.name == "decrypt" {
					f[len(f)-1] ^= 1
				}
				c.in <- f
			}
			c.run()
			got := <-cfg.diagnostics.lines
			if len(cfg.diagnostics.lines) != 0 || strings.Count(got, "handshake failed:") != 1 || !strings.Contains(got, test.cause+"; device fingerprint "+test.fp) {
				t.Fatalf("diagnostic = %q", got)
			}
			if strings.Contains(got, RoomSecret(mac, label)) {
				t.Fatal("diagnostic contains a secret")
			}
		})
	}
}

// drain returns the lines l has queued.
func drain(l *handshakeLog) string {
	var b strings.Builder
	for len(l.lines) > 0 {
		b.WriteString(<-l.lines)
	}
	return b.String()
}

func TestHandshakeDiagnosticsFlood(t *testing.T) {
	l := newHandshakeLog()
	now := time.Unix(100, 0)
	for i := 0; i < 10000; i++ {
		l.failed(now, "authorization refused", "fresh-fingerprint")
	}
	// A refused flood does not hide a protocol failure.
	l.failed(now, "handshake decrypt or protocol error", "")
	if got := drain(l); strings.Count(got, "handshake failed:") != 2 {
		t.Fatal(got)
	}
	l.failed(now.Add(10*time.Second), "authorization refused", "fresh-fingerprint")
	if got := drain(l); strings.Count(got, "handshake failed:") != 1 || !strings.Contains(got, "suppressed 9999") {
		t.Fatal(got)
	}
}

// blockedLog is a sink whose Write blocks until release closes.
type blockedLog struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	lines   int
}

func newBlockedLog() *blockedLog {
	return &blockedLog{entered: make(chan struct{}), release: make(chan struct{})}
}

func (w *blockedLog) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	w.mu.Lock()
	w.lines += bytes.Count(p, []byte("\n"))
	w.mu.Unlock()
	return len(p), nil
}

// A blocked sink holds only the writer: failed channels end, release
// their slots and finish cancellation while the sink stays blocked.
func TestHandshakeDiagnosticsBlockedSink(t *testing.T) {
	mac, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newBlockedLog()
	defer close(w.release)
	cfg := &Room{Key: mac, Handler: &fakeHandler{keys: map[string]bool{}}, Log: w, now: time.Now, diagnostics: newHandshakeLog()}
	go cfg.diagnostics.write(ctx, w)
	s := &socket{room: cfg, ctx: ctx, channels: map[[relay.ChannelIDSize]byte]*channel{}, out: make(chan []byte, 8)}
	runFailed := func(n byte) {
		done := make(chan struct{}, n)
		for i := byte(0); i < n; i++ {
			var id [relay.ChannelIDSize]byte
			id[0] = i
			c := newChannel(s, id)
			s.mu.Lock()
			s.channels[id] = c
			s.mu.Unlock()
			// The peer closes during the handshake; Accept fails at once.
			c.end(false)
			go func() { c.run(); done <- struct{}{} }()
		}
		for i := byte(0); i < n; i++ {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("a blocked log sink holds a failed channel")
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.channels) != 0 {
			t.Fatalf("%d channel slots held", len(s.channels))
		}
	}
	runFailed(2)
	select {
	case <-w.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no failure diagnostic reached the sink")
	}
	// A later failure is not held either.
	runFailed(2)
	cancel()
	runFailed(2)
}

// A blocked sink drops lines instead of queueing them without bound,
// and counts each dropped line as suppressed.
func TestHandshakeDiagnosticsBlockedSinkDrops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newBlockedLog()
	l := newHandshakeLog()
	go l.write(ctx, w)
	now := time.Unix(100, 0)
	l.failed(now, "timeout", "")
	<-w.entered
	// Each failure comes after a whole window, so each one tries a line.
	apart := handshakeGapMax + time.Second
	for i := 1; i <= 1000; i++ {
		l.failed(now.Add(time.Duration(i)*apart), "timeout", "")
	}
	if len(l.lines) != cap(l.lines) {
		t.Fatalf("queued %d lines, want %d", len(l.lines), cap(l.lines))
	}
	close(w.release)
	deadline := time.Now().Add(5 * time.Second)
	for len(l.lines) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	// The window has passed: the next line reports every dropped one.
	l.failed(now.Add(1001*apart), "timeout", "")
	got := <-l.lines
	if want := fmt.Sprintf("suppressed %d", 1000-cap(l.lines)); !strings.Contains(got, want) {
		t.Fatalf("line = %q, want %s", got, want)
	}
}

// Failures at 0, 8, 19 and 30 s give lines at 0, 19 and 30 s.
func TestFailureAfterQuietIsVisible(t *testing.T) {
	l := newHandshakeLog()
	now := time.Unix(100, 0)
	var logged []int
	for _, at := range []int{0, 8, 19, 30} {
		l.failed(now.Add(time.Duration(at)*time.Second), "transport closed", "3c22facef12b1325")
		if len(l.lines) > 0 {
			<-l.lines
			logged = append(logged, at)
		}
	}
	if !slices.Equal(logged, []int{0, 19, 30}) {
		t.Fatalf("lines at %v s, want 0, 19 and 30", logged)
	}
}

func TestHandshakeDiagnosticsRepeatsBackOff(t *testing.T) {
	l := newHandshakeLog()
	now := time.Unix(100, 0)
	lines, suppressed := 0, 0
	read := func() {
		for len(l.lines) > 0 {
			line := <-l.lines
			lines++
			var n int
			if _, err := fmt.Sscanf(line[strings.LastIndex(line, "suppressed "):], "suppressed %d", &n); err != nil {
				t.Fatal(line, err)
			}
			suppressed += n
		}
	}
	tries := 0
	for at := time.Duration(0); at < time.Hour; at += 5 * time.Second {
		l.failed(now.Add(at), "timeout", "")
		tries++
		read()
	}
	if lines > 14 {
		t.Fatalf("%d lines for %d failures 5 s apart in an hour", lines, tries)
	}
	l.failed(now.Add(3*time.Hour), "timeout", "")
	tries++
	read()
	if l.buckets[2].gap != handshakeGap || lines+suppressed != tries {
		t.Fatalf("gap %s after a quiet window; %d lines and %d suppressed for %d failures", l.buckets[2].gap, lines, suppressed, tries)
	}
}
