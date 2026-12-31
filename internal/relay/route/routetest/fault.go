// Package routetest has the fault transport of the route tests: a
// synthetic candidate with scripted delays, failures and late results.
// Its timers are the time package's, so a test in a testing/synctest
// bubble runs it on the fake clock.
package routetest

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
)

// Hang is a delay that no race outlives: a black hole.
const Hang = 24 * time.Hour

// ErrUnconfirmed is what an attempt returns when it did not get the
// claim. It stands for relay.ErrUnconfirmed.
var ErrUnconfirmed = errors.New("routetest: closed unconfirmed")

// A Fault is one scripted route. Set the fields before the first race;
// one Fault can be a candidate of several races.
type Fault struct {
	Kind route.Kind
	Host string
	// Connect is the time to the verified handshake.
	Connect time.Duration
	// Err, when set, is the attempt's failure after Connect.
	Err error
	// Late makes the attempt deaf to its context: its result comes
	// anyway, after the scripted times.
	Late bool
	// Transit is the time between the claim and the moment the peer has
	// the confirmation.
	Transit time.Duration
	// TransitErr, when set, is the failure after the claim: the
	// confirmation did not reach the peer.
	TransitErr error
	// NoGate makes the attempt return a channel without asking for the
	// claim: a dialer that forgot the gate.
	NoGate bool
	// Cleanup is how long the attempt takes to return after its context
	// ended (a bounded cleanup).
	Cleanup time.Duration
	// CloseTime is how long a channel's Close takes.
	CloseTime time.Duration
	// Panic, when set, is the value the attempt panics with after Connect.
	Panic any

	mu    sync.Mutex
	stats Stats
}

// Stats counts what happened on a Fault, over all its races.
type Stats struct {
	// Started and Ended count Dial calls and their returns.
	Started, Ended int
	// Verified counts handshakes that reached the claim.
	Verified int
	// Confirmed counts channels the peer installed: the claim was given
	// and the confirmation arrived.
	Confirmed int
	// Unconfirmed counts verified handshakes that closed without the claim.
	Unconfirmed int
	// Open counts confirmed channels whose Close did not return yet.
	Open int
}

// A Channel is a Fault's confirmed channel.
type Channel struct {
	f      *Fault
	once   sync.Once
	closed atomic.Bool
}

// Usable reports whether the channel can still carry a request: nobody
// called its Close.
func (c *Channel) Usable() bool { return !c.closed.Load() }

// Host is the host of the channel's route.
func (c *Channel) Host() string { return c.f.Host }

// Close ends the channel. A second call waits for the first and does
// nothing more.
func (c *Channel) Close() error {
	c.closed.Store(true)
	c.once.Do(func() {
		time.Sleep(c.f.CloseTime)
		c.f.count(func(s *Stats) { s.Open-- })
	})
	return nil
}

// Stats returns the counts so far.
func (f *Fault) Stats() Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats
}

func (f *Fault) count(change func(*Stats)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.stats)
}

// Candidate is the Fault as a race candidate.
func (f *Fault) Candidate() route.Candidate[*Channel] {
	return route.Candidate[*Channel]{Kind: f.Kind, Host: f.Host, Dial: f.dial}
}

func (f *Fault) dial(ctx context.Context, confirm func() bool) (*Channel, error) {
	f.count(func(s *Stats) { s.Started++ })
	defer f.count(func(s *Stats) { s.Ended++ })
	if err := f.wait(ctx, f.Connect); err != nil {
		return nil, err
	}
	if f.Panic != nil {
		panic(f.Panic)
	}
	if f.Err != nil {
		return nil, f.Err
	}
	if !f.NoGate {
		f.count(func(s *Stats) { s.Verified++ })
		if !confirm() {
			f.count(func(s *Stats) { s.Unconfirmed++ })
			return nil, ErrUnconfirmed
		}
		if err := f.wait(ctx, f.Transit); err != nil {
			return nil, err
		}
		if f.TransitErr != nil {
			return nil, f.TransitErr
		}
	}
	f.count(func(s *Stats) { s.Confirmed++; s.Open++ })
	return &Channel{f: f}, nil
}

// wait sleeps for d. It ends early with the context's error, unless the
// Fault is Late.
func (f *Fault) wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		if f.Late {
			return nil
		}
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	done := ctx.Done()
	if f.Late {
		done = nil
	}
	select {
	case <-t.C:
		return nil
	case <-done:
		time.Sleep(f.Cleanup)
		return context.Cause(ctx)
	}
}
