package local

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	ownerrelay "github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
)

const deadRelay = "ws://127.0.0.1:1"

// testRoom is a hosted room that nothing in the ledger needs.
func testRoom(t *testing.T) *hostedRoom {
	t.Helper()
	key, err := ownerrelay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := newHostedRoom("test", "test", io.Discard)
	h.need = func(context.Context) (bool, error) { return false, nil }
	h.relay = func(context.Context) (string, error) { return deadRelay, nil }
	h.key = func(context.Context) (*ownerrelay.MacKey, error) { return key, nil }
	h.room = connector.Room{Protocol: ownerrelay.ProtocolV2, MaxChannels: roomChannels}
	return h
}

// openAttempt makes h's current attempt an open one at url; its drain ends
// only with the test.
func openAttempt(h *hostedRoom, url string) *roomAttempt {
	a := &roomAttempt{url: url, open: true, drain: make(chan struct{}), cancel: func() {}}
	h.cur, h.last = a, make(chan struct{})
	return a
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func startRoom(t *testing.T, h *hostedRoom) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

// The keeper closes a room that nothing needs: first it is no longer the
// current one, so a caller that comes during the drain waits for the next.
func TestRoomRetiredBeforeItDrains(t *testing.T) {
	t.Parallel()
	h := testRoom(t)
	a := openAttempt(h, deadRelay)
	h.step(context.Background())
	if !isClosed(a.drain) || h.cur != nil {
		t.Fatal("the room stays without a need")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := h.Open(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a caller during the drain: %v", err)
	}
}

// A caller that came before the decision keeps the room: it holds it still,
// or it stored its need after the keeper read the ledger.
func TestRoomHeldAtTheDecision(t *testing.T) {
	t.Parallel()
	h := testRoom(t)
	a := openAttempt(h, deadRelay)
	var release func()
	h.need = func(ctx context.Context) (bool, error) {
		_, done, err := h.Open(ctx)
		release = done
		return false, err
	}
	h.step(context.Background())
	// The caller holds the room also after its wake was taken.
	<-h.wake
	h.need = func(context.Context) (bool, error) { return false, nil }
	h.step(context.Background())
	if h.cur != a || isClosed(a.drain) {
		t.Fatal("closed under a caller")
	}
	release()
	h.need = func(ctx context.Context) (bool, error) {
		<-h.wake // the caller's wakes until now
		_, done, err := h.Open(ctx)
		if err == nil {
			done()
		}
		return false, err // read before the caller stored its need
	}
	h.step(context.Background())
	if h.cur != a || isClosed(a.drain) {
		t.Fatal("closed on a read older than the caller's need")
	}
}

// What the keeper cannot read changes nothing: the ledger, or the relay
// setting. The need alone decides whether the direct path serves.
func TestRoomReadFails(t *testing.T) {
	t.Parallel()
	h := testRoom(t)
	a := openAttempt(h, deadRelay)
	h.need = func(context.Context) (bool, error) { return false, io.ErrUnexpectedEOF }
	h.step(context.Background())
	h.need = func(context.Context) (bool, error) { return true, nil }
	h.relay = func(context.Context) (string, error) { return "", io.ErrUnexpectedEOF }
	h.step(context.Background())
	if h.cur != a || isClosed(a.drain) || !h.hosted.Load() {
		t.Fatal("a failed read changed the room")
	}
	h.need = func(context.Context) (bool, error) { return false, nil }
	h.step(context.Background())
	if h.cur != nil || h.hosted.Load() {
		t.Fatal("a room without a need waits for the relay setting")
	}
}

// The relay setting moves while a caller waits for the old relay: it gets the
// room at the new one.
func TestOpenFollowsTheSetting(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	old := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer old.Close()
	next := httptest.NewServer(&devrelay.Server{})
	defer next.Close()
	var setting atomic.Value
	setting.Store("ws://" + old.Listener.Addr().String())
	h := testRoom(t)
	h.relay = func(context.Context) (string, error) { return setting.Load().(string), nil }
	startRoom(t, h)
	type opened struct {
		url string
		err error
	}
	got := make(chan opened, 1)
	go func() {
		url, done, err := h.Open(context.Background())
		if done != nil {
			done()
		}
		got <- opened{url, err}
	}()
	<-started
	want := "ws://" + next.Listener.Addr().String()
	setting.Store(want)
	h.Wake()
	if o := <-got; o.err != nil || o.url != want {
		t.Fatalf("opened %q, %v; want %q", o.url, o.err, want)
	}
}

// The bound of Open starts at the call: a slow read of the setting is in it.
func TestOpenBound(t *testing.T) {
	t.Parallel()
	h := testRoom(t)
	h.relay = func(ctx context.Context) (string, error) {
		if d, ok := ctx.Deadline(); !ok || time.Until(d) > roomOpenWait {
			t.Error("the setting is read without the bound")
		}
		return "", io.ErrUnexpectedEOF
	}
	if _, done, err := h.Open(context.Background()); err == nil || done != nil || h.holds != 0 {
		t.Fatalf("%v, %d holds", err, h.holds)
	}
}
