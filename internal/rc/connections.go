package rc

import (
	"context"
	"net/http"

	"github.com/cuejack/cuejack/internal/service"
)

// Connections is the owner's connected agent operations a device may call.
type Connections interface {
	RemoveAgent(ctx context.Context, handle string) (service.AgentView, error)
	UnhideAgent(ctx context.Context, handle string) (service.AgentView, error)
	DecideConnection(ctx context.Context, code string, in service.ConnectionDecision) (service.Connection, error)
	Grants(ctx context.Context) (service.GrantList, error)
	SetGrantScope(ctx context.Context, id string, in service.GrantScopeRequest) (service.RemoteGrant, error)
	RevokeGrant(ctx context.Context, id string) (service.RemoteGrant, error)
}

func (o ownerService) DecideConnection(ctx context.Context, code string, in service.ConnectionDecision) (service.Connection, error) {
	return asOwner(o.s.DecideConnection(ctx, service.Owner, code, in))
}

func (o ownerService) Grants(ctx context.Context) (service.GrantList, error) {
	return asOwner(o.s.Grants(ctx, service.Owner))
}

func (o ownerService) SetGrantScope(ctx context.Context, id string, in service.GrantScopeRequest) (service.RemoteGrant, error) {
	return asOwner(o.s.SetGrantScope(ctx, service.Owner, id, in))
}

func (o ownerService) RemoveAgent(ctx context.Context, handle string) (service.AgentView, error) {
	return asOwner(o.s.ForgetAgent(ctx, service.Owner, service.ForgetAgentRequest{Agent: handle, Scope: service.ScopeMachine}))
}

func (o ownerService) UnhideAgent(ctx context.Context, handle string) (service.AgentView, error) {
	return asOwner(o.s.UnhideAgent(ctx, service.Owner, service.AgentRequest{Agent: handle}))
}

func (o ownerService) RevokeGrant(ctx context.Context, id string) (service.RemoteGrant, error) {
	return asOwner(o.s.RevokeGrant(ctx, service.Owner, id))
}

type (
	connectionArgs struct {
		Code    string `json:"code"`
		Approve bool   `json:"approve"`
		AllMacs *bool  `json:"allMacs,omitempty"`
		Risky   string `json:"risky,omitempty"`
	}
	grantScopeArgs struct {
		ID      string `json:"id"`
		AllMacs bool   `json:"allMacs"`
		Risky   string `json:"risky"`
	}
)

// connectionOp runs one connected agent call; ok is false for an op
// that is not one.
func (s *Server) connectionOp(ctx context.Context, op string, args []byte) (status int, body []byte, ok bool) {
	var v any
	var err error
	switch op {
	case "connection.decide":
		var in connectionArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("a code and approve")
			return status, body, true
		}
		v, err = s.owner.DecideConnection(ctx, in.Code, service.ConnectionDecision{Approve: in.Approve, AllMacs: in.AllMacs, Risky: in.Risky})
	case "grant.list":
		if !decodeArgs(args, &struct{}{}) {
			status, body = badArgs("no fields")
			return status, body, true
		}
		v, err = s.owner.Grants(ctx)
	case "grant.scope":
		var in grantScopeArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("an id, allMacs and risky")
			return status, body, true
		}
		v, err = s.owner.SetGrantScope(ctx, in.ID, service.GrantScopeRequest{AllMacs: in.AllMacs, Risky: in.Risky})
	case "grant.revoke":
		var in idArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("an id")
			return status, body, true
		}
		v, err = s.owner.RevokeGrant(ctx, in.ID)
	case "agent.remove":
		var in handleArgs
		if !decodeArgs(args, &in) || in.Handle == "" {
			status, body = badArgs("a handle")
			return status, body, true
		}
		v, err = s.owner.RemoveAgent(ctx, in.Handle)
	case "agent.unhide":
		var in handleArgs
		if !decodeArgs(args, &in) || in.Handle == "" {
			status, body = badArgs("a handle")
			return status, body, true
		}
		v, err = s.owner.UnhideAgent(ctx, in.Handle)
	default:
		return 0, nil, false
	}
	if err != nil {
		status, body = errorReply(errorStatus(err))
		return status, body, true
	}
	return http.StatusOK, encodeBody(v), true
}
