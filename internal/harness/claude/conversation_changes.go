package claude

import (
	"context"
	"encoding/json"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.ConversationChanges = Plugin{}

func (p Plugin) WatchConversation(_ context.Context, t harness.Target) (<-chan struct{}, func()) {
	return p.changes.Watch(t.Originator, conversationRevision(t.Report))
}

// ReportConversation maps the Mod's existing turn and tool reports to hints.
// Names and identical heartbeat reports do not read history.
func (p Plugin) ReportConversation(originator string, raw json.RawMessage) {
	p.changes.Report(originator, conversationRevision(raw))
}

func conversationRevision(raw json.RawMessage) string {
	var r report
	_ = json.Unmarshal(raw, &r)
	r.Name, r.NameSource = nil, ""
	// Content can be shortened or omitted in a retry. The turn evidence
	// and tool sequence stay the same, so that retry is not a new hint.
	r.Prompt, r.Text, r.Steps = "", "", nil
	b, _ := json.Marshal(r)
	return string(b)
}
