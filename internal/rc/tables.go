package rc

import (
	"context"
	"net/http"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
)

// Tables is the owner's table operations a device may call: the
// service's own, with the owner role fixed.
type Tables interface {
	CreateTable(ctx context.Context, in table.CreateRequest) (table.View, error)
	InviteTable(ctx context.Context, id string, in service.TableInviteRequest) (table.Invitation, error)
	PreviewTable(ctx context.Context, code string) (table.View, error)
	JoinTable(ctx context.Context, in table.JoinRequest) (table.View, error)
	// SeatTable seats agent at table id, or takes it off with off.
	SeatTable(ctx context.Context, id, agent string, off bool) (table.View, error)
	KickTable(ctx context.Context, id, player string) (table.View, error)
	LeaveTable(ctx context.Context, id string) (table.LeaveResult, error)
	CloseTable(ctx context.Context, id string) (table.View, error)
}

func (o ownerService) CreateTable(ctx context.Context, in table.CreateRequest) (table.View, error) {
	return asOwner(o.s.CreateTable(ctx, service.Owner, in))
}

func (o ownerService) InviteTable(ctx context.Context, id string, in service.TableInviteRequest) (table.Invitation, error) {
	return asOwner(o.s.InviteTable(ctx, service.Owner, id, in))
}

func (o ownerService) PreviewTable(ctx context.Context, code string) (table.View, error) {
	return asOwner(o.s.PreviewTable(ctx, service.Owner, service.TableCodeRequest{Code: code}))
}

func (o ownerService) JoinTable(ctx context.Context, in table.JoinRequest) (table.View, error) {
	return asOwner(o.s.JoinTable(ctx, service.Owner, in))
}

func (o ownerService) SeatTable(ctx context.Context, id, agent string, off bool) (table.View, error) {
	if off {
		return asOwner(o.s.UnseatTable(ctx, service.Owner, id, service.TableSeatRequest{Agent: agent}))
	}
	return asOwner(o.s.SeatTable(ctx, service.Owner, id, service.TableSeatRequest{Agent: agent}))
}

func (o ownerService) KickTable(ctx context.Context, id, player string) (table.View, error) {
	return asOwner(o.s.KickTable(ctx, service.Owner, id, service.TableKickRequest{Player: player}))
}

func (o ownerService) LeaveTable(ctx context.Context, id string) (table.LeaveResult, error) {
	return asOwner(o.s.LeaveTable(ctx, service.Owner, id))
}

func (o ownerService) CloseTable(ctx context.Context, id string) (table.View, error) {
	return asOwner(o.s.CloseTable(ctx, service.Owner, id))
}

type (
	tableCreateArgs struct {
		Name           string `json:"name"`
		As             string `json:"as"`
		ExpiresSeconds int64  `json:"expiresSeconds,omitempty"`
	}
	tableInviteArgs struct {
		ID             string `json:"id"`
		Reusable       bool   `json:"reusable,omitempty"`
		ExpiresSeconds int64  `json:"expiresSeconds,omitempty"`
	}
	tableCodeArgs struct {
		Code string `json:"code"`
	}
	tableJoinArgs struct {
		Code string `json:"code"`
		As   string `json:"as"`
	}
	tableSeatArgs struct {
		ID    string `json:"id"`
		Agent string `json:"agent"`
	}
	tableKickArgs struct {
		ID     string `json:"id"`
		Player string `json:"player"`
	}
)

// tableOp runs one table call as op does; ok is false for an op that is
// not one.
func (s *Server) tableOp(ctx context.Context, op string, args []byte) (status int, body []byte, ok bool) {
	var v any
	var err error
	switch op {
	case "table.create":
		var in tableCreateArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("a name and as")
			return status, body, true
		}
		v, err = s.owner.CreateTable(ctx, table.CreateRequest{Name: in.Name, As: in.As, ExpiresSeconds: in.ExpiresSeconds})
	case "table.invite":
		var in tableInviteArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("an id")
			return status, body, true
		}
		v, err = s.owner.InviteTable(ctx, in.ID, service.TableInviteRequest{Reusable: in.Reusable, ExpiresSeconds: in.ExpiresSeconds})
	case "table.preview":
		var in tableCodeArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("a code")
			return status, body, true
		}
		v, err = s.owner.PreviewTable(ctx, in.Code)
	case "table.join":
		var in tableJoinArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("a code and as")
			return status, body, true
		}
		v, err = s.owner.JoinTable(ctx, table.JoinRequest{Code: in.Code, As: in.As})
	case "table.seat", "table.unseat":
		var in tableSeatArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("an id and an agent")
			return status, body, true
		}
		v, err = s.owner.SeatTable(ctx, in.ID, in.Agent, op == "table.unseat")
	case "table.kick":
		var in tableKickArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("an id and a player")
			return status, body, true
		}
		v, err = s.owner.KickTable(ctx, in.ID, in.Player)
	case "table.leave":
		var in idArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("an id")
			return status, body, true
		}
		v, err = s.owner.LeaveTable(ctx, in.ID)
	case "table.close":
		var in idArgs
		if !decodeArgs(args, &in) {
			status, body = badArgs("an id")
			return status, body, true
		}
		v, err = s.owner.CloseTable(ctx, in.ID)
	default:
		return 0, nil, false
	}
	if err != nil {
		status, body = errorReply(errorStatus(err))
		return status, body, true
	}
	return http.StatusOK, encodeBody(v), true
}
