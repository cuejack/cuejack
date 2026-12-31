package service

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// An idle agent has its last reply as one plain line, a session's from its
// status read and an executor's from its journal, and keeps it while it works;
// no status document has the words.
func TestStatusReply(t *testing.T) {
	t.Parallel()
	push := pushFake{seen: map[string]harness.Observation{}}
	svc, store := openRoster(t, push)
	ctx := context.Background()
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:orc"}); err != nil {
		t.Fatal(err)
	}
	tk := delegate(t, svc, "push:orc", "k1")
	ended := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	push.seen["orc"] = harness.Observation{Status: task.StatusWorking, Reply: harness.Reply{At: ended, Text: "An older answer"}}
	read := func() (map[string]StatusAgent, Status) {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]StatusAgent{}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					out[a.Kind] = a
				}
			}
		}
		return out, st
	}
	if got, _ := read(); got[task.KindSession].Handle == "" || got[task.KindSession].Reply != nil || got[task.KindExecutor].Reply != nil {
		t.Fatalf("agents at work have a reply: %+v", got)
	}

	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	line := func(seq int64, e host.Entry) task.Observation {
		o := mustEntry(task.ObsActivity, "line", e)
		o.Seq, o.AttemptID, o.At = seq, a.ID, fmt.Sprintf("2026-12-24T09:%02d:00Z", seq)
		return o
	}
	if err := store.Import(ctx, c.SessionID, 0, 9, []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		line(2, host.Entry{Kind: "message", Text: "I look at the parser."}),
		line(3, host.Entry{Kind: "message", Text: "## The parser is **fixed**\n\nDetails."}), line(4, host.Entry{Kind: "message", Text: "and more", Cont: true}),
		line(5, host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c", Kind: "other", Title: "task_done", Input: "in", Output: "out"}}),
		line(6, host.Entry{Kind: "permission", Tool: &host.EntryTool{Title: "Run it"}}), line(7, host.Entry{Kind: "thought", Text: "Hm."}),
		{Seq: 8, Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		{Seq: 9, Kind: task.ObsTurnEnd, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	push.seen["orc"] = harness.Observation{Status: task.StatusIdle, Reply: harness.Reply{ID: "t1", At: ended, Text: "\n**Ready.** Pick `A` or B.\n" + strings.Repeat("x", 9<<10)}}
	got, before := read()
	if r := got[task.KindSession].Reply; r == nil || *r != (StatusReply{ID: "t1", At: "2026-12-24T09:00:00Z", Line: "Ready. Pick A or B."}) {
		t.Fatalf("the session's reply: %+v", r)
	}
	if r := got[task.KindExecutor].Reply; r == nil || r.Line != "The parser is fixed" || !strings.HasPrefix(r.At, "2026-12-24T09:03:00") {
		t.Fatalf("the executor's reply: %+v", r)
	}
	// It is called what the conversation calls it.
	conv, err := svc.Conversation(ctx, Owner, ConversationRequest{Handle: got[task.KindExecutor].Handle})
	if i := slices.IndexFunc(conv.Items, func(it ConversationItem) bool { return it.ID == got[task.KindExecutor].Reply.ID }); err != nil || i < 0 || !strings.Contains(conv.Items[i].Text, "The parser is") {
		t.Fatalf("no item %+v: %v %+v", got[task.KindExecutor].Reply, err, conv.Items)
	}
	if b, err := json.Marshal(before); err != nil || strings.Contains(string(b), "Pick A or B") || strings.Contains(string(b), "parser is fixed") {
		t.Fatalf("a status document has what an agent said: %v", err)
	}

	// Another reply, also of the same second and words, moves what the phone's stream waits for, never the revision.
	push.seen["orc"] = harness.Observation{Status: task.StatusIdle, Reply: harness.Reply{ID: "t2", At: ended, Text: "Ready. Pick A or B."}}
	_, after := read()
	if before.Revision != after.Revision || DeliveryCursor(before) == DeliveryCursor(after) {
		t.Fatalf("revision %s, %s; cursor %s, %s", before.Revision, after.Revision, DeliveryCursor(before), DeliveryCursor(after))
	}
	// At work and while it waits it keeps the last one: a step moves what the
	// stream waits for as before, the reply never does.
	idle, seen := got, map[string]bool{}
	for _, o := range []harness.Observation{{Status: task.StatusWorking}, {Status: task.StatusWorking, Reply: harness.Reply{ID: "t3", Text: "Not ended."}},
		{Status: task.StatusWorking}, {Status: task.StatusWaitingOnUser}, {Status: task.StatusIdle}} {
		push.seen["orc"] = o
		got, st := read()
		id := "t2"
		if o.Status == task.StatusIdle {
			id = "" // the newest turn said nothing: no new reply
		}
		if r := got[task.KindSession].Reply; r == nil || r.ID != id || r.Line != "Ready. Pick A or B." {
			t.Fatalf("%+v: the reply %+v", o, r)
		}
		if o.Status == task.StatusWorking {
			seen[DeliveryCursor(st)] = true
		}
	}
	if len(seen) != 1 {
		t.Fatalf("a working session's reply moved the cursor: %d cursors", len(seen))
	}
	push.seen["orc"] = harness.Observation{Status: task.StatusUnverifiable}
	if got, _ := read(); got[task.KindSession].Reply != nil {
		t.Fatalf("a session that is not seen has a reply: %+v", got[task.KindSession].Reply)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "push:orc", ContextID: tk.ContextID, Brief: "continue", Key: "k2"}); err != nil {
		t.Fatal(err)
	}
	if a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" }); err != nil || a == nil {
		t.Fatal(err)
	}
	if got, _ := read(); got[task.KindExecutor].Status != task.StatusWorking || !reflect.DeepEqual(got[task.KindExecutor].Reply, idle[task.KindExecutor].Reply) {
		t.Fatalf("the executor at work: %+v", got[task.KindExecutor])
	}
	// A turn that ended with no known text still names a reply.
	push.seen["orc"] = harness.Observation{Status: task.StatusIdle, Reply: harness.Reply{ID: "t3", At: ended}}
	if got, _ := read(); got[task.KindSession].Reply == nil || got[task.KindSession].Reply.Line != "" {
		t.Fatalf("a reply without a text: %+v", got[task.KindSession].Reply)
	}
}

// A reply that ended and was followed by a new turn between two status reads is
// the last one; an older snapshot does not bring back the one before it.
func TestAReportsReplyIsKept(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, gatedFake{pullFake{names: &sync.Map{}}})
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s", Waiter: "w1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	for i, report := range []string{`{"turnId":"t1","text":"One."}`, `{"turnId":"t2"}`, `{"turnId":"t2","text":"Two."}`, `{"turnId":"t3"}`} {
		if o, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s", Waiter: "w1", Seq: int64(i + 1), Activity: json.RawMessage(report)}); err != nil || !o.Recorded {
			t.Fatal(o, err)
		}
	}
	// Each is behind the report that gave the last one.
	old := &StatusReply{ID: "t1", Line: "One."}
	a, err := store.AgentsOf(ctx, "pull:s")
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	svc.replies.keep("pull:s", old, replyOrder{"pull:s", a[0].Incarnation, 1})
	svc.replies.keep("pull:s", old, replyOrder{"pull:s", a[0].Incarnation - 1, 9})
	if r := svc.lastReply("pull:s", task.StatusWorking, nil, replyOrder{}); r == nil || *r != (StatusReply{ID: "t2", Line: "Two."}) {
		t.Fatalf("the last reply: %+v", r)
	}
}

func TestLastRepliesAreBounded(t *testing.T) {
	t.Parallel()
	var l lastReplies
	for i := range task.MaxRoster + 5 {
		l.keep(fmt.Sprint(i), &StatusReply{ID: "r"}, replyOrder{})
	}
	if len(l.m) != task.MaxRoster || l.keep("4", nil, replyOrder{}) != nil || l.keep("5", nil, replyOrder{}) == nil {
		t.Fatalf("%d kept, not the newest", len(l.m))
	}
	if l.keep("", &StatusReply{ID: "r"}, replyOrder{}) != nil {
		t.Fatal("an agent without a key has a reply")
	}
}
