package connector

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/relay"
)

func TestInboundBound(t *testing.T) {
	for _, test := range []struct {
		name string
		size int
		fits int
	}{{"frames", 100, inboundFrames}, {"bytes", relay.MaxFrame, inboundBytes / relay.MaxFrame}} {
		t.Run(test.name, func(t *testing.T) {
			cfg := &Room{diagnostics: newHandshakeLog()}
			s := &socket{room: cfg, ctx: context.Background(), channels: map[[relay.ChannelIDSize]byte]*channel{}, out: make(chan []byte, 8)}
			c := newChannel(s, [relay.ChannelIDSize]byte{})
			frame := make([]byte, test.size)
			for range test.fits {
				c.offer(frame)
			}
			if c.serve.Err() != nil || len(c.in) != test.fits {
				t.Fatalf("within the bound: %v, %d queued", c.serve.Err(), len(c.in))
			}
			c.offer(frame) // never waits
			if !errors.Is(context.Cause(c.serve), relay.ErrOverload) {
				t.Fatalf("cause = %v", context.Cause(c.serve))
			}
			if c.life.Err() != nil {
				t.Fatal("the transport ended with the overload; the handler could not send its close")
			}
			c.offer(frame)
			if len(c.in) != test.fits {
				t.Fatalf("a frame after the overload was queued: %d", len(c.in))
			}
			select {
			case line := <-cfg.diagnostics.lines:
				if !strings.Contains(line, "sent more than it read") {
					t.Fatalf("line = %q", line)
				}
			default:
				t.Fatal("no diagnostic line")
			}
			// Reading frees the bytes.
			if _, err := c.Recv(context.Background()); err != nil || c.queued != (test.fits-1)*test.size {
				t.Fatalf("after a read: %v, %d bytes", err, c.queued)
			}
		})
	}
}
