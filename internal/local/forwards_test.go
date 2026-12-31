package local

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// fedRun is two paired daemons: A delegates to B ("b" on A), whose
// project root is root, with the synthetic profile fake. B serves on a
// fixed port so it can stop and start again.
type fedRun struct {
	a, b *fedDaemon
	m    service.PairedMachine
	root string
	proj string
}

func newFedRun(t *testing.T) *fedRun {
	t.Helper()
	a, b := newFedDaemon(t), newFedDaemon(t)
	b.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	return runOf(t, a, b)
}

// runOf starts a and b and pairs them.
func runOf(t *testing.T, a, b *fedDaemon) *fedRun {
	t.Helper()
	a.start()
	b.start()
	m := pairMachines(t, a, b)
	root, err := filepath.EvalSymlinks(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(root, "proj")
	if err := os.Mkdir(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	return &fedRun{a: a, b: b, m: m, root: root, proj: proj}
}

func (d *fedDaemon) agent() *Client {
	c := NewClient(d.dir, service.Agent)
	d.t.Cleanup(c.Close)
	return c
}

var off = false

func (r *fedRun) request(key, brief string) service.DelegateRequest {
	return service.DelegateRequest{Originator: "o1", Key: key, Machine: "b", Profile: "fake", Cwd: r.proj, Brief: brief, Worktree: &off}
}

// tasks counts the tasks on d.
func (d *fedDaemon) tasks() []service.Task {
	d.t.Helper()
	page, err := d.owner().Tasks(context.Background(), service.TasksQuery{All: true})
	if err != nil {
		d.t.Fatal(err)
	}
	return page.Tasks
}

func wantCode(t *testing.T, err error, code service.Code, text string) {
	t.Helper()
	if service.CodeOf(err) != code || !strings.Contains(err.Error(), text) {
		t.Fatalf("got %v, want %s with %q", err, code, text)
	}
}

// heldKey is the forward id of the delegate the fault transport saw last.
func (f *faults) heldKey(t *testing.T) string {
	t.Helper()
	var in federation.Delegate
	if err := json.Unmarshal(f.body(), &in); err != nil || !strings.HasPrefix(in.Key, "fwd_") {
		t.Fatalf("no delegate seen: %s %v", f.body(), err)
	}
	return in.Key
}

// delegateAndStop starts a delegate that the fault transport holds (mode),
// then stops A while it is in flight, and starts A again. It gives the
// held request's key, read before A's loops send anything else.
func (r *fedRun) delegateAndStop(t *testing.T, mode, key string) string {
	t.Helper()
	r.a.faults.setOn(mode, federation.DelegatePath)
	held := r.a.faults.held
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.a.agent().Delegate(ctx, r.request(key, "work "+key))
	}()
	select {
	case <-held:
	case <-time.After(testenv.Scale(10 * time.Second)):
		t.Fatal("the delegate never reached the transport")
	}
	heldKey := r.a.faults.heldKey(t)
	cancel()
	testenv.Await(t, "the canceled delegate", 30*time.Second, done, "cuejack/internal/")
	r.a.halt()
	r.a.faults.set("")
	r.a.start()
	return heldKey
}

// A lost reply or a restart leaves the forward sending or unknown; it
// settles with the original key and is never sent again: a delegate that
// B committed is found, one B never got is refused, and its delayed
// original cannot pass the refusal.
func TestFederationLostReplyAndRestart(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	ag := r.a.agent()

	// The reply is lost after B committed.
	r.a.faults.setOn("drop-reply", federation.DelegatePath)
	_, err := ag.Delegate(ctx, r.request("k1", "one"))
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	if n := len(r.b.tasks()); n != 1 || r.a.faults.count() != 1 {
		t.Fatalf("after a lost reply: %d tasks on b, %d sent", n, r.a.faults.count())
	}
	r.a.faults.setOn("", federation.DelegatePath)
	t1, err := ag.Delegate(ctx, r.request("k1", "one"))
	if err != nil || t1.Machine != "b" || t1.ID != r.b.tasks()[0].ID || t1.Key != "k1" {
		t.Fatalf("repeat: %+v %v", t1, err)
	}
	if r.a.faults.count() != 0 || len(r.b.tasks()) != 1 {
		t.Fatalf("the repeat sent again: %d", r.a.faults.count())
	}
	d, err := ag.Task(ctx, t1.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d.Reachable == nil || !*d.Reachable || d.Machine != "b" || d.State != "submitted" || d.Brief != "one" {
		t.Fatalf("task: %+v %v", d, err)
	}
	if _, err := r.a.agent().Task(ctx, t1.ID, service.TaskQuery{Originator: "o2"}); service.CodeOf(err) != service.NotFound {
		t.Fatalf("another originator reads the task: %v", err)
	}

	// Lost before B committed: settle refuses, and the delayed original
	// cannot pass the refusal.
	r.a.faults.setOn("refuse", federation.DelegatePath)
	_, err = ag.Delegate(ctx, r.request("k2", "two"))
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	key := r.a.faults.heldKey(t)
	r.a.faults.set("")
	_, err = ag.Delegate(ctx, r.request("k2", "two"))
	wantCode(t, err, service.Conflict, key+" was not committed on machine b")
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	late := federation.Delegate{Key: key, Profile: "fake", Cwd: r.proj, Brief: "two", Worktree: &off}
	if _, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, late); status(err) != http.StatusConflict {
		t.Fatalf("delayed original: %v", err)
	}
	if n := len(r.b.tasks()); n != 1 {
		t.Fatalf("%d tasks on b", n)
	}

	// A stops while it sends, after B committed: the start settles it.
	r.delegateAndStop(t, "hold-after", "k3")
	t3, err := r.a.agent().Delegate(ctx, r.request("k3", "work k3"))
	if err != nil || t3.Machine != "b" || len(r.b.tasks()) != 2 {
		t.Fatalf("after the restart: %+v %v (%d tasks on b)", t3, err, len(r.b.tasks()))
	}
	// A stops while it sends, before anything reached B: refused, nothing
	// runs, and the original's key is spent.
	key = r.delegateAndStop(t, "hold-before", "k4")
	_, err = r.a.agent().Delegate(ctx, r.request("k4", "work k4"))
	wantCode(t, err, service.Conflict, key+" was not committed on machine b")
	late.Key, late.Brief = key, "work k4"
	h, _ = c.Health(ctx)
	if _, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, late); status(err) != http.StatusConflict {
		t.Fatalf("delayed original after the restart: %v", err)
	}
	if n := len(r.b.tasks()); n != 2 {
		t.Fatalf("%d tasks on b", n)
	}
	// A in quarantine settles nothing and sends nothing until released.
	r.a.faults.setOn("drop-reply", federation.DelegatePath)
	_, err = r.a.agent().Delegate(ctx, r.request("k5", "five"))
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	r.a.halt()
	if _, err := DeclareRestore(ctx, r.a.dir); err != nil {
		t.Fatal(err)
	}
	r.a.faults.set("")
	r.a.start()
	_, err = r.a.agent().Delegate(ctx, r.request("k5", "five"))
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	_, err = r.a.agent().Delegate(ctx, r.request("k6", "six"))
	wantCode(t, err, service.Unavailable, "sends nothing to other machines")
	if _, err := r.a.owner().ReleaseRestore(ctx); err != nil {
		t.Fatal(err)
	}
	if t5, err := r.a.agent().Delegate(ctx, r.request("k5", "five")); err != nil || len(r.b.tasks()) != 3 {
		t.Fatalf("after release: %+v %v", t5, err)
	}
	// A crashed while a forward was sending (its row says sending): the
	// start makes it unknown before serving, and it settles.
	r.a.halt()
	store, err := task.Open(filepath.Join(r.a.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	crashed, _, err := store.CreateForward(ctx, r.m.PairingID, "o1", "k-crash", "delegate", strings.Repeat("d", 64), time.Minute)
	store.Close()
	if err != nil {
		t.Fatal(err)
	}
	r.a.start()
	store, err = task.Open(filepath.Join(r.a.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for deadline := time.Now().Add(testenv.Scale(10 * time.Second)); ; time.Sleep(20 * time.Millisecond) {
		if f, err := store.ForwardByID(ctx, crashed.ID); err == nil && f.State == task.ForwardRefused {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("a forward left sending at the stop: %+v %v", f, err)
		}
	}
	// Another request under a used key conflicts, offline too.
	wantCode(t, func() error { _, err := r.a.agent().Delegate(ctx, r.request("k1", "other")); return err }(), service.Conflict, "used for another request")
}

// Settle and a delayed original race on B: whichever commits first, both
// name one outcome, and B holds the task exactly when it says committed.
func TestFederationSettleRace(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	committed := 0
	for i := range 12 {
		key := "fwd_race" + strings.Repeat("0", 8) + string(rune('a'+i))
		var wg sync.WaitGroup
		var sent, settled federation.Receipt
		var derr, serr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			sent, derr = c.Delegate(ctx, h.RuntimeID, h.Epoch, federation.Delegate{Key: key, Profile: "fake", Cwd: r.proj, Brief: key, Worktree: &off})
		}()
		go func() {
			defer wg.Done()
			settled, serr = c.Settle(ctx, h.RuntimeID, h.Epoch, key)
		}()
		wg.Wait()
		switch {
		case serr != nil:
			t.Fatalf("settle: %v", serr)
		case settled.Outcome == federation.Committed:
			committed++
			if derr != nil || sent.Task == nil || settled.Task == nil || sent.Task.TaskID != settled.Task.TaskID {
				t.Fatalf("committed: %+v %+v %v", sent, settled, derr)
			}
		case status(derr) != http.StatusConflict:
			t.Fatalf("refused, but the original got %+v %v", sent, derr)
		}
	}
	if n := len(r.b.tasks()); n != committed {
		t.Fatalf("%d tasks on b, %d committed", n, committed)
	}
	// Settle under an old epoch writes nothing: the forward stays unknown.
	if _, err := c.Settle(ctx, h.RuntimeID, "hep_"+strings.Repeat("0", 32), "fwd_x"); status(err) != http.StatusConflict {
		t.Fatalf("old epoch: %v", err)
	}
}

// B offline is not stopped: A reads the reference with reachable false
// and when B last confirmed it, and refuses a new delegate with nothing
// sent. A new machine under the same name inherits nothing: the old
// reference stays as it was, never read from the new machine.
func TestFederationOfflineAndReplacement(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	ag := r.a.agent()
	t1, err := ag.Delegate(ctx, r.request("k1", "one"))
	if err != nil {
		t.Fatal(err)
	}
	d1, err := ag.Task(ctx, t1.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d1.Version == 0 {
		t.Fatalf("read: %+v %v", d1, err)
	}
	// B's owner cancels it: the next read shows it, at a newer version.
	if _, err := r.b.owner().Cancel(ctx, t1.ID, service.CancelRequest{Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	d2, err := ag.Task(ctx, t1.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d2.State != "canceled" || d2.Version <= d1.Version || !*d2.Reachable {
		t.Fatalf("after cancel: %+v %v", d2.Task, err)
	}

	r.b.halt()
	d3, err := ag.Task(ctx, t1.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || *d3.Reachable || d3.State != "canceled" || d3.ConfirmedAt != d2.ConfirmedAt || d3.Version != d2.Version {
		t.Fatalf("offline: %+v %v", d3.Task, err)
	}
	_, err = ag.Delegate(ctx, r.request("k2", "two"))
	wantCode(t, err, service.Unavailable, "Machine b is not reachable. Nothing was sent.")
	list, err := ag.Providers(ctx, "")
	if err != nil || len(list.Machines) != 1 || list.Machines[0] != (service.MachineReach{Name: "b"}) {
		t.Fatalf("providers offline: %+v %v", list.Machines, err)
	}
	r.b.start()
	if n := len(r.b.tasks()); n != 1 {
		t.Fatalf("%d tasks on b: an offline delegate was sent", n)
	}
	if d, err := ag.Task(ctx, t1.ID, service.TaskQuery{Originator: "o1"}); err != nil || !*d.Reachable {
		t.Fatalf("back online: %+v %v", d.Task, err)
	}

	// B's owner revokes the grant: A marks the pairing revoked, and the
	// reference stays readable.
	if _, err := r.b.owner().RevokeMachine(ctx, "mini"); err != nil {
		t.Fatal(err)
	}
	// A read observes the refused key and records the revocation before it
	// returns, unless the background poll already did so. Once recorded,
	// delegate must refuse the revoked pairing without trying to reach B.
	if d, err := ag.Task(ctx, t1.ID, service.TaskQuery{Originator: "o1"}); err != nil || *d.Reachable || d.Version != d2.Version {
		t.Fatalf("revoked: %+v %v", d.Task, err)
	}
	if p := r.a.list().Paired; len(p) != 1 || p[0].State != "revoked" {
		t.Fatalf("after revocation: %+v", p)
	}
	_, err = ag.Delegate(ctx, r.request("k3", "three"))
	wantCode(t, err, service.Unavailable, "Machine b is revoked, not paired. Its owner pairs it again.")

	// Replacement: A removes b and pairs a new machine as b.
	if _, err := r.a.owner().RemoveMachine(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	nb := newFedDaemon(t)
	nb.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	nb.start()
	pairMachines(t, r.a, nb)
	d4, err := ag.Task(ctx, t1.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || *d4.Reachable || d4.State != "canceled" || d4.Machine != "b" || d4.Version != d2.Version {
		t.Fatalf("after replacement: %+v %v", d4.Task, err)
	}
	if n := len(nb.tasks()); n != 0 {
		t.Fatalf("the new machine has %d tasks", n)
	}
	// The old key now names another machine: a conflict, never sent.
	_, err = ag.Delegate(ctx, r.request("k1", "one"))
	wantCode(t, err, service.Conflict, "used for another request")
	if n := len(nb.tasks()); n != 0 {
		t.Fatalf("the new machine has %d tasks", n)
	}
}

// cwd must be inside a project root B granted, after symlinks: A refuses
// a cwd outside before it commits anything; B refuses a symlink inside a
// root that leads outside, and a direct request outside. The capability
// preflight refuses an unknown profile locally. providers lists the paired
// machines, and with machine that machine's profiles and roots. A receipt
// names a worktree not created yet.
func TestFederationGrantedRoots(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	ag := r.a.agent()
	outside := t.TempDir()
	r.a.faults.setOn("", federation.DelegatePath)
	in := r.request("k1", "one")
	in.Cwd = outside
	_, err := ag.Delegate(ctx, in)
	wantCode(t, err, service.PermissionDenied, "cwd must be inside a project that machine b granted")
	in = r.request("k2", "two")
	in.Profile = "nope"
	_, err = ag.Delegate(ctx, in)
	wantCode(t, err, service.InvalidArgument, `Machine b has no profile "nope"`)
	if r.a.faults.count() != 0 {
		t.Fatal("a refused preflight sent a delegate")
	}
	// A symlink inside the root that leads outside: B decides.
	link := filepath.Join(r.root, "out")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	in = r.request("k3", "three")
	in.Cwd = link
	_, err = ag.Delegate(ctx, in)
	wantCode(t, err, service.PermissionDenied, "Machine b refused the request: cwd is outside the projects this machine granted")
	_, err = ag.Delegate(ctx, in)
	wantCode(t, err, service.Conflict, "was not committed on machine b")
	// A symlink inside that leads inside runs in the resolved directory.
	inner := filepath.Join(r.root, "in")
	if err := os.Symlink(r.proj, inner); err != nil {
		t.Fatal(err)
	}
	in = r.request("k4", "four")
	in.Cwd = inner
	t4, err := ag.Delegate(ctx, in)
	if err != nil || t4.Cwd != r.proj {
		t.Fatalf("symlink inside: %+v %v", t4, err)
	}
	// A repeat of the request gets its receipt on B even when its cwd
	// now leads outside.
	var sent federation.Delegate
	if err := json.Unmarshal(r.a.faults.body(), &sent); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(inner); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, inner); err != nil {
		t.Fatal(err)
	}
	c := linkClient(t, r.a, r.b, r.m)
	h, _ := c.Health(ctx)
	if again, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, sent); err != nil || again.Task == nil || again.Task.TaskID != t4.ID {
		t.Fatalf("repeat after the symlink moved: %+v %v", again, err)
	}
	// A direct request outside, past A's preflight.
	if _, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, federation.Delegate{Key: "fwd_" + strings.Repeat("9", 32), Profile: "fake", Cwd: outside, Brief: "x"}); status(err) != http.StatusForbidden {
		t.Fatalf("direct request outside: %v", err)
	}
	if n := len(r.b.tasks()); n != 1 {
		t.Fatalf("%d tasks on b", n)
	}

	list, err := ag.Providers(ctx, "")
	if err != nil || len(list.Machines) != 1 || list.Machines[0] != (service.MachineReach{Name: "b", Reachable: true}) {
		t.Fatalf("providers: %+v %v", list.Machines, err)
	}
	remote, err := ag.Providers(ctx, "b")
	if err != nil || remote.Machine != "b" || len(remote.Projects) != 1 || remote.Projects[0] != r.root || len(remote.Profiles) != 1 || remote.Profiles[0].Name != "fake" {
		t.Fatalf("providers of b: %+v %v", remote, err)
	}
	if _, err := ag.Providers(ctx, "nope"); service.CodeOf(err) != service.NotFound {
		t.Fatalf("providers of an unknown machine: %v", err)
	}

	// A worktree is created by B's session: the receipt says it is not yet.
	repo := filepath.Join(r.root, "repo")
	gitInit(t, repo)
	in = r.request("k5", "five")
	in.Cwd, in.Worktree = repo, nil
	t5, err := ag.Delegate(ctx, in)
	if err != nil || !strings.Contains(t5.Note, "worktree is not created yet") {
		t.Fatalf("worktree note: %+v %v", t5, err)
	}
}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q", "-b", "main", dir}, {"-C", dir, "-c", "user.name=f", "-c", "user.email=f@invalid", "-c", "commit.gpgsign=false",
		"commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// The keyless repeat rule: without a key, an identical request finds its
// forward while it is sending or unknown, and a committed one within the
// window; a refused one is not found, so the repeat is new work.
func TestFederationKeylessRepeat(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	ag := r.a.agent()
	r.a.faults.setOn("drop-reply", federation.DelegatePath)
	_, err := ag.Delegate(ctx, r.request("", "one"))
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	r.a.faults.setOn("", federation.DelegatePath)
	t1, err := ag.Delegate(ctx, r.request("", "one"))
	if err != nil || t1.Machine != "b" || !t1.Deduplicated || !strings.HasPrefix(t1.Key, "fwd_") {
		t.Fatalf("keyless repeat: %+v %v", t1, err)
	}
	if again, err := ag.Delegate(ctx, r.request("", "one")); err != nil || again.ID != t1.ID || !again.Deduplicated {
		t.Fatalf("keyless repeat after commit: %+v %v", again, err)
	}
	if r.a.faults.count() != 0 || len(r.b.tasks()) != 1 {
		t.Fatalf("a keyless repeat was sent: %d", r.a.faults.count())
	}
	if t2, err := ag.Delegate(ctx, r.request("", "two")); err != nil || t2.ID == t1.ID {
		t.Fatalf("other request: %+v %v", t2, err)
	}
	// Lost before B committed: the repeat settles it refused; the next
	// repeat is new work.
	r.a.faults.setOn("refuse", federation.DelegatePath)
	_, err = ag.Delegate(ctx, r.request("", "three"))
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	r.a.faults.setOn("", federation.DelegatePath)
	_, err = ag.Delegate(ctx, r.request("", "three"))
	wantCode(t, err, service.Conflict, "was not committed on machine b")
	t3, err := ag.Delegate(ctx, r.request("", "three"))
	if err != nil || t3.Deduplicated || r.a.faults.count() != 1 || len(r.b.tasks()) != 3 {
		t.Fatalf("after a refused keyless forward: %+v %v", t3, err)
	}
	// machine starts a new context only.
	if _, err := ag.Delegate(ctx, service.DelegateRequest{Originator: "o1", Machine: "b", To: "x", Brief: "b"}); service.CodeOf(err) != service.InvalidArgument {
		t.Fatalf("machine with to: %v", err)
	}
}

// The send's outcome is recorded whatever ended the send: B committed, then
// A's call ran out of its deadline, or its caller gave up. The forward is
// unknown, not left sending, and a repeat of the same request settles B's
// task without sending again.
func TestFederationSendOutcomeSurvivesDeadlineAndCancel(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	// The deadline: B's reply is held past A's bound of a remote call (8 s,
	// here 2 s: the claim does not depend on its length), and A learns no
	// outcome meanwhile (an import of B's stream would commit the forward).
	t.Run("deadline", func(t *testing.T) {
		a, b := newFedDaemon(t), newFedDaemon(t)
		b.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
		a.opts.Waits.Remote = 2 * time.Second
		r := runOf(t, a, b)
		ag := r.a.agent()
		r.a.faults.setBlind("hold-after", federation.DelegatePath)
		if _, err := ag.Delegate(ctx, r.request("deadline", "one")); err == nil {
			t.Fatal("a held reply answered")
		}
		if n := len(r.b.tasks()); n != 1 {
			t.Fatalf("%d tasks on b", n)
		}
		r.a.faults.setOn("", federation.DelegatePath)
		var t1 service.Task
		var err error
		untilKnown(t, "the repeat", func() error { t1, err = ag.Delegate(ctx, r.request("deadline", "one")); return err })
		if err != nil || t1.ID != r.b.tasks()[0].ID || r.a.faults.count() != 0 {
			t.Fatalf("repeat after the deadline: %+v %v (sent %d)", t1, err, r.a.faults.count())
		}
	})
	// The caller's cancellation while B's reply is held.
	t.Run("cancel", func(t *testing.T) {
		r := newFedRun(t)
		ag := r.a.agent()
		r.a.faults.setOn("hold-after", federation.DelegatePath)
		held := r.a.faults.held
		call, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, err := r.a.agent().Delegate(call, r.request("cancel", "two"))
			done <- err
		}()
		select {
		case <-held:
		case <-time.After(testenv.Scale(10 * time.Second)):
			t.Fatal("the delegate never reached the transport")
		}
		cancel()
		<-done
		r.a.faults.setOn("", federation.DelegatePath)
		// The handler records the outcome after the caller left: until
		// then the forward may still be sending.
		var t2 service.Task
		var err error
		untilKnown(t, "the repeat", func() error { t2, err = ag.Delegate(ctx, r.request("cancel", "two")); return err })
		if err != nil || len(r.b.tasks()) != 1 || t2.ID != r.b.tasks()[0].ID || r.a.faults.count() != 0 {
			t.Fatalf("repeat after the cancellation: %+v %v (sent %d)", t2, err, r.a.faults.count())
		}
	})
}

// A repeat under a receipt key is judged by its receipt: the same key with
// another wire request (here a symlink alias of the same cwd, which the local
// repeat would take for the same delegation) is a conflict, also when the two
// arrive together.
func TestFederationReceiptKeyDigest(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(r.root, "alias")
	if err := os.Symlink(r.proj, alias); err != nil {
		t.Fatal(err)
	}
	in := federation.Delegate{Key: "fwd_" + strings.Repeat("1", 32), Profile: "fake", Cwd: r.proj, Brief: "one", Worktree: &off}
	if _, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, in); err != nil {
		t.Fatal(err)
	}
	other := in
	other.Cwd = alias
	if _, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, other); status(err) != http.StatusConflict {
		t.Fatalf("another request under the key: %v", err)
	}
	if again, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, in); err != nil || again.Outcome != federation.Committed {
		t.Fatalf("the same request: %+v %v", again, err)
	}
	// Together: one commits, the other conflicts.
	for i := range 6 {
		in.Key = "fwd_" + strings.Repeat("2", 31) + string(rune('a'+i))
		other.Key = in.Key
		errs := make(chan error, 2)
		for _, req := range []federation.Delegate{in, other} {
			go func() {
				_, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, req)
				errs <- err
			}()
		}
		e1, e2 := <-errs, <-errs
		if (e1 == nil) == (e2 == nil) || status(e1)+status(e2) != http.StatusConflict {
			t.Fatalf("together: %v, %v", e1, e2)
		}
	}
	if n := len(r.b.tasks()); n != 7 {
		t.Fatalf("%d tasks on b", n)
	}
}

// responseGate holds B's answer to one tasks read until released.
type responseGate struct {
	enabled       atomic.Bool
	held, release chan struct{}
}

func (g *responseGate) wrap(rt http.RoundTripper) http.RoundTripper {
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		res, err := rt.RoundTrip(req)
		if err != nil || req.URL.Path != federation.TasksPath || !g.enabled.CompareAndSwap(true, false) {
			return res, err
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		res.Body = io.NopCloser(bytes.NewReader(data))
		close(g.held)
		select {
		case <-g.release:
			return res, nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	})
}

// A live read that arrives after B's history changed, or after A removed the
// pairing, applies nothing: the read returns the frozen reference, reachable
// false, and the reference keeps its version and confirmation time.
func TestFederationLateReadFrozen(t *testing.T) {
	pairParallel(t)
	for _, change := range []string{"epoch", "removed"} {
		t.Run(change, func(t *testing.T) {
			ctx := context.Background()
			gate := &responseGate{held: make(chan struct{}), release: make(chan struct{})}
			a, b := newFedDaemon(t), newFedDaemon(t)
			a.opts.FederationTransport = gate.wrap
			b.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
			a.start()
			b.start()
			m := pairMachines(t, a, b)
			root, err := filepath.EvalSymlinks(b.dir)
			if err != nil {
				t.Fatal(err)
			}
			proj := filepath.Join(root, "proj")
			if err := os.Mkdir(proj, 0o700); err != nil {
				t.Fatal(err)
			}
			r := &fedRun{a: a, b: b, m: m, root: root, proj: proj}
			ag := a.agent()
			tk, err := ag.Delegate(ctx, r.request("late-read", "one"))
			if err != nil {
				t.Fatal(err)
			}
			initial, err := ag.Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.owner().Cancel(ctx, tk.ID, service.CancelRequest{Reason: "stop"}); err != nil {
				t.Fatal(err)
			}
			gate.enabled.Store(true)
			type answer struct {
				d   service.TaskDetail
				err error
			}
			done := make(chan answer, 1)
			go func() { d, err := ag.Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"}); done <- answer{d, err} }()
			select {
			case <-gate.held:
			case <-time.After(testenv.Scale(5 * time.Second)):
				t.Fatal("the read did not reach the gate")
			}
			if change == "epoch" {
				b.halt()
				if _, err := DeclareRestore(ctx, b.dir); err != nil {
					t.Fatal(err)
				}
				b.start()
				if _, err := b.owner().ReleaseRestore(ctx); err != nil {
					t.Fatal(err)
				}
				// A adopts B's new epoch on its next health read.
				if _, err := ag.Providers(ctx, "b"); err != nil {
					t.Fatal(err)
				}
			} else if _, err := a.owner().RemoveMachine(ctx, "b"); err != nil {
				t.Fatal(err)
			}
			close(gate.release)
			got := <-done
			if got.err != nil {
				t.Fatal(got.err)
			}
			after, err := ag.Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
			if err != nil {
				t.Fatal(err)
			}
			if got.d.Reachable == nil || *got.d.Reachable || got.d.Version != initial.Version || got.d.State != initial.State ||
				after.Version != initial.Version || after.ConfirmedAt != initial.ConfirmedAt {
				t.Fatalf("a late read changed the frozen reference: initial=%+v returned=%+v after=%+v", initial.Task, got.d.Task, after.Task)
			}
		})
	}
}

// A delegate recovered by settle, and its exact repeat, name the same effect
// not done as the first answer would: a worktree not created yet.
func TestFederationSettledPartialEffectNote(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	repo := filepath.Join(r.root, "repo")
	gitInit(t, repo)
	in := r.request("note", "one")
	in.Cwd, in.Worktree = repo, nil
	r.a.faults.setOn("drop-reply", federation.DelegatePath)
	_, err := r.a.agent().Delegate(ctx, in)
	wantCode(t, err, service.Unavailable, "may have reached")
	r.a.faults.set("")
	for _, step := range []string{"settled", "repeat"} {
		got, err := r.a.agent().Delegate(ctx, in)
		if err != nil || !strings.Contains(got.Note, "worktree is not created yet") {
			t.Fatalf("%s: note=%q workspace=%+v err=%v", step, got.Note, got.Workspace, err)
		}
	}
}

// The delegate's detail only fits as its bounded snapshot (a large brief).
func TestFederationBoundedDelegatePartialEffects(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	repo := filepath.Join(r.root, "repo")
	gitInit(t, repo)
	brief := strings.Repeat("\x01", 169<<10)
	first := r.request("big-first", brief)
	first.Cwd, first.Worktree = repo, nil
	got, err := r.a.agent().Delegate(ctx, first)
	if err != nil || !strings.Contains(got.Note, "worktree is not created yet") {
		t.Fatalf("first: note=%q err=%v", got.Note, err)
	}
	settled := r.request("big-settled", brief+"\x02")
	settled.Cwd, settled.Worktree = repo, nil
	r.a.faults.setOn("drop-reply", federation.DelegatePath)
	_, err = r.a.agent().Delegate(ctx, settled)
	wantCode(t, err, service.Unavailable, "may have reached")
	r.a.faults.set("")
	for _, step := range []string{"settled", "repeat"} {
		got, err := r.a.agent().Delegate(ctx, settled)
		if err != nil || !strings.Contains(got.Note, "worktree is not created yet") {
			t.Fatalf("%s: note=%q err=%v", step, got.Note, err)
		}
	}
	if got, err := r.a.agent().Delegate(ctx, first); err != nil || !strings.Contains(got.Note, "worktree is not created yet") {
		t.Fatalf("repeat of the first: note=%q err=%v", got.Note, err)
	}
}
