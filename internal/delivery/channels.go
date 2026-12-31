package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// The channels' pusher (remote-channels.md).

// PushOptions shape the channels' pusher; zero values are the defaults.
type PushOptions struct {
	// FirstRetry is the wait after the first failed push; each later wait
	// doubles (10 s).
	FirstRetry time.Duration
	// Attempts bound the pushes of one digest (8); Horizon bounds its age
	// (1 h), also across daemon restarts.
	Attempts int
	Horizon  time.Duration
	// Timeout bounds one push (10 s).
	Timeout time.Duration
}

type channels struct {
	ctx     context.Context
	store   *task.Store
	webhook Webhook
	opt     PushOptions
	log     io.Writer

	mu     sync.Mutex
	outbox map[string]*outgoing
	// ending are the terminated envelopes in flight or waiting for their
	// next attempt, by subscription id (terminations).
	ending map[string]*ending
	// pushes are the outbox's running pushes; Run waits for them.
	pushes sync.WaitGroup
}

func newChannels(ctx context.Context, store *task.Store, webhook Webhook, opt PushOptions, log io.Writer) *channels {
	if opt.FirstRetry == 0 {
		opt.FirstRetry = 10 * time.Second
	}
	if opt.Attempts == 0 {
		opt.Attempts = 8
	}
	if opt.Horizon == 0 {
		opt.Horizon = time.Hour
	}
	if opt.Timeout == 0 {
		opt.Timeout = 10 * time.Second
	}
	return &channels{ctx: ctx, store: store, webhook: webhook, opt: opt, log: log, outbox: map[string]*outgoing{}, ending: map[string]*ending{}}
}

// Name is the binding prefix of joined handles.
func (c *channels) Name() string                       { return strings.TrimSuffix(task.JoinedPrefix, ":") }
func (c *channels) Kind() harness.Kind                 { return harness.Push }
func (c *channels) CheckAddress(json.RawMessage) error { return nil }

// Open finds the handle's subscription; without one (it ended or expired)
// its notices wait for pull.
func (c *channels) Open(ctx context.Context, t harness.Target) (harness.Session, error) {
	sub, err := c.store.ActiveSubscription(ctx, t.Originator)
	if errors.Is(err, task.ErrNotFound) {
		return nil, errors.New("no channel subscription; read notices with the notices tool")
	}
	if err != nil {
		return nil, err
	}
	return &channelSession{c: c, sub: sub}, nil
}

type channelSession struct {
	c   *channels
	sub task.Subscription
}

// Ready: a connected agent's platform takes pushes at any time, so the
// session is always idle.
func (s *channelSession) Ready(context.Context) (bool, error) { return true, nil }
func (s *channelSession) Close()                              {}

// Send puts the digest in the outbox, once per subscription and digest.
// The push is bound to the digest's incarnation it reads now.
func (s *channelSession) Send(ctx context.Context, d harness.Delivery) error {
	dg, err := s.c.store.DigestByID(ctx, d.ID)
	if err != nil {
		return err
	}
	s.c.enqueue(s.sub, dg.Sequence, d.ID, time.Now())
	return nil
}

// errPushing: the push has not ended; the receipt is unknown until then.
var errPushing = errors.New("the push is not done")

// Received reads the ledger: the outbox records a push's end there (the
// digest delivered, or withdrawn), never in memory. A digest still open
// that the outbox does not push (after a restart) is pushed again under its
// id while it is within the horizon, else withdrawn.
func (s *channelSession) Received(ctx context.Context, id string) (bool, error) {
	c := s.c
	c.mu.Lock()
	o := c.outbox[outboxKey(s.sub.ID, id)]
	var status error = errPushing
	if o != nil && o.last != "" {
		status = fmt.Errorf("%w (attempt %d: %s)", errPushing, o.attempts, o.last)
	}
	c.mu.Unlock()
	if o != nil {
		return false, status
	}
	dg, err := c.store.DigestByID(ctx, id)
	switch {
	case err != nil:
		return false, err
	case dg.Phase == task.DigestDelivered:
		return true, nil
	case dg.Phase != task.DigestSending:
		return false, nil
	}
	created, _ := time.Parse(time.RFC3339Nano, dg.CreatedAt)
	if time.Since(created) > c.opt.Horizon {
		c.withdraw(ctx, id, dg.Sequence, "it was not pushed within "+c.opt.Horizon.String())
		return false, nil
	}
	c.enqueue(s.sub, dg.Sequence, id, created)
	return false, errPushing
}

// outgoing is one push in the outbox: its timer state only. What it may do
// and its text are read from the ledger before each attempt.
type outgoing struct {
	sub        string // the subscription it was made for
	sequence   int64  // the digest's incarnation it was made for
	originator string
	digest     string
	at         time.Time
	attempts   int
	last       string
}

// outboxKey keys a push by its subscription and digest, so a push for an
// ended subscription never stands for a later one's push of the same
// digest.
func outboxKey(sub, digest string) string { return sub + "\n" + digest }

func (c *channels) enqueue(sub task.Subscription, sequence int64, digest string, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := outboxKey(sub.ID, digest)
	if c.outbox[key] != nil {
		return
	}
	o := &outgoing{sub: sub.ID, sequence: sequence, originator: sub.Originator, digest: digest, at: at}
	c.outbox[key] = o
	c.pushes.Go(func() {
		c.push(o)
		c.mu.Lock()
		delete(c.outbox, key)
		c.mu.Unlock()
	})
}

// errDropped: the ledger says the push is no longer wanted.
var errDropped = errors.New("dropped")

// push pushes one digest until the target takes it, refuses it, the bound
// is reached, or the ledger no longer wants it. Each end is recorded in
// the ledger: delivered, or withdrawn (closed without delivery; its
// notices stay for pull and no restart pushes it again).
func (c *channels) push(o *outgoing) {
	wait := c.opt.FirstRetry
	for {
		err := c.attempt(o)
		c.mu.Lock()
		o.attempts++
		if err != nil {
			o.last = err.Error()
		}
		attempts, last := o.attempts, o.last
		c.mu.Unlock()
		if errors.Is(err, errDropped) {
			return
		}
		// A known answer is recorded even while the daemon stops, within a
		// short bound of its own; only an unknown one waits for the next
		// daemon.
		record, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), recordTimeout)
		switch {
		case err == nil:
			if err := c.store.DeliverIncarnation(record, o.originator, o.digest, o.sequence); err != nil {
				c.logf("digest %s: %v", o.digest, err)
			}
			if err := c.store.Pushed(record, o.sub, time.Now()); err != nil {
				c.logf("digest %s: %v", o.digest, err)
			}
			cancel()
			return
		case errors.Is(err, harness.ErrRejected) || c.ctx.Err() == nil && (attempts >= c.opt.Attempts || time.Since(o.at) > c.opt.Horizon):
			c.logf("digest %s to subscription %s gave up after %d attempts: %s", o.digest, o.sub, attempts, last)
			c.withdraw(record, o.digest, o.sequence, "the push gave up: "+last)
			cancel()
			return
		}
		cancel()
		if c.ctx.Err() != nil {
			// The daemon stops with the outcome unknown: the digest stays
			// open, and the next daemon pushes it again within the horizon.
			return
		}
		select {
		case <-c.ctx.Done():
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// recordTimeout bounds the recording of a known answer.
const recordTimeout = 5 * time.Second

// withdraw closes the incarnation sequence of digest id without delivery.
func (c *channels) withdraw(ctx context.Context, id string, sequence int64, why string) {
	if err := c.store.WithdrawDigest(ctx, id, sequence, why); err != nil {
		c.logf("digest %s: %v", id, err)
	}
}

// attempt pushes once, only when the ledger still wants it: the digest is
// open with notices to deliver (one settled by pull is closed here), and
// the handle's active subscription is the one the push was made for (an
// expired one is ended here). Otherwise it is errDropped. Each attempt is a
// hand-over of its own: it checks the digest's files and makes the text then.
func (c *channels) attempt(o *outgoing) error {
	dg, err := c.store.DigestByID(c.ctx, o.digest)
	switch {
	case errors.Is(err, task.ErrNotFound):
		return errDropped
	case err != nil:
		return err
	case dg.Phase != task.DigestSending, dg.Sequence != o.sequence:
		return errDropped
	}
	settled, err := c.store.CloseSettledDigest(c.ctx, dg.ID, "its notices were handled without a confirmed receipt")
	if err != nil {
		return err
	}
	if settled {
		return errDropped
	}
	sub, err := c.store.ActiveSubscription(c.ctx, dg.Originator)
	switch {
	case errors.Is(err, task.ErrNotFound):
		return errDropped
	case err != nil:
		return err
	case sub.ID != o.sub:
		return errDropped
	}
	c.store.HandOverDigests(c.ctx, dg)
	ctx, cancel := context.WithTimeout(c.ctx, c.opt.Timeout)
	defer cancel()
	return c.webhook.Push(ctx, events.Push{Subscription: events.SubscriptionOf(sub), DigestID: o.digest, Text: Tools(nil).Text(dg), At: o.at})
}

// maxEnding bounds the terminated envelopes one pass takes up.
const maxEnding = 16

// ending is one terminated envelope's retry state.
type ending struct {
	attempts int
	next     time.Time
	running  bool
}

// terminations tells the subscribers of subscriptions that ended with
// their handle: one signed terminated envelope each, tried as a push is
// (the same attempts, doubling waits and horizon, counted from the end),
// then the row goes. A 2xx, 410 or 413 ends it at once. A send is reserved
// for its whole run, until its end is recorded; after the reservation the
// termination must still be pending, so a stale list never sends a
// finished one again. One past its horizon goes without a POST, after a
// restart too. It reports whether any is left.
func (c *channels) terminations() bool {
	list, err := c.store.Terminations(c.ctx, maxEnding)
	if err != nil {
		c.logf("terminations: %v", err)
		return true
	}
	now := time.Now()
	for _, t := range list {
		key := t.ID + "\n" + t.MessageID
		c.mu.Lock()
		e := c.ending[key]
		if e == nil {
			e = &ending{}
			c.ending[key] = e
		}
		if e.running || now.Before(e.next) {
			c.mu.Unlock()
			continue
		}
		e.running = true
		c.mu.Unlock()
		c.pushes.Go(func() { c.terminate(key, t, e) })
	}
	return len(list) > 0
}

func (c *channels) terminate(key string, t task.Terminated, e *ending) {
	finish := func(gone bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if gone {
			delete(c.ending, key)
			return
		}
		e.running = false
	}
	pending, err := c.store.TerminationPending(c.ctx, t.ID, t.MessageID)
	if err != nil || !pending {
		if err != nil {
			c.logf("subscription %s: %v", t.ID, err)
		}
		finish(err == nil)
		return
	}
	ended, _ := time.Parse(time.RFC3339Nano, t.TerminatedAt)
	c.mu.Lock()
	attempts := e.attempts
	c.mu.Unlock()
	if attempts >= c.opt.Attempts || time.Since(ended) > c.opt.Horizon {
		c.logf("terminated envelope to subscription %s gave up after %d attempts: its horizon passed", t.ID, attempts)
		finish(c.end(t))
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.opt.Timeout)
	err = c.webhook.Terminate(ctx, events.SubscriptionOf(t.Subscription), t.MessageID, "the handle ended: it left, or its grant was revoked")
	cancel()
	c.mu.Lock()
	e.attempts++
	e.next = time.Now().Add(c.opt.FirstRetry << min(e.attempts-1, 20))
	attempts = e.attempts
	c.mu.Unlock()
	switch {
	case err == nil, errors.Is(err, harness.ErrRejected):
	case c.ctx.Err() == nil && (attempts >= c.opt.Attempts || time.Since(ended) > c.opt.Horizon):
		c.logf("terminated envelope to subscription %s gave up after %d attempts: %v", t.ID, attempts, err)
	default:
		// The outcome may pass, or the daemon stops: the row stays for the
		// next attempt or the next daemon.
		finish(false)
		return
	}
	finish(c.end(t))
}

// end records that a termination is done; it reports whether it was
// recorded.
func (c *channels) end(t task.Terminated) bool {
	record, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), recordTimeout)
	defer cancel()
	if err := c.store.EndTerminated(record, t.ID, t.MessageID); err != nil {
		c.logf("subscription %s: %v", t.ID, err)
		return false
	}
	return true
}

func (c *channels) logf(format string, args ...any) {
	fmt.Fprintf(c.log, "cuejack channels: "+format+"\n", args...)
}
