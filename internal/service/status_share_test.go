package service

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// heldObserve counts the builds and holds each one that held says to, until
// it is let go or its own context ends.
type heldObserve struct {
	pullFake
	builds *atomic.Int32
	held   *atomic.Bool
	free   chan struct{}
	ended  *atomic.Int32
	// deaf holds past the build's own context, too; crash panics.
	deaf, crash *atomic.Bool
}

func (p heldObserve) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	p.builds.Add(1)
	if p.crash.Load() {
		panic("private\ntext")
	}
	if p.deaf.Load() {
		<-p.free
	} else if p.held.Load() {
		select {
		case <-p.free:
		case <-ctx.Done():
			p.ended.Add(1)
		}
	}
	return p.pullFake.Observe(ctx, pass, targets, activity)
}

func sharedStatusFixture(t *testing.T) (*Service, *task.Store, heldObserve) {
	t.Helper()
	p := heldObserve{pullFake{names: &sync.Map{}}, new(atomic.Int32), new(atomic.Bool), make(chan struct{}), new(atomic.Int32), new(atomic.Bool), new(atomic.Bool)}
	svc, store := openRoster(t, p)
	// Observed only on a change: the tests count the builds of commits.
	svc.SetWaits(Waits{StatusRebuild: time.Hour})
	idleSession(t, svc, "s1")
	return svc, store, p
}

func idleSession(t *testing.T, svc *Service, native string) {
	t.Helper()
	w := WaiterRequest{Originator: "pull:" + native, Waiter: "w", Cwd: t.TempDir()}
	if _, err := svc.RegisterWaiter(t.Context(), Agent, w); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Observe(t.Context(), Agent, ObserveRequest{Originator: w.Originator, Waiter: "w", Seq: 1, Activity: json.RawMessage(`{"running":false}`)}); err != nil {
		t.Fatal(err)
	}
}

func (c *statusBuilds) waiting() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil {
		return 0
	}
	return c.last.callers
}

// One commit makes one build for the owner's reads that wait and one for the
// paired machines', which get nothing that is the owner's or an owner's reader wrote.
func TestStatusReadersShareABuild(t *testing.T) {
	t.Parallel()
	svc, _, p := sharedStatusFixture(t)
	ctx := t.Context()
	svc.views.observed("pai_c", svc.views.open("pai_c", "c", "mch_c"), "run_c", &Status{Revision: "r_c"})
	svc.cloudURL = "https://owner.example"
	owner, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || len(owner.Machines) != 1 || owner.Run == "" {
		t.Fatal(owner, err)
	}
	g := MachineGrant{ID: "g", Scopes: federation.Scopes{View: true}}
	view, err := svc.LinkView(ctx, g, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	before := p.builds.Load()
	p.held.Store(true)
	var wg sync.WaitGroup
	owners, views := make([]Status, 4), make([]federation.View, 4)
	for i := range 4 {
		wg.Go(func() {
			st, err := svc.Status(ctx, Owner, StatusRequest{Since: owner.Revision, Wait: 20 * time.Second, Usage: i == 0})
			if err != nil {
				t.Error(err)
			}
			owners[i] = st
		})
		wg.Go(func() {
			v, err := svc.LinkView(ctx, g, view.Revision, 20)
			if err != nil {
				t.Error(err)
			}
			views[i] = v
		})
	}
	// Each read's first look is its own build; then all wait for the next one.
	testenv.Eventually(t, "the first builds", 20*time.Second, func() bool { return p.builds.Load() == before+8 })
	p.held.Store(false)
	close(p.free)
	testenv.Eventually(t, "the reads to wait", 20*time.Second, func() bool { return svc.builds.waiting()+svc.machineBuilds.waiting() == 0 })
	time.Sleep(2 * readGap) // past the gap of each read's first look
	if _, err := svc.RecordMCP(ctx, Agent, MCPRequest{Originator: "pull:s1", Era: EraModern}); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if n := p.builds.Load() - before - 8; n != 2 {
		t.Fatalf("one change made %d builds for 8 reads of two scopes", n)
	}
	for i := range 4 {
		if owners[i].Revision == owner.Revision || len(owners[i].Machines) != 1 || owners[i].CloudURL == "" || (owners[i].Usage != nil) != (i == 0) {
			t.Fatalf("owner's read %d: %+v", i, owners[i])
		}
		if views[i].Revision == view.Revision || views[i].Revision == owners[i].Revision {
			t.Fatalf("machine's read %d: %s", i, views[i].Revision)
		}
		var sent Status
		if err := json.Unmarshal(views[i].Status, &sent); err != nil || ownerFields(sent) != "" {
			t.Fatalf("a paired machine got the owner's %s, %v", ownerFields(sent), err)
		}
	}
	owners[0].Repositories[0].Workspaces[0].Title = owners[0].CloudURL
	next, of, err := svc.status(ctx, StatusRequest{forMachine: true}, svc.builds.last.mark, false)
	if err != nil || of == svc.builds.last || next.Repositories[0].Workspaces[0].Title == owners[0].CloudURL {
		t.Fatal("a paired machine got a build of the owner's readers", err)
	}
}

// ownerFields names what st has that only the owner of this machine may see:
// every field that no paired machine is sent.
func ownerFields(st Status) string {
	out, v := "", reflect.ValueOf(st)
	for _, name := range []string{"Devices", "RelayKeys", "Connections", "CloudURL", "Usage", "Run", "Commits", "Machines", "PortsTaken", "KeepAwake", "Prewakes", "Tables"} {
		if !v.FieldByName(name).IsZero() {
			out += name + " "
		}
	}
	return out
}

// A build that a caller started serves the others when that caller leaves; the
// last one that leaves ends it, and the next read builds anew.
func TestStatusBuildOutlivesItsFirstCaller(t *testing.T) {
	t.Parallel()
	svc, _, p := sharedStatusFixture(t)
	p.held.Store(true)
	first, leave := context.WithCancel(t.Context())
	defer leave()
	take := func(ctx context.Context) chan error {
		done := make(chan error, 1)
		go func() {
			b, err := svc.take(ctx, &svc.builds, "m", false, false)
			if err == nil && len(b.st.Repositories) != 1 {
				t.Error("a build without its session")
			}
			done <- err
		}()
		return done
	}
	a := take(first)
	testenv.Eventually(t, "the build", 10*time.Second, func() bool { return p.builds.Load() == 1 })
	b := take(t.Context())
	testenv.Eventually(t, "both callers", 10*time.Second, func() bool { return svc.builds.waiting() == 2 })
	leave()
	if err := <-a; err == nil {
		t.Fatal("a caller that left got an answer")
	}
	close(p.free)
	if err := <-b; err != nil || p.builds.Load() != 1 || p.ended.Load() != 0 {
		t.Fatal("the other caller", err, p.builds.Load(), p.ended.Load())
	}
	// Alone, the caller's end is the build's end.
	svc, _, p = sharedStatusFixture(t)
	p.held.Store(true)
	alone, leave := context.WithCancel(t.Context())
	defer leave()
	c := take(alone)
	testenv.Eventually(t, "the build", 10*time.Second, func() bool { return p.builds.Load() == 1 })
	leave()
	<-c
	testenv.Eventually(t, "the build's end", 10*time.Second, func() bool { return p.ended.Load() == 1 })
	p.held.Store(false)
	if err := <-take(t.Context()); err != nil || p.builds.Load() != 2 {
		t.Fatal("a read after a build that ended", err, p.builds.Load())
	}
}

// A read's first look starts a build also when one of the same mark is done or
// runs: its answer has what changed before the read, also what moves no mark.
func TestStatusFirstLookIsNeverOlderThanTheRead(t *testing.T) {
	t.Parallel()
	svc, _, p := sharedStatusFixture(t)
	read := func() string {
		t.Helper()
		st, err := svc.Status(t.Context(), Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		agents, _ := statusAgents(st)
		for _, a := range agents {
			return a.Name
		}
		return "no session"
	}
	read()
	p.names.Store("s1", "after a done build")
	if got := read(); got != "after a done build" {
		t.Fatalf("the answer is older than its read: %q", got)
	}
	before := p.builds.Load()
	p.held.Store(true)
	slow := make(chan struct{})
	go func() { read(); close(slow) }()
	testenv.Eventually(t, "the slow build", 10*time.Second, func() bool { return p.builds.Load() == before+1 })
	p.held.Store(false)
	p.names.Store("s1", "during a build")
	if got := read(); got != "during a build" || p.builds.Load() != before+2 || p.ended.Load() != 0 {
		t.Fatalf("the read took the build that ran: %q, %d builds", got, p.builds.Load()-before)
	}
	close(p.free)
	<-slow
}

// A read whose time ends during a build answers with what it has; the build
// goes on for the read that has time.
func TestStatusReadEndsInItsOwnTime(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	svc, _, p := sharedStatusFixture(t)
	svc.SetWaits(Waits{StatusBuild: 200 * time.Millisecond})
	base, err := svc.Status(t.Context(), Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		st   Status
		err  error
		took time.Duration
	}
	read := func(wait time.Duration) chan answer {
		out := make(chan answer, 1)
		go func() {
			at := time.Now()
			st, err := svc.Status(t.Context(), Owner, StatusRequest{Since: base.Revision, Wait: wait})
			out <- answer{st, err, time.Since(at)}
		}()
		return out
	}
	before := p.builds.Load()
	short, long := read(time.Second), read(20*time.Second)
	testenv.Eventually(t, "both first looks", 10*time.Second, func() bool { return p.builds.Load() == before+2 && svc.builds.waiting() == 0 })
	p.deaf.Store(true)
	p.held.Store(true)
	if _, err := svc.RecordMCP(t.Context(), Agent, MCPRequest{Originator: "pull:s1", Era: EraModern}); err != nil {
		t.Fatal(err)
	}
	if a := <-short; a.err != nil || a.st.Revision != base.Revision || a.took > 4*time.Second {
		t.Fatalf("the short read: %v after %s", a.err, a.took)
	}
	close(p.free)
	if a := <-long; a.err != nil || a.st.Revision == base.Revision || p.builds.Load() != before+3 {
		t.Fatalf("the long read: %v, %d builds", a.err, p.builds.Load()-before)
	}
}

// A panic in a build is an error for the reads that wait and one log line; the
// next read builds again.
func TestStatusBuildPanicIsAnError(t *testing.T) {
	t.Parallel()
	svc, _, p := sharedStatusFixture(t)
	var log bytes.Buffer
	svc.SetLog(&log)
	p.crash.Store(true)
	if _, err := svc.Status(t.Context(), Owner, StatusRequest{}); CodeOf(err) != Internal {
		t.Fatal(err)
	}
	if out := log.String(); strings.Count(out, "\n") != 1 || strings.Contains(out, "private") || !strings.Contains(out, "panicked: string: ") || !strings.Contains(out, "heldObserve") {
		t.Fatalf("the log: %q", out)
	}
	p.crash.Store(false)
	if _, err := svc.Status(t.Context(), Owner, StatusRequest{}); err != nil {
		t.Fatal(err)
	}
}

// A waiting read that asks only to refresh the usage has it in every answer.
func TestStatusRefreshKeepsUsage(t *testing.T) {
	t.Parallel()
	svc, _, _ := sharedStatusFixture(t)
	in := StatusRequest{RefreshUsage: true}
	base, err := svc.Status(t.Context(), Owner, in)
	if err != nil || len(base.Usage) == 0 {
		t.Fatal(base.Usage, err)
	}
	go func() {
		time.Sleep(2 * readGap)
		_, _ = svc.RecordMCP(context.Background(), Agent, MCPRequest{Originator: "pull:s1", Era: EraModern})
	}()
	in.Since, in.Wait = base.Revision, 20*time.Second
	if st, err := svc.Status(t.Context(), Owner, in); err != nil || st.Revision == base.Revision || len(st.Usage) == 0 {
		t.Fatal(st.Usage, err)
	}
}

// A shared build keeps the count of commits that was read before it.
func TestStatusBuildKeepsItsCount(t *testing.T) {
	t.Parallel()
	svc, _, _ := sharedStatusFixture(t)
	first, b, err := svc.status(t.Context(), StatusRequest{}, "m", true)
	if err != nil {
		t.Fatal(err)
	}
	idleSession(t, svc, "s2")
	again, of, err := svc.status(t.Context(), StatusRequest{}, "m", false)
	if err != nil || of != b || again.Commits != first.Commits || svc.store.Commits() == first.Commits {
		t.Fatal("the count is not the build's", first.Commits, again.Commits, err)
	}
}

// The error of a build reaches the reads that waited for it and no later one.
func TestStatusBuildErrorEndsWithTheBuild(t *testing.T) {
	t.Parallel()
	svc, store, p := sharedStatusFixture(t)
	p.held.Store(true)
	errs := make(chan error, 2)
	for range 2 {
		go func() { _, err := svc.take(context.Background(), &svc.builds, "m", false, false); errs <- err }()
	}
	testenv.Eventually(t, "both callers", 10*time.Second, func() bool { return svc.builds.waiting() == 2 && p.builds.Load() == 1 })
	store.Close()
	close(p.free)
	if a, b := <-errs, <-errs; a == nil || b == nil {
		t.Fatal("a failed build answered", a, b)
	}
	if svc.builds.last != nil {
		t.Fatal("a failed build is kept")
	}
}
