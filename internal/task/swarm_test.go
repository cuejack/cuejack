package task

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// swarmIn is a swarm of the members given (two by default) in cwd /work.
func swarmIn(key string, members ...MemberIn) SwarmIn {
	if members == nil {
		members = []MemberIn{{Name: "modeler", Provider: "fake", Role: "hero model"}, {Name: "integrator", Profile: "fake", Count: 2}}
	}
	return SwarmIn{Delegate: Delegate{Originator: "orig", Key: key, Brief: "Build level 1", Cwd: "/work"}, Members: members}
}

func (f *fixture) swarm(in SwarmIn) Task {
	f.t.Helper()
	p, outcome, err := f.s.DelegateSwarm(f.ctx, in)
	if err != nil {
		f.t.Fatalf("swarm %s: %v", in.Key, err)
	}
	if outcome != DelegateCreated {
		f.t.Fatalf("swarm %s: outcome %v, want created", in.Key, outcome)
	}
	return p
}

func TestExpandMembersNamesCountAndFinalizer(t *testing.T) {
	t.Parallel()
	got, err := ExpandMembers([]MemberIn{{Name: "a", Provider: "p"}, {Name: "b", Provider: "p", Count: 3}}, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for i, m := range got {
		if m.Position != i {
			t.Fatalf("position %d at %d", m.Position, i)
		}
		names = append(names, m.Name)
	}
	if strings.Join(names, ",") != "a,b-1,b-2,b-3" || !got[0].Finalizer || got[1].Finalizer {
		t.Fatalf("expanded = %v, finalizer first %v", names, got[0].Finalizer)
	}
	got, err = ExpandMembers([]MemberIn{{Name: "a", Provider: "p"}, {Name: "b", Provider: "p", Count: 2}}, "b-2")
	if err != nil || got[0].Finalizer || !got[2].Finalizer {
		t.Fatalf("named finalizer: %v %+v", err, got)
	}
	for name, in := range map[string][]MemberIn{
		"all reserved":        {{Name: "All", Provider: "p"}},
		"duplicate":           {{Name: "a", Provider: "p"}, {Name: "A", Provider: "p"}},
		"count collides":      {{Name: "b-1", Provider: "p"}, {Name: "b", Provider: "p", Count: 2}},
		"no provider":         {{Name: "a"}},
		"bad name":            {{Name: "a b", Provider: "p"}},
		"over the bound":      {{Name: "a", Provider: "p", Count: MaxMembers + 1}},
		"over the bound sum":  {{Name: "a", Provider: "p", Count: MaxMembers}, {Name: "b", Provider: "p"}},
		"negative count":      {{Name: "a", Provider: "p", Count: -1}},
		"role over the bound": {{Name: "a", Provider: "p", Role: strings.Repeat("r", 4097)}},
	} {
		if _, err := ExpandMembers(in, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	// After a repeat the rest of the names still count: the finalizer is
	// found, only the repeat is named.
	_, err = ExpandMembers([]MemberIn{{Name: "b-1", Provider: "p"}, {Name: "b", Provider: "p", Count: 2}}, "b-2")
	if got, want := CausesOf(err), []Cause{{Field: "members[1].name", Rule: RuleRepeated, Given: "b-1"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("repeat then finalizer: %+v, want %+v", got, want)
	}
	// A count out of range names only the count: no names are made for it,
	// so no repeat, total or finalizer is judged.
	for name, c := range map[string]struct {
		in        []MemberIn
		finalizer string
		want      []Cause
	}{
		"count over and 32": {[]MemberIn{{Name: "integrator", Provider: "p", Count: 32}, {Name: "integrator-1", Provider: "p", Count: 33}}, "",
			[]Cause{{Field: "members[1].count", Rule: RuleBadValue, Given: "33"}}},
		"once and count over": {[]MemberIn{{Name: "integrator", Provider: "p"}, {Name: "integrator", Provider: "p", Count: 33}}, "",
			[]Cause{{Field: "members[1].count", Rule: RuleBadValue, Given: "33"}}},
		"negative and finalizer": {[]MemberIn{{Name: "a", Provider: "p", Count: -1}}, "a-2",
			[]Cause{{Field: "members[0].count", Rule: RuleBadValue, Given: "-1"}}},
	} {
		_, err := ExpandMembers(c.in, c.finalizer)
		if got := CausesOf(err); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	for _, fin := range []string{"b", "all", "nobody"} {
		if _, err := ExpandMembers([]MemberIn{{Name: "a", Provider: "p"}, {Name: "b", Provider: "p", Count: 2}}, fin); !errors.Is(err, ErrInvalid) {
			t.Errorf("finalizer %q: err = %v, want ErrInvalid", fin, err)
		}
	}
}

// One call records the parent, every member's context, session, executor
// and task, and the ordered roster; the parent has no session, executor or
// attempt, and each member is held by the parent.
func TestSwarmRecordsParentAndMembersTogether(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	if p.State != Submitted || p.AttemptID != "" || p.Executor != "" || p.Swarm == nil || p.Originator != "orig" {
		t.Fatalf("parent = %+v", p)
	}
	c, err := f.s.Context(f.ctx, p.ContextID)
	if err != nil || c.Kind != ContextSwarm || c.SessionID != "" || c.Profile != "" || c.Provider != "" {
		t.Fatalf("parent context = %+v, %v", c, err)
	}
	want := []string{"modeler", "integrator-1", "integrator-2"}
	if len(p.Swarm.Members) != len(want) {
		t.Fatalf("members = %+v", p.Swarm.Members)
	}
	for i, m := range p.Swarm.Members {
		if m.Name != want[i] || m.Position != i || m.Finalizer != (i == 0) || m.Handle == "" || m.TaskID == "" || m.State != Submitted {
			t.Fatalf("member %d = %+v", i, m)
		}
		mt := f.get(m.TaskID)
		if mt.Originator != p.ID || mt.ContextID != m.ContextID || mt.Brief != p.Brief || mt.Title != m.Name || mt.Swarm != nil {
			t.Fatalf("member task %d = %+v", i, mt)
		}
		mc, err := f.s.Context(f.ctx, m.ContextID)
		if err != nil || mc.Kind != "executor" || mc.SessionID == "" || mc.Cwd != "/work" {
			t.Fatalf("member context %d = %+v, %v", i, mc, err)
		}
	}
	if p.Swarm.Members[0].Role != "hero model" || p.Swarm.Members[0].Provider != "fake" || p.Swarm.Members[1].Profile != "fake" {
		t.Fatalf("roles and providers = %+v", p.Swarm.Members)
	}
	// The roster is immutable.
	if _, err := f.s.write(`UPDATE swarm_members SET name='x' WHERE parent_task=?`, p.ID); err == nil {
		t.Fatal("a member's row changed")
	}
	if _, err := f.s.write(`DELETE FROM swarm_members WHERE parent_task=?`, p.ID); err == nil {
		t.Fatal("a member's row was deleted")
	}
}

// Any member that fails rolls back the whole swarm: no parent, context,
// session, roster entry or task stays.
func TestSwarmFailureOfAnyMemberRollsBackAll(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	count := func() int {
		return f.count(`SELECT (SELECT count(*) FROM tasks)+(SELECT count(*) FROM contexts)+(SELECT count(*) FROM sessions)+(SELECT count(*) FROM agents)+(SELECT count(*) FROM swarm_members)`)
	}
	before := count()
	in := swarmIn("s1")
	in.Snapshots = []*Snapshot{{Provider: "fake", Config: []byte(`{}`)}, {Config: []byte(`{}`)}, {Config: []byte(`{not json`)}}
	if _, _, err := f.s.DelegateSwarm(f.ctx, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if after := count(); after != before {
		t.Fatalf("rows %d -> %d: the failed swarm left rows", before, after)
	}
}

// An exact repeat returns the same swarm and adds nothing; changed content
// under the same key conflicts; a keyless repeat in its window returns it.
func TestSwarmExactRepeatReturnsTheSameSwarm(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	rows := f.count(`SELECT count(*) FROM tasks`)
	again, outcome, err := f.s.DelegateSwarm(f.ctx, swarmIn("s1"))
	if err != nil || again.ID != p.ID || outcome != DelegateFoundByKey {
		t.Fatalf("repeat = %s %v %v, want %s by key", again.ID, outcome, err, p.ID)
	}
	if got, _, err := f.s.ExistingSwarm(f.ctx, swarmIn("s1")); err != nil || got.ID != p.ID {
		t.Fatalf("existing = %s %v", got.ID, err)
	}
	changed := swarmIn("s1")
	changed.Finalizer = "integrator-2"
	if _, _, err := f.s.DelegateSwarm(f.ctx, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed repeat err = %v, want ErrConflict", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "s1", Profile: "fake", Brief: "Build level 1", Cwd: "/work"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a task under the swarm's key: err = %v, want ErrConflict", err)
	}
	if got := f.count(`SELECT count(*) FROM tasks`); got != rows {
		t.Fatalf("tasks %d -> %d", rows, got)
	}
	keyless := swarmIn("k1")
	keyless.Brief = "Build level 2"
	keyless.Recent = 10 * 60e9
	first := f.swarm(keyless)
	keyless.Key = "k2"
	if got, outcome, err := f.s.DelegateSwarm(f.ctx, keyless); err != nil || got.ID != first.ID || outcome != DelegateFoundRecent {
		t.Fatalf("keyless repeat = %s %v %v", got.ID, outcome, err)
	}
}

// The caller holds only the parent: its lists, reads by holder, controls and
// references never reach a member.
func TestSwarmCallerSeesOnlyTheParent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	list, _, err := f.s.List(f.ctx, TaskFilter{Originator: "orig"})
	if err != nil || len(list) != 1 || list[0].ID != p.ID {
		t.Fatalf("caller's tasks = %v %v", list, err)
	}
	m := p.Swarm.Members[0]
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: m.TaskID, Reason: "stop"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel of a member: %v, want ErrNotFound", err)
	}
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: m.TaskID, Key: "m1", Text: "hi", WhenBusy: FollowUp}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("message to a member: %v, want ErrNotFound", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "d1", Brief: "go", ContextID: m.ContextID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("continue a member's context: %v, want ErrNotFound", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "d2", Profile: "fake", Brief: "go", Cwd: "/work", ReferenceTaskIDs: []string{m.TaskID}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reference a member: %v, want ErrNotFound", err)
	}
	// The owner sees the members (no originator filter).
	all, _, err := f.s.List(f.ctx, TaskFilter{})
	if err != nil || len(all) != 4 {
		t.Fatalf("owner's tasks = %d %v, want the parent and 3 members", len(all), err)
	}
}

// A swarm parent's context takes no new task: a swarm is always new
// work. Its cancel, message and acceptance are swarm-end.md's.
func TestSwarmParentContextTakesNoNewTask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "d1", Brief: "go", ContextID: p.ContextID}); !errors.Is(err, ErrSwarm) {
		t.Fatalf("continue: %v, want ErrSwarm", err)
	}
	if got := f.get(p.ID); got.State != Submitted || got.CancelRequested {
		t.Fatalf("parent changed: %+v", got)
	}
}

// One workspace for the whole swarm: a new worktree is recorded once and
// every member works in it; without one there is none.
func TestSwarmSharesOneWorkspace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := swarmIn("s1")
	in.Worktree = emptyWorktree("level-1", "")
	p := f.swarm(in)
	if n := f.count(`SELECT count(*) FROM workspaces`); n != 1 {
		t.Fatalf("workspaces = %d, want 1", n)
	}
	if n := f.count(`SELECT count(DISTINCT workspace_id) FROM contexts WHERE workspace_id IS NOT NULL`); n != 1 {
		t.Fatalf("distinct workspaces of the contexts = %d", n)
	}
	if n := f.count(`SELECT count(*) FROM contexts WHERE workspace_id IS NOT NULL`); n != 4 {
		t.Fatalf("contexts in the workspace = %d, want the parent and 3 members", n)
	}
	for _, m := range p.Swarm.Members {
		if s := f.count(`SELECT count(*) FROM sessions WHERE context_id=? AND cwd='/state/worktrees/work/level-1'`, m.ContextID); s != 1 {
			t.Fatalf("member %s session not in the worktree", m.Name)
		}
	}
	// A task that joins the workspace sees the swarm as its parent only: the
	// parent's context among the others, the parent as the running turn.
	m := f.get(p.Swarm.Members[0].TaskID)
	if f.start(f.session(m)) == nil {
		t.Fatal("the member did not start")
	}
	c, err := f.s.Context(f.ctx, p.ContextID)
	if err != nil || c.Workspace == nil {
		t.Fatal(c, err)
	}
	outside := f.delegate("t1", "review", func(d *Delegate) { d.Join = c.Workspace.ID; d.Workspace = c.Workspace.ID })
	oc, err := f.s.Context(f.ctx, outside.ContextID)
	if err != nil || oc.Workspace == nil {
		t.Fatal(oc, err)
	}
	if len(oc.Workspace.Others) != 1 || oc.Workspace.Others[0] != p.ContextID || oc.Workspace.TurnOf != p.ID {
		t.Fatalf("the outside task's workspace = others %v, turn of %s; want only the parent %s", oc.Workspace.Others, oc.Workspace.TurnOf, p.ID)
	}
	open, more, err := f.s.OpenContexts(f.ctx, c.Workspace.ID, 10)
	if err != nil || more != 0 || len(open) != 2 {
		t.Fatalf("open contexts = %v %d %v, want the parent's and the outside task's", open, more, err)
	}
	bare := f.swarm(swarmIn("s2"))
	if n := f.count(`SELECT count(*) FROM contexts c JOIN swarm_members m ON m.context_id=c.id WHERE m.parent_task=? AND c.workspace_id IS NULL`, bare.ID); n != 3 {
		t.Fatalf("members without a workspace = %d, want 3", n)
	}
}

// A member's result, idle and other task notices stay inside the swarm;
// the parent's publication is its one outcome notice, carrying the
// finalizer's report.
func TestSwarmOneOutcomeNoticeAndMemberNoticesInside(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := swarmIn("s1")
	in.Finalizer = "integrator-2" // it starts and reports last
	p := f.swarm(in)
	var fin Member
	for i, m := range p.Swarm.Members {
		mt := f.get(m.TaskID)
		ses := f.session(mt)
		a := f.start(ses)
		if a == nil {
			t.Fatalf("member %s did not start", m.Name)
		}
		if i == 1 {
			f.idle(ses, a)
			continue
		}
		f.report(ses, a, "succeeded", false)
		if m.Finalizer {
			fin = m
		}
	}
	if n := f.count(`SELECT count(*) FROM notices`); n != 0 {
		t.Fatalf("notices of members = %d, want none", n)
	}
	finTask := f.get(fin.TaskID)
	if finTask.State != Completed || finTask.Result == nil {
		t.Fatalf("finalizer = %+v", finTask)
	}
	err := f.s.inTx(f.ctx, func(tx *sql.Tx) error {
		return publishSwarm(f.ctx, tx, p.ID, fin.ContextID, finTask.AttemptID, "succeeded", "")
	})
	if err != nil {
		t.Fatal(err)
	}
	got := f.get(p.ID)
	if got.State != Completed || got.Result == nil || got.Result.AttemptID != finTask.AttemptID || got.Swarm.Publication == nil ||
		got.Swarm.Publication.ContextID != fin.ContextID {
		t.Fatalf("parent after publication = %+v", got)
	}
	ns := f.notices()
	if len(ns) != 1 || ns[0].Kind != NoticeResult || ns[0].TaskID != p.ID || !ns[0].CarriesReport || ns[0].Summary != finTask.Result.Summary ||
		ns[0].Outcome != "succeeded" {
		t.Fatalf("caller's notices = %+v", ns)
	}
	// Its read report delivers the notice, which names no attempt.
	auto := ReadOptions{Automatic: true}
	if l, err := f.s.ReadNotices(f.ctx, "orig", nil, auto); err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if err := f.s.ReportRead(f.ctx, "orig", p.ID, finTask.AttemptID); err != nil {
		t.Fatal(err)
	}
	if l, err := f.s.ReadNotices(f.ctx, "orig", nil, auto); err != nil || len(l) != 0 {
		t.Fatalf("a read swarm report comes again: %+v %v", l, err)
	}
	// The open view of the caller keeps the parent: its report waits for
	// acceptance.
	open, _, err := f.s.List(f.ctx, TaskFilter{Originator: "orig", Open: true})
	if err != nil || len(open) != 1 || open[0].ID != p.ID {
		t.Fatalf("open = %v %v", open, err)
	}
	// A publication never changes and is never written twice.
	err = f.s.inTx(f.ctx, func(tx *sql.Tx) error {
		return publishSwarm(f.ctx, tx, p.ID, fin.ContextID, "", "failed", "again")
	})
	if err == nil {
		t.Fatal("a second publication was written")
	}
	if _, err := f.s.write(`UPDATE swarm_publications SET outcome='failed'`); err == nil {
		t.Fatal("a publication changed")
	}
}

// A publication names a report of a member of its own parent only, or a
// failure with what is known.
func TestSwarmPublicationChecksItsReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	other := f.delegate("t1", "other")
	ses := f.session(other)
	a := f.start(ses)
	f.report(ses, a, "succeeded", false)
	publish := func(contextID, attemptID, outcome string) error {
		return f.s.inTx(f.ctx, func(tx *sql.Tx) error {
			return publishSwarm(f.ctx, tx, p.ID, contextID, attemptID, outcome, "")
		})
	}
	m := p.Swarm.Members[0]
	if err := publish(other.ContextID, a.ID, "succeeded"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}
	if err := publish(m.ContextID, a.ID, "succeeded"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another context's report: %v", err)
	}
	if err := publish(m.ContextID, "", "succeeded"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("success without a report: %v", err)
	}
	if err := publish(m.ContextID, "", "failed"); err != nil {
		t.Fatalf("failure with what is known: %v", err)
	}
	if got := f.get(p.ID); got.State != Failed || got.Result != nil || got.Swarm.Publication.AttemptID != "" {
		t.Fatalf("failed parent = %+v", got)
	}
	var mine []Notice
	for _, n := range f.notices() {
		if n.TaskID == p.ID {
			mine = append(mine, n)
		}
	}
	if len(mine) != 1 || mine[0].Kind != NoticeResult || mine[0].State != Failed || mine[0].CarriesReport {
		t.Fatalf("the parent's notices = %+v", mine)
	}
}

// A publication cites only the result that governs the member's task now:
// not a late result of an attempt that lost authority, not the report of a
// task that a newer task of its context superseded.
func TestSwarmPublicationCitesTheGoverningResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// The finalizer is the third member: the first two members' reports do
	// not end the swarm.
	in := swarmIn("s1")
	in.Finalizer = "integrator-2"
	p := f.swarm(in)
	publish := func(contextID, attemptID, outcome string) error {
		return f.s.inTx(f.ctx, func(tx *sql.Tx) error {
			return publishSwarm(f.ctx, tx, p.ID, contextID, attemptID, outcome, "")
		})
	}
	// Member 0: A ends idle, a follow-up runs B, A's success arrives late,
	// B fails. The member failed with B.
	m := p.Swarm.Members[0]
	mt := f.get(m.TaskID)
	ses := f.session(mt)
	a := f.start(ses)
	f.idle(ses, a)
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: p.ID, TaskID: mt.ID, Key: "again", Text: "go on", WhenBusy: FollowUp}); err != nil {
		t.Fatal(err)
	}
	b := f.start(ses)
	if b == nil {
		t.Fatal("the follow-up did not start")
	}
	f.report(ses, a, "succeeded", true)
	f.report(ses, b, "failed", false)
	if got := f.get(mt.ID); got.State != Failed || got.AttemptID != b.ID {
		t.Fatalf("member = %s at %s, want failed at %s", got.State, got.AttemptID, b.ID)
	}
	if err := publish(m.ContextID, a.ID, "succeeded"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a late result of a past attempt: %v, want ErrNotFound", err)
	}
	// Member 1: its task reported, then a newer task came in its context.
	m1 := p.Swarm.Members[1]
	ses1 := f.session(f.get(m1.TaskID))
	a1 := f.start(ses1)
	f.report(ses1, a1, "succeeded", false)
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: p.ID, Key: "rework", Brief: "again", ContextID: m1.ContextID}); err != nil {
		t.Fatal(err)
	}
	if err := publish(m1.ContextID, a1.ID, "succeeded"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the report of a superseded task: %v, want ErrNotFound", err)
	}
	if got := f.get(p.ID); got.State != Working || got.Swarm.Publication != nil {
		t.Fatalf("parent = %+v", got)
	}
	// The member's governing failure publishes as the parent's failure.
	if err := publish(m.ContextID, b.ID, "failed"); err != nil {
		t.Fatal(err)
	}
	if got := f.get(p.ID); got.State != Failed || got.Result == nil || got.Result.AttemptID != b.ID {
		t.Fatalf("parent = %+v", got)
	}
}

// The parent's notice and acceptance are its own: its notice names no
// member attempt, a member's acceptance (even before the caller's first
// pull) settles neither, the parent's own acceptance settles it, and a
// follow-up's acceptance of it is swarm-end.md's.
// The read-only pending count and the settlement share one condition, and
// the count writes nothing.
func TestSwarmParentHasItsOwnNoticeAndAcceptance(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	published := func(key string) (Task, *Attempt) {
		p := f.swarm(swarmIn(key))
		fin := p.Swarm.Members[0]
		ses := f.session(f.get(fin.TaskID))
		a := f.start(ses)
		f.report(ses, a, "succeeded", false)
		if err := f.s.inTx(f.ctx, func(tx *sql.Tx) error {
			return publishSwarm(f.ctx, tx, p.ID, fin.ContextID, a.ID, "succeeded", "")
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.s.AcceptTask(f.ctx, AcceptIn{TaskID: fin.TaskID}); err != nil {
			t.Fatal(err)
		}
		return p, a
	}
	accept := func(p Task) error {
		_, err := f.s.write(`UPDATE swarm_publications SET accepted_at=? WHERE parent_task=?`, now(), p.ID)
		return err
	}
	// The count, before any pull: 1 after the member's acceptance, 0 after
	// the parent's, and no notice acknowledged by it.
	p1, _ := published("s1")
	if n, err := f.s.PendingFor(f.ctx, "orig", "fake"); err != nil || n != 1 {
		t.Fatalf("pending after the member's acceptance = %d %v, want 1", n, err)
	}
	if err := accept(p1); err != nil {
		t.Fatal(err)
	}
	if n, err := f.s.PendingFor(f.ctx, "orig", "fake"); err != nil || n != 0 {
		t.Fatalf("pending after the parent's acceptance = %d %v, want 0", n, err)
	}
	if n := f.count(`SELECT count(*) FROM notices WHERE acked_at IS NOT NULL`); n != 0 {
		t.Fatalf("the count acknowledged %d notices", n)
	}
	if ns := f.notices(); len(ns) != 0 {
		t.Fatalf("notices after the parent's acceptance = %+v", ns)
	}
	// The pull: the parent's notice survives the member's acceptance.
	p, a := published("s2")
	ns := f.notices()
	if len(ns) != 1 || ns[0].TaskID != p.ID || ns[0].AttemptID != "" || !ns[0].CarriesReport || ns[0].Summary != "did "+a.ID {
		t.Fatalf("caller's notices after the member's acceptance = %+v", ns)
	}
	got := f.get(p.ID)
	if got.Result == nil || got.Result.AcceptedAt != "" {
		t.Fatalf("parent's report = %+v, want not accepted", got.Result)
	}
	if open, _, err := f.s.List(f.ctx, TaskFilter{Originator: "orig", Open: true}); err != nil || len(open) != 1 || open[0].ID != p.ID {
		t.Fatalf("open = %v %v, want the parent", open, err)
	}
	// The parent's own acceptance (branch 3 writes it) settles its notice,
	// once, and is never taken back.
	if err := accept(p); err != nil {
		t.Fatal(err)
	}
	if got := f.get(p.ID); got.Result == nil || got.Result.AcceptedAt == "" {
		t.Fatalf("parent's report = %+v, want accepted", got.Result)
	}
	if ns := f.notices(); len(ns) != 0 {
		t.Fatalf("notices after the parent's acceptance = %+v", ns)
	}
	if err := accept(p); err == nil {
		t.Fatal("the parent was accepted twice")
	}
	if _, err := f.s.write(`UPDATE swarm_publications SET accepted_at=NULL WHERE parent_task=?`, p.ID); err == nil {
		t.Fatal("the parent's acceptance was taken back")
	}
}

// A member is never claimed alone: alone, in a batch with its parent, or by
// a claimer in a chain, it reads as not found and nothing moves. Phase 1
// has no claim of a swarm: the parent reads as not found too.
func TestSwarmMemberIsNotClaimed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.swarm(swarmIn("s1"))
	m := p.Swarm.Members[0]
	for name, ids := range map[string][]string{"alone": {m.TaskID}, "with its parent": {p.ID, m.TaskID}, "the parent": {p.ID}} {
		if _, err := f.s.Claim(f.ctx, "other", ids); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", name, err)
		}
	}
	if _, err := f.s.ClaimFrom(f.ctx, "other", "chain", []string{m.TaskID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("chain: %v, want ErrNotFound", err)
	}
	if got := f.get(p.ID); got.Originator != "orig" {
		t.Fatalf("parent moved to %s", got.Originator)
	}
	if got := f.get(m.TaskID); got.Originator != p.ID {
		t.Fatalf("member moved to %s", got.Originator)
	}
}
