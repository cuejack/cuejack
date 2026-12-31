package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/task"
)

// MCP Events polls.

// EventsPollRequest is one events poll of an originator. After is the
// position the client's cursor names; FromNow, that it named none.
type EventsPollRequest struct {
	Originator string
	After      int64
	// Epoch is the ledger history the position belongs to.
	Epoch   string
	FromNow bool
	// MaxAge is the client's maxAgeMs when MaxAgeGiven; 0 given is "now".
	MaxAge      time.Duration
	MaxAgeGiven bool
	// Max bounds the events (1 to MaxPollEvents).
	Max int
}

// MaxPollEvents bounds one poll's events: four digests of at most 64 KiB of
// text each.
const MaxPollEvents = 4

// EventsPoll is a poll's answer: its events, oldest first, the position
// after them, and whether the request's position was not served
// (Truncated) or more events wait (HasMore).
type EventsPoll struct {
	Events    []EventDigest
	Cursor    int64
	Epoch     string
	Truncated bool
	HasMore   bool
}

// EventDigest is one event: a digest of the originator's notices, with the
// text the notices tool shows.
type EventDigest struct {
	ID   string
	Text string
	At   time.Time
	// Cursor is the position after this event.
	Cursor int64
}

// PollEvents serves one events poll. Events are one route of an
// originator's notices, never a second: an originator of a harness
// plugin's session has the plugin's own route, and a handle with a webhook
// subscription its pushes, so both are refused (PermissionDenied). Agent
// only; a joined caller's binding is checked in the poll's transaction.
func (s *Service) PollEvents(ctx context.Context, role Role, in EventsPollRequest) (EventsPoll, error) {
	if err := require(role, Agent, "polling events"); err != nil {
		return EventsPoll{}, err
	}
	if in.Originator == "" || in.Max < 1 || in.Max > MaxPollEvents || in.After < 0 || in.MaxAge < 0 {
		return EventsPoll{}, fail(InvalidArgument, "an events poll needs an originator, a position of 0 or more and 1 to 4 events")
	}
	if _, ok := s.plugins.For(in.Originator); ok {
		return EventsPoll{}, fail(PermissionDenied, "This session's notices come by its own Cuejack integration, not by MCP events.")
	}
	opt := task.PollOptions{After: in.After, Epoch: in.Epoch, FromNow: in.FromNow, Max: in.Max}
	if in.MaxAgeGiven && !in.FromNow {
		opt.Floor = task.Stamp(time.Now().Add(-in.MaxAge))
	}
	if strings.HasPrefix(in.Originator, task.JoinedPrefix) {
		// A joined handle's delivery setting is its pusher's.
		opt.Plugin = strings.TrimSuffix(task.JoinedPrefix, ":")
	}
	tools := delivery.ToolsFor(s.plugins, in.Originator)
	opt.Fit = tools.Fit
	poll, err := s.pollRoute(ctx, in.Originator, opt)
	if err != nil {
		return EventsPoll{}, err
	}
	out := EventsPoll{Cursor: poll.Cursor, Epoch: poll.Epoch, Truncated: poll.Truncated, HasMore: poll.HasMore, Events: []EventDigest{}}
	for _, d := range poll.Digests {
		out.Events = append(out.Events, s.eventOf(ctx, d, tools))
	}
	return out, nil
}

// pollRoute checks the route and commits the poll under the streams' lock,
// so no stream of this originator opens between them. All callers share that
// lock: the files are checked and the text is made after it.
func (s *Service) pollRoute(ctx context.Context, originator string, opt task.PollOptions) (task.Poll, error) {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	if _, open := s.streams.open[originator]; open {
		return task.Poll{}, fail(PermissionDenied, "This caller's events go to its open push stream (events/stream). Poll after it ends.")
	}
	poll, err := s.store.PollEvents(ctx, originator, opt)
	if err != nil {
		return task.Poll{}, pollError(err, originator)
	}
	return poll, nil
}

// pollError is a failed poll or stream pass as the service says it.
func pollError(err error, originator string) error {
	var r *task.HandleRefusal
	switch {
	case errors.Is(err, task.ErrRouted):
		return fail(PermissionDenied, "This handle's notices go to its webhook subscription. Ask for events after it ends.")
	case errors.As(err, &r):
		return joinedError(err, task.HandleOf(originator))
	}
	return translate(err, noticeMessages)
}

// eventOf is a digest as the event sent next: its files are checked now, and
// then its text is made.
func (s *Service) eventOf(ctx context.Context, d task.Digest, tools delivery.Tools) EventDigest {
	s.store.HandOverDigests(ctx, d)
	at, _ := time.Parse(time.RFC3339Nano, d.CreatedAt)
	return EventDigest{ID: d.ID, Text: tools.Text(d), At: at, Cursor: d.Sequence}
}
