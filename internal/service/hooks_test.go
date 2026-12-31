package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// hookFake is an attached plugin of the originator the hooks call for.
type hookFake struct{}

func (hookFake) Name() string                       { return "hooked" }
func (hookFake) Kind() harness.Kind                 { return harness.Pull }
func (hookFake) CheckAddress(json.RawMessage) error { return nil }

func TestHookHandsTheDigestOnce(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, hookFake{})
	ctx := context.Background()
	me := "hooked:s1"
	if _, err := svc.Hook(ctx, Agent, HookRequest{Originator: me, Event: "PreToolUse"}); err == nil {
		t.Fatal("an unknown event was served")
	}
	if out, err := svc.Hook(ctx, Agent, HookRequest{Originator: me, Event: harness.HookStop, TurnID: "t0"}); err != nil || out.Digest != "" {
		t.Fatalf("nothing pending: %+v, %v", out, err)
	}
	pendingApproval(t, svc, store, me)
	out, err := svc.Hook(ctx, Agent, HookRequest{Originator: me, Event: harness.HookPromptSubmit, TurnID: "t1"})
	if err != nil || out.Digest == "" || out.Text == "" {
		t.Fatalf("hand = %+v, %v", out, err)
	}
	if again, err := svc.Hook(ctx, Agent, HookRequest{Originator: me, Event: harness.HookStop, TurnID: "t1"}); err != nil || again.Digest != "" {
		t.Fatalf("second hand = %+v, %v", again, err)
	}
}

// pendingApproval delegates a task from me and puts an approval request of
// its executor in the ledger: one pending notice for me.
func pendingApproval(t *testing.T, svc *Service, store *task.Store, me string) string {
	t.Helper()
	ctx := context.Background()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Profile: fixtureProfile.Name, Cwd: t.TempDir(), Brief: "b", Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}})
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	return tk.ID
}

func TestPostToolUsePointsUntilPulled(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, hookFake{})
	ctx := context.Background()
	me := "hooked:s1"
	point := func() string {
		t.Helper()
		out, err := svc.Hook(ctx, Agent, HookRequest{Originator: me, Event: harness.HookPostToolUse, TurnID: "t1"})
		if err != nil || out.Digest != "" {
			t.Fatalf("PostToolUse = %+v, %v", out, err)
		}
		return out.Text
	}
	if got := point(); got != "" {
		t.Fatalf("nothing pending: %q", got)
	}
	first := pendingApproval(t, svc, store, me)
	const one = "Read 1 pending Cuejack notice now with the notices tool: it can change your current work."
	for range 2 {
		if got := point(); got != one || strings.Contains(got, first) {
			t.Fatalf("pointer = %q", got)
		}
	}
	second := pendingApproval(t, svc, store, me)
	if got := point(); !strings.HasPrefix(got, "Read 2 pending Cuejack notices now") || strings.Contains(got, second) {
		t.Fatalf("pointer to the grown set = %q", got)
	}
	// The pull the pointer names delivers both: the pointer stops, and a
	// turn's end hands nothing again; the pull lists them until the ack.
	read, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: me})
	if err != nil || len(read.Notices) != 2 {
		t.Fatalf("pull = %+v, %v", read, err)
	}
	if got := point(); got != "" {
		t.Fatalf("a pulled set was pointed at: %q", got)
	}
	if out, err := svc.Hook(ctx, Agent, HookRequest{Originator: me, Event: harness.HookStop, TurnID: "t1"}); err != nil || out.Text != "" {
		t.Fatalf("Stop handed pulled notices again: %+v, %v", out, err)
	}
	ids := []string{read.Notices[0].ID, read.Notices[1].ID}
	if after, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: me, Ack: ids}); err != nil || len(after.Notices) != 0 {
		t.Fatalf("after the ack = %+v, %v", after, err)
	}
	pendingApproval(t, svc, store, me)
	if got := point(); got != one {
		t.Fatalf("pointer to a new notice = %q", got)
	}
}

// withdrawFake is a Withdrawer whose withdrawal blocks until released.
type withdrawFake struct {
	called  chan harness.Target
	release chan struct{}
}

func (withdrawFake) Name() string                       { return "bell" }
func (withdrawFake) Kind() harness.Kind                 { return harness.Pull }
func (withdrawFake) CheckAddress(json.RawMessage) error { return nil }
func (w withdrawFake) Withdraw(ctx context.Context, t harness.Target) error {
	w.called <- t
	select {
	case <-w.release:
	case <-ctx.Done():
	}
	return nil
}

func TestHookAnswerDoesNotWaitForTheWithdrawal(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	fake := withdrawFake{called: make(chan harness.Target, 4), release: make(chan struct{})}
	defer close(fake.release)
	svc, store := openRoster(t, fake)
	ctx := context.Background()
	me := "bell:s1"
	if _, err := store.RegisterOriginator(ctx, me, json.RawMessage(`{"home":"/h"}`)); err != nil {
		t.Fatal(err)
	}
	if out, err := svc.Hook(ctx, Agent, HookRequest{Originator: me, Event: harness.HookStop, TurnID: "t0"}); err != nil || out.Digest != "" {
		t.Fatalf("nothing pending: %+v, %v", out, err)
	}
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Profile: fixtureProfile.Name, Cwd: t.TempDir(), Brief: "b", Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}})
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	out, err := svc.Hook(ctx, Agent, HookRequest{Originator: me, Event: harness.HookStop, TurnID: "t1"})
	if err != nil || out.Digest == "" || time.Since(start) > 2*time.Second {
		t.Fatalf("hand = %+v, %v after %v", out, err, time.Since(start))
	}
	select {
	case tg := <-fake.called:
		if tg.Originator != me || tg.Native != "s1" || string(tg.Address) != `{"home":"/h"}` {
			t.Fatalf("withdraw target = %+v", tg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no withdrawal after the handoff")
	}
	select {
	case tg := <-fake.called:
		t.Fatalf("a second withdrawal: %+v", tg)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestWithdrawalsCoalesce(t *testing.T) {
	t.Parallel()
	fake := withdrawFake{called: make(chan harness.Target, 64), release: make(chan struct{})}
	svc, store := openRoster(t, fake)
	me := "bell:s1"
	if _, err := store.RegisterOriginator(context.Background(), me, json.RawMessage(`{"home":"/h"}`)); err != nil {
		t.Fatal(err)
	}
	svc.withdraw(t.Context(), me)
	select {
	case <-fake.called:
	case <-time.After(5 * time.Second):
		t.Fatal("no withdrawal")
	}
	for range 50 {
		svc.withdraw(t.Context(), me)
	}
	fake.release <- struct{}{} // the first ends; the one asked for meanwhile starts
	select {
	case <-fake.called:
	case <-time.After(5 * time.Second):
		t.Fatal("no withdrawal after the burst")
	}
	fake.release <- struct{}{}
	select {
	case tg := <-fake.called:
		t.Fatalf("a third withdrawal: %+v", tg)
	case <-time.After(200 * time.Millisecond):
	}
	testenv.Eventually(t, "no withdrawal marked running", 10*time.Second, func() bool {
		svc.withdrawMu.Lock()
		defer svc.withdrawMu.Unlock()
		return len(svc.withdrawals) == 0
	})
}

func TestAckWithNothingLeftWithdrawsTheWake(t *testing.T) {
	t.Parallel()
	fake := withdrawFake{called: make(chan harness.Target, 4), release: make(chan struct{})}
	close(fake.release)
	svc, store := openRoster(t, fake)
	ctx := context.Background()
	me := "bell:s1"
	if _, err := store.RegisterOriginator(ctx, me, json.RawMessage(`{"home":"/h"}`)); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Profile: fixtureProfile.Name, Cwd: t.TempDir(), Brief: "b", Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}})
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	// A withdrawal is waited for with a failure stop; its absence is
	// looked for over 300 ms.
	withdrawn := func(want bool) {
		t.Helper()
		bound := 300 * time.Millisecond
		if want {
			bound = 10 * time.Second
		}
		select {
		case <-fake.called:
			if !want {
				t.Fatal("a withdrawal while a notice is unsent")
			}
		case <-time.After(bound):
			if want {
				t.Fatal("no withdrawal after the last ack")
			}
		}
	}
	// The read delivers the only notice: nothing is left for a wake.
	first, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: me})
	if err != nil || len(first.Notices) != 1 {
		t.Fatalf("notices = %+v, %v", first, err)
	}
	withdrawn(true)
	// A second notice arrives before the ack of the first: that ack leaves
	// it undelivered.
	if err := store.Import(ctx, c.SessionID, 2, 3, []task.Observation{{Kind: task.ObsApproval, Turn: 1,
		Approval: &task.ObservedApproval{HostID: "apr_2", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: me, IDs: []string{first.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}
	withdrawn(false)
	second, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: me})
	if err != nil || len(second.Notices) != 1 {
		t.Fatalf("notices after the first ack = %+v, %v", second, err)
	}
	withdrawn(true)
}

// Reading the last pending report with task withdraws the wake, as the
// notices read does; with another one unsent the wake stays.
func TestReportReadWithdrawsTheWake(t *testing.T) {
	t.Parallel()
	fake := withdrawFake{called: make(chan harness.Target, 4), release: make(chan struct{})}
	close(fake.release)
	svc, store := openRoster(t, fake)
	ctx := t.Context()
	me := "bell:s1"
	if _, err := store.RegisterOriginator(ctx, me, json.RawMessage(`{"home":"/h"}`)); err != nil {
		t.Fatal(err)
	}
	read := func(id string) {
		t.Helper()
		d, err := svc.Task(ctx, Agent, id, TaskQuery{Originator: me})
		if err != nil || d.Report == nil {
			t.Fatal(d.Report, err)
		}
		if err := svc.ReportRead(ctx, Agent, me, id, *d.Report); err != nil {
			t.Fatal(err)
		}
	}
	first, second := delegate(t, svc, me, "one"), delegate(t, svc, me, "two")
	finish(t, store, first, "succeeded")
	finish(t, store, second, "succeeded")
	read(first.ID)
	select {
	case <-fake.called:
		t.Fatal("a withdrawal while a notice is unsent")
	case <-time.After(300 * time.Millisecond):
	}
	read(second.ID)
	select {
	case <-fake.called:
	case <-time.After(10 * time.Second):
		t.Fatal("no withdrawal after the last report was read")
	}
}

// Every local acceptance entry point, with retries and partial batch
// errors, and a blocked plugin.
func TestAcceptanceWithdrawsSettledWake(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"single", "single-repeat", "batch", "batch-repeat", "owner-batch", "continue", "reference", "owner"} {
		t.Run(path, func(t *testing.T) {
			fake := withdrawFake{called: make(chan harness.Target, 8), release: make(chan struct{})}
			defer close(fake.release)
			svc, store := openRoster(t, fake)
			ctx := t.Context()
			me := "bell:s1"
			if _, err := store.RegisterOriginator(ctx, me, json.RawMessage(`{"home":"/h"}`)); err != nil {
				t.Fatal(err)
			}
			tk := delegate(t, svc, me, "worker")
			finish(t, store, tk, "succeeded")
			if strings.HasSuffix(path, "-repeat") {
				if _, _, err := store.Accept(ctx, me, tk.ID); err != nil {
					t.Fatal(err)
				}
			}
			call := func() error {
				switch path {
				case "single", "single-repeat", "owner":
					role, who := Agent, me
					if path == "owner" {
						role, who = Owner, ""
					}
					_, err := svc.Accept(ctx, role, tk.ID, OriginatorRequest{Originator: who})
					return err
				case "batch", "batch-repeat", "owner-batch":
					role, who := Agent, me
					if path == "owner-batch" {
						role, who = Owner, ""
					}
					got, err := svc.AcceptTasks(ctx, role, AcceptRequest{Originator: who, TaskIDs: []string{"missing", tk.ID, tk.ID}, Close: true})
					want := Accepted
					if path == "batch-repeat" {
						want = AlreadyAccepted
					}
					if err == nil && (len(got.Tasks) != 3 || got.Tasks[0].Error == nil || got.Tasks[1].Outcome != want || got.Tasks[2].Outcome != AlreadyAccepted) {
						t.Fatalf("batch = %+v", got)
					}
					return err
				default:
					in := DelegateRequest{Originator: me, Key: "next", Brief: "next"}
					if path == "continue" {
						in.ContextID = tk.ContextID
					} else {
						in.Profile, in.Cwd, in.Worktree, in.ReferenceTaskIDs = fixtureProfile.Name, t.TempDir(), new(bool), []string{tk.ID}
					}
					next, err := svc.Delegate(ctx, Agent, in)
					if err == nil && (len(next.Accepted) != 1 || next.Accepted[0] != tk.ID) {
						t.Fatalf("accepted = %v", next.Accepted)
					}
					if err == nil {
						again, e := svc.Delegate(ctx, Agent, in)
						if e != nil || again.ID != next.ID {
							t.Fatalf("repeat: %+v %v", again, e)
						}
					}
					return err
				}
			}
			returned := make(chan error, 1)
			go func() { returned <- call() }()
			select {
			case err := <-returned:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("acceptance waited for withdrawal")
			}
			select {
			case tg := <-fake.called:
				if tg.Originator != me || tg.Native != "s1" {
					t.Fatalf("target = %+v", tg)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("settled acceptance did not withdraw")
			}
			if acceptedAt(t, store, tk.ID) == "" {
				t.Fatal("acceptance was not durable")
			}
			ns, err := store.Notices(ctx, me, nil)
			if err != nil || len(ns) != 0 {
				t.Fatalf("settled notices: %+v %v", ns, err)
			}
			if path == "single" || path == "owner" {
				if err := call(); err != nil {
					t.Fatal("repeat:", err)
				}
			}
		})
	}
}

func TestAcceptanceKeepsPendingWake(t *testing.T) {
	t.Parallel()
	fake := withdrawFake{called: make(chan harness.Target, 8), release: make(chan struct{})}
	defer close(fake.release)
	svc, store := openRoster(t, fake)
	ctx := t.Context()
	me := "bell:s1"
	if _, err := store.RegisterOriginator(ctx, me, json.RawMessage(`{"home":"/h"}`)); err != nil {
		t.Fatal(err)
	}
	first, second := delegate(t, svc, me, "first"), delegate(t, svc, me, "second")
	finish(t, store, first, "succeeded")
	finish(t, store, second, "succeeded")
	if _, err := svc.Accept(ctx, Agent, first.ID, OriginatorRequest{Originator: "bell:other"}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, ContextID: first.ContextID, Brief: "refused", ReferenceTaskIDs: []string{"missing"}}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if acceptedAt(t, store, first.ID) != "" {
		t.Fatal("refused call accepted work")
	}
	got, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: me, TaskIDs: []string{first.ID, "missing"}})
	if err != nil || got.Tasks[0].Outcome != Accepted || got.Tasks[1].Error == nil {
		t.Fatalf("partial: %+v %v", got, err)
	}
	select {
	case <-fake.called:
		t.Fatal("pending notice lost its wake")
	case <-time.After(100 * time.Millisecond):
	}
	if acceptedAt(t, store, second.ID) != "" {
		t.Fatal("unaccepted report changed")
	}
	// Only the repeated acceptance is successful; the other id still fails.
	got, err = svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: me, TaskIDs: []string{"missing", second.ID}})
	if err != nil || got.Tasks[1].Outcome != Accepted {
		t.Fatalf("last: %+v %v", got, err)
	}
	select {
	case <-fake.called:
	case <-time.After(5 * time.Second):
		t.Fatal("last acceptance did not withdraw")
	}
}

// A peer delegation uses the same follow-up acceptance transaction and
// cleanup as an executor delegation.
type withdrawingPull struct {
	pullFake
	wake withdrawFake
}

func (p withdrawingPull) Withdraw(ctx context.Context, target harness.Target) error {
	return p.wake.Withdraw(ctx, target)
}

func TestPeerFollowUpWithdrawsSettledWake(t *testing.T) {
	t.Parallel()
	for _, continued := range []bool{false, true} {
		t.Run(fmt.Sprint(continued), func(t *testing.T) {
			fake := withdrawFake{called: make(chan harness.Target, 8), release: make(chan struct{})}
			defer close(fake.release)
			names := &sync.Map{}
			svc, store := openRoster(t, withdrawingPull{pullFake: pullFake{names: names}, wake: fake})
			ctx := t.Context()
			h := peers(t, svc, names, map[string]string{"lead": "lead", "worker": "worker"})
			me := "pull:lead"
			if _, err := store.RegisterOriginator(ctx, me, json.RawMessage(`{"home":"/h"}`)); err != nil {
				t.Fatal(err)
			}
			first, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, To: h["worker"], Brief: "first"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Report(ctx, Agent, PeerReportRequest{Originator: "pull:worker", TaskID: first.ID, AttemptID: first.AttemptID, Outcome: "succeeded", Summary: "done"}); err != nil {
				t.Fatal(err)
			}
			in := DelegateRequest{Originator: me, Brief: "next"}
			if continued {
				in.ContextID = first.ContextID
			} else {
				in.To, in.ReferenceTaskIDs = h["worker"], []string{first.ID}
			}
			next, err := svc.Delegate(ctx, Agent, in)
			if err != nil || len(next.Accepted) != 1 || next.Accepted[0] != first.ID {
				t.Fatalf("follow-up = %+v %v", next, err)
			}
			select {
			case target := <-fake.called:
				if target.Originator != me {
					t.Fatalf("withdraw target = %+v", target)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("peer acceptance did not withdraw")
			}
		})
	}
}
