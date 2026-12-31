package mcp

import (
	"context"
	"errors"
	"sort"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// The remote endpoint's webhook subscriptions (remote-channels.md,
// events.md): the core's webhook (internal/events) serves events/subscribe
// and events/unsubscribe through a host that binds every call to the
// caller's grant. Channel plugins only add capabilities.

// channelCapabilities are what the registry's channel plugins add to the
// remote endpoint's capabilities, the first plugin by name keeping a key.
func channelCapabilities(plugins *harness.Registry) map[string]any {
	channels := plugins.Channels()
	names := make([]string, 0, len(channels))
	for name := range channels {
		names = append(names, name)
	}
	sort.Strings(names)
	caps := map[string]any{}
	for _, name := range names {
		for k, v := range channels[name].MCPCapabilities() {
			if _, set := caps[k]; !set {
				caps[k] = v
			}
		}
	}
	return caps
}

// channelHost is the core as the webhook sees it, bound to the caller's
// grant (events.Host).
type channelHost struct {
	svc   Service
	grant string
}

func (h channelHost) Grant() string { return h.grant }

func (h channelHost) bind(handle string) service.BindRequest {
	return service.BindRequest{Handle: handle, Connection: connection(h.grant), Grant: h.grant}
}

func (h channelHost) CheckHandle(ctx context.Context, handle string) error {
	// A channel method is the platform's, not the conversation's call: it
	// does not show a hidden handle again.
	in := h.bind(handle)
	in.NoContact = true
	_, err := h.svc.BindJoined(ctx, in)
	return handleError(err)
}

// handleError is the service's refusal of the handle (service.Error
// HandleRefused) as the webhook sees it, events.Refused. Other errors, a
// refused target too, are mcpError's.
func handleError(err error) error {
	var e *service.Error
	if errors.As(err, &e) && (e.HandleRefused || e.Code == service.PermissionDenied) {
		return &events.Refused{Message: e.Message}
	}
	return mcpError(err)
}

func (h channelHost) Subscription(ctx context.Context, id string) (events.Subscription, error) {
	sub, err := h.svc.Subscription(ctx, h.grant, id)
	var e *service.Error
	if errors.As(err, &e) && e.Code == service.NotFound {
		return events.Subscription{}, events.ErrNoSubscription
	}
	if err != nil {
		return events.Subscription{}, mcpError(err)
	}
	return events.SubscriptionOf(sub), nil
}

func (h channelHost) Subscribe(ctx context.Context, s events.Subscription) (events.Subscription, error) {
	sub, err := h.svc.Subscribe(ctx, service.SubscribeRequest{Bind: h.bind(s.Handle), ID: s.ID, Target: s.Target, Expires: s.Expires})
	if err != nil {
		return events.Subscription{}, handleError(err)
	}
	return events.SubscriptionOf(sub), nil
}

func (h channelHost) Unsubscribe(ctx context.Context, id string) error {
	return mcpError(h.svc.Unsubscribe(ctx, h.grant, id))
}

// mcpError is a service error as a JSON-RPC error: what the caller can
// correct is invalid params with the service's text.
func mcpError(err error) error {
	if err == nil {
		return nil
	}
	var e *service.Error
	if errors.As(err, &e) && e.Code != service.Internal && e.Code != service.Unavailable {
		return &events.Error{Code: events.CodeInvalidParams, Message: "invalid params: " + e.Message}
	}
	if errors.As(err, &e) {
		return &events.Error{Code: events.CodeInternal, Message: e.Message}
	}
	return events.Internal()
}
