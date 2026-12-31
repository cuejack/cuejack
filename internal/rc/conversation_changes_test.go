package rc_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
)

// A synthetic transcript reader with the real Claude report-to-hint path.
// Its repair interval is an hour, so within a test only a hint makes the
// live read read again.
type channelConversation struct {
	claude.Plugin
	ready   atomic.Bool
	read    chan struct{}
	watches atomic.Int64
}

func (p *channelConversation) Tail(context.Context, harness.Target, harness.ConversationQuery) (harness.ConversationPage, error) {
	return harness.ConversationPage{Items: []harness.ConversationItem{}, After: "0"}, nil
}

func (p *channelConversation) After(_ context.Context, _ harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	page := harness.ConversationPage{Items: []harness.ConversationItem{}, After: q.Cursor, Poll: time.Hour}
	if p.ready.Load() && q.Cursor == "0" {
		page.Items = []harness.ConversationItem{{ID: "reply", Kind: "agent", Text: "completed reply"}}
		page.After = "1"
	}
	select {
	case p.read <- struct{}{}:
	default:
	}
	return page, nil
}

func (p *channelConversation) WatchConversation(ctx context.Context, target harness.Target) (<-chan struct{}, func()) {
	ch, stop := p.Plugin.WatchConversation(ctx, target)
	p.watches.Add(1)
	return ch, func() { stop(); p.watches.Add(-1) }
}

// The fake's interval is an hour and the live read's wait is 30 s, so an
// event within 5 s came from the hint; no wall-clock bound is asserted.
func TestChannelConversationWakesOnPluginSignal(t *testing.T) {
	source := &channelConversation{Plugin: claude.New(), read: make(chan struct{}, 16)}
	plugins, err := harness.NewRegistry(source)
	if err != nil {
		t.Fatal(err)
	}
	r := newRigWith(t, rigOptions{plugins: plugins})
	p, _ := r.device("phone")
	ctx := context.Background()
	if _, err := r.svc.RegisterWaiter(ctx, service.Agent, service.WaiterRequest{Originator: "claude:s", Waiter: "w"}); err != nil {
		t.Fatal(err)
	}
	agents, err := r.st.AgentsOf(ctx, "claude:s")
	if err != nil || len(agents) != 1 {
		t.Fatal(agents, err)
	}
	p.send(relay.Sub{Stream: relay.StreamConversation, Handle: agents[0].Handle})
	tail := p.event(relay.StreamConversation)
	p.send(relay.Ack{Stream: relay.StreamConversation, Seq: tail.Seq})
	select {
	case <-source.read:
	case <-time.After(20 * time.Second):
		t.Fatal("no idle read")
	}
	source.ready.Store(true)
	if _, err := r.svc.Observe(ctx, service.Agent, service.ObserveRequest{Originator: "claude:s", Waiter: "w", Seq: 1,
		Activity: json.RawMessage(`{"state":"idle","turnId":"t","running":false,"ended":"completed"}`)}); err != nil {
		t.Fatal(err)
	}
	event, ok := p.recv(5 * time.Second).(relay.Event)
	var page service.Conversation
	if !ok || json.Unmarshal(event.Body, &page) != nil || len(page.Items) != 1 || page.Items[0].Text != "completed reply" {
		t.Fatalf("no reply on the hint: %+v, %s", event, event.Body)
	}
	// The completed page ended its watch. Ack it and wait for the next
	// idle live read before unsubscribing, so this tests cancellation.
	for len(source.read) > 0 {
		<-source.read
	}
	p.send(relay.Ack{Stream: relay.StreamConversation, Seq: event.Seq})
	select {
	case <-source.read:
	case <-time.After(20 * time.Second):
		t.Fatal("no next idle read")
	}
	p.send(relay.Unsub{Stream: relay.StreamConversation})
	deadline := time.Now().Add(20 * time.Second)
	for source.watches.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("unsubscribe kept the source watch")
		}
		time.Sleep(time.Millisecond)
	}
}
