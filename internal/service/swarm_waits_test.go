package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// The session view decides a member's approval with the status's own
// function on the evidence it can read without a write: with a live caller
// it cannot observe, the wait is unknown, before and after a status read
// (no kept answer); once delivery is held or the window has ended, it is
// the owner's at once, as the status says. A member approval past the
// first page of the approvals list is not in the status: unknown there;
// the session view reads it by task id and says unknown too.
func TestSwarmWaitsUseCurrentEvidence(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"expired", "held", "page"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			names := &sync.Map{}
			svc, s := openRoster(t, pullFake{names: names})
			ctx := context.Background()
			peers(t, svc, names, map[string]string{"lead": "lead"})
			report(t, svc, "lead", 1, `{"turnId":"t","running":false,"ended":"end_turn"}`)
			in := swarmRequest(t, "s1")
			in.Originator = "pull:lead"
			p := recordSwarm(t, s, in, nil)
			m := p.Swarm.Members[0]
			if mode == "page" {
				for i := range 100 {
					askApproval(t, s, delegate(t, svc, "pull:lead", fmt.Sprint(i)))
				}
			}
			id := askApproval(t, s, Task{ID: m.TaskID, ContextID: m.ContextID})
			view := func() string {
				t.Helper()
				v, err := svc.SessionView(ctx, Owner, SessionViewRequest{Sessions: []string{"lead"}})
				if err != nil {
					t.Fatal(err)
				}
				for _, tk := range v.Sessions[0].Tasks {
					if tk.TaskID == p.ID {
						return tk.Swarm.Members[0].Wait
					}
				}
				t.Fatal("no parent")
				return ""
			}
			status := func() Status {
				t.Helper()
				st, err := svc.Status(ctx, Owner, StatusRequest{})
				if err != nil {
					t.Fatal(err)
				}
				return st
			}
			wait := func(st Status) string {
				t.Helper()
				r, _ := statusSwarm(t, st)
				return r.Members[0].Wait
			}
			if mode == "page" {
				st := status()
				for _, a := range st.Approvals {
					if a.ID == id {
						t.Fatal("the member's approval is on the first page")
					}
				}
				if w := wait(st); w != WaitUnknown {
					t.Fatalf("status wait of the 101st approval = %q", w)
				}
				if w := view(); w != WaitUnknown {
					t.Fatalf("session wait of the 101st approval = %q", w)
				}
				return
			}
			if a, b, c := view(), wait(status()), view(); a != WaitUnknown || b != WaitCaller || c != WaitUnknown {
				t.Fatalf("live caller: session %q, status %q, session after %q", a, b, c)
			}
			if mode == "expired" {
				now := time.Now().Add(AgentWindow + time.Minute)
				svc.SetClock(func() time.Time { return now })
			} else {
				settings, err := svc.Settings(ctx, Owner)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, Originators: map[string]bool{"pull": false}}); err != nil {
					t.Fatal(err)
				}
			}
			if a, b := view(), wait(status()); a != WaitOwner || b != WaitOwner {
				t.Fatalf("session %q, status %q, want owner", a, b)
			}
		})
	}
}

// A member that turns uncertain during a status read: the roster's wait
// and the needs selection come from the same task rows, so the snapshot
// never shows an owner wait without its resolution task.
func TestSwarmWaitsFromTheSnapshotRows(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	p := recordSwarm(t, s, swarmRequest(t, "s1"), nil)
	m := p.Swarm.Members[0]
	ses := started(t, s, Task{ID: m.TaskID, ContextID: m.ContextID})
	var once sync.Once
	svc.SetClock(func() time.Time {
		once.Do(func() { ses.add(task.Observation{Kind: task.ObsRecovery, Verdict: task.PhaseUncertain}) })
		return time.Now()
	})
	read := func() (string, int) {
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		row, w := statusSwarm(t, st)
		n := 0
		for _, a := range w.Agents {
			for _, tk := range a.Tasks {
				if tk.Unresolved {
					n++
				}
			}
		}
		return row.Members[0].Wait, n
	}
	if wait, n := read(); (wait == WaitOwner) != (n == 1) {
		t.Fatalf("one snapshot: roster wait %q, resolution tasks %d", wait, n)
	}
	if wait, n := read(); wait != WaitOwner || n != 1 {
		t.Fatalf("next snapshot: roster wait %q, resolution tasks %d", wait, n)
	}
}

// Whom a task that reported waits for is one answer everywhere: Home
// (TaskWaits), the owner's needs (OwnerNeeds), its page and its caller's list.
// Its caller can still answer its form question. An approval that only the
// caller's liveness decides is unknown to the page and the list.
func TestReportedTaskWaitsForOneEverywhere(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"lead": "lead"})
	report(t, svc, "lead", 1, `{"turnId":"t","running":false,"ended":"end_turn"}`)
	form := &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?", OutsideTurn: true, Request: []byte(`{"requestedSchema":{"type":"object","properties":{"a":{"type":"string"}}}}`)}
	link := &task.ObservedQuestion{HostID: "q", Mode: "url", Message: "Visit", URL: "https://example.invalid/", OutsideTurn: true}
	once := &task.ObservedApproval{HostID: "a", Options: []byte(`[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`)}
	owners := 0
	for _, c := range []struct {
		name, home, read string // whom it waits for, on Home and in the two other reads
		reason           string
		escalate         bool
		obs              []task.Observation
	}{
		{"form", WaitCaller, WaitCaller, task.ReasonQuestion, false, []task.Observation{{Kind: task.ObsQuestion, Question: form}}},
		{"escalated", WaitOwner, WaitOwner, task.ReasonQuestion, true, []task.Observation{{Kind: task.ObsQuestion, Question: form}}},
		{"link", WaitOwner, WaitOwner, task.ReasonQuestion, false, []task.Observation{{Kind: task.ObsQuestion, Question: link}}},
		{"approval", WaitCaller, WaitUnknown, task.ReasonApproval, false, []task.Observation{{Kind: task.ObsApproval, Approval: once}}},
		{"uncertain", WaitOwner, WaitOwner, task.ReasonOwnerResolution, false, nil},
		{"none", "", "", "", false, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			tk := delegate(t, svc, "pull:lead", c.name)
			ses := started(t, s, tk)
			ses.add(c.obs...)
			open, err := s.MemberRequestsOf(ctx, []string{tk.ID})
			if err != nil {
				t.Fatal(err)
			}
			if c.escalate {
				if _, err := svc.Answer(ctx, Agent, open.Questions[0].ID, AnswerRequest{Originator: "pull:lead", Escalate: true, Reason: "the owner decides"}); err != nil {
					t.Fatal(err)
				}
			}
			ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}})
			if c.name == "uncertain" {
				ses.add(task.Observation{Kind: task.ObsRecovery, Verdict: task.PhaseUncertain})
			}
			st, err := svc.Status(ctx, Owner, StatusRequest{})
			if err != nil {
				t.Fatal(err)
			}
			needs := 0
			for _, n := range st.OwnerNeeds() {
				if n.TaskID() == tk.ID {
					needs++
				}
			}
			detail, err := svc.Task(ctx, Owner, tk.ID, TaskQuery{})
			if err != nil {
				t.Fatal(err)
			}
			list, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "pull:lead"})
			if err != nil {
				t.Fatal(err)
			}
			listed := ""
			for _, x := range list.Tasks {
				if x.ID == tk.ID {
					listed = x.Wait
				}
			}
			owner := c.home == WaitOwner
			home, page := st.TaskWaits()[tk.ID], detail.Page.Waits[tk.ID]
			if detail.State != task.Completed || home.For != c.home || home.Reason != c.reason || (needs == 1) != owner || page.For != c.read || page.Reason != c.reason || listed != c.read {
				t.Fatalf("%s: Home %+v, owner needs %d, page %+v, list %q", detail.State, home, needs, page, listed)
			}
			if c.name == "uncertain" {
				// The owner can settle it: Resolve takes the turn, not the
				// task's state, and the result stays.
				if _, err := s.Resolve(ctx, tk.ID, detail.Generation, "no process left", false); err != nil {
					t.Fatal(err)
				}
				ses.add(task.Observation{Kind: task.ObsResolved, Basis: "verified"})
				st, err := svc.Status(ctx, Owner, StatusRequest{})
				if err != nil || st.TaskWaits()[tk.ID].For != "" || len(st.OwnerNeeds()) != owners {
					t.Fatalf("resolved: %+v %v", st.TaskWaits()[tk.ID], err)
				}
			}
			owners += needs
			if c.name == "uncertain" {
				owners--
			}
			if c.name == "form" {
				got, err := svc.Answer(ctx, Agent, home.ID, AnswerRequest{Originator: "pull:lead", Content: []byte(`{"a":"x"}`), Reason: "brief"})
				if err != nil || got.Action != "accept" {
					t.Fatalf("its caller answers after the report: %+v %v", got, err)
				}
			}
		})
	}
}

// A member is the owner's in the status only when the needs selection of
// that status has an item for its task (OwnerNeeds, which attention.Needs
// reads): an escalated approval or a URL question past the first request
// page is unknown, not owner; a resolution whose executor leaves the
// roster is unknown. A caller's request on the page is caller.
func TestSwarmOwnerWaitHasItsNeed(t *testing.T) {
	t.Parallel()
	selected := func(st Status, id string) int {
		n := 0
		for _, x := range st.OwnerNeeds() {
			if x.TaskID() == id {
				n++
			}
		}
		return n
	}
	// One ledger holds each case: a task with 98 requests, then four members'
	// at the places 99 to 102, the page's last two and the first two past it.
	for _, question := range []bool{false, true} {
		t.Run(fmt.Sprintf("question=%t", question), func(t *testing.T) {
			t.Parallel()
			names := &sync.Map{}
			svc, s := openRoster(t, pullFake{names: names})
			ctx := context.Background()
			peers(t, svc, names, map[string]string{"lead": "lead"})
			report(t, svc, "lead", 1, `{"turnId":"t","running":false,"ended":"end_turn"}`)
			ask := func(tk Task, n int, owner bool) {
				obs := make([]task.Observation, n)
				for i := range obs {
					obs[i] = task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: fmt.Sprint(i), Options: []byte(`[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`)}}
					if question {
						obs[i] = task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: fmt.Sprint(i), Mode: "form", Message: "Which?"}}
						if owner {
							obs[i].Question.Mode, obs[i].Question.URL = "url", "https://example.invalid/"
						}
					}
				}
				started(t, s, tk).add(obs...)
				if owner && !question {
					w, err := s.MemberRequestsOf(ctx, []string{tk.ID})
					if err != nil || len(w.Approvals) != 1 {
						t.Fatal(w, err)
					}
					if _, err := svc.Decide(ctx, Agent, w.Approvals[0].ID, DecideRequest{Originator: "pull:lead", Escalate: true, Reason: "the owner decides"}); err != nil {
						t.Fatal(err)
					}
				}
			}
			ask(delegate(t, svc, "pull:lead", "callers"), 98, false)
			in := swarmRequest(t, "s1")
			in.Originator = "pull:lead"
			in.Members.Members[1].Count = Of(3)
			p := recordSwarm(t, s, in, nil)
			for i, owner := range []bool{true, false, true, false} {
				m := p.Swarm.Members[i]
				ask(Task{ID: m.TaskID, ContextID: m.ContextID}, 1, owner)
			}
			st, err := svc.Status(ctx, Owner, StatusRequest{})
			if err != nil {
				t.Fatal(err)
			}
			row, _ := statusSwarm(t, st)
			for i, want := range []string{WaitOwner, WaitCaller, WaitUnknown, WaitUnknown} {
				got, n := row.Members[i].Wait, selected(st, p.Swarm.Members[i].TaskID)
				if got != want || (got == WaitOwner) != (n == 1) {
					t.Errorf("request %d: wait %q (want %q), selected %d", 99+i, got, want, n)
				}
			}
			if row.Needs != 1 {
				t.Errorf("row needs %d", row.Needs)
			}
		})
	}
	t.Run("roster", func(t *testing.T) {
		t.Parallel()
		svc, s := open(t)
		ctx := context.Background()
		p := recordSwarm(t, s, swarmRequest(t, "s1"), nil)
		m := p.Swarm.Members[0]
		started(t, s, Task{ID: m.TaskID, ContextID: m.ContextID}).add(task.Observation{Kind: task.ObsRecovery, Verdict: task.PhaseUncertain})
		read := func() (string, int) {
			st, err := svc.Status(ctx, Owner, StatusRequest{})
			if err != nil {
				t.Fatal(err)
			}
			row, _ := statusSwarm(t, st)
			return row.Members[0].Wait, selected(st, m.TaskID)
		}
		if w, n := read(); w != WaitOwner || n != 1 {
			t.Fatalf("before the cut: wait %q, selected %d", w, n)
		}
		for i := range task.MaxRoster - 2 {
			if _, err := s.RegisterAgent(ctx, task.AgentRegistration{Harness: "stub", NativeKey: fmt.Sprint(i)}); err != nil {
				t.Fatal(err)
			}
		}
		if w, n := read(); w != WaitUnknown || n != 0 {
			t.Fatalf("after the cut: wait %q, selected %d", w, n)
		}
	})
}

// The federation view keeps a swarm row with its member's executor and
// counts each cut row.
func TestSwarmRowsFitTheFederationView(t *testing.T) {
	t.Parallel()
	st := manyWorktreeTasks(t, oneWorktreeTask(t), 500)
	svc, _ := open(t)
	for i := range st.Repositories[0].Workspaces {
		w := &st.Repositories[0].Workspaces[i]
		a := w.Agents[0]
		w.Swarms = []StatusSwarm{{TaskID: fmt.Sprint(i), Title: strings.Repeat("长<&", 50), SwarmRoster: SwarmRoster{Members: []SwarmMember{{Handle: a.Handle, Name: "成员"}}}}}
	}
	v, err := svc.machineView(st)
	if err != nil || len(v.Status) > viewBytes {
		t.Fatal(err, len(v.Status))
	}
	var got Status
	if err = json.Unmarshal(v.Status, &got); err != nil {
		t.Fatal(err)
	}
	checkCounts(t, st, got)
	for _, w := range got.Repositories[0].Workspaces {
		if len(w.Swarms) != 1 || w.Swarms[0].Members[0].Handle != w.Agents[0].Handle {
			t.Fatal(w)
		}
	}
	if got.NotShown.Swarms+len(got.Repositories[0].Workspaces) != 500 {
		t.Fatal(got.NotShown)
	}
}

// Done today ends at the next local midnight.
func TestStatusDoneTodayEndsAtMidnight(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "me", "done")
	ses := started(t, s, tk)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "ok"}}, task.Observation{Kind: task.ObsTurnEnd})
	if _, err := svc.Accept(ctx, Agent, tk.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(time.Local)
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.Local)
	for _, d := range []time.Duration{-1, 0} {
		svc.SetClock(func() time.Time { return next.Add(d).UTC() })
		want := 0
		if d < 0 {
			want = 1
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil || st.DoneToday != want {
			t.Fatalf("%v: %d, want %d, %v", next.Add(d), st.DoneToday, want, err)
		}
	}
}

// A member whose executor is missing has no executor facts, whatever its
// state; a failed read of the session's rosters fails.
func TestSwarmRosterWithoutEvidence(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"", "garbled", task.Working} {
		v := &task.SwarmView{SwarmFacts: task.SwarmFacts{Members: []task.Member{{Name: "lead", Finalizer: true, Handle: "missing", State: state, TaskID: "t"}}}}
		r := swarmRoster(v, nil, func(*SwarmMember) {})
		if r.Report || r.Ending || r.Working != 0 || r.Members[0].Status != "" || r.Members[0].Step != "" {
			t.Fatal(r)
		}
	}
	svc, s := open(t)
	p := recordSwarm(t, s, swarmRequest(t, "s"), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := svc.sessionWaits(ctx, []SessionTask{{TaskID: p.ID}}); err == nil {
		t.Fatal("a failed read returned success")
	}
}
