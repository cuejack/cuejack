package task

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// startFramed sends the session's next attempt and returns its framing.
func (f *fixture) startFramed(session string) (*Attempt, Framing) {
	f.t.Helper()
	var got Framing
	a, err := f.s.NextAttempt(f.ctx, session, func(fr Framing) string { got = fr; return compose(fr) })
	if err != nil {
		f.t.Fatal(err)
	}
	if a != nil {
		f.observe(session, Observation{Kind: ObsPrompt, AttemptID: a.ID, Turn: f.turns(session) + 1})
	}
	return a, got
}

// send has the executor of session send through its bridge.
func (f *fixture) bridgeSend(session string, a *Attempt, id, to, text string, ask bool) {
	f.t.Helper()
	f.observe(session, Observation{Kind: ObsSend, AttemptID: a.ID, Send: &ObservedSend{SendID: id, To: to, Text: text, At: Stamp(time.Now()), Ask: ask}})
}

// queuedTo lists the queued messages of a task: sender and text.
func (f *fixture) queuedTo(taskID string) []string {
	f.t.Helper()
	rows, err := f.s.db.Query(`SELECT COALESCE(sender,''),from_cuejack,text FROM messages WHERE task_id=? AND state='queued' ORDER BY sequence`, taskID)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sender, text string
		var cuejack bool
		if err := rows.Scan(&sender, &cuejack, &text); err != nil {
			f.t.Fatal(err)
		}
		if cuejack {
			sender = "cuejack"
		}
		out = append(out, sender+": "+text)
	}
	return out
}

// runningSwarm starts every member's first turn and returns the parent,
// each member's session and attempt in roster order.
func (f *fixture) runningSwarm(in SwarmIn) (Task, []string, []*Attempt) {
	f.t.Helper()
	p := f.swarm(in)
	var sessions []string
	var attempts []*Attempt
	for _, m := range p.Swarm.Members {
		ses := f.session(f.get(m.TaskID))
		a := f.start(ses)
		if a == nil {
			f.t.Fatalf("member %s did not start", m.Name)
		}
		sessions, attempts = append(sessions, ses), append(attempts, a)
	}
	return f.get(p.ID), sessions, attempts
}

// Each member's first turn carries its name and role, the finalizer and
// the whole stored roster in order, never the open-sibling list: a member
// whose task ended stays on it with its state.
func TestSwarmFramingCarriesTheRoster(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// An unrelated open task of the caller is no member's sibling.
	f.delegate("other", "other work")
	in := swarmIn("s1")
	in.Finalizer = "integrator-2"
	p := f.swarm(in)
	first := f.session(f.get(p.Swarm.Members[0].TaskID))
	a, fr := f.startFramed(first)
	if fr.Swarm == nil || fr.Swarm.Name != "modeler" || fr.Swarm.Role != "hero model" || fr.Swarm.Finalizer != "integrator-2" ||
		len(fr.Siblings) != 0 || fr.MoreSiblings != 0 || fr.Originator != "" {
		t.Fatalf("first member's framing = %+v", fr)
	}
	f.idle(first, a)
	second := f.session(f.get(p.Swarm.Members[1].TaskID))
	_, fr = f.startFramed(second)
	if fr.Swarm == nil || fr.Swarm.Name != "integrator-1" || fr.Swarm.Role != "" || fr.Swarm.Finalizer != "integrator-2" || len(fr.Siblings) != 0 {
		t.Fatalf("second member's framing = %+v", fr)
	}
	var got []string
	for _, m := range fr.Swarm.Members {
		if m.Handle == "" || m.TaskID == "" {
			t.Fatalf("roster entry = %+v", m)
		}
		got = append(got, m.Name+"/"+m.State)
	}
	if strings.Join(got, ",") != "modeler/input-required,integrator-1/submitted,integrator-2/submitted" {
		t.Fatalf("roster = %v", got)
	}
}

// Inside a swarm, send takes a member's name (any case) or handle, or all
// for every other member; anything else is refused to the sender. Outside
// a swarm, all is no handle.
func TestSwarmSendByNameHandleAndAll(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	m := p.Swarm.Members
	f.bridgeSend(ses[0], att[0], "s-name", "Integrator-1", "by name", false)
	f.bridgeSend(ses[0], att[0], "s-handle", m[2].Handle, "by handle", false)
	f.bridgeSend(ses[1], att[1], "s-all", "all", "to all", false)
	f.bridgeSend(ses[0], att[0], "s-none", "nobody", "lost", false)
	from := func(i int) string { return m[i].Handle + ": " }
	if got := f.queuedTo(m[1].TaskID); strings.Join(got, "|") != from(0)+"by name" {
		t.Fatalf("integrator-1 got %v", got)
	}
	if got := f.queuedTo(m[2].TaskID); strings.Join(got, "|") != from(0)+"by handle|"+from(1)+"to all" {
		t.Fatalf("integrator-2 got %v", got)
	}
	got := f.queuedTo(m[0].TaskID)
	if len(got) != 2 || got[0] != from(1)+"to all" || !strings.HasPrefix(got[1], "cuejack: ") || !strings.Contains(got[1], "no member of your swarm") {
		t.Fatalf("modeler got %v", got)
	}
	if n := f.count(`SELECT count(*) FROM notices`); n != 0 {
		t.Fatalf("notices = %d, want none", n)
	}
	// A member's message names its sender's member name; Cuejack's does not.
	for _, c := range []struct{ task, want string }{{m[1].TaskID, "modeler"}, {m[2].TaskID, "modeler"}} {
		ms, err := f.s.Messages(f.ctx, c.task)
		if err != nil || len(ms) == 0 || ms[0].SenderMember != c.want {
			t.Fatalf("messages of %s = %+v, %v", c.task, ms, err)
		}
	}
	if ms, err := f.s.Messages(f.ctx, m[0].TaskID); err != nil || len(ms) != 2 || ms[0].SenderMember != "integrator-1" || ms[1].SenderMember != "" {
		t.Fatalf("modeler's messages = %+v, %v", ms, err)
	}
	// Outside a swarm, "all" names no agent.
	o := f.delegate("solo", "solo work")
	os := f.session(o)
	oa := f.start(os)
	f.bridgeSend(os, oa, "o-all", "all", "anyone?", false)
	if got := f.queuedTo(o.ID); len(got) != 1 || !strings.Contains(got[0], "no agent has this handle") {
		t.Fatalf("solo got %v", got)
	}
}

// A member's bridge ask is refused with the way to the caller: a send to
// the finalizer by name.
func TestSwarmMemberAskGoesThroughTheFinalizer(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	f.bridgeSend(ses[1], att[1], "ask-1", "", "May I?", true)
	got := f.queuedTo(p.Swarm.Members[1].TaskID)
	if len(got) != 1 || !strings.Contains(got[0], "send it to the finalizer, modeler") {
		t.Fatalf("member got %v", got)
	}
	if n := f.count(`SELECT count(*) FROM peer_messages`); n != 0 {
		t.Fatalf("peer messages = %d, want none", n)
	}
}

// A member whose turn ends without a report waits quietly: no notice to
// anyone; a member's message wakes it with a new turn.
func TestSwarmQuietWaitAndWakeByMessage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	f.idle(ses[1], att[1])
	if n := f.count(`SELECT count(*) FROM notices`); n != 0 {
		t.Fatalf("notices after a quiet turn = %d, want none", n)
	}
	f.bridgeSend(ses[0], att[0], "wake", "integrator-1", "your turn", false)
	next, fr := f.startFramed(ses[1])
	if next == nil || next.TaskID != p.Swarm.Members[1].TaskID || fr.Brief || len(fr.Messages) != 1 || fr.Messages[0].Text != "your turn" || fr.Swarm != nil ||
		fr.Messages[0].SenderMember != "modeler" {
		t.Fatalf("wake turn = %+v, framing %+v", next, fr)
	}
}

// No member task is started by a message (no rework): a send to a member
// whose task has ended is refused to the sender while the swarm is open,
// and with "the swarm has ended" after its publication. The member's
// context keeps its one task.
func TestSwarmSendToAnEndedMemberIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	m := p.Swarm.Members
	fses := f.session(f.get(m[0].TaskID))
	fatt := f.start(fses)
	if c, err := f.s.Cancel(f.ctx, CancelRequest{TaskID: m[1].TaskID, Reason: "the owner stops it"}); err != nil || c.State != Canceled {
		t.Fatalf("cancel = %+v, %v", c, err)
	}
	f.bridgeSend(fses, fatt, "do-it", "integrator-1", "Please do your part now.", false)
	if n := f.count(`SELECT count(*) FROM tasks WHERE context_id=?`, m[1].ContextID); n != 1 {
		t.Fatalf("a message started a member task: %d tasks", n)
	}
	got := f.queuedTo(m[0].TaskID)
	if len(got) != 2 || !strings.HasPrefix(got[1], "cuejack: ") || !strings.Contains(got[1], "the member's task has ended") {
		t.Fatalf("sender got %v", got) // got[0]: Cuejack's notice of the canceled member
	}
	err := f.s.inTx(f.ctx, func(tx *sql.Tx) error {
		return publishSwarm(f.ctx, tx, p.ID, m[0].ContextID, "", "failed", "stopped")
	})
	if err != nil {
		t.Fatal(err)
	}
	f.bridgeSend(fses, fatt, "late", "integrator-1", "more", false)
	if got := f.queuedTo(m[0].TaskID); len(got) != 3 || !strings.Contains(got[2], "the swarm has ended") {
		t.Fatalf("sender got %v", got)
	}
}

// A member's approval and question show on the parent with their own ids:
// the caller's notices name the parent and no member attempt, the parent's
// waiting requests list them, and the caller decides and answers them with
// its own authority; the owner still sees the member's task.
func TestSwarmMemberRequestsShowOnTheParent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	m := p.Swarm.Members
	f.observe(ses[1], Observation{Kind: ObsApproval, Turn: f.turnOf(att[1]), Approval: &ObservedApproval{HostID: "apr_1",
		ToolCall: raw(map[string]string{"toolCallId": "c1"}), Options: raw([]map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}})}})
	f.ask(ses[2], att[2], ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?", Request: raw(map[string]any{"mode": "form"})})
	ns := f.notices()
	if kinds(ns) != "approval question " {
		t.Fatalf("notices = %s", kinds(ns))
	}
	for _, n := range ns {
		if n.TaskID != p.ID || n.AttemptID != "" || n.Executor != "" {
			t.Fatalf("notice = %+v", n)
		}
	}
	ap, err := f.s.Approval(f.ctx, "orig", ns[0].ApprovalID)
	if err != nil || ap.TaskID != m[1].TaskID || ap.Parent != p.ID || ap.Originator != "orig" {
		t.Fatalf("approval = %+v, %v", ap, err)
	}
	q, err := f.s.Question(f.ctx, "orig", ns[1].QuestionID)
	if err != nil || q.TaskID != m[2].TaskID || q.Parent != p.ID {
		t.Fatalf("question = %+v, %v", q, err)
	}
	wa, err := f.s.WaitingApprovals(f.ctx, "orig", []string{p.ID})
	if err != nil || wa[p.ID].First() != ap.ID {
		t.Fatalf("waiting approvals = %+v, %v", wa, err)
	}
	wq, err := f.s.WaitingQuestions(f.ctx, "orig", []string{p.ID})
	if err != nil || wq[p.ID].First() != q.ID {
		t.Fatalf("waiting questions = %+v, %v", wq, err)
	}
	list, _, err := f.s.Approvals(f.ctx, "orig", 0, false)
	if err != nil || len(list) != 1 || list[0].Parent != p.ID {
		t.Fatalf("caller's approvals = %+v, %v", list, err)
	}
	// Another agent does not reach them.
	if _, err := f.s.Decide(f.ctx, Decision{ID: ap.ID, Originator: "else", Option: "allow", Reason: "r"}); err == nil {
		t.Fatal("another agent decided a member's approval")
	}
	if _, err := f.s.Decide(f.ctx, Decision{ID: ap.ID, Originator: "orig", Option: "allow", Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{ID: q.ID, Originator: "orig", Action: "accept", Content: raw(map[string]any{"color": "red"}), Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	f.state(m[1].TaskID, Working)
	f.state(m[2].TaskID, Working)
	if len(f.notices()) != 0 {
		t.Fatalf("notices after the answers = %s", kinds(f.notices()))
	}
}

// A single send target resolves to one member or one refusal before
// anything is written: a new member's handle never equals another
// member's name in any case, and a target that names two members of an
// existing roster is refused to the sender while the journal page
// advances.
func TestSwarmSendTargetIsOneMember(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.s.SetHandleRandom(bytes.NewReader([]byte{0, 0, 1, 0, 0, 2, 0, 0, 3, 0, 0, 4, 0, 0, 5}))
	p, ses, att := f.runningSwarm(swarmIn("s1", MemberIn{Name: "sender", Profile: "fake"}, MemberIn{Name: "second", Profile: "fake"},
		MemberIn{Name: "Fake-000002", Profile: "fake"}))
	m := p.Swarm.Members
	for _, a := range m {
		for _, b := range m {
			if strings.EqualFold(a.Handle, b.Name) {
				t.Fatalf("handle %s of %s is the name of %s", a.Handle, a.Name, b.Name)
			}
		}
	}
	// A roster from before that rule: a handle that is another member's
	// name.
	if _, err := f.s.write(`UPDATE agents SET handle='fake-000002' WHERE kind='executor' AND native_key=?`, m[1].ContextID); err != nil {
		t.Fatal(err)
	}
	f.bridgeSend(ses[0], att[0], "both", "fake-000002", "for whom?", false)
	if len(f.queuedTo(m[1].TaskID))+len(f.queuedTo(m[2].TaskID)) != 0 {
		t.Fatalf("an ambiguous send was delivered: %v %v", f.queuedTo(m[1].TaskID), f.queuedTo(m[2].TaskID))
	}
	got := f.queuedTo(m[0].TaskID)
	if len(got) != 1 || !strings.Contains(got[0], "names more than one member") {
		t.Fatalf("sender got %v", got)
	}
	f.bridgeSend(ses[0], att[0], "after", "second", "next", false)
	if got := f.queuedTo(m[1].TaskID); len(got) != 1 {
		t.Fatalf("the page after the ambiguous send: %v", got)
	}
}

// tasks(reason: approval|question) lists the parent for a member's pending
// request, as it lists a solo task; the parent's own reason is the
// approval's (swarm-end.md).
func TestSwarmRequestFiltersListTheParent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	f.observe(ses[1], Observation{Kind: ObsApproval, Turn: f.turnOf(att[1]), Approval: &ObservedApproval{HostID: "apr_1",
		ToolCall: raw(map[string]string{"toolCallId": "c1"}), Options: raw([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})}})
	f.ask(ses[2], att[2], ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?", Request: raw(map[string]any{"mode": "form"})})
	for _, reason := range []string{ReasonApproval, ReasonQuestion} {
		list, _, err := f.s.List(f.ctx, TaskFilter{Originator: "orig", Reason: reason})
		if err != nil || len(list) != 1 || list[0].ID != p.ID || list[0].State != InputRequired {
			t.Fatalf("tasks(reason: %s) = %+v %v", reason, list, err)
		}
	}
}
