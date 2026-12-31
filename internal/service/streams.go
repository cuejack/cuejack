package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/task"
)

// MCP Events push streams (events.md). A stream is one long request of an
// originator: it lives in memory as long as its request, never in the
// ledger, and reads the ledger as a poll does. Its route is the only one
// of its originator while it is open: a poll and a first webhook
// subscription are refused, and a new stream replaces it.

// Stream bounds: open streams per daemon, and per group (a remote grant).
const (
	MaxStreams      = 64
	MaxGroupStreams = 16
)

// streams are the open push streams, one per originator. mu also orders a
// poll's and a webhook subscription's route check with a stream's start.
type streams struct {
	mu   sync.Mutex
	open map[string]*stream
}

type stream struct {
	group string
	end   context.CancelCauseFunc
}

// errReplaced ends a stream that a newer stream of its originator
// replaced.
var errReplaced = errors.New("replaced")

// EventsStreamRequest opens one push stream of an originator: the poll's
// position and floor, the heartbeat interval, the group whose streams are
// bounded together ("" none), and Check, which binds the caller again
// before every pass after the first: its error ends the stream.
type EventsStreamRequest struct {
	Originator  string
	After       int64
	Epoch       string
	FromNow     bool
	MaxAge      time.Duration
	MaxAgeGiven bool
	Heartbeat   time.Duration
	Group       string
	Check       func(context.Context) error
}

// StreamKind is what one stream item is.
type StreamKind int

const (
	// StreamActive: the stream is open, or after a gap open again, at
	// Cursor; Truncated says the gap.
	StreamActive StreamKind = iota
	// StreamEvent: one event, Cursor the position after it.
	StreamEvent
	// StreamHeartbeat: nothing new; Cursor is the position checked.
	StreamHeartbeat
	// StreamError: a pass failed with Err and is tried again; the stream
	// stays open.
	StreamError
)

// StreamItem is one message of a stream.
type StreamItem struct {
	Kind      StreamKind
	Cursor    int64
	Epoch     string
	Truncated bool
	Event     EventDigest
	Err       error
}

// StreamEvents serves one push stream until ctx ends, a send fails, or the
// stream ends. Before its first item an error is a refusal: no stream was
// opened. After it, an error is the stream's end: the binding ended
// (PermissionDenied, NotFound or a handle refusal) or a newer stream of the
// originator replaced it (PermissionDenied). A ctx that ended returns its
// error. A written event is no receipt: a later request's cursor at or
// past it is (the first pass is the receipt of what the request's cursor
// passed, as a poll's). Agent only.
func (s *Service) StreamEvents(ctx context.Context, role Role, in EventsStreamRequest, send func(context.Context, StreamItem) error) error {
	if err := require(role, Agent, "streaming events"); err != nil {
		return err
	}
	if in.Originator == "" || in.After < 0 || in.MaxAge < 0 || in.Heartbeat <= 0 || in.Check == nil {
		return fail(InvalidArgument, "an events stream needs an originator, a position of 0 or more, a heartbeat and a binding check")
	}
	if _, ok := s.plugins.For(in.Originator); ok {
		return fail(PermissionDenied, "This session's notices come by its own Cuejack integration, not by MCP events.")
	}
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	me := &stream{group: in.Group, end: end}
	if err := s.openStream(ctx, in.Originator, me); err != nil {
		return err
	}
	defer s.closeStream(in.Originator, me)
	// Wakes are subscribed before the first read, so no change after that
	// read is lost; the heartbeat's pass covers what no wake carries.
	wake, unsubscribe := s.store.Wake(task.OriginatorWake(in.Originator))
	defer unsubscribe()
	if s.streamOpened != nil {
		s.streamOpened()
	}
	tools := delivery.ToolsFor(s.plugins, in.Originator)
	opt := task.PollOptions{After: in.After, Epoch: in.Epoch, FromNow: in.FromNow, Max: MaxPollEvents, Fit: tools.Fit}
	if in.MaxAgeGiven && !in.FromNow {
		opt.Floor = task.Stamp(time.Now().Add(-in.MaxAge))
	}
	if strings.HasPrefix(in.Originator, task.JoinedPrefix) {
		opt.Plugin = strings.TrimSuffix(task.JoinedPrefix, ":")
	}
	poll, err := s.store.PollEvents(ctx, in.Originator, opt)
	if err != nil {
		return s.streamEnd(ctx, pollError(err, in.Originator))
	}
	heartbeat := time.NewTimer(in.Heartbeat)
	defer heartbeat.Stop()
	// put sends one item, fenced by the stream's life: nothing is sent once
	// its request ended or a newer stream replaced it, and send gets the
	// stream's context, so a send still waiting for its turn is not sent
	// either.
	put := func(item StreamItem) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := send(ctx, item); err != nil {
			return err
		}
		heartbeat.Reset(in.Heartbeat)
		return nil
	}
	// write sends a pass from position from: an active first when it is the
	// first pass or a gap, then each event, the caller's binding checked
	// again before each. It returns the position written up to (the pass's
	// cursor when all of it was sent, else the last item sent), whether
	// anything was sent, and the error that stopped it; bound marks a
	// failed binding check, whose events were not sent.
	write := func(p task.Poll, from int64, active bool) (pos int64, sent, bound bool, err error) {
		pos = from
		if active || p.Truncated {
			// Active's cursor never passes an event that follows it.
			at := p.Cursor
			if len(p.Digests) > 0 {
				at = p.Digests[0].Sequence - 1
			}
			if err := put(StreamItem{Kind: StreamActive, Cursor: at, Epoch: p.Epoch, Truncated: p.Truncated}); err != nil {
				return pos, sent, false, err
			}
			pos, sent = at, true
		}
		for _, d := range p.Digests {
			if err := in.Check(ctx); err != nil {
				return pos, sent, true, err
			}
			// Made just before its own send: the one before may have waited.
			e := s.eventOf(ctx, d, tools)
			if err := put(StreamItem{Kind: StreamEvent, Cursor: e.Cursor, Epoch: p.Epoch, Event: e}); err != nil {
				return pos, sent, false, err
			}
			pos, sent = e.Cursor, true
		}
		return p.Cursor, sent, false, nil
	}
	pos, epoch, more := int64(0), "", false
	// stopped handles an error of a pass: the stream's end (its context,
	// a refused binding or route, a failed send) is returned; a transient
	// read is told as an error, and the next wake or interval tries again
	// from the position written.
	var stopped func(err error, read bool) error
	stopped = func(err error, read bool) error {
		switch {
		case ctx.Err() != nil:
			return s.streamEnd(ctx, nil)
		case !read:
			return err
		case streamEnds(err):
			return s.streamEnd(ctx, err)
		}
		more = false
		if err := put(StreamItem{Kind: StreamError, Err: err}); err != nil {
			return stopped(err, false)
		}
		return nil
	}
	written, _, bound, err := write(poll, in.After, true)
	pos, epoch, more = written, poll.Epoch, poll.HasMore
	if err != nil {
		if end := stopped(err, bound); end != nil {
			return end
		}
	}
	for {
		beat := false
		if !more {
			select {
			case <-ctx.Done():
				return s.streamEnd(ctx, nil)
			case <-wake:
			case <-heartbeat.C:
				beat = true
			}
		}
		if err := in.Check(ctx); err != nil {
			if end := stopped(err, true); end != nil {
				return end
			}
			continue
		}
		poll, err := s.store.PollEvents(ctx, in.Originator, task.PollOptions{After: pos, Epoch: epoch, Hold: true, Max: MaxPollEvents,
			Fit: tools.Fit, Plugin: opt.Plugin})
		if err != nil {
			if end := stopped(pollError(err, in.Originator), true); end != nil {
				return end
			}
			continue
		}
		written, sent, bound, err := write(poll, pos, false)
		pos, epoch, more = written, poll.Epoch, poll.HasMore
		if err != nil {
			if end := stopped(err, bound); end != nil {
				return end
			}
			continue
		}
		if beat && !sent {
			if err := put(StreamItem{Kind: StreamHeartbeat, Cursor: pos, Epoch: epoch}); err != nil {
				return stopped(err, false)
			}
		}
	}
}

// streamEnds says that err ends a stream: the caller's binding or route
// was refused.
func streamEnds(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Code == PermissionDenied || e.Code == NotFound || e.HandleRefused)
}

// streamEnd is the error a stream ends with: a replacement says so, and a
// ctx that ended returns its error.
func (s *Service) streamEnd(ctx context.Context, err error) error {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errReplaced):
		return fail(PermissionDenied, "A newer events stream of this caller replaced this one.")
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return err
}

// openStream makes me the open stream of originator: refused while the
// originator has an active webhook subscription or a bound is reached; an
// open stream of the originator ends, replaced.
func (s *Service) openStream(ctx context.Context, originator string, me *stream) error {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	switch _, err := s.store.ActiveSubscription(ctx, originator); {
	case err == nil:
		return fail(PermissionDenied, "This handle's notices go to its webhook subscription. Ask for events after it ends.")
	case !errors.Is(err, task.ErrNotFound):
		return translate(err, noticeMessages)
	}
	old := s.streams.open[originator]
	total, group := len(s.streams.open), 0
	for _, o := range s.streams.open {
		if me.group != "" && o.group == me.group {
			group++
		}
	}
	if old != nil {
		total--
		if me.group != "" && old.group == me.group {
			group--
		}
	}
	switch {
	case total >= MaxStreams:
		return &Error{Code: Unavailable, Limit: "streams", Message: "This daemon has its most open event streams. Close one or poll."}
	case me.group != "" && group >= MaxGroupStreams:
		return &Error{Code: Unavailable, Limit: "streams", Message: "This grant has its most open event streams. Close one or poll."}
	}
	if old != nil {
		old.end(errReplaced)
	}
	if s.streams.open == nil {
		s.streams.open = map[string]*stream{}
	}
	s.streams.open[originator] = me
	return nil
}

// closeStream removes me, if it is still originator's open stream.
func (s *Service) closeStream(originator string, me *stream) {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	if s.streams.open[originator] == me {
		delete(s.streams.open, originator)
	}
}
