package local

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// execRole names the role the test binary takes as a subprocess
// (roles_test.go).
const execRole = "CUEJACK_LOCAL_TEST_ROLE"

// execute makes d drive executor sessions of the profile fake with the
// fake ACP agent: a brief "fake:report ..." reports, "fake:crash-early"
// leaves the task uncertain. Its hosts are killed when the test ends.
func (d *fedDaemon) execute() {
	d.t.Helper()
	bin, err := filepath.Abs(os.Args[0])
	if err != nil {
		d.t.Fatal(err)
	}
	owned, agent := filepath.Join(d.dir, "owned"), filepath.Join(d.dir, "agent")
	if err := os.Mkdir(agent, 0o700); err != nil {
		d.t.Fatal(err)
	}
	prof, err := host.Profile{Name: "fake", Purpose: "fixture", Adapter: host.AdapterCommand{Command: []string{bin},
		Env: map[string]string{execRole: "agent", "FAKE_ACP_STATE": agent}}}.Effective(plugins)
	if err != nil {
		d.t.Fatal(err)
	}
	d.opts.Config = host.ProfilesConfig(plugins, []host.Profile{prof})
	d.opts.Executor = &executor.Options{Binary: bin, HostEnv: append(os.Environ(), execRole+"=host", testenv.EnvOwned+"="+owned),
		Bridge:      &harness.Bridge{Command: bin, Env: map[string]string{execRole: "bridge"}},
		DrainMillis: 300, RecoveryMillis: 1500, CancelMillis: 3000, Interval: 50 * time.Millisecond}
	d.t.Cleanup(func() {
		d.halt()
		dirs, _ := filepath.Glob(filepath.Join(d.dir, "hosts", "*"))
		if err := testenv.StopHosts(owned, dirs, testenv.Scale(5*time.Second)); err != nil {
			d.t.Errorf("cleanup: %v", err)
		}
		if _, err := testenv.Signal(owned, syscall.SIGKILL); err != nil {
			d.t.Errorf("signal owned processes: %v", err)
		}
	})
}

// newExecRun is a paired run whose B drives sessions (execute).
func newExecRun(t *testing.T) *fedRun {
	t.Helper()
	a, b := newFedDaemon(t), newFedDaemon(t)
	b.execute()
	return runOf(t, a, b)
}

// eventually polls ok until it holds or the scaled bound passes.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	testenv.Eventually(t, what, 30*time.Second, ok)
}

// pending is the originator's notices on d, not acknowledged.
func (d *fedDaemon) pending(originator string) []service.Notice {
	d.t.Helper()
	n, err := d.agent().Notices(context.Background(), service.NoticesRequest{Originator: originator}, 0)
	if err != nil {
		d.t.Fatal(err)
	}
	return n.Notices
}

// stream is B's grant's stream (exported, acked) and A's import of it
// (imported, kept), as the owners list them.
func (r *fedRun) stream() (exported, acked, imported int64, kept int) {
	r.a.t.Helper()
	g := r.b.list().Granted
	p := r.a.list().Paired
	if len(g) != 1 || len(p) != 1 {
		r.a.t.Fatalf("grants %+v, pairings %+v", g, p)
	}
	return g[0].NoticesExported, g[0].NoticesAcked, p[0].NoticesImported, p[0].NoticesKept
}

// settled waits until A imported and B recorded the ack of n notices.
func (r *fedRun) settled(t *testing.T, n int64) {
	t.Helper()
	eventually(t, "the stream to settle", func() bool {
		e, a, i, _ := r.stream()
		return e == n && a == n && i == n
	})
}

func kindsOf(ns []service.Notice) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Kind)
	}
	return strings.Join(out, " ")
}

// A delegate's result notice from B, end to end.
func TestFederationNoticeEndToEnd(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	tk, err := r.a.agent().Delegate(ctx, r.request("k1", "fake:report please"))
	if err != nil {
		t.Fatal(err)
	}
	var n []service.Notice
	eventually(t, "the result notice on A", func() bool { n = r.a.pending("o1"); return len(n) > 0 })
	if len(n) != 1 || n[0].Kind != task.NoticeResult || n[0].TaskID != tk.ID || n[0].Machine != "b" || n[0].Summary != "fake report" ||
		n[0].Outcome != "succeeded" || n[0].State != task.Completed || n[0].ContextID != tk.ContextID {
		t.Fatalf("notices: %+v", n)
	}
	d, err := r.a.agent().Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d.State != task.Completed || d.Report == nil || d.Report.Summary != "fake report" || d.Machine != "b" {
		t.Fatalf("task: %+v %v", d, err)
	}
	r.settled(t, 1)
	if other := r.a.pending("o2"); len(other) != 0 {
		t.Fatalf("another originator got %+v", other)
	}
	// B stops: task returns the imported reference, with the report.
	r.b.halt()
	d, err = r.a.agent().Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d.Reachable == nil || *d.Reachable || d.Report == nil || d.Report.Summary != "fake report" {
		t.Fatalf("task with b down: %+v %v", d, err)
	}
}

// A notice that arrives before the delegate's reply (the reply was lost)
// commits the forward and its reference: the originator gets the result,
// and the repeat of the delegate finds it without a settle.
func TestFederationNoticeBeforeDelegateReply(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	r.a.faults.setOn("drop-reply", federation.DelegatePath)
	_, err := r.a.agent().Delegate(ctx, r.request("k1", "fake:report early"))
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	var n []service.Notice
	eventually(t, "the result notice on A", func() bool { n = r.a.pending("o1"); return len(n) > 0 })
	if n[0].Kind != task.NoticeResult || n[0].Machine != "b" {
		t.Fatalf("notices: %+v", n)
	}
	// Settle would fail now; the forward is committed already.
	r.a.faults.setOn("refuse", federation.SettlePath(r.a.faults.heldKey(t)))
	again, err := r.a.agent().Delegate(ctx, r.request("k1", "fake:report early"))
	if err != nil || again.ID != n[0].TaskID || len(r.b.tasks()) != 1 {
		t.Fatalf("repeat: %+v %v", again, err)
	}
}

// pageOf decodes a pull answer, edits it and encodes it again.
func pageOf(edit func(*federation.NoticePage)) func([]byte) []byte {
	return func(b []byte) []byte {
		var p federation.NoticePage
		if json.Unmarshal(b, &p) != nil {
			return b
		}
		edit(&p)
		out, _ := json.Marshal(p)
		return out
	}
}

// The import is contiguous and once, through gaps, duplicates and crashes.
// Serial: it asserts an upper elapsed-time bound.
func TestFederationNoticeGapDuplicateCrash(t *testing.T) {
	ctx := context.Background()
	r := newExecRun(t)
	delegate := func(key string) {
		t.Helper()
		if _, err := r.a.agent().Delegate(ctx, r.request(key, "fake:report "+key)); err != nil {
			t.Fatal(err)
		}
	}
	exported := func(n int64) {
		t.Helper()
		eventually(t, "b's notices", func() bool { e, _, _, _ := r.stream(); return e == n })
	}
	// A gap: every page loses its first notice. Nothing imports or acks.
	r.a.faults.setRewrite(federation.NoticesPath, pageOf(func(p *federation.NoticePage) {
		if len(p.Notices) > 0 {
			p.Notices = p.Notices[1:]
		}
	}))
	delegate("k1")
	delegate("k2")
	exported(2)
	time.Sleep(testenv.Scale(time.Second))
	if _, acked, imported, _ := r.stream(); acked != 0 || imported != 0 || len(r.a.pending("o1")) != 0 {
		t.Fatalf("after a gap: acked %d, imported %d", acked, imported)
	}
	// The gap is filled from the stored cursor; repeated pulls change
	// nothing.
	r.a.faults.setOn("repeat", federation.NoticesPath)
	r.settled(t, 2)
	if n := r.a.pending("o1"); kindsOf(n) != "result result" {
		t.Fatalf("notices: %s", kindsOf(n))
	}
	// A duplicate of an imported notice is a no-op; the same notice with
	// another kind stops the import before the next one.
	r.a.faults.setRewrite(federation.NoticesPath, nil)
	b := linkClient(t, r.a, r.b, r.m)
	h, err := b.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page, err := b.Notices(ctx, h.RuntimeID, h.Epoch, 0, 0)
	if err != nil || len(page.Notices) != 2 || page.Acked != 2 || page.Last != 2 {
		t.Fatalf("b's page: %+v %v", page, err)
	}
	first := page.Notices[0]
	duplicate := pageOf(func(p *federation.NoticePage) {
		p.Notices = append([]federation.Notice{first}, p.Notices...)
		p.Tasks = append(p.Tasks, page.Tasks[0])
	})
	r.a.faults.setRewrite(federation.NoticesPath, duplicate)
	delegate("k3")
	r.settled(t, 3)
	if n := r.a.pending("o1"); len(n) != 3 {
		t.Fatalf("after a duplicate: %s", kindsOf(n))
	}
	r.a.faults.setRewrite(federation.NoticesPath, pageOf(func(p *federation.NoticePage) {
		changed := first
		changed.Kind = task.NoticeIdle
		p.Notices = append([]federation.Notice{changed}, p.Notices...)
		p.Tasks = append(p.Tasks, page.Tasks[0])
	}))
	delegate("k4")
	exported(4)
	time.Sleep(testenv.Scale(time.Second))
	if _, acked, imported, _ := r.stream(); acked != 3 || imported != 3 || len(r.a.pending("o1")) != 3 {
		t.Fatalf("after a changed duplicate: acked %d, imported %d", acked, imported)
	}
	// A stops between the import and its ack: the start acks, once.
	r.a.faults.setOn("refuse", federation.AckPath)
	eventually(t, "the import without its ack", func() bool { _, _, i, _ := r.stream(); return i == 4 })
	r.a.halt()
	if g := r.b.list().Granted; g[0].NoticesAcked != 3 {
		t.Fatalf("acked %d before A's restart", g[0].NoticesAcked)
	}
	r.a.faults.set("")
	r.a.start()
	began := time.Now()
	r.settled(t, 4)
	if d := time.Since(began); d > testenv.Scale(10*time.Second) {
		t.Fatalf("the ack after the restart waited %s for a new notice", d)
	}
	// The ack's reply is lost after B recorded it, and B restarts.
	r.a.faults.setOn("drop-reply", federation.AckPath)
	delegate("k5")
	eventually(t, "the ack recorded", func() bool { _, a, _, _ := r.stream(); return a == 5 })
	r.b.halt()
	r.a.faults.set("")
	r.b.start()
	delegate("k6")
	r.settled(t, 6)
	n := r.a.pending("o1")
	seen := map[string]bool{}
	for _, x := range n {
		if seen[x.TaskID] {
			t.Fatalf("a task's result came twice: %s", x.TaskID)
		}
		seen[x.TaskID] = true
	}
	if len(n) != 6 {
		t.Fatalf("notices: %s", kindsOf(n))
	}
}

// Execution that becomes uncertain on B needs B's owner.
func TestFederationUnknownNeedsBOwner(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	tk, err := r.a.agent().Delegate(ctx, r.request("k1", "fake:crash-early"))
	if err != nil {
		t.Fatal(err)
	}
	var n []service.Notice
	eventually(t, "the uncertain notice on A", func() bool { n = r.a.pending("o1"); return len(n) > 0 })
	if n[0].Kind != task.NoticeUncertain || n[0].Machine != "b" || n[0].TaskID != tk.ID || n[0].Reason != task.ReasonOwnerResolution {
		t.Fatalf("notices: %+v", n)
	}
	zero := int64(0)
	if _, err := r.a.owner().Resolve(ctx, tk.ID, service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "a"}); service.CodeOf(err) != service.NotFound {
		t.Fatalf("A's owner resolved b's task: %v", err)
	}
	if _, err := r.a.agent().Resolve(ctx, tk.ID, service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "a"}); err == nil {
		t.Fatal("A's agent resolved b's task")
	}
	if _, err := r.b.owner().Resolve(ctx, tk.ID, service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "b's owner checked"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the resolved notice on A", func() bool { n = r.a.pending("o1"); return len(n) == 2 })
	if n[1].Kind != task.NoticeResolved || n[1].Machine != "b" {
		t.Fatalf("notices: %+v", n)
	}
	d, err := r.a.agent().Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d.State != task.InputRequired || d.Reason != task.ReasonNoReport {
		t.Fatalf("task: %+v %v", d, err)
	}
}

// B's history changes (a declared restore) and A adopts the new epoch.
func TestFederationEpochRevisionResync(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	old, err := r.a.agent().Delegate(ctx, r.request("k1", "fake:crash-early"))
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the uncertain notice", func() bool { return len(r.a.pending("o1")) == 1 })
	r.settled(t, 1)
	before, err := r.a.agent().Task(ctx, old.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || before.Version < 2 {
		t.Fatalf("task: %+v %v", before, err)
	}
	r.b.halt()
	if _, err := DeclareRestore(ctx, r.b.dir); err != nil {
		t.Fatal(err)
	}
	r.b.start()
	if _, err := r.b.owner().ReleaseRestore(ctx); err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	if _, err := r.b.owner().Resolve(ctx, old.ID, service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "checked"}); err != nil {
		t.Fatal(err)
	}
	// Its brief must not reach the next task's prompt as a sibling's.
	if _, err := r.b.owner().Cancel(ctx, old.ID, service.CancelRequest{Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	var frozen int64
	eventually(t, "the frozen notices kept", func() bool {
		e, a, i, k := r.stream()
		frozen = e
		return e > 0 && a == e && i == e && int64(k) == e
	})
	if n := r.a.pending("o1"); len(n) != 1 {
		t.Fatalf("a notice of the old history reached the originator: %s", kindsOf(n))
	}
	// A control of a task of the old history is refused, nothing sent.
	r.a.faults.setOn("", federation.ControlPath)
	_, err = r.a.agent().Cancel(ctx, old.ID, service.CancelRequest{Originator: "o1", Reason: "stop"})
	wantCode(t, err, service.Conflict, "earlier history of machine b")
	if r.a.faults.count() != 0 {
		t.Fatal("a control of the old history was sent")
	}
	d, err := r.a.agent().Task(ctx, old.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d.Version != before.Version || d.State != before.State {
		t.Fatalf("frozen reference: %+v %v", d, err)
	}
	next, err := r.a.agent().Delegate(ctx, r.request("k2", "fake:report new"))
	if err != nil {
		t.Fatal(err)
	}
	var n []service.Notice
	eventually(t, "the new history's notice", func() bool { n = r.a.pending("o1"); return len(n) == 2 })
	if n[1].TaskID != next.ID || n[1].Kind != task.NoticeResult {
		bd, _ := r.b.owner().Task(ctx, next.ID, service.TaskQuery{})
		hl, _ := filepath.Glob(filepath.Join(r.b.dir, "hosts", "*", "host.log"))
		for _, f := range hl {
			b, _ := os.ReadFile(f)
			t.Logf("%s:\n%s", f, b)
		}
		t.Fatalf("notices: %+v\nb: %+v", n, bd)
	}
	r.settled(t, frozen+1)
	d, err = r.a.agent().Task(ctx, next.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d.State != task.Completed || d.Version < 2 {
		t.Fatalf("new reference: %+v %v", d, err)
	}
	// The owner's view: B's new runtime id is read whole,
	// at once, and follows B's revision; the view changed no task fact.
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the view of b's new run", func() bool {
		st, err := r.a.owner().Status(ctx, service.StatusRequest{})
		bv, berr := c.View(ctx, h.RuntimeID, "", 0)
		return err == nil && berr == nil && len(st.Machines) == 1 && st.Machines[0].RuntimeID == h.RuntimeID &&
			st.Machines[0].Revision == bv.Revision && st.Machines[0].Reachable
	})
	if again, err := r.a.agent().Task(ctx, old.ID, service.TaskQuery{Originator: "o1"}); err != nil || again.Version != before.Version {
		t.Fatalf("frozen reference after the view: %+v %v", again, err)
	}
}

// A pull waits for its first notice up to its wait, and a waiting pull
// or a connection that sent no request does not hold B's stop: the
// paired machine's pull loop may have just opened one.
// On this normal stop both the context's end of the room and the
// server's fresh-connection close act, so it fails only when both are
// missing (the stop then takes 5 s); the close alone is pinned by
// TestFederationServerStopClosesFreshConnectionsWithALiveContext.
// Serial: it asserts an upper elapsed-time bound.
func TestFederationStopClosesFreshConnections(t *testing.T) {
	ctx := context.Background()
	r := newFedRun(t)
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if p, err := c.Notices(ctx, h.RuntimeID, h.Epoch, 0, 1); err != nil || len(p.Notices) != 0 || time.Since(began) < 900*time.Millisecond {
		t.Fatalf("pull: %+v %v after %s", p, err, time.Since(began))
	}
	waiting := make(chan error, 1)
	go func() {
		_, err := c.Notices(ctx, h.RuntimeID, h.Epoch, 0, federation.MaxPullWait)
		waiting <- err
	}()
	// A channel that sent no request yet: B's server holds it.
	conn, err := roomDialer(r.m.Address, r.b.macKey().Public(), pairingKey(t, r.a, r.m).Private()).Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read: %v", err)
	}
	start := time.Now()
	r.b.halt() // fails the test if the stop fails
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("the stop took %s", d)
	}
	if err := <-waiting; err == nil {
		t.Fatal("the waiting pull got an answer from a stopped machine")
	}
}

// A server's failure stops the daemon while its context is still live,
// so the federation room still holds its channels: the server's own stop
// closes a channel that sent no request yet at once, where Shutdown would
// wait 5 s before it calls it idle.
func TestFederationServerStopClosesFreshConnectionsWithALiveContext(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := federationServer(context.Background(), http.NotFoundHandler(), nil)
	served := make(chan error, 1)
	go func() { served <- s.Serve(ln) }()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The server holds the connection, which sent nothing.
	conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read: %v", err)
	}
	// Under the 5 s after which Shutdown would call it idle.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("the fresh connection held the stop: %v", err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the fresh connection is still open: %v", err)
	}
}

// A task whose history outgrows a page still makes progress: a notice
// carries a bounded snapshot of its task, not its messages, so a link task
// with five 256 KiB messages imports and acks, and A's originator gets its
// notices.
func TestFederationLargeTaskKeepsTheStreamMoving(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	tk, err := r.a.agent().Delegate(ctx, r.request("large", "one"))
	if err != nil {
		t.Fatal(err)
	}
	for j := range 5 {
		if _, err := r.b.owner().Message(ctx, tk.ID, service.MessageRequest{Originator: "link:" + r.m.GrantID, Text: strings.Repeat("x", 256<<10),
			Key: strings.Repeat("k", j+1)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.b.owner().Cancel(ctx, tk.ID, service.CancelRequest{Reason: "fixture"}); err != nil {
		t.Fatal(err)
	}
	var exported int64
	eventually(t, "the stream to move", func() bool {
		e, a, i, _ := r.stream()
		exported = e
		return e > 0 && a == e && i == e
	})
	if n := r.a.pending("o1"); int64(len(n)) != exported || n[0].TaskID != tk.ID || n[0].Machine != "b" {
		t.Fatalf("notices: %+v", n)
	}
	// The live read fits the answer: its message bodies are cut, and say so.
	d, err := r.a.agent().Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d.Reachable == nil || !*d.Reachable || !d.Cut || d.Brief != "one" || d.State != task.Canceled || len(d.Messages) != 5 {
		t.Fatalf("task: %+v cut %v, %d messages, %v", d.Task, d.Cut, len(d.Messages), err)
	}
	for _, m := range d.Messages {
		if len(m.Text) > 4<<10 {
			t.Fatalf("a message of %d bytes", len(m.Text))
		}
	}
}

// The daemon gives its cleanup the sessions that it knows: one open in a
// worktree keeps it when the work closes.
func TestDaemonKeepsTheWorktreeOfAnOpenSession(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	d := newFedDaemon(t)
	d.execute()
	d.start()
	repo := t.TempDir()
	gitInit(t, repo)
	for name, state := range map[string]string{"open": task.WorkspaceKept, "empty": task.WorkspaceRemoved} {
		tk, err := d.agent().Delegate(ctx, service.DelegateRequest{Originator: "o1", Key: name, Name: name, Profile: "fake", Brief: "fake:report please", Cwd: repo})
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "the report", func() bool {
			got, err := d.agent().Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
			return err == nil && got.State == task.Completed
		})
		if name == "open" {
			d.session(t, "claude:s1", tk.Workspace.Path)
		}
		if _, err := d.agent().AcceptTasks(ctx, service.AcceptRequest{Originator: "o1", TaskIDs: []string{tk.ID}, Close: true}); err != nil {
			t.Fatal(err)
		}
		eventually(t, name+": "+state, func() bool {
			w, err := d.owner().Workspace(ctx, tk.Workspace.ID, service.OriginatorRequest{})
			return err == nil && w.State == state
		})
	}
}
