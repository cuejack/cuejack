package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func addressRoster(t *testing.T) (*service.Service, *task.Store, *harness.Registry) {
	t.Helper()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	reg, err := harness.NewRegistry(Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	return service.New(store, host.ProfilesConfig(nil, nil), reg), store, reg
}

func rosterHome(t *testing.T, store *task.Store, home, thread string) task.Agent {
	t.Helper()
	addr, _ := json.Marshal(Address{CodexHome: home})
	a, err := store.RegisterAgent(context.Background(), task.AgentRegistration{
		Enumerated: true, Harness: Name, Surface: "cli", NativeKey: thread, Address: addr,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func readAddressRoster(t *testing.T, svc *service.Service) service.AgentList {
	t.Helper()
	list, err := svc.Agents(context.Background(), service.Owner, service.AgentsRequest{Scope: service.ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// Restore the pre-upgrade state: an enumerated roster entry has a pending
// peer task, but its MCP server has never called or registered an address.
// A listing must fill it and wake even a dispatcher waiting an hour.
func TestEnumeratedIdlePeerTaskPushesWithoutCall(t *testing.T) {
	s := newAppServer(t, "peer")
	s.set(func(s *appServer) { s.turn = map[string]any{"id": "turn-1", "status": "inProgress"} })
	svc, store, reg := addressRoster(t)
	peer := rosterHome(t, store, s.home, "peer")
	ctx, cancel := context.WithCancel(context.Background())
	tk, _, err := store.Delegate(ctx, task.Delegate{Originator: "owner", Key: "peer-task", To: peer.Handle, Assignee: peer.Handle, Brief: "check the release"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		delivery.Run(ctx, store, reg, delivery.Options{Interval: time.Hour, MaxBackoff: time.Hour})
	}()
	defer func() { cancel(); <-done }()
	until := func(what string, cond func() bool) {
		t.Helper()
		end := time.Now().Add(20 * time.Second)
		for !cond() {
			if time.Now().After(end) {
				t.Fatal("timed out: " + what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	until("no address status", func() bool {
		o, _ := store.OriginatorByID(ctx, "codex:peer")
		return strings.Contains(o.Status, "no delivery address")
	})
	if s.startCount() != 0 {
		t.Fatal("pushed before an address was registered")
	}
	list := readAddressRoster(t, svc)
	if len(list.Agents) != 1 || list.Agents[0].Delivery != "push" || list.Agents[0].Status != task.StatusIdle {
		t.Fatalf("roster: %+v", list)
	}
	until("peer receipt without a Cuejack call", func() bool {
		got, err := store.Get(ctx, tk.ID)
		return err == nil && got.State == task.Working
	})
	atts, err := store.Attempts(ctx, tk.ID)
	if err != nil || len(atts) != 1 || atts[0].Delivery != task.PeerDelivered || atts[0].TurnID != "turn-1" {
		t.Fatalf("attempts: %+v, %v", atts, err)
	}
	if s.startCount() != 1 {
		t.Fatalf("starts: %d", s.startCount())
	}
	s.set(func(s *appServer) {
		text := s.starts[0]["input"].([]any)[0].(map[string]any)["text"].(string)
		if !strings.Contains(text, tk.ID) || !strings.Contains(text, "check the release") {
			t.Fatal(text)
		}
	})
}

func TestEnumerationKeepsCallRegisteredAddress(t *testing.T) {
	s := newAppServer(t, "peer")
	svc, store, _ := addressRoster(t)
	rosterHome(t, store, s.home, "seed")
	callHome := t.TempDir()
	binder := Binder{Home: callHome, Register: func(ctx context.Context, id string, address json.RawMessage) error {
		_, err := svc.RegisterOriginator(ctx, service.Agent, service.RegisterRequest{Originator: id, Address: address})
		return err
	}}
	if _, _, err := binder.Bind(context.Background(), harness.Call{Meta: json.RawMessage(`{"threadId":"peer"}`)}); err != nil {
		t.Fatal(err)
	}
	readAddressRoster(t, svc)
	o, err := store.OriginatorByID(context.Background(), "codex:peer")
	want, _ := json.Marshal(Address{CodexHome: callHome})
	if err != nil || string(o.Address) != string(want) {
		t.Fatalf("call address replaced: %+v, %v", o, err)
	}
}

func TestEnumerationAmbiguousHomesRegisterNothing(t *testing.T) {
	a, b := newAppServer(t, "peer"), newAppServer(t, "peer")
	svc, store, _ := addressRoster(t)
	rosterHome(t, store, a.home, "seed-a")
	rosterHome(t, store, b.home, "seed-b")
	list := readAddressRoster(t, svc)
	if _, err := store.OriginatorByID(context.Background(), "codex:peer"); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("ambiguous thread registered: %v", err)
	}
	if !strings.Contains(strings.Join(list.NotCovered, "\n"), "ambiguous addresses") {
		t.Fatalf("ambiguity not reported: %+v", list)
	}
	for _, agent := range list.Agents {
		if agent.NativeKey == "peer" {
			t.Fatal("picked a home for an ambiguous thread")
		}
	}
}

func TestEnumerationRegistersNewThreadAddress(t *testing.T) {
	s := newAppServer(t, "peer")
	svc, store, _ := addressRoster(t)
	rosterHome(t, store, s.home, "seed")
	list := readAddressRoster(t, svc)
	o, err := store.OriginatorByID(context.Background(), "codex:peer")
	want, _ := json.Marshal(Address{CodexHome: s.home})
	if err != nil || string(o.Address) != string(want) {
		t.Fatalf("discovered address: %+v, %v", o, err)
	}
	for _, a := range list.Agents {
		if a.NativeKey == "peer" && a.Delivery == "push" {
			return
		}
	}
	t.Fatal("new thread does not show push delivery")
}

// A conversation opened with `codex resume` has made no call yet. Its child is
// of the shared app-server, which names it: one row, its own, that takes
// messages. When that process no longer has the thread, the row stops, also
// while the child still serves another thread.
func TestASilentResumedThreadIsItself(t *testing.T) {
	ctx := context.Background()
	s := newAppServer(t, "peer")
	s.set(func(s *appServer) { s.name, s.cwd = "Silent work", "/" })
	addr, _ := json.Marshal(Address{CodexHome: s.home})
	here := harness.LoadProcess{Pid: os.Getpid(), Host: os.Getpid(), Cwd: "/"}
	rows := func(svc *service.Service) []service.StatusAgent { return agentRows(t, svc) }
	open := func(svc *service.Service, id string, p harness.LoadProcess) *service.Load {
		t.Helper()
		l, err := svc.OpenLoad(ctx, service.Agent, service.LoadRequest{ID: id, Harness: Name, Home: s.home, Process: p})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	svc, store, _ := addressRoster(t)
	old := open(svc, "mcp-1111111111111111", here)
	if err := svc.BindLoad(ctx, service.Agent, old, "codex:peer", "/", addr, addr); err != nil {
		t.Fatal(err)
	}
	was, err := store.AgentsOf(ctx, "codex:peer")
	if err != nil || len(was) != 1 {
		t.Fatal(was, err)
	}
	if err := svc.CloseLoad(ctx, service.Agent, old, true); err != nil {
		t.Fatal(err)
	}
	s.set(func(s *appServer) { s.loaded = []string{} })
	if got := rows(svc); len(got) != 1 || got[0].Status != task.StatusStopped {
		t.Fatalf("a closed session: %+v", got)
	}
	if _, err := svc.Caller(ctx, service.Agent, "codex:peer"); service.CodeOf(err) != service.Conflict {
		t.Fatal("the shell of a closed session acts for it:", err)
	}

	s.set(func(s *appServer) { s.loaded = []string{"peer"} })
	again := open(svc, "mcp-2222222222222222", here)
	got := rows(svc)
	if len(got) != 1 || got[0].Handle != was[0].Handle || got[0].Name != "Silent work" || got[0].Status != task.StatusIdle || got[0].Unbound || got[0].Background {
		t.Fatalf("a silent resumed session: %+v", got)
	}
	if who, err := svc.Caller(ctx, service.Agent, "codex:peer"); err != nil || who.Handle != was[0].Handle {
		t.Fatal("the shell of a resumed session, before it binds again:", who, err)
	}
	from, err := svc.Join(ctx, service.Agent, service.JoinRequest{Client: "fixture", Surface: "generic", Connection: "c", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Send(ctx, service.Agent, service.SendRequest{Originator: "joined:" + from.Handle, To: got[0].Handle, Text: "hello", Key: "one"}); err != nil {
		t.Fatal("it takes no message:", err)
	}

	// Closed before its first call: it stops, and nothing more goes to it. An
	// app-server that does not answer ends nothing.
	s.set(func(s *appServer) { s.readError = true })
	if got := rows(svc); len(got) != 3 || !slices.ContainsFunc(got, func(a service.StatusAgent) bool { return a.Unbound }) {
		t.Fatalf("a failed read: %+v", got)
	}
	s.set(func(s *appServer) { s.readError, s.status = false, "notLoaded" })
	for range 2 { // listed, then unloaded before the read: it stays so
		for _, a := range rows(svc) {
			if a.Harness == Name && a.Status != task.StatusStopped {
				t.Fatalf("unloaded before its first call: %+v", a)
			}
		}
	}
	adds := len(s.queueAdds)
	if _, err := svc.Send(ctx, service.Agent, service.SendRequest{Originator: "joined:" + from.Handle, To: was[0].Handle, Text: "hello", Key: "two"}); service.CodeOf(err) != service.Conflict {
		t.Fatal("an unloaded session took a message:", err)
	}
	if _, err := svc.SendInput(ctx, service.Owner, "", service.InputRequest{To: was[0].Handle, Text: "hello", Key: "three"}); service.CodeOf(err) != service.Conflict || len(s.queueAdds) != adds {
		t.Fatal("an unloaded session took an input:", err)
	}
	s.set(func(s *appServer) { s.status = "idle" })
	if got := rows(svc); !slices.ContainsFunc(got, func(a service.StatusAgent) bool { return a.Handle == was[0].Handle && a.Status == task.StatusIdle }) {
		t.Fatalf("resumed again: %+v", got)
	}

	// Its first call binds it as before; then the TUI leaves it, while the
	// child serves another thread.
	if err := svc.BindLoad(ctx, service.Agent, again, "codex:peer", "/", addr, addr); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(report{Thread: "peer", State: stateIdle, Process: here})
	svc.ReportLoad(service.Agent, again, b)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if a, err := store.AgentByHandle(ctx, was[0].Handle); err != nil || time.Now().After(end) {
			t.Fatal("no report", err)
		} else if len(a.Observation) > 0 && a.Generation == a.Waiter {
			break
		}
	}
	s.set(func(s *appServer) {
		s.status, s.loaded = "notLoaded", []string{"next"}
		s.others = map[string]map[string]any{"next": {"id": "next", "sessionId": "next", "cwd": "/", "status": map[string]any{"type": "idle"}}}
	})
	byStatus := map[string]string{}
	for _, a := range rows(svc) {
		if a.Harness == Name {
			byStatus[a.Status] = a.Handle
		}
	}
	if len(byStatus) != 2 || byStatus[task.StatusStopped] != was[0].Handle || byStatus[task.StatusIdle] == "" {
		t.Fatalf("after /new in the window: %+v", byStatus)
	}
}

// agentRows are the status's agents.
func agentRows(t *testing.T, svc *service.Service) (out []service.StatusAgent) {
	t.Helper()
	st, err := svc.Status(t.Context(), service.Owner, service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			out = append(out, w.Agents...)
		}
	}
	return out
}

// A copy of a home has the same thread ids. Its app-server does not take a
// session whose messages go to the first home.
func TestACopiedHomeDoesNotTakeASession(t *testing.T) {
	ctx := t.Context()
	mine, copied := newAppServer(t, "peer"), newAppServer(t, "peer")
	copied.set(func(s *appServer) { s.name = "Copy" })
	svc, store, _ := addressRoster(t)
	addr, _ := json.Marshal(Address{CodexHome: mine.home})
	l, err := svc.OpenLoad(ctx, service.Agent, service.LoadRequest{ID: "mcp-1111111111111111", Harness: Name, Home: mine.home})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.BindLoad(ctx, service.Agent, l, "codex:peer", "/", addr, addr); err != nil {
		t.Fatal(err)
	}
	if err := svc.CloseLoad(ctx, service.Agent, l, true); err != nil {
		t.Fatal(err)
	}
	mine.set(func(s *appServer) { s.loaded = []string{} })
	rosterHome(t, store, copied.home, "seed")
	peer, err := store.AgentsOf(ctx, "codex:peer")
	if err != nil || len(peer) != 1 {
		t.Fatal(peer, err)
	}
	status := func() string {
		for _, a := range agentRows(t, svc) {
			if a.Handle == peer[0].Handle {
				if a.Name == "Copy" {
					t.Fatal("the copy's name")
				}
				return a.Status
			}
		}
		return ""
	}
	if got := status(); got != task.StatusStopped {
		t.Fatal("a copied home took the session:", got)
	}
	copied.set(func(s *appServer) { s.loaded = []string{} })
	mine.set(func(s *appServer) { s.loaded = nil })
	if got := status(); got != task.StatusIdle {
		t.Fatal("its own home lists it:", got)
	}
}

// Only a whole list, read to its end, hides the nameless row.
func TestAnIncompleteListKeepsTheNamelessRow(t *testing.T) {
	for name, set := range map[string]func(*appServer){
		"read fails":  func(s *appServer) { s.readError = true },
		"disconnects": func(s *appServer) { s.readDisconnect = true },
		"no list":     func(s *appServer) { s.listReplyLoaded = map[string]any{} },
	} {
		s := newAppServer(t, "first")
		s.set(set)
		svc, _, _ := addressRoster(t)
		if _, err := svc.OpenLoad(t.Context(), service.Agent, service.LoadRequest{ID: "mcp-1111111111111111", Harness: Name, Home: s.home,
			Process: harness.LoadProcess{Pid: os.Getpid(), Host: os.Getpid(), Cwd: "/"}}); err != nil {
			t.Fatal(err)
		}
		if got := agentRows(t, svc); len(got) != 1 || !got[0].Unbound {
			t.Fatalf("%s: %+v", name, got)
		}
	}
}

// The first session of a home is itself too. One that runs in its own process
// says what helps.
func TestASilentSessionOfAnUnknownHome(t *testing.T) {
	for _, own := range []bool{false, true} {
		s := newAppServer(t, "first")
		s.set(func(s *appServer) { s.cwd = "/" })
		svc, _, _ := addressRoster(t)
		p := harness.LoadProcess{Pid: os.Getpid(), Host: os.Getpid(), Cwd: "/"}
		if own {
			p.Host = os.Getppid()
			s.set(func(s *appServer) { s.loaded = []string{} })
		}
		if _, err := svc.OpenLoad(t.Context(), service.Agent, service.LoadRequest{ID: "mcp-1111111111111111", Harness: Name, Home: s.home, Process: p}); err != nil {
			t.Fatal(err)
		}
		st, err := svc.Status(t.Context(), service.Owner, service.StatusRequest{})
		if err != nil || len(st.Repositories) != 1 || len(st.Repositories[0].Workspaces) != 1 || len(st.Repositories[0].Workspaces[0].Agents) != 1 {
			t.Fatalf("own=%v: %+v %v", own, st.Repositories, err)
		}
		a := st.Repositories[0].Workspaces[0].Agents[0]
		if a.Unbound != own || own != strings.Contains(a.Why, "Say one word in it") || !own && a.Status != task.StatusIdle {
			t.Fatalf("own=%v: %+v", own, a)
		}
	}
}

// A read that says "not loaded" is older than a return, or a bind, that came
// while it was in flight: it does not end the session. Another new thread on
// the same list makes that request read the rows again.
func TestALateNotLoadedDoesNotEndASessionThatCameBack(t *testing.T) {
	for _, bound := range []bool{false, true} {
		ctx := t.Context()
		s := newAppServer(t, "peer")
		s.set(func(s *appServer) { s.cwd = "/" })
		svc, store, _ := addressRoster(t)
		addr, _ := json.Marshal(Address{CodexHome: s.home})
		here := harness.LoadProcess{Pid: os.Getpid(), Host: os.Getpid(), Cwd: "/"}
		load := func(id string) *service.Load {
			t.Helper()
			l, err := svc.OpenLoad(ctx, service.Agent, service.LoadRequest{ID: id, Harness: Name, Home: s.home, Process: here})
			if err == nil {
				err = svc.BindLoad(ctx, service.Agent, l, "codex:peer", "/", addr, addr)
			}
			if err != nil {
				t.Fatal(err)
			}
			return l
		}
		if err := svc.CloseLoad(ctx, service.Agent, load("mcp-1111111111111111"), true); err != nil {
			t.Fatal(err)
		}
		held, released := make(chan struct{}), make(chan struct{})
		s.set(func(s *appServer) {
			s.status, s.loaded = "notLoaded", []string{"peer", "next"}
			s.others = map[string]map[string]any{"next": {"id": "next", "cwd": "/", "status": map[string]any{"type": "idle"}}}
			s.readHold.thread, s.readHold.held, s.readHold.released = "peer", held, released
		})
		old := make(chan error, 1)
		go func() {
			_, err := svc.Status(ctx, service.Owner, service.StatusRequest{})
			old <- err
		}()
		<-held
		s.set(func(s *appServer) { s.status = "idle" })
		if bound {
			l := load("mcp-2222222222222222")
			b, _ := json.Marshal(report{Thread: "peer", State: stateIdle, Process: here})
			svc.ReportLoad(service.Agent, l, b)
			for a := (task.Agent{}); a.Generation == "" || a.Generation != a.Waiter; time.Sleep(time.Millisecond) {
				list, err := store.AgentsOf(ctx, "codex:peer")
				if err != nil || len(list) != 1 {
					t.Fatal(list, err)
				}
				a = list[0]
			}
		} else {
			agentRows(t, svc)
		}
		close(released)
		if err := <-old; err != nil {
			t.Fatal(err)
		}
		if a, err := store.AgentsOf(ctx, "codex:peer"); err != nil || len(a) != 1 || a[0].State != task.AgentActive {
			t.Fatalf("bound=%v: an older read ended it: %+v %v", bound, a, err)
		}
	}
}

// Past the read budget which threads were read changes from request to
// request; the nameless row and the background mark do not.
func TestTheNamelessRowDoesNotComeAndGo(t *testing.T) {
	s := newAppServer(t, "none")
	ids, others := []string{}, map[string]map[string]any{}
	for i := range 21 {
		id, status := fmt.Sprintf("thr-%02d", i+1), "idle"
		if i == 8 || i == 20 {
			status = "active"
		}
		ids = append(ids, id)
		others[id] = map[string]any{"id": id, "cwd": "/", "status": map[string]any{"type": status}}
	}
	s.set(func(s *appServer) { s.loaded, s.others = ids, others })
	svc, _, _ := addressRoster(t)
	addr, _ := json.Marshal(Address{CodexHome: s.home})
	for i, id := range []string{"mcp-1111111111111111", "mcp-2222222222222222"} {
		l, err := svc.OpenLoad(t.Context(), service.Agent, service.LoadRequest{ID: id, Harness: Name, Home: s.home,
			Process: harness.LoadProcess{Pid: os.Getpid(), Host: os.Getpid(), Cwd: "/"}})
		if err == nil && i == 0 {
			err = svc.BindLoad(t.Context(), service.Agent, l, "codex:thr-01", "/", addr, addr)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for n := range 6 {
		for _, a := range agentRows(t, svc) {
			if a.Unbound || a.Background {
				t.Fatalf("status %d: %+v", n, a)
			}
		}
	}
}
