package task

import (
	"strings"
	"testing"
	"time"
)

// askFixture is one originator with two executor tasks, a and b, and a
// running attempt of a.
type askFixture struct {
	*fixture
	lead, ses string
	a, b      Task
	att       *Attempt
}

func askSetup(t *testing.T) *askFixture {
	f := newFixture(t)
	x := &askFixture{fixture: f, lead: f.peer("lead")}
	x.a = f.delegate("a", "work", func(d *Delegate) { d.Originator = "claude:lead" })
	x.b = f.delegate("b", "work", func(d *Delegate) { d.Originator = "claude:lead" })
	x.ses = f.session(x.a)
	x.att = f.start(x.ses)
	return x
}

func (x *askFixture) send(id, to, text string, ask bool) {
	x.t.Helper()
	x.observe(x.ses, Observation{Kind: ObsSend, AttemptID: x.att.ID, Send: &ObservedSend{SendID: id, To: to, Text: text, At: Stamp(time.Now()), Ask: ask}})
}

func (x *askFixture) last() Notice {
	x.t.Helper()
	ns, err := x.s.Notices(x.ctx, "claude:lead", nil)
	if err != nil || len(ns) == 0 {
		x.t.Fatal(ns, err)
	}
	return ns[len(ns)-1]
}

func TestExecutorAskAndTell(t *testing.T) {
	t.Parallel()
	x := askSetup(t)
	x.send("tell", x.lead, "same", false)
	tell := x.last()
	if tell.Message == nil || tell.Message.Delivery != DeliveryQueue || tell.Message.Control != "" || tell.Message.AskTask != "" {
		t.Fatalf("tell: %+v", tell.Message)
	}
	x.send("ask", "", "same", true)
	n := x.last()
	if n.Message == nil || n.Message.Control != ControlResolving || n.Message.AskTask != x.a.ID || n.Message.To != x.lead || n.Message.ID == tell.Message.ID {
		t.Fatalf("ask: %+v", n.Message)
	}
	d, err := x.s.BeginDigest(x.ctx, "claude:lead", "claude", DigestOptions{})
	if err != nil || d == nil || len(d.Notices) != 1 || d.Notices[0].Message.ID != tell.Message.ID {
		t.Fatalf("the tell goes at once, the unresolved ask waits for its resolver: %+v %v", d, err)
	}
	x.send("sibling", x.executor(x.b.ContextID), "for b", false)
	msgs, err := x.s.Messages(x.ctx, x.b.ID)
	if err != nil || len(msgs) != 1 || msgs[0].Text != "for b" {
		t.Fatal("sibling send is task input", msgs, err)
	}
	x.idle(x.ses, x.att)
	x.send("waiting", x.lead, "after idle", false)
	if n := x.last(); n.Message == nil || n.Message.Body != "after idle" || n.Message.Delivery != DeliveryQueue {
		t.Fatalf("a send from a waiting task is a queue message too: %+v", n)
	}
}

func TestOpenAskRule(t *testing.T) {
	t.Parallel()
	x := askSetup(t)
	asked := func() (string, string) {
		x.t.Helper()
		tk, err := x.s.Get(x.ctx, x.a.ID)
		if err != nil {
			x.t.Fatal(err)
		}
		list, _, err := x.s.StatusTasks(x.ctx, false)
		if err != nil {
			x.t.Fatal(err)
		}
		for _, s := range list {
			if s.ID == x.a.ID {
				return tk.AskedAt, s.AskedAt
			}
		}
		x.t.Fatal("task not in status")
		return "", ""
	}
	if a, s := asked(); a != "" || s != "" {
		t.Fatal("no ask yet", a, s)
	}
	x.send("tell", x.lead, "info", false)
	if a, _ := asked(); a != "" {
		t.Fatal("a tell is no ask")
	}
	x.send("q1", "", "first?", true)
	first, err := x.s.PeerMessageByID(x.ctx, x.last().Message.ID)
	if err != nil {
		t.Fatal(err)
	}
	x.send("q2", "", "second?", true)
	if a, s := asked(); a != first.CreatedAt || s != first.CreatedAt {
		t.Fatal("the oldest open ask", a, s, first.CreatedAt)
	}
	sib := x.observeSibling()
	if a, _ := asked(); a != first.CreatedAt || sib == "" {
		t.Fatal("a sibling's message answered the ask", a)
	}
	// A refusal from Cuejack to the asking task is no answer either.
	x.send("lost", "nobody-000000", "unrelated", false)
	if ms, _ := x.s.Messages(x.ctx, x.a.ID); len(ms) != 2 || !ms[1].FromCuejack {
		t.Fatal("no refusal", ms)
	}
	if a, s := asked(); a != first.CreatedAt || s != first.CreatedAt {
		t.Fatal("a refusal answered the ask", a, s)
	}
	if _, _, err := x.s.Message(x.ctx, MessageIn{Originator: "claude:lead", TaskID: x.a.ID, Key: "answer", Text: "A"}); err != nil {
		t.Fatal(err)
	}
	if a, s := asked(); a != "" || s != "" {
		t.Fatal("answered ask still open", a, s)
	}
	x.send("q3", "", "third?", true)
	if a, _ := asked(); a == "" {
		t.Fatal("a new ask after the answer is open")
	}
	x.report(x.ses, x.att, "succeeded", false)
	if a, s := asked(); a != "" || s != "" {
		t.Fatal("an ended task has no open ask", a, s)
	}
}

// observeSibling has b's executor send a message to a's task.
func (x *askFixture) observeSibling() string {
	x.t.Helper()
	sb := x.session(x.b)
	att := x.start(sb)
	x.observe(sb, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: "from-b", To: x.executor(x.a.ContextID), Text: "hello a", At: Stamp(time.Now())}})
	msgs, err := x.s.Messages(x.ctx, x.a.ID)
	if err != nil || len(msgs) != 1 {
		x.t.Fatal(msgs, err)
	}
	return msgs[0].ID
}

func TestAskRefusedWithoutOriginatorHandle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("a", "work", func(d *Delegate) { d.Originator = "claude:nobody" })
	ses := f.session(tk)
	att := f.start(ses)
	f.observe(ses, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: "q", Text: "?", At: Stamp(time.Now()), Ask: true}})
	// The refusal goes to the asking task, not to an originator notice.
	ms, err := f.s.Messages(f.ctx, tk.ID)
	if err != nil || len(ms) != 1 || !ms[0].FromCuejack ||
		!strings.HasPrefix(ms[0].Text, "Cuejack did not deliver your message to your originator (an ask): your originator is not on the agent roster.") {
		t.Fatal(ms, err)
	}
	if ns, err := f.s.Notices(f.ctx, "claude:nobody", nil); err != nil || len(ns) != 0 {
		t.Fatal(ns, err)
	}
}
