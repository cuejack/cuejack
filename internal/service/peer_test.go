package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// A peer task through the service: delegate to a name, a retry matched on
// the request as written, delivery by the peer's poll, its report and a
// retried report, the assigned listing and who may read the task.
func TestPeerTaskThroughTheService(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"lead": "lead", "p1": "worker", "other": "other"})
	in := DelegateRequest{Originator: "pull:lead", To: "worker", Brief: "review it\nthen report", Title: "Review it"}
	tk, err := svc.Delegate(ctx, Agent, in)
	if err != nil || tk.Assignee != h["p1"] || tk.State != task.Submitted || tk.Title != "Review it" {
		t.Fatal(tk, err)
	}
	// The reply was lost and the name changed meanwhile, so "worker" now
	// names nobody: the retry returns the original, compared before "to"
	// resolves again.
	names.Store("p1", "renamed")
	svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	again, err := svc.Delegate(ctx, Agent, in)
	if err != nil || again.ID != tk.ID || !again.Deduplicated {
		t.Fatal(again, err)
	}
	p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:p1", Waiter: "wp1"}, 0)
	if err != nil || len(p.Notices) != 1 || p.Notices[0].Kind != task.NoticeAssigned ||
		!strings.Contains(p.Text, "Task "+tk.ID+" (attempt "+tk.AttemptID+") from agent "+h["lead"]+" (lead)") ||
		!strings.Contains(p.Text, "review it\nthen report") || !strings.Contains(p.Text, "call report with its taskId, attemptId, outcome and summary, or with outcome declined and why.") {
		t.Fatal(p, err)
	}
	if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: "pull:p1", Refs: []NoticeRef{{ID: p.Notices[0].ID, TurnID: "turn-1"}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.Get(ctx, tk.ID); got.State != task.Working {
		t.Fatal(got)
	}
	// A message the peer task does not take names its size and the peer
	// limit, never the text.
	big := strings.Repeat("x", task.MaxMessageBody+1)
	_, err = svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: big, Delivery: task.DeliveryQueue})
	want := "A peer task's text has 16385 bytes. The limit is 16384 bytes (16 KiB). Write the rest to a file and give its path."
	if e := (*Error)(nil); !errors.As(err, &e) || e.Code != InvalidArgument || e.Message != want {
		t.Fatalf("a long peer message: %v\nwant %s", err, want)
	}
	// The roster shows the peer's open task: its id to the holder, a count
	// to anyone else.
	if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: h["p1"], AgentsRequest: AgentsRequest{Originator: "pull:lead"}}); err != nil ||
		len(d.Tasks) != 1 || d.Tasks[0].TaskID != tk.ID {
		t.Fatal(d, err)
	}
	if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: h["p1"], AgentsRequest: AgentsRequest{Originator: "pull:other"}}); err != nil ||
		len(d.Tasks) != 0 || d.OtherTasks[task.Working] != 1 {
		t.Fatal(d, err)
	}
	// The peer reads and lists its task; another session cannot.
	if _, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "pull:p1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "pull:other"}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	list, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "pull:p1", Assigned: true})
	if err != nil || len(list.Tasks) != 1 || list.Tasks[0].ID != tk.ID {
		t.Fatal(list, err)
	}
	// Only the assignee reports; a retried report keeps the first.
	rep := PeerReportRequest{Originator: "pull:other", TaskID: tk.ID, AttemptID: tk.AttemptID, Outcome: "succeeded", Summary: "done"}
	if _, err := svc.Report(ctx, Agent, rep); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	rep.Originator = "pull:p1"
	r, err := svc.Report(ctx, Agent, rep)
	if err != nil || !r.Recorded || !r.Applied || r.State != task.Completed {
		t.Fatal(r, err)
	}
	if r, err := svc.Report(ctx, Agent, rep); err != nil || r.Recorded || !strings.Contains(r.Note, "original is kept") {
		t.Fatal(r, err)
	}
	n, _ := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:lead"})
	if len(n.Notices) != 1 || n.Notices[0].Kind != task.NoticeResult || n.Notices[0].TaskID != tk.ID {
		t.Fatal(n)
	}
	// The owner cannot resolve a peer task with a host.
	gen := int64(0)
	if _, err := svc.Resolve(ctx, Owner, tk.ID, ResolveRequest{Generation: &gen, Reason: "x"}); CodeOf(err) != InvalidArgument ||
		!strings.Contains(err.Error(), "no host") {
		t.Fatal(err)
	}
}

// Refused peer targets and peer task shapes say what to do.
func TestPeerDelegateRefusals(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"lead": "", "p1": ""})
	ex, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	agents, _, _ := store.Agents(ctx, false)
	var executor string
	for _, a := range agents {
		if a.Kind == task.KindExecutor && a.NativeKey == ex.ContextID {
			executor = a.Handle
		}
	}
	cases := []struct {
		in   DelegateRequest
		code Code
		want string
	}{
		{DelegateRequest{Originator: "pull:lead", To: executor, Brief: "x"}, PermissionDenied, "delegate with a profile"},
		{DelegateRequest{Originator: "pull:lead", To: h["lead"], Brief: "x"}, InvalidArgument, "yourself"},
		{DelegateRequest{Originator: "pull:lead", To: h["p1"], Brief: "x", Profile: "fake"}, InvalidArgument, "takes only to, brief and title"},
		{DelegateRequest{Originator: "pull:lead", To: h["p1"], Brief: strings.Repeat("x", task.MaxMessageBody+1)}, InvalidArgument, "16 KiB"},
		{DelegateRequest{Originator: "pull:lead", To: "nobody", Brief: "x"}, NotFound, "agents tool"},
	}
	for _, c := range cases {
		if _, err := svc.Delegate(ctx, Agent, c.in); CodeOf(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c.in.To, err)
		}
	}
	// A gone peer.
	if _, err := svc.ReleaseWaiter(ctx, Agent, WaiterRequest{Originator: "pull:p1", Waiter: "wp1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: h["p1"], Brief: "x"}); CodeOf(err) != Conflict ||
		!strings.Contains(err.Error(), "ended") {
		t.Fatal(err)
	}
}
