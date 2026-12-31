package service

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// A role with an entry per surface: the answer names the entry that the
// continuing session took, not the role's first.
func TestHandoffAnswerNamesTheCurrentEntry(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, newLinkFake())
	ctx := context.Background()
	for _, s := range []string{"a", "b"} {
		if _, err := register(t, svc, "conv:"+s, "w"+s); err != nil {
			t.Fatal(err)
		}
	}
	desktop, err := store.RegisterAgent(ctx, task.AgentRegistration{Harness: "conv", Surface: "desktop", NativeKey: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.CurrentAgent(ctx, "conv:b")
	if err != nil || b == nil {
		t.Fatal(b, err)
	}
	if ok, err := store.SetMadeIn(ctx, b.Handle, "desktop", "Desktop"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	got, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "a", To: b.Handle, Key: "k1"})
	if err != nil || got.Handle != desktop.Handle {
		t.Fatalf("answer = %+v %v, want handle %s", got, err, desktop.Handle)
	}
}

// An owner's handoff binds the new session to the old one's role: the
// handle, the name and the work follow, and the old session is refused.
func TestHandoffMovesTheRole(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, newLinkFake())
	ctx := context.Background()
	if _, err := register(t, svc, "conv:a", "wa"); err != nil {
		t.Fatal(err)
	}
	old, err := store.AgentsOf(ctx, "conv:a")
	if err != nil || len(old) != 1 {
		t.Fatal(old, err)
	}
	handle := old[0].Handle
	if err := store.SetAgentName(ctx, handle, "planner", "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := register(t, svc, "conv:b", "wb"); err != nil {
		t.Fatal(err)
	}
	newer, err := store.AgentsOf(ctx, "conv:b")
	if err != nil || len(newer) != 1 {
		t.Fatal(newer, err)
	}
	// The new session already carries the same name: a name never
	// resolves to it.
	if err := store.SetAgentName(ctx, newer[0].Handle, "planner", "user"); err != nil {
		t.Fatal(err)
	}
	in := HandoffRequest{From: "planner", To: newer[0].Handle, Key: "k1"}
	if _, err := svc.Handoff(ctx, Agent, in); CodeOf(err) != PermissionDenied {
		t.Fatal("the agent socket handed off", err)
	}
	// The old session still runs: the handoff moves its role's waiter.
	got, err := svc.Handoff(ctx, Owner, in)
	want := Handoff{Harness: "conv", From: "a", To: "b", Role: "conv:a", Handle: handle, Name: "planner", Key: "k1"}
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	if _, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "wa"}, 0); CodeOf(err) != Conflict {
		t.Fatal("the old session's poll was not superseded", err)
	}
	if role, err := svc.ResolveCaller(ctx, "conv:b"); err != nil || role != "conv:a" {
		t.Fatal(role, err)
	}
	if _, err := svc.ResolveCaller(ctx, "conv:a"); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "continued in session b") {
		t.Fatal(err)
	}
	// B's waiter is not found under its own key and registers under the role.
	if _, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:b", Waiter: "wb"}, 0); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if l, err := register(t, svc, "conv:b", "wb"); err != nil || l.Originator != "conv:a" || !l.Live {
		t.Fatal(l, err)
	}
	// The old session's view names its successor.
	view, err := svc.SessionView(ctx, Owner, SessionViewRequest{Sessions: []string{"a"}})
	if err != nil || len(view.Sessions) != 1 || view.Sessions[0].Binding != task.SessionRetired || view.Sessions[0].Successor != "b" {
		t.Fatal(view, err)
	}
	// The exact repeat, though the name and handle resolve otherwise now.
	if again, err := svc.Handoff(ctx, Owner, in); err != nil || again != want {
		t.Fatal(again, err)
	}
	if _, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "a", To: "b", Key: "k1"}); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "another handoff") {
		t.Fatal(err)
	}
	if _, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "a", To: "nobody", Key: "k2"}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if _, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "a", To: "b"}); CodeOf(err) != InvalidArgument {
		t.Fatal("a request without a key", err)
	}
}

// An exact repeat returns the recorded answer for every form of the refs.
func TestHandoffRepeatBeforeResolving(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ from, to string }{
		{"name", "handle"}, {"name", "native"}, {"handle", "native"}, {"native", "native"},
	} {
		t.Run(c.from+" to "+c.to, func(t *testing.T) {
			svc, store := openRoster(t, newLinkFake())
			ctx := context.Background()
			handles := map[string]string{}
			for _, id := range []string{"a", "b"} {
				if _, err := register(t, svc, "conv:"+id, "w"+id); err != nil {
					t.Fatal(err)
				}
				e, err := store.AgentsOf(ctx, "conv:"+id)
				if err != nil || len(e) != 1 {
					t.Fatal(e, err)
				}
				handles[id] = e[0].Handle
				if err := store.SetAgentName(ctx, e[0].Handle, "planner", "user"); err != nil {
					t.Fatal(err)
				}
			}
			in := HandoffRequest{From: map[string]string{"name": "planner", "handle": handles["a"], "native": "a"}[c.from], To: "b", Key: "k"}
			if c.to == "handle" {
				in.To = handles["b"]
			}
			first, err := svc.Handoff(ctx, Owner, in)
			if err != nil {
				t.Fatal(err)
			}
			if again, err := svc.Handoff(ctx, Owner, in); err != nil || again != first {
				t.Fatalf("first %+v, repeat %+v, %v", first, again, err)
			}
		})
	}
}

// A name is looked up over every session entry, not a roster page.
func TestHandoffNameChecksEveryEntry(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, newLinkFake())
	ctx := context.Background()
	add := func(id string, named bool) {
		t.Helper()
		if _, err := register(t, svc, "conv:"+id, "w"+id); err != nil {
			t.Fatal(err)
		}
		if named {
			e, err := store.AgentsOf(ctx, "conv:"+id)
			if err != nil || len(e) != 1 {
				t.Fatal(e, err)
			}
			if err := store.SetAgentName(ctx, e[0].Handle, "planner", "user"); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("old", true)
	for i := 0; i < task.MaxRoster; i++ {
		add(fmt.Sprintf("filler-%d", i), false)
	}
	add("newer", true)
	add("to", false)
	_, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "planner", To: "to", Key: "k"})
	if CodeOf(err) != Conflict || !strings.Contains(err.Error(), "More than one session") {
		t.Fatal(err)
	}
}

// Only a harness whose sessions bind to roles hands off.
func TestHandoffNeedsBindingHarness(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t, convFake{src: &convSource{}})
	ctx := context.Background()
	for _, s := range []string{"conv:a", "conv:b"} {
		if _, err := register(t, svc, s, "w"+s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "a", To: "b", Key: "k"}); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "cannot be handed off") {
		t.Fatal(err)
	}
}

// An exact repeat that commits while another waits between its key lookup
// and its resolution: the waiting one returns the recorded answer, though
// the refs no longer resolve (TO's handle is gone) or resolve both to TO
// (FROM's name and TO's native id).
func TestHandoffConcurrentExactRepeat(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"to handle", "name to native"} {
		t.Run(c, func(t *testing.T) {
			svc, store := openRoster(t, newLinkFake())
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			for _, id := range []string{"a", "b"} {
				if _, err := register(t, svc, "conv:"+id, "w"+id); err != nil {
					t.Fatal(err)
				}
			}
			a, err := store.AgentsOf(ctx, "conv:a")
			if err != nil || len(a) != 1 {
				t.Fatal(a, err)
			}
			b, err := store.AgentsOf(ctx, "conv:b")
			if err != nil || len(b) != 1 {
				t.Fatal(b, err)
			}
			in := HandoffRequest{From: "a", To: b[0].Handle, Key: "repeat"}
			if c == "name to native" {
				if err := store.SetAgentName(ctx, a[0].Handle, "planner", "user"); err != nil {
					t.Fatal(err)
				}
				in = HandoffRequest{From: "planner", To: "b", Key: "repeat"}
			}
			missed, resume := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			svc.afterHandoffKeyMiss = func() {
				if calls.Add(1) == 1 {
					close(missed)
					select {
					case <-resume:
					case <-ctx.Done():
					}
				}
			}
			type response struct {
				out Handoff
				err error
			}
			done := make(chan response, 1)
			go func() { out, err := svc.Handoff(ctx, Owner, in); done <- response{out, err} }()
			select {
			case <-missed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			first, err := svc.Handoff(ctx, Owner, in)
			close(resume)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-done:
				if got.err != nil || got.out != first {
					t.Fatalf("committed %+v, waiting repeat %+v, %v", first, got.out, got.err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

// A peer assignment handed to the old session is busy until its receipt
// settles, whichever comes first, the receipt or the handoff: a late
// receipt would bind the old session's turn under the role, and the new
// session's turn would end it. One not handed yet moves to the new session.
func TestHandoffBusyWithAHandedAssignment(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"receipt first", "handoff first", "not handed"} {
		t.Run(c, func(t *testing.T) {
			ctx := t.Context()
			svc, store := openRoster(t, newLinkFake())
			for _, id := range []string{"lead", "a", "b"} {
				if _, err := register(t, svc, "conv:"+id, "w"+id); err != nil {
					t.Fatal(err)
				}
			}
			a, err := store.AgentsOf(ctx, "conv:a")
			if err != nil || len(a) != 1 {
				t.Fatal(a, err)
			}
			work, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "conv:lead", To: a[0].Handle, Brief: "run the peer work"})
			if err != nil {
				t.Fatal(err)
			}
			in := HandoffRequest{From: "a", To: "b", Key: "busy"}
			if c == "not handed" {
				if _, err := svc.Handoff(ctx, Owner, in); err != nil {
					t.Fatal(err)
				}
				if _, err := register(t, svc, "conv:b", "wb"); err != nil {
					t.Fatal(err)
				}
				p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "wb"}, 0)
				if err != nil || len(p.Notices) != 1 || p.Notices[0].Kind != task.NoticeAssigned {
					t.Fatal("the new session does not get the assignment", p, err)
				}
				return
			}
			p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "wa"}, 0)
			if err != nil || len(p.Notices) != 1 || p.Notices[0].Kind != task.NoticeAssigned {
				t.Fatal(p, err)
			}
			running := true
			ack := AckRequest{Originator: "conv:a", Refs: []NoticeRef{{ID: p.Notices[0].ID, RouteVersion: p.Notices[0].RouteVersion, TurnID: "source-turn", TurnRunning: &running}}}
			if c == "receipt first" {
				if _, err := svc.Ack(ctx, Agent, ack); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := svc.Handoff(ctx, Owner, in); CodeOf(err) != Conflict || !strings.Contains(err.Error(), work.ID) {
				t.Fatal("handoff while an assignment is in the old session's hands", err)
			}
			if b, err := store.SessionRole(ctx, "conv:a"); err != nil || b.State != "" {
				t.Fatal(b, err)
			}
		})
	}
}

// pausedPoll starts a poll of conv:a by waiter and holds it after its
// waiter check, before it hands anything; resume lets it go on.
func pausedPoll(t *testing.T, ctx context.Context, svc *Service, waiter string) (resume func() (Poll, error)) {
	t.Helper()
	checked, release := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	svc.pollRead = func() {
		if once.CompareAndSwap(false, true) {
			close(checked)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}
	type response struct {
		poll Poll
		err  error
	}
	polled := make(chan response, 1)
	go func() {
		p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: waiter}, 0)
		polled <- response{p, err}
	}()
	select {
	case <-checked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return func() (Poll, error) {
		close(release)
		select {
		case got := <-polled:
			return got.poll, got.err
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return Poll{}, nil
	}
}

// A handoff that commits while the old session's poll is between its
// waiter check and its hand: the poll hands nothing and is superseded, and
// the assignment stays pending for the new session.
func TestHandoffFencesAnInFlightOldPoll(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, newLinkFake())
	// The budget bounds the poll's pause and the steps around it. It starts
	// after the store opens: the first open in the process builds the
	// migrated ledger template, about 10 s under -race at load.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"a", "b"} {
		if _, err := register(t, svc, "conv:"+id, "w"+id); err != nil {
			t.Fatal(err)
		}
	}
	a, err := store.AgentsOf(ctx, "conv:a")
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "lead", To: a[0].Handle, Brief: "run the peer work"}); err != nil {
		t.Fatal(err)
	}
	resume := pausedPoll(t, ctx, svc, "wa")
	if _, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "a", To: "b", Key: "inflight"}); err != nil {
		t.Fatal(err)
	}
	if p, err := resume(); CodeOf(err) != Conflict {
		t.Fatal("the old session's poll after the handoff", p, err)
	}
	svc.pollRead = nil
	if _, err := register(t, svc, "conv:b", "wb"); err != nil {
		t.Fatal(err)
	}
	p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "wb"}, 0)
	if err != nil || len(p.Notices) != 1 || p.Notices[0].Kind != task.NoticeAssigned {
		t.Fatal("the new session does not get the assignment", p, err)
	}
}

// A newer load of the same session registers while an older load's poll
// is between its waiter check and its hand: the older poll hands nothing
// and is superseded; the newer load gets the notice.
func TestPollFencesAReplacedWaiter(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, newLinkFake())
	// The budget bounds the poll's pause and the steps around it. It starts
	// after the store opens: the first open in the process builds the
	// migrated ledger template, about 10 s under -race at load.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := register(t, svc, "conv:a", "old"); err != nil {
		t.Fatal(err)
	}
	a, err := store.AgentsOf(ctx, "conv:a")
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "lead", To: a[0].Handle, Brief: "run the peer work"}); err != nil {
		t.Fatal(err)
	}
	resume := pausedPoll(t, ctx, svc, "old")
	if _, err := register(t, svc, "conv:a", "new"); err != nil {
		t.Fatal(err)
	}
	if p, err := resume(); CodeOf(err) != Conflict {
		t.Fatal("the replaced waiter's poll", p, err)
	}
	svc.pollRead = nil
	p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "new"}, 0)
	if err != nil || len(p.Notices) != 1 || p.Notices[0].Kind != task.NoticeAssigned {
		t.Fatal("the newer load does not get the notice", p, err)
	}
}

// An unknown delivery (a newer load could not prove the old load's
// receipt) can still take the old load's late receipt: the role is busy
// until the task ends, so no turn of the new session can settle it.
func TestHandoffBusyWithAnUnknownDelivery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, store := openRoster(t, newLinkFake())
	if _, err := register(t, svc, "conv:a", "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := register(t, svc, "conv:b", "wb"); err != nil {
		t.Fatal(err)
	}
	a, err := store.AgentsOf(ctx, "conv:a")
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	work, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "lead", To: a[0].Handle, Brief: "peer work"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "old"}, 0)
	if err != nil || len(p.Notices) != 1 || p.Notices[0].Kind != task.NoticeAssigned {
		t.Fatal(p, err)
	}
	n := p.Notices[0]
	if _, err := register(t, svc, "conv:a", "new"); err != nil {
		t.Fatal(err)
	}
	if p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "new"}, 0); err != nil || len(p.Notices) != 1 || p.Notices[0].ID != n.ID {
		t.Fatal(p, err)
	}
	if _, err := svc.PeerUnknown(ctx, Agent, PeerUnknownRequest{Originator: "conv:a", Waiter: "new", Notices: []string{n.ID}}); err != nil {
		t.Fatal(err)
	}
	if st, err := store.Get(ctx, work.ID); err != nil || st.State != task.InputRequired || st.Reason != task.ReasonOwnerResolution {
		t.Fatal(st, err)
	}
	_, err = svc.Handoff(ctx, Owner, HandoffRequest{From: "a", To: "b", Key: "unknown-delivery"})
	if CodeOf(err) != Conflict || !strings.Contains(err.Error(), work.ID) || !strings.Contains(err.Error(), "resolve it") {
		t.Fatal("handoff with an unknown delivery in the old session", err)
	}
	if b, err := store.SessionRole(ctx, "conv:a"); err != nil || b.State != "" {
		t.Fatal(b, err)
	}

	// It is the owner's need, and what the need names is what ends it: no host
	// can resolve it, the close of its context cancels it.
	need := func() (rows []StatusTask, page TaskWait) {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range st.OwnerNeeds() {
			rows = append(rows, *n.Task)
		}
		d, err := svc.Task(ctx, Owner, work.ID, TaskQuery{})
		if err != nil {
			t.Fatal(err)
		}
		// The session view of its originator lists it while it is open.
		e, page := SessionEntry{Role: "lead"}, d.Page.Waits[work.ID]
		if err := svc.fillSession(ctx, &e); err != nil {
			t.Fatal(err)
		}
		if (len(e.Tasks) == 1) != (page.For != "") || len(e.Tasks) == 1 && e.Tasks[0].Wait != page.For {
			t.Fatalf("session view %+v, page %+v", e.Tasks, page)
		}
		return rows, page
	}
	rows, page := need()
	if len(rows) != 1 || rows[0].TaskID != work.ID || rows[0].Close != work.ContextID || page.For != WaitOwner || page.Close != work.ContextID {
		t.Fatal(rows, page)
	}
	generation := int64(0)
	if _, err := svc.Resolve(ctx, Owner, work.ID, ResolveRequest{Generation: &generation, Reason: "stopped"}); CodeOf(err) != InvalidArgument {
		t.Fatal("a host resolved it", err)
	}
	if _, err := svc.Close(ctx, Owner, page.Close, OriginatorRequest{}); err != nil {
		t.Fatal(err)
	}
	if st, err := store.Get(ctx, work.ID); err != nil || st.State != task.Canceled || st.CancelBasis != task.BasisClosed {
		t.Fatal(st, err)
	}
	if rows, page := need(); len(rows) != 0 || page.For != "" {
		t.Fatal("still a need", rows, page)
	}
}
