package local

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
)

// Typed calls mirror the daemon's routes one operation each, so the CLI and the
// originator MCP server share one encoding of the HTTP API. Every error is a
// decoded *service.Error or a transport error (daemon unreachable).

func (c *Client) Health(ctx context.Context) (map[string]string, error) {
	var out map[string]string
	return out, c.Call(ctx, "GET", "/v1/health", nil, &out)
}

// Delegate records a task. A reply lost in transport is repeated (twice, a
// second apart) with the same request: its key, or for a request without one
// the service's keyless window, returns the original task, not a second one.
func (c *Client) Delegate(ctx context.Context, in service.DelegateRequest) (service.Task, error) {
	var out service.Task
	return out, c.repeat(ctx, "/v1/delegate", in, &out)
}

// Message sends input to a task; like Delegate, it repeats a lost reply with
// the same request.
func (c *Client) Message(ctx context.Context, taskID string, in service.MessageRequest) (service.Message, error) {
	var out service.Message
	return out, c.repeat(ctx, "/v1/tasks/"+url.PathEscape(taskID)+"/message", in, &out)
}

func (c *Client) CreateGrant(ctx context.Context, in service.GrantRequest) (service.IssuedGrant, error) {
	var out service.IssuedGrant
	return out, c.Call(ctx, "POST", "/v1/grants", in, &out)
}

func (c *Client) Grants(ctx context.Context) (service.GrantList, error) {
	var out service.GrantList
	return out, c.Call(ctx, "GET", "/v1/grants", nil, &out)
}

func (c *Client) EnrollDevice(ctx context.Context, in service.EnrollRequest) (service.Enrollment, error) {
	var out service.Enrollment
	return out, c.Call(ctx, "POST", "/v1/devices", in, &out)
}

func (c *Client) Devices(ctx context.Context) (service.DeviceList, error) {
	var out service.DeviceList
	return out, c.Call(ctx, "GET", "/v1/devices", nil, &out)
}

// PhoneConnections reads the connection records that device sent, or every
// device when it is "".
func (c *Client) PhoneConnections(ctx context.Context, device string) (service.DeviceConnectionList, error) {
	var out service.DeviceConnectionList
	return out, c.Call(ctx, "GET", "/v1/devices/connections?device="+url.QueryEscape(device), nil, &out)
}

func (c *Client) ToolFeedback(ctx context.Context, since string) (service.FeedbackList, error) {
	var out service.FeedbackList
	return out, c.Call(ctx, "GET", "/v1/feedback?since="+url.QueryEscape(since), nil, &out)
}

// RelayKeyRequests lists the device relay keys that wait for the owner.
func (c *Client) RelayKeyRequests(ctx context.Context) ([]service.RelayKeyRequest, error) {
	var out []service.RelayKeyRequest
	return out, c.Call(ctx, "GET", "/v1/relay-keys", nil, &out)
}

// ConfirmRelayKey confirms request id, which must still ask for key.
func (c *Client) ConfirmRelayKey(ctx context.Context, id, key string) (service.RelayKeyRequest, error) {
	var out service.RelayKeyRequest
	return out, c.Call(ctx, "POST", "/v1/relay-keys/"+url.PathEscape(id)+"/confirm", map[string]string{"key": key}, &out)
}

func (c *Client) RevokeDevice(ctx context.Context, id string) (service.Device, error) {
	var out service.Device
	return out, c.Call(ctx, "POST", "/v1/devices/"+url.PathEscape(id)+"/revoke", struct{}{}, &out)
}

func (c *Client) RevokeGrant(ctx context.Context, id string) (service.RemoteGrant, error) {
	var out service.RemoteGrant
	return out, c.Call(ctx, "POST", "/v1/grants/"+url.PathEscape(id)+"/revoke", struct{}{}, &out)
}

func (c *Client) SetGrantScope(ctx context.Context, id string, in service.GrantScopeRequest) (service.RemoteGrant, error) {
	var out service.RemoteGrant
	return out, c.Call(ctx, "POST", "/v1/grants/"+url.PathEscape(id)+"/scope", in, &out)
}

func (c *Client) Connections(ctx context.Context) (service.ConnectionList, error) {
	var out service.ConnectionList
	return out, c.Call(ctx, "GET", "/v1/connections", nil, &out)
}

func (c *Client) DecideConnection(ctx context.Context, code string, in service.ConnectionDecision) (service.Connection, error) {
	var out service.Connection
	return out, c.Call(ctx, "POST", "/v1/connections/"+url.PathEscape(code)+"/decide", in, &out)
}

func (c *Client) repeat(ctx context.Context, path string, in, out any) error {
	for try := 0; ; try++ {
		err := c.Call(ctx, "POST", path, in, out)
		var se *service.Error
		if err == nil || errors.As(err, &se) || try == 2 {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

func (c *Client) Tasks(ctx context.Context, q service.TasksQuery) (service.TaskPage, error) {
	var out service.TaskPage
	v := url.Values{"originator": {q.Originator}, "state": {q.State}, "reason": {q.Reason}, "all": {strconv.FormatBool(q.All)}, "cursor": {q.Cursor},
		"assigned": {strconv.FormatBool(q.Assigned)}, "view": {q.View}}
	if q.Limit != 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	return out, c.Call(ctx, "GET", "/v1/tasks?"+v.Encode(), nil, &out)
}

func (c *Client) Task(ctx context.Context, id string, q service.TaskQuery) (service.TaskDetail, error) {
	var out service.TaskDetail
	v := url.Values{"originator": {q.Originator}, "activity": {strconv.Itoa(q.Activity)}}
	if q.ExecutorIncarnation != "" {
		v.Set("executorIncarnation", q.ExecutorIncarnation)
	}
	if q.Head {
		v.Set("head", "true")
	}
	if q.Prewake {
		v.Set("prewake", "true")
	}
	if q.ApprovalID != "" {
		v.Set("approval", q.ApprovalID)
	}
	return out, c.Call(ctx, "GET", "/v1/tasks/"+url.PathEscape(id)+"?"+v.Encode(), nil, &out)
}

// TaskNow reads a task's Now lines, owner only.
func (c *Client) TaskNow(ctx context.Context, id string) ([]service.StatusLine, error) {
	var out []service.StatusLine
	return out, c.Call(ctx, "GET", "/v1/tasks/"+url.PathEscape(id)+"/now", nil, &out)
}

func (c *Client) Cancel(ctx context.Context, id string, in service.CancelRequest) (service.Task, error) {
	var out service.Task
	return out, c.Call(ctx, "POST", "/v1/tasks/"+url.PathEscape(id)+"/cancel", in, &out)
}

func (c *Client) Accept(ctx context.Context, id string, in service.OriginatorRequest) (service.Task, error) {
	var out service.Task
	return out, c.Call(ctx, "POST", "/v1/tasks/"+url.PathEscape(id)+"/accept", in, &out)
}

// AcceptTasks accepts tasks' reports and, with Close, closes their settled
// contexts (service.AcceptTasks).
func (c *Client) AcceptTasks(ctx context.Context, in service.AcceptRequest) (service.Acceptances, error) {
	var out service.Acceptances
	return out, c.Call(ctx, "POST", "/v1/tasks/accept", in, &out)
}

func (c *Client) Resolve(ctx context.Context, id string, in service.ResolveRequest) (service.Task, error) {
	var out service.Task
	return out, c.Call(ctx, "POST", "/v1/tasks/"+url.PathEscape(id)+"/resolve", in, &out)
}

func (c *Client) Ack(ctx context.Context, in service.AckRequest) (map[string]int, error) {
	var out map[string]int
	return out, c.Call(ctx, "POST", "/v1/notices/ack", in, &out)
}

// Digest reads one digest as typed data (owner only).
func (c *Client) Digest(ctx context.Context, id string) (service.DigestView, error) {
	var out service.DigestView
	return out, c.Call(ctx, "GET", "/v1/digests/"+url.PathEscape(id), nil, &out)
}

// SessionView reads each session's open tasks and the notices handed to it
// (owner only); no session reads every listed one.
func (c *Client) SessionView(ctx context.Context, in service.SessionViewRequest) (service.SessionView, error) {
	var out service.SessionView
	q := url.Values{"session": in.Sessions}
	return out, c.Call(ctx, "GET", "/v1/sessions/view?"+q.Encode(), nil, &out)
}

func (c *Client) ReleaseDigest(ctx context.Context, id string, in service.ReleaseDigestRequest) (service.ReleasedDigest, error) {
	var out service.ReleasedDigest
	return out, c.Call(ctx, "POST", "/v1/digests/"+url.PathEscape(id)+"/release", in, &out)
}

func (c *Client) RegisterWaiter(ctx context.Context, in service.WaiterRequest) (service.Liveness, error) {
	var out service.Liveness
	return out, c.Call(ctx, "POST", "/v1/waiters", in, &out)
}

func (c *Client) ReleaseWaiter(ctx context.Context, in service.WaiterRequest) (map[string]bool, error) {
	var out map[string]bool
	return out, c.Call(ctx, "POST", "/v1/waiters/release", in, &out)
}

// Poll is a waiter's bounded long read of its session's notices.
func (c *Client) Poll(ctx context.Context, in service.WaiterRequest, wait time.Duration) (service.Poll, error) {
	var out service.Poll
	return out, c.long(max(wait+5*time.Second, c.http.Timeout)).Call(ctx, "POST", "/v1/waiters/poll?"+url.Values{"wait": {wait.String()}}.Encode(), in, &out)
}

func (c *Client) Originators(ctx context.Context, plugin, cursor string) (service.RegistrationPage, error) {
	var out service.RegistrationPage
	return out, c.Call(ctx, "GET", "/v1/originators?"+url.Values{"plugin": {plugin}, "cursor": {cursor}}.Encode(), nil, &out)
}

func (c *Client) Approvals(ctx context.Context, originator, cursor string, all bool) (service.ApprovalPage, error) {
	var out service.ApprovalPage
	v := url.Values{"originator": {originator}, "all": {strconv.FormatBool(all)}, "cursor": {cursor}}
	return out, c.Call(ctx, "GET", "/v1/approvals?"+v.Encode(), nil, &out)
}

func (c *Client) Approval(ctx context.Context, originator, id string) (service.Approval, error) {
	var out service.Approval
	return out, c.Call(ctx, "GET", "/v1/approvals/"+url.PathEscape(id)+"?"+url.Values{"originator": {originator}}.Encode(), nil, &out)
}

func (c *Client) Decide(ctx context.Context, id string, in service.DecideRequest) (service.Approval, error) {
	var out service.Approval
	return out, c.Call(ctx, "POST", "/v1/approvals/"+url.PathEscape(id)+"/decide", in, &out)
}

func (c *Client) Questions(ctx context.Context, originator, cursor string, all bool) (service.QuestionPage, error) {
	var out service.QuestionPage
	v := url.Values{"originator": {originator}, "all": {strconv.FormatBool(all)}, "cursor": {cursor}}
	return out, c.Call(ctx, "GET", "/v1/questions?"+v.Encode(), nil, &out)
}

func (c *Client) Question(ctx context.Context, originator, id string) (service.Question, error) {
	var out service.Question
	return out, c.Call(ctx, "GET", "/v1/questions/"+url.PathEscape(id)+"?"+url.Values{"originator": {originator}}.Encode(), nil, &out)
}

func (c *Client) Answer(ctx context.Context, id string, in service.AnswerRequest) (service.Question, error) {
	var out service.Question
	return out, c.Call(ctx, "POST", "/v1/questions/"+url.PathEscape(id)+"/answer", in, &out)
}

// Providers lists the providers and profiles a delegation can name.
// Providers lists what this machine offers to delegate with, and the
// paired machines; with machine, what that machine offers.
func (c *Client) Providers(ctx context.Context, machine string) (service.ProviderList, error) {
	var out service.ProviderList
	path := "/v1/providers"
	if machine != "" {
		path += "?" + url.Values{"machine": {machine}}.Encode()
	}
	return out, c.Call(ctx, "GET", path, nil, &out)
}

// Usage reads the token usage: for the owner, of this machine and its paired
// machines; for an agent, of its tasks on this machine.
func (c *Client) Usage(ctx context.Context, in service.UsageQuery) (service.UsageAnswer, error) {
	var out service.UsageAnswer
	v := url.Values{}
	for k, x := range map[string]string{"originator": in.Originator, "since": in.Since, "until": in.Until, "by": in.By, "machine": in.Machine, "zone": in.Zone} {
		if x != "" {
			v.Set(k, x)
		}
	}
	if in.Limit != 0 {
		v.Set("limit", strconv.Itoa(in.Limit))
	}
	if in.Prices {
		v.Set("prices", "true")
	}
	if in.Machines {
		v.Set("machines", "true")
	}
	path := "/v1/usage"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	return out, c.Call(ctx, "GET", path, nil, &out)
}

// LimitsView reads the limit cards' document; seq comes back in the view.
func (c *Client) LimitsView(ctx context.Context, seq int64) (limitsview.View, error) {
	var out limitsview.View
	return out, c.Call(ctx, "GET", "/v1/limits/view?seq="+strconv.FormatInt(seq, 10), nil, &out)
}

// UsageView reads the owner's shaped usage view for a selection; seq comes
// back in the view.
func (c *Client) UsageView(ctx context.Context, sel usageview.Selection, seq int64) (usageview.View, error) {
	var out usageview.View
	v := url.Values{"seq": {strconv.FormatInt(seq, 10)}}
	for k, x := range map[string]string{"period": sel.Period, "from": sel.From, "to": sel.To, "by": sel.By, "machine": sel.Machine, "zone": sel.Zone} {
		if x != "" {
			v.Set(k, x)
		}
	}
	return out, c.Call(ctx, "GET", "/v1/usage/view?"+v.Encode(), nil, &out)
}

func (c *Client) Adjust(ctx context.Context, contextID string, in service.AdjustRequest) (service.Context, error) {
	var out service.Context
	return out, c.Call(ctx, "POST", "/v1/contexts/"+url.PathEscape(contextID)+"/adjust", in, &out)
}

func (c *Client) CloseContext(ctx context.Context, contextID string, in service.OriginatorRequest) (service.Context, error) {
	var out service.Context
	return out, c.Call(ctx, "POST", "/v1/contexts/"+url.PathEscape(contextID)+"/close", in, &out)
}

// CreateWorkspace creates a workspace before any agent works in it.
func (c *Client) CreateWorkspace(ctx context.Context, in service.WorkspaceCreateRequest) (service.CreatedWorkspace, error) {
	var out service.CreatedWorkspace
	return out, c.Call(ctx, "POST", "/v1/workspaces", in, &out)
}

func (c *Client) Workspaces(ctx context.Context, q service.WorkspacesQuery) (service.WorkspaceList, error) {
	var out service.WorkspaceList
	v := url.Values{"originator": {q.Originator}, "all": {strconv.FormatBool(q.All)}}
	return out, c.Call(ctx, "GET", "/v1/workspaces?"+v.Encode(), nil, &out)
}

// Workspace reads a workspace by id, name or display name.
func (c *Client) Workspace(ctx context.Context, ref string, in service.OriginatorRequest) (service.Workspace, error) {
	var out service.Workspace
	v := url.Values{"originator": {in.Originator}}
	return out, c.Call(ctx, "GET", "/v1/workspaces/"+url.PathEscape(ref)+"?"+v.Encode(), nil, &out)
}

func (c *Client) Finished(ctx context.Context, in service.FinishedRequest) (service.FinishedList, error) {
	var out service.FinishedList
	return out, c.Call(ctx, "POST", "/v1/finished", in, &out)
}

func (c *Client) CloseFinished(ctx context.Context, id string) (service.FinishedWorkspace, error) {
	var out service.FinishedWorkspace
	return out, c.Call(ctx, "POST", "/v1/finished/"+url.PathEscape(id)+"/close", struct{}{}, &out)
}

func (c *Client) CloseWorkspace(ctx context.Context, ref string, in service.WorkspaceCloseRequest) (service.Workspace, error) {
	var out service.Workspace
	return out, c.Call(ctx, "POST", "/v1/workspaces/"+url.PathEscape(ref)+"/close", in, &out)
}

func (c *Client) RepoBases(ctx context.Context) (service.RepoBaseList, error) {
	var out service.RepoBaseList
	return out, c.Call(ctx, "GET", "/v1/repo-bases", nil, &out)
}

func (c *Client) ClearRepoBase(ctx context.Context, in service.RepoBaseClearRequest) (service.RepoBase, error) {
	var out service.RepoBase
	return out, c.Call(ctx, "POST", "/v1/repo-bases/clear", in, &out)
}

// Handoff binds a new session to an older session's role (owner only).
func (c *Client) Handoff(ctx context.Context, in service.HandoffRequest) (service.Handoff, error) {
	var out service.Handoff
	return out, c.Call(ctx, "POST", "/v1/sessions/handoff", in, &out)
}

// PurgeCandidates and PurgeSession wait as long as the daemon's purge may
// take.
func (c *Client) PurgeCandidates(ctx context.Context, in service.PurgeRequest) (service.PurgeList, error) {
	var out service.PurgeList
	return out, c.long(purgeWrite).Call(ctx, "POST", "/v1/sessions/purge-candidates", in, &out)
}

func (c *Client) PurgeSession(ctx context.Context, sessionID string, in service.PurgeRequest) (service.PurgeSession, error) {
	var out service.PurgeSession
	return out, c.long(purgeWrite).Call(ctx, "POST", "/v1/sessions/"+url.PathEscape(sessionID)+"/purge", in, &out)
}

// Runtime reads the daemon's runtime health.
func (c *Client) Runtime(ctx context.Context) (service.RuntimeHealth, error) {
	var out service.RuntimeHealth
	return out, c.Call(ctx, "GET", "/v1/runtime", nil, &out)
}

// ReloadPush tells the daemon's push worker to read the key file again and
// returns whether it has.
func (c *Client) ReloadPush(ctx context.Context) (service.PushReload, error) {
	var out service.PushReload
	return out, c.Call(ctx, "POST", "/v1/push/reload", struct{}{}, &out)
}

// RefreshPrices waits as long as an asked price refresh may take.
func (c *Client) RefreshPrices(ctx context.Context) (price.Result, error) {
	var out price.Result
	return out, c.long(priceWrite+5*time.Second).Call(ctx, "POST", "/v1/prices/refresh", struct{}{}, &out)
}

// RuntimeProfile waits as long as the daemon's profile may take.
func (c *Client) RuntimeProfile(ctx context.Context, in service.RuntimeProfileRequest) (service.RuntimeProfile, error) {
	var out service.RuntimeProfile
	return out, c.long(profileWrite).Call(ctx, "POST", "/v1/runtime/profile", in, &out)
}

// Compact waits as long as the daemon's compact may take.
func (c *Client) Compact(ctx context.Context) (service.Compaction, error) {
	var out service.Compaction
	return out, c.long(compactWrite).Call(ctx, "POST", "/v1/ledger/compact", struct{}{}, &out)
}

// long is the client with a longer timeout: a copy of the whole client
// value, so no field is lost; the transport is shared, and the HTTP client
// is copied so concurrent calls keep their own timeout.
func (c *Client) long(d time.Duration) *Client {
	h := *c.http
	h.Timeout = d
	cp := *c
	cp.http = &h
	return &cp
}

func (c *Client) Settings(ctx context.Context) (service.Settings, error) {
	var out service.Settings
	return out, c.Call(ctx, "GET", "/v1/settings", nil, &out)
}

func (c *Client) CreateProfile(ctx context.Context, in service.ProfileWrite) (service.ProfilesChange, error) {
	var out service.ProfilesChange
	return out, c.Call(ctx, "POST", "/v1/profiles", in, &out)
}

func (c *Client) EditProfile(ctx context.Context, in service.ProfileWrite) (service.ProfilesChange, error) {
	var out service.ProfilesChange
	return out, c.Call(ctx, "PATCH", "/v1/profiles/"+url.PathEscape(in.Name), in, &out)
}

func (c *Client) RemoveProfile(ctx context.Context, name string) (service.ProfilesChange, error) {
	var out service.ProfilesChange
	return out, c.Call(ctx, "POST", "/v1/profiles/"+url.PathEscape(name)+"/remove", struct{}{}, &out)
}

func (c *Client) SetProvider(ctx context.Context, in service.ProviderWrite) (service.ProfilesChange, error) {
	var out service.ProfilesChange
	return out, c.Call(ctx, "PATCH", "/v1/providers/"+url.PathEscape(in.Name), in, &out)
}

func (c *Client) RemoveProvider(ctx context.Context, name string) (service.ProfilesChange, error) {
	var out service.ProfilesChange
	return out, c.Call(ctx, "POST", "/v1/providers/"+url.PathEscape(name)+"/remove", struct{}{}, &out)
}

func (c *Client) UpdateSettings(ctx context.Context, in service.SettingsPatch) (service.Settings, error) {
	var out service.Settings
	return out, c.Call(ctx, "PATCH", "/v1/settings", in, &out)
}

func (c *Client) Events(ctx context.Context, taskID string, after int64) ([]service.Event, error) {
	var out []service.Event
	v := url.Values{"task": {taskID}, "after": {strconv.FormatInt(after, 10)}}
	return out, c.Call(ctx, "GET", "/v1/events?"+v.Encode(), nil, &out)
}

// Watch reads one page of a watch, waiting up to wait for deltas.
func (c *Client) Watch(ctx context.Context, in service.WatchRequest) (service.WatchPage, error) {
	var out service.WatchPage
	v := url.Values{"originator": {in.Originator}, "task": {in.TaskID}, "context": {in.ContextID}, "cursor": {in.Cursor},
		"wait": {in.Wait.String()}, "limit": {strconv.Itoa(in.Limit)}}
	if in.Full {
		v.Set("detail", "full")
	}
	err := c.long(max(in.Wait+5*time.Second, c.http.Timeout)).Call(ctx, "GET", "/v1/watch?"+v.Encode(), nil, &out)
	return out, err
}

// Status reads the machine's status snapshot (owner socket). With Since
// and Wait it waits up to Wait for a snapshot whose revision differs.
func (c *Client) Status(ctx context.Context, in service.StatusRequest) (service.Status, error) {
	var out service.Status
	v := url.Values{"closed": {strconv.FormatBool(in.Closed)}, "since": {in.Since}, "wait": {in.Wait.String()}}
	if in.Usage {
		v.Set("usage", "true")
	}
	if in.RefreshUsage {
		v.Set("refresh", "true")
	}
	err := c.long(max(in.Wait+5*time.Second, c.http.Timeout)).Call(ctx, "GET", "/v1/status?"+v.Encode(), nil, &out)
	return out, err
}

// Setup reads the owner's setup (owner socket only); it checks the
// protected folders in.Check names.
func (c *Client) Setup(ctx context.Context, in service.SetupRequest) (service.Setup, error) {
	var out service.Setup
	path := "/v1/setup"
	if len(in.Check) > 0 {
		path += "?" + url.Values{"check": in.Check}.Encode()
	}
	return out, c.Call(ctx, "GET", path, nil, &out)
}

func agentsQuery(in service.AgentsRequest) string {
	return url.Values{"originator": {in.Originator}, "scope": {in.Scope}, "cwd": {in.Cwd}, "gone": {strconv.FormatBool(in.Gone)}}.Encode()
}

func (c *Client) Agents(ctx context.Context, in service.AgentsRequest) (service.AgentList, error) {
	var out service.AgentList
	return out, c.Call(ctx, "GET", "/v1/agents?"+agentsQuery(in), nil, &out)
}

func (c *Client) Agent(ctx context.Context, in service.AgentRequest) (service.AgentDetail, error) {
	var out service.AgentDetail
	return out, c.Call(ctx, "GET", "/v1/agents/"+url.PathEscape(in.Agent)+"?"+agentsQuery(in.AgentsRequest), nil, &out)
}

func (c *Client) ForgetAgent(ctx context.Context, in service.ForgetAgentRequest) (service.AgentView, error) {
	var out service.AgentView
	return out, c.Call(ctx, "POST", "/v1/agents/forget", in, &out)
}

func (c *Client) HideSessions(ctx context.Context, in service.HideSessionsRequest) error {
	return c.Call(ctx, "POST", "/v1/agents/hide", in, &struct{}{})
}

func (c *Client) UnhideAgent(ctx context.Context, in service.AgentRequest) (service.AgentView, error) {
	var out service.AgentView
	return out, c.Call(ctx, "POST", "/v1/agents/unhide", in, &out)
}

// SendInput sends the owner's text to a session the user started (owner
// socket).
func (c *Client) SendInput(ctx context.Context, in service.InputRequest) (service.InputView, error) {
	var out service.InputView
	return out, c.Call(ctx, "POST", "/v1/inputs", in, &out)
}

// Input reads one owner input (owner socket).
func (c *Client) Input(ctx context.Context, id string) (service.InputView, error) {
	var out service.InputView
	return out, c.Call(ctx, "GET", "/v1/inputs/"+url.PathEscape(id), nil, &out)
}

func (c *Client) Machines(ctx context.Context) (service.MachineList, error) {
	var out service.MachineList
	return out, c.Call(ctx, "GET", "/v1/machines", nil, &out)
}

func (c *Client) InviteMachine(ctx context.Context, in service.InviteRequest) (service.MachineInvitation, error) {
	var out service.MachineInvitation
	return out, c.Call(ctx, "POST", "/v1/machines/invite", in, &out)
}

func (c *Client) AddMachine(ctx context.Context, in service.AddMachineRequest) (service.PairedMachine, error) {
	var out service.PairedMachine
	return out, c.Call(ctx, "POST", "/v1/machines", in, &out)
}

func (c *Client) RevokeMachine(ctx context.Context, ref string) (service.MachineGrant, error) {
	var out service.MachineGrant
	return out, c.Call(ctx, "POST", "/v1/machines/"+url.PathEscape(ref)+"/revoke", struct{}{}, &out)
}

func (c *Client) RemoveMachine(ctx context.Context, ref string) (service.PairedMachine, error) {
	var out service.PairedMachine
	return out, c.Call(ctx, "POST", "/v1/machines/"+url.PathEscape(ref)+"/remove", struct{}{}, &out)
}

// MachineAddress changes or reads the typed direct addresses of a paired
// machine.
func (c *Client) MachineAddress(ctx context.Context, ref string, in service.MachineAddressRequest) (service.MachineAddresses, error) {
	var out service.MachineAddresses
	return out, c.Call(ctx, "POST", "/v1/machines/"+url.PathEscape(ref)+"/address", in, &out)
}

func (c *Client) ResolveOwnerConflict(ctx context.Context, in service.OwnerConflictRequest) (service.MachineList, error) {
	var out service.MachineList
	return out, c.Call(ctx, "POST", "/v1/machines/owner-conflict", in, &out)
}

func (c *Client) SetMachineName(ctx context.Context, in service.MachineNameRequest) (service.MachineName, error) {
	var out service.MachineName
	return out, c.Call(ctx, "POST", "/v1/machines/name", in, &out)
}

func (c *Client) ReleaseRestore(ctx context.Context) (service.MachineIdentity, error) {
	var out service.MachineIdentity
	return out, c.Call(ctx, "POST", "/v1/machines/release", struct{}{}, &out)
}

// Caller resolves the session of a command's shell (service.Caller).
func (c *Client) Caller(ctx context.Context, session string) (service.Caller, error) {
	var out service.Caller
	return out, c.Call(ctx, "GET", "/v1/caller?session="+url.QueryEscape(session), nil, &out)
}

// Schedules.

func (c *Client) CreateSchedule(ctx context.Context, in service.ScheduleRequest) (service.ScheduleView, error) {
	var out service.ScheduleView
	return out, c.Call(ctx, "POST", "/v1/schedules", in, &out)
}

func (c *Client) Schedules(ctx context.Context, q service.ScheduleQuery) (service.ScheduleList, error) {
	v := url.Values{}
	if q.Originator != "" {
		v.Set("originator", q.Originator)
	}
	if q.All {
		v.Set("all", "true")
	}
	var out service.ScheduleList
	return out, c.Call(ctx, "GET", "/v1/schedules?"+v.Encode(), nil, &out)
}

func (c *Client) Schedule(ctx context.Context, ref, originator string) (service.ScheduleView, error) {
	var out service.ScheduleView
	return out, c.Call(ctx, "GET", "/v1/schedules/"+url.PathEscape(ref)+"?originator="+url.QueryEscape(originator), nil, &out)
}

func (c *Client) EditSchedule(ctx context.Context, ref string, in service.ScheduleEditRequest) (service.ScheduleView, error) {
	var out service.ScheduleView
	return out, c.Call(ctx, "PATCH", "/v1/schedules/"+url.PathEscape(ref), in, &out)
}

// ChangeSchedule pauses, resumes, deletes or claims a schedule (verb).
func (c *Client) ChangeSchedule(ctx context.Context, verb, ref, originator string) (service.ScheduleView, error) {
	var out service.ScheduleView
	return out, c.Call(ctx, "POST", "/v1/schedules/"+url.PathEscape(ref)+"/"+verb, service.ScheduleRef{Originator: originator}, &out)
}

func (c *Client) RunSchedule(ctx context.Context, ref, originator string) (service.ScheduleRun, error) {
	var out service.ScheduleRun
	return out, c.Call(ctx, "POST", "/v1/schedules/"+url.PathEscape(ref)+"/run", service.ScheduleRef{Originator: originator}, &out)
}

// Conversation reads a bounded history page without starting or resuming a session.
func (c *Client) Conversation(ctx context.Context, handle, before string) (service.Conversation, error) {
	var out service.Conversation
	return out, c.Call(ctx, "GET", "/v1/agents/"+url.PathEscape(handle)+"/conversation?before="+url.QueryEscape(before), nil, &out)
}
