package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// wakingConversation uses the normal synthetic source, with the production
// 2 s repair interval. Its first After can pause after taking an idle snapshot.
type wakingConversation struct {
	convFake
	signals *harness.ConversationSignals
	read    chan struct{}
	release <-chan struct{}
	once    *sync.Once
	poll    time.Duration
}

func (p wakingConversation) WatchConversation(_ context.Context, target harness.Target) (<-chan struct{}, func()) {
	return p.signals.Watch(target.Originator, string(target.Report))
}

func (p wakingConversation) ReportConversation(originator string, raw json.RawMessage) {
	p.signals.Report(originator, string(raw))
}

func (p wakingConversation) After(ctx context.Context, target harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	page, err := p.convFake.After(ctx, target, q)
	page.Poll = p.poll
	select {
	case p.read <- struct{}{}:
	default:
	}
	p.once.Do(func() {
		if p.release != nil {
			select {
			case <-p.release:
			case <-ctx.Done():
			}
		}
	})
	return page, err
}

func wakingSession(t *testing.T, release <-chan struct{}, poll time.Duration) (*Service, wakingConversation, string) {
	t.Helper()
	p := wakingConversation{convFake: convFake{src: &convSource{}}, signals: &harness.ConversationSignals{},
		read: make(chan struct{}, 16), release: release, once: &sync.Once{}, poll: poll}
	svc, store := openRoster(t, p)
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "w1", Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
		t.Fatal(err)
	}
	agents, err := store.AgentsOf(ctx, "conv:s1")
	if err != nil || len(agents) != 1 {
		t.Fatal(agents, err)
	}
	return svc, p, agents[0].Handle
}

type liveResult struct {
	page Conversation
	err  error
}

func startSignalRead(t *testing.T, ctx context.Context, svc *Service, p wakingConversation, handle string) <-chan liveResult {
	t.Helper()
	tail := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	done := make(chan liveResult, 1)
	go func() {
		page, err := svc.Conversation(ctx, Owner, ConversationRequest{Handle: handle, Epoch: "e", After: tail.After, Wait: 5 * time.Second})
		done <- liveResult{page, err}
	}()
	select {
	case <-p.read:
	case <-time.After(time.Second):
		t.Fatal("no first live read")
	}
	return done
}

// hintResult must arrive without advancing the fake clock. Without a hint,
// the repair or request timer advances it, even when the final page is valid.
func hintResult(t *testing.T, done <-chan liveResult, start time.Time) Conversation {
	t.Helper()
	got := <-done
	if got.err != nil || !time.Now().Equal(start) {
		t.Fatalf("live read needed a timer: %+v, %v (fake time advanced %s)", got.page, got.err, time.Since(start))
	}
	return got.page
}

// A Stop arrives after an idle snapshot, before After returns.
// The hint must survive the read.
func TestConversationSignalDuringRead(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		svc, p, handle := wakingSession(t, release, 2*time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := startSignalRead(t, ctx, svc, p, handle)
		p.add(harness.ConversationItem{Kind: "agent", Text: "reply"})
		start := time.Now()
		if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "conv:s1", Waiter: "w1", Seq: 1,
			Activity: json.RawMessage(`{"turnId":"short","running":false}`)}); err != nil {
			t.Fatal(err)
		}
		close(release)
		got := hintResult(t, done, start)
		if len(got.Items) != 1 || got.Items[0].Text != "reply" {
			t.Fatal(got)
		}
	})
}

func TestConversationTurnStartWakesIdleReaders(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, p, handle := wakingSession(t, nil, 2*time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		one := startSignalRead(t, ctx, svc, p, handle)
		two := startSignalRead(t, ctx, svc, p, handle)
		synctest.Wait()
		start := time.Now()
		if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "conv:s1", Waiter: "w1", Seq: 1,
			Activity: json.RawMessage(`{"turnId":"new","running":true}`)}); err != nil {
			t.Fatal(err)
		}
		for _, done := range []<-chan liveResult{one, two} {
			got := hintResult(t, done, start)
			if got.Turn == nil || got.Turn.ID != "new" || !got.Turn.Running || len(got.Items) != 0 {
				t.Fatal(got)
			}
		}
	})
}

func TestConversationSignalsStayQuietAndStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, p, handle := wakingSession(t, nil, 2*time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "conv:s1", Waiter: "w1", Seq: 1,
			Activity: json.RawMessage(`{"turnId":"old","running":false}`)}); err != nil {
			t.Fatal(err)
		}
		done := startSignalRead(t, ctx, svc, p, handle)
		defer cancel()
		reads := p.src.reads.Load()
		for range 10 {
			p.ReportConversation("conv:s1", json.RawMessage(`{"turnId":"old","running":false}`))
			p.ReportConversation("conv:another", json.RawMessage(`{"turnId":"new","running":true}`))
		}
		if out, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "conv:s1", Waiter: "w1", Seq: 1,
			Activity: json.RawMessage(`{"turnId":"stale","running":true}`)}); err != nil || !out.Stale {
			t.Fatal(out, err)
		}
		if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "conv:s1", Waiter: "old", Seq: 2,
			Activity: json.RawMessage(`{"turnId":"replaced","running":true}`)}); CodeOf(err) != Conflict {
			t.Fatal(err)
		}
		time.Sleep(150 * time.Millisecond)
		if n := p.src.reads.Load(); n != reads {
			t.Fatalf("unchanged session read history: %d -> %d", reads, n)
		}
		cancel()
		select {
		case got := <-done:
			if got.err == nil {
				t.Fatal("cancelled read succeeded")
			}
		case <-time.After(time.Second):
			t.Fatal("read did not cancel")
		}
		p.ReportConversation("conv:s1", json.RawMessage(`{"turnId":"later"}`))
		time.Sleep(30 * time.Millisecond)
		if n := p.src.reads.Load(); n != reads {
			t.Fatal("read after close", n, reads)
		}
	})
}

func TestConversationLostSignalRepairsByTimer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, p, handle := wakingSession(t, nil, 120*time.Millisecond)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := startSignalRead(t, ctx, svc, p, handle)
		p.add(harness.ConversationItem{Kind: "agent", Text: "reply without a signal"})
		start := time.Now()
		got := <-done
		if got.err != nil || len(got.page.Items) != 1 || got.page.Items[0].Text != "reply without a signal" || time.Since(start) != 120*time.Millisecond {
			t.Fatal("repair did not use the timer", got, time.Since(start))
		}
	})
}
