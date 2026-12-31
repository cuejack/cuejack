package rc_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func line(t *testing.T, kind, text string, e host.Entry) task.Observation {
	t.Helper()
	raw, err := host.EncodeEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	return task.Observation{Kind: kind, Line: text, Entry: raw, Turn: 1}
}

// Live reads are the conversation stream (TestChannelResume).
func TestConversationFromPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	_, sessionID, a := r.work("k1")
	executor := r.column(`SELECT handle FROM agents WHERE kind='executor'`)
	r.observe(sessionID, line(t, task.ObsActivity, "message: hi", host.Entry{Kind: "message", Text: "Hello <b>"}),
		line(t, task.ObsActivity, "tool: ls", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c1", Title: "ls", Status: "completed",
			Input: "command: ls", Output: "a.go"}}))
	read := func(name, args string, want int) string {
		t.Helper()
		return p.expect(name, "conversation.read", args, want)
	}
	item := func(name, id string, want int) string {
		t.Helper()
		return p.expect(name, "conversation.item", `{"handle":"`+executor+`","id":"`+id+`"}`, want)
	}
	var tail service.Conversation
	if err := json.Unmarshal([]byte(read("tail", `{"handle":"`+executor+`"}`, 200)), &tail); err != nil {
		t.Fatal(err)
	}
	n := len(tail.Items)
	if n < 2 || tail.Items[n-2].Text != "Hello <b>" || tail.Items[n-1].Kind != "tool" || tail.Epoch == "" || !tail.Tail ||
		tail.Task == nil || tail.Task.AttemptID != a.ID {
		t.Fatalf("tail = %+v", tail)
	}
	var d service.ConversationDetail
	if err := json.Unmarshal([]byte(item("detail", tail.Items[n-1].ID, 200)), &d); err != nil || d.Output != "a.go" {
		t.Fatalf("detail = %+v %v", d, err)
	}
	item("detail of a message", tail.Items[n-2].ID, 404)
	if tail.Before != "" {
		read("older page", `{"handle":"`+executor+`","before":"`+tail.Before+`"}`, 200)
	}
	read("bad cursor", `{"handle":"`+executor+`","before":"zz"}`, 400)
	read("a live cursor is the stream's", `{"handle":"`+executor+`","after":"x"}`, 400)
	read("unknown agent", `{"handle":"nobody"}`, 404)

	ses, err := r.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	var none service.Conversation
	if err := json.Unmarshal([]byte(read("session", `{"handle":"`+ses.Handle+`"}`, 200)), &none); err != nil ||
		none.Unavailable != "Conversation not available yet." || len(none.Items) != 0 {
		t.Fatalf("session = %+v %v", none, err)
	}
	p.expect("executor input", "agent.input", `{"handle":"`+executor+`","text":"hi","key":"k1"}`, 400)
	if n := r.count(`SELECT COUNT(*) FROM owner_inputs`); n != 0 {
		t.Fatalf("inputs = %d", n)
	}
	if strings.Contains(read("tail again", `{"handle":"`+executor+`"}`, 200), "\\u003c") {
		t.Fatal("the answer is HTML-escaped, unlike its measure (local.R28)")
	}
}

func TestPhoneReadsTheRetentionCut(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	tk, ses, a := r.work("cut")
	executor := r.column(`SELECT handle FROM agents WHERE kind='executor'`)
	for _, text := range []string{"message: one", "message: two", "message: three"} {
		r.observe(ses, line(t, task.ObsActivity, text, host.Entry{Kind: "message", Text: text}))
	}
	r.observe(ses, task.Observation{Kind: task.ObsReport, Turn: 1, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}})
	ctx := context.Background()
	if _, err := r.st.CloseContext(ctx, "orig", tk.ContextID); err != nil {
		t.Fatal(err)
	}
	if n, _, err := r.st.DeleteOldActivity(ctx, task.ActivityCutoff(7, time.Now().AddDate(0, 0, 8)), 2); err != nil || n != 2 {
		t.Fatalf("cut %d lines: %v", n, err)
	}
	var page struct {
		Activity        []string                 `json:"activity"`
		DeletedActivity *service.DeletedActivity `json:"deletedActivity"`
	}
	if err := json.Unmarshal([]byte(p.expect("task", "task.read", `{"id":"`+tk.ID+`"}`, 200)), &page); err != nil {
		t.Fatal(err)
	}
	if page.DeletedActivity == nil || !page.DeletedActivity.Remains || len(page.Activity) < 2 ||
		!strings.HasPrefix(page.Activity[0], "Earlier activity of this closed work was deleted on ") {
		t.Fatalf("task page = %+v, deletedActivity %+v", page.Activity, page.DeletedActivity)
	}
	var tail service.Conversation
	if err := json.Unmarshal([]byte(p.expect("tail", "conversation.read", `{"handle":"`+executor+`"}`, 200)), &tail); err != nil {
		t.Fatal(err)
	}
	if len(tail.Items) < 2 || tail.Items[0].Kind != service.KindActivityDeleted || tail.Items[0].Text != page.Activity[0] || tail.Items[0].Deleted == nil {
		t.Fatalf("conversation = %+v", tail.Items)
	}
}
