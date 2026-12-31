package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/capability"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Roster scopes. ScopeAll (other devices) is not covered yet: it lists
// this machine and names the gap.
const (
	ScopeRepository = "repository"
	ScopeMachine    = "machine"
	ScopeAll        = "all"
)

// observeTimeout bounds the live reads (Codex thread/read and
// thread/loaded/list) one roster call makes.
const observeTimeout = 3 * time.Second

type liveBudgetKey struct{}

type liveBudget struct {
	end   time.Time
	phase time.Duration
}

// withLiveBudget makes every live read under ctx end by end, and each phase
// within phase in place of observeTimeout: one budget for all the reads of a
// request (a status read's snapshots).
func withLiveBudget(ctx context.Context, end time.Time, phase time.Duration) context.Context {
	return context.WithValue(ctx, liveBudgetKey{}, liveBudget{end, phase})
}

// live bounds one phase of live plugin reads (enumeration, observation)
// to observeTimeout, or to the request's live budget if it has one. A read
// that runs out of time leaves its session unverifiable or names it in
// notCovered; the ledger reads around it keep ctx.
func live(ctx context.Context) (context.Context, context.CancelFunc) {
	end := time.Now().Add(observeTimeout)
	if b, ok := ctx.Value(liveBudgetKey{}).(liveBudget); ok {
		if end = time.Now().Add(b.phase); b.end.Before(end) {
			end = b.end
		}
	}
	return context.WithDeadline(ctx, end)
}

// Bounds of the activity an agent view carries.
const (
	maxActivityText = 4096
	maxPrompt       = 1024
	maxStep         = 160
	maxSteps        = 10
	agentLines      = 20
)

// AgentsRequest asks for the roster in a scope. Cwd names the caller's
// repository when the caller is not itself on the roster.
type AgentsRequest struct {
	Originator string `json:"originator,omitempty"`
	Scope      string `json:"scope,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	Gone       bool   `json:"gone,omitempty"`
}

// AgentRequest reads one agent by handle or, within the scope, by name.
type AgentRequest struct {
	AgentsRequest
	Agent string `json:"agent"`
}

// ForgetAgentRequest records the owner's decision that an attached session
// ended, or removes a connected agent's handle from the lists;
// a remove needs no reason.
type ForgetAgentRequest struct {
	Agent  string `json:"agent"`
	Reason string `json:"reason"`
	Scope  string `json:"scope,omitempty"`
	Cwd    string `json:"cwd,omitempty"`
}

// RemovedReason is the forget reason of a connected agent's handle the
// owner removed without one.
const RemovedReason = "Removed from the list by the owner."

// ForgetAgent is owner-only. A handle resolves anywhere; a name resolves in
// the requested scope, including gone entries so repeats are idempotent. A
// connected agent's handle is hidden instead: it stays valid and shows
// again on its next call.
func (s *Service) ForgetAgent(ctx context.Context, role Role, in ForgetAgentRequest) (AgentView, error) {
	if err := require(role, Owner, "forgetting an agent"); err != nil {
		return AgentView{}, err
	}
	if in.Agent == "" || len(in.Reason) > 4096 || strings.ContainsRune(in.Reason, 0) {
		return AgentView{}, fail(InvalidArgument, "Give an agent handle or name and a reason of 1 to 4096 bytes.")
	}
	a, err := s.store.AgentByHandle(ctx, in.Agent)
	if errors.Is(err, task.ErrNotFound) {
		pass := harness.NewPass()
		defer pass.Close()
		var found []task.Agent
		if found, err = s.named(ctx, pass, role, AgentRequest{Agent: in.Agent, AgentsRequest: AgentsRequest{Scope: in.Scope, Cwd: in.Cwd, Gone: true}}); err == nil {
			var t target
			t, err = choose(in.Agent, found, nil)
			a = t.agent
		}
	}
	if err != nil {
		return AgentView{}, translate(err, agentMessages)
	}
	connected := a.Kind == task.KindJoined && a.Grant != ""
	switch {
	case connected && strings.TrimSpace(in.Reason) == "":
		in.Reason = RemovedReason
	case connected:
	case a.Kind != task.KindSession:
		return AgentView{}, fail(InvalidArgument, "Only an attached session can be forgotten, or a connected agent removed. Close an executor context or leave a joined conversation.")
	case in.Reason == "" && (a.Stopped() || a.Forgotten && a.State != task.AgentActive):
		in.Reason = stoppedForgetReason
	case strings.TrimSpace(in.Reason) == "":
		return AgentView{}, fail(InvalidArgument, "Give an agent handle or name and a reason of 1 to 4096 bytes.")
	}
	a, err = s.store.ForgetAgent(ctx, a.Handle, in.Reason)
	if errors.Is(err, task.ErrNotTarget) {
		return AgentView{}, fail(InvalidArgument, "Only a connected agent's handle can be removed from the list.")
	}
	if err != nil {
		return AgentView{}, translate(err, agentMessages)
	}
	name, source := a.Shown()
	status := task.StatusGone
	if connected && a.State == task.AgentActive {
		status = task.StatusConnected
	}
	return AgentView{Handle: a.Handle, Name: name, NameSource: source, Kind: a.Kind, Status: status,
		Hidden: a.Hidden(), ForgetReason: a.ForgetReason, ForgotAt: a.ForgotAt}, nil
}

// HideSessionsRequest hides attached sessions from the owner's lists, or with
// Undo shows them again.
type HideSessionsRequest struct {
	Agents []string `json:"agents"`
	Undo   bool     `json:"undo,omitempty"`
}

// HideSessions is owner-only and changes all the sessions or none. It asks
// nothing about them: the lists show a hidden one that something waits for.
func (s *Service) HideSessions(ctx context.Context, role Role, in HideSessionsRequest) error {
	if err := require(role, Owner, "hiding sessions"); err != nil {
		return err
	}
	if len(in.Agents) == 0 || len(in.Agents) > task.MaxRoster {
		return fail(InvalidArgument, fmt.Sprintf("Give 1 to %d sessions.", task.MaxRoster))
	}
	err := s.store.HideSessions(ctx, in.Agents, "Hidden by the owner.", in.Undo)
	if errors.Is(err, task.ErrNotTarget) {
		return fail(InvalidArgument, "Only an attached session can be hidden here.")
	}
	return translate(err, agentMessages)
}

// UnhideAgent is owner-only: it shows a connected agent's hidden handle or a
// stopped session that the owner took off the list again, the undo of
// ForgetAgent. It is idempotent.
func (s *Service) UnhideAgent(ctx context.Context, role Role, in AgentRequest) (AgentView, error) {
	if err := require(role, Owner, "showing an agent again"); err != nil {
		return AgentView{}, err
	}
	if in.Agent == "" {
		return AgentView{}, fail(InvalidArgument, "Give an agent handle.")
	}
	a, err := s.store.UnhideAgent(ctx, in.Agent)
	status := task.StatusConnected
	if a.Stopped() {
		status = task.StatusStopped
	}
	switch {
	case errors.Is(err, task.ErrNotTarget):
		return AgentView{}, fail(InvalidArgument, "Only a connected agent's handle or a stopped session can be shown again.")
	case errors.Is(err, task.ErrLeft):
		return AgentView{}, fail(Conflict, "Handle "+in.Agent+" left, so it cannot be shown again.")
	case err != nil:
		return AgentView{}, translate(err, agentMessages)
	}
	name, source := a.Shown()
	return AgentView{Handle: a.Handle, Name: name, NameSource: source, Kind: a.Kind, Status: status,
		ForgetReason: a.ForgetReason, ForgotAt: a.ForgotAt}, nil
}

// RegisterAgentRequest puts the caller's own session on the roster.
type RegisterAgentRequest struct {
	Originator string          `json:"originator"`
	Surface    string          `json:"surface,omitempty"`
	Cwd        string          `json:"cwd,omitempty"`
	Address    json.RawMessage `json:"address,omitempty"`
}

// ObserveRequest is what a pull session's driver reports of its turns, under
// its current waiter.
type ObserveRequest struct {
	Originator string `json:"originator"`
	Waiter     string `json:"waiter"`
	// Seq orders the waiter's reports: the driver raises it for each report
	// it takes, and a retry keeps the seq of the report it retries.
	Seq      int64           `json:"seq"`
	Activity json.RawMessage `json:"activity"`
}

// Observed is the result of a report. Stale means that a report with a
// higher seq from the same waiter was already recorded: nothing changed,
// and the driver must not send it again.
type Observed struct {
	Recorded bool `json:"recorded"`
	Stale    bool `json:"stale,omitempty"`
}

// MCPRequest records the MCP era of the caller's calls to the originator
// server.
type MCPRequest struct {
	Originator string `json:"originator"`
	// CalledAt is when the bound call began, not when its queued report arrived.
	// Old reporters omit it and cannot revive an owner-forgotten session.
	CalledAt string `json:"calledAt,omitempty"`
	Era      string `json:"era"`
	Protocol string `json:"protocol,omitempty"`
	Client   string `json:"client,omitempty"`
	// Relay is the relay protocol of a call that came through `cuejack mcp`
	// as a relay, 0 otherwise; Catalog is the revision of the tool catalog
	// the daemon served that relay.
	Relay   int    `json:"relay,omitempty"`
	Catalog string `json:"catalog,omitempty"`
}

// MCPUse is the MCP era of an originator's last call to the originator
// server, as that server reported it, and when the daemon took the report.
type MCPUse struct {
	Era      string `json:"era"`
	Protocol string `json:"protocol,omitempty"`
	Client   string `json:"client,omitempty"`
	Relay    int    `json:"relay,omitempty"`
	Catalog  string `json:"catalog,omitempty"`
	SeenAt   string `json:"seenAt"`
}

// MCP eras.
const (
	EraLegacy = "legacy"
	EraModern = "modern"
)

// maxMCPUses bounds the daemon's memory of MCP eras; the oldest goes first.
const maxMCPUses = 4096

// mcpUses is the MCP era of each originator's last call, in daemon memory
// only: an owner-only diagnostic, which a restart clears.
type mcpUses struct {
	mu sync.Mutex
	m  map[string]MCPUse
	// rev counts the reports that changed an originator's era, protocol
	// or client (not only when it was seen).
	rev *memoryRevision
}

func (u *mcpUses) set(originator string, use MCPUse) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.m == nil {
		u.m = map[string]MCPUse{}
	}
	if _, ok := u.m[originator]; !ok && len(u.m) >= maxMCPUses {
		oldest := ""
		for k, v := range u.m {
			if oldest == "" || v.SeenAt < u.m[oldest].SeenAt { // TimeLayout: text order is time order
				oldest = k
			}
		}
		delete(u.m, oldest)
	}
	if old, ok := u.m[originator]; !ok || old.Era != use.Era || old.Protocol != use.Protocol || old.Client != use.Client ||
		old.Relay != use.Relay || old.Catalog != use.Catalog {
		u.rev.add()
	}
	u.m[originator] = use
}

// get is the era of a's last call; nil for none.
func (u *mcpUses) get(originator string) *MCPUse {
	u.mu.Lock()
	defer u.mu.Unlock()
	if use, ok := u.m[originator]; ok && originator != "" {
		return &use
	}
	return nil
}

// AgentView is one roster entry. Name is what to call the agent: its
// shown name (task.ShownName), its nickname when it has no name. A name
// another agent shares is shown too, but it resolves to no agent
// (choose); a view of several agents tells them apart with
// display.SharedNames. The handle is the address.
type AgentView struct {
	Handle string         `json:"handle"`
	Name   task.ShownName `json:"name"`
	// NameSource is owner, user, task, auto, preview or nickname; omitted
	// when Name is the handle (a paired machine's view from an older
	// build). A UI may dim auto and preview names.
	NameSource string `json:"nameSource,omitempty"`
	Status     string `json:"status"`
	// Dormant is a live not-loaded observation, never evidence that it ended.
	Dormant bool `json:"dormant,omitempty"`
	// The owner's most recent forget decision, retained after revival;
	// omitted on the agent socket.
	ForgetReason string `json:"forgetReason,omitempty"`
	ForgotAt     string `json:"forgotAt,omitempty"`
	// Hidden marks a connected agent's handle left out of the lists since
	// ForgotAt; owner socket only.
	Hidden bool `json:"hidden,omitempty"`
	// Untried marks a session left out of the lists because it has run no
	// turn yet; only a gone listing or a direct read shows it.
	Untried bool   `json:"untried,omitempty"`
	Why     string `json:"why,omitempty"`
	Kind    string `json:"kind"`
	Harness string `json:"harness,omitempty"`
	Surface string `json:"surface,omitempty"`
	// MadeIn is the harness's raw record of the client that made the
	// session, as read; not where it runs now.
	MadeIn  string `json:"madeIn,omitempty"`
	Profile string `json:"profile,omitempty"`
	// Delivery is how notices reach a session: push or pull, as setup
	// classifies it, with why in DeliveryDetail.
	Delivery       string `json:"delivery,omitempty"`
	DeliveryDetail string `json:"deliveryDetail,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	Repository     string `json:"repository,omitempty"`
	// Launcher is the app a session was started from ("Paseo", "tmux"),
	// read at its registration; owner socket only.
	Launcher string `json:"launcher,omitempty"`
	// You marks the caller's own entry.
	You bool `json:"you,omitempty"`
	// NativeKey (session id, thread id or context id) is on the owner socket
	// only; a session's is the native session that serves its role now.
	NativeKey string `json:"nativeKey,omitempty"`
	// Originator is a session's role (the originator its notices and
	// tasks name), on the owner socket only.
	Originator string `json:"originator,omitempty"`
	// Grant is the remote grant a joined handle belongs to (owner socket
	// only; remote.md).
	Grant string `json:"grant,omitempty"`
	// Step is the agent's current step while it works: the title of its
	// latest tool call, one short line. It never says the agent works;
	// Status does.
	Step string `json:"step,omitempty"`
	// LastActive is when the agent last started or ended a turn, as last
	// seen (RFC 3339), and LastActiveAgo the same as an age ("3m ago").
	// They give an unverifiable status its last trusted observation.
	LastActive    string `json:"lastActive,omitempty"`
	LastActiveAgo string `json:"lastActiveAgo,omitempty"`
	// HighPermission marks an executor whose session runs in a mode that
	// skips the owner's approvals.
	HighPermission bool `json:"highPermission,omitempty"`
	// Awake says why an idle executor past its sleep window stays awake.
	Awake *host.AwakeReason `json:"awake,omitempty"`
	// MCP is the era of the session's last calls to the originator server
	// (legacy or modern), on the owner socket only.
	MCP *MCPUse `json:"mcp,omitempty"`
	// Person and Table name a table teammate's owner and table
	// (scope table; its handle is qualified).
	Person string `json:"person,omitempty"`
	Table  string `json:"table,omitempty"`
	// Machine names the paired machine of a remote session, whose handle
	// is qualified (<handle>@<machine>). Reachable, on a remote read,
	// says whether the machine answered it live (false: the view's line).
	Machine   string `json:"machine,omitempty"`
	Reachable *bool  `json:"reachable,omitempty"`
}

// AgentList is the roster in a scope. NotCovered names what the listing
// could not see, so absence there is never read as absence.
type AgentList struct {
	Scope      string      `json:"scope"`
	Repository string      `json:"repository,omitempty"`
	Agents     []AgentView `json:"agents"`
	NotCovered []string    `json:"notCovered,omitempty"`
}

// AgentDetail is one agent with its open tasks and what it is doing.
type AgentDetail struct {
	AgentView
	// Tasks are the open tasks the caller holds (every one for the owner);
	// OtherTasks counts the rest by state, since a task id is a claim
	// capability.
	Tasks      []AgentTaskView `json:"tasks"`
	OtherTasks map[string]int  `json:"otherTasks,omitempty"`
	Activity   *AgentActivity  `json:"activity,omitempty"`
	// AutoName is the executor adapter title, below the task name.
	AutoName string `json:"autoName,omitempty"`
	// WorkspaceName, WorkspaceTitle (its display name, when it has one)
	// and WorkspacePath name an executor's workspace, where its context
	// works (Repository is the roster's key).
	WorkspaceName  string `json:"workspaceName,omitempty"`
	WorkspaceTitle string `json:"workspaceTitle,omitempty"`
	WorkspacePath  string `json:"workspacePath,omitempty"`
}

// AgentTaskView is one open task of an agent.
type AgentTaskView struct {
	TaskID            string     `json:"taskId"`
	State             string     `json:"state"`
	Reason            string     `json:"reason,omitempty"`
	ReasonDetail      string     `json:"reasonDetail,omitempty"`
	Refused           bool       `json:"refused,omitempty"` // as Task.Refused
	ActivityAfterIdle *AfterIdle `json:"activityAfterIdle,omitempty"`
}

// AgentActivity is what an agent is doing: an executor's latest timeline
// lines, or a session's current or last turn.
type AgentActivity struct {
	Source  string      `json:"source"`
	TurnID  string      `json:"turnId,omitempty"`
	Running bool        `json:"running,omitempty"`
	Ended   string      `json:"ended,omitempty"`
	Prompt  string      `json:"prompt,omitempty"`
	Steps   []string    `json:"steps,omitempty"`
	Text    string      `json:"text,omitempty"`
	At      string      `json:"at,omitempty"`
	Lines   []WatchLine `json:"lines,omitempty"`
}

// StoppedReason does not guess why the session ended or promise a wake on input.
const StoppedReason = "Its session ended. It comes back when its app resumes it."

const stoppedForgetReason = "Owner forgot this stopped session."

var agentMessages = messages{
	invalid:  "The request is not valid. Use scope repository or machine. A cwd must be an absolute, clean path. A surface must use lowercase letters, digits and dashes.",
	notFound: "No agent has this handle or name.",
}

// Agents lists the agents the daemon knows in a scope: repository (the
// caller's, by default) or machine. ScopeAll adds the sessions of the
// paired machines that share them; the other scopes count those in
// notCovered.
func (s *Service) Agents(ctx context.Context, role Role, in AgentsRequest) (AgentList, error) {
	if err := require(role, Agent, "listing agents"); err != nil {
		return AgentList{}, err
	}
	if in.Scope == ScopeTable {
		return s.tableAgents(ctx, in.Originator)
	}
	scope, repository, err := s.scope(ctx, role, in)
	if err != nil {
		return AgentList{}, err
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return AgentList{}, translate(err, agentMessages)
	}
	pass := harness.NewPass()
	defer pass.Close()
	list, notCovered, _, _, err := s.roster(ctx, pass, in.Gone, nil)
	if err != nil {
		return AgentList{}, translate(err, agentMessages)
	}
	list = inScope(list, repository)
	if list, err = s.withoutMembers(ctx, role, list); err != nil {
		return AgentList{}, translate(err, agentMessages)
	}
	remote, err := s.remoteFor(ctx, role, in.Originator)
	if err != nil {
		return AgentList{}, translate(err, agentMessages)
	}
	var others remoteList
	if remote {
		if others, err = s.remoteSessions(ctx); err != nil {
			return AgentList{}, translate(err, agentMessages)
		}
	}
	// Sessions that ran no turn are observed on their own bounded path
	// (their sighting and end evidence) and shown only by a gone listing.
	hidden, err := s.store.UntriedAgents(ctx, in.Gone)
	if err != nil {
		return AgentList{}, translate(err, agentMessages)
	}
	if in.Gone {
		list = append(list, inScope(hidden, repository)...)
	}
	out := AgentList{Scope: scope, Repository: repository, Agents: make([]AgentView, 0, len(list)), NotCovered: notCovered}
	observed, named, err := s.observeNamed(ctx, pass, withUntried(list, hidden), false)
	if err != nil {
		return AgentList{}, translate(err, agentMessages)
	}
	contexts := s.executorContexts(ctx, list)
	for i, a := range list {
		if fresh, ok := named[a.Handle]; ok {
			list[i].Name, list[i].Surface, list[i].MadeIn = fresh.Name, fresh.Surface, fresh.MadeIn
		}
	}
	for _, a := range list {
		if !in.Gone && a.Kind != task.KindExecutor && observed[a.Handle].Status == task.StatusGone {
			continue // it ended in this read (end evidence)
		}
		out.Agents = append(out.Agents, s.view(ctx, role, in.Originator, a, observed[a.Handle], settings, contexts))
	}
	switch {
	case scope == ScopeAll:
		shown := others.sessions[:min(len(others.sessions), maxRemoteSessions)]
		for _, r := range shown {
			out.Agents = append(out.Agents, r.view)
		}
		out.NotCovered = append(out.NotCovered, others.notCovered...)
		if cut := len(others.sessions) - len(shown); cut > 0 {
			out.NotCovered = append(out.NotCovered, fmt.Sprintf("%d more sessions on paired machines are left out.", cut))
		}
	case len(others.sessions) > 0:
		out.NotCovered = append(out.NotCovered, fmt.Sprintf("%d sessions on paired machines; scope all lists them.", len(others.sessions)))
	}
	return out, nil
}

// Agent reads one agent, by handle or by a name that is unique in the
// scope, with its status, open tasks and activity.
func (s *Service) Agent(ctx context.Context, role Role, in AgentRequest) (AgentDetail, error) {
	if err := require(role, Agent, "reading an agent"); err != nil {
		return AgentDetail{}, err
	}
	if in.Agent == "" {
		return AgentDetail{}, fail(InvalidArgument, "Give the handle or the name of the agent.")
	}
	if table.IsQualified(in.Agent) {
		return s.tableAgent(ctx, in.Originator, in.Agent)
	}
	pass := harness.NewPass()
	defer pass.Close()
	remote, err := s.remoteFor(ctx, role, in.Originator)
	if err != nil {
		return AgentDetail{}, translate(err, agentMessages)
	}
	var local []task.Agent
	if _, _, ok := qualifiedHandle(in.Agent); !ok {
		a, err := s.store.AgentByHandle(ctx, in.Agent)
		if errors.Is(err, task.ErrNotFound) {
			local, err = s.named(ctx, pass, role, in)
		} else if err == nil {
			local = []task.Agent{a}
		}
		if err == nil {
			local, err = s.withoutMembers(ctx, role, local)
		}
		if err != nil {
			return AgentDetail{}, translate(err, agentMessages)
		}
	}
	t, err := s.resolve(ctx, in.Agent, local, remote)
	if err != nil {
		return AgentDetail{}, translate(err, agentMessages)
	}
	if t.unseen {
		return AgentDetail{}, notAnswered(t.remote.machine)
	}
	if t.remote != nil {
		return s.remoteAgent(ctx, *t.remote)
	}
	d, _, err := s.agentDetail(ctx, pass, role, in.Originator, t.agent, s.reportWait)
	return d, err
}

// agentDetail reads one agent for caller: its view, its open tasks (ids
// for those caller holds) and its activity, with the recorded name the
// view shows. A live pull session is asked
// to report first, waiting up to report.
func (s *Service) agentDetail(ctx context.Context, pass *harness.Pass, role Role, caller string, a task.Agent, report time.Duration) (AgentDetail, task.RecordedName, error) {
	a, err := s.freshReport(ctx, a, report)
	if err != nil {
		return AgentDetail{}, task.RecordedName{}, translate(err, agentMessages)
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return AgentDetail{}, task.RecordedName{}, translate(err, agentMessages)
	}
	observations, named, err := s.observeNamed(ctx, pass, []task.Agent{a}, true)
	if err != nil {
		return AgentDetail{}, task.RecordedName{}, translate(err, agentMessages)
	}
	obs := observations[a.Handle]
	if fresh, ok := named[a.Handle]; ok {
		a.Name, a.Surface, a.MadeIn = fresh.Name, fresh.Surface, fresh.MadeIn
	}
	out := AgentDetail{AgentView: s.view(ctx, role, caller, a, obs, settings, s.executorContexts(ctx, []task.Agent{a})), Tasks: []AgentTaskView{}}
	tasks, err := s.store.AgentTasks(ctx, a)
	if err != nil {
		return AgentDetail{}, task.RecordedName{}, translate(err, agentMessages)
	}
	for _, t := range tasks {
		if role == Owner || t.Holder == caller {
			v := AgentTaskView{TaskID: t.ID, State: t.State, Reason: t.Reason}
			v.ReasonDetail, v.Refused, v.ActivityAfterIdle = wireIdle(t.Idle)
			out.Tasks = append(out.Tasks, v)
			continue
		}
		if out.OtherTasks == nil {
			out.OtherTasks = map[string]int{}
		}
		out.OtherTasks[t.State]++
	}
	if a.Kind == task.KindExecutor {
		out.AutoName = a.AutoName
		ws, err := s.store.Workspace(ctx, a.NativeKey)
		if err != nil {
			return AgentDetail{}, task.RecordedName{}, translate(err, agentMessages)
		}
		if ws != nil {
			out.WorkspaceName, out.WorkspaceTitle, out.WorkspacePath = ws.Name, ws.Title, ws.Path
		}
		sc := task.Scope{ContextID: a.NativeKey}
		head, err := s.store.ActivityHead(ctx, sc)
		if err != nil {
			return AgentDetail{}, task.RecordedName{}, translate(err, agentMessages)
		}
		lines, _, err := tailWire(ctx, s.store, sc, head, agentLines)
		if err != nil {
			return AgentDetail{}, task.RecordedName{}, translate(err, agentMessages)
		}
		out.Activity = &AgentActivity{Source: "journal", Lines: lines}
		// The agent view is text; only a watch folds tool calls.
		for i := range out.Activity.Lines {
			out.Activity.Lines[i].Tool, out.Activity.Lines[i].Part = nil, nil
		}
		// A task id is a claim capability: a line of a task
		// the caller does not hold keeps its text, not its id.
		if role != Owner {
			held := map[string]bool{}
			for i, l := range out.Activity.Lines {
				if l.TaskID == "" {
					continue // the item of a retention cut is no task's line
				}
				mine, seen := held[l.TaskID]
				if !seen {
					holder, err := s.store.Holder(ctx, task.Scope{TaskID: l.TaskID})
					if err != nil && !errors.Is(err, task.ErrNotFound) {
						return AgentDetail{}, task.RecordedName{}, translate(err, agentMessages)
					}
					mine = caller != "" && holder == caller
					held[l.TaskID] = mine
				}
				if !mine {
					out.Activity.Lines[i].TaskID = ""
				}
			}
		}
	} else if act := obs.Activity; act != nil {
		out.Activity = &AgentActivity{Source: a.Harness, TurnID: clean(act.TurnID, 128), Running: act.Running, Ended: clean(act.Ended, 64),
			Prompt: clean(act.Prompt, maxPrompt), Text: clean(act.Text, maxActivityText), At: clean(act.At, 64)}
		steps := act.Steps
		if len(steps) > maxSteps {
			steps = steps[len(steps)-maxSteps:]
		}
		for _, step := range steps {
			out.Activity.Steps = append(out.Activity.Steps, activityStep(step))
		}
	}
	return out, a.Name, nil
}

// reportWait bounds how long a read waits for a pull session to report its
// activity on request.
const reportWait = 2 * time.Second

// reportRequest asks one waiter generation of a pull session to report its
// activity now. It is for every read that waits, so none withdraws it: the
// waiter's poll takes it, or its time passes.
type reportRequest struct {
	waiter string
	until  time.Time
}

// freshReport asks a live pull session to report its activity now, through
// the poll of the waiter generation that serves it, and waits up to reportWait.
// It stops at once when that waiter is replaced or released, and it always
// returns the latest record it read, never the snapshot it was given:
// a report from an older generation is then not the session's
// (observeNamed passes only the current waiter's).
func (s *Service) freshReport(ctx context.Context, a task.Agent, wait time.Duration) (task.Agent, error) {
	if p, ok := s.plugins.For(a.Originator); !ok || p.Kind() != harness.Pull {
		return a, nil
	}
	var waiter string
	var asked time.Time
	return task.Await(ctx, s.store, task.Wait{Key: task.WakeCommit, Gap: 100 * time.Millisecond, Until: time.Now().Add(wait)}, func(*task.Look) (task.Agent, bool, error) {
		got, err := s.store.AgentByHandle(ctx, a.Handle)
		switch {
		case err != nil || got.State != task.AgentActive:
			return got, true, err
		case asked.IsZero():
			if !got.WaiterLive(time.Now()) {
				return got, true, nil
			}
			waiter, asked = got.Waiter, time.Now()
			// The longest wait of any read, so a newer ask never shortens it.
			s.reports.Store(a.Originator, &reportRequest{waiter, asked.Add(max(wait, s.reportWait))})
			s.store.Signal(task.OriginatorWake(a.Originator)) // the waiting poll reads it now
			return got, false, nil
		case got.Waiter != waiter || got.ReleasedAt != "":
			return got, true, nil // another generation, or the end: stop waiting
		}
		at, err := time.Parse(time.RFC3339Nano, got.ObservedAt)
		return got, err == nil && !at.Before(asked) && got.Generation == waiter, nil
	})
}

// pendingReport reports whether the session's waiter is asked to report
// now, and clears that request.
func (s *Service) pendingReport(originator, waiter string) bool {
	v, ok := s.reports.Load(originator)
	if !ok || v.(*reportRequest).waiter != waiter {
		return false
	}
	return s.reports.CompareAndDelete(originator, v) && time.Now().Before(v.(*reportRequest).until)
}

// named is the agents listed in the request's scope that have its name.
func (s *Service) named(ctx context.Context, pass *harness.Pass, role Role, in AgentRequest) ([]task.Agent, error) {
	_, repository, err := s.scope(ctx, role, in.AgentsRequest)
	if err != nil {
		return nil, err
	}
	list, _, _, _, err := s.roster(ctx, pass, in.Gone, nil)
	if err != nil {
		return nil, err
	}
	var found []task.Agent
	for _, a := range inScope(list, repository) {
		if isNamed(a.Name.Name, in.Agent) && (in.Gone || !a.Untried()) {
			found = append(found, a)
		}
	}
	return found, nil
}

// scope resolves the request's scope and, for the repository scope, the
// caller's repository key: its own roster entry's, or the key of cwd.
func (s *Service) scope(ctx context.Context, role Role, in AgentsRequest) (string, string, error) {
	switch in.Scope {
	case ScopeMachine:
		return ScopeMachine, "", nil
	case ScopeAll:
		// Other devices are not covered yet: the listing serves this
		// machine and says so in notCovered.
		return ScopeAll, "", nil
	case "", ScopeRepository:
	default:
		return "", "", fail(InvalidArgument, "The scope must be repository (the default), machine, all or table.")
	}
	if in.Cwd != "" {
		if !filepath.IsAbs(in.Cwd) || filepath.Clean(in.Cwd) != in.Cwd {
			return "", "", fail(InvalidArgument, "The cwd must be an absolute, clean path.")
		}
		return ScopeRepository, worktree.Repository(ctx, in.Cwd), nil
	}
	if in.Originator != "" {
		mine, err := s.store.AgentsOf(ctx, in.Originator)
		if err != nil {
			return "", "", translate(err, agentMessages)
		}
		for _, a := range mine {
			if a.Repository != "" {
				return ScopeRepository, a.Repository, nil
			}
		}
	}
	return "", "", fail(InvalidArgument, "Cuejack does not know the directory of your session, so it cannot find your repository. "+
		"Give your cwd, or use scope machine.")
}

func inScope(list []task.Agent, repository string) []task.Agent {
	if repository == "" {
		return list
	}
	out := list[:0:0]
	for _, a := range list {
		if a.Repository == repository {
			out = append(out, a)
		}
	}
	return out
}

// roster reads the machine's roster after bringing it up to date: sessions
// the plugins enumerate join it, and entries without a place (a Codex thread
// whose app-server did not answer when it registered, an executor from
// before the roster) get their cwd and repository key, computed once. This
// runs before any repository filter, within the plugins' budget for the
// request (pass), so a session without a place is not left out of its
// repository. holders are the status's holders of live tasks
// (task.StatusAgents); other reads pass none. more reports that the roster
// cap left agents out.
func (s *Service) roster(ctx context.Context, pass *harness.Pass, gone bool, holders []string) (_ []task.Agent, _ []string, _ []unlisted, more bool, _ error) {
	var notCovered []string
	var homes []unlisted
	list, more, err := s.store.StatusAgents(ctx, gone, holders)
	if err != nil {
		return nil, nil, nil, false, err
	}
	// Before the list: a session that had ended by now and is on it came back.
	known, err := s.store.AgentOriginators(ctx)
	if err != nil {
		return nil, nil, nil, false, err
	}
	lctx, cancel := live(ctx)
	defer cancel()
	addresses := map[string]map[string]json.RawMessage{}
	at := func(p harness.Plugin, raw json.RawMessage) {
		if _, enumerates := p.(harness.Enumerator); !enumerates {
			return
		}
		if address, ok := home(raw); ok {
			if addresses[p.Name()] == nil {
				addresses[p.Name()] = map[string]json.RawMessage{}
			}
			addresses[p.Name()][string(address)] = address
		}
	}
	for _, a := range list {
		if p, ok := s.plugins.For(a.Originator); ok {
			at(p, a.Address)
		}
	}
	// A child serves a home before any session of it is known.
	for _, l := range s.loads.open() {
		at(l.plugin, l.address)
	}
	added := false
	for _, name := range s.plugins.Names() {
		p, _ := s.plugins.Get(name)
		e, ok := p.(harness.Enumerator)
		if !ok {
			continue
		}
		keys := make([]string, 0, len(addresses[name]))
		for k := range addresses[name] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		found := map[string][]json.RawMessage{}
		var gaps []gapHome
		for _, k := range keys {
			address := addresses[name][k]
			// The place is a path a person reads, never the address's JSON.
			if err := p.CheckAddress(address); err != nil {
				gaps = append(gaps, newGapHome(k, e.Place(address), err))
				continue
			}
			natives, err := e.Enumerate(lctx, pass, address, harness.Daemon{StateDir: s.setup.StateDir, Binary: s.setup.Binary})
			if err != nil {
				gaps = append(gaps, newGapHome(k, e.Place(address), err))
			}
			inHome := map[string]bool{}
			for _, native := range natives {
				if !inHome[native] {
					found[native] = append(found[native], address)
					inHome[native] = true
				}
			}
		}
		// One line per reason, not per home.
		var lines []unlisted
		notCovered, lines = gapLines(name, gaps, notCovered)
		homes = append(homes, lines...)
		// Finish every home's enumeration before storing an address. Picking
		// the first home would hide an ambiguous thread in this same pass.
		natives := make([]string, 0, len(found))
		for native := range found {
			natives = append(natives, native)
		}
		sort.Strings(natives)
		for _, native := range natives {
			homes := found[native]
			if len(homes) != 1 {
				notCovered = append(notCovered, "The "+name+" session "+quote(native)+" has ambiguous addresses: it was read at more than one address. Cuejack registered no address for it.")
				continue
			}
			address, originator := homes[0], name+":"+native
			if ended, ok := known[originator]; !ok || ended != 0 {
				// One session that cannot join does not hide the others.
				if _, err := s.registerAgent(lctx, pass, p, originator, native, "", "", address, true, ended); err != nil {
					notCovered = append(notCovered, "Cuejack cannot add the "+name+" session "+quote(native)+" to the roster.")
					continue
				}
				known[originator], added = 0, true
			}
			if p.Kind() == harness.Push {
				// Enumeration proves this address, but only an empty delivery
				// record may be filled. A call's address remains authoritative.
				if _, err := s.store.DiscoverOriginator(ctx, originator, address); err != nil {
					return nil, nil, nil, false, err
				}
			}
		}
	}
	for _, a := range list {
		if a.Repository != "" || a.State != task.AgentActive || a.Closed {
			continue
		}
		cwd := a.Cwd
		if a.Kind != task.KindExecutor {
			// A session without a place: its plugin may observe the cwd.
			p, native, ok := s.nativeOf(ctx, a.Originator)
			o, observes := p.(harness.Observer)
			if !ok || !observes || string(a.Address) == "{}" {
				continue
			}
			cwd = o.Observe(lctx, pass, []harness.Target{{Originator: a.Originator, Native: native, Address: a.Address}}, false)[native].Cwd
		}
		if cwd == "" {
			continue
		}
		if err := s.store.SetAgentPlace(ctx, a.Handle, cwd, worktree.Repository(ctx, cwd)); err != nil {
			return nil, nil, nil, false, err
		}
		added = true
	}
	// The cap is the final list's: discovery can push the roster past it.
	if added {
		if list, more, err = s.store.StatusAgents(ctx, gone, holders); err != nil {
			return nil, nil, nil, false, err
		}
	}
	if more {
		notCovered = append(notCovered, "The roster has more than 500 agents. This list shows only the 500 newest.")
	}
	return list, notCovered, homes, more, nil
}

// withUntried is list and the untried sessions not already in it: one
// observation pass reads both.
func withUntried(list, hidden []task.Agent) []task.Agent {
	in := make(map[string]bool, len(list))
	for _, a := range list {
		in[a.Handle] = true
	}
	out := list[:len(list):len(list)]
	for _, a := range hidden {
		if !in[a.Handle] {
			out = append(out, a)
		}
	}
	return out
}

// home is an address in canonical JSON, so that equal addresses with
// different formatting are one home; false for an empty or invalid one.
func home(address json.RawMessage) (json.RawMessage, bool) {
	var value map[string]any
	if json.Unmarshal(address, &value) != nil || len(value) == 0 {
		return nil, false
	}
	out, _ := json.Marshal(value)
	return out, true
}

// activityStep is one activity line as the agent view shows it: a
// session's step line (Activity.Steps), or an executor's timeline line,
// which the host already made one line within host.LineLimit bytes.
func activityStep(line string) string {
	return oneLine(clean(line, maxStep))
}

// executorStep is how an executor's tool timeline line ("tool: TITLE
// (STATUS)", host) holds its title.
var executorStep = harness.Step{Label: "tool: ", Ends: []string{" (pending)", " (in_progress)", " (completed)", " (failed)"}}

// currentStep is an agent's current step as shown, only while its trusted
// status is working. It is cut out of the activity line the agent view
// shows for that tool call (activityStep), never made from a raw title.
func currentStep(o harness.Observation) string {
	if o.Status != task.StatusWorking {
		return ""
	}
	rest, ok := strings.CutPrefix(activityStep(o.Step.Line), o.Step.Label)
	if !ok {
		return ""
	}
	for _, end := range o.Step.Ends {
		// An end at the very start (no text before it) ends there too.
		if i := strings.Index(" "+rest, end); i >= 0 {
			rest = rest[:max(i-1, 0)]
		}
	}
	return strings.TrimRight(rest, " ")
}

// boundStep is a paired machine's step as this machine shows it: bound
// as an activity line, only while its view says working.
func boundStep(status, step string) string {
	if status != task.StatusWorking {
		return ""
	}
	return activityStep(step)
}

// observe derives each agent's status from trusted observations: an
// executor's from its journal in the ledger, a pull session's from its
// newest waiter and what that waiter reported, any other session's from its
// plugin's live read. A session nothing can observe now is unverifiable,
// never gone; only recorded end evidence makes an agent gone.
func (s *Service) observe(ctx context.Context, pass *harness.Pass, list []task.Agent, activity bool) (map[string]harness.Observation, error) {
	out, _, err := s.observeNamed(ctx, pass, list, activity)
	return out, err
}

// observeNamed is observe that also reads each session's name from its
// plugin's name source (a Namer) and where it was made (a MadeInReader),
// recording them; names maps handles to the entries as recorded then, so a
// caller's view shows what this read committed.
func (s *Service) observeNamed(ctx context.Context, pass *harness.Pass, list []task.Agent, activity bool) (map[string]harness.Observation, map[string]task.Agent, error) {
	out := map[string]harness.Observation{}
	names := map[string]task.Agent{}
	// Several handles may share one session binding (one per surface), so
	// each handle keeps its own target.
	type pending struct {
		handle string
		target harness.Target
	}
	byPlugin := map[string][]pending{}
	agents := map[string]task.Agent{}
	at := time.Now()
	working := map[string]string{} // a working executor's context: its handle
	for _, a := range list {
		agents[a.Handle] = a
		if a.Kind == task.KindExecutor {
			status, why := a.ExecutorStatus()
			out[a.Handle] = harness.Observation{Status: status, Why: why, Cwd: a.Cwd}
			if status == task.StatusWorking {
				working[a.NativeKey] = a.Handle
			}
			continue
		}
		if a.State != task.AgentActive {
			if a.Stopped() {
				out[a.Handle] = harness.Observation{Status: task.StatusStopped, Why: StoppedReason}
				continue
			}
			why := "The session ended."
			if a.Forgotten {
				why = "The owner marked this session as gone."
			}
			if a.State == task.AgentLeft {
				why = "It left."
			}
			out[a.Handle] = harness.Observation{Status: task.StatusGone, Why: why}
			continue
		}
		if a.Kind == task.KindJoined && a.Grant != "" {
			// A connected agent has no turn to observe: its handle's last
			// contact is its activity.
			last, _ := time.Parse(time.RFC3339Nano, a.ContactAt)
			out[a.Handle] = harness.Observation{Status: task.StatusConnected, LastActive: last,
				Why: "A connected agent. It works through its own calls to Cuejack and gets its messages when it reads its notices."}
			continue
		}
		if a.Kind == task.KindJoined {
			// A joined client gives no trusted idle signal; it reads by pull.
			out[a.Handle] = harness.Observation{Status: task.StatusUnverifiable,
				Why: capability.Unsupported("A7", capability.Joined, "").Owner}
			continue
		}
		p, native, ok := s.nativeOf(ctx, a.Originator)
		if _, observes := p.(harness.Observer); !ok || !observes {
			out[a.Handle] = harness.Observation{Status: task.StatusUnverifiable, Why: "Cuejack cannot see this kind of session."}
			continue
		}
		t := harness.Target{Originator: a.Originator, Native: native, Address: a.Address, Sighting: a.Sighting, StateDir: s.setup.StateDir}
		if reports(p) {
			if a.Generation == a.Waiter {
				t.Report = a.Observation
			}
			// Silent: only the plugin's own observation gives a status or
			// end evidence; else unverifiable, with the last turn its
			// newest waiter reported.
			t.Silent = !a.WaiterLive(at)
		}
		// Fail closed: only an open holding the snapshot's registration
		// lets later work for the session start.
		t.Current = s.loads.guard(a.Originator, a.Observed())
		byPlugin[p.Name()] = append(byPlugin[p.Name()], pending{a.Handle, t})
	}
	if len(working) > 0 {
		// An executor's current step is its journal's latest tool call, in
		// one read for every working executor.
		contexts := make([]string, 0, len(working))
		for c := range working {
			contexts = append(contexts, c)
		}
		steps, err := s.store.StatusSteps(ctx, contexts)
		if err != nil {
			return nil, nil, err
		}
		for c, line := range steps {
			o := out[working[c]]
			o.Step = executorStep
			o.Step.Line = line
			out[working[c]] = o
		}
	}
	if len(byPlugin) == 0 {
		return out, names, nil
	}
	lctx, cancel := live(ctx)
	defer cancel()
	// ended marks the pull sessions this pass released on end evidence.
	ended := map[string]bool{}
	// stepping are the working sessions of Stepper plugins, read after
	// every status.
	stepping := map[string][]pending{}
	for name, list := range byPlugin {
		p, _ := s.plugins.Get(name)
		// One target per session: the rows of one binding are one session,
		// and a report recorded on any of them is that session's.
		bySession := map[string]harness.Target{}
		for _, x := range list {
			if t, ok := bySession[x.target.Native]; !ok || len(t.Report) == 0 {
				bySession[x.target.Native] = x.target
			}
		}
		targets := make([]harness.Target, 0, len(bySession))
		for _, t := range bySession {
			targets = append(targets, t)
		}
		seen := p.(harness.Observer).Observe(lctx, pass, targets, activity)
		namer, named := p.(harness.Namer)
		reader, readsMadeIn := p.(harness.MadeInReader)
		for _, x := range list {
			o, ok := seen[x.target.Native]
			if !ok || o.Status == "" {
				o = harness.Observation{Status: task.StatusUnverifiable, Why: "Cuejack could not read the session."}
			}
			a := agents[x.handle]
			if reports(p) {
				if len(o.Sighting) > 0 && !bytes.Equal(o.Sighting, a.Sighting) {
					// Fenced by the waiter read: a newer load cleared it.
					if _, err := s.store.RecordSighting(ctx, a.Originator, a.Observed(), o.Sighting); err != nil && !errors.Is(err, task.ErrInvalid) {
						return nil, nil, err
					}
				}
				if o.ProcessGone && !o.Ended && a.Untried() && !ended[a.Originator] {
					// A session that ran no turn ends when its sighted
					// process is gone: released only if the observed
					// registration and the checked sighting are current and
					// no entry was marked turned, in one write.
					released, err := s.store.ReleaseUntried(ctx, a.Originator, a.Observed(), x.target.Sighting)
					if err != nil && !errors.Is(err, task.ErrInvalid) {
						return nil, nil, err
					}
					if released {
						ended[a.Originator] = true
						out[x.handle] = harness.Observation{Status: task.StatusStopped, Why: StoppedReason}
						continue
					}
				}
				if o.Ended || o.Dormant && a.ReleasedAt != "" {
					// End evidence: the path session.end takes, fenced by
					// the waiter read (a newer load is not released). For a
					// session that lives by the harness's list, a read that
					// it is not loaded is that evidence.
					if !ended[a.Originator] {
						released, err := s.store.ReleaseRead(ctx, a)
						if err != nil && !errors.Is(err, task.ErrInvalid) {
							return nil, nil, err
						}
						ended[a.Originator] = released
					}
					if ended[a.Originator] {
						out[x.handle] = harness.Observation{Status: task.StatusStopped, Why: StoppedReason}
						continue
					}
					o = harness.Observation{Status: task.StatusUnverifiable, Why: "The session registered again."}
				}
				if x.target.Silent && o.Status == task.StatusUnverifiable && o.Why == "" && p.Kind() == harness.Pull {
					// The plugin knows no better reason than the silence.
					o.Why = liveness(task.Originator{Waiter: a.Waiter, SeenAt: a.SeenAt, ReleasedAt: a.ReleasedAt}, at).Reason
				}
			}
			if p.Kind() == harness.Push && a.Waiter == "" {
				// A session seen in a turn is active now. The last activity
				// is kept, so it shows after the session can no longer be
				// read (its app-server stopped).
				if o.Status == task.StatusWorking || o.Status == task.StatusWaitingOnUser {
					o.LastActive = at
				}
				if o.LastActive.IsZero() {
					o.LastActive = recordedActivity(agents[x.handle].Observation)
				} else {
					record, _ := json.Marshal(observationRecord{Status: o.Status, LastActive: o.LastActive.UTC().Format(time.RFC3339Nano)})
					if err := s.store.RecordObservation(ctx, x.handle, record, at); err != nil {
						return nil, nil, err
					}
				}
			}
			out[x.handle] = o
			if _, steps := p.(harness.Stepper); steps && o.Status == task.StatusWorking {
				stepping[name] = append(stepping[name], x)
			}
			if readsMadeIn && a.Kind == task.KindSession && a.MadeIn == "" {
				// Where the session was made, read until recorded: one
				// value per session, never read again.
				if m, err := reader.MadeIn(lctx, pass, x.target); err == nil && declaresSurface(p, m.Surface) {
					recorded, err := s.store.SetMadeIn(ctx, x.handle, m.Surface, m.Raw)
					if err != nil && !errors.Is(err, task.ErrInvalid) {
						return nil, nil, err
					}
					if recorded {
						a, err := s.store.AgentByHandle(ctx, x.handle)
						if err != nil {
							return nil, nil, err
						}
						names[x.handle] = a
					}
				}
			}
			if named {
				if name, err := namer.SessionName(lctx, pass, x.target); err == nil {
					name.Text = task.AgentName(oneLine(name.Text))
					if name.Text == "" || strings.HasPrefix(name.Text, harness.OpenedNamePrefix) {
						// A name Cuejack itself gave the session is not
						// the agent's (harness.OpenedNamePrefix).
						name = harness.Name{}
					}
					switch {
					case reports(p) && a.Waiter != "":
						// A reporting session's name lands only while what
						// this read observed (its waiter and kept report)
						// is current: an older read never overwrites the
						// name a newer load or report gave.
						if _, err := s.store.SetObservedName(ctx, x.handle, name.Text, name.Source, a.Observed(), a.Generation, a.ReportSeq); err != nil {
							return nil, nil, err
						}
					case p.Kind() == harness.Push:
						if err := s.store.SetAgentName(ctx, x.handle, name.Text, name.Source); err != nil {
							return nil, nil, err
						}
					}
					a, err := s.store.AgentByHandle(ctx, x.handle)
					if err != nil {
						return nil, nil, err
					}
					names[x.handle] = a
				}
			}
		}
	}
	// Steps last: they only take what the status reads left of the budget,
	// and they set nothing but the step.
	for name, list := range stepping {
		p, _ := s.plugins.Get(name)
		bySession := map[string]harness.Target{}
		for _, x := range list {
			bySession[x.target.Native] = x.target
		}
		targets := make([]harness.Target, 0, len(bySession))
		for _, t := range bySession {
			targets = append(targets, t)
		}
		sort.Slice(targets, func(i, j int) bool { return targets[i].Native < targets[j].Native })
		steps := p.(harness.Stepper).Steps(lctx, pass, targets)
		for _, x := range list {
			// A step the read found replaces the status read's own (a
			// session's hook report); none leaves it.
			if s, ok := steps[x.target.Native]; ok {
				if o := out[x.handle]; o.Status == task.StatusWorking {
					o.Step = s
					out[x.handle] = o
				}
			}
		}
	}
	return out, names, nil
}

// declaresSurface reports whether a Surfaced plugin declares the surface: a
// read never records one the capability map lacks.
func declaresSurface(p harness.Attached, surface string) bool {
	if sp, ok := p.(harness.Surfaced); ok {
		for _, x := range sp.Surfaces() {
			if x.Name == surface {
				return true
			}
		}
	}
	return false
}

// reports says a plugin's sessions report their own state through a waiter:
// a pull plugin's Mod, or a Loader's load. Their reports, end evidence and
// names are fenced by the waiter.
func reports(p harness.Attached) bool {
	_, loads := p.(harness.Loader)
	return p.Kind() == harness.Pull || loads
}

// observationRecord is what the daemon records of a session it reads live
// (a push plugin's): the status and the last activity it saw.
type observationRecord struct {
	Status     string `json:"status"`
	LastActive string `json:"lastActive,omitempty"`
}

func recordedActivity(raw json.RawMessage) time.Time {
	var r observationRecord
	if json.Unmarshal(raw, &r) != nil {
		return time.Time{}
	}
	at, _ := time.Parse(time.RFC3339Nano, r.LastActive)
	return at
}

// executorContexts reads the contexts of the executors among agents in
// one query; a read failure leaves them out, so their views
// carry no high-permission mark, as for a context from before marks.
func (s *Service) executorContexts(ctx context.Context, agents []task.Agent) map[string]task.ContextSummary {
	var ids []string
	for _, a := range agents {
		if a.Kind == task.KindExecutor {
			ids = append(ids, a.NativeKey)
		}
	}
	contexts, err := s.store.StatusContexts(ctx, ids)
	if err != nil {
		return nil
	}
	return contexts
}

// view is an agent as the roster shows it; contexts are the executors'
// contexts (executorContexts).
func (s *Service) view(ctx context.Context, role Role, caller string, a task.Agent, o harness.Observation, settings task.Settings, contexts map[string]task.ContextSummary) AgentView {
	v := AgentView{Handle: a.Handle, Status: o.Status, Dormant: o.Dormant, Why: whyShown(o), Kind: a.Kind, Harness: a.Harness,
		Surface: a.Surface, MadeIn: a.MadeIn, Cwd: a.Cwd, Repository: a.Repository, You: caller != "" && caller == a.Originator, Step: currentStep(o),
		Untried: a.Untried()}
	if !o.LastActive.IsZero() {
		v.LastActive, v.LastActiveAgo = o.LastActive.UTC().Format(time.RFC3339), Ago(o.LastActive, time.Now())
	}
	v.Name, v.NameSource = a.Shown()
	if a.Kind == task.KindExecutor {
		v.Profile = a.Profile
		if v.Harness == "" {
			if p, ok := s.profile(a.Profile); ok {
				v.Harness = p.Provider
			}
		}
		// An executor's context (its native key) says its mode.
		if c, ok := contexts[a.NativeKey]; ok {
			v.HighPermission = highPermission(c)
		}
		v.Awake = s.awake(a, v.Status)
	} else {
		v.Delivery, v.DeliveryDetail = s.sessionDelivery(ctx, a, settings)
		if o.Status == task.StatusStopped {
			v.DeliveryDetail = "The session is stopped. Cuejack refuses new messages to it and does not queue them."
		}
	}
	if role == Owner {
		v.NativeKey, v.MCP, v.Grant = a.NativeKey, s.mcp.get(a.Originator), a.Grant
		v.ForgetReason, v.ForgotAt, v.Hidden = a.ForgetReason, a.ForgotAt, a.Hidden()
		v.Launcher, v.Originator = a.Launcher, a.Originator
		// A session's native key is the one that serves its role now, not
		// the key its entry was first stored under.
		if a.Kind == task.KindSession {
			if _, native, ok := s.nativeOf(ctx, a.Originator); ok {
				v.NativeKey = native
			}
		}
	}
	return v
}

// sessionDelivery classifies one session's delivery as setup does for its
// harness (classifyDelivery), and for a pull plugin's session by whether
// its own waiter is live. A joined session has no plugin: it pulls.
func (s *Service) sessionDelivery(ctx context.Context, a task.Agent, settings task.Settings) (string, string) {
	if a.Kind == task.KindJoined {
		return "pull", "the session joined through MCP and reads notices on its next Cuejack tool call"
	}
	p, ok := s.plugins.For(a.Originator)
	var waiter *Liveness
	if ok && p.Kind() == harness.Pull {
		// Not found is a session whose waiter never registered.
		o, err := s.store.OriginatorByID(ctx, a.Originator)
		l := liveness(o, time.Now())
		if err != nil && !errors.Is(err, task.ErrNotFound) {
			l = Liveness{Reason: "its waiter could not be read"}
		}
		waiter = &l
	}
	return classifyDelivery(p, ok, settings.Originators, waiter)
}

// MayStillRun ends the why of an unverifiable agent.
const MayStillRun = "It may still run."

// RecordMCP keeps the MCP era of the caller's last call in daemon memory,
// so the owner sees which era a client uses. The latest report
// wins. A joined caller's report holds only on its current connection, as
// every joined call.
func (s *Service) RecordMCP(ctx context.Context, role Role, in MCPRequest) (Observed, error) {
	if err := require(role, Agent, "recording the MCP era"); err != nil {
		return Observed{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return Observed{}, err
	}
	if (in.Era != EraLegacy && in.Era != EraModern) || len(in.Protocol) > 64 || len(in.Client) > 256 || len(in.Catalog) > 64 ||
		in.Relay < 0 || in.Relay > 1000 || strings.ContainsAny(in.Protocol+in.Client+in.Catalog, "\n\r") {
		return Observed{}, fail(InvalidArgument, "Give era legacy or modern, a protocol of 64 bytes or less, a client of 256 bytes or less, "+
			"a catalog of 64 bytes or less, each on one line, and a relay protocol from 0 to 1000.")
	}
	var calledAt time.Time
	if in.CalledAt != "" {
		calledAt, err = time.Parse(time.RFC3339Nano, in.CalledAt)
		if err != nil || calledAt.After(time.Now()) {
			return Observed{}, fail(InvalidArgument, "Give calledAt as a past RFC3339 timestamp.")
		}
	}
	if err := s.store.CheckFence(ctx); err != nil {
		return Observed{}, translate(err, agentMessages)
	}
	// Every bound MCP call reports its era, also from a long-lived Codex
	// relay whose first-call roster registration is already cached.
	p, ok := s.plugins.For(who)
	if ok && p.Kind() == harness.Push {
		if err := s.store.ContactAgent(ctx, who, calledAt); err != nil {
			return Observed{}, translate(err, agentMessages)
		}
	}
	// A bound Cuejack call is a turn the session ran, also
	// one made before the Mod reported its first turn.
	if _, gated := p.(harness.TurnGate); ok && gated {
		if _, err := s.store.MarkTurned(ctx, who); err != nil {
			return Observed{}, translate(err, agentMessages)
		}
	}
	s.mcp.set(who, MCPUse{Era: in.Era, Protocol: in.Protocol, Client: in.Client, Relay: in.Relay, Catalog: in.Catalog, SeenAt: task.Stamp(time.Now())})
	return Observed{Recorded: true}, nil
}

// RegisterAgent puts the caller's own session on the roster (a Codex
// thread's first call): its plugin must exist and accept the address. When
// the cwd is not given, the plugin's observation supplies it if it can.
func (s *Service) RegisterAgent(ctx context.Context, role Role, in RegisterAgentRequest) (AgentView, error) {
	if err := require(role, Agent, "registering an agent"); err != nil {
		return AgentView{}, err
	}
	p, native, ok := s.nativeOf(ctx, in.Originator)
	if !ok {
		return AgentView{}, fail(InvalidArgument, "The originator "+quote(in.Originator)+" has no plugin. Only harness sessions can join the roster in this way.")
	}
	if len(in.Address) > 0 {
		if err := p.CheckAddress(in.Address); err != nil {
			return AgentView{}, fail(InvalidArgument, err.Error())
		}
	}
	// A session that does not report its surface ("") is found under any
	// surface; its plugin reads where it was made.
	surface := in.Surface
	ctx, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	pass := harness.NewPass()
	defer pass.Close()
	// The roster target is the caller's role, which its binder resolved;
	// its native session comes from nativeOf.
	a, err := s.registerAgent(ctx, pass, p, in.Originator, native, surface, in.Cwd, in.Address, false, 0)
	if err != nil {
		return AgentView{}, translate(err, agentMessages)
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return AgentView{}, translate(err, agentMessages)
	}
	return s.view(ctx, role, in.Originator, a, harness.Observation{Status: task.StatusUnverifiable}, settings, s.executorContexts(ctx, []task.Agent{a})), nil
}

// registerAgent records a plugin's session, native, under the role it
// serves, with its place: cwd as given, or as the plugin observes it, and
// its repository key, computed here once.
func (s *Service) registerAgent(ctx context.Context, pass *harness.Pass, p harness.Attached, role, native, surface, cwd string, address json.RawMessage, enumerated bool, ended int64) (task.Agent, error) {
	if cwd != "" && (!filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd) {
		return task.Agent{}, task.ErrInvalid
	}
	if o, ok := p.(harness.Observer); ok && cwd == "" && len(address) > 0 {
		t := harness.Target{Originator: role, Native: native, Address: address}
		cwd = o.Observe(ctx, pass, []harness.Target{t}, false)[native].Cwd
	}
	repository := ""
	if cwd != "" {
		repository = worktree.Repository(ctx, cwd)
	}
	return s.store.RegisterAgent(ctx, task.AgentRegistration{Enumerated: enumerated, Ended: ended, Harness: p.Name(), Surface: surface, NativeKey: native, Originator: role,
		Cwd: cwd, Repository: repository, Address: address})
}

// sessionAgent is the roster registration a pull session's waiter carries.
func sessionAgent(ctx context.Context, p harness.Attached, native string, in WaiterRequest) (*task.AgentRegistration, error) {
	r := &task.AgentRegistration{Harness: p.Name(), Surface: in.Surface, NativeKey: native, Cwd: in.Cwd}
	// A new session of a TurnGate is listed after its first turn.
	_, r.Untried = p.(harness.TurnGate)
	if r.Surface == "" {
		r.Surface = "cli"
	}
	// The address only lets the plugin read the session (its
	// conversation): one the plugin refuses is left out, and the waiter,
	// which carries delivery, still registers.
	if len(in.Address) > 0 && p.CheckAddress(in.Address) == nil {
		r.Address = in.Address
	}
	if r.Cwd != "" {
		if !filepath.IsAbs(r.Cwd) || filepath.Clean(r.Cwd) != r.Cwd {
			return nil, fail(InvalidArgument, "The cwd must be an absolute, clean path.")
		}
		r.Repository = worktree.Repository(ctx, r.Cwd)
	}
	return r, nil
}

// Observe records what a pull session's driver reports of its turns (turn
// start and end with a bounded tail), under its waiter: a report from a
// waiter that a newer one replaced is refused, so an old connection never
// overrides a newer one. The daemon orders one waiter's reports by seq: a
// report that is not newer than the newest recorded is Stale, a final
// answer.
func (s *Service) Observe(ctx context.Context, role Role, in ObserveRequest) (Observed, error) {
	if err := require(role, Agent, "reporting activity"); err != nil {
		return Observed{}, err
	}
	p, err := s.pull(in.Originator)
	if err != nil {
		return Observed{}, err
	}
	var probe map[string]any
	if json.Unmarshal(in.Activity, &probe) != nil || probe == nil {
		return Observed{}, fail(InvalidArgument, "The activity must be a JSON object.")
	}
	// A report that shows a turn lists the session from now on, in the
	// report's own transaction.
	g, gated := p.(harness.TurnGate)
	var turned bool
	var said harness.Reply
	if gated {
		turned, said = g.Turned(in.Activity)
	}
	session, at, err := s.store.ObserveSession(ctx, in.Originator, in.Waiter, in.Seq, in.Activity, turned)
	if errors.Is(err, task.ErrStaleReport) {
		return Observed{Stale: true}, nil
	}
	if err != nil {
		return Observed{}, translate(err, messages{
			invalid:  "The activity must be a JSON object of 16 KiB or less. Give the originator, the waiter and a seq of 1 or more.",
			notFound: waiterMessages.notFound,
			conflict: waiterMessages.conflict,
		})
	}
	s.replies.keep(session, sessionReply(said), replyOrder{in.Originator, at.Incarnation, in.Seq})
	s.conversationReported(in.Originator, in.Activity)
	return Observed{Recorded: true}, nil
}

// Asked reports whether the originator's running turn cannot end quietly, since
// the user may wait for an answer, as the newest report of the session's current waiter says; false without one that
// says it.
func (s *Service) Asked(ctx context.Context, role Role, originator string) (bool, error) {
	if err := require(role, Agent, "reading the turn's start"); err != nil {
		return false, err
	}
	a, err := s.store.CurrentAgent(ctx, originator)
	if err != nil || a == nil {
		return false, translate(err, messages{})
	}
	var turn struct {
		State string `json:"state"`
		Asked bool   `json:"asked"`
	}
	_ = json.Unmarshal(a.Observation, &turn) // a driver's own form, or none: no evidence
	return turn.Asked && turn.State == "working" && a.Generation == a.Waiter, nil
}

// clean bounds s to n bytes on a rune boundary and drops control and format
// characters other than newlines and tabs.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !(unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return r
		}
		return -1
	}, s)
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// oneLine keeps the first line of s, marking a cut.
func oneLine(s string) string {
	first, _, cut := strings.Cut(strings.TrimSpace(s), "\n")
	if cut {
		return first + " …"
	}
	return first
}

// Ago is the age of t at now, rounded down to one unit: "40s ago", "3m
// ago", "2h ago", "5d ago".
func Ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", max(0, int(d/time.Second)))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
}

// shown is the shown name of the agent with handle and recorded name r
// (task.Shown), without its source.
func shown(r task.RecordedName, handle string) task.ShownName {
	name, _ := task.Shown(r, handle)
	return name
}

// agentLabel is an agent's handle with its shown name.
func agentLabel(a task.Agent) string {
	return delivery.Label(a.Handle, a.Name)
}

// withoutMembers leaves out, for an agent, the executors of swarm members:
// a member's tasks, activity and counts stay inside its swarm.
// The owner sees them.
func (s *Service) withoutMembers(ctx context.Context, role Role, list []task.Agent) ([]task.Agent, error) {
	if role == Owner {
		return list, nil
	}
	var ids []string
	for _, a := range list {
		if a.Kind == task.KindExecutor {
			ids = append(ids, a.NativeKey)
		}
	}
	members, err := s.store.MemberContexts(ctx, ids)
	if err != nil || len(members) == 0 {
		return list, err
	}
	out := list[:0:0]
	for _, a := range list {
		if a.Kind != task.KindExecutor || !members[a.NativeKey] {
			out = append(out, a)
		}
	}
	return out, nil
}
