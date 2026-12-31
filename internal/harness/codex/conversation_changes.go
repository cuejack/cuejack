package codex

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.ConversationChanges = Plugin{}

// WatchConversation watches existing driver reports and the shared server's
// notifications only while a live read is open. It never resumes a thread or
// starts a private server. A missing or broken socket leaves the reports and
// repair timer in use.
func (p Plugin) WatchConversation(ctx context.Context, t harness.Target) (<-chan struct{}, func()) {
	ch, unwatch := p.changes.Watch(t.Originator, conversationRevision(t.Report))
	if ch == nil {
		return ch, unwatch
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.watchConversation(ctx, t, ch)
	}()
	return ch, func() {
		cancel()
		unwatch()
		<-done
	}
}

func (p Plugin) ReportConversation(originator string, raw json.RawMessage) {
	p.changes.Report(originator, conversationRevision(raw))
}

func conversationRevision(raw json.RawMessage) string {
	var r struct {
		State   string `json:"state"`
		Turn    string `json:"turn"`
		Since   string `json:"since"`
		Event   string `json:"event"`
		HookSeq uint64 `json:"hookSeq"`
	}
	_ = json.Unmarshal(raw, &r)
	b, _ := json.Marshal(r)
	return string(b)
}

func conversationNotification(method string) bool {
	switch method {
	case "thread/status/changed", "thread/closed", "turn/started", "turn/completed", "item/started", "item/completed":
		return true
	}
	return false
}

func (Plugin) watchConversation(ctx context.Context, t harness.Target, changed chan<- struct{}) {
	a, err := address(t.Address)
	if err != nil || checkSocket(SocketPath(a.CodexHome)) != nil {
		return
	}
	// Reuse the prompt watch's opt-outs, but retain turn and item boundaries.
	var optOut []string
	for _, method := range watchOptOut {
		if !conversationNotification(method) {
			optOut = append(optOut, method)
		}
	}
	opening, cancel := context.WithTimeout(ctx, 3*time.Second)
	c, err := dial(opening, "unix://"+SocketPath(a.CodexHome), map[string]any{"optOutNotificationMethods": optOut})
	cancel()
	if err != nil {
		return
	}
	defer c.Close()
	for {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ThreadID string `json:"threadId"`
			} `json:"params"`
		}
		if c.recv(ctx, &m) != nil {
			return
		}
		// A request is never answered here. A hint carries neither content
		// nor status: After reads those from their existing sources.
		if len(m.ID) == 0 && m.Params.ThreadID == t.Native && conversationNotification(m.Method) {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	}
}
