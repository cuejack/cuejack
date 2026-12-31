package local

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// read is A's read of a remote task (live when B answers).
func (r *fedRun) read(t *testing.T, id string) service.TaskDetail {
	t.Helper()
	d, err := r.a.agent().Task(context.Background(), id, service.TaskQuery{Originator: "o1"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// waitState waits until A reads the remote task in state (and reason,
// when given).
func (r *fedRun) waitState(t *testing.T, id, state, reason string) service.TaskDetail {
	t.Helper()
	var d service.TaskDetail
	eventually(t, "task "+id+" "+state+" "+reason, func() bool {
		d = r.read(t, id)
		return d.State == state && (reason == "" || d.Reason == reason)
	})
	return d
}

// onB is B's ledger, opened beside its daemon.
func (r *fedRun) onB(t *testing.T) *task.Store {
	t.Helper()
	s, err := task.Open(filepath.Join(r.b.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// link is the link handle of A's grant on B.
func (r *fedRun) link(t *testing.T) string {
	t.Helper()
	g := r.b.list().Granted
	if len(g) != 1 {
		t.Fatalf("grants: %+v", g)
	}
	return task.LinkOriginator(g[0].ID)
}

// delayed starts call with the fault transport delaying the first
// control, waits until it is held, runs move, then lets the control
// reach B and returns call's error.
func (r *fedRun) delayed(t *testing.T, call func() error, move func()) error {
	t.Helper()
	r.a.faults.setOn("delay", federation.ControlPath)
	held := r.a.faults.held
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case <-held:
	case <-time.After(testenv.Scale(10 * time.Second)):
		t.Fatal("the control never reached the transport")
	}
	move()
	r.a.faults.release()
	err := <-done
	r.a.faults.set("")
	return err
}

func TestFederationDelayedControls(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b0 := newFedDaemon(t), newFedDaemon(t)
	// A holds each control while B moves on, which runs a whole task on B:
	// under load that took longer than A's 8 s bound of a remote call, and
	// A's unknown outcome hid B's answer. The claim is B's judgment of a
	// delayed control, not A's bound.
	a.opts.Waits.Remote = time.Minute
	b0.execute()
	r := runOf(t, a, b0)
	ag := r.a.agent()
	b := r.onB(t)

	// A message delayed past the next attempt.
	idle, err := ag.Delegate(ctx, r.request("k1", "idle one"))
	if err != nil {
		t.Fatal(err)
	}
	first := r.waitState(t, idle.ID, task.InputRequired, task.ReasonNoReport)
	err = r.delayed(t, func() error {
		_, err := ag.Message(ctx, idle.ID, service.MessageRequest{Originator: "o1", Text: "late message", Delivery: task.DeliveryQueue})
		return err
	}, func() {
		// On B: a message from A would wait behind the delayed one.
		if _, err := r.b.agent().Message(ctx, idle.ID, service.MessageRequest{Originator: r.link(t), Key: "m2", Text: "next turn"}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the next attempt", func() bool {
			tk, err := b.Get(ctx, idle.ID)
			return err == nil && tk.AttemptID != first.AttemptID && tk.State == task.InputRequired
		})
	})
	wantCode(t, err, service.Conflict, "The task moved on.")
	msgs, err := b.Messages(ctx, idle.ID)
	if err != nil || len(msgs) != 1 || msgs[0].Text != "next turn" {
		t.Fatalf("messages on b: %+v %v", msgs, err)
	}

	// An accept-and-close delayed until the context gained a task (which
	// ended): the accept applies, the close does not.
	done, err := ag.Delegate(ctx, r.request("k3", "fake:report done"))
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(t, done.ID, task.Completed, "")
	var x service.Acceptances
	err = r.delayed(t, func() error {
		var err error
		x, err = r.a.svc.Load().AcceptTasks(ctx, service.Agent, service.AcceptRequest{Originator: "o1", TaskIDs: []string{done.ID}, Close: true})
		return err
	}, func() {
		more, err := r.b.agent().Delegate(ctx, service.DelegateRequest{Originator: r.link(t), ContextID: done.ContextID, Brief: "fake:report more"})
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "the later task to end", func() bool {
			tk, err := b.Get(ctx, more.ID)
			return err == nil && tk.State == task.Completed
		})
		if _, _, err := b.Accept(ctx, r.link(t), more.ID); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil || len(x.Tasks) != 1 || x.Tasks[0].Outcome != service.Accepted || len(x.Contexts) != 1 || x.Contexts[0].Context.Closed {
		t.Fatalf("delayed accept and close: %+v %v", x, err)
	}
	if c, err := b.Context(ctx, done.ContextID); err != nil || c.Closed {
		t.Fatalf("the context closed: %+v %v", c, err)
	}
	if tk, _ := b.Get(ctx, done.ID); tk.Result == nil || tk.Result.AcceptedAt == "" {
		t.Fatalf("the accept did not apply: %+v", tk)
	}

	// A cancel delayed past an owner resolution (a new generation). Last:
	// the crashing brief would reach later prompts as a sibling's.
	crash, err := ag.Delegate(ctx, r.request("k2", "fake:crash-early"))
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(t, crash.ID, task.InputRequired, task.ReasonOwnerResolution)
	err = r.delayed(t, func() error {
		_, err := ag.Cancel(ctx, crash.ID, service.CancelRequest{Originator: "o1", Reason: "late cancel"})
		return err
	}, func() {
		zero := int64(0)
		if _, err := r.b.owner().Resolve(ctx, crash.ID, service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "checked"}); err != nil {
			t.Fatal(err)
		}
		if tk, err := b.Get(ctx, crash.ID); err != nil || tk.Generation != 1 {
			t.Fatalf("resolved: %+v %v", tk, err)
		}
	})
	wantCode(t, err, service.Conflict, "The task moved on.")
	if tk, err := b.Get(ctx, crash.ID); err != nil || tk.CancelRequested || tk.State == task.Canceled {
		t.Fatalf("the late cancel applied: %+v %v", tk, err)
	}
}

func TestFederationControlRepeatsAndSettle(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	ag := r.a.agent()
	b := r.onB(t)
	// The repeats run in A's service under a marked context: only a control
	// that the repeat itself sends counts. A drain can send one meanwhile.
	svc := r.a.svc.Load()
	sentNothing := func(what string) {
		t.Helper()
		if n := r.a.faults.askedOn(federation.ControlPath); n != 0 {
			t.Fatalf("%s sent %d controls to b (%d on the link)", what, n, r.a.faults.count())
		}
	}
	tk, err := ag.Delegate(ctx, r.request("k1", "idle one"))
	if err != nil {
		t.Fatal(err)
	}
	first := r.waitState(t, tk.ID, task.InputRequired, task.ReasonNoReport)
	r.a.faults.setOn("", federation.ControlPath)
	m, err := ag.Message(ctx, tk.ID, service.MessageRequest{Originator: "o1", Key: "m1", Text: "go on"})
	if err != nil || m.ID == "" || m.Key != "m1" || r.a.faults.count() != 1 {
		t.Fatalf("message: %+v %v (%d sent)", m, err, r.a.faults.count())
	}
	body := r.a.faults.body()
	eventually(t, "the next attempt", func() bool {
		x, err := b.Get(ctx, tk.ID)
		return err == nil && x.AttemptID != first.AttemptID && x.State == task.InputRequired
	})
	// A's repeat: the forward answers, nothing is sent.
	again, err := svc.Message(asking(ctx), service.Agent, tk.ID, service.MessageRequest{Originator: "o1", Key: "m1", Text: "go on"})
	if err != nil || again.ID != m.ID {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	sentNothing("the repeat of a committed message")
	// The same request at B again, after the task moved on: its receipt.
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var in federation.Control
	if err := json.Unmarshal(body, &in); err != nil {
		t.Fatal(err)
	}
	rc, err := c.Control(ctx, h.RuntimeID, h.Epoch, in)
	var got service.Message
	if err != nil || rc.Outcome != federation.Committed || json.Unmarshal(rc.Message, &got) != nil || got.ID != m.ID {
		t.Fatalf("receipt at b: %+v %v", rc, err)
	}
	if msgs, _ := b.Messages(ctx, tk.ID); len(msgs) != 1 {
		t.Fatalf("messages on b: %+v", msgs)
	}

	// An unknown message that B applied (its reply lost): the call answers
	// sending; the task moves on to the attempt it started; the repeat,
	// identical but for the fence A would send now, finds the forward, which
	// its drain settles, and nothing is sent again.
	eventually(t, "the reference at the next attempt", func() bool {
		x, err := b.Get(ctx, tk.ID)
		return err == nil && r.read(t, tk.ID).AttemptID == x.AttemptID
	})
	moved := r.read(t, tk.ID).AttemptID
	r.a.faults.setOn("drop-reply", federation.ControlPath)
	sent, err := ag.Message(ctx, tk.ID, service.MessageRequest{Originator: "o1", Text: "once more"})
	if err != nil || sent.State != task.ForwardSending || !strings.Contains(sent.DeliveryNote, "Cuejack confirms it with machine b.") {
		t.Fatalf("lost reply: %+v %v", sent, err)
	}
	r.a.faults.setOn("", federation.ControlPath)
	eventually(t, "the reference past the lost message", func() bool {
		x, err := b.Get(ctx, tk.ID)
		return err == nil && x.AttemptID != moved && x.State == task.InputRequired && r.read(t, tk.ID).AttemptID == x.AttemptID
	})
	eventually(t, "the drain to settle the message", func() bool {
		m3, err := svc.Message(asking(ctx), service.Agent, tk.ID, service.MessageRequest{Originator: "o1", Text: "once more"})
		return err == nil && m3.ID != ""
	})
	sentNothing("the repeat of a message whose reply was lost")
	if msgs, _ := b.Messages(ctx, tk.ID); len(msgs) != 2 {
		t.Fatalf("messages on b: %+v", msgs)
	}

	// A's reference follows B (the idle notice of the next attempt).
	eventually(t, "the reference at the next attempt", func() bool {
		x, err := b.Get(ctx, tk.ID)
		return err == nil && r.read(t, tk.ID).AttemptID == x.AttemptID
	})
	// A lost reply: the cancel committed on B, A does not know; a repeat
	// settles it and sends nothing again.
	r.a.faults.setOn("drop-reply", federation.ControlPath)
	_, err = ag.Cancel(ctx, tk.ID, service.CancelRequest{Originator: "o1", Reason: "stop"})
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	r.a.faults.setOn("", federation.ControlPath)
	x, err := svc.Cancel(asking(ctx), service.Agent, tk.ID, service.CancelRequest{Originator: "o1", Reason: "stop"})
	if err != nil || x.State != task.Canceled || x.Machine != "b" {
		t.Fatalf("settled cancel: %+v %v", x, err)
	}
	sentNothing("the repeat of a cancel whose reply was lost")
	// A cancel B never got: its settle refuses it; the original, delayed,
	// cannot pass the refusal.
	tk2, err := ag.Delegate(ctx, r.request("k2", "idle two"))
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(t, tk2.ID, task.InputRequired, task.ReasonNoReport)
	r.a.faults.setOn("refuse", federation.ControlPath)
	_, err = ag.Cancel(ctx, tk2.ID, service.CancelRequest{Originator: "o1", Reason: "stop"})
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	r.a.faults.setOn("", federation.ControlPath)
	_, err = svc.Cancel(asking(ctx), service.Agent, tk2.ID, service.CancelRequest{Originator: "o1", Reason: "stop"})
	wantCode(t, err, service.Conflict, "was not applied on machine b")
	sentNothing("the repeat of a cancel that b never got")
	if x, _ := b.Get(ctx, tk2.ID); x.CancelRequested {
		t.Fatalf("settled cancel applied: %+v", x)
	}
}

// Serial: it asserts an upper elapsed-time bound.
func TestFederationPartitionGate(t *testing.T) {
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	b.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	r := runOf(t, a, b)
	remote, err := a.agent().Delegate(ctx, r.request("k1", "remote"))
	if err != nil {
		t.Fatal(err)
	}
	a.faults.set("refuse")
	fast := func(what string, call func() error) error {
		t.Helper()
		start := time.Now()
		err := call()
		if d := time.Since(start); d > testenv.Scale(3*time.Second) {
			t.Fatalf("%s took %s", what, d)
		}
		return err
	}
	for _, d := range []*fedDaemon{a, b} {
		var local service.Task
		if err := fast("a local delegate", func() (err error) {
			local, err = d.agent().Delegate(ctx, service.DelegateRequest{Originator: "o2", Profile: "fake", Cwd: d.dir, Brief: "local", Worktree: &off})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := fast("a local cancel", func() error {
			_, err := d.agent().Cancel(ctx, local.ID, service.CancelRequest{Originator: "o2", Reason: "done", Close: true})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	err = fast("a remote cancel", func() error {
		_, err := a.agent().Cancel(ctx, remote.ID, service.CancelRequest{Originator: "o1", Reason: "stop"})
		return err
	})
	wantCode(t, err, service.Unavailable, "not reachable. Nothing was sent.")
	var held service.Message
	err = fast("a remote message", func() (err error) {
		held, err = a.agent().Message(ctx, remote.ID, service.MessageRequest{Originator: "o1", Text: "hello"})
		return err
	})
	if err != nil || held.State != task.ForwardQueued {
		t.Fatalf("held message: %+v %v", held, err)
	}
	if err := fast("a remote read", func() error {
		d, err := a.agent().Task(ctx, remote.ID, service.TaskQuery{Originator: "o1"})
		if err == nil && (d.Reachable == nil || *d.Reachable) {
			t.Fatalf("read while cut: %+v", d)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.faults.set("")
	// A in quarantine sends no control.
	a.halt()
	if _, err := DeclareRestore(ctx, a.dir); err != nil {
		t.Fatal(err)
	}
	a.start()
	a.faults.setOn("", federation.ControlPath)
	_, err = a.agent().Cancel(ctx, remote.ID, service.CancelRequest{Originator: "o1", Reason: "stop"})
	wantCode(t, err, service.Unavailable, "sends nothing to other machines")
	if a.faults.count() != 0 {
		t.Fatal("a control left a machine in quarantine")
	}
	if _, err := a.owner().ReleaseRestore(ctx); err != nil {
		t.Fatal(err)
	}
	if x, err := a.agent().Cancel(ctx, remote.ID, service.CancelRequest{Originator: "o1", Reason: "stop", Close: true}); err != nil ||
		x.State != task.Canceled || x.Closing == nil || !x.Closing.Context.Closed {
		t.Fatalf("cancel after the link is back: %+v %v", x, err)
	}
}

// The orchestrator's calls for a remote task are the local ones: delegate,
// task (after the pushed notice), accept with close; B's task is accepted and
// its context closed, and A's list no longer shows it. respond on a request
// of a task on B is refused.
func TestFederationOrchestratorCalls(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	ag := r.a.agent()
	b := r.onB(t)
	tk, err := ag.Delegate(ctx, r.request("k1", "fake:report done")) // call 1
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the result notice", func() bool {
		n := r.a.pending("o1")
		return len(n) == 1 && n[0].Kind == task.NoticeResult
	})
	d, err := ag.Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"}) // call 2
	if err != nil || d.State != task.Completed || d.Report == nil || d.Machine != "b" {
		t.Fatalf("task: %+v %v", d, err)
	}
	page, err := ag.Tasks(ctx, service.TasksQuery{Originator: "o1"})
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].ID != tk.ID || page.Tasks[0].Machine != "b" {
		t.Fatalf("tasks lists the reference: %+v %v", page, err)
	}
	var x service.Acceptances
	untilKnown(t, "accept", func() error { // call 3
		x, err = r.a.svc.Load().AcceptTasks(ctx, service.Agent, service.AcceptRequest{Originator: "o1", TaskIDs: []string{tk.ID}, Close: true})
		if err == nil && len(x.Tasks) == 1 && x.Tasks[0].Error != nil {
			return x.Tasks[0].Error
		}
		return err
	})
	if err != nil || x.Tasks[0].Outcome != service.Accepted || x.Tasks[0].Machine != "b" || len(x.Contexts) != 1 || !x.Contexts[0].Context.Closed {
		t.Fatalf("accept: %+v %v", x, err)
	}
	// Acceptance on B does not acknowledge A's imported notice. It stays
	// readable until A explicitly acknowledges it.
	pending := r.a.pending("o1")
	if len(pending) != 1 || pending[0].TaskID != tk.ID {
		t.Fatalf("remote acceptance changed local notices: %+v", pending)
	}
	if _, err := ag.Ack(ctx, service.AckRequest{Originator: "o1", IDs: []string{pending[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if pending := r.a.pending("o1"); len(pending) != 0 {
		t.Fatalf("ack did not settle import: %+v", pending)
	}

	if c, err := b.Context(ctx, tk.ContextID); err != nil || !c.Closed {
		t.Fatalf("b's context: %+v %v", c, err)
	}
	if bt, _ := b.Get(ctx, tk.ID); bt.Result == nil || bt.Result.AcceptedAt == "" {
		t.Fatalf("b's task: %+v", bt)
	}
	if page, err := ag.Tasks(ctx, service.TasksQuery{Originator: "o1"}); err != nil || len(page.Tasks) != 0 {
		t.Fatalf("an accepted remote task is still listed: %+v %v", page, err)
	}
	if page, err := ag.Tasks(ctx, service.TasksQuery{Originator: "o1", All: true}); err != nil || len(page.Tasks) != 1 {
		t.Fatalf("all: %+v %v", page, err)
	}

	// A permission request of a task on B is answered on B. A's import of
	// the approval notice is held until a live read applied the task at
	// the same version: the imported snapshot still names the approval.
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.a.faults.setRewrite(federation.NoticesPath, pageOf(func(p *federation.NoticePage) {
		for _, n := range p.Notices {
			if n.Kind == task.NoticeApproval {
				once.Do(func() { close(held) })
				<-release
				return
			}
		}
	}))
	p, err := ag.Delegate(ctx, r.request("k2", "fake:permit"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-held:
	case <-time.After(testenv.Scale(10 * time.Second)):
		t.Fatal("the approval notice never reached a")
	}
	approval := r.read(t, p.ID).ApprovalID
	close(release)
	r.a.faults.setRewrite(federation.NoticesPath, nil)
	if approval == "" {
		t.Fatal("the live read names no approval")
	}
	var got service.Notice
	eventually(t, "the approval notice", func() bool {
		for _, n := range r.a.pending("o1") {
			if n.Kind == task.NoticeApproval {
				got = n
				return true
			}
		}
		return false
	})
	// The imported notice says what the call on B will do, and so does A's
	// digest entry.
	if got.Summary != "command: printf fixture > effect-fixture" || got.Detail != "" || got.Machine != "b" {
		t.Fatalf("imported approval notice = %+v", got)
	}
	text := delivery.Tools(nil).Text(task.Digest{ID: "dgt_t", Notices: []task.Notice{{ID: got.ID, Kind: got.Kind, TaskID: got.TaskID, ApprovalID: got.ApprovalID,
		Summary: got.Summary, Machine: got.Machine}}})
	if !strings.Contains(text, ", approval "+got.ApprovalID+": command: printf fixture > effect-fixture; answer it on machine b\n") {
		t.Fatalf("digest:\n%s", text)
	}
	_, err = ag.Decide(ctx, approval, service.DecideRequest{Originator: "o1", Escalate: true, Reason: "check"})
	wantCode(t, err, service.PermissionDenied, "Answer it on machine b.")
	if page, err := ag.Tasks(ctx, service.TasksQuery{Originator: "o1", Reason: task.ReasonApproval}); err != nil || len(page.Tasks) != 1 ||
		page.Tasks[0].ApprovalID != approval {
		t.Fatalf("approval line: %+v %v", page, err)
	}
}

func TestFederationMachinesView(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	if _, err := r.a.agent().Status(ctx, service.StatusRequest{}); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("agent status: %v", err)
	}
	machine := func() service.MachineView {
		t.Helper()
		st, err := r.a.owner().Status(ctx, service.StatusRequest{})
		if err != nil || len(st.Machines) > 1 {
			t.Fatalf("machines: %+v %v", st.Machines, err)
		}
		if len(st.Machines) == 0 {
			return service.MachineView{}
		}
		return st.Machines[0]
	}
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var m service.MachineView
	// B's view as A reads it: B's status for a paired machine, whose
	// revision is not the owner's (that one also covers B's view of A).
	eventually(t, "b's view", func() bool {
		bv, err := c.View(ctx, h.RuntimeID, "", 0)
		m = machine()
		return err == nil && m.Reachable && m.RuntimeID == h.RuntimeID && m.Revision == bv.Revision && m.View != nil
	})
	if m.Name != "b" || m.UpdatedSecondsAgo == nil || m.ObservedAt == "" || m.Reconnecting {
		t.Fatalf("view: %+v", m)
	}
	// A change on B reaches A's view by revision.
	before := m.Revision
	if _, err := r.a.agent().Delegate(ctx, r.request("k1", "one")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the new revision", func() bool {
		bv, _ := c.View(ctx, h.RuntimeID, "", 0)
		m = machine()
		return m.Revision != before && m.Revision == bv.Revision
	})
	// Wake the current long poll with a real revision change, then cut
	// the next read. The complete backoff sequence and reset run on the
	// virtual clock in service.TestViewWorkerBackoff.
	r.a.faults.set("refuse")
	if _, err := r.b.agent().Delegate(ctx, service.DelegateRequest{Originator: "local", Key: "wake-view", Profile: "fake", Cwd: r.b.dir, Brief: "wake the status read", Worktree: &off}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the failed read", func() bool {
		m = machine()
		return m.Reconnecting
	})
	if m.Reachable || m.UnreachableSince == "" || m.Error == "" || m.RetryMillis < 250 || m.RetryMillis > 8000 {
		t.Fatalf("reconnecting: %+v", m)
	}
	// After the gap the next read is a whole snapshot at once, not a
	// wait on the last revision.
	r.a.faults.set("")
	testenv.Eventually(t, "the whole snapshot after the gap", 10*time.Second, func() bool {
		m = machine()
		return m.Reachable && !m.Reconnecting && m.View != nil
	})
	if !strings.Contains(m.ObservedAt, "T") {
		t.Fatalf("observed: %+v", m)
	}
}

// The message's text is about 1 MiB once escaped, the request's own limit.
func TestFederationLargeMessageReceipt(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	ag := r.a.agent()
	tk, err := ag.Delegate(ctx, r.request("k1", "one"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("\x01", 169<<10)
	m, err := ag.Message(ctx, tk.ID, service.MessageRequest{Originator: "o1", Key: "m1", Text: text})
	if err != nil || m.ID == "" {
		t.Fatalf("first: %+v %v", m, err)
	}
	if n := len(r.a.faults.body()); n >= federation.MaxBody {
		t.Fatalf("request %d bytes", n)
	}
	r.a.faults.setOn("drop-reply", federation.ControlPath)
	if sent, err := ag.Message(ctx, tk.ID, service.MessageRequest{Originator: "o1", Key: "m2", Text: text}); err != nil || sent.State != task.ForwardSending {
		t.Fatalf("lost reply: %+v %v", sent, err)
	}
	r.a.faults.setOn("", federation.ControlPath)
	var m2 service.Message
	eventually(t, "the drain to settle m2", func() bool {
		m2, err = ag.Message(ctx, tk.ID, service.MessageRequest{Originator: "o1", Key: "m2", Text: text})
		return err == nil && m2.ID != ""
	})
	if m2.ID == m.ID || r.a.faults.count() != 0 {
		t.Fatalf("settled: %+v (%d sent)", m2, r.a.faults.count())
	}
	msgs, err := r.onB(t).Messages(ctx, tk.ID)
	if err != nil || len(msgs) != 2 || msgs[1].Text != text {
		t.Fatalf("messages on b: %d %v", len(msgs), err)
	}
}

// Two idle machines paired both ways (one ceremony), each with the view
// scope.
func TestFederationReciprocalViewsStayQuiet(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	pairMachines(t, a, b)
	twoWay(t, a, b)
	viewed := func(d *fedDaemon) bool {
		st, err := d.owner().Status(ctx, service.StatusRequest{})
		return err == nil && len(st.Machines) == 1 && st.Machines[0].Reachable && st.Machines[0].View != nil
	}
	eventually(t, "both views", func() bool { return viewed(a) && viewed(b) })
	time.Sleep(time.Second)
	a.faults.setOn("", federation.StatusPath)
	b.faults.setOn("", federation.StatusPath)
	// Views that wake each other answer about three times a second.
	time.Sleep(1500 * time.Millisecond)
	if na, nb := a.faults.count(), b.faults.count(); na > 1 || nb > 1 {
		t.Fatalf("idle views woke each other: %d and %d status answers in 1.5 s", na, nb)
	}
}
