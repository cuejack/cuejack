package delivery_test

import (
	"reflect"
	"regexp"
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/task"
)

var replyTool = regexp.MustCompile(`Reply: (\S+) with `)

// Two MCP servers offer send.
func TestReplyNamesCuejacksToolBesideAnotherSend(t *testing.T) {
	t.Parallel()
	for _, h := range []struct {
		name  string
		tools delivery.Tools
		// visible are the tool names the model sees: Cuejack's server and
		// another server that also offers send (and, in Codex, its own
		// collaboration send_message).
		visible []string
		cuejack string
	}{
		{"claude", delivery.ToolsOf(claude.Plugin{}),
			[]string{"mcp__plugin_cuejack_cuejack__send", "mcp__plugin_cuejack_cuejack__delegate", "mcp__other__send"},
			"mcp__plugin_cuejack_cuejack__"},
		{"codex", delivery.ToolsOf(&codex.Plugin{}),
			[]string{"mcp__cuejack__send", "mcp__cuejack__delegate", "mcp__other__send", "send_message"},
			"mcp__cuejack__"},
		{"generic", nil, []string{"send", "delegate"}, ""},
	} {
		for _, m := range []struct {
			tool string
			msg  task.PeerMessage
		}{
			{"send", task.PeerMessage{ID: "msg_1", From: "claude-cli-1a2b3c", Thread: "ctx_1"}},
			{"send", task.PeerMessage{ID: "msg_2", From: "claude-impl-1", Thread: "ctx_2", FromTask: "tsk_2", FromContext: "ctx_2"}},
			{"delegate", task.PeerMessage{ID: "msg_3", From: "claude-impl-2", Thread: "ctx_3", FromContext: "ctx_3"}},
			{"send", task.PeerMessage{ID: "msg_4", Schedule: "sch_1", ScheduleName: "daily", ReplyHandle: "claude-cli-1a2b3c", Thread: "ctx_4"}},
		} {
			m.msg.Body = "hi"
			text := h.tools.Text(task.Digest{ID: "dgt_r", Notices: []task.Notice{{ID: "ntc_" + m.msg.ID, Kind: task.NoticeMessage, Message: &m.msg}}})
			got := replyTool.FindStringSubmatch(text)
			if got == nil {
				t.Fatalf("%s %s: no reply line:\n%s", h.name, m.msg.ID, text)
			}
			if want := h.cuejack + m.tool; got[1] != want || !slices.Contains(h.visible, got[1]) {
				t.Fatalf("%s %s: reply names %q, want Cuejack's %q", h.name, m.msg.ID, got[1], want)
			}
		}
	}
	closed := delivery.ReplyAction(task.PeerMessage{From: "claude-impl-2", ID: "msg_5", FromContext: "ctx_5", FromClosed: true, FromLast: "tsk_5"})
	if !reflect.DeepEqual(closed, &delivery.Action{Tool: "delegate", Arguments: delivery.ActionArgs{ReferenceTaskIDs: []string{"tsk_5"}}}) {
		t.Fatalf("closed context: %+v", closed)
	}
	// The typed action carries the tool by Cuejack's own name and the
	// arguments from the message's lineage; a presentation spells it.
	a := delivery.ReplyAction(task.PeerMessage{From: "claude-impl-1", ID: "msg_2", FromTask: "tsk_2", FromContext: "ctx_2"})
	if a.Tool != "send" || !reflect.DeepEqual(a.Arguments, delivery.ActionArgs{To: "tsk_2"}) {
		t.Fatalf("%+v", a)
	}
	if s := delivery.ToolsOf(&codex.Plugin{}).Spell(*a); s.Tool != "mcp__cuejack__send" || !reflect.DeepEqual(s.Arguments, a.Arguments) {
		t.Fatalf("%+v", s)
	}
	if r := delivery.ReplyAction(task.PeerMessage{ID: "msg_6", From: "schedule:sch_1", Schedule: "sch_1", ReplyHandle: "claude-cli-1"}); !reflect.DeepEqual(r,
		&delivery.Action{Tool: "send", Arguments: delivery.ActionArgs{To: "claude-cli-1"}}) {
		t.Fatalf("routed schedule: %+v", r)
	}
	if r := delivery.ReplyAction(task.PeerMessage{ID: "msg_7", From: "schedule:sch_2", Schedule: "sch_2"}); r != nil {
		t.Fatalf("schedule without a route: %+v", r)
	}
	if r := delivery.ReplyAction(task.PeerMessage{ID: "msg_8", From: "x#y", TableDir: task.RemoteFrom, FromContext: "ctx_8"}); !reflect.DeepEqual(r,
		&delivery.Action{Tool: "send", Arguments: delivery.ActionArgs{To: "x#y", ReplyTo: "msg_8"}}) {
		t.Fatalf("table message: %+v", r)
	}
}
