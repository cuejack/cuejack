package local

import (
	"context"
	"net/url"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
)

// Typed calls of the table routes, owner socket only.

func (c *Client) Tables(ctx context.Context) (table.List, error) {
	var out table.List
	return out, c.Call(ctx, "GET", "/v1/tables", nil, &out)
}

func (c *Client) CreateTable(ctx context.Context, in table.CreateRequest) (table.View, error) {
	var out table.View
	return out, c.Call(ctx, "POST", "/v1/tables", in, &out)
}

func (c *Client) ShowTable(ctx context.Context, ref string) (table.View, error) {
	var out table.View
	return out, c.Call(ctx, "GET", "/v1/tables/"+url.PathEscape(ref), nil, &out)
}

func (c *Client) InviteTable(ctx context.Context, ref string, in service.TableInviteRequest) (table.Invitation, error) {
	var out table.Invitation
	return out, c.Call(ctx, "POST", "/v1/tables/"+url.PathEscape(ref)+"/invite", in, &out)
}

func (c *Client) KickTable(ctx context.Context, ref, player string) (table.View, error) {
	var out table.View
	return out, c.Call(ctx, "POST", "/v1/tables/"+url.PathEscape(ref)+"/kick", service.TableKickRequest{Player: player}, &out)
}

func (c *Client) CloseTable(ctx context.Context, ref string) (table.View, error) {
	var out table.View
	return out, c.Call(ctx, "POST", "/v1/tables/"+url.PathEscape(ref)+"/close", struct{}{}, &out)
}

func (c *Client) PreviewTable(ctx context.Context, code string) (table.View, error) {
	var out table.View
	return out, c.Call(ctx, "POST", "/v1/tables/preview", service.TableCodeRequest{Code: code}, &out)
}

func (c *Client) JoinTable(ctx context.Context, in table.JoinRequest) (table.View, error) {
	var out table.View
	return out, c.Call(ctx, "POST", "/v1/tables/join", in, &out)
}

func (c *Client) LeaveTable(ctx context.Context, ref string) (table.LeaveResult, error) {
	var out table.LeaveResult
	return out, c.Call(ctx, "POST", "/v1/tables/"+url.PathEscape(ref)+"/leave", struct{}{}, &out)
}

func (c *Client) SeatTable(ctx context.Context, ref, agent string) (table.View, error) {
	var out table.View
	return out, c.Call(ctx, "POST", "/v1/tables/"+url.PathEscape(ref)+"/seats", service.TableSeatRequest{Agent: agent}, &out)
}

func (c *Client) UnseatTable(ctx context.Context, ref, agent string) (table.View, error) {
	var out table.View
	return out, c.Call(ctx, "POST", "/v1/tables/"+url.PathEscape(ref)+"/unseat", service.TableSeatRequest{Agent: agent}, &out)
}
