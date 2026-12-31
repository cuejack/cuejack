package claude

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestConversationModReportsWakeReaders(t *testing.T) {
	p := New()
	target := harness.Target{Originator: "claude:s", Report: json.RawMessage(`{"state":"idle"}`)}
	ch, stop := p.WatchConversation(context.Background(), target)
	defer stop()
	for _, raw := range []string{
		`{"state":"working","turnId":"t","running":true}`,
		`{"state":"working","turnId":"t","running":true,"steps":[{"tool":"Bash"}],"stepSeq":1}`,
		`{"state":"working","turnId":"t","running":true,"steps":[{"tool":"Bash"}],"stepSeq":2}`,
		`{"state":"idle","turnId":"t","running":false,"ended":"completed","text":"reply","stepSeq":2}`,
	} {
		p.ReportConversation("claude:other", json.RawMessage(raw))
		select {
		case <-ch:
			t.Fatal("another session woke the read")
		default:
		}
		p.ReportConversation("claude:s", json.RawMessage(raw))
		select {
		case <-ch:
		default:
			t.Fatal("no hint for", raw)
		}
		p.ReportConversation("claude:s", json.RawMessage(raw[:len(raw)-1]+`,"name":"new title","nameSource":"user"}`))
		select {
		case <-ch:
			t.Fatal("title or heartbeat woke the read")
		default:
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal([]byte(raw), &fields)
		delete(fields, "steps")
		delete(fields, "text")
		short, _ := json.Marshal(fields)
		p.ReportConversation("claude:s", short)
		select {
		case <-ch:
			t.Fatal("status-only retry woke the read")
		default:
		}
	}
}
