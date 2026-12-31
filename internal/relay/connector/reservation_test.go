package connector

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/cuejack/cuejack/internal/relay"
)

type reservedHandler struct {
	started, stopped, finish chan struct{}
	released                 atomic.Int32
}

func (h *reservedHandler) AuthorizeRelay(context.Context, []byte) (func(), error) {
	return func() { h.released.Add(1) }, nil
}

func (h *reservedHandler) ServeChannel(ctx context.Context, _ *relay.Conn) {
	close(h.started)
	<-ctx.Done()
	close(h.stopped)
	<-h.finish
}

// channelDevice carries a real Noise handshake over a synthetic socket.
// A failed confirmation ends the transport before any handler starts.
type channelDevice struct {
	s          *socket
	c          *channel
	done       chan struct{}
	cutConfirm bool
	sent       int
}

func (p *channelDevice) Send(_ context.Context, frame []byte) error {
	if p.c == nil {
		_, id, _ := relay.Header(frame)
		p.c = newChannel(p.s, id)
		p.s.channels[id] = p.c
		go func() { defer close(p.done); p.c.run() }()
	}
	p.sent++
	if p.cutConfirm && p.sent == 2 {
		return errors.New("confirmation cut")
	}
	p.c.offer(frame)
	return nil
}

func (p *channelDevice) Recv(ctx context.Context) ([]byte, error) {
	select {
	case f := <-p.s.out:
		return f, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *channelDevice) Close() error { p.c.end(false); return nil }

func TestChannelReservationLifetime(t *testing.T) {
	for _, cut := range []bool{true, false} {
		name := "handler cancellation"
		if cut {
			name = "failed confirmation"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				key, err := relay.LoadOrCreateMacKey(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				h := &reservedHandler{started: make(chan struct{}), stopped: make(chan struct{}), finish: make(chan struct{})}
				s := &socket{room: &Room{Key: key, Handler: h}, ctx: context.Background(),
					channels: map[[relay.ChannelIDSize]byte]*channel{}, out: make(chan []byte, 16)}
				p := &channelDevice{s: s, done: make(chan struct{}), cutConfirm: cut}
				defer func() {
					close(h.finish)
					p.Close()
					<-p.done
				}()
				_, err = relay.Dial(context.Background(), p, relay.ClientConfig{Key: newDevice(t), MacKey: key.Public()})
				if cut {
					if err == nil {
						t.Fatal("the cut confirmation succeeded")
					}
					<-p.done
					select {
					case <-h.started:
						t.Fatal("a failed handshake started a handler")
					default:
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					<-h.started
					p.c.stopServe(relay.ErrOverload)
					<-h.stopped
					synctest.Wait()
					if n := h.released.Load(); n != 0 || p.c.life.Err() != nil {
						t.Fatalf("reservation or transport ended before the handler: releases=%d, life=%v", n, p.c.life.Err())
					}
					// Let the handler finish; its reservation belongs to run's
					// exit, not to the earlier cancellation.
					h.finish <- struct{}{}
					<-p.done
				}
				if n := h.released.Load(); n != 1 {
					t.Fatalf("reservation released %d times", n)
				}
			})
		})
	}
}

// A device declines its verified handshake (a race's loser).
func TestUnconfirmedGivesNoChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key, err := relay.LoadOrCreateMacKey(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		h := &reservedHandler{started: make(chan struct{}), stopped: make(chan struct{}), finish: make(chan struct{})}
		defer close(h.finish)
		s := &socket{room: &Room{Key: key, Handler: h}, ctx: context.Background(),
			channels: map[[relay.ChannelIDSize]byte]*channel{}, out: make(chan []byte, 16)}
		p := &channelDevice{s: s, done: make(chan struct{})}
		asked := 0
		_, err = relay.Dial(context.Background(), p, relay.ClientConfig{Key: newDevice(t), MacKey: key.Public(),
			Confirm: func() bool { asked++; return false }})
		if !errors.Is(err, relay.ErrUnconfirmed) || asked != 1 {
			t.Fatalf("Dial = %v, asked %d", err, asked)
		}
		<-p.done
		select {
		case <-h.started:
			t.Fatal("an unconfirmed handshake started a handler")
		default:
		}
		if p.sent != 1 {
			t.Fatalf("the device sent %d frames, want the hello only", p.sent)
		}
		if n := h.released.Load(); n != 1 {
			t.Fatalf("reservation released %d times", n)
		}
	})
}
