package connector

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
)

// A relay floods distinct client hellos and takes none of the Mac's
// frames.
func TestControlWriteBound(t *testing.T) {
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dropped := make(chan int, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			for {
				if _, _, err := ws.Read(context.Background()); err != nil {
					return
				}
			}
		}()
		sent := 0
		for ; sent < 258; sent++ {
			hello := make([]byte, 114)
			hello[0], hello[1] = relay.Version, relay.KindClientHello
			rand.Read(hello[2:])
			if ws.Write(context.Background(), websocket.MessageBinary, hello) != nil {
				break
			}
		}
		select {
		case <-closed:
			dropped <- sent
		case <-time.After(5 * time.Second):
			dropped <- -1
		}
	}))
	defer srv.Close()
	before := runtime.NumGoroutine()
	stall := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h := testHost("ws"+strings.TrimPrefix(srv.URL, "http"), key, &fakeHandler{keys: map[string]bool{}})
	h.Room.stall = stall
	go func() { defer close(done); KeepRoom(ctx, h) }()
	if n := <-dropped; n < 0 {
		t.Fatal("the Mac kept the socket of a relay that takes no frames")
	}
	// The socket's writer, reader and channels end; nothing waits for the
	// relay any more.
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before+8 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+8 {
		t.Fatalf("%d goroutines after the drop, %d before", n, before)
	}
	cancel()
	<-done
	close(stall)
}
