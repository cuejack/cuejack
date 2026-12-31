package local

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// delegate gives B's session a peer task from A's session.
func (r *msgRun) delegate(key, brief string) (service.Task, error) {
	return r.a.agent().Delegate(context.Background(), service.DelegateRequest{Originator: "claude:sa", To: r.hb, Brief: brief, Title: "t " + brief, Key: key})
}

// readOnA is A's session's read of its reference.
func (r *msgRun) readOnA(t *testing.T, id string) service.TaskDetail {
	t.Helper()
	d, err := r.a.agent().Task(context.Background(), id, service.TaskQuery{Originator: "claude:sa"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// assigned waits for B's session to read its assigned notices by poll
// and acknowledges them in turn: the attempts are delivered and bound
// to that turn. It returns them and the text shown.
func (r *msgRun) assigned(t *testing.T, turn string) ([]service.Notice, string) {
	t.Helper()
	ctx := context.Background()
	var got []service.Notice
	var text string
	eventually(t, "the task on B", func() bool {
		p, err := r.b.agent().Poll(ctx, service.WaiterRequest{Originator: "claude:sb", Waiter: "w1"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, text = nil, p.Text
		for _, n := range p.Notices {
			if n.Kind == task.NoticeAssigned || n.Kind == task.NoticeCancelling {
				got = append(got, n)
			}
		}
		return len(got) > 0
	})
	refs := make([]service.NoticeRef, len(got))
	for i, n := range got {
		refs[i] = service.NoticeRef{ID: n.ID, TurnID: turn}
	}
	if _, err := r.b.agent().Ack(ctx, service.AckRequest{Originator: "claude:sb", Refs: refs}); err != nil {
		t.Fatal(err)
	}
	return got, text
}

// results is A's session's pending notices of kind about the task.
func (r *msgRun) results(id, kind string) []service.Notice {
	var out []service.Notice
	for _, n := range r.a.pending("claude:sa") {
		if n.TaskID == id && n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}

// A peer task from A's session to B's session, end to end.
func TestFederationPeerTaskEndToEnd(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	tk, err := r.delegate("k1", "review the api")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Machine != "b" || tk.State != task.Submitted || tk.Deduplicated || !strings.HasPrefix(tk.ID, "task_") {
		t.Fatalf("delegate: %+v", tk)
	}
	ns, text := r.assigned(t, "turn-1")
	n := ns[0]
	if len(ns) != 1 || n.TaskID != tk.ID || n.From != r.ha || n.Machine != "mini" ||
		!strings.Contains(text, "Task "+tk.ID+" (attempt "+n.AttemptID+") from agent "+r.ha) || !strings.Contains(text, "review the api") {
		t.Fatalf("on B: %+v %s", ns, text)
	}
	d := r.readOnA(t, tk.ID)
	if d.State != task.Working || d.Assignee != strings.TrimSuffix(r.hb, "@b") || d.Reachable == nil || !*d.Reachable {
		t.Fatalf("on A: %+v", d)
	}
	// B's context is the link's, assigned to B's session; its originator
	// is the link, never a local agent.
	if got, err := r.onB(t).Get(ctx, tk.ID); err != nil || got.Originator != r.link(t) || got.Assignee != d.Assignee {
		t.Fatalf("B's task: %+v %v", got, err)
	}
	// B's session reports; the result reaches A's session.
	if _, err := r.b.svc.Load().Report(ctx, service.Agent, service.PeerReportRequest{Originator: "claude:sb", TaskID: tk.ID, AttemptID: n.AttemptID,
		Outcome: "succeeded", Summary: "the api is fine"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the result on A", func() bool { return len(r.results(tk.ID, task.NoticeResult)) == 1 })
	res := r.results(tk.ID, task.NoticeResult)[0]
	if res.Machine != "b" || res.Summary != "the api is fine" || res.Outcome != "succeeded" {
		t.Fatalf("result on A: %+v", res)
	}
	x, err := r.a.svc.Load().AcceptTasks(ctx, service.Agent, service.AcceptRequest{Originator: "claude:sa", TaskIDs: []string{tk.ID}, Close: true})
	if err != nil || x.Tasks[0].Outcome != service.Accepted || x.Tasks[0].Machine != "b" || len(x.Contexts) != 1 || !x.Contexts[0].Context.Closed {
		t.Fatalf("accept: %+v %v", x, err)
	}
	if c, err := r.onB(t).Context(ctx, tk.ContextID); err != nil || !c.Closed {
		t.Fatalf("B's context: %+v %v", c, err)
	}
	if d := r.readOnA(t, tk.ID); d.State != task.Completed || d.Report == nil || d.Report.AcceptedAt == "" {
		t.Fatalf("after accept: %+v", d)
	}
	// A second task: its report arrives while A is stopped.
	tk2, err := r.delegate("k2", "check the docs")
	if err != nil {
		t.Fatal(err)
	}
	ns, _ = r.assigned(t, "turn-2")
	n2 := ns[0]
	r.a.halt()
	if _, err := r.b.svc.Load().Report(ctx, service.Agent, service.PeerReportRequest{Originator: "claude:sb", TaskID: tk2.ID, AttemptID: n2.AttemptID,
		Outcome: "failed", Summary: "the docs are missing"}); err != nil {
		t.Fatal(err)
	}
	r.a.start()
	eventually(t, "the late result on A", func() bool { return len(r.results(tk2.ID, task.NoticeResult)) == 1 })
	e, _, _, _ := r.stream()
	r.settled(t, e)
	if got := r.results(tk2.ID, task.NoticeResult); len(got) != 1 || got[0].Outcome != "failed" {
		t.Fatalf("imported again: %+v", got)
	}
	if d := r.readOnA(t, tk2.ID); d.State != task.Failed {
		t.Fatalf("late report on A: %+v", d)
	}
	// tasks lists the open reference beside the local tasks.
	page, err := r.a.agent().Tasks(ctx, service.TasksQuery{Originator: "claude:sa"})
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].ID != tk2.ID || page.Tasks[0].Machine != "b" {
		t.Fatalf("tasks: %+v %v", page, err)
	}
}

// The controls of A's reference apply on B by the peer rules.
func TestFederationPeerControls(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	tk, err := r.delegate("k1", "build it")
	if err != nil {
		t.Fatal(err)
	}
	r.assigned(t, "t1")
	ring := json.RawMessage(`{"state":"working","turnId":"t1","running":true,"prompt":"go","steps":[],"at":"2026-10-14T04:00:00Z"}`)
	if _, err := r.b.agent().ObserveAgent(ctx, service.ObserveRequest{Originator: "claude:sb", Waiter: "w1", Seq: 1, Activity: ring}); err != nil {
		t.Fatal(err)
	}
	d := r.readOnA(t, tk.ID)
	m, err := r.a.agent().Message(ctx, tk.ID, service.MessageRequest{Originator: "claude:sa", Text: "use the new schema"})
	if err != nil || m.Delivery != task.DeliverySteer || m.AttemptID != d.AttemptID {
		t.Fatalf("steer: %+v %v", m, err)
	}
	var steer service.Notice
	eventually(t, "the steer on B", func() bool {
		ns := r.b.messageNotices("claude:sb")
		if len(ns) == 1 {
			steer = ns[0]
		}
		return len(ns) == 1
	})
	if md := steer.Message.Metadata; md.From != r.ha || md.Mode != task.DeliverySteer || md.TurnID != "t1" || steer.Machine != "mini" ||
		!strings.Contains(steer.Message.Parts[0].Text, "Message for task "+tk.ID+" (attempt "+d.AttemptID+")") {
		t.Fatalf("steer on B: %+v %+v", steer, md)
	}
	if again := r.readOnA(t, tk.ID); again.AttemptID != d.AttemptID {
		t.Fatalf("the steer made a new attempt: %+v", again)
	}
	// A followUp is a new attempt at once.
	m, err = r.a.agent().Message(ctx, tk.ID, service.MessageRequest{Originator: "claude:sa", Text: "also add tests", Delivery: task.DeliveryQueue})
	if err != nil || m.AttemptID == d.AttemptID || m.AttemptID == "" {
		t.Fatalf("followUp: %+v %v", m, err)
	}
	if ns, text := r.assigned(t, "t1"); len(ns) != 1 || ns[0].AttemptID != m.AttemptID || !strings.Contains(text, "also add tests") || ns[0].From != r.ha {
		t.Fatalf("the new attempt on B: %+v %s", ns, text)
	}
	// Interrupt and reject are B's refusal; nothing changes there.
	r.readOnA(t, tk.ID)
	for _, mode := range []string{task.DeliveryInterrupt, task.Reject} {
		_, err := r.a.agent().Message(ctx, tk.ID, service.MessageRequest{Originator: "claude:sa", Text: mode, Delivery: mode})
		wantCode(t, err, service.InvalidArgument, "Machine b refused the request: A peer task takes messages with delivery steer or queue only")
	}
	if got := r.readOnA(t, tk.ID); got.AttemptID != m.AttemptID || got.State != task.Working {
		t.Fatalf("after the refusals: %+v", got)
	}
	// A cancel asks B's session, from A's session; its decline confirms.
	if _, err := r.a.agent().Cancel(ctx, tk.ID, service.CancelRequest{Originator: "claude:sa", Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	c, _ := r.assigned(t, "t1")
	if len(c) != 1 || c[0].Kind != task.NoticeCancelling || c[0].From != r.ha || c[0].Machine != "mini" {
		t.Fatalf("cancelling on B: %+v", c)
	}
	if _, err := r.b.svc.Load().Decline(ctx, service.Agent, service.PeerDeclineRequest{Originator: "claude:sb", TaskID: tk.ID, AttemptID: m.AttemptID, Reason: "stopped"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "canceled on A", func() bool { return r.readOnA(t, tk.ID).State == task.Canceled })
	// References and contexts do not cross machines; nothing is sent.
	_, err = r.a.agent().Delegate(ctx, service.DelegateRequest{Originator: "claude:sa", To: r.hb, Brief: "x", ReferenceTaskIDs: []string{tk.ID}})
	wantCode(t, err, service.InvalidArgument, "contextId and referenceTaskIds do not cross machines")
	// delegate does not continue the remote context; message does.
	_, err = r.a.agent().Delegate(ctx, service.DelegateRequest{Originator: "claude:sa", ContextID: tk.ContextID, Brief: "more"})
	wantCode(t, err, service.InvalidArgument, "is on machine b. delegate does not continue it. While its task runs, use send")
}

// A lost reply leaves the task unknown; a repeat settles it by its key and
// never makes a second task.
func TestFederationPeerTaskLostReply(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	onB := func() int {
		list, _, err := r.onB(t).List(ctx, task.TaskFilter{Originator: r.link(t)})
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	const unknown = "The task may have reached machine b. Call delegate again with the same arguments."
	r.a.faults.setOn("drop-reply", federation.DelegatePath)
	_, err := r.delegate("k1", "one")
	wantCode(t, err, service.Unavailable, unknown)
	got, err := r.delegate("k1", "one")
	if err != nil || got.Machine != "b" || onB() != 1 || r.a.faults.count() != 1 {
		t.Fatalf("keyed repeat: %+v %v %d %d", got, err, onB(), r.a.faults.count())
	}
	// A repeat that adds what does not cross machines is refused, keyed
	// or keyless, never the original with the field dropped.
	refs := service.DelegateRequest{Originator: "claude:sa", To: r.hb, Brief: "one", Title: "t one", Key: "k1", ReferenceTaskIDs: []string{got.ID}}
	_, err = r.a.agent().Delegate(ctx, refs)
	wantCode(t, err, service.InvalidArgument, "contextId and referenceTaskIds do not cross machines")
	r.a.faults.set("")
	if _, err := r.delegate("", "keyless refs"); err != nil {
		t.Fatal(err)
	}
	refs.Key, refs.Brief, refs.Title = "", "keyless refs", "t keyless refs"
	_, err = r.a.agent().Delegate(ctx, refs)
	wantCode(t, err, service.InvalidArgument, "contextId and referenceTaskIds do not cross machines")
	// An executor option is refused before anything exists, as for a
	// local peer.
	sent := r.a.faults.count()
	_, err = r.a.agent().Delegate(ctx, service.DelegateRequest{Originator: "claude:sa", To: r.hb, Brief: "fast", Speed: "fast", Key: "k-speed"})
	wantCode(t, err, service.InvalidArgument, "A task for a peer takes only to, brief and title")
	if onB() != 2 || r.a.faults.count() != sent {
		t.Fatalf("a speed request reached b: %d tasks, %d sent", onB(), r.a.faults.count())
	}
	// Another request under the key is conflict, offline too.
	_, err = r.delegate("k1", "other")
	wantCode(t, err, service.Conflict, "The key was used for another request")
	// Keyless: the repeat finds the open forward.
	r.a.faults.setOn("drop-reply", federation.DelegatePath)
	_, err = r.delegate("", "two")
	wantCode(t, err, service.Unavailable, unknown)
	if got, err := r.delegate("", "two"); err != nil || !got.Deduplicated || onB() != 3 || r.a.faults.count() != 1 {
		t.Fatalf("keyless repeat: %+v %v %d", got, err, r.a.faults.count())
	}
	// Lost before B committed: settled refused, final.
	r.a.faults.setOn("refuse", federation.DelegatePath)
	_, err = r.delegate("k3", "three")
	wantCode(t, err, service.Unavailable, unknown)
	held := r.a.faults.body()
	r.a.faults.set("")
	_, err = r.delegate("k3", "three")
	wantCode(t, err, service.Conflict, "was not committed on machine b: It did not commit before it was settled. Nothing runs.")
	var in federation.Delegate
	if err := json.Unmarshal(held, &in); err != nil || in.To == "" || in.From == "" {
		t.Fatalf("held: %s %v", held, err)
	}
	c, h := r.linkClient(t)
	if _, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, in); status(err) != 409 {
		t.Fatalf("delayed original: %v", err)
	}
	if onB() != 3 {
		t.Fatalf("%d tasks on b", onB())
	}
}

// A peer task with B offline, refused by B, or to a renamed machine.
func TestFederationPeerTaskOfflineAndRename(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	tk, err := r.delegate("k1", "one")
	if err != nil {
		t.Fatal(err)
	}
	r.b.halt()
	_, err = r.delegate("k2", "two")
	wantCode(t, err, service.Unavailable, "Machine b is not reachable. Nothing was sent.")
	// The repeat of a committed task answers offline.
	if got, err := r.delegate("k1", "one"); err != nil || got.ID != tk.ID {
		t.Fatalf("offline repeat: %+v %v", got, err)
	}
	r.b.start()
	if got, err := r.delegate("k2", "two"); err != nil || got.Deduplicated {
		t.Fatalf("after b returned: %+v %v", got, err)
	}
	// B refuses a session that ended; A says why. A's view stops first,
	// so A still names the session after it ended.
	other := r.b.session(t, "claude:sc", r.root)
	r.sees(t, r.a, other+"@b")
	r.a.faults.setOn("refuse", federation.StatusPath)
	r.b.session(t, "claude:sx", r.b.dir)
	eventually(t, "A's view of b to stop", func() bool {
		st, err := r.a.owner().Status(ctx, service.StatusRequest{})
		return err == nil && len(st.Machines) == 1 && !st.Machines[0].Reachable
	})
	if _, err := r.b.agent().ReleaseWaiter(ctx, service.WaiterRequest{Originator: "claude:sc", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	_, err = r.a.agent().Delegate(ctx, service.DelegateRequest{Originator: "claude:sa", To: other + "@b", Brief: "x", Key: "k3"})
	wantCode(t, err, service.Conflict, "Machine b refused the task: Agent "+other+" ("+task.Nickname(other)+") ended.")
	r.a.faults.set("")
	// A keyless task, then the pairing removed and another machine
	// paired under the name b.
	if _, err := r.delegate("", "zero"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.owner().RemoveMachine(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if d := r.readOnA(t, tk.ID); d.Reachable == nil || *d.Reachable || d.Machine != "b" {
		t.Fatalf("the old reference: %+v", d)
	}
	c := newFedDaemon(t)
	c.start()
	pairMachines(t, r.a, c)
	// A repeat by key is the request it made: the old machine's task.
	if got, err := r.delegate("k1", "one"); err != nil || got.ID != tk.ID {
		t.Fatalf("keyed repeat after the new pairing: %+v %v", got, err)
	}
	// The same keyless request is new work for the new machine, which has
	// no such session: nothing of the old pairing answers it.
	eventually(t, "the new machine b to answer", func() bool {
		_, err = r.delegate("", "zero")
		return service.CodeOf(err) != service.Unavailable
	})
	wantCode(t, err, service.NotFound, "Machine b has no session")
}
