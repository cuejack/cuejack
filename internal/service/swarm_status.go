package service

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// StatusSwarm is a swarm's own row in the owner status: its
// parent task, which has no agent, with its roster. It is in the
// workspace where its members' executors are.
type StatusSwarm struct {
	TaskID    string `json:"taskId"`
	ContextID string `json:"contextId"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	// Accepted: the owner or the caller accepted the swarm's publication.
	Accepted bool `json:"accepted,omitempty"`
	// Verdict is the published report's verdict: the finalizer's, also when
	// its own task's row is gone.
	Verdict string `json:"verdict,omitempty"`
	// Caller is the handle of the session row in this snapshot that
	// started the swarm; "" when that session is not a row here.
	Caller    string `json:"caller,omitempty"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	SwarmRoster
}

// SwarmRoster is what the owner's views show of a swarm beside its
// parent task: the finalizer's name, whether the swarm's work
// ended and waits for its members to stop (Ending), whether its outcome
// carries the finalizer's report (Report), the members in roster order,
// and the counts of members whose executor works and of members that wait
// for the owner.
type SwarmRoster struct {
	Finalizer string        `json:"finalizer"`
	Ending    bool          `json:"ending,omitempty"`
	Report    bool          `json:"report,omitempty"`
	Working   int           `json:"working"`
	Needs     int           `json:"needs"`
	Members   []SwarmMember `json:"members"`
}

// Waits of a swarm member (SwarmMember.Wait).
const (
	// WaitOwner: the member waits for the owner, as the needs selection selects it.
	WaitOwner = "owner"
	// WaitCaller: the member's approval or question waits, and the caller
	// decides it: not an owner need.
	WaitCaller = "caller"
	// WaitUnknown: the member waits, and the read has no current evidence
	// of whom for: an approval only the caller's liveness could decide in
	// the session view, or a wait whose request or state the read did not
	// have.
	WaitUnknown = "unknown"
)

// NeedsOwner is the needs selection for an approval: no agent can decide
// it, or its agent cannot answer it now. attention.Needs and the swarm
// waits read it.
func (a StatusApproval) NeedsOwner() bool { return a.OwnerOnly || !a.AgentAnswers }

// NeedsOwner is the needs selection for a question: in URL mode or
// escalated.
func (q StatusQuestion) NeedsOwner() bool { return q.Mode == "url" || q.Escalated }

// agentAnswers is the agent condition of the needs selection for an
// approval of originator: delivery to it is not held, its window has not
// ended, and the originator is live. live is the roles a status read
// observed live; nil when the read observed none (the session view, which
// writes nothing). known is false when only liveness could decide it.
func (s *Service) agentAnswers(originator string, live map[string]bool, settings task.Settings, ended bool) (answers, known bool) {
	if ended || !s.delivers(settings, originator) {
		return false, true
	}
	if live == nil {
		return false, false
	}
	return live[originator], true
}

// settingsRead reads the settings when a decision needs them.
type settingsRead func() (task.Settings, error)

// strength orders waits: the owner's before one that cannot be decided now,
// before the caller's, before none.
func strength(wait string) int {
	return slices.Index([]string{"", WaitCaller, WaitUnknown, WaitOwner}, wait)
}

// taskNeed is a task's strongest wait and the oldest request that has it.
type taskNeed struct {
	wait    string
	request TaskRequest
	// close is TaskWait.Close.
	close string
}

// or is n, or the need of request r with wait when that is stronger, or as
// strong and older by two known times.
func (n taskNeed) or(wait string, r TaskRequest) taskNeed {
	if d := strength(wait) - strength(n.wait); d > 0 || d == 0 && r.CreatedAt != "" && r.CreatedAt < n.request.CreatedAt {
		return taskNeed{wait: wait, request: r}
	}
	return n
}

// unresolved is n, or the owner's resolution of work that is unknown since at;
// close is the context to close when no host can resolve it.
func (n taskNeed) unresolved(at, close string) taskNeed {
	r := TaskRequest{Kind: task.NoticeUncertain, CreatedAt: at}
	if n = n.or(WaitOwner, r); n.request == r {
		n.close = close
	}
	return n
}

// approvalWait is whom pending approval a waits for by the needs
// selection: WaitUnknown when only the caller's liveness could decide it and
// the read observed none (live nil), or when the settings it needs cannot be
// read.
func (s *Service) approvalWait(a task.Approval, live map[string]bool, settings settingsRead, ended bool) string {
	if a.OwnerOnly || ended {
		return WaitOwner
	}
	set, err := settings()
	if err != nil {
		return WaitUnknown
	}
	switch answers, known := s.agentAnswers(a.Originator, live, set, ended); {
	case !known:
		return WaitUnknown
	case !answers:
		return WaitOwner
	}
	return WaitCaller
}

// questionWait is whom pending question q waits for by the needs selection.
func questionWait(q task.Question) string {
	if (StatusQuestion{Mode: q.Mode, Escalated: q.Escalated}).NeedsOwner() {
		return WaitOwner
	}
	return WaitCaller
}

// requestWaits is each task's need from its pending requests, for a read
// that writes nothing: no session is observed and no window end is kept.
func (s *Service) requestWaits(ctx context.Context, requests task.MemberRequests) map[string]taskNeed {
	var waiting []pending
	for _, a := range requests.Approvals {
		waiting = append(waiting, pending{a.ID, a.CreatedAt})
	}
	settings, ended := s.settingsOnce(ctx), s.approvalsSeen.peek(waiting, s.now())
	out := map[string]taskNeed{}
	for _, a := range requests.Approvals {
		out[a.TaskID] = out[a.TaskID].or(s.approvalWait(a, nil, settings, ended[a.ID]), TaskRequest{Kind: task.NoticeApproval, ID: a.ID, CreatedAt: a.CreatedAt})
	}
	for _, q := range requests.Questions {
		out[q.TaskID] = out[q.TaskID].or(questionWait(q), TaskRequest{Kind: task.NoticeQuestion, ID: q.ID, CreatedAt: q.CreatedAt})
	}
	for _, u := range requests.Unresolved {
		out[u.TaskID] = out[u.TaskID].unresolved(u.Since, u.Close)
	}
	if requests.Cut {
		// A request that is not there may be the owner's.
		for id, n := range out {
			if n.wait == WaitCaller {
				n.wait = WaitUnknown
				out[id] = n
			}
		}
	}
	return out
}

// settingsOnce reads the settings at the first need, once.
func (s *Service) settingsOnce(ctx context.Context) settingsRead {
	return sync.OnceValues(func() (task.Settings, error) { return s.store.Settings(ctx) })
}

// publicNeeds gives each listed task (rows, in the order of list) its wait,
// the request it is shown by and how many more are open, as the caller knows
// the task: a swarm's parent waits for what its members wait for. It is asked
// over every open request. known is false when it could not be read: that says
// nothing of any task (taskWait: unknown). over names the tasks that only a
// request kept open which nobody can answer or which ended: signed ones, and
// ones that wait for a request whose session closes.
func (s *Service) publicNeeds(ctx context.Context, list []task.Task, rows []Task) (over map[string]bool, known bool) {
	ids := make([]string, len(list))
	for i, t := range list {
		ids[i] = t.ID
	}
	needs, err := s.store.PublicNeedsOf(ctx, ids)
	var by map[string]taskNeed
	if err == nil {
		by = s.requestWaits(ctx, needs.MemberRequests)
	}
	over = map[string]bool{}
	for i, t := range list {
		n, count := by[t.ID], needs.Counts[t.ID]
		rows[i].Wait = taskWait(t.State, t.Reason, TaskWait{For: n.wait}).For
		if n.wait != "" {
			rows[i].Request, rows[i].RequestsMore = &n.request, count-1
			continue
		}
		asks := t.State == task.InputRequired && (t.Reason == task.ReasonApproval || t.Reason == task.ReasonQuestion)
		if r := rows[i].Report; r != nil && r.AcceptedAt != "" && task.Terminal(t.State) || asks && needs.Ending[t.ID] {
			over[t.ID] = true
		}
	}
	return over, err == nil
}

// OwnerNeed is one item of a status that the owner needs selection
// selects: an approval, a question, or a task placed under an agent row
// (Handle) whose turn has no known end (Unresolved). Exactly one is set.
type OwnerNeed struct {
	Approval *StatusApproval
	Question *StatusQuestion
	Task     *StatusTask
	Handle   string
}

// TaskID is the task the need is for.
func (n OwnerNeed) TaskID() string {
	switch {
	case n.Approval != nil:
		return n.Approval.TaskID
	case n.Question != nil:
		return n.Question.TaskID
	}
	return n.Task.TaskID
}

// OwnerNeeds is the needs selection of st's approvals, questions and
// placed tasks, in that order: the walk that attention.Needs reads.
func (st *Status) OwnerNeeds() []OwnerNeed {
	var out []OwnerNeed
	for i := range st.Approvals {
		if st.Approvals[i].NeedsOwner() {
			out = append(out, OwnerNeed{Approval: &st.Approvals[i]})
		}
	}
	for i := range st.Questions {
		if st.Questions[i].NeedsOwner() {
			out = append(out, OwnerNeed{Question: &st.Questions[i]})
		}
	}
	st.eachTask(func(handle string, t *StatusTask) {
		if t.Unresolved {
			out = append(out, OwnerNeed{Task: t, Handle: handle})
		}
	})
	return out
}

// eachTask calls f for each task placed under an agent row of st, with the
// row's handle.
func (st *Status) eachTask(f func(handle string, t *StatusTask)) {
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				for i := range a.Tasks {
					f(a.Handle, &a.Tasks[i])
				}
			}
		}
	}
}

// swarmRoster is the roster of swarm v: its members in order, each with
// v's state, its executor as agents has it (a member whose executor is not
// there has no harness, status or step), and its wait from wait, which may
// also take the member's state from the read that has the waits.
func swarmRoster(v *task.SwarmView, agents map[string]StatusAgent, wait func(*SwarmMember)) SwarmRoster {
	out := SwarmRoster{Ending: v.Ending, Members: make([]SwarmMember, 0, len(v.Members))}
	if p := v.Publication; p != nil {
		out.Report = p.AttemptID != ""
	}
	for _, m := range v.Members {
		sm := SwarmMember{Name: m.Name, Role: Title(m.Role), Finalizer: m.Finalizer, ContextID: m.ContextID, Handle: m.Handle,
			Provider: m.Provider, Profile: m.Profile, TaskID: m.TaskID, State: m.State, Reason: m.Reason, UpdatedAt: m.UpdatedAt}
		if m.Finalizer {
			out.Finalizer = m.Name
		}
		if a, ok := agents[m.Handle]; ok && m.Handle != "" {
			sm.Harness, sm.Status, sm.Step = a.Harness, a.Status, a.Step
		}
		if m.TaskID != "" {
			wait(&sm)
		}
		if sm.Status == task.StatusWorking {
			out.Working++
		}
		if sm.Wait == WaitOwner {
			out.Needs++
		}
		out.Members = append(out.Members, sm)
	}
	return out
}

// statusWaits is the members' waits of status st, from what st shows: a
// member is WaitOwner only when st.OwnerNeeds has an item for its task, so
// an owner wait always has its record in the same status; WaitCaller when
// an approval or question of its task in st is the caller's; else
// WaitUnknown when it waits. Its state is its task's row placed in st; a
// member whose task is not placed (its executor is not shown) keeps the
// swarm read's state.
func statusWaits(st *Status) func(*SwarmMember) {
	waits := st.requestedWaits()
	placed := map[string]StatusTask{}
	st.eachTask(func(_ string, t *StatusTask) { placed[t.TaskID] = *t })
	return func(sm *SwarmMember) {
		if t, ok := placed[sm.TaskID]; ok {
			sm.State, sm.Reason, sm.UpdatedAt = t.State, t.Reason, t.UpdatedAt
		}
		if w, ok := waits[sm.TaskID]; ok {
			sm.waitFor(w)
		} else if sm.State == task.InputRequired {
			sm.Wait = WaitUnknown
		}
	}
}

// waitFor gives m its wait, and as its reason what that wait is for.
func (m *SwarmMember) waitFor(w TaskWait) {
	m.Wait, m.Reason = w.For, cmp.Or(w.Reason, m.Reason)
}

// TaskWait is the one request that a task waits by, of all that are open: the
// owner's before the caller's, then the oldest. For is who decides it
// (WaitOwner, WaitCaller, WaitUnknown; "" when the task waits for nobody),
// Reason its kind (task.ReasonApproval, ReasonQuestion or
// ReasonOwnerResolution), also after the task's report. ID is the request's (a
// resolution's is the task's) and Line what it asks; a request that the read
// does not have has neither.
type TaskWait struct {
	For    string `json:"for"`
	Reason string `json:"reason,omitempty"`
	ID     string `json:"id,omitempty"`
	Line   string `json:"line,omitempty"`
	// Close is, for work that no host can resolve, the context whose close
	// ends it (StatusTask.Close).
	Close string `json:"close,omitempty"`
}

// requestedWaits is what st's own requests and resolutions say of each task,
// by the needs selection.
func (st *Status) requestedWaits() map[string]TaskWait {
	by, lines := map[string]taskNeed{}, map[string]string{}
	add := func(id string, owner bool, r TaskRequest) {
		wait := WaitCaller
		if owner {
			wait = WaitOwner
		}
		by[id] = by[id].or(wait, r)
	}
	for _, a := range st.Approvals {
		add(a.TaskID, a.NeedsOwner(), TaskRequest{Kind: task.NoticeApproval, ID: a.ID, CreatedAt: a.CreatedAt})
		lines[a.ID] = a.line()
	}
	for _, q := range st.Questions {
		add(q.TaskID, q.NeedsOwner(), TaskRequest{Kind: task.NoticeQuestion, ID: q.ID, CreatedAt: q.CreatedAt})
		lines[q.ID] = q.Summary
	}
	st.eachTask(func(_ string, t *StatusTask) {
		if t.Unresolved {
			by[t.TaskID] = by[t.TaskID].unresolved(t.UpdatedAt, t.Close)
		}
	})
	return asWaits(by, lines)
}

// line is what a asks on one line; its detail has a line for each field.
func (a StatusApproval) line() string { return cmp.Or(delivery.DetailLine(a.Detail), a.Summary) }

// asWaits are the waits by needs; lines is what each request asks.
func asWaits(needs map[string]taskNeed, lines map[string]string) map[string]TaskWait {
	out := map[string]TaskWait{}
	for id, n := range needs {
		w := TaskWait{For: n.wait, Reason: n.request.Kind, ID: n.request.ID, Line: lines[n.request.ID], Close: n.close}
		if w.Reason == task.NoticeUncertain {
			w.Reason, w.ID = task.ReasonOwnerResolution, id
		}
		out[id] = w
	}
	return out
}

// TaskWaits is the request that each task of st waits by.
func (st *Status) TaskWaits() map[string]TaskWait {
	out := st.requestedWaits()
	st.eachTask(func(_ string, t *StatusTask) {
		if w := taskWait(t.State, t.Reason, out[t.TaskID]); w.For != "" {
			out[t.TaskID] = w
		}
	})
	return out
}

// taskWait is the wait of a task in state and reason whose requests and
// resolution in the read gave w. A request that the read does not have waits
// for nobody known.
func taskWait(state, reason string, w TaskWait) TaskWait {
	if w.For == "" && state == task.InputRequired && (reason == task.ReasonApproval || reason == task.ReasonQuestion) {
		return TaskWait{For: WaitUnknown, Reason: reason}
	}
	return w
}

// statusSwarms gives each parent task of the snapshot its row in the
// workspace that holds its members' executors (the finalizer's first). A
// swarm none of whose executors is shown is left out; a live one is
// counted in unplaced, as a task whose agent is not shown. out has its
// rows, approvals and questions: the waits read them (statusWaits).
func statusSwarms(out *Status, parents []task.StatusTask, views map[string]*task.SwarmView, sessions map[string]string, agents map[string]StatusAgent) (unplaced int) {
	type at struct{ repo, ws int }
	where := map[string]at{}
	for i, r := range out.Repositories {
		for j, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Kind == task.KindExecutor {
					where[a.Handle] = at{i, j}
				}
			}
		}
	}
	wait := statusWaits(out)
	for _, t := range parents {
		v := views[t.ID]
		if v == nil {
			continue
		}
		place, found := at{}, false
		for _, m := range v.Members {
			if p, ok := where[m.Handle]; ok && m.Handle != "" && (!found || m.Finalizer) {
				place, found = p, true
			}
		}
		if !found {
			// Live: open, or a publication with a report not
			// accepted for a parent.
			p := v.Publication
			if !task.Terminal(t.State) || (p != nil && p.AttemptID != "" && p.AcceptedAt == "") {
				unplaced++
			}
			continue
		}
		row := StatusSwarm{TaskID: t.ID, ContextID: t.ContextID, Title: t.Title, State: t.State, Reason: t.Reason, Caller: sessions[v.Originator],
			CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, SwarmRoster: swarmRoster(v, agents, wait)}
		if row.Title == "" {
			row.Title = Title(t.Brief)
		}
		if p := v.Publication; p != nil {
			row.Accepted, row.Verdict = p.AcceptedAt != "", p.Verdict
		}
		w := &out.Repositories[place.repo].Workspaces[place.ws]
		w.Swarms = append(w.Swarms, row)
	}
	return unplaced
}

// doneToday counts the work done since the owner's local midnight
// : this daemon's zone, as Usage's days.
func (s *Service) doneToday(ctx context.Context) (int, error) {
	now := s.now().In(time.Local)
	return s.store.DoneSince(ctx, time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local))
}

// sessionWaits gives each of a role's open tasks its wait and a swarm parent
// its roster: the members' executors as the status shows them (read from the
// ledger: an executor is never observed live). The waits come from the
// pending requests of the tasks and members, read together by task id. The
// read writes nothing, so it observes no session: an approval that only the
// caller's liveness could decide is unknown; an owner-only one, one whose
// delivery is held and one whose window has ended (read, not kept) are the
// owner's.
func (s *Service) sessionWaits(ctx context.Context, tasks []SessionTask) error {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.TaskID
	}
	rosters, waits, err := s.swarmRosters(ctx, ids, ids)
	if err != nil {
		return err
	}
	for i := range tasks {
		t := &tasks[i]
		w := taskWait(t.State, t.Reason, waits[t.TaskID])
		t.Swarm, t.Wait, t.WaitFor = rosters[t.TaskID], w.For, w.Reason
	}
	return nil
}

// swarmRosters are the rosters of the swarm parents among ids, and the waits
// of their members and of the tasks own, all from one read of their open requests.
func (s *Service) swarmRosters(ctx context.Context, ids, own []string) (map[string]*SwarmRoster, map[string]TaskWait, error) {
	views, err := s.store.SwarmViews(ctx, ids)
	if err != nil || len(views) == 0 && len(own) == 0 {
		return nil, nil, err
	}
	tasks := slices.Clone(own)
	var execs []task.Agent
	for _, v := range views {
		for _, m := range v.Members {
			if m.TaskID != "" {
				tasks = append(tasks, m.TaskID)
			}
			if m.Handle == "" {
				continue
			}
			// A member whose executor row is gone shows without its
			// executor's facts, as in the status.
			a, err := s.store.AgentByHandle(ctx, m.Handle)
			switch {
			case errors.Is(err, task.ErrNotFound):
				continue
			case err != nil:
				return nil, nil, err
			}
			execs = append(execs, a)
		}
	}
	pass := harness.NewPass()
	defer pass.Close()
	observed, err := s.observe(ctx, pass, execs, false)
	if err != nil {
		return nil, nil, err
	}
	agents := map[string]StatusAgent{}
	for _, a := range execs {
		agents[a.Handle] = s.statusAgent(a, observed[a.Handle], nil)
	}
	requests, err := s.store.MemberRequestsOf(ctx, tasks)
	if err != nil {
		return nil, nil, err
	}
	lines := map[string]string{} // by request
	for _, a := range requests.Approvals {
		lines[a.ID] = statusApproval(a, "").line()
	}
	for _, q := range requests.Questions {
		lines[q.ID] = oneLine(clean(q.Message, 512))
	}
	waits := asWaits(s.requestWaits(ctx, requests), lines)
	rosters := map[string]*SwarmRoster{}
	for id, v := range views {
		r := swarmRoster(v, agents, func(sm *SwarmMember) {
			w := taskWait(sm.State, sm.Reason, waits[sm.TaskID])
			waits[sm.TaskID] = w
			sm.waitFor(w)
		})
		rosters[id] = &r
	}
	return rosters, waits, nil
}

// PageFacts are what the owner's page of a task draws beside the task, of the
// same read: Waits and ActivityAt (the last activity) of the task and of a
// swarm's members, by task, and a parent's roster.
type PageFacts struct {
	Waits      map[string]TaskWait `json:"waits"`
	ActivityAt map[string]string   `json:"activityAt"`
	Swarm      *SwarmRoster        `json:"swarm,omitempty"`
	// Finalizer: the task is of a swarm's finalizer.
	Finalizer bool `json:"finalizer,omitempty"`
	// Executor is the handle of the task's executor, whose conversation can be
	// read; "" for a task without one (a swarm's parent, a session's task).
	Executor string `json:"executor,omitempty"`
}

// pageFacts reads the page facts of t.
func (s *Service) pageFacts(ctx context.Context, t task.Task) (*PageFacts, error) {
	rosters, waits, err := s.swarmRosters(ctx, []string{t.ID}, []string{t.ID})
	if err != nil {
		return nil, err
	}
	waits[t.ID] = taskWait(t.State, t.Reason, waits[t.ID])
	// A task without a timed line counts from its last change, as on Home.
	updated := map[string]string{t.ID: t.UpdatedAt}
	out := &PageFacts{Waits: waits, Swarm: rosters[t.ID], Executor: t.Executor}
	if out.Swarm != nil {
		for _, m := range out.Swarm.Members {
			updated[m.TaskID] = m.UpdatedAt
		}
	}
	at, err := s.store.ActivityTimes(ctx, slices.Collect(maps.Keys(updated)))
	if err != nil {
		return nil, err
	}
	maps.Copy(updated, at)
	out.ActivityAt = updated
	out.Finalizer, err = s.store.IsFinalizer(ctx, t.ContextID)
	return out, err
}
