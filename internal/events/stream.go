package events

import "time"

// Push delivery (the spec's "Push-Based Delivery"): one events/stream
// request per subscription, answered by notifications that each carry the
// request's id as the subscription id, until the client cancels it or the
// server ends it.

// The stream's notifications.
const (
	NotifyActive     = "notifications/events/active"
	NotifyEvent      = "notifications/events/event"
	NotifyHeartbeat  = "notifications/events/heartbeat"
	NotifyError      = "notifications/events/error"
	NotifyTerminated = "notifications/events/terminated"
)

// MetaSubscriptionID is the `_meta` key of the subscription id: the id of
// the events/stream request (the core protocol's key).
const MetaSubscriptionID = "io.modelcontextprotocol/subscriptionId"

// Heartbeat bounds (the spec's "Lifecycle"): 30 s without a suggestion; a
// suggestion is clamped to 10 to 60 s on HTTP, where intermediaries close
// idle connections, and to 30 to 300 s on stdio, where the end of the
// output tells the client of a dead server.
const DefaultHeartbeat = 30 * time.Second

// Heartbeat is the interval granted for a client's suggestion, when given
// (a given 0 is clamped like any other), on stdio or HTTP.
func Heartbeat(suggested time.Duration, given, stdio bool) time.Duration {
	if !given {
		return DefaultHeartbeat
	}
	lo, hi := 10*time.Second, 60*time.Second
	if stdio {
		lo, hi = 30*time.Second, 300*time.Second
	}
	return min(max(suggested, lo), hi)
}

// StreamWrite bounds one notification of a stream: a write that has not
// started in this time ends the stream.
const StreamWrite = 10 * time.Second

// Notification is params of a stream notification: its fields and the
// subscription id.
func Notification(id any, fields map[string]any) map[string]any {
	out := map[string]any{"_meta": map[string]any{MetaSubscriptionID: id}}
	for k, v := range fields {
		out[k] = v
	}
	return out
}
