package codex

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestConversationNotificationsWakeOnlyTheirThread(t *testing.T) {
	peer := newRequestPeer(t, "thread")
	p := Plugin{changes: &harness.ConversationSignals{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, stop := p.WatchConversation(ctx, target(peer.home, "thread"))
	defer stop()
	select {
	case <-peer.initialized:
	case <-time.After(20 * time.Second):
		t.Fatal("watch did not initialize")
	}
	peer.mu.Lock()
	caps := peer.inits[0]["capabilities"].(map[string]any)
	optOut := caps["optOutNotificationMethods"].([]any)
	peer.mu.Unlock()
	if !slices.Contains(optOut, any("item/agentMessage/delta")) || slices.Contains(optOut, any("item/completed")) {
		t.Fatal("wrong opt-outs", optOut)
	}
	for _, m := range []map[string]any{
		{"method": "turn/completed", "params": map[string]any{"threadId": "other"}},
		{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "thread", "delta": "partial"}},
		{"id": 10, "method": "item/completed", "params": map[string]any{"threadId": "thread"}},
	} {
		peer.out <- m
	}
	select {
	case <-ch:
		t.Fatal("unrelated frame woke history")
	case <-time.After(30 * time.Millisecond):
	}
	for _, method := range []string{"thread/status/changed", "turn/started", "turn/completed", "item/started", "item/completed", "thread/closed"} {
		peer.out <- map[string]any{"method": method, "params": map[string]any{"threadId": "thread"}}
		select {
		case <-ch:
		case <-time.After(20 * time.Second):
			t.Fatal("no hint for", method)
		}
	}
	peer.mu.Lock()
	reads := peer.reads
	peer.mu.Unlock()
	if reads != 0 {
		t.Fatal("the hint watch read history", reads)
	}
	select {
	case msg := <-peer.got:
		t.Fatal("the hint watch sent a request", msg)
	default:
	}
}

func TestConversationHookReportsWakeReaders(t *testing.T) {
	p := Plugin{changes: &harness.ConversationSignals{}}
	target := harness.Target{Originator: "codex:t", Native: "t", Report: json.RawMessage(`{"state":"idle","turn":"old"}`)}
	ch, stop := p.WatchConversation(context.Background(), target)
	defer stop()
	for _, event := range []string{harness.HookPromptSubmit, harness.HookPermission, harness.HookInterrupt, harness.HookStop} {
		raw, _ := json.Marshal(report{Thread: "t", Turn: "new", Event: event})
		p.ReportConversation("codex:other", raw)
		select {
		case <-ch:
			t.Fatal("another thread woke the read")
		default:
		}
		p.ReportConversation("codex:t", raw)
		select {
		case <-ch:
		default:
			t.Fatal("no hint for", event)
		}
		p.ReportConversation("codex:t", raw)
		select {
		case <-ch:
			t.Fatal("identical report woke the read")
		default:
		}
	}
}

// Two permissions or Stop handoffs can occur in one turn without a state
// change. Their new hook sequence must wake a read; replaying one must not.
func TestRepeatedConversationHooksWakeReaders(t *testing.T) {
	p := Plugin{changes: &harness.ConversationSignals{}}
	link := &fakeLink{}
	b := loadBinder(t, link)
	ctx := context.Background()
	call := harness.Call{Meta: meta("t1")}
	b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookPromptSubmit, TurnID: "t"})
	raw, _ := json.Marshal(link.last())
	ch, stop := p.WatchConversation(ctx, harness.Target{Originator: "codex:t1", Native: "t1", Report: raw})
	defer stop()
	for _, event := range []string{harness.HookPermission, harness.HookPermission, harness.HookStop, harness.HookStop} {
		before := link.last()
		b.ObserveHook(ctx, call, harness.HookEvent{Event: event, TurnID: "t", Handed: true})
		now := link.last()
		if before.Event == event && (now.Since != before.Since || now.HookSeq != before.HookSeq+1) {
			t.Fatal("the repeated hook changed state time or lost its sequence", before, now)
		}
		raw, _ = json.Marshal(now)
		p.ReportConversation("codex:t1", raw)
		select {
		case <-ch:
		default:
			t.Fatal("repeated hook did not wake the reader", event)
		}
		p.ReportConversation("codex:t1", raw)
		select {
		case <-ch:
			t.Fatal("report replay woke the reader")
		default:
		}
	}
}
