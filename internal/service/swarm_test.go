package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/task"
)

// swarmRequest is a swarm delegate of "me" in a new directory.
func swarmRequest(t *testing.T, key string) DelegateRequest {
	return DelegateRequest{Originator: "me", Key: key, Brief: "Build level 1", Cwd: t.TempDir(),
		Members: MemberList{Set: true, Members: []MemberRequest{{Name: Of("modeler"), Profile: Of("fake"), Role: Of("hero model")},
			{Name: Of("integrator"), Profile: Of("fake"), Model: Of("small"), Count: Of(2)}}},
		Finalizer: Of("integrator-1")}
}

// recordSwarm records in the ledger the swarm that in asks for, as the
// service records it once swarms start (branch 3): the request as given.
func recordSwarm(t *testing.T, s *task.Store, in DelegateRequest, plan *task.WorkspacePlan) task.Task {
	t.Helper()
	req := task.SwarmIn{Delegate: task.Delegate{Originator: in.Originator, Key: in.Key, Brief: in.Brief, Cwd: in.Cwd, Worktree: plan},
		Finalizer: in.Finalizer.V}
	for _, m := range in.Members.Members {
		req.Members = append(req.Members, task.MemberIn{Name: m.Name.V, Role: m.Role.V, Count: m.Count.V, Profile: m.Profile.V,
			Options: task.Options{Model: m.Model.V}})
	}
	p, _, err := s.DelegateSwarm(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A delegate with members records the swarm and answers with the parent
// and its roster; an exact repeat answers the same swarm; the caller sees
// and controls only the parent, the owner sees the members.
func TestDelegateSwarm(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	in := swarmRequest(t, "s1")
	first, err := svc.Delegate(ctx, Agent, in)
	if err != nil || first.State != task.Submitted || first.Workspace != nil {
		t.Fatalf("a new swarm = %+v %v", first, err)
	}
	tk, err := s.Get(ctx, first.ID)
	if err != nil || tk.Swarm == nil {
		t.Fatal(tk, err)
	}
	p, err := svc.Delegate(ctx, Agent, in)
	if err != nil || p.ID != tk.ID || len(p.Members) != 3 {
		t.Fatalf("repeat = %+v %v, want %s", p, err, tk.ID)
	}
	for i, m := range p.Members {
		if m.Handle == "" || m.TaskID != "" || m.ContextID != "" || m.State != "" || m.Finalizer != (m.Name == "integrator-1") {
			t.Fatalf("caller's member %d = %+v", i, m)
		}
	}
	m1, err := s.Get(ctx, tk.Swarm.Members[1].TaskID)
	if err != nil || m1.Call.Model != "small" {
		t.Fatalf("integrator-1's call = %+v %v", m1.Call, err)
	}
	page, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "me", All: true})
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].ID != p.ID {
		t.Fatalf("caller's tasks = %+v %v", page.Tasks, err)
	}
	if _, err := svc.Task(ctx, Agent, m1.ID, TaskQuery{Originator: "me"}); errCode(err) != NotFound {
		t.Fatalf("caller reads a member: %v", err)
	}
	owner, err := svc.Task(ctx, Owner, p.ID, TaskQuery{})
	if err != nil || len(owner.Members) != 3 || owner.Members[1].TaskID != m1.ID || owner.Members[1].State != task.Submitted {
		t.Fatalf("owner's view = %+v %v", owner.Members, err)
	}
	// The owner's status shows the parent as the group of its members'
	// rows, and no missing agent for it.
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	marked := map[string]string{}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				for _, row := range a.Tasks {
					if row.Swarm == p.ID && row.SwarmTitle == "Build level 1" {
						marked[row.TaskID] = row.Member
					}
				}
			}
		}
	}
	if len(marked) != 3 || marked[m1.ID] != "integrator-1" {
		t.Fatalf("status marks %v", marked)
	}
	for _, n := range st.NotCovered {
		if strings.Contains(n, "not in this snapshot") {
			t.Fatalf("status: %s", n)
		}
	}
	// The caller's cancel of a swarm none of whose members started ends it.
	if c, err := svc.Cancel(ctx, Agent, p.ID, CancelRequest{Originator: "me", Reason: "stop"}); err != nil || c.State != task.Canceled {
		t.Fatalf("cancel of the parent = %+v %v", c, err)
	}
}

// A request that names members, also empty or null, is a swarm request,
// never an ordinary delegation; a count given below 1, or null, is refused;
// only an omitted count is 1.
func TestDelegateSwarmRefusesWhatItDoesNotTake(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"empty members": `{"members":[]}`,
		"null members":  `{"members":null}`,
		"count 0":       `{"members":[{"name":"a","profile":"fake","count":0}]}`,
		"count null":    `{"members":[{"name":"a","profile":"fake","count":null}]}`,
		"count -1":      `{"members":[{"name":"a","profile":"fake","count":-1}]}`,
		"finalizer":     `{"finalizer":"a"}`,
	} {
		// The field refuses itself when it decodes (null, empty), else
		// the service refuses the request.
		var in DelegateRequest
		if err := DecodeStrict(strings.NewReader(body), &in); err != nil {
			if errCode(err) != InvalidArgument {
				t.Errorf("%s: decode err = %v, want InvalidArgument", name, err)
			}
			continue
		}
		in.Originator, in.Key, in.Profile, in.Brief, in.Cwd, in.Worktree = "me", "k-"+name, "fake", "b", dir, new(bool)
		if _, err := svc.Delegate(ctx, Agent, in); errCode(err) != InvalidArgument {
			t.Errorf("%s: err = %v, want InvalidArgument", name, err)
		}
	}
	// A request that names no members round-trips as one without them.
	b, err := json.Marshal(DelegateRequest{Originator: "me", Brief: "b"})
	if err != nil || strings.Contains(string(b), "members") {
		t.Fatalf("plain request = %s %v", b, err)
	}
	if all, _, err := s.List(ctx, task.TaskFilter{}); err != nil || len(all) != 0 {
		t.Fatalf("tasks after the refusals = %d %v", len(all), err)
	}
	// An omitted count is one member: the repeat matches a swarm recorded
	// with count 0 (omitted).
	in := DelegateRequest{Originator: "me", Key: "one", Brief: "b", Cwd: dir, Members: MemberList{Set: true, Members: []MemberRequest{{Name: Of("a"), Profile: Of("fake")}}}}
	p := recordSwarm(t, s, in, nil)
	if got, err := svc.Delegate(ctx, Agent, in); err != nil || got.ID != p.ID || len(got.Members) != 1 {
		t.Fatalf("repeat = %+v %v", got, err)
	}
}

// The caller's agent list and agent reads leave out the members'
// executors: their tasks, activity and counts stay inside; the owner sees
// them. The branches view of the swarm's workspace names no member.
func TestSwarmMembersStayOutOfAgentViews(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	repo := gitRepo(t)
	plan := &task.WorkspacePlan{Root: t.TempDir(), Dir: "work", Name: "level-1", Repo: repo, Base: "main", BaseRef: "refs/heads/main",
		Commit: strings.Repeat("a", 40)}
	in := swarmRequest(t, "s1")
	in.Cwd = repo
	p := recordSwarm(t, s, in, plan)
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Originator: "me", Scope: ScopeAll})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range p.Swarm.Members {
		for _, a := range list.Agents {
			if a.Handle == m.Handle {
				t.Fatalf("the caller's agent list shows member %s", m.Name)
			}
		}
		if _, err := svc.Agent(ctx, Agent, AgentRequest{AgentsRequest: AgentsRequest{Originator: "me", Scope: ScopeAll}, Agent: m.Handle}); errCode(err) != NotFound {
			t.Fatalf("the caller reads member %s: %v", m.Name, err)
		}
		if d, err := svc.Agent(ctx, Owner, AgentRequest{AgentsRequest: AgentsRequest{Scope: ScopeAll}, Agent: m.Handle}); err != nil || len(d.Tasks) != 1 {
			t.Fatalf("the owner reads member %s: %+v %v", m.Name, d.Tasks, err)
		}
	}
	page, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "me", View: ViewBranches})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(page)
	for _, m := range p.Swarm.Members {
		if strings.Contains(string(b), m.Handle) || strings.Contains(string(b), m.TaskID) || strings.Contains(string(b), m.ContextID) {
			t.Fatalf("branches view names member %s: %s", m.Name, b)
		}
	}
}

func errCode(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// A member's executor reads the other members' tasks and their parts, also
// with no workspace, and nothing else of the caller's; a member's approval
// shows on the parent's view for the caller with its own id, and the
// caller decides it there.
func TestSwarmMemberReadsAndRequestsOnTheParent(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	other := delegate(t, svc, "me", "other")
	p := recordSwarm(t, s, swarmRequest(t, "s1"), nil)
	m := p.Swarm.Members
	session := func(i int, inc string) string {
		c, err := s.Context(ctx, m[i].ContextID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetIncarnation(ctx, c.SessionID, inc); err != nil {
			t.Fatal(err)
		}
		return c.SessionID
	}
	session(0, "inc_reader")
	ses := session(1, "inc_member")
	a, err := s.NextAttempt(ctx, ses, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := s.Import(ctx, ses, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", ToolCall: json.RawMessage(`{"toolCallId":"c1"}`),
			Options: json.RawMessage(`[{"optionId":"allow","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`)}}}); err != nil {
		t.Fatal(err)
	}
	read := func(id string) (TaskDetail, error) {
		return svc.Task(ctx, Agent, id, TaskQuery{ExecutorIncarnation: "inc_reader"})
	}
	if d, err := read(m[1].TaskID); err != nil || d.ID != m[1].TaskID {
		t.Fatalf("a member's read of a member: %+v %v", d.Task, err)
	}
	for _, id := range []string{p.ID, other.ID} {
		if _, err := read(id); CodeOf(err) != PermissionDenied {
			t.Fatalf("a member's read of %s: %v, want permission denied", id, err)
		}
	}
	d, err := svc.Task(ctx, Agent, p.ID, TaskQuery{Originator: "me"})
	if err != nil || d.ApprovalID == "" || d.Approval == nil || d.Approval.TaskID != p.ID || d.Approval.AttemptID != "" {
		t.Fatalf("the parent's view = %+v %+v %v", d.ApprovalID, d.Approval, err)
	}
	if _, err := svc.Decide(ctx, Agent, d.ApprovalID, DecideRequest{Originator: "else", Option: "allow", Reason: "no"}); CodeOf(err) != NotFound {
		t.Fatalf("another agent's decision: %v", err)
	}
	got, err := svc.Decide(ctx, Agent, d.ApprovalID, DecideRequest{Originator: "me", Option: "allow", Reason: "ok"})
	if err != nil || got.Decision != "allow" || got.TaskID != p.ID {
		t.Fatalf("the caller's decision = %+v %v", got, err)
	}
	// The owner sees the member's own task and attempt.
	own, err := svc.Approval(ctx, Owner, "", d.ApprovalID)
	if err != nil || own.TaskID != m[1].TaskID || own.AttemptID != a.ID {
		t.Fatalf("owner's approval = %+v %v", own, err)
	}
}

// The caller's message on a swarm goes to the finalizer and is answered
// with the parent's id; a settings change is refused; a member's task is
// not the caller's to message.
func TestSwarmMessageThroughTheService(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	p, err := svc.Delegate(ctx, Agent, swarmRequest(t, "s1"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := svc.Message(ctx, Agent, p.ID, MessageRequest{Originator: "me", Key: "m1", Text: "use red", Delivery: task.DeliveryQueue})
	if err != nil || m.TaskID != p.ID {
		t.Fatalf("message = %+v %v", m, err)
	}
	tk, err := s.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	fin := tk.Swarm.Members[1].TaskID // integrator-1
	if msgs, err := s.Messages(ctx, fin); err != nil || len(msgs) != 1 || msgs[0].Text != "use red" {
		t.Fatalf("finalizer's messages = %+v %v", msgs, err)
	}
	if _, err := svc.Message(ctx, Agent, fin, MessageRequest{Originator: "me", Key: "m3", Text: "x"}); errCode(err) != NotFound {
		t.Fatalf("message to a member: %v", err)
	}
}

// The caller never sees a member's attempt: not in the parent's report,
// not in a message receipt, its delivery note or its replay. The owner
// sees the member's evidence.
func TestSwarmCallerSeesNoMemberIDs(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.steerWait = 0
	ctx := context.Background()
	p, err := svc.Delegate(ctx, Agent, swarmRequest(t, "s1"))
	if err != nil {
		t.Fatal(err)
	}
	tk, _ := s.Get(ctx, p.ID)
	fin := tk.Swarm.Members[1] // integrator-1
	c, err := s.Context(ctx, fin.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_fin"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 2, []task.Observation{
		{Kind: task.ObsCapabilities, Capabilities: json.RawMessage(`{"_meta":{"steering":{"supported":true}}}`)},
		{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	clean := func(what string, m Message) {
		t.Helper()
		if m.TaskID != p.ID || m.AttemptID != "" || strings.Contains(m.DeliveryNote, a.ID) || strings.Contains(m.DeliveryNote, fin.TaskID) {
			t.Fatalf("%s = %+v", what, m)
		}
	}
	for _, try := range []string{"first", "replay"} {
		m, err := svc.Message(ctx, Agent, p.ID, MessageRequest{Originator: "me", Key: "m1", Text: "use red"})
		if err != nil {
			t.Fatal(err)
		}
		clean(try, m)
	}
	if err := s.Import(ctx, c.SessionID, 2, 4, []task.Observation{
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		{Kind: task.ObsTurnEnd, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	d, err := svc.Task(ctx, Agent, p.ID, TaskQuery{Originator: "me"})
	if err != nil || d.Report == nil || d.Report.AttemptID != "" || d.Report.Summary != "done" {
		t.Fatalf("caller's report = %+v %v", d.Report, err)
	}
	// The read of a report whose attempt the view hides delivers its notice.
	if err := svc.ReportRead(ctx, Agent, "me", p.ID, *d.Report); err != nil {
		t.Fatal(err)
	}
	if left, err := s.ReadNotices(ctx, "me", nil, task.ReadOptions{Automatic: true}); err != nil || len(left) != 0 {
		t.Fatalf("a read swarm report comes again: %+v %v", left, err)
	}
	m, err := svc.Message(ctx, Agent, p.ID, MessageRequest{Originator: "me", Key: "m1", Text: "use red"})
	if err != nil {
		t.Fatal(err)
	}
	clean("replay after the end", m)
	if o, err := svc.Task(ctx, Owner, p.ID, TaskQuery{}); err != nil || o.Report == nil || o.Report.AttemptID != a.ID {
		t.Fatalf("owner's report = %+v %v", o.Report, err)
	}
}

// runningFinalizer is a swarm of "me" (key) whose finalizer's first turn
// runs on a steer-capable adapter: the parent, the finalizer's session and
// its attempt.
func runningFinalizer(t *testing.T, svc *Service, s *task.Store, key string) (Task, string, *task.Attempt) {
	t.Helper()
	ctx := context.Background()
	p, err := svc.Delegate(ctx, Agent, swarmRequest(t, key))
	if err != nil {
		t.Fatal(err)
	}
	tk, err := s.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, tk.Swarm.Members[1].ContextID) // integrator-1
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_fin"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 2, []task.Observation{
		{Kind: task.ObsCapabilities, Capabilities: json.RawMessage(`{"_meta":{"steering":{"supported":true}}}`)},
		{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	return p, c.SessionID, a
}

// publicReceipt fails unless m is a receipt on parent that names no member
// task or attempt and has the delivery note want.
func publicReceipt(t *testing.T, what string, m Message, parent string, a *task.Attempt, want string) {
	t.Helper()
	if m.TaskID != parent || m.AttemptID != "" || strings.Contains(m.DeliveryNote, a.ID) || strings.Contains(m.DeliveryNote, a.TaskID) ||
		!strings.HasPrefix(m.DeliveryNote, want) {
		t.Fatalf("%s = %+v", what, m)
	}
}

// The receipt of a message to a parent comes from the ledger's own lookup:
// with another read of the parent failing, a repeat still names the parent
// and no member attempt, and a new message fails whole, its key kept for a
// retry.
func TestSwarmReceiptReadFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	svc := New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), nil)
	svc.steerWait = 0
	p, ses, a := runningFinalizer(t, svc, s, "s1")
	m, err := svc.Message(ctx, Agent, p.ID, MessageRequest{Originator: "me", Key: "m1", Text: "use red"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, ses, 2, 3, []task.Observation{
		{Kind: task.ObsSteer, AttemptID: a.ID, Steer: &task.ObservedSteer{MessageID: m.ID, Outcome: task.SteerSteered}}}); err != nil {
		t.Fatal(err)
	}
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	execute := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	execute(`ALTER TABLE task_references RENAME TO task_references_away`)
	execute(`CREATE VIEW task_references AS SELECT * FROM no_such_table`)
	if _, err := s.Get(ctx, p.ID); err == nil {
		t.Fatal("the parent's read did not fail")
	}
	for _, try := range []string{"first", "again"} {
		m, err := svc.Message(ctx, Agent, p.ID, MessageRequest{Originator: "me", Key: "m1", Text: "use red"})
		if err != nil || m.Steer != task.SteerSteered {
			t.Fatal(try, m, err)
		}
		publicReceipt(t, "repeat "+try, m, p.ID, a, "Steered into the finalizer's running turn.")
	}
	if m, err := svc.Message(ctx, Agent, p.ID, MessageRequest{Originator: "me", Key: "m2", Text: "use blue", Delivery: task.DeliveryQueue}); err == nil ||
		m.ID != "" || m.AttemptID != "" {
		t.Fatalf("a new message under a failing read = %+v %v", m, err)
	}
	execute(`DROP VIEW task_references`)
	execute(`ALTER TABLE task_references_away RENAME TO task_references`)
	m2, err := svc.Message(ctx, Agent, p.ID, MessageRequest{Originator: "me", Key: "m2", Text: "use blue", Delivery: task.DeliveryQueue})
	if err != nil || m2.ID == "" || m2.Deduplicated {
		t.Fatal(m2, err)
	}
	publicReceipt(t, "the retry", m2, p.ID, a, "Queued for the finalizer's next turn.")
}

// An unknown steer to the finalizer is unconfirmed on the receipt, on the
// first answer that sees it settle and on a repeat, never given.
func TestSwarmUnknownSteerReceipt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := open(t)
	svc.steerWait = 10 * time.Second
	p, ses, a := runningFinalizer(t, svc, s, "s1")
	settled := make(chan error, 1)
	go func() {
		for {
			m, err := s.MessageOf(ctx, "me", "m1")
			if errors.Is(err, task.ErrNotFound) {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if err == nil {
				err = s.Import(ctx, ses, 2, 3, []task.Observation{{Kind: task.ObsSteer, AttemptID: a.ID,
					Steer: &task.ObservedSteer{MessageID: m.ID, Outcome: task.SteerUnknown, Reason: "the adapter gave no answer"}}})
			}
			settled <- err
			return
		}
	}()
	for _, try := range []string{"first", "replay"} {
		m, err := svc.Message(ctx, Agent, p.ID, MessageRequest{Originator: "me", Key: "m1", Text: "use red"})
		if err != nil || m.State != "sent" || m.Steer != task.SteerUnknown {
			t.Fatal(try, m, err)
		}
		publicReceipt(t, try, m, p.ID, a, "Delivery is unconfirmed")
		if !strings.Contains(m.DeliveryNote, "not sent again") {
			t.Fatalf("%s = %+v", try, m)
		}
		if try == "first" {
			if err := <-settled; err != nil {
				t.Fatal(err)
			}
		}
	}
}
