package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// SubscribeRequest is a connected agent's webhook subscription for one of
// its joined handles (remote-channels.md, events.md). Its id and target are
// the webhook's (internal/events); the service stores them under the
// handle's fence.
type SubscribeRequest struct {
	Bind    BindRequest
	ID      string
	Target  json.RawMessage
	Expires time.Time
}

var subscriptionMessages = messages{
	invalid:  "The subscription is not valid.",
	notFound: "No subscription has this id for this caller.",
}

// Subscribe stores a channel subscription for the caller's handle: in one
// transaction the handle must be active and the caller's grant's, and the
// grant active. A handle has one subscription; a repeat with the same id
// refreshes it. Agent only, connected agents only.
func (s *Service) Subscribe(ctx context.Context, role Role, in SubscribeRequest) (task.Subscription, error) {
	if err := require(role, Agent, "subscribing to a channel"); err != nil {
		return task.Subscription{}, err
	}
	if in.Bind.Grant == "" {
		return task.Subscription{}, fail(PermissionDenied, "Only a connected agent subscribes to a channel.")
	}
	// One route per originator: no webhook while a push stream is open.
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	if _, open := s.streams.open[task.JoinedPrefix+in.Bind.Handle]; open {
		return task.Subscription{}, fail(PermissionDenied, "This handle's events go to its open push stream (events/stream). Subscribe after it ends.")
	}
	sub, err := s.store.Subscribe(WithJoined(ctx, in.Bind), task.Subscription{ID: in.ID, Grant: in.Bind.Grant,
		Originator: task.JoinedPrefix + in.Bind.Handle, Target: in.Target, ExpiresAt: task.Stamp(in.Expires)})
	var r *task.HandleRefusal
	switch {
	case err == nil:
		return sub, nil
	case errors.Is(err, task.ErrRouted):
		return task.Subscription{}, fail(PermissionDenied, "This handle has events that a poll gave and no later poll confirmed. "+
			"Poll once more with your latest cursor, then subscribe.")
	case errors.As(err, &r) || !errors.Is(err, task.ErrInvalid):
		return task.Subscription{}, joinedError(err, in.Bind.Handle)
	}
	// The store's own check: the target or the expiry, not the handle.
	return task.Subscription{}, translate(err, subscriptionMessages)
}

// Subscription returns the grant's subscription id. Agent only.
func (s *Service) Subscription(ctx context.Context, role Role, grant, id string) (task.Subscription, error) {
	if err := require(role, Agent, "reading a subscription"); err != nil {
		return task.Subscription{}, err
	}
	sub, err := s.store.GrantSubscription(ctx, grant, id)
	if err != nil {
		return task.Subscription{}, translate(err, subscriptionMessages)
	}
	return sub, nil
}

// Unsubscribe ends the grant's subscription id; it is idempotent, and
// another grant's subscription is not touched. Agent only.
func (s *Service) Unsubscribe(ctx context.Context, role Role, grant, id string) error {
	if err := require(role, Agent, "unsubscribing from a channel"); err != nil {
		return err
	}
	return translate(s.store.Unsubscribe(ctx, grant, id), subscriptionMessages)
}
