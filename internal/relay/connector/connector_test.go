package connector

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/testenv"
)

const label = "test-room"

// fakeHandler admits the keys it knows and serves each channel: it
// answers each call in turn with the op as a JSON string; any other
// message ends the channel with close 1.
type fakeHandler struct {
	mu    sync.Mutex
	keys  map[string]bool
	calls atomic.Int32
	// stuck holds a "stuck" call until it closes, whatever the context.
	stuck chan struct{}
}

func (h *fakeHandler) allow(k *ecdh.PrivateKey) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keys[hex.EncodeToString(k.PublicKey().Bytes())] = true
}

func (h *fakeHandler) AuthorizeRelay(_ context.Context, key []byte) (func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.keys[hex.EncodeToString(key)] {
		return nil, errors.New("unknown key")
	}
	return nil, nil
}

func (h *fakeHandler) ServeChannel(life context.Context, conn *relay.Conn) {
	closeWith := func(code relay.CloseCode) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(life), time.Second)
		defer cancel()
		conn.Close(ctx, code)
	}
	for {
		msg, err := conn.Recv(life)
		if err != nil {
			return
		}
		v, _ := relay.DecodeChannelFromDevice(msg)
		c, ok := v.(relay.Call)
		if !ok {
			closeWith(relay.CloseProtocol)
			return
		}
		h.calls.Add(1)
		body := []byte(`"` + c.Op + `"`)
		switch c.Op {
		case "block":
			<-life.Done()
			return
		case "stuck":
			<-h.stuck
		case "large":
			body = []byte(`"` + strings.Repeat("a", relay.MaxMessage/2-2) + `"`)
		case "revoked":
			closeWith(relay.CloseRevoked)
			return
		}
		b, err := relay.Reply{ID: c.ID, Status: 200, Body: body}.Encode()
		if err != nil || conn.Send(life, b) != nil {
			return
		}
	}
}

// rig is a local relay in httptest and the keeper of a room at it that
// carries at most two channels, one per device key.
type rig struct {
	t      *testing.T
	key    *relay.MacKey
	h      *fakeHandler
	url    string // the relay
	room   string // the players' URL
	mu     sync.Mutex
	tamper func(toMac bool, frame []byte) [][]byte
}

func newRig(t *testing.T, opts ...func(*Host)) *rig {
	r := &rig{t: t}
	srv := httptest.NewServer(&devrelay.Server{
		Tamper: func(toMac bool, frame []byte) [][]byte {
			r.mu.Lock()
			f := r.tamper
			r.mu.Unlock()
			if f == nil {
				return [][]byte{frame}
			}
			return f(toMac, frame)
		}})
	t.Cleanup(srv.Close)
	r.keep("ws"+strings.TrimPrefix(srv.URL, "http"), opts...)
	return r
}

// keep keeps the rig's room at the relay url until the test ends.
func (r *rig) keep(url string, opts ...func(*Host)) {
	r.url, r.key, r.h = url, newMacKey(r.t), &fakeHandler{keys: map[string]bool{}}
	r.room = RoomURL(url, RoomID(RoomSecret(r.key, label)))
	h := testHost(url, r.key, r.h)
	h.wait = func(int) time.Duration { return 10 * time.Millisecond }
	for _, o := range opts {
		o(&h)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); KeepRoom(ctx, h) }()
	r.t.Cleanup(func() { cancel(); <-done })
}

// testHost is the host of the test's room at url; its waits never end by
// themselves.
func testHost(url string, key *relay.MacKey, h relay.Handler) Host {
	return Host{Name: "mac", Label: label,
		URL:  func(context.Context) (string, error) { return url, nil },
		Key:  func() (*relay.MacKey, error) { return key, nil },
		Room: Room{MaxChannels: 2, Handler: h},
		wait: func(int) time.Duration { return time.Hour }}
}

func newMacKey(t *testing.T) *relay.MacKey {
	t.Helper()
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// logTo gives a host its log lines in w.
func logTo(w io.Writer) func(*Host) {
	return func(h *Host) {
		h.Room.Log = w
		h.Logf = func(format string, args ...any) { fmt.Fprintf(w, format+"\n", args...) }
	}
}

// dialPlayer opens a player's socket to a room, before any handshake.
func dialPlayer(ctx context.Context, room string) (relay.Transport, error) {
	ws, _, err := websocket.Dial(ctx, room, nil)
	if err != nil {
		return nil, err
	}
	return NewPlayerSocket(ws), nil
}

// dialHost opens a host socket of key's room at the relay url.
func dialHost(ctx context.Context, url string, key *relay.MacKey) (*websocket.Conn, error) {
	secret := RoomSecret(key, label)
	ws, _, err := websocket.Dial(ctx, RoomURL(url, RoomID(secret))+"/host", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
	return ws, err
}

func (r *rig) setTamper(f func(toMac bool, frame []byte) [][]byte) {
	r.mu.Lock()
	r.tamper = f
	r.mu.Unlock()
}

func newDevice(t *testing.T) *ecdh.PrivateKey {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// dial connects a device, waiting while the Mac is not connected or busy.
func (r *rig) dial(k *ecdh.PrivateKey) (*relay.Conn, error) {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		tr, err := dialPlayer(ctx, r.room)
		var conn *relay.Conn
		if err == nil {
			conn, err = relay.Dial(ctx, tr, relay.ClientConfig{Key: k, MacKey: r.key.Public()})
		}
		cancel()
		var rej *relay.RejectError
		// Not connected yet, busy, or a device socket that a Mac socket
		// replacement closed: try again.
		retry := err != nil && (!errors.As(err, &rej) || rej.Code == relay.RejectBusy)
		if !retry || time.Now().After(deadline) {
			return conn, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (r *rig) open() *relay.Conn {
	r.t.Helper()
	k := newDevice(r.t)
	r.h.allow(k)
	conn, err := r.dial(k)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { conn.Close(context.Background(), relay.CloseNormal) })
	return conn
}

func send(t *testing.T, conn *relay.Conn, msg interface{ Encode() ([]byte, error) }) {
	t.Helper()
	b, err := msg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Send(context.Background(), b); err != nil {
		t.Fatal(err)
	}
}

func call(id uint64, op string) relay.Call { return relay.Call{ID: id, Op: op} }

func recv(t *testing.T, conn *relay.Conn) (relay.Reply, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	msg, err := conn.Recv(ctx)
	if err != nil {
		return relay.Reply{}, err
	}
	v, err := relay.DecodeChannelFromMac(msg)
	resp, ok := v.(relay.Reply)
	if err != nil || !ok {
		t.Fatalf("not a reply: %v", err)
	}
	return resp, nil
}

// recvEnd reads until the channel ends and returns its error.
func recvEnd(t *testing.T, conn *relay.Conn) error {
	t.Helper()
	for range 10 {
		if _, err := recv(t, conn); err != nil {
			return err
		}
	}
	t.Fatal("the channel did not end")
	return nil
}

// A device reaches the handler through the local relay; the Mac takes
// two channels, rejects a third as busy until one ends, and rejects an
// unknown key.
func TestLoop(t *testing.T) {
	r := newRig(t)
	a := r.open()
	send(t, a, call(1, "status"))
	resp, err := recv(t, a)
	if err != nil || resp.ID != 1 || resp.Status != 200 || string(resp.Body) != `"status"` {
		t.Fatalf("answer %+v, %v", resp, err)
	}
	b := r.open()

	third := newDevice(t)
	r.h.allow(third)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tr, err := dialPlayer(ctx, r.room)
	if err != nil {
		t.Fatal(err)
	}
	_, err = relay.Dial(ctx, tr, relay.ClientConfig{Key: third, MacKey: r.key.Public()})
	var rej *relay.RejectError
	if !errors.As(err, &rej) || rej.Code != relay.RejectBusy {
		t.Fatalf("third channel: %v", err)
	}
	// A device that leaves frees its slot (the relay's end frame).
	b.Close(context.Background(), relay.CloseNormal)
	c, err := r.dial(third)
	if err != nil {
		t.Fatalf("after a slot is free: %v", err)
	}
	send(t, c, call(1, "x"))
	if resp, err := recv(t, c); err != nil || resp.Status != 200 {
		t.Fatalf("third answer %+v, %v", resp, err)
	}
	c.Close(context.Background(), relay.CloseNormal)

	if _, err := r.dial(newDevice(t)); !errors.As(err, &rej) || rej.Code != relay.RejectUnknownKey {
		t.Fatalf("unknown key: %v", err)
	}
}

// When the host's socket ends, its channels end, and the keeper dials
// again.
func TestMacSocketLoss(t *testing.T) {
	log := &lockedBuffer{}
	// Pings every 20 ms: the loss line tells when the last one was
	// answered.
	r := newRig(t, logTo(log), func(h *Host) { h.Room.pingInterval = 20 * time.Millisecond })
	a := r.open()
	time.Sleep(200 * time.Millisecond)
	// Another host socket with the secret replaces the keeper's.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, err := dialHost(ctx, r.url, r.key)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := recvEnd(t, a); err == nil {
		t.Fatal("the channel survived the socket")
	}
	ws.CloseNow()
	// The keeper dials again and replaces the other socket.
	b := r.open()
	send(t, b, call(1, "again"))
	if resp, err := recv(t, b); err != nil || resp.Status != 200 {
		t.Fatalf("after redial %+v, %v", resp, err)
	}
	lost := regexp.MustCompile(`(?m)^mac: room connection lost at \d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ after \d+(\.\d+)?[a-z]+: (the relay closed it \(code \d+\)|read failed class=[a-z-]+); last ping answered 0s before$`)
	connected := regexp.MustCompile(`(?m)^mac: room connected at \d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`)
	if out := log.String(); !lost.MatchString(out) || len(connected.FindAllString(out, -1)) < 2 {
		t.Fatalf("log:\n%s", out)
	}
}

// lockedBuffer is a log sink for one test, safe for the connector's goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// dataFrames counts the data frames of one direction for a tamper hook.
func isData(frame []byte) bool {
	kind, _, ok := relay.Header(frame)
	return ok && kind == relay.KindData
}

// A hostile relay that drops, reorders or repeats frames ends the
// channel; a repeated call is never served twice.
func TestHostileRelay(t *testing.T) {
	// toMac data frames: the first is the confirmation, then calls.
	cases := []struct {
		name  string
		hook  func() func(bool, []byte) [][]byte
		calls int32
	}{
		{"drop", func() func(bool, []byte) [][]byte {
			n := 0
			return func(toMac bool, f []byte) [][]byte {
				if toMac && isData(f) {
					if n++; n == 2 {
						return nil
					}
				}
				return [][]byte{f}
			}
		}, 0},
		{"reorder", func() func(bool, []byte) [][]byte {
			n := 0
			var held []byte
			return func(toMac bool, f []byte) [][]byte {
				if toMac && isData(f) {
					switch n++; n {
					case 2:
						held = f
						return nil
					case 3:
						return [][]byte{f, held}
					}
				}
				return [][]byte{f}
			}
		}, 0},
		{"replay", func() func(bool, []byte) [][]byte {
			n := 0
			return func(toMac bool, f []byte) [][]byte {
				if toMac && isData(f) {
					if n++; n == 2 {
						return [][]byte{f, f}
					}
				}
				return [][]byte{f}
			}
		}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.setTamper(tc.hook())
			conn := r.open()
			send(t, conn, call(1, "a"))
			send(t, conn, call(2, "b"))
			if err := recvEnd(t, conn); err == nil {
				t.Fatal("the channel did not fail")
			}
			// A call the Mac took may still be on its way to the handler:
			// wait for it, then look for one more over 50 ms.
			testenv.Eventually(t, "the handler calls", 10*time.Second, func() bool { return r.h.calls.Load() >= tc.calls })
			time.Sleep(50 * time.Millisecond)
			if got := r.h.calls.Load(); got != tc.calls {
				t.Fatalf("handler calls %d, want %d", got, tc.calls)
			}
		})
	}
	t.Run("replay to device", func(t *testing.T) {
		r := newRig(t)
		conn := r.open()
		r.setTamper(func(toMac bool, f []byte) [][]byte {
			if !toMac && isData(f) {
				return [][]byte{f, f}
			}
			return [][]byte{f}
		})
		send(t, conn, call(1, "a"))
		if resp, err := recv(t, conn); err != nil || resp.ID != 1 {
			t.Fatalf("first copy %+v, %v", resp, err)
		}
		if _, err := recv(t, conn); !errors.Is(err, relay.ErrSequence) {
			t.Fatalf("repeated answer: %v", err)
		}
	})
}

// TestLastPong: the loss line's note before any ping was answered, and
// after one.
func TestLastPong(t *testing.T) {
	now := time.Unix(1e9, 0)
	l := &Live{live: liveness{now: func() time.Time { return now }}}
	if got := l.lastPong(); got != "; no ping answered" {
		t.Fatalf("before a ping = %q", got)
	}
	l.live.pong.Store(now.Add(-12 * time.Second).UnixNano())
	if got := l.lastPong(); got != "; last ping answered 12s before" {
		t.Fatalf("after a ping = %q", got)
	}
}
