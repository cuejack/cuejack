package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// spellingFake is an attached plugin whose sessions call Cuejack's tools
// by a qualified name (harness.ToolNamer).
type spellingFake struct{ hookFake }

func (spellingFake) ToolName(tool string) string { return "mcp__fake_cuejack__" + tool }

func TestReplySpelledForTheRecipientsHarness(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, spellingFake{})
	ctx := context.Background()
	for _, o := range []string{"hooked:a", "hooked:b"} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: o, Waiter: "w" + o, Cwd: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	to, err := store.AgentsOf(ctx, "hooked:b")
	if err != nil || len(to) != 1 {
		t.Fatal(to, err)
	}
	from, err := store.AgentsOf(ctx, "hooked:a")
	if err != nil || len(from) != 1 {
		t.Fatal(from, err)
	}
	receipt, err := svc.Send(ctx, Agent, SendRequest{Originator: "hooked:a", To: to[0].Handle, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.Hook(ctx, Agent, HookRequest{Originator: "hooked:b", Event: harness.HookStop, TurnID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	want := `Reply: mcp__fake_cuejack__send with to "` + from[0].Handle + `" and replyTo "` + receipt.MessageID + `".`
	if !strings.Contains(out.Text, want) {
		t.Fatalf("digest without the spelled reply %q:\n%s", want, out.Text)
	}
	// A second message for the pull: the hook delivered the first.
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "hooked:a", To: to[0].Handle, Text: "again"}); err != nil {
		t.Fatal(err)
	}
	pulled, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "hooked:b"})
	if err != nil || len(pulled.Notices) != 1 || pulled.Notices[0].Kind != task.NoticeMessage {
		t.Fatalf("%+v, %v", pulled, err)
	}
	if got := pulled.Tools.Name("send"); got != "mcp__fake_cuejack__send" {
		t.Fatalf("pull spelling: %q", got)
	}
}

// Each returned action is executed. A local task continues in its open context
// or a new one; a peer task while its peer runs, else agents.
func TestRefusalsNameTheNextCall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	next := func(t *testing.T, err error) delivery.Action {
		t.Helper()
		e := (*Error)(nil)
		if !errors.As(err, &e) || e.Code != Conflict || e.Next == nil || !strings.HasSuffix(e.Message, delivery.Tools(nil).Call(*e.Next)+".") {
			t.Fatalf("no next call in words and typed: %#v", err)
		}
		return *e.Next
	}
	// do executes a next call as its caller would, adding only what the
	// caller always gives (a brief; a profile or a peer for a new context).
	do := func(t *testing.T, svc *Service, who, to string, a delivery.Action) {
		t.Helper()
		var err error
		switch a.Tool {
		case "delegate":
			in := DelegateRequest{Originator: who, ContextID: a.Arguments.ContextID, ReferenceTaskIDs: a.Arguments.ReferenceTaskIDs, Brief: "again"}
			if in.ContextID == "" {
				in.To = to
				if to == "" {
					in.Profile, in.Cwd, in.Worktree = "fake", t.TempDir(), new(bool)
				}
			}
			_, err = svc.Delegate(ctx, Agent, in)
		case "agents":
			_, err = svc.Agents(ctx, Agent, AgentsRequest{Originator: who})
		default:
			t.Fatalf("unexpected next call %+v", a)
		}
		if err != nil {
			t.Fatalf("next call %+v failed: %v", a, err)
		}
	}
	accept := func(t *testing.T, svc *Service, who, id string, close bool) error {
		t.Helper()
		acc, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: who, TaskIDs: []string{id}, Close: close})
		if err != nil || len(acc.Tasks) != 1 || acc.Tasks[0].Error == nil {
			t.Fatal(acc, err)
		}
		return acc.Tasks[0].Error
	}
	t.Run("local", func(t *testing.T) {
		t.Parallel()
		svc, _ := open(t)
		tk := delegate(t, svc, "me", "k")
		if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "me", Reason: "r"}); err != nil {
			t.Fatal(err)
		}
		_, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "me", Text: "more"})
		if a := next(t, err); !reflect.DeepEqual(a, delivery.Continue(tk.ContextID, tk.ID)) {
			t.Fatalf("ended task: %+v", a)
		}
		a := next(t, accept(t, svc, "me", tk.ID, false))
		if !reflect.DeepEqual(a, delivery.Continue(tk.ContextID, tk.ID)) {
			t.Fatalf("accept without a report: %+v", a)
		}
		do(t, svc, "me", "", a)
		// The continued task is open, so a close keeps the context open, and
		// the next call is still the delegate there.
		if a := next(t, accept(t, svc, "me", tk.ID, true)); a.Arguments.ContextID != tk.ContextID {
			t.Fatalf("accept with close of a context that stays open: %+v", a)
		}
		other := delegate(t, svc, "me", "k2")
		if _, err := svc.Cancel(ctx, Agent, other.ID, CancelRequest{Originator: "me", Reason: "r"}); err != nil {
			t.Fatal(err)
		}
		fresh := delivery.Action{Tool: "delegate", Arguments: delivery.ActionArgs{ReferenceTaskIDs: []string{other.ID}}}
		if a := next(t, accept(t, svc, "me", other.ID, true)); !reflect.DeepEqual(a, fresh) {
			t.Fatalf("accept with close: %+v", a)
		}
		_, err = svc.Message(ctx, Agent, other.ID, MessageRequest{Originator: "me", Text: "more"})
		a = next(t, err)
		if !reflect.DeepEqual(a, fresh) {
			t.Fatalf("ended task in a closed context: %+v", a)
		}
		do(t, svc, "me", "", a)
	})
	for _, ended := range []bool{false, true} {
		t.Run(map[bool]string{false: "peer runs", true: "peer ended"}[ended], func(t *testing.T) {
			t.Parallel()
			names := &sync.Map{}
			svc, _ := openRoster(t, pullFake{names: names})
			h := peers(t, svc, names, map[string]string{"lead": "lead", "peer": "peer", "other": "other"})
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: h["peer"], Brief: "work"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "pull:lead", Reason: "stop"}); err != nil {
				t.Fatal(err)
			}
			if ended {
				if _, err := svc.ReleaseWaiter(ctx, Agent, WaiterRequest{Originator: "pull:peer", Waiter: "wpeer"}); err != nil {
					t.Fatal(err)
				}
			}
			a := next(t, accept(t, svc, "pull:lead", tk.ID, false))
			want := delivery.Continue(tk.ContextID, tk.ID)
			if ended {
				want = delivery.Action{Tool: "agents"}
			}
			if !reflect.DeepEqual(a, want) {
				t.Fatalf("accept of a peer task: %+v, want %+v", a, want)
			}
			_, err = svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "more"})
			if m := next(t, err); !reflect.DeepEqual(m, want) {
				t.Fatalf("message to a peer task: %+v, want %+v", m, want)
			}
			do(t, svc, "pull:lead", h["other"], a)
		})
	}
}

func TestReplyAfterTheSendersContextClosed(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, spellingFake{})
	ctx := context.Background()
	who := "hooked:lead"
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: who, Waiter: "w", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	tk := delegate(t, svc, who, "worker")
	agents, _, err := store.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var sender, receiver string
	for _, a := range agents {
		if a.Kind == task.KindExecutor && a.NativeKey == tk.ContextID {
			sender = a.Handle
		}
		if a.Originator == who && a.Kind == task.KindSession {
			receiver = a.Handle
		}
	}
	if sender == "" || receiver == "" {
		t.Fatal(agents)
	}
	if _, _, err := store.Send(ctx, task.SendIn{Sender: sender, To: receiver, Recipient: receiver, Key: "k", Body: "hello"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: who, Reason: "done", Close: true}); err != nil {
		t.Fatal(err)
	}
	p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: who, Waiter: "w"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := `Reply: mcp__fake_cuejack__delegate with referenceTaskIds ["` + tk.ID + `"], in a new context.`
	if !strings.Contains(p.Text, want) || strings.Contains(p.Text, "contextId") {
		t.Fatalf("want %q:\n%s", want, p.Text)
	}
	pulled, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: who})
	if err != nil || len(pulled.Notices) != 1 {
		t.Fatal(pulled, err)
	}
	a := pulled.Notices[0].Message.Metadata.Reply
	if !reflect.DeepEqual(a, &delivery.Action{Tool: "delegate", Arguments: delivery.ActionArgs{ReferenceTaskIDs: []string{tk.ID}}}) {
		t.Fatalf("pulled reply %+v", a)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Profile: "fake", Cwd: t.TempDir(), Worktree: new(bool), Brief: "reply",
		ReferenceTaskIDs: a.Arguments.ReferenceTaskIDs}); err != nil {
		t.Fatalf("the named reply failed: %v", err)
	}
}

// The reply is compared in the raw notice (what inbox list --json prints), the
// pulled MCP view and the poll text.
func TestScheduledMessageReplies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	published := func(t *testing.T, svc *Service, who string) *delivery.Action {
		t.Helper()
		ns, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: who})
		if err != nil || len(ns.Notices) != 1 || ns.Notices[0].Message == nil {
			t.Fatal(ns, err)
		}
		b, err := delivery.Marshal(ns)
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Notices []struct {
				Message struct {
					Metadata struct {
						Reply *delivery.Action `json:"reply"`
					} `json:"metadata"`
				} `json:"message"`
			} `json:"notices"`
		}
		if err := json.Unmarshal(b, &wire); err != nil || len(wire.Notices) != 1 {
			t.Fatal(string(b), err)
		}
		return wire.Notices[0].Message.Metadata.Reply
	}
	t.Run("routed", func(t *testing.T) {
		t.Parallel()
		svc, store := openRoster(t, spellingFake{})
		svc.SetClock(func() time.Time { return s0 })
		for _, native := range []string{"lead", "target"} {
			if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "hooked:" + native, Waiter: "w" + native, Cwd: "/"}); err != nil {
				t.Fatal(err)
			}
		}
		lead, _ := store.AgentsOf(ctx, "hooked:lead")
		target, _ := store.AgentsOf(ctx, "hooked:target")
		if _, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Originator: "hooked:lead", Name: "routed", Agent: target[0].Handle, Text: "hello", Every: "1h", Zone: "UTC"}); err != nil {
			t.Fatal(err)
		}
		if err := svc.EvaluateSchedules(ctx, s0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "hooked:target", Waiter: "wtarget"}, 0)
		want := `Reply: mcp__fake_cuejack__send with to "` + lead[0].Handle + `" (the session that holds the schedule).`
		if err != nil || !strings.Contains(p.Text, want) {
			t.Fatalf("poll text, want %q: %+v, %v", want, p, err)
		}
		a := published(t, svc, "hooked:target")
		if !reflect.DeepEqual(a, &delivery.Action{Tool: "send", Arguments: delivery.ActionArgs{To: lead[0].Handle}}) {
			t.Fatalf("published reply %+v", a)
		}
		// Executed with every argument it publishes.
		if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "hooked:target", To: a.Arguments.To, ReplyTo: a.Arguments.ReplyTo, Text: "reply"}); err != nil {
			t.Fatalf("the published reply failed: %v", err)
		}
	})
	t.Run("the reader's own", func(t *testing.T) {
		t.Parallel()
		svc, store := openRoster(t, spellingFake{})
		svc.SetClock(func() time.Time { return s0 })
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "hooked:lead", Waiter: "wlead", Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
		lead, _ := store.AgentsOf(ctx, "hooked:lead")
		if _, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Originator: "hooked:lead", Name: "own", Agent: lead[0].Handle, Text: "hello", Every: "1h", Zone: "UTC"}); err != nil {
			t.Fatal(err)
		}
		if err := svc.EvaluateSchedules(ctx, s0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "hooked:lead", Waiter: "wlead"}, 0)
		if err != nil || !strings.Contains(p.Text, "Nothing replies to it.") || strings.Contains(p.Text, "Reply:") {
			t.Fatal(p, err)
		}
		ns, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "hooked:lead"})
		if err != nil || ns.Notices[0].Message.Metadata.Schedule.ReplyTo != "" || published(t, svc, "hooked:lead") != nil {
			t.Fatalf("%+v %v", ns, err)
		}
	})
	t.Run("no route", func(t *testing.T) {
		t.Parallel()
		svc, _, _, _ := beatSetup(t)
		if err := svc.EvaluateSchedules(ctx, s0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "hooked:s1", Waiter: "w1"}, 0)
		if err != nil || !strings.Contains(p.Text, "Nothing replies to it.") || strings.Contains(p.Text, "Reply:") {
			t.Fatal(p, err)
		}
		if a := published(t, svc, "hooked:s1"); a != nil {
			t.Fatalf("a schedule without a route publishes %+v", a)
		}
	})
}
