package codex

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// watchedConversation signals when the service's first live read found no
// change. Its pages ask for no repair read within the test, so only a hint
// can bring a later change.
type watchedConversation struct {
	Plugin
	read chan struct{}
}

func (p watchedConversation) After(ctx context.Context, target harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	page, err := p.Plugin.After(ctx, target, q)
	page.Poll = time.Hour
	select {
	case p.read <- struct{}{}:
	default:
	}
	return page, err
}

func TestIdleConversationReadsAShortTurnsReply(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		name := "shared"
		if embedded {
			name = "embedded"
		}
		t.Run(name, func(t *testing.T) {
			var server *appServer
			p := Plugin{}
			if embedded {
				server, p = embeddedServer(t, "thread", time.Minute)
			} else {
				server = newAppServer(t, "thread")
			}
			p.changes = &harness.ConversationSignals{}
			server.set(func(s *appServer) {
				s.lifetime = time.Minute
				s.turn = map[string]any{"id": "old", "status": "completed", "completedAt": 1}
				s.stored = []map[string]any{storedItem("old", agentItem("seed", "seed"))}
			})
			watched := watchedConversation{Plugin: p, read: make(chan struct{}, 1)}
			reg, err := harness.NewRegistry(watched)
			if err != nil {
				t.Fatal(err)
			}
			store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.sqlite")))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			svc := service.New(store, host.Config{}, reg)
			// Ends before the read's own wait, whose last read would find
			// the reply without a hint.
			ctx, cancel := context.WithTimeout(context.Background(), service.MaxConversationWait/2)
			defer cancel()
			load, err := svc.OpenLoad(ctx, service.Agent, service.LoadRequest{ID: "mcp-1111111111111111", Harness: Name})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.CloseLoad(context.Background(), service.Agent, load, true)
			if err := svc.BindLoad(ctx, service.Agent, load, "codex:thread", "", target(server.home, "thread").Address, nil); err != nil {
				t.Fatal(err)
			}
			agents, err := store.AgentsOf(ctx, "codex:thread")
			if err != nil || len(agents) != 1 {
				t.Fatal(agents, err)
			}
			tail, err := svc.Conversation(ctx, service.Owner, service.ConversationRequest{Handle: agents[0].Handle, Epoch: "e"})
			if err != nil {
				t.Fatal(err)
			}
			type result struct {
				page service.Conversation
				err  error
			}
			done := make(chan result, 1)
			go func() {
				page, err := svc.Conversation(ctx, service.Owner, service.ConversationRequest{
					Handle: agents[0].Handle, Epoch: "e", After: tail.After, Wait: service.MaxConversationWait,
				})
				done <- result{page, err}
			}()
			select {
			case <-watched.read:
			case <-ctx.Done():
				t.Fatal("the first live read did not finish")
			}
			server.set(func(s *appServer) {
				s.turn = map[string]any{"id": "short", "status": "completed", "completedAt": 2}
				s.stored = append(s.stored, storedItem("short", agentItem("reply", "reply")))
			})
			activity, _ := json.Marshal(report{Thread: "thread", Turn: "short", State: stateIdle, Event: harness.HookStop})
			svc.ReportLoad(service.Agent, load, activity)
			got := <-done
			if got.err != nil || len(got.page.Items) != 1 || got.page.Items[0].Text != "reply" {
				t.Fatalf("the Stop report did not bring the reply: %+v, %v", got.page, got.err)
			}
		})
	}
}
