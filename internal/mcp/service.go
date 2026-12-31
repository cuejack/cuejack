package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Service is what the originator tools call, one operation each, with agent
// authority. The daemon serves them through AgentService. Every error is a
// *service.Error or, for a call that got no answer, another error.
type Service interface {
	Delegate(ctx context.Context, in service.DelegateRequest) (service.Task, error)
	Message(ctx context.Context, taskID string, in service.MessageRequest) (service.Message, error)
	Tasks(ctx context.Context, q service.TasksQuery) (service.TaskPage, error)
	Task(ctx context.Context, id string, q service.TaskQuery) (service.TaskDetail, error)
	Watch(ctx context.Context, in service.WatchRequest) (service.WatchPage, error)
	Notices(ctx context.Context, in service.NoticesRequest, wait time.Duration) (service.Notices, error)
	AcceptTasks(ctx context.Context, in service.AcceptRequest) (service.Acceptances, error)
	Cancel(ctx context.Context, id string, in service.CancelRequest) (service.Task, error)
	Claim(ctx context.Context, in service.ClaimRequest) (service.Claims, error)
	Decide(ctx context.Context, id string, in service.DecideRequest) (service.Approval, error)
	Answer(ctx context.Context, id string, in service.AnswerRequest) (service.Question, error)
	Providers(ctx context.Context, machine string) (service.ProviderList, error)
	Usage(ctx context.Context, in service.UsageQuery) (service.UsageAnswer, error)
	Agents(ctx context.Context, in service.AgentsRequest) (service.AgentList, error)
	Agent(ctx context.Context, in service.AgentRequest) (service.AgentDetail, error)
	Send(ctx context.Context, in service.SendRequest) (service.SendReceipt, error)
	Report(ctx context.Context, in service.PeerReportRequest) (service.PeerAnswer, error)
	// Asked is whether the session's user may wait for an answer from its running
	// turn, as the session's own hooks say; false without that evidence.
	Asked(ctx context.Context, originator string) (bool, error)
	Join(ctx context.Context, in service.JoinRequest) (service.Joined, error)
	BindJoined(ctx context.Context, in service.BindRequest) (service.Joined, error)
	Leave(ctx context.Context, in service.BindRequest) (service.Joined, error)
	// The channel subscriptions of a connected agent (remote-channels.md).
	Subscribe(ctx context.Context, in service.SubscribeRequest) (task.Subscription, error)
	Subscription(ctx context.Context, grant, id string) (task.Subscription, error)
	Unsubscribe(ctx context.Context, grant, id string) error
	// PollEvents serves an events poll (events.md).
	PollEvents(ctx context.Context, in service.EventsPollRequest) (service.EventsPoll, error)
	// StreamEvents serves an events push stream until it ends (events.md).
	StreamEvents(ctx context.Context, in service.EventsStreamRequest, send func(context.Context, service.StreamItem) error) error
	RegisterOriginator(ctx context.Context, in service.RegisterRequest) (service.Registration, error)
	RegisterAgent(ctx context.Context, in service.RegisterAgentRequest) (service.AgentView, error)
	Liveness(ctx context.Context, originator string) (service.Liveness, error)
	// ReportRead records that the bound session read a task's report.
	ReportRead(ctx context.Context, originator, taskID string, r service.Report) error
	// TakeCallSession gives, once, the session key that a Mod named for a
	// tool call.
	TakeCallSession(call string) (session string, named bool)
	// Resolve is the call entry's resolution of a bound caller's session
	// key: the role it serves, refused for a session that continued in
	// another one.
	Resolve(ctx context.Context, originator string) (string, error)
	// CheckCaller applies the identity-entry rule to the originator of
	// the explicit mode.
	CheckCaller(ctx context.Context, originator string) error
	Settings(ctx context.Context) (service.Settings, error)
	RecordMCP(ctx context.Context, in service.MCPRequest) (service.Observed, error)
	Hook(ctx context.Context, in service.HookRequest) (service.HookAnswer, error)
	// The load of a Loader's relay connection.
	OpenLoad(ctx context.Context, in service.LoadRequest) (*service.Load, error)
	BindLoad(ctx context.Context, l *service.Load, originator, cwd string, address, delivery json.RawMessage) error
	ReportLoad(l *service.Load, observation json.RawMessage)
	CloseLoad(ctx context.Context, l *service.Load, release bool) error
}

// AgentService is the daemon's own service with the agent role fixed, as the
// agent socket fixes it: nothing a relay sends can choose another role.
// Errors are what the agent socket would answer: a service error as it is, a
// cancelled call as unavailable (its outcome is unknown), and any other error
// as internal without its text.
func AgentService(s *service.Service) Service { return agentService{s} }

type agentService struct{ s *service.Service }

const agent = service.Agent

// asAgent maps err as the agent socket does.
func asAgent[T any](out T, err error) (T, error) {
	var e *service.Error
	switch {
	case err == nil, errors.As(err, &e):
		return out, err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return out, service.ErrCancelled
	}
	return out, &service.Error{Code: service.Internal, Message: "internal service error"}
}

func (a agentService) Delegate(ctx context.Context, in service.DelegateRequest) (service.Task, error) {
	return asAgent(a.s.Delegate(ctx, agent, in))
}

func (a agentService) Message(ctx context.Context, taskID string, in service.MessageRequest) (service.Message, error) {
	return asAgent(a.s.Message(ctx, agent, taskID, in))
}

func (a agentService) Tasks(ctx context.Context, q service.TasksQuery) (service.TaskPage, error) {
	return asAgent(a.s.Tasks(ctx, agent, q))
}

func (a agentService) Task(ctx context.Context, id string, q service.TaskQuery) (service.TaskDetail, error) {
	return asAgent(a.s.Task(ctx, agent, id, q))
}

func (a agentService) Watch(ctx context.Context, in service.WatchRequest) (service.WatchPage, error) {
	return asAgent(a.s.Watch(ctx, agent, in))
}

func (a agentService) Notices(ctx context.Context, in service.NoticesRequest, wait time.Duration) (service.Notices, error) {
	in.Wait = wait
	return asAgent(a.s.Notices(ctx, agent, in))
}

func (a agentService) AcceptTasks(ctx context.Context, in service.AcceptRequest) (service.Acceptances, error) {
	return asAgent(a.s.AcceptTasks(ctx, agent, in))
}

func (a agentService) Cancel(ctx context.Context, id string, in service.CancelRequest) (service.Task, error) {
	return asAgent(a.s.Cancel(ctx, agent, id, in))
}

func (a agentService) Claim(ctx context.Context, in service.ClaimRequest) (service.Claims, error) {
	return asAgent(a.s.Claim(ctx, agent, in))
}

func (a agentService) Decide(ctx context.Context, id string, in service.DecideRequest) (service.Approval, error) {
	return asAgent(a.s.Decide(ctx, agent, id, in))
}

func (a agentService) Answer(ctx context.Context, id string, in service.AnswerRequest) (service.Question, error) {
	return asAgent(a.s.Answer(ctx, agent, id, in))
}

func (a agentService) Providers(ctx context.Context, machine string) (service.ProviderList, error) {
	return asAgent(a.s.MachineProviders(ctx, agent, machine))
}

func (a agentService) Usage(ctx context.Context, in service.UsageQuery) (service.UsageAnswer, error) {
	return asAgent(a.s.Usage(ctx, agent, in))
}

func (a agentService) Agents(ctx context.Context, in service.AgentsRequest) (service.AgentList, error) {
	return asAgent(a.s.Agents(ctx, agent, in))
}

func (a agentService) Agent(ctx context.Context, in service.AgentRequest) (service.AgentDetail, error) {
	return asAgent(a.s.Agent(ctx, agent, in))
}

func (a agentService) Send(ctx context.Context, in service.SendRequest) (service.SendReceipt, error) {
	return asAgent(a.s.Send(ctx, agent, in))
}

func (a agentService) Report(ctx context.Context, in service.PeerReportRequest) (service.PeerAnswer, error) {
	return asAgent(a.s.Report(ctx, agent, in))
}

func (a agentService) Join(ctx context.Context, in service.JoinRequest) (service.Joined, error) {
	return asAgent(a.s.Join(ctx, agent, in))
}

func (a agentService) BindJoined(ctx context.Context, in service.BindRequest) (service.Joined, error) {
	return asAgent(a.s.BindJoined(ctx, agent, in))
}

func (a agentService) Asked(ctx context.Context, originator string) (bool, error) {
	return asAgent(a.s.Asked(ctx, agent, originator))
}

func (a agentService) Leave(ctx context.Context, in service.BindRequest) (service.Joined, error) {
	return asAgent(a.s.Leave(ctx, agent, in))
}

func (a agentService) RegisterOriginator(ctx context.Context, in service.RegisterRequest) (service.Registration, error) {
	return asAgent(a.s.RegisterOriginator(ctx, agent, in))
}

func (a agentService) RegisterAgent(ctx context.Context, in service.RegisterAgentRequest) (service.AgentView, error) {
	return asAgent(a.s.RegisterAgent(ctx, agent, in))
}

func (a agentService) Liveness(ctx context.Context, originator string) (service.Liveness, error) {
	return asAgent(a.s.Liveness(ctx, agent, originator))
}

func (a agentService) ReportRead(ctx context.Context, originator, taskID string, r service.Report) error {
	_, err := asAgent(struct{}{}, a.s.ReportRead(ctx, agent, originator, taskID, r))
	return err
}

func (a agentService) TakeCallSession(call string) (string, bool) { return a.s.TakeCallSession(call) }

func (a agentService) Resolve(ctx context.Context, originator string) (string, error) {
	return asAgent(a.s.ResolveCaller(ctx, originator))
}

func (a agentService) CheckCaller(ctx context.Context, originator string) error {
	_, err := asAgent(struct{}{}, a.s.CheckCaller(ctx, originator))
	return err
}

func (a agentService) Settings(ctx context.Context) (service.Settings, error) {
	return asAgent(a.s.Settings(ctx, agent))
}

func (a agentService) Subscribe(ctx context.Context, in service.SubscribeRequest) (task.Subscription, error) {
	return asAgent(a.s.Subscribe(ctx, agent, in))
}

func (a agentService) Subscription(ctx context.Context, grant, id string) (task.Subscription, error) {
	return asAgent(a.s.Subscription(ctx, agent, grant, id))
}

func (a agentService) PollEvents(ctx context.Context, in service.EventsPollRequest) (service.EventsPoll, error) {
	return asAgent(a.s.PollEvents(ctx, agent, in))
}

func (a agentService) StreamEvents(ctx context.Context, in service.EventsStreamRequest, send func(context.Context, service.StreamItem) error) error {
	_, err := asAgent(struct{}{}, a.s.StreamEvents(ctx, agent, in, send))
	return err
}

func (a agentService) Unsubscribe(ctx context.Context, grant, id string) error {
	_, err := asAgent(struct{}{}, a.s.Unsubscribe(ctx, agent, grant, id))
	return err
}

func (a agentService) RecordMCP(ctx context.Context, in service.MCPRequest) (service.Observed, error) {
	return asAgent(a.s.RecordMCP(ctx, agent, in))
}

func (a agentService) Hook(ctx context.Context, in service.HookRequest) (service.HookAnswer, error) {
	return asAgent(a.s.Hook(ctx, agent, in))
}

func (a agentService) OpenLoad(ctx context.Context, in service.LoadRequest) (*service.Load, error) {
	return asAgent(a.s.OpenLoad(ctx, agent, in))
}

func (a agentService) BindLoad(ctx context.Context, l *service.Load, originator, cwd string, address, delivery json.RawMessage) error {
	_, err := asAgent(struct{}{}, a.s.BindLoad(ctx, agent, l, originator, cwd, address, delivery))
	return err
}

func (a agentService) ReportLoad(l *service.Load, observation json.RawMessage) {
	a.s.ReportLoad(agent, l, observation)
}

func (a agentService) CloseLoad(ctx context.Context, l *service.Load, release bool) error {
	_, err := asAgent(struct{}{}, a.s.CloseLoad(ctx, agent, l, release))
	return err
}
