package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// loaderFake is a push plugin whose MCP child holds a load, as Codex's: its
// observation is the load's report, {"state": ...}.
type loaderFake struct{ pushFake }

func (loaderFake) Name() string { return "load" }
func (loaderFake) Binder(harness.BindOptions) (harness.Binder, error) {
	return nil, nil
}
func (loaderFake) TakesHome() bool { return false }
func (loaderFake) UnboundLoad() (string, string) {
	return "New session", "This session has no thread yet, so it cannot receive messages yet."
}
func (loaderFake) LoadAddress(string) json.RawMessage { return nil }
func (loaderFake) ListsLoad(*harness.Pass, json.RawMessage, harness.LoadProcess) bool {
	return false
}
func (loaderFake) Observe(_ context.Context, _ *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		var r struct{ State string }
		if t.Silent || json.Unmarshal(t.Report, &r) != nil || r.State == "" {
			out[t.Native] = harness.Observation{Status: task.StatusUnverifiable, Why: "no state"}
			continue
		}
		out[t.Native] = harness.Observation{Status: r.State}
	}
	return out
}

var _ harness.Loader = loaderFake{}

// statusSessions lists the status's session rows by handle.
func statusSessions(t *testing.T, svc *Service) map[string]StatusAgent {
	t.Helper()
	st, err := svc.Status(context.Background(), Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]StatusAgent{}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				out[a.Handle] = a
			}
		}
	}
	return out
}

// waitStatus polls the status until ok holds for the handle's row.
func waitStatus(t *testing.T, svc *Service, ok func(map[string]StatusAgent) bool) map[string]StatusAgent {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rows := statusSessions(t, svc)
		if ok(rows) {
			return rows
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never held: %+v", rows)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func handleOf(rows map[string]StatusAgent, prefix string) (StatusAgent, bool) {
	for h, a := range rows {
		if strings.HasPrefix(h, prefix) {
			return a, true
		}
	}
	return StatusAgent{}, false
}

func TestLoadShowsBeforeItsThreadAndBindsAtFirstCall(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, loaderFake{})
	ctx := context.Background()
	cwd := t.TempDir()
	id := "mcp-0123456789abcdef"
	process := harness.LoadProcess{Pid: 11, Start: "a", Host: 10, HostStart: "h", Cwd: cwd}
	mark, _ := svc.statusMark(ctx)
	if _, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: id, Harness: "pull", Process: process}); err == nil {
		t.Fatal("a load for a harness that holds none")
	}
	open, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: id, Harness: "load", Process: process})
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := svc.statusMark(ctx); m == mark {
		t.Fatal("a load does not change the status mark")
	}
	rows := statusSessions(t, svc)
	row, ok := handleOf(rows, "load-load-")
	if !ok || row.Status != task.StatusUnverifiable || row.Name != "New session" || row.Cwd != cwd ||
		row.Why != "This session has no thread yet, so it cannot receive messages yet." || row.LastSeen == "" {
		t.Fatalf("unbound row = %+v (%+v)", row, rows)
	}
	if list, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine}); len(list.Agents) != 0 {
		t.Fatal("an unbound load is a roster entry", list)
	}

	if err := svc.BindLoad(ctx, Agent, open, "load:t1", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.BindLoad(ctx, Agent, open, "load:t2", "", nil, nil); err == nil {
		t.Fatal("one load bound two sessions")
	}
	rows = statusSessions(t, svc)
	if _, ok := handleOf(rows, "load-load-"); ok || len(rows) != 1 {
		t.Fatalf("the bound load still shows as a load: %+v", rows)
	}
	list, err := store.AgentsOf(ctx, "load:t1")
	if err != nil || len(list) != 1 || list[0].Cwd != cwd || list[0].Waiter != id {
		t.Fatalf("%+v %v", list, err)
	}
	a := list[0]
	if l, _ := store.OriginatorByID(ctx, "load:t1"); !l.Live(time.Now()) {
		t.Fatal("the bound session's waiter is not live")
	}
	svc.ReportLoad(Agent, open, json.RawMessage(`{"state":"idle"}`))
	waitStatus(t, svc, func(rows map[string]StatusAgent) bool { return rows[a.Handle].Status == task.StatusIdle })
	svc.ReportLoad(Agent, open, json.RawMessage(`{"state":"working"}`))
	waitStatus(t, svc, func(rows map[string]StatusAgent) bool { return rows[a.Handle].Status == task.StatusWorking })

	// The daemon stops, or the link breaks: nothing is released.
	if err := svc.CloseLoad(ctx, Agent, open, false); err != nil {
		t.Fatal(err)
	}
	if l, _ := store.OriginatorByID(ctx, "load:t1"); !l.Live(time.Now()) {
		t.Fatal("a load closed without release released its waiter")
	}
	svc.ReportLoad(Agent, open, json.RawMessage(`{"state":"idle"}`)) // an ended open: dropped
	if err := svc.BindLoad(ctx, Agent, open, "load:t1", "", nil, nil); err == nil {
		t.Fatal("an ended open bound")
	}
	// The relay reconnects (also to a restarted daemon): it binds again.
	if open, err = svc.OpenLoad(ctx, Agent, LoadRequest{ID: id, Harness: "load", Process: process}); err != nil {
		t.Fatal(err)
	}
	// A reconnect that comes before the old connection's end: the old
	// end closes nothing.
	newer, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: id, Harness: "load", Process: process})
	if err != nil || newer == open {
		t.Fatal(newer, err)
	}
	if err := svc.CloseLoad(ctx, Agent, open, true); err != nil {
		t.Fatal(err)
	}
	if l, _ := store.OriginatorByID(ctx, "load:t1"); !l.Live(time.Now()) {
		t.Fatal("a replaced connection released the waiter")
	}
	open = newer
	rows = statusSessions(t, svc)
	if _, ok := handleOf(rows, "load-load-"); ok || rows[a.Handle].Status != task.StatusWorking {
		t.Fatalf("a reopened load did not bind its session again: %+v", rows)
	}
	// The child ends: its relay closes the connection.
	if err := svc.CloseLoad(ctx, Agent, open, true); err != nil {
		t.Fatal(err)
	}
	if l, _ := store.OriginatorByID(ctx, "load:t1"); l.Live(time.Now()) {
		t.Fatal("an ended load's waiter is live")
	}
	if got, _ := store.AgentByHandle(ctx, a.Handle); got.State != task.AgentGone {
		t.Fatalf("the session of an ended load is %s", got.State)
	}
	if rows := statusSessions(t, svc); len(rows) != 1 || rows[a.Handle].Status != task.StatusStopped {
		t.Fatalf("rows after the end: %+v", rows)
	}
}

func TestOlderLoadOfAHostIsInTheBackground(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, loaderFake{})
	ctx := context.Background()
	opens := map[string]*Load{}
	open := func(id string, host int) {
		t.Helper()
		var err error
		if opens[id], err = svc.OpenLoad(ctx, Agent, LoadRequest{ID: id, Harness: "load",
			Process: harness.LoadProcess{Pid: host + 1, Host: host, HostStart: "s", Cwd: "/"}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	bind := func(id, originator, state string) string {
		t.Helper()
		if err := svc.BindLoad(ctx, Agent, opens[id], originator, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		svc.ReportLoad(Agent, opens[id], json.RawMessage(`{"state":"`+state+`"}`))
		list, err := store.AgentsOf(ctx, originator)
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		return list[0].Handle
	}
	open("mcp-aaaaaaaaaaaaaaaa", 100)
	a := bind("mcp-aaaaaaaaaaaaaaaa", "load:a", task.StatusIdle)
	open("mcp-cccccccccccccccc", 200) // another host
	c := bind("mcp-cccccccccccccccc", "load:c", task.StatusIdle)
	rows := waitStatus(t, svc, func(rows map[string]StatusAgent) bool {
		return rows[a].Status == task.StatusIdle && rows[c].Status == task.StatusIdle
	})
	if rows[a].Background || rows[c].Background {
		t.Fatalf("a load in front is in the background: %+v", rows)
	}
	open("mcp-bbbbbbbbbbbbbbbb", 100) // /new in the same process
	rows = statusSessions(t, svc)
	if !rows[a].Background || rows[c].Background {
		t.Fatalf("behind a newer unbound load: %+v", rows)
	}
	b := bind("mcp-bbbbbbbbbbbbbbbb", "load:b", task.StatusIdle)
	rows = waitStatus(t, svc, func(rows map[string]StatusAgent) bool { return rows[b].Status == task.StatusIdle })
	if !rows[a].Background || rows[b].Background {
		t.Fatalf("behind a newer bound load: %+v", rows)
	}
	svc.ReportLoad(Agent, opens["mcp-aaaaaaaaaaaaaaaa"], json.RawMessage(`{"state":"working"}`))
	rows = waitStatus(t, svc, func(rows map[string]StatusAgent) bool { return rows[a].Status == task.StatusWorking })
	if rows[a].Background {
		t.Fatal("a working session is in the background")
	}
	// The newer load ends: the older one is in front again.
	svc.ReportLoad(Agent, opens["mcp-aaaaaaaaaaaaaaaa"], json.RawMessage(`{"state":"idle"}`))
	if err := svc.CloseLoad(ctx, Agent, opens["mcp-bbbbbbbbbbbbbbbb"], true); err != nil {
		t.Fatal(err)
	}
	rows = waitStatus(t, svc, func(rows map[string]StatusAgent) bool { return rows[a].Status == task.StatusIdle })
	if rows[a].Background {
		t.Fatal("the only load of its host is in the background")
	}
}

func TestCloseCannotReleaseAReopenedLoad(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, loaderFake{})
	ctx := context.Background()
	req := LoadRequest{ID: "mcp-1111111111111111", Harness: "load", Process: harness.LoadProcess{Pid: 2, Host: 1, Cwd: "/"}}
	old, err := svc.OpenLoad(ctx, Agent, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.BindLoad(ctx, Agent, old, "load:t", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	// The reopen comes at the release: it waits for the close (one
	// instance lock), then takes the session again.
	var reopened *Load
	done := make(chan struct{})
	svc.loads.beforeRelease = func() {
		svc.loads.beforeRelease = nil
		go func() {
			defer close(done)
			var err error
			if reopened, err = svc.OpenLoad(ctx, Agent, req); err != nil {
				t.Error(err)
			}
		}()
		waitInstanceLock(t, svc, req.ID, 2)
	}
	if err := svc.CloseLoad(ctx, Agent, old, true); err != nil {
		t.Fatal(err)
	}
	<-done
	if reopened == nil || !reopened.Current() {
		t.Fatal("the reopen did not bind its session again")
	}
	if o, _ := store.OriginatorByID(ctx, "load:t"); !o.Live(time.Now()) {
		t.Fatal("the old close released the reopened load")
	}
	if list, _ := store.AgentsOf(ctx, "load:t"); len(list) != 1 || list[0].State != task.AgentActive {
		t.Fatalf("%+v", list)
	}
}

func TestAReplacedOpenWritesNothing(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, loaderFake{})
	ctx := context.Background()
	req := LoadRequest{ID: "mcp-2222222222222222", Harness: "load", Process: harness.LoadProcess{Pid: 2, Host: 1, Cwd: "/"}}
	old, err := svc.OpenLoad(ctx, Agent, req)
	if err != nil {
		t.Fatal(err)
	}
	// The reopen comes while the old bind is about to write.
	var replacement *Load
	reopened := make(chan struct{})
	svc.loads.beforeRegister = func() {
		svc.loads.beforeRegister = nil
		go func() {
			defer close(reopened)
			var err error
			if replacement, err = svc.OpenLoad(ctx, Agent, req); err != nil {
				t.Error(err)
			}
		}()
		waitInstanceLock(t, svc, req.ID, 2) // the reopen waits for this bind
	}
	if err := svc.BindLoad(ctx, Agent, old, "load:t", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	<-reopened
	if old.Current() || !replacement.Current() {
		t.Fatal("the reopen did not take the old bind's registration")
	}
	// The old open reports nothing into the replacement.
	svc.ReportLoad(Agent, replacement, json.RawMessage(`{"state":"working"}`))
	list, _ := store.AgentsOf(ctx, "load:t")
	h := list[0].Handle
	waitStatus(t, svc, func(rows map[string]StatusAgent) bool { return rows[h].Status == task.StatusWorking })
	svc.ReportLoad(Agent, old, json.RawMessage(`{"state":"idle"}`))
	time.Sleep(50 * time.Millisecond)
	if rows := statusSessions(t, svc); rows[h].Status != task.StatusWorking {
		t.Fatalf("a replaced open reported: %+v", rows[h])
	}
	if err := svc.BindLoad(ctx, Agent, old, "load:other", "", nil, nil); err == nil {
		t.Fatal("a replaced open bound")
	}
	if _, err := store.OriginatorOfWaiter(ctx, req.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := store.AgentsOf(ctx, "load:other"); len(list) != 0 {
		t.Fatal("a replaced open registered a session", list)
	}
	// The replacement ends: no live registration is left.
	if err := svc.CloseLoad(ctx, Agent, replacement, true); err != nil {
		t.Fatal(err)
	}
	if o, _ := store.OriginatorByID(ctx, "load:t"); o.Live(time.Now()) {
		t.Fatal("an orphan registration is live")
	}

	// A bind whose open ended first registers nothing.
	ended, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: "mcp-3333333333333333", Harness: "load", Process: req.Process})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CloseLoad(ctx, Agent, ended, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.BindLoad(ctx, Agent, ended, "load:late", "", nil, nil); err == nil {
		t.Fatal("an ended open bound")
	}
	if _, err := store.OriginatorOfWaiter(ctx, "mcp-3333333333333333"); err == nil {
		t.Fatal("an ended open left a registration")
	}
}

// Two reopens come while the first bind writes.
func TestConsecutiveReopensTakeTheInflightBind(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, loaderFake{})
	ctx := context.Background()
	req := LoadRequest{ID: "mcp-4444444444444444", Harness: "load", Process: harness.LoadProcess{Pid: 2, Host: 1, Cwd: "/"}}
	a, err := svc.OpenLoad(ctx, Agent, req)
	if err != nil {
		t.Fatal(err)
	}
	opens := make(chan *Load, 2)
	svc.loads.beforeRegister = func() {
		svc.loads.beforeRegister = nil
		for i := 0; i < 2; i++ {
			go func() {
				l, err := svc.OpenLoad(ctx, Agent, req)
				if err != nil {
					t.Error(err)
				}
				opens <- l
			}()
		}
		waitInstanceLock(t, svc, req.ID, 3) // both reopens wait for this bind
	}
	if err := svc.BindLoad(ctx, Agent, a, "load:t", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	b, c := <-opens, <-opens
	current := 0
	for _, l := range []*Load{a, b, c} {
		if l.Current() {
			current++
		}
	}
	if current != 1 || a.Current() {
		t.Fatalf("current opens: a=%v b=%v c=%v", a.Current(), b.Current(), c.Current())
	}
	for _, l := range []*Load{a, b, c} {
		if err := svc.CloseLoad(ctx, Agent, l, true); err != nil {
			t.Fatal(err)
		}
	}
	if o, _ := store.OriginatorByID(ctx, "load:t"); o.Live(time.Now()) {
		t.Fatal("a live registration without an open")
	}
	svc.loads.mu.Lock()
	n, locks := len(svc.loads.m), len(svc.loads.instances)
	svc.loads.mu.Unlock()
	if n != 0 || locks != 0 {
		t.Fatalf("%d opens, %d instance locks left", n, locks)
	}
}

// A delayed write of an open whose session another child took meanwhile (a
// resume elsewhere), and a retry of that open.
func TestADelayedPushAddressCannotOverwriteANewerOne(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, loaderFake{})
	ctx := context.Background()
	open := func(id string) *Load {
		l, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: id, Harness: "load", Process: harness.LoadProcess{Pid: 2, Host: 1, Cwd: "/"}})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	old, newer := open("mcp-5555555555555555"), open("mcp-6666666666666666")
	oldHome, newHome := json.RawMessage(`{"home":"/old"}`), json.RawMessage(`{"home":"/new"}`)
	svc.loads.beforeAddress = func() {
		svc.loads.beforeAddress = nil
		// Another child resumes the thread before the old address lands.
		if err := svc.BindLoad(ctx, Agent, newer, "load:t", "", newHome, newHome); err != nil {
			t.Error(err)
		}
	}
	if err := svc.BindLoad(ctx, Agent, old, "load:t", "", oldHome, oldHome); err == nil {
		t.Fatal("a replaced registration wrote its address")
	}
	if err := svc.BindLoad(ctx, Agent, old, "load:t", "", oldHome, oldHome); err == nil {
		t.Fatal("a retry of a replaced registration wrote its address")
	}
	o, err := store.OriginatorByID(ctx, "load:t")
	if err != nil || string(o.Address) != string(newHome) || o.Waiter != "mcp-6666666666666666" {
		t.Fatalf("%+v %v", o, err)
	}
	// An ended open writes nothing either.
	if err := svc.CloseLoad(ctx, Agent, newer, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.BindLoad(ctx, Agent, newer, "load:t", "", oldHome, oldHome); err == nil {
		t.Fatal("an ended open bound")
	}
	if o, _ := store.OriginatorByID(ctx, "load:t"); string(o.Address) != string(newHome) {
		t.Fatalf("%s", o.Address)
	}
}

// A session whose snapshot has a live waiter but no open (closed after the
// snapshot, or a daemon restart before any relay returns), and one whose
// registration a reopen replaced.
func TestTheNameGuardNeedsTheSnapshotsOpen(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, loaderFake{})
	ctx := context.Background()
	l, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: "mcp-7777777777777777", Harness: "load", Process: harness.LoadProcess{Pid: 2, Host: 1, Cwd: "/"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.BindLoad(ctx, Agent, l, "load:t", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	snapshot := func() task.Agent {
		list, err := store.AgentsOf(ctx, "load:t")
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		return list[0]
	}
	a := snapshot()
	if g := svc.loads.guard("load:t", a.Observed()); g == nil || !g() {
		t.Fatal("no guard for the open that holds the session")
	}
	// A reopen replaces the registration: the old snapshot has no guard.
	if _, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: "mcp-7777777777777777", Harness: "load", Process: harness.LoadProcess{Pid: 2, Host: 1, Cwd: "/"}}); err != nil {
		t.Fatal(err)
	}
	if svc.loads.guard("load:t", a.Observed()) != nil {
		t.Fatal("a guard for a replaced registration")
	}
	// A daemon restart before any relay returns: no open at all, while
	// the snapshot's waiter is still live.
	restarted := New(store, svc.cfg(), svc.plugins)
	b := snapshot()
	if o, _ := store.OriginatorByID(ctx, "load:t"); !o.Live(time.Now()) {
		t.Fatal("the waiter should still be live")
	}
	if restarted.loads.guard("load:t", b.Observed()) != nil {
		t.Fatal("a guard without an open")
	}
}

// Current reports whether the open still holds its session: a name read for an
// open that ended is not started.
func (l *Load) Current() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.ended && l.originator != ""
}

// waitInstanceLock waits until n opens, binds or closes hold or wait
// for the instance lock of id: the one that runs and n-1 that wait.
func waitInstanceLock(t *testing.T, svc *Service, id string, n int) {
	t.Helper()
	testenv.Eventually(t, fmt.Sprintf("%d at the instance lock", n), 10*time.Second, func() bool {
		svc.loads.mu.Lock()
		defer svc.loads.mu.Unlock()
		e := svc.loads.instances[id]
		return e != nil && e.n == n
	})
}
