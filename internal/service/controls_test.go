package service

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// linkFixture is B with a machine grant and one link task, submitted
// (no executor runs it).
type linkFixture struct {
	t     *testing.T
	ctx   context.Context
	svc   *Service
	s     *task.Store
	g     MachineGrant
	epoch string
	root  string
	task  federation.Task
	keys  int
}

func newLinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	ctx := context.Background()
	svc, s := open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if _, err := s.CreateInvitation(ctx, "mini", task.TokenHash("cjs_x"), task.Scopes{Projects: []string{root}}, at, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	g, _, err := s.Pair(ctx, task.PairRequest{SecretHash: task.TokenHash("cjs_x"), PairingID: "pai_mini1", MachineID: "mch_" + strings.Repeat("a", 32),
		Fingerprint: task.TokenHash("key")}, at)
	if err != nil {
		t.Fatal(err)
	}
	h, err := svc.FederationHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f := &linkFixture{t: t, ctx: ctx, svc: svc, s: s, g: wireMachineGrant(g), epoch: h.Epoch, root: root}
	f.task = f.delegate("one")
	return f
}

func (f *linkFixture) key() string {
	f.keys++
	return "fwd_" + strings.Repeat("0", 31) + string(rune('a'+f.keys))
}

func (f *linkFixture) delegate(brief string) federation.Task {
	f.t.Helper()
	no := false
	r, err := f.svc.LinkDelegate(f.ctx, f.g, f.epoch, federation.Delegate{Key: f.key(), Profile: "fake", Cwd: f.root, Brief: brief, Worktree: &no})
	if err != nil {
		f.t.Fatal(err)
	}
	return *r.Task
}

func (f *linkFixture) control(in federation.Control) (federation.Receipt, error) {
	if in.Key == "" {
		in.Key = f.key()
	}
	if in.TaskID == "" {
		in.TaskID = f.task.TaskID
	}
	return f.svc.LinkControl(f.ctx, f.g, f.epoch, in)
}

func (f *linkFixture) get(id string) task.Task {
	f.t.Helper()
	t, err := f.s.Get(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

func (f *linkFixture) messages(id string) int {
	f.t.Helper()
	m, err := f.s.Messages(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(m)
}

func TestLinkControlFence(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	for _, in := range []federation.Control{
		{Kind: federation.ControlCancel, Reason: "stop", Generation: 1},
		{Kind: federation.ControlCancel, Reason: "stop", AttemptID: "att_other"},
		{Kind: federation.ControlMessage, Text: "hello", Generation: 1},
		{Kind: federation.ControlMessage, Text: "hello", AttemptID: "att_other"},
		{Kind: federation.ControlAccept, Generation: 1},
	} {
		if _, err := f.control(in); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "The task moved on.") {
			t.Fatalf("%+v: %v", in, err)
		}
	}
	if tk := f.get(f.task.TaskID); tk.CancelRequested || tk.State != task.Submitted || f.messages(tk.ID) != 0 {
		t.Fatalf("a stale control changed the task: %+v, %d messages", tk, f.messages(tk.ID))
	}
	// The fence that matches applies.
	r, err := f.control(federation.Control{Kind: federation.ControlMessage, Text: "hello"})
	if err != nil || r.Outcome != federation.Committed || len(r.Message) == 0 || f.messages(f.task.TaskID) != 1 {
		t.Fatalf("message: %+v %v", r, err)
	}
}

func TestLinkControlReceipts(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	msg := federation.Control{Key: f.key(), Kind: federation.ControlMessage, Text: "hello"}
	first, err := f.control(msg)
	if err != nil {
		t.Fatal(err)
	}
	cancel, err := f.control(federation.Control{Kind: federation.ControlCancel, Reason: "stop"})
	if err != nil || cancel.Task == nil || !strings.Contains(string(cancel.Task.Detail), `"state":"canceled"`) {
		t.Fatalf("cancel: %+v %v", cancel, err)
	}
	// The task ended; the message's repeat is still its receipt.
	again, err := f.control(msg)
	if err != nil || again.Outcome != federation.Committed || messageID(again) == "" || messageID(again) != messageID(first) || f.messages(f.task.TaskID) != 1 {
		t.Fatalf("repeat after the task moved: %+v %v", again, err)
	}
	changed := msg
	changed.Text = "other"
	if _, err := f.control(changed); CodeOf(err) != Conflict {
		t.Fatalf("another request under the key: %v", err)
	}
	if _, err := f.svc.LinkControl(f.ctx, f.g, "hep_"+strings.Repeat("0", 32), federation.Control{Key: f.key(), Kind: federation.ControlAccept,
		TaskID: f.task.TaskID}); CodeOf(err) != Conflict {
		t.Fatalf("another epoch: %v", err)
	}
	// A settled key: the original that arrives later fails on it.
	late := federation.Control{Key: f.key(), Kind: federation.ControlMessage, Text: "late", TaskID: f.delegate("two").TaskID}
	if r, err := f.svc.LinkSettle(f.ctx, f.g, f.epoch, late.Key); err != nil || r.Outcome != federation.Refused {
		t.Fatalf("settle: %+v %v", r, err)
	}
	if _, err := f.control(late); CodeOf(err) != Conflict || f.messages(late.TaskID) != 0 {
		t.Fatalf("late original after settle: %v", err)
	}
	// A settle of a committed control answers its receipt.
	if r, err := f.svc.LinkSettle(f.ctx, f.g, f.epoch, msg.Key); err != nil || r.Outcome != federation.Committed || messageID(r) != messageID(first) {
		t.Fatalf("settle of a committed control: %+v %v", r, err)
	}
}

// A control passed its receipt check before another request under the
// key committed.
func TestLinkControlReceiptInTransaction(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	in := federation.Control{Key: f.key(), Kind: federation.ControlMessage, Text: "hello"}
	if _, err := f.control(in); err != nil {
		t.Fatal(err)
	}
	other := in
	other.Text = "other"
	rin := task.ReceiptIn{Grant: f.g.ID, Key: in.Key, Digest: digestOf(other), Epoch: f.epoch}
	zero := int64(0)
	if _, err := f.s.Cancel(f.ctx, task.CancelRequest{Originator: task.LinkOriginator(f.g.ID), TaskID: f.task.TaskID, Reason: "stop",
		Generation: &zero, Receipt: &rin}); !errors.Is(err, task.ErrConflict) {
		t.Fatalf("cancel under a committed key: %v", err)
	}
	if tk := f.get(f.task.TaskID); tk.CancelRequested {
		t.Fatal("the cancel applied")
	}
	// The same message under the key with another fence, past the first
	// check (they arrived together): the receipt refuses it, never the
	// local repeat of an equal message.
	moved := in
	moved.Generation = 1
	rin = task.ReceiptIn{Grant: f.g.ID, Key: in.Key, Digest: digestOf(moved), Epoch: f.epoch}
	if _, err := f.svc.Message(f.ctx, Agent, f.task.TaskID, MessageRequest{Originator: task.LinkOriginator(f.g.ID), Key: in.Key, Text: in.Text,
		receipt: &rin, fence: &fence{generation: 1}}); CodeOf(err) != Conflict {
		t.Fatalf("message under a committed key with another fence: %v", err)
	}
}

func messageID(r federation.Receipt) string {
	var m Message
	_ = json.Unmarshal(r.Message, &m)
	return m.ID
}

func TestLinkControlCloseLast(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	// A later task in the context, which ends: the named task is not the
	// last, so nothing closes.
	link := task.LinkOriginator(f.g.ID)
	later, err := f.svc.Delegate(f.ctx, Agent, DelegateRequest{Originator: link, ContextID: f.task.ContextID, Brief: "later"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Cancel(f.ctx, Agent, later.ID, CancelRequest{Originator: link, Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	r, err := f.control(federation.Control{Kind: federation.ControlCancel, Reason: "stop", Close: true})
	if err != nil || r.Closed {
		t.Fatalf("closed through a task that is not the last: %+v %v", r, err)
	}
	if c, _ := f.s.Context(f.ctx, f.task.ContextID); c.Closed {
		t.Fatal("the context closed")
	}
	// The last task, with none open: it closes.
	one := f.delegate("alone")
	r, err = f.control(federation.Control{Kind: federation.ControlCancel, Reason: "stop", Close: true, TaskID: one.TaskID})
	if c, _ := f.s.Context(f.ctx, one.ContextID); err != nil || !r.Closed || !c.Closed {
		t.Fatalf("last task: %+v %v %v", r, err, c.Closed)
	}
	// The last task while another is open: nothing closes.
	two := f.delegate("two")
	open, err := f.svc.Delegate(f.ctx, Agent, DelegateRequest{Originator: link, ContextID: two.ContextID, Brief: "open"})
	if err != nil {
		t.Fatal(err)
	}
	r, err = f.control(federation.Control{Kind: federation.ControlCancel, Reason: "stop", Close: true, TaskID: open.ID, Generation: 0})
	if c, _ := f.s.Context(f.ctx, two.ContextID); err != nil || r.Closed || c.Closed {
		t.Fatalf("closed with an open task: %+v %v", r, err)
	}
}

func TestLinkViewNeedsTheScope(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	if _, err := f.svc.LinkView(f.ctx, f.g, "", 0); CodeOf(err) != PermissionDenied {
		t.Fatalf("without view: %v", err)
	}
	f.g.Scopes.View = true
	// This machine's own view of another one stays here: views never nest.
	f.svc.views.observed("pai_c", f.svc.views.open("pai_c", "c", "mch_c"), "run_c", &Status{Revision: "r_c"})
	v, err := f.svc.LinkView(f.ctx, f.g, "", 0)
	var st Status
	if err != nil || v.Revision == "" || json.Unmarshal(v.Status, &st) != nil || st.Machines != nil {
		t.Fatalf("with view: %+v %v", v, err)
	}
	// This machine's views change; the revision it sends does not, and a
	// wait on it is not woken.
	f.svc.views.observed("pai_c", f.svc.views.open("pai_c", "c", "mch_c"), "run_c2", &Status{Revision: "r_c2"})
	start := time.Now()
	again, err := f.svc.LinkView(f.ctx, f.g, v.Revision, 1)
	if err != nil || again.Revision != v.Revision || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("a hidden view changed the sent revision: %s -> %s after %s, %v", v.Revision, again.Revision, time.Since(start), err)
	}
	if _, err := f.svc.LinkView(f.ctx, f.g, "", federation.MaxPullWait+1); CodeOf(err) != InvalidArgument {
		t.Fatalf("wait past its bound: %v", err)
	}
}

func TestMachineViews(t *testing.T) {
	t.Parallel()
	var v machineViews
	old := v.open("pai_1", "b", "mch_1")
	cur := v.open("pai_1", "b", "mch_1")
	v.observed("pai_1", old, "run_old", &Status{Revision: "r_old"})
	v.failed("pai_1", old, errors.New("old"), time.Second)
	if l := v.list(); len(l) != 1 || l[0].RuntimeID != "" || l[0].Reconnecting {
		t.Fatalf("an earlier worker's answer applied: %+v", l)
	}
	v.observed("pai_1", cur, "run_1", &Status{Revision: "r_1"})
	l := v.list()
	if len(l) != 1 || l[0].RuntimeID != "run_1" || l[0].Revision != "r_1" || !l[0].Reachable || l[0].UpdatedSecondsAgo == nil {
		t.Fatalf("view: %+v", l)
	}
	st := Status{Machines: l}
	first, err := revision(st)
	if err != nil {
		t.Fatal(err)
	}
	later := l[0]
	age := int64(40)
	later.UpdatedSecondsAgo, later.ObservedAt = &age, "2026-10-14T00:00:00Z"
	if again, _ := revision(Status{Machines: []MachineView{later}}); again != first {
		t.Fatal("the revision follows a view's age")
	}
	v.failed("pai_1", cur, errors.New("cut"), 8*time.Second)
	if failed, _ := revision(Status{Machines: v.list()}); failed == first {
		t.Fatal("the revision ignores reachability")
	}
	v.close("pai_1", old)
	if len(v.list()) != 1 {
		t.Fatal("an earlier worker closed the view")
	}
	v.close("pai_1", cur)
	if len(v.list()) != 0 {
		t.Fatal("the view outlived its worker")
	}
}

func TestLinkRequestGate(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	other := "hep_" + strings.Repeat("0", 32)
	gate := func(name string, send func(epoch string, changed bool) (federation.Receipt, error), effects func() int) {
		t.Helper()
		first, err := send(f.epoch, false)
		if err != nil || first.Outcome != federation.Committed || first.Task == nil {
			t.Fatalf("%s: %+v %v", name, first, err)
		}
		n := effects()
		// The task moves on: a later control of it commits.
		if _, err := f.control(federation.Control{Kind: federation.ControlMessage, Text: "later", TaskID: first.Task.TaskID}); err != nil &&
			CodeOf(err) != Conflict {
			t.Fatalf("%s: moving the task: %v", name, err)
		}
		n2 := effects()
		again, err := send(f.epoch, false)
		if err != nil || again.Outcome != federation.Committed || again.Task.TaskID != first.Task.TaskID || effects() != n2 {
			t.Fatalf("%s: exact repeat: %+v %v (%d effects, %d before)", name, again, err, effects(), n)
		}
		if _, err := send(f.epoch, true); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "used for another request") || effects() != n2 {
			t.Fatalf("%s: changed request under the key: %v", name, err)
		}
		if _, err := send(other, false); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "history changed") || effects() != n2 {
			t.Fatalf("%s: another epoch: %v", name, err)
		}
	}
	tasks := func() int { return len(must(f.s.List(f.ctx, task.TaskFilter{}))) }
	dkey := f.key()
	no := false
	gate("delegate", func(epoch string, changed bool) (federation.Receipt, error) {
		in := federation.Delegate{Key: dkey, Profile: "fake", Cwd: f.root, Brief: "gate", Worktree: &no}
		if changed {
			in.Title = "other"
		}
		return f.svc.LinkDelegate(f.ctx, f.g, epoch, in)
	}, tasks)
	target := f.delegate("message target")
	msg := federation.Control{Key: f.key(), Kind: federation.ControlMessage, Text: "hello", TaskID: target.TaskID}
	gate("message", func(epoch string, changed bool) (federation.Receipt, error) {
		in := msg
		if changed {
			in.Generation = 1
		}
		return f.svc.LinkControl(f.ctx, f.g, epoch, in)
	}, func() int { return f.messages(target.TaskID) + len(must(f.s.Events(f.ctx, target.TaskID, 0))) })
	cancelled := f.delegate("cancel target")
	ckey := f.key()
	gate("cancel", func(epoch string, changed bool) (federation.Receipt, error) {
		in := federation.Control{Key: ckey, Kind: federation.ControlCancel, Reason: "stop", TaskID: cancelled.TaskID}
		if changed {
			in.AttemptID = "att_other"
		}
		return f.svc.LinkControl(f.ctx, f.g, epoch, in)
	}, func() int { return len(must(f.s.Events(f.ctx, cancelled.TaskID, 0))) })
	reported := f.delegate("accept target")
	reporter(t, f.s)(Task{ID: reported.TaskID, ContextID: reported.ContextID})
	attempt := f.get(reported.TaskID).AttemptID
	akey := f.key()
	gate("accept", func(epoch string, changed bool) (federation.Receipt, error) {
		in := federation.Control{Key: akey, Kind: federation.ControlAccept, TaskID: reported.TaskID, AttemptID: attempt}
		if changed {
			in.Generation = 1
		}
		return f.svc.LinkControl(f.ctx, f.g, epoch, in)
	}, func() int { return len(must(f.s.Events(f.ctx, reported.TaskID, 0))) })
}

func must[T any](v T, _ ...any) T { return v }

// The largest valid brief and message text, every byte escaped to six,
// are the worst case.
func TestFederationAnswersStayBounded(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	worst := strings.Repeat("\x01", 256<<10)
	fits := func(what string, v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil || len(b) >= federation.MaxBody {
			t.Fatalf("%s: %d bytes %v", what, len(b), err)
		}
	}
	no := false
	var big []string
	for range 3 {
		d, err := f.svc.LinkDelegate(f.ctx, f.g, f.epoch, federation.Delegate{Key: f.key(), Profile: "fake", Cwd: f.root, Brief: worst, Worktree: &no})
		if err != nil {
			t.Fatal(err)
		}
		fits("delegate receipt", d)
		if !strings.Contains(string(d.Task.Detail), `"cut":true`) {
			t.Fatalf("a detail past its bound is not marked cut: %.200s", d.Task.Detail)
		}
		s, err := f.svc.LinkSettle(f.ctx, f.g, f.epoch, d.Key)
		if err != nil || s.Outcome != federation.Committed {
			t.Fatal(s, err)
		}
		fits("delegate settle", s)
		big = append(big, d.Task.TaskID)
	}
	m := federation.Control{Key: f.key(), Kind: federation.ControlMessage, Text: worst, TaskID: big[0]}
	r, err := f.svc.LinkControl(f.ctx, f.g, f.epoch, m)
	if err != nil || strings.Contains(string(r.Message), "\\u0001") {
		t.Fatalf("message receipt: %.300s %v", r.Message, err)
	}
	fits("message receipt", r)
	s, err := f.svc.LinkSettle(f.ctx, f.g, f.epoch, m.Key)
	if err != nil || s.Outcome != federation.Committed {
		t.Fatal(s, err)
	}
	fits("message settle", s)
	// Details that each fit, but not together: the rest waits.
	var near []string
	for range 3 {
		d, err := f.svc.LinkDelegate(f.ctx, f.g, f.epoch, federation.Delegate{Key: f.key(), Profile: "fake", Cwd: f.root,
			Brief: strings.Repeat("\x01", 80<<10), Worktree: &no})
		if err != nil || strings.Contains(string(d.Task.Detail), `"cut":true`) {
			t.Fatal(err)
		}
		near = append(near, d.Task.TaskID)
	}
	ts, err := f.svc.LinkTasks(f.ctx, f.g, append(append(near, big...), "task_missing"), false)
	if err != nil || len(ts.Tasks) == 0 || len(ts.Later) == 0 {
		t.Fatalf("tasks: %d tasks, later %v, %v", len(ts.Tasks), ts.Later, err)
	}
	fits("tasks", ts)
	if len(ts.Tasks)+len(ts.Later)+len(ts.Missing) != 7 {
		t.Fatalf("tasks answer lost ids: %d tasks, later %v, missing %v", len(ts.Tasks), ts.Later, ts.Missing)
	}
}
