package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// refusingService answers the handle check and the fenced write with err.
type refusingService struct {
	Service
	err error
}

func (r refusingService) BindJoined(context.Context, service.BindRequest) (service.Joined, error) {
	return service.Joined{}, r.err
}

func (r refusingService) Subscribe(context.Context, service.SubscribeRequest) (task.Subscription, error) {
	return task.Subscription{}, r.err
}

// The service's handle refusal, from the handle check or the fenced
// write, is the one typed refusal; any other refusal (a target over its
// limit) keeps its code, and an internal error stays internal.
func TestChannelHandleRefusalIsTyped(t *testing.T) {
	ctx := context.Background()
	left := &service.Error{Code: service.Conflict, Message: "Handle h left, so it takes no more calls.", HandleRefused: true}
	h := channelHost{svc: refusingService{err: left}, grant: "grant_1"}
	_, err := h.Subscribe(ctx, events.Subscription{ID: "sub_1", Handle: "h"})
	for name, err := range map[string]error{"check": h.CheckHandle(ctx, "h"), "write": err} {
		var r *events.Refused
		if !errors.As(err, &r) || r.Message != left.Message {
			t.Errorf("%s: %#v", name, err)
		}
	}
	h.svc = refusingService{err: &service.Error{Code: service.InvalidArgument, Message: "The subscription is not valid."}}
	_, err = h.Subscribe(ctx, events.Subscription{ID: "sub_1", Handle: "h"})
	if e := events.AsError(err); errors.As(err, new(*events.Refused)) || e.Code != events.CodeInvalidParams {
		t.Errorf("invalid target: %#v", err)
	}
	h.svc = refusingService{err: &service.Error{Code: service.Internal, Message: "disk"}}
	_, err = h.Subscribe(ctx, events.Subscription{ID: "sub_1", Handle: "h"})
	var r *events.Refused
	if errors.As(err, &r) || events.AsError(err).Code != events.CodeInternal {
		t.Errorf("internal: %#v", err)
	}
}
