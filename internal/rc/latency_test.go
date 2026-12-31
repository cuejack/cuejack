package rc_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
)

// Synthetic, ordered frame transport: RTT is two one-way delays. Jitter
// varies by frame; recovered packet loss adds a retransmission stall, keeping
// WebSocket/TCP ordering. Raw encrypted-frame loss is a protocol failure, not
// the normal model for IP loss on a reliable WebSocket.
type latencyFrame struct {
	body []byte
	at   time.Time
}
type latencyTransport struct {
	in, out                chan latencyFrame
	done                   chan struct{}
	closeOnce              *sync.Once
	mu                     sync.Mutex
	due                    time.Time
	n                      int
	half, jitter, recovery time.Duration
	mutate                 func([]byte)
	readErr                error
}

func latencyPair(rtt, jitter, recovery time.Duration) (*latencyTransport, *latencyTransport) {
	a, b := make(chan latencyFrame, 256), make(chan latencyFrame, 256)
	done, once := make(chan struct{}), &sync.Once{}
	return &latencyTransport{in: a, out: b, done: done, closeOnce: once, half: rtt / 2, jitter: jitter, recovery: recovery},
		&latencyTransport{in: b, out: a, done: done, closeOnce: once, half: rtt / 2, jitter: jitter, recovery: recovery}
}
func (s *latencyTransport) Send(ctx context.Context, b []byte) error {
	s.mu.Lock()
	if s.mutate != nil {
		b = bytes.Clone(b)
		s.mutate(b)
	}
	s.n++
	delay := s.half + time.Duration(s.n%3-1)*s.jitter
	if s.n%3 == 0 {
		delay += s.recovery
	}
	at := time.Now().Add(delay)
	if at.Before(s.due) {
		at = s.due
	}
	s.due = at
	s.mu.Unlock()
	select {
	case s.out <- latencyFrame{bytes.Clone(b), at}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return relay.ErrClosed
	}
}
func (s *latencyTransport) Recv(ctx context.Context) ([]byte, error) {
	var f latencyFrame
	select {
	case f = <-s.in:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, relay.ErrClosed
	}
	timer := time.NewTimer(time.Until(f.at))
	defer timer.Stop()
	select {
	case <-timer.C:
		s.mu.Lock()
		err := s.readErr
		s.mu.Unlock()
		return f.body, err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, relay.ErrClosed
	}
}
func (s *latencyTransport) Close() error { s.closeOnce.Do(func() { close(s.done) }); return nil }

const burstCount = 24
const burstInterval = 30 * time.Millisecond

// Embedding Owner leaves unrelated operations unavailable. This source emits
// 24 distinct conversation changes at 30 ms intervals; a pull returns all
// changes since its cursor, as the production conversation API does.
type burstOwner struct {
	rc.Owner
	start time.Time
}

func (o *burstOwner) RelayPeer(context.Context, string) (service.RelayPeer, error) {
	return service.RelayPeer{Device: &service.Device{ID: "synthetic"}}, nil
}
func (o *burstOwner) Conversation(ctx context.Context, in service.ConversationRequest) (service.Conversation, error) {
	if o.start.IsZero() {
		o.start = time.Now()
	}
	from, _ := strconv.Atoi(in.After)
	next := o.start.Add(time.Duration(from) * burstInterval)
	if d := time.Until(next); d > 0 || from == burstCount {
		if from == burstCount {
			<-ctx.Done()
			return service.Conversation{}, ctx.Err()
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return service.Conversation{}, ctx.Err()
		}
	}
	n := min(burstCount, int(time.Since(o.start)/burstInterval)+1)
	cv := service.Conversation{Epoch: in.Epoch, Handle: in.Handle, Kind: "session", Tail: in.After == "", After: strconv.Itoa(n)}
	for i := from; i < n; i++ {
		cv.Items = append(cv.Items, service.ConversationItem{ID: strconv.Itoa(i), Text: "synthetic"})
	}
	return cv, nil
}

type burstResult struct {
	pages     int
	latencies []time.Duration
	arrivals  []time.Duration
	last      time.Duration
}

func (r burstResult) p95() time.Duration {
	a := append([]time.Duration(nil), r.latencies...)
	sort.Slice(a, func(i, j int) bool { return a[i] < a[j] })
	return a[int(math.Ceil(.95*float64(len(a))))-1]
}
func (r burstResult) maxGap() time.Duration {
	var d time.Duration
	for i := 1; i < len(r.arrivals); i++ {
		d = max(d, r.arrivals[i]-r.arrivals[i-1])
	}
	return d
}

// This exercises the actual Noise Conn, RC reader, writer, emit/ack and
// followConversation. It measures source-change to synthetic-device receipt;
// iOS decoding, rendering and daemon source polling are deliberately excluded.
func TestChannelLatencyCurrentPath(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name                  string
		rtt, jitter, recovery time.Duration
	}{
		{"near", 20 * time.Millisecond, 0, 0},
		{"relay", 120 * time.Millisecond, 0, 0},
		{"far_direct", 436 * time.Millisecond, 0, 0},
		{"far_jitter_recovered_loss", 436 * time.Millisecond, 20 * time.Millisecond, 200 * time.Millisecond},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			device, mac := latencyPair(tt.rtt, tt.jitter, tt.recovery)
			defer device.Close()
			key, err := relay.LoadOrCreateMacKey(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			owner := &burstOwner{}
			server := rc.New(plugins, owner, 0, nil)
			var log lockedLog
			server.SetLog(&log)
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := relay.Accept(ctx, mac, relay.MacConfig{Key: key, Authorize: func(*ecdh.PublicKey) error { return nil }})
				if err == nil {
					server.ServeChannel(ctx, conn)
				}
			}()
			conn, err := relay.Dial(ctx, device, relay.ClientConfig{Key: genKey(t), MacKey: key.Public()})
			if err != nil {
				t.Fatal(err)
			}
			b, _ := (relay.Sub{Stream: relay.StreamConversation, Handle: "synthetic"}).Encode()
			if err = conn.Send(ctx, b); err != nil {
				t.Fatal(err)
			}
			result := burstResult{}
			for len(result.latencies) < burstCount {
				b, err := conn.Recv(ctx)
				if err != nil {
					t.Fatal(err)
				}
				received := time.Now()
				v, err := relay.DecodeChannelFromMac(b)
				if err != nil {
					t.Fatal(err)
				}
				e, ok := v.(relay.Event)
				if !ok || e.Status != 200 {
					t.Fatalf("event=%+v", v)
				}
				var cv service.Conversation
				if err = json.Unmarshal(e.Body, &cv); err != nil {
					t.Fatal(err)
				}
				// Source start is published before the event is enqueued and received.
				result.pages++
				result.last = received.Sub(owner.start)
				result.arrivals = append(result.arrivals, result.last)
				for _, item := range cv.Items {
					i, _ := strconv.Atoi(item.ID)
					if i != len(result.latencies) {
						t.Fatalf("missing/repeated item %d", i)
					}
					result.latencies = append(result.latencies, received.Sub(owner.start.Add(time.Duration(i)*burstInterval)))
				}
				ack, _ := (relay.Ack{Stream: e.Stream, Seq: e.Seq}).Encode()
				if err = conn.Send(ctx, ack); err != nil {
					t.Fatal(err)
				}
			}
			t.Logf("rtt=%s jitter=%s recovered_loss_every_3_frames=%s changes=%d pages=%d p95=%s max_update_gap=%s last_visible=%s", tt.rtt, tt.jitter, tt.recovery, len(result.latencies), result.pages, result.p95().Round(time.Millisecond), result.maxGap().Round(time.Millisecond), result.last.Round(time.Millisecond))
			if tt.rtt >= 120*time.Millisecond && result.pages >= burstCount {
				t.Fatal("current path failed to coalesce")
			}
			if result.p95() < tt.rtt/2 {
				t.Fatal("latency transport did not delay visibility")
			}
			cancel()
			<-done
			// Relay channels now have per-channel lifecycle diagnostics too.
			deadline := time.Now().Add(10 * time.Second)
			for !bytes.Contains([]byte(log.String()), []byte("rc: relay channel ended")) && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if !bytes.Contains([]byte(log.String()), []byte("rc: relay channel opened")) || !bytes.Contains([]byte(log.String()), []byte("cause=local_close code=4")) {
				t.Fatalf("relay lifecycle log: %s", log.String())
			}
		})
	}
}

// Deterministic reference: FIFO window 1 queues every change; current RC
// pulls/coalesces after each ack.
// No production window or route policy is changed.
func modelBurst(rtt time.Duration, coalesce bool) burstResult {
	r := burstResult{}
	send := time.Duration(0)
	for i := 0; i < burstCount; {
		send = max(send, time.Duration(i)*burstInterval)
		n := i + 1
		if coalesce {
			n = min(burstCount, int(send/burstInterval)+1)
		}
		arrival := send + rtt/2
		r.pages++
		r.arrivals = append(r.arrivals, arrival)
		r.last = arrival
		for ; i < n; i++ {
			r.latencies = append(r.latencies, arrival-time.Duration(i)*burstInterval)
		}
		send += rtt
	}
	return r
}
func TestChannelLatencyModel(t *testing.T) {
	t.Parallel()
	for _, rtt := range []time.Duration{20 * time.Millisecond, 120 * time.Millisecond, 436 * time.Millisecond} {
		for _, coalesce := range []bool{false, true} {
			r := modelBurst(rtt, coalesce)
			t.Logf("RTT=%s coalesce=%v pages=%d p95=%s max_gap=%s last=%s", rtt, coalesce, r.pages, r.p95(), r.maxGap(), r.last)
		}
	}
	// All changes available before a pull fit in one page: no N*RTT backlog.
	r := modelBurst(436*time.Millisecond, true)
	if r.pages != 3 || r.last != 1090*time.Millisecond {
		t.Fatalf("coalesced reference=%+v", r)
	}
}

// The RC log receives the sticky failure from the actual encrypted channel,
// including a send/receive failure's class, without printing hostile text.
func TestChannelDiagnosticLayers(t *testing.T) {
	t.Parallel()
	for _, cause := range []string{"noise_auth", "sequence", "protocol", "transport_other"} {
		t.Run(cause, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			device, mac := latencyPair(0, 0, 0)
			defer device.Close()
			key, err := relay.LoadOrCreateMacKey(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			server := rc.New(plugins, &burstOwner{}, 0, nil)
			var log lockedLog
			server.SetLog(&log)
			done := make(chan struct{})
			ready := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := relay.Accept(ctx, mac, relay.MacConfig{Key: key, Authorize: func(*ecdh.PublicKey) error { return nil }})
				if err == nil {
					close(ready)
					server.ServeChannel(ctx, conn)
				}
			}()
			conn, err := relay.Dial(ctx, device, relay.ClientConfig{Key: genKey(t), MacKey: key.Public()})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-ready:
			case <-ctx.Done():
				t.Fatal("handshake not accepted")
			}
			device.mu.Lock()
			device.mutate = func(b []byte) {
				switch cause {
				case "noise_auth":
					b[len(b)-1] ^= 1
				case "sequence":
					b[25]++
				case "protocol":
					b[0] = 255
				}
			}
			device.mu.Unlock()
			if cause == "transport_other" {
				mac.mu.Lock()
				mac.readErr = errors.New("SECRET payload ticket TLS")
				mac.mu.Unlock()
			}
			b, _ := (relay.Ping{N: 1}).Encode()
			conn.Send(ctx, b)
			<-done
			deadline := time.Now().Add(10 * time.Second)
			for !strings.Contains(log.String(), "channel ended") && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			out := log.String()
			if !strings.Contains(out, "cause="+cause) || strings.Contains(out, "SECRET") || strings.Contains(out, "payload") {
				t.Fatalf("log=%s", out)
			}
		})
	}
}

// Force lifecycle cancellation to win before the RC reader observes the
// Conn's already-sticky authenticated failure. Diagnostics must retain it.
type stoppedPeerOwner struct{ rc.Owner }

func (stoppedPeerOwner) RelayPeer(ctx context.Context, _ string) (service.RelayPeer, error) {
	<-ctx.Done()
	return service.RelayPeer{Device: &service.Device{ID: "synthetic"}}, nil
}
func TestChannelDiagnosticAfterCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	device, mac := latencyPair(0, 0, 0)
	defer device.Close()
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan *relay.Conn, 1)
	go func() {
		conn, err := relay.Accept(ctx, mac, relay.MacConfig{Key: key, Authorize: func(*ecdh.PublicKey) error { return nil }})
		if err == nil {
			accepted <- conn
		}
	}()
	conn, err := relay.Dial(ctx, device, relay.ClientConfig{Key: genKey(t), MacKey: key.Public()})
	if err != nil {
		t.Fatal(err)
	}
	var serverConn *relay.Conn
	select {
	case serverConn = <-accepted:
	case <-ctx.Done():
		t.Fatal("accept did not complete")
	}
	device.mu.Lock()
	device.mutate = func(b []byte) { b[len(b)-1] ^= 1 }
	device.mu.Unlock()
	b, _ := (relay.Ping{N: 1}).Encode()
	conn.Send(ctx, b)
	if _, err = serverConn.Recv(ctx); !errors.Is(err, relay.ErrAuth) {
		t.Fatalf("sticky error=%v", err)
	}
	life, stop := context.WithCancel(context.Background())
	stop()
	server := rc.New(plugins, stoppedPeerOwner{}, 0, nil)
	var log lockedLog
	server.SetLog(&log)
	server.ServeChannel(life, serverConn)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(log.String(), "channel ended") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if out := log.String(); !strings.Contains(out, "cause=noise_auth") {
		t.Fatalf("sticky failure hidden by cancellation: %s", out)
	}
}
