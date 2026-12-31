package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// fakeChannel is a channel plugin whose target the test scripts.
type fakeChannel struct {
	mu     sync.Mutex
	errs   []error // answers of the next pushes; nil once they run out
	pushes []events.Push
	times  []time.Time // when each push came
	// gate, when set, holds the first push until it closes.
	gate      chan struct{}
	afterPush func(int)
	// terminated are the webhook-ids of the terminated envelopes sent;
	// terminateErrs answer them.
	terminated    []string
	terminateErrs []error
}

// Terminate records each terminated envelope's webhook-id; answers come
// from terminateErrs, then nil.
func (c *fakeChannel) Terminate(_ context.Context, _ events.Subscription, id, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.terminated = append(c.terminated, id)
	if len(c.terminateErrs) == 0 {
		return nil
	}
	err := c.terminateErrs[0]
	c.terminateErrs = c.terminateErrs[1:]
	return err
}

func (c *fakeChannel) terminations() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.terminated...)
}

func (c *fakeChannel) Push(_ context.Context, p events.Push) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pushes = append(c.pushes, p)
	c.times = append(c.times, time.Now())
	if gate := c.gate; gate != nil && len(c.pushes) == 1 {
		c.mu.Unlock()
		<-gate
		c.mu.Lock()
	}
	if hook := c.afterPush; hook != nil {
		n := len(c.pushes)
		c.mu.Unlock()
		hook(n)
		c.mu.Lock()
	}
	if len(c.errs) == 0 {
		return nil
	}
	err := c.errs[0]
	c.errs = c.errs[1:]
	return err
}

func (c *fakeChannel) seen() []events.Push {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]events.Push(nil), c.pushes...)
}

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// channelEnv is a store with a sender and a subscribed connected agent's
// handle, and the dispatcher running with the fake channel.
type channelEnv struct {
	t        *testing.T
	store    *task.Store
	ch       *fakeChannel
	log      *lockedLog
	sender   string
	handle   string
	sub      string
	grant    string
	notices  int
	cancel   context.CancelFunc
	finished chan struct{}
}

func startChannel(t *testing.T, errs ...error) *channelEnv {
	t.Helper()
	ctx := context.Background()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	g, err := store.CreateGrant(ctx, "dot", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	agent, _, err := store.JoinAgent(ctx, task.JoinIn{Client: "dot", Surface: "generic", Connection: "grant:" + g.ID, Key: "k", Grant: g.ID})
	if err != nil {
		t.Fatal(err)
	}
	sender, _, err := store.JoinAgent(ctx, task.JoinIn{Client: "desk", Surface: "generic", Connection: "con_1", Key: "s"})
	if err != nil {
		t.Fatal(err)
	}
	fenced := task.WithFence(ctx, task.Fence{Handle: agent.Handle, Connection: "grant:" + g.ID, Grant: g.ID})
	if _, err := store.Subscribe(fenced, task.Subscription{ID: "sub_0123456789", Grant: g.ID, Originator: agent.Originator,
		Target: json.RawMessage(`{}`), ExpiresAt: task.Stamp(time.Now().Add(time.Hour))}); err != nil {
		t.Fatal(err)
	}
	ch := &fakeChannel{errs: errs}
	e := &channelEnv{t: t, store: store, ch: ch, log: &lockedLog{}, sender: sender.Handle, handle: agent.Handle, sub: "sub_0123456789", grant: g.ID, finished: make(chan struct{})}
	runCtx, cancel := context.WithCancel(ctx)
	e.cancel = cancel
	go func() {
		defer close(e.finished)
		Run(runCtx, store, nil, Options{Interval: 20 * time.Millisecond, Log: e.log, Webhook: ch,
			Push: PushOptions{FirstRetry: 10 * time.Millisecond, Attempts: 3}})
	}()
	t.Cleanup(func() { cancel(); <-e.finished })
	return e
}

func (e *channelEnv) send(text string) {
	e.t.Helper()
	if _, _, err := e.store.Send(context.Background(), task.SendIn{Sender: e.sender, Recipient: e.handle, To: e.handle, Key: "k-" + text, Body: text}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *channelEnv) pending() int {
	e.t.Helper()
	list, err := e.store.ReadNotices(context.Background(), task.JoinedPrefix+e.handle, nil, task.ReadOptions{})
	if err != nil {
		e.t.Fatal(err)
	}
	return len(list)
}

func (e *channelEnv) until(what string, cond func() bool) {
	e.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s; log %q", what, e.log.String())
		}
	}
}

func channelPass(e *channelEnv, c *channels) func() {
	d := &dispatcher{store: e.store, opt: Options{Interval: time.Millisecond, Timeout: time.Minute, MaxBackoff: time.Hour, Log: io.Discard}, pushers: map[string]harness.Pusher{c.Name(): c}, busy: map[string]bool{}, retry: map[string]backoff{}, subscribed: c}
	return func() { var wg sync.WaitGroup; d.pass(c.ctx, &wg); wg.Wait() }
}

func TestChannelPushesAtOnceAndRetries(t *testing.T) {
	t.Parallel()
	e := startChannel(t, errors.New("HTTP 503"))
	c, _ := outboxOf(t, e, PushOptions{FirstRetry: time.Millisecond})
	pass := channelPass(e, c)
	e.send("one")
	pass()
	c.pushes.Wait()
	p := e.ch.seen()
	if len(p) != 2 || p[0].DigestID != p[1].DigestID || p[0].Subscription.ID != e.sub || p[0].Subscription.Handle != e.handle || !strings.Contains(p[0].Text, "one") {
		t.Fatalf("pushes: %+v", p)
	}
	if sub, err := e.store.GrantSubscription(c.ctx, e.grant, e.sub); err != nil || sub.LastPushAt == "" {
		t.Fatal("push not recorded", sub, err)
	}
	e.send("two")
	pass()
	c.pushes.Wait()
	if p = e.ch.seen(); len(p) != 3 || !strings.Contains(p[2].Text, "two") {
		t.Fatal("a later notice waited", p)
	}
	sub, err := e.store.GrantSubscription(c.ctx, e.grant, e.sub)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.Unsubscribe(c.ctx, sub.Grant, e.sub); err != nil {
		t.Fatal(err)
	}
	e.send("five")
	pass()
	if len(e.ch.seen()) != 3 || e.pending() != 1 {
		t.Fatal("unsubscribed handle pushed")
	}
}

// A push that keeps failing gives up after the attempt bound with a log
// line; its notices stay for pull. A refusal is not tried again, and the
// subscription stays.
func TestChannelGivesUp(t *testing.T) {
	t.Parallel()
	transient := errors.New("HTTP 503")
	e := startChannel(t, transient, transient, transient, harness.ErrRejected)
	e.send("one")
	// The ledger is the proof: the digest is withdrawn after the log line.
	e.until("the withdraw", func() bool {
		p := e.ch.seen()
		return len(p) == 3 && e.phase(p[0].DigestID) == task.DigestClosed
	})
	if e.pending() != 1 || !strings.Contains(e.log.String(), "gave up after 3 attempts: HTTP 503") {
		t.Fatalf("pending %d, log %q", e.pending(), e.log.String())
	}
	e.send("two")
	e.until("the refusal", func() bool {
		p := e.ch.seen()
		return len(p) == 4 && e.phase(p[3].DigestID) == task.DigestClosed
	})
	if !strings.Contains(e.log.String(), "gave up after 1 attempts") {
		t.Fatalf("log %q", e.log.String())
	}
	if _, err := e.store.GrantSubscription(context.Background(), e.grant, e.sub); err != nil {
		t.Fatalf("a refusal ended the subscription: %v", err)
	}
	if e.pending() != 2 {
		t.Fatalf("pending %d", e.pending())
	}
}

// outboxOf stops e's dispatcher and gives a pusher of its own over e's
// store, and a session for e's subscription: a test drives it directly.
func outboxOf(t *testing.T, e *channelEnv, opt PushOptions) (*channels, *channelSession) {
	t.Helper()
	e.cancel()
	testenv.Await(t, "the dispatcher", 30*time.Second, e.finished, "cuejack/internal/delivery.")
	ctx, cancel := context.WithCancel(context.Background())
	c := newChannels(ctx, e.store, e.ch, opt, io.Discard)
	t.Cleanup(func() { cancel(); c.pushes.Wait() })
	sub, err := e.store.GrantSubscription(ctx, e.grant, e.sub)
	if err != nil {
		t.Fatal(err)
	}
	return c, &channelSession{c: c, sub: sub}
}

// expireAt changes the subscription's expiry.
func (e *channelEnv) expireAt(at time.Time) {
	e.t.Helper()
	ctx := context.Background()
	sub, err := e.store.GrantSubscription(ctx, e.grant, e.sub)
	if err != nil {
		e.t.Fatal(err)
	}
	sub.ExpiresAt = task.Stamp(at)
	fenced := task.WithFence(ctx, task.Fence{Handle: e.handle, Grant: sub.Grant, Connection: "grant:" + sub.Grant})
	if _, err := e.store.Subscribe(fenced, sub); err != nil {
		e.t.Fatal(err)
	}
}

// begin sends text to the handle and begins the digest that carries it.
func (e *channelEnv) begin(text string) task.Digest {
	e.t.Helper()
	e.send(text)
	d, err := e.store.BeginDigest(context.Background(), task.JoinedPrefix+e.handle, "joined", task.DigestOptions{Fit: Tools(nil).Fit})
	if err != nil || d == nil {
		e.t.Fatal(d, err)
	}
	return *d
}

func (e *channelEnv) phase(id string) string {
	e.t.Helper()
	d, err := e.store.DigestByID(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return d.Phase
}

// An expired subscription is ended when it is found expired, and the end
// is committed.
func TestExpiredSubscriptionEnds(t *testing.T) {
	t.Parallel()
	e := startChannel(t)
	outboxOf(t, e, PushOptions{})
	e.expireAt(time.Now().Add(-time.Second))
	if _, err := e.store.ActiveSubscription(context.Background(), task.JoinedPrefix+e.handle); !errors.Is(err, task.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := e.store.GrantSubscription(context.Background(), e.grant, e.sub); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("the expired subscription is still stored: %v", err)
	}
}

// A retry reads the subscription first: one that expired meanwhile is
// ended and gets no POST.
func TestRetryAfterExpiryIsNotSent(t *testing.T) {
	t.Parallel()
	e := startChannel(t, errors.New("HTTP 503"))
	c, s := outboxOf(t, e, PushOptions{FirstRetry: time.Millisecond})
	d := e.begin("private notice")
	// Expire after the first POST, before its error returns. No scheduler
	// speed or sub-second wall-time deadline decides which attempt wins.
	e.ch.mu.Lock()
	e.ch.afterPush = func(n int) {
		if n == 1 {
			e.expireAt(time.Now().Add(-time.Second))
		}
	}
	e.ch.mu.Unlock()
	if err := s.Send(context.Background(), harness.Delivery{ID: d.ID, Text: Tools(nil).Text(d)}); err != nil {
		t.Fatal(err)
	}
	c.pushes.Wait()
	if n := len(e.ch.seen()); n != 1 {
		t.Fatalf("pushes after expiry: %d", n)
	}
	if _, err := e.store.GrantSubscription(context.Background(), e.grant, e.sub); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("expired subscription stayed: %v", err)
	}
}

// A retry reads the digest first: one whose notices were pulled and
// acknowledged meanwhile is closed and not pushed again.
func TestPullBeforeRetryDropsThePush(t *testing.T) {
	t.Parallel()
	e := startChannel(t, errors.New("HTTP 503"))
	c, s := outboxOf(t, e, PushOptions{FirstRetry: 150 * time.Millisecond})
	ctx := context.Background()
	origin := task.JoinedPrefix + e.handle
	d := e.begin("read with pull")
	s.Send(ctx, harness.Delivery{ID: d.ID, Text: Tools(nil).Text(d)})
	e.until("the first push", func() bool { return len(e.ch.seen()) >= 1 })
	n, err := e.store.ReadNotices(ctx, origin, nil, task.ReadOptions{Delivered: true})
	if err != nil || len(n) != 1 {
		t.Fatalf("pull: %v %v", n, err)
	}
	if err := e.store.Ack(ctx, origin, []task.NoticeRef{{ID: n[0].ID}}); err != nil {
		t.Fatal(err)
	}
	c.pushes.Wait()
	if got := len(e.ch.seen()); got != 1 || e.phase(d.ID) != "closed" {
		t.Fatalf("pushes %d, digest %s", got, e.phase(d.ID))
	}
}

// A push is keyed by its subscription and digest: after a refusal ended a
// push for one subscription, a later subscription of the handle pushes
// the same digest id.
func TestResubscribePushesTheSameDigest(t *testing.T) {
	t.Parallel()
	e := startChannel(t, harness.ErrRejected)
	c, s := outboxOf(t, e, PushOptions{})
	ctx := context.Background()
	d := e.begin("pending")
	s.Send(ctx, harness.Delivery{ID: d.ID, Text: Tools(nil).Text(d)})
	c.pushes.Wait()
	if err := e.store.Unsubscribe(ctx, s.sub.Grant, e.sub); err != nil {
		t.Fatal(err)
	}
	sub := s.sub
	sub.ID = "sub_newtarget01"
	fenced := task.WithFence(ctx, task.Fence{Handle: e.handle, Grant: sub.Grant, Connection: "grant:" + sub.Grant})
	if _, err := e.store.Subscribe(fenced, sub); err != nil {
		t.Fatal(err)
	}
	s.sub = sub
	again, err := e.store.BeginDigest(ctx, task.JoinedPrefix+e.handle, "joined", task.DigestOptions{Fit: Tools(nil).Fit})
	if err != nil || again == nil || again.ID != d.ID {
		t.Fatalf("digest again: %v %v", again, err)
	}
	s.Send(ctx, harness.Delivery{ID: again.ID, Text: Tools(nil).Text(*again)})
	c.pushes.Wait()
	if p := e.ch.seen(); len(p) != 2 || p[1].Subscription.ID != sub.ID || e.phase(d.ID) != task.DigestDelivered {
		t.Fatalf("the new subscription's push: %d, %s", len(p), e.phase(d.ID))
	}
}

// A final refusal is durable: the digest is withdrawn in the ledger, its
// notice stays for pull, it goes into no later digest, and a restarted
// pusher does not push it again.
func TestRefusalSurvivesARestart(t *testing.T) {
	t.Parallel()
	e := startChannel(t, harness.ErrRejected)
	c, s := outboxOf(t, e, PushOptions{})
	ctx := context.Background()
	d := e.begin("refused")
	s.Send(ctx, harness.Delivery{ID: d.ID, Text: Tools(nil).Text(d)})
	c.pushes.Wait()
	if got, err := s.Received(ctx, d.ID); got || err != nil || e.phase(d.ID) != "closed" {
		t.Fatalf("refusal: %v %v %s", got, err, e.phase(d.ID))
	}
	if again, err := e.store.BeginDigest(ctx, task.JoinedPrefix+e.handle, "joined", task.DigestOptions{Fit: Tools(nil).Fit}); err != nil || again != nil {
		t.Fatalf("a withdrawn digest's notice went into another: %v %v", again, err)
	}
	next := newChannels(ctx, e.store, e.ch, PushOptions{}, io.Discard)
	if got, err := (&channelSession{c: next, sub: s.sub}).Received(ctx, d.ID); got || err != nil {
		t.Fatal(got, err)
	}
	next.pushes.Wait()
	if n := len(e.ch.seen()); n != 1 || e.pending() != 1 {
		t.Fatalf("pushes %d, pending %d", n, e.pending())
	}
}

// blockedChannel holds the push for one subscription until released, then
// refuses it.
type blockedChannel struct {
	*fakeChannel
	old     string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockedChannel) Push(ctx context.Context, p events.Push) error {
	err := b.fakeChannel.Push(ctx, p)
	if p.Subscription.ID == b.old {
		b.once.Do(func() { close(b.entered) })
		<-b.release
		return harness.ErrRejected
	}
	return err
}

// A late refusal for an ended subscription changes nothing: the handle
// subscribed again and the digest was made again under the same id, and
// the old push's withdraw is bound to the incarnation it was made for.
func TestLateRefusalLeavesTheNewDigest(t *testing.T) {
	t.Parallel()
	e := startChannel(t)
	c, s := outboxOf(t, e, PushOptions{})
	ctx := context.Background()
	gate := &blockedChannel{fakeChannel: e.ch, old: s.sub.ID, entered: make(chan struct{}), release: make(chan struct{})}
	var released sync.Once
	release := func() { released.Do(func() { close(gate.release) }) }
	t.Cleanup(release)
	c.webhook = gate
	d := e.begin("pending during resubscribe")
	s.Send(ctx, harness.Delivery{ID: d.ID, Text: Tools(nil).Text(d)})
	<-gate.entered
	if err := e.store.Unsubscribe(ctx, s.sub.Grant, s.sub.ID); err != nil {
		t.Fatal(err)
	}
	sub := s.sub
	sub.ID = "sub_callback0002"
	fenced := task.WithFence(ctx, task.Fence{Handle: e.handle, Grant: sub.Grant, Connection: "grant:" + sub.Grant})
	if _, err := e.store.Subscribe(fenced, sub); err != nil {
		t.Fatal(err)
	}
	again, err := e.store.BeginDigest(ctx, task.JoinedPrefix+e.handle, "joined", task.DigestOptions{Fit: Tools(nil).Fit})
	if err != nil || again == nil || again.ID != d.ID {
		t.Fatalf("digest again: %v %v", again, err)
	}
	release()
	c.pushes.Wait()
	if p := e.phase(again.ID); p != task.DigestSending {
		t.Fatalf("the old refusal changed the new digest to %s", p)
	}
	(&channelSession{c: c, sub: sub}).Send(ctx, harness.Delivery{ID: again.ID, Text: Tools(nil).Text(*again)})
	c.pushes.Wait()
	if p := e.ch.seen(); len(p) != 2 || p[1].Subscription.ID != sub.ID || e.phase(again.ID) != task.DigestDelivered {
		t.Fatalf("pushes %d, digest %s", len(p), e.phase(again.ID))
	}
}

// refuseAndStop refuses a push and stops the daemon in the same moment.
type refuseAndStop struct {
	*fakeChannel
	cancel context.CancelFunc
}

func (b *refuseAndStop) Push(ctx context.Context, p events.Push) error {
	b.fakeChannel.Push(ctx, p)
	b.cancel()
	return harness.ErrRejected
}

// A known refusal that comes as the daemon stops is still recorded, so
// the next daemon does not push it again.
func TestRefusalAtShutdownIsRecorded(t *testing.T) {
	t.Parallel()
	e := startChannel(t)
	_, s := outboxOf(t, e, PushOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := newChannels(ctx, e.store, &refuseAndStop{fakeChannel: e.ch, cancel: cancel}, PushOptions{}, io.Discard)
	s.c = c
	d := e.begin("known final refusal")
	s.Send(context.Background(), harness.Delivery{ID: d.ID, Text: Tools(nil).Text(d)})
	c.pushes.Wait()
	if p := e.phase(d.ID); p != task.DigestClosed {
		t.Fatalf("a refusal at shutdown left the digest %s", p)
	}
	next := newChannels(context.Background(), e.store, e.ch, PushOptions{}, io.Discard)
	(&channelSession{c: next, sub: s.sub}).Received(context.Background(), d.ID)
	next.pushes.Wait()
	if n := len(e.ch.seen()); n != 1 {
		t.Fatalf("pushed again after the restart: %d", n)
	}
}

// A subscription replaced by another callback (another id for the handle)
// ends as an unsubscribe ends it: its digests are dropped, the digest made
// again has another incarnation, and a late refusal from the old callback
// leaves it for the new one.
func TestLateRefusalAfterReplacement(t *testing.T) {
	t.Parallel()
	e := startChannel(t)
	c, s := outboxOf(t, e, PushOptions{})
	ctx := context.Background()
	gate := &blockedChannel{fakeChannel: e.ch, old: s.sub.ID, entered: make(chan struct{}), release: make(chan struct{})}
	var released sync.Once
	release := func() { released.Do(func() { close(gate.release) }) }
	t.Cleanup(release)
	c.webhook = gate
	d := e.begin("pending through a replacement")
	before, err := e.store.DigestByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.Send(ctx, harness.Delivery{ID: d.ID, Text: Tools(nil).Text(d)})
	<-gate.entered
	sub := s.sub
	sub.ID = "sub_othercallback"
	sub.Target = json.RawMessage(`{"url":"https://callback-b.example/events"}`)
	fenced := task.WithFence(ctx, task.Fence{Handle: e.handle, Grant: sub.Grant, Connection: "grant:" + sub.Grant})
	if _, err := e.store.Subscribe(fenced, sub); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.GrantSubscription(ctx, e.grant, s.sub.ID); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("the replaced subscription is still stored: %v", err)
	}
	again, err := e.store.BeginDigest(ctx, task.JoinedPrefix+e.handle, "joined", task.DigestOptions{Fit: Tools(nil).Fit})
	if err != nil || again == nil || again.ID != d.ID {
		t.Fatalf("digest again: %+v %v", again, err)
	}
	if now, err := e.store.DigestByID(ctx, again.ID); err != nil || now.Sequence == before.Sequence || now.Sequence != again.Sequence {
		t.Fatalf("incarnation: before %d, again %d, ledger %d %v", before.Sequence, again.Sequence, now.Sequence, err)
	}
	release()
	c.pushes.Wait()
	if p := e.phase(again.ID); p != task.DigestSending {
		t.Fatalf("the old callback's refusal changed the new digest to %s", p)
	}
	(&channelSession{c: c, sub: sub}).Send(ctx, harness.Delivery{ID: again.ID, Text: Tools(nil).Text(*again)})
	c.pushes.Wait()
	if p := e.ch.seen(); len(p) != 2 || p[1].Subscription.ID != sub.ID || e.phase(again.ID) != task.DigestDelivered {
		t.Fatalf("pushes %d, digest %s", len(p), e.phase(again.ID))
	}
}

func TestChannelNewPushBesideUnknownDigest(t *testing.T) {
	t.Parallel()
	e := startChannel(t)
	ctx := context.Background()
	gate := make(chan struct{})
	e.ch.mu.Lock()
	e.ch.gate = gate
	e.ch.mu.Unlock()
	defer close(gate)
	e.send("old")
	e.until("unknown first push", func() bool { return len(e.ch.seen()) == 1 })
	if _, _, err := e.store.Send(ctx, task.SendIn{Sender: e.sender, Recipient: e.handle, To: e.handle, Key: "request", Body: "new request"}); err != nil {
		t.Fatal(err)
	}
	e.until("a push beside the unknown one", func() bool { return len(e.ch.seen()) >= 2 })
	pushes := e.ch.seen()
	if len(pushes) != 2 || !strings.Contains(pushes[1].Text, "new request") || strings.Contains(pushes[1].Text, "old") {
		t.Fatal(pushes)
	}
	first, err := e.store.DigestByID(ctx, pushes[0].DigestID)
	if err != nil || first.Phase != task.DigestSending || len(first.Notices) != 1 || first.Notices[0].Message.Body != "old" {
		t.Fatalf("prior membership changed: %+v %v", first, err)
	}
}

func TestChannelGiveUpKeepsNoURL(t *testing.T) {
	t.Parallel()
	const canary = "canary-Hk3p-secret"
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusBadGateway)
	}))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	p := events.NewWebhook(safehttp.Client{Proxy: func(*http.Request) (*url.URL, error) { return u, nil }})
	target, _ := json.Marshal(map[string]string{"url": "https://example.com/hooks/" + canary, "secret": "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"})
	failed := p.Push(context.Background(), events.Push{Subscription: events.Subscription{ID: "sub_1", Target: target},
		DigestID: "dgt_1", Text: "t", At: time.Now()})
	if failed == nil {
		t.Fatal("the push did not fail")
	}
	e := startChannel(t, failed, failed, failed)
	e.send("one")
	var id string
	e.until("the withdraw", func() bool {
		p := e.ch.seen()
		if len(p) < 3 {
			return false
		}
		id = p[0].DigestID
		return e.phase(id) == task.DigestClosed
	})
	d, err := e.store.DigestByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{e.log.String(), d.Detail} {
		if strings.Contains(text, canary) || strings.Contains(text, "example.com") || !strings.Contains(text, safehttp.ConnectionFailed) {
			t.Fatalf("%q", text)
		}
	}
}

// Each attempt of a push is a hand-over of its own: a file that changed
// while the push waited for its retry is told as gone, under the same digest.
func TestPushRetryChecksTheFiles(t *testing.T) {
	ctx := context.Background()
	transient := errors.New("not connected")
	e := startChannel(t, transient)
	c, _ := outboxOf(t, e, PushOptions{})
	fs, err := files.Open(testenv.StateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	e.store.SetFiles(fs)
	o, h, err := fs.Ingest(ctx, "a.txt", strings.NewReader("right"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	if _, _, err := e.store.Send(ctx, task.SendIn{Sender: e.sender, Recipient: e.handle, To: e.handle, Key: "k", Body: "review",
		Files: []task.File{{Name: "a.txt", SHA256: o.SHA256, Size: o.Size, Media: o.Media, Path: o.Path}}}); err != nil {
		t.Fatal(err)
	}
	d, err := e.store.BeginDigest(ctx, task.JoinedPrefix+e.handle, "joined", task.DigestOptions{Fit: Tools(nil).Fit})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	out := &outgoing{sub: e.sub, sequence: d.Sequence, originator: d.Originator, digest: d.ID, at: time.Now()}
	if err := c.attempt(out); err != transient {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(o.Path, 0o600), os.WriteFile(o.Path, []byte("wrong"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := c.attempt(out); err != nil {
		t.Fatal(err)
	}
	seen := e.ch.seen()
	if len(seen) != 2 || !strings.Contains(seen[0].Text, o.Path) || seen[1].DigestID != seen[0].DigestID ||
		strings.Contains(seen[1].Text, o.Path) || !strings.Contains(seen[1].Text, "removed (the file was lost or changed)") {
		t.Fatalf("pushes = %+v", seen)
	}
}
