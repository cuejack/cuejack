package connector

import (
	"context"
	"crypto/ecdh"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

// deviceEnd is the device's transport of one connector channel: its
// frames go into the channel's queue as the demux puts them; it reads
// the frames the Mac sends on the socket.
type deviceEnd struct {
	c   *channel
	out chan []byte
}

func (d deviceEnd) Send(_ context.Context, f []byte) error { d.c.offer(f); return nil }
func (d deviceEnd) Recv(ctx context.Context) ([]byte, error) {
	select {
	case f := <-d.out:
		return f, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (d deviceEnd) Close() error { return nil }

// Authenticated calls are still queued when the relay's end (KindEnd)
// comes. Rounds make a random pick of a queued frame show.
func TestNoFrameAfterEnd(t *testing.T) {
	mac, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for round := range 20 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		s := &socket{room: &Room{}, ctx: ctx, channels: map[[relay.ChannelIDSize]byte]*channel{}, out: make(chan []byte, 64)}
		c := newChannel(s, [relay.ChannelIDSize]byte{byte(round)})
		accepted := make(chan *relay.Conn, 1)
		go func() {
			conn, err := relay.Accept(c.serve, c, relay.MacConfig{Key: mac, Authorize: func(*ecdh.PublicKey) error { return nil }})
			if err == nil {
				accepted <- conn
			}
			close(accepted)
		}()
		dev, err := relay.Dial(ctx, deviceEnd{c, s.out}, relay.ClientConfig{Key: newDevice(t), MacKey: mac.Public()})
		if err != nil {
			t.Fatal(err)
		}
		conn := <-accepted
		if conn == nil {
			t.Fatal("no channel")
		}
		for id := uint64(1); id <= 30; id++ {
			b, _ := relay.Call{ID: id, Op: "status.read"}.Encode()
			if err := dev.Send(ctx, b); err != nil {
				t.Fatal(err)
			}
		}
		c.end(false) // KindEnd from the relay
		for range 30 {
			if msg, err := conn.Recv(ctx); err == nil {
				t.Fatalf("round %d: a frame was delivered after the channel ended: %d bytes", round, len(msg))
			}
		}
		if c.queued != 0 || len(c.in) != 0 {
			t.Fatalf("round %d: %d frames, %d bytes kept after the end", round, len(c.in), c.queued)
		}
		cancel()
	}
}
