package connector

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
)

// echo serves a room's channels: any key, each message sent back.
type echo struct{}

func (echo) AuthorizeRelay(context.Context, []byte) (func(), error) { return nil, nil }

func (echo) ServeChannel(life context.Context, conn *relay.Conn) {
	for {
		msg, err := conn.Recv(life)
		if err != nil {
			return
		}
		if conn.Send(life, msg) != nil {
			return
		}
	}
}

// wsTransport is a player's socket as a relay.Transport.
type wsTransport struct{ c *websocket.Conn }

func (w wsTransport) Send(ctx context.Context, f []byte) error {
	return w.c.Write(ctx, websocket.MessageBinary, f)
}

func (w wsTransport) Recv(ctx context.Context) ([]byte, error) {
	_, b, err := w.c.Read(ctx)
	return b, err
}

func (w wsTransport) Close() error { return w.c.CloseNow() }

// A table room through the Cloudflare relay run by `wrangler dev`: the
// host's socket served by ServeRoom, a player's channel end to end, the
// drain, and the refusals' reasons.
func TestCloudflareWorkerRooms(t *testing.T) {
	dir := os.Getenv("CUEJACK_RELAY_WORKER_DIR")
	if dir == "" {
		t.Skip("CUEJACK_RELAY_WORKER_DIR is not set (make relay-test sets it)")
	}
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := startWrangler(t, dir)
	raw := make([]byte, 32)
	rand.Read(raw)
	secret := base64.RawURLEncoding.EncodeToString(raw)
	room := base + "/v1/table/" + devrelay.RoomOf(secret)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	refused := func(want string) {
		t.Helper()
		_, resp, err := websocket.Dial(ctx, room, nil)
		if err == nil || resp == nil {
			t.Fatalf("a player was admitted: %v", err)
		}
		b, _ := io.ReadAll(resp.Body)
		if got := resp.Status[:3] + " " + strings.TrimSpace(string(b)); got != want {
			t.Fatalf("refusal %q, want %q", got, want)
		}
	}
	refused("503 host away")
	if _, resp, err := websocket.Dial(ctx, room+"/host", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret[1:] + "A"}}}); err == nil || resp.StatusCode != 401 {
		t.Fatalf("another secret: %v", err)
	}
	ws, _, err := websocket.Dial(ctx, room+"/host", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
	if err != nil {
		t.Fatal(err)
	}
	drain := make(chan struct{})
	served := make(chan struct{})
	go func() {
		defer close(served)
		ServeRoom(ctx, ws, Room{Key: key, Protocol: "cuejack-table/v1", MaxChannels: 48, Handler: echo{}, Drain: drain})
	}()

	player := func() (*relay.Conn, *websocket.Conn) {
		t.Helper()
		c, _, err := websocket.Dial(ctx, room, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadLimit(relay.MaxFrame)
		conn, err := relay.Dial(ctx, wsTransport{c}, relay.ClientConfig{Key: newDevice(t), MacKey: key.Public(), Protocol: "cuejack-table/v1"})
		if err != nil {
			t.Fatal(err)
		}
		return conn, c
	}
	a, _ := player()
	b, _ := player()
	for _, c := range []*relay.Conn{a, b} {
		big := make([]byte, 200<<10)
		rand.Read(big)
		if err := c.Send(ctx, big); err != nil {
			t.Fatal(err)
		}
		if got, err := c.Recv(ctx); err != nil || string(got) != string(big) {
			t.Fatalf("echo: %d bytes, %v", len(got), err)
		}
	}
	a.Close(ctx, relay.CloseNormal)

	// The drain closes the host socket; the player's socket closes with
	// the reason.
	close(drain)
	<-served
	_, err = b.Recv(ctx)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != websocket.StatusGoingAway || ce.Reason != "host away" {
		t.Fatalf("the player's channel after the room: %v", err)
	}
	refused("503 host away")
}
