package devrelay_test

import (
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
)

// hang bounds one step: an answer that takes longer is a hang. A local
// step takes milliseconds, but make race at a load average near 50 once
// took over 5 s to deliver a close, so the bound is wide.
const hang = 30 * time.Second

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), hang)
	t.Cleanup(cancel)
	return c
}

func status(err error, resp *http.Response) int {
	if err == nil || resp == nil {
		return 0
	}
	return resp.StatusCode
}

func frame(kind byte, id byte, body ...byte) []byte {
	var ch [relay.ChannelIDSize]byte
	ch[0] = id
	b := relay.EndFrame(ch)
	b[1] = kind
	return append(b, body...)
}

// Frames go between a player and the host by channel id; the relay ends the
// host's side when the player leaves, closes the player on the host's end
// frame, and refuses a used id, a first frame that is not a hello and a
// frame of another channel.
func TestRouting(t *testing.T) {
	base, _ := serveRooms(t)
	secret, room := roomSecret(t)
	host, _, err := dialHost(t, base, room, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer host.CloseNow()
	player := func() *websocket.Conn {
		t.Helper()
		p, _, err := dialPlayer(t, base, room)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.CloseNow() })
		return p
	}
	send := func(c *websocket.Conn, f []byte) {
		t.Helper()
		if err := c.Write(ctx(t), websocket.MessageBinary, f); err != nil {
			t.Fatal(err)
		}
	}
	gets := func(c *websocket.Conn, want []byte) {
		t.Helper()
		if _, got, err := c.Read(ctx(t)); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("got %x, %v; want %x", got, err, want)
		}
	}
	a := player()
	hello := frame(relay.KindClientHello, 1, 9)
	send(a, hello)
	gets(host, hello)
	send(host, frame(relay.KindData, 2, 1)) // no such channel: dropped
	reply := frame(relay.KindMacHello, 1, 7)
	send(host, reply)
	gets(a, reply)
	send(a, frame(relay.KindData, 3, 1))
	if got := closeOf(t, a); got != "PolicyViolation frame of another kind or channel" {
		t.Fatal(got)
	}
	gets(host, relay.EndFrame([16]byte{1}))

	b := player()
	send(b, frame(relay.KindData, 4, 1))
	if got := closeOf(t, b); got != "PolicyViolation the first frame must be a client hello" {
		t.Fatal(got)
	}

	c, dup := player(), player()
	send(c, frame(relay.KindClientHello, 5))
	gets(host, frame(relay.KindClientHello, 5))
	send(dup, frame(relay.KindClientHello, 5))
	if got := closeOf(t, dup); got != "PolicyViolation channel id in use" {
		t.Fatal(got)
	}
	send(host, relay.EndFrame([16]byte{5}))
	if _, _, err := c.Read(ctx(t)); err == nil {
		t.Fatal("the host's end frame did not close the player")
	}
}
