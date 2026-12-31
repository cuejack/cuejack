package connector

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/testenv"
)

// Probes that hold for the socket and its channels.

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	testenv.Eventually(t, what, 2*time.Second, f)
}

// stacks counts the goroutines whose stack names fn.
func stacks(fn string) int {
	b := make([]byte, 4<<20)
	return strings.Count(string(b[:runtime.Stack(b, true)]), fn)
}

type allowAll struct{}

func (allowAll) AuthorizeRelay(context.Context, []byte) (func(), error) { return nil, nil }
func (allowAll) ServeChannel(context.Context, *relay.Conn)              {}

type captureHello struct {
	first chan []byte
	stop  chan struct{}
	once  sync.Once
}

func (c *captureHello) Send(ctx context.Context, f []byte) error {
	select {
	case c.first <- f:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *captureHello) Recv(ctx context.Context) ([]byte, error) {
	select {
	case <-c.stop:
		return nil, relay.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *captureHello) Close() error { c.once.Do(func() { close(c.stop) }); return nil }

// A relay that takes no frames replays a valid hello and ends the channel,
// again and again: each end cancels every wait of the channel, and its slot is
// free only after its goroutines exit, so nothing stays behind.
func TestChannelEndWhileSendBlocked(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	capT := &captureHello{first: make(chan []byte, 1), stop: make(chan struct{})}
	capDone := make(chan struct{})
	go func() {
		defer close(capDone)
		relay.Dial(ctx, capT, relay.ClientConfig{Key: newDevice(t), MacKey: key.Public()})
	}()
	hello := <-capT.first
	capT.Close()
	<-capDone
	_, id, _ := relay.Header(hello)
	peer := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := websocket.Accept(w, r, nil); err == nil {
			peer <- c
		}
	}))
	defer srv.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	remote := <-peer
	defer remote.CloseNow()
	// Hold the socket's writer: the Mac's writes never leave.
	held, err := ws.Writer(ctx, websocket.MessageBinary)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Room{Key: key, MaxChannels: 2, Handler: allowAll{}, Log: io.Discard, pingInterval: time.Hour}
	finished := make(chan struct{})
	go func() { defer close(finished); serveSocket(ctx, ws, cfg) }()
	defer func() { cancel(); held.Close(); ws.CloseNow(); <-finished }()
	for i := 1; i <= 97; i++ {
		if err := remote.Write(ctx, websocket.MessageBinary, hello); err != nil {
			t.Fatal(err)
		}
		select {
		case <-finished:
			t.Fatalf("the socket ended at cycle %d", i)
		default:
		}
		waitFor(t, "the channel waits", func() bool {
			return stacks("connector.(*channel).Send(")+stacks("connector.(*channel).Recv(") >= 1
		})
		if err := remote.Write(ctx, websocket.MessageBinary, relay.EndFrame(id)); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the ended channel's goroutines exit", func() bool { return stacks("connector.(*channel).run(") == 0 })
	}
	if n := stacks("connector.(*channel).Send("); n != 0 {
		t.Fatalf("%d channel sends still blocked", n)
	}
}

// Goroutines per channel stay fixed across churn: channels opened,
// used and ended (closed, dropped, or ended by the relay) leave no
// goroutine behind, and at most two channels live at once.
func TestChannelChurnGoroutines(t *testing.T) {
	r := newRig(t)
	conn := r.open()
	if resp, err := (func() (relay.Reply, error) { send(t, conn, call(1, "a")); return recv(t, conn) })(); err != nil || resp.Status != 200 {
		t.Fatal(resp, err)
	}
	conn.Close(context.Background(), relay.CloseNormal)
	waitFor(t, "the first channel ends", func() bool { return stacks("connector.(*channel).run(") == 0 })
	base := runtime.NumGoroutine()
	for i := range 30 {
		k := newDevice(t)
		r.h.allow(k)
		c, err := r.dial(k)
		if err != nil {
			t.Fatal(err)
		}
		send(t, c, call(1, "a"))
		if resp, err := recv(t, c); err != nil || resp.Status != 200 {
			t.Fatal(resp, err)
		}
		if n := stacks("connector.(*channel).run("); n > 2 {
			t.Fatalf("%d channel goroutines", n)
		}
		switch i % 3 {
		case 0:
			c.Close(context.Background(), relay.CloseNormal)
		case 1:
			send(t, c, call(2, "block")) // a call open when the device leaves
			c.Close(context.Background(), relay.CloseNormal)
		case 2:
			send(t, c, relay.Ping{N: 1}) // a protocol error of the stub: the Mac closes
			recvEnd(t, c)
		}
		waitFor(t, "the channel's goroutines exit", func() bool { return stacks("connector.(*channel).run(") == 0 })
	}
	waitFor(t, "no goroutine left behind", func() bool { return runtime.NumGoroutine() <= base+2 })
	if n := stacks("connector.(*fakeHandler).ServeChannel("); n != 0 {
		t.Fatalf("%d channel handlers left", n)
	}
}

// Two ended channels whose handlers have not returned keep a third device
// busy.
func TestAdmissionUntilGoroutinesExit(t *testing.T) {
	r := newRig(t)
	r.h.stuck = make(chan struct{})
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(r.h.stuck) }) }) // before the rig's cleanup
	for i := range 2 {
		c := r.open()
		send(t, c, call(1, "stuck"))
		waitFor(t, "the handler runs", func() bool { return r.h.calls.Load() == int32(i+1) })
		c.Close(context.Background(), relay.CloseNormal)
	}
	k := newDevice(t)
	r.h.allow(k)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tr, err := dialPlayer(ctx, r.room)
	if err != nil {
		t.Fatal(err)
	}
	var rej *relay.RejectError
	if _, err := relay.Dial(ctx, tr, relay.ClientConfig{Key: k, MacKey: r.key.Public()}); !errors.As(err, &rej) || rej.Code != relay.RejectBusy {
		t.Fatalf("a third channel while two channels' goroutines live: %v", err)
	}
	release.Do(func() { close(r.h.stuck) })
	if _, err := r.dial(k); err != nil {
		t.Fatalf("after the handlers returned: %v", err)
	}
}
