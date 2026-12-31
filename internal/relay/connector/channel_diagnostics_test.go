package connector

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

// Routing evidence is read separately: it must not change transport errors,
// cancellation, queue draining, or overload's existing close contract.
func TestChannelDiagnosticError(t *testing.T) {
	for _, socketEnd := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		s := &socket{ctx: ctx}
		c := newChannel(s, [relay.ChannelIDSize]byte{})
		if c.DiagnosticError() != nil {
			t.Fatal("live channel has an end cause")
		}
		want := relay.ErrRelayEnd
		if socketEnd {
			cancel()
			want = relay.ErrRelaySocketEnd
		} else {
			c.end(false)
		}
		if got := c.DiagnosticError(); !errors.Is(got, want) {
			t.Fatalf("cause=%v want=%v", got, want)
		}
		if _, err := c.Recv(context.Background()); !errors.Is(err, relay.ErrClosed) {
			t.Fatalf("I/O behavior changed: %v", err)
		}
		cancel()
	}
}

// Cancellation and diagnostic reads must work while queue cleanup is
// blocked. The held mutex is the barrier, not a sleep or scheduler guess.
func TestChannelCancelWhileQueueLocked(t *testing.T) {
	for _, tell := range []bool{false, true} {
		name := "relay_end"
		if tell {
			name = "local_end"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := &socket{ctx: ctx, out: make(chan []byte, 1)}
			c := newChannel(s, [relay.ChannelIDSize]byte{})
			c.qmu.Lock()
			started, ended := make(chan struct{}), make(chan struct{})
			var diagnosticDone chan struct{}
			defer func() {
				c.qmu.Unlock()
				<-ended
				if diagnosticDone != nil {
					<-diagnosticDone
				}
			}()
			go func() {
				defer close(ended)
				close(started)
				c.end(tell)
			}()
			<-started
			for _, done := range []<-chan struct{}{c.life.Done(), c.serve.Done()} {
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("queue lock prevented cancellation")
				}
			}
			select {
			case <-ended:
				t.Fatal("queue cleanup crossed the held barrier")
			default:
			}
			if _, err := c.Recv(ctx); !errors.Is(err, relay.ErrClosed) {
				t.Fatalf("canceled transport read = %v", err)
			}
			diagnostic := make(chan error, 1)
			diagnosticDone = make(chan struct{})
			go func() {
				defer close(diagnosticDone)
				diagnostic <- c.DiagnosticError()
			}()
			select {
			case got := <-diagnostic:
				if (!tell && !errors.Is(got, relay.ErrRelayEnd)) || (tell && got != nil) {
					t.Fatalf("diagnostic end = %v; tell=%v", got, tell)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("queue lock prevented diagnostic read")
			}
		})
	}
}
