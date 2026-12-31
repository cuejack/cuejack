package service

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// statusSwarm is the one swarm row of st and its workspace.
func statusSwarm(t *testing.T, st Status) (StatusSwarm, StatusWorkspace) {
	t.Helper()
	var rows []StatusSwarm
	var at StatusWorkspace
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, sw := range w.Swarms {
				rows, at = append(rows, sw), w
			}
		}
	}
	if len(rows) != 1 {
		t.Fatalf("swarm rows = %+v", rows)
	}
	return rows[0], at
}

// waitsOf is each member's wait by name.
func waitsOf(r SwarmRoster) map[string]string {
	out := map[string]string{}
	for _, m := range r.Members {
		out[m.Name] = m.Wait
	}
	return out
}

// A swarm is its parent's own row in the workspace of its members'
// executors, with its title, state, caller, finalizer and the roster in
// order; the members stay the executors' rows they are. A member's wait
// is the owner's needs selection: an approval its live caller can answer is the
// caller's, an escalated one the owner's. The session view gives the
// caller's open parent the same roster; an approval that only the
// caller's liveness could decide is unknown there.
func TestStatusSwarmRowAndSessionRoster(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	handles := peers(t, svc, names, map[string]string{"lead": "lead"})
	report(t, svc, "lead", 1, `{"turnId":"turn-1","running":false,"ended":"end_turn"}`)
	in := swarmRequest(t, "s1")
	in.Originator = "pull:lead"
	p := recordSwarm(t, s, in, nil)
	m := p.Swarm.Members // modeler, integrator-1 (finalizer), integrator-2
	askApproval(t, s, Task{ID: m[0].TaskID, ContextID: m[0].ContextID})
	escalated := askApproval(t, s, Task{ID: m[2].TaskID, ContextID: m[2].ContextID})
	if _, err := svc.Decide(ctx, Agent, escalated, DecideRequest{Originator: "pull:lead", Escalate: true, Reason: "the owner decides"}); err != nil {
		t.Fatal(err)
	}

	// The caller's list names the parent: it waits for what its members wait
	// for, the owner first.
	page, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "pull:lead"})
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(page.Tasks, func(t Task) bool { return t.ID == p.ID }); i < 0 || page.Tasks[i].Wait != WaitOwner {
		t.Fatalf("the parent on the caller's list: %d, %+v", i, page.Tasks)
	}
	// No status read has selected the modeler's approval yet.
	view := func() SwarmRoster {
		t.Helper()
		v, err := svc.SessionView(ctx, Owner, SessionViewRequest{Sessions: []string{"lead"}})
		if err != nil || len(v.Sessions) != 1 || len(v.Sessions[0].Tasks) != 1 || v.Sessions[0].Tasks[0].Swarm == nil {
			t.Fatalf("session view = %+v %v", v, err)
		}
		return *v.Sessions[0].Tasks[0].Swarm
	}
	if w := waitsOf(view()); w["modeler"] != WaitUnknown || w["integrator-2"] != WaitOwner || w["integrator-1"] != "" {
		t.Fatalf("waits before a status read = %v", w)
	}

	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	row, ws := statusSwarm(t, st)
	if row.TaskID != p.ID || row.ContextID != p.ContextID || row.Title != "Build level 1" || row.State != task.InputRequired ||
		row.Caller != handles["lead"] || row.Finalizer != "integrator-1" || row.Needs != 1 || row.Ending || row.Report || row.Accepted {
		t.Fatalf("swarm row = %+v", row)
	}
	names2 := []string{}
	for _, mm := range row.Members {
		names2 = append(names2, mm.Name)
	}
	if len(row.Members) != 3 || names2[0] != "modeler" || names2[1] != "integrator-1" || names2[2] != "integrator-2" ||
		row.Members[0].Role != "hero model" || !row.Members[1].Finalizer || row.Members[0].Handle != m[0].Handle ||
		row.Members[0].Harness == "" || row.Members[0].State != task.InputRequired || row.Members[0].TaskID != m[0].TaskID {
		t.Fatalf("roster = %+v", row.Members)
	}
	if w := waitsOf(row.SwarmRoster); w["modeler"] != WaitCaller || w["integrator-2"] != WaitOwner || w["integrator-1"] != "" {
		t.Fatalf("status waits = %v", w)
	}
	// One selection: the owner needs of the members are the needs selection's.
	owner := 0
	for _, a := range st.Approvals {
		if a.NeedsOwner() {
			owner++
		}
	}
	if owner != row.Needs {
		t.Fatalf("owner approvals %d, swarm needs %d", owner, row.Needs)
	}
	// The members stay their executors' rows, in the swarm's workspace.
	members := 0
	for _, a := range ws.Agents {
		for _, tk := range a.Tasks {
			if tk.Swarm == p.ID {
				members++
			}
		}
	}
	if members != 3 {
		t.Fatalf("member rows in the swarm's workspace = %d", members)
	}
	// The session view keeps no status decision: the live caller's
	// approval stays unknown there.
	if w := waitsOf(view()); w["modeler"] != WaitUnknown || w["integrator-2"] != WaitOwner {
		t.Fatalf("session waits after a status read = %v", w)
	}
	// The parent's own page has that same roster in its one read, with each
	// member's reason, request and last activity; an agent's read has none.
	d, err := svc.Task(ctx, Owner, p.ID, TaskQuery{})
	if err != nil || d.Page == nil || !reflect.DeepEqual(*d.Page.Swarm, view()) {
		t.Fatalf("the parent's page facts = %+v %v", d.Page, err)
	}
	if w := d.Page.Waits[m[2].TaskID]; w.For != WaitOwner || w.Reason != task.ReasonApproval || w.ID != escalated {
		t.Fatalf("the escalated request on the page = %+v", w)
	}
	if w := d.Page.Waits[m[0].TaskID]; w.For != WaitUnknown || w.ID == "" || d.Page.Swarm.Members[0].Reason != task.ReasonApproval || d.Page.ActivityAt[m[0].TaskID] == "" {
		t.Fatalf("the modeler on the page = %+v, %+v", w, d.Page)
	}
	if own, err := svc.Task(ctx, Owner, m[2].TaskID, TaskQuery{}); err != nil || own.Page.Swarm != nil || own.Page.Waits[m[2].TaskID].ID != escalated {
		t.Fatalf("a member's page facts = %+v %v", own.Page, err)
	}
	if d, err := svc.Task(ctx, Agent, p.ID, TaskQuery{Originator: "pull:lead"}); err != nil || d.Page != nil {
		t.Fatalf("an agent's read has page facts: %+v %v", d.Page, err)
	}
	if r := view(); r.Finalizer != "integrator-1" || len(r.Members) != 3 || r.Members[0].Role != "hero model" {
		t.Fatalf("session roster = %+v", r)
	}

	// A member's step is a hint outside the revision, as an agent's is.
	sent := st.Revision
	st.Revision = "" // as when the service hashed it
	row, _ = statusSwarm(t, st)
	row.Members[0].Step = "Run make test" // the snapshot's own list
	if again, _ := statusSwarm(t, st); again.Members[0].Step != "Run make test" || mustRevision(t, st) != sent {
		t.Fatal("the first member's step moved the revision")
	}
}

// Of a task's open requests one is what it waits by: the owner's before the
// caller's, also of another kind, then the oldest. The status, the roster and
// the owner's read of the parent and of the member name the same one.
func TestTaskWaitsByOneRequest(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"lead": "lead"})
	report(t, svc, "lead", 1, `{"turnId":"turn-1","running":false,"ended":"end_turn"}`)
	in := swarmRequest(t, "s1")
	in.Originator = "pull:lead"
	p := recordSwarm(t, s, in, nil)
	more := func(m task.Member, obs ...task.Observation) task.MemberRequests {
		t.Helper()
		askApproval(t, s, Task{ID: m.TaskID, ContextID: m.ContextID})
		c, err := s.Context(ctx, m.ContextID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Import(ctx, c.SessionID, 2, 2+int64(len(obs)), obs); err != nil {
			t.Fatal(err)
		}
		r, err := s.MemberRequestsOf(ctx, []string{m.TaskID})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	mixed, two := p.Swarm.Members[0], p.Swarm.Members[2]
	link := more(mixed, task.Observation{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "q", Mode: "url", Message: "Visit to confirm", URL: "https://example.com", OutsideTurn: true}})
	approval := func(host string) task.Observation {
		return task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: host, ToolCall: []byte(`{"title":"Run ` + host + `"}`),
			Options: []byte(`[{"optionId":"y","kind":"allow_once"},{"optionId":"n","kind":"reject_once"}]`)}}
	}
	twice := more(two, approval("second"), approval("third"))
	if len(link.Questions) != 1 || len(twice.Approvals) != 3 {
		t.Fatalf("the requests: %+v, %+v", link, twice)
	}
	if _, err := svc.Decide(ctx, Agent, twice.Approvals[1].ID, DecideRequest{Originator: "pull:lead", Escalate: true, Reason: "the owner decides"}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	row, _ := statusSwarm(t, st)
	parent, err := svc.Task(ctx, Owner, p.ID, TaskQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range map[int]TaskWait{0: {For: WaitOwner, Reason: task.ReasonQuestion, ID: link.Questions[0].ID, Line: "Visit to confirm"},
		2: {For: WaitOwner, Reason: task.ReasonApproval, ID: twice.Approvals[1].ID, Line: "Run second"}} {
		m := row.Members[i]
		own, err := svc.Task(ctx, Owner, m.TaskID, TaskQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if got := st.TaskWaits()[m.TaskID]; got != want || parent.Page.Waits[m.TaskID] != want || own.Page.Waits[m.TaskID] != want {
			t.Errorf("%s waits by %+v on Home, %+v and %+v on the pages, want %+v", m.Name, got, parent.Page.Waits[m.TaskID], own.Page.Waits[m.TaskID], want)
		}
		if on := parent.Page.Swarm.Members[i]; m.Wait != want.For || m.Reason != want.Reason || on.Wait != want.For || on.Reason != want.Reason {
			t.Errorf("%s in the rosters: %+v, %+v", m.Name, m, on)
		}
	}
}

// A bounded reader keeps a swarm row while one of its members' executors
// stays, and counts a row it leaves out in notShown.swarms; its title is
// cut as a task's.
func TestStatusSwarmFitsWithItsMembers(t *testing.T) {
	t.Parallel()
	long := ""
	for range 120 {
		long += "x"
	}
	exec := func(h, id string) StatusAgent {
		return StatusAgent{Handle: h, Kind: task.KindExecutor, Status: task.StatusWorking,
			Tasks: []StatusTask{{TaskID: id, State: task.Working, Title: "t", CreatedAt: "2026-12-16T10:00:00Z"}}}
	}
	st := Status{Repositories: []StatusRepository{{Repository: "/r", Workspaces: []StatusWorkspace{{Kind: WorkspaceWorktree, Path: "/r/w",
		Agents: []StatusAgent{exec("a-1", "task_a"), exec("b-1", "task_b")},
		Swarms: []StatusSwarm{{TaskID: "task_p", Title: long, State: task.Working,
			SwarmRoster: SwarmRoster{Finalizer: "a", Members: []SwarmMember{{Name: "a", Handle: "a-1"}, {Name: "b", Handle: "b-1"}}}}}}}}}}
	cut := newStatusCut(st)
	none := cut.keep(0)
	if none.NotShown == nil || none.NotShown.Swarms != 1 {
		t.Fatalf("no unit: %+v", none.NotShown)
	}
	one := cut.keep(1)
	if row, _ := statusSwarm(t, one); row.TaskID != "task_p" || one.NotShown == nil || one.NotShown.Swarms != 0 {
		t.Fatalf("one member kept: %+v", one)
	}
	short := ShortTitles(st)
	if row, _ := statusSwarm(t, short); len([]rune(row.Title)) != shortTitle {
		t.Fatalf("short title = %q", row.Title)
	}
	if row, _ := statusSwarm(t, st); row.Title != long {
		t.Fatal("ShortTitles changed the snapshot")
	}
}

// The status counts the work done since local midnight: an accepted
// report counts, one not accepted does not.
func TestStatusDoneToday(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "me", "done")
	ses := started(t, s, tk)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "ok"}},
		task.Observation{Kind: task.ObsTurnEnd})
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || st.DoneToday != 0 {
		t.Fatalf("before the acceptance: %d %v", st.DoneToday, err)
	}
	if _, err := svc.Accept(ctx, Agent, tk.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	after, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || after.DoneToday != 1 || after.Revision == st.Revision {
		t.Fatalf("after the acceptance: %d %v", after.DoneToday, err)
	}
}

// A swarm in a plain directory outside every repository stands in the
// project of its caller, as a single task there does, while the directory
// has only the members of one caller's swarms and that caller has a row in a
// project outside the Lobby.
func TestStatusSwarmFolderJoinsCallerProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openRoster(t, pullFake{names: &sync.Map{}})
	repo := gitRepo(t)
	register := func(originator, cwd string) {
		t.Helper()
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: originator, Waiter: "w", Cwd: cwd}); err != nil {
			t.Fatal(err)
		}
	}
	register("pull:s1", repo)
	register("pull:s2", repo)
	register("pull:lobby", t.TempDir())
	swarm := func(originator, key, cwd string) task.Task {
		t.Helper()
		in := swarmRequest(t, key)
		in.Originator, in.Cwd = originator, cwd
		return recordSwarm(t, s, in, nil)
	}
	type at struct {
		repo  StatusRepository
		ws    StatusWorkspace
		swarm StatusSwarm
	}
	read := func() map[string]at {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]at{}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				for _, sw := range w.Swarms {
					out[sw.TaskID] = at{r, w, sw}
				}
			}
		}
		return out
	}
	project := worktree.Repository(ctx, repo)
	inProject := func(what string, got at, dir string) {
		t.Helper()
		if got.repo.Repository != project || got.repo.Kind != RepositoryGit || got.ws.Lobby || got.ws.Title != filepath.Base(dir) || got.swarm.Caller == "" || len(got.ws.Agents) != 3 {
			t.Fatalf("%s: %q %s, workspace %+v", what, got.repo.Repository, got.repo.Kind, got.ws)
		}
	}
	inLobby := func(what string, got at) {
		t.Helper()
		if got.swarm.TaskID == "" || got.repo.Repository == project || !got.ws.Lobby {
			t.Fatalf("%s: %q, workspace %+v", what, got.repo.Repository, got.ws)
		}
	}

	own, shared, beside := t.TempDir(), t.TempDir(), t.TempDir()
	owned := swarm("pull:s1", "owned", own)
	orphan := swarm("pull:nobody", "orphan", t.TempDir())
	lobby := swarm("pull:lobby", "lobbied", t.TempDir())
	first, second := swarm("pull:s1", "first", shared), swarm("pull:s2", "second", shared)
	// A session that works in the directory keeps it in the Lobby.
	register("pull:chat", beside)
	joined := swarm("pull:s1", "joined", beside)
	got := read()
	inProject("one caller", got[owned.ID], own)
	inLobby("a caller without a row", got[orphan.ID])
	inLobby("a caller in the Lobby", got[lobby.ID])
	inLobby("two callers, the first", got[first.ID])
	inLobby("two callers, the second", got[second.ID])
	inLobby("beside a session", got[joined.ID])

	// Its end changes nothing until the owner accepts it.
	m := owned.Swarm.Members[1]
	newJournal(t, s).report(Task{ID: m.TaskID, ContextID: m.ContextID}, outputs.Typed{})
	got = read()
	inProject("ended", got[owned.ID], own)
	if !got[owned.ID].swarm.Report {
		t.Fatalf("no report: %+v", got[owned.ID].swarm)
	}
}
