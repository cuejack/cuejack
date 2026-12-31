package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

func TestStatusNodeCarriesTheTaskNameProvenance(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	node := func(name, source string, titled bool) StatusAgent {
		return svc.statusAgent(task.Agent{Handle: "claude-impl-000048", Kind: task.KindExecutor, Name: task.RecordedName{Name: name, Source: source}, TaskTitled: titled},
			harness.Observation{Status: task.StatusWorking}, nil)
	}
	for _, c := range []struct {
		name, source string
		recorded     bool
		want         bool
	}{
		{"Login page", task.NameTask, true, true},
		{"PRIVATE first line of the brief", task.NameTask, false, false},
		{"Owner name", task.NameOwner, true, false},
		{"Human title", task.NameUser, true, false},
		{"", "", true, false},
	} {
		n := node(c.name, c.source, c.recorded)
		if n.TaskTitled != c.want || n.Name != c.name || n.Source != c.source {
			t.Fatalf("%q (%s, recorded %v): node %+v", c.name, c.source, c.recorded, n.RecordedName)
		}
		raw, err := json.Marshal(n)
		if err != nil || strings.Contains(string(raw), `"taskTitled":true`) != c.want {
			t.Fatalf("%q: wire %s %v", c.name, raw, err)
		}
	}
}

// An approval in the status says whether no agent can decide it (the
// ledger's fact) and whether the agent that answers it, its task's
// originator, is live: a loaded session of that role that is idle,
// working or waiting on its user. A session without a report (no
// trusted state) and an originator without a session row are not live.
func TestStatusApprovalKeepsTheDetailsLines(t *testing.T) {
	t.Parallel()
	a := statusApproval(task.Approval{ToolCall: []byte(`{"title":"Run\ncommand","detail":"command: ls\ncwd: /w"}`), Options: []byte(`[]`)}, "")
	if a.Detail != "command: ls\ncwd: /w" || a.Summary != "Run …" {
		t.Fatalf("%+v", a)
	}
}

func TestStatusApprovalOwnerOnlyAndAgentAnswers(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"lead": "lead", "quiet": "quiet"})
	report(t, svc, "lead", 1, `{"turnId":"turn-1","running":false,"ended":"end_turn"}`)
	live := askApproval(t, store, delegate(t, svc, "pull:lead", "live"))
	quiet := askApproval(t, store, delegate(t, svc, "pull:quiet", "quiet"))
	unknown := askApproval(t, store, delegate(t, svc, "pull:nobody", "nobody"))
	escalated := askApproval(t, store, delegate(t, svc, "pull:lead", "escalated"))
	if _, err := svc.Decide(ctx, Agent, escalated, DecideRequest{Originator: "pull:lead", Escalate: true, Reason: "the owner keeps this rule"}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	type facts struct{ ownerOnly, live bool }
	got := map[string]facts{}
	for _, a := range st.Approvals {
		got[a.ID] = facts{a.OwnerOnly, a.AgentAnswers}
	}
	// askApproval offers allow_once and reject_once beside persistent
	// choices: an agent can answer it either way once.
	want := map[string]facts{live: {false, true}, quiet: {false, false}, unknown: {false, false}, escalated: {true, true}}
	if len(got) != len(want) {
		t.Fatalf("approvals %v, want %v", got, want)
	}
	for id, w := range want {
		if got[id] != w {
			t.Fatalf("%s: %+v, want %+v (all %v)", id, got[id], w, got)
		}
	}
}

// An approval that is answered leaves the status's approvals and stands among
// those that ended, with its answer, so a reader of two statuses knows how it
// ended. A status cut to fit has none.
func TestStatusSaysHowAnApprovalEnded(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	tk := delegate(t, svc, "pull:lead", "k")
	id := askApproval(t, store, tk)
	if _, err := svc.Decide(ctx, Owner, id, DecideRequest{Option: "never", Reason: "no"}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []StatusEndedApproval{{ID: id, TaskID: tk.ID, DigestRequest: DigestRequest{Choice: RequestRejected, By: "owner"}, Tool: "execute"}}; len(st.Approvals) != 0 || !slices.Equal(st.EndedApprovals, want) {
		t.Fatalf("waits %+v, ended %+v", st.Approvals, st.EndedApprovals)
	}
	without := st
	without.EndedApprovals = nil
	if mustRevision(t, st) != mustRevision(t, without) {
		t.Error("an ended approval moves the revision")
	}
	FitStatus(&st, func(s Status) int { return 10 + len(s.Repositories) }, 9)
	if st.EndedApprovals != nil || st.Complete {
		t.Error("a cut status claims ended approvals")
	}
}

// Whom an approval waits for is who holds its task now, and who decided it is
// the recorded decider, also after another agent has taken the task; an agent
// without a row in the status has no name there.
func TestStatusNamesTheHolderAndTheDecider(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	handles := peers(t, svc, names, map[string]string{"alpha": "alpha", "bravo": "bravo", "last": "last"})
	for n := range handles {
		report(t, svc, n, 1, `{"turnId":"turn-1","running":false,"ended":"end_turn"}`)
	}
	tk := delegate(t, svc, "pull:alpha", "k")
	id := askApproval(t, store, tk)
	claim := func(native string) {
		t.Helper()
		if c, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "pull:" + native, TaskIDs: []string{tk.ID}}); err != nil || len(c.Claimed) != 1 {
			t.Fatal(c, err)
		}
	}
	holder := func(want string) {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil || len(st.Approvals) != 1 || st.Approvals[0].Caller != want {
			t.Fatalf("%+v %v, want it to wait for %q", st.Approvals, err, want)
		}
	}
	holder(handles["alpha"])
	claim("nobody")
	holder("")
	claim("bravo")
	holder(handles["bravo"])
	if _, err := svc.Decide(ctx, Agent, id, DecideRequest{Originator: "pull:bravo", Option: "allow", Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	claim("last")
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	want := []StatusEndedApproval{{ID: id, TaskID: tk.ID, DigestRequest: DigestRequest{Choice: RequestAllowedOnce, By: "agent"}, Tool: "execute", Caller: handles["last"], Decider: handles["bravo"]}}
	if !slices.Equal(st.EndedApprovals, want) || handles["bravo"] == "" || handles["last"] == handles["bravo"] {
		t.Errorf("%+v, want %+v", st.EndedApprovals, want)
	}
}

// agentAnswers reads the one approval of a status and its AgentAnswers.
func agentAnswers(t *testing.T, svc *Service, in StatusRequest) (bool, Status) {
	t.Helper()
	st, err := svc.Status(context.Background(), Owner, in)
	if err != nil || len(st.Approvals) != 1 {
		t.Fatalf("%v: %+v", err, st.Approvals)
	}
	return st.Approvals[0].AgentAnswers, st
}

// A live originator that took the approval's notice, ended its turn
// without an answer and keeps polling has AgentWindow from the request's
// creation; then the request is the owner's. The end changes
// the status by itself: a long poll on the unchanged ledger returns it.
func TestApprovalAgentWindowEnds(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"lead": "lead"})
	report(t, svc, "lead", 1, `{"turnId":"t1","running":true}`)
	id := askApproval(t, store, delegate(t, svc, "pull:lead", "ack"))
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:lead"})
	if err != nil || len(n.Notices) != 1 || n.Notices[0].ApprovalID != id {
		t.Fatal(n, err)
	}
	if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: "pull:lead", IDs: []string{n.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}
	report(t, svc, "lead", 2, `{"turnId":"t1","running":false,"ended":"end_turn"}`)
	if p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0); err != nil || len(p.Notices) != 0 || p.Held != "" {
		t.Fatal(p, err)
	}
	_, now := agentAnswers(t, svc, StatusRequest{})
	created, err := time.Parse(time.RFC3339Nano, now.Approvals[0].CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetClock(func() time.Time { return created.Add(AgentWindow - time.Second) })
	live, st := agentAnswers(t, svc, StatusRequest{})
	if !live {
		t.Fatal("the live agent's window has not ended")
	}
	svc.SetClock(func() time.Time { return created.Add(AgentWindow + time.Second) })
	if live, next := agentAnswers(t, svc, StatusRequest{Since: st.Revision, Wait: time.Second}); live || next.Revision == st.Revision {
		t.Fatalf("after the window: agentAnswers=%v, revision moved=%v", live, next.Revision != st.Revision)
	}
}

// A live originator whose delivery is held (its plugin's delivery
// off) gets no notice: it cannot answer.
func TestApprovalHeldDeliveryIsNoAgent(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"lead": "lead"})
	report(t, svc, "lead", 1, `{"turnId":"t","running":false,"ended":"end_turn"}`)
	askApproval(t, store, delegate(t, svc, "pull:lead", "live"))
	if live, _ := agentAnswers(t, svc, StatusRequest{}); !live {
		t.Fatal("the live agent does not answer before the hold")
	}
	settings, err := svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, Originators: map[string]bool{"pull": false}}); err != nil {
		t.Fatal(err)
	}
	p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0)
	if err != nil || p.Held == "" {
		t.Fatal(p, err)
	}
	if live, _ := agentAnswers(t, svc, StatusRequest{}); live {
		t.Fatal("a held originator still answers")
	}
}

// A released session with its own open prompt is waiting on its user on
// its row, but its trusted observation is not live: it cannot answer.
func TestApprovalReleasedSessionWithPromptIsNoAgent(t *testing.T) {
	t.Parallel()
	for _, prompt := range []bool{false, true} {
		svc, h := promptSession(t)
		ctx := context.Background()
		askApproval(t, svc.store, delegate(t, svc, "conv:s1", "live"))
		if prompt {
			if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt("p1")}); err != nil {
				t.Fatal(err)
			}
		}
		if ok, err := svc.ReleaseWaiter(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "w1"}); err != nil || !ok["released"] {
			t.Fatal(ok, err)
		}
		a, st := statusAgentOf(t, svc, h)
		if len(st.Approvals) != 1 || st.Approvals[0].AgentAnswers {
			t.Errorf("released, prompt=%t, row status %s: %+v", prompt, a.Status, st.Approvals)
		}
	}
}

// A window that ended stays ended when the wall clock is set back: the
// same pending approval does not become the agent's again.
func TestApprovalWindowStaysEndedAfterClockBack(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	peers(t, svc, names, map[string]string{"lead": "lead"})
	report(t, svc, "lead", 1, `{"turnId":"t","running":false,"ended":"end_turn"}`)
	askApproval(t, store, delegate(t, svc, "pull:lead", "live"))
	list, _, err := store.Approvals(context.Background(), "", 0, false)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	created, err := time.Parse(time.RFC3339Nano, list[0].CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at   time.Duration
		want bool
	}{{AgentWindow - time.Second, true}, {AgentWindow + time.Second, false}, {AgentWindow - time.Second, false}, {-time.Hour, false}} {
		svc.SetClock(func() time.Time { return created.Add(c.at) })
		if got, _ := agentAnswers(t, svc, StatusRequest{}); got != c.want {
			t.Fatalf("at %v: agentAnswers=%v, want %v", c.at, got, c.want)
		}
	}
}
