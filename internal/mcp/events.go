package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// MCP Events on the originator servers (events.md): events/list and
// events/poll wherever the connection's binder names one route of
// notices, and events/subscribe and events/unsubscribe on the remote
// endpoint with webhook delivery. internal/events knows the protocol; this
// file binds each request to its caller.

// Poll bounds (events.md): the poll interval the server asks
// for, by transport.
const (
	nextPollLocal  = 2 * time.Second
	nextPollRemote = 10 * time.Second
)

// eventsShape is the events a server with binder b offers, and whether it
// offers any: a joined handle's and an explicit originator's, whose
// notices have no other automatic route. A harness binder's sessions have
// their own (the Claude Code Mod, Codex's push), and an executor never
// subscribes, so neither offers events. Push is offered everywhere events
// are; webhook where the remote caller's grant can take one.
func eventsShape(b Binder, webhook bool) (events.Shape, bool) {
	modes := []string{events.ModePoll, events.ModePush}
	switch v := b.(type) {
	case *Joined:
		if webhook {
			modes = []string{events.ModeWebhook, events.ModePush, events.ModePoll}
		}
		return events.Shape{Handle: true, Modes: modes}, true
	case Explicit:
		return events.Shape{Modes: modes}, true
	case Checked:
		if _, ok := v.Inner.(Explicit); ok {
			return events.Shape{Modes: modes}, true
		}
	}
	return events.Shape{}, false
}

// eventMethods are the events methods and capabilities of a server with
// binder b. webhook, with the remote caller's grant, adds webhook delivery;
// remote says the server is the remote endpoint's (an HTTP transport),
// else stdio.
func eventMethods(c Service, b Binder, webhook *events.Webhook, grant string, remote bool) (map[string]Extension, map[string]any) {
	sh, ok := eventsShape(b, webhook != nil && grant != "")
	if !ok {
		return nil, nil
	}
	next := nextPollLocal
	if remote {
		next = nextPollRemote
	}
	methods := map[string]Extension{
		"events/list": func(context.Context, ExtensionRequest) (map[string]any, *acp.RPCError) {
			return map[string]any{"events": sh.Definitions()}, nil
		},
		"events/poll": func(ctx context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			out, err := poll(ctx, c, b, sh, r.Params, next)
			return out, rpc(err)
		},
		"events/stream": func(ctx context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			out, err := stream(ctx, c, b, sh, r, !remote, grant)
			return out, rpc(err)
		},
	}
	if sh.Offers(events.ModeWebhook) {
		host := channelHost{svc: c, grant: grant}
		methods["events/subscribe"] = func(ctx context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			out, err := webhook.Subscribe(ctx, host, r.Params)
			return out, rpc(err)
		}
		methods["events/unsubscribe"] = func(ctx context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			out, err := webhook.Unsubscribe(ctx, host, r.Params)
			return out, rpc(err)
		}
	}
	return methods, events.Capabilities()
}

// strictMethod says that a method's frame is read strictly (strictFrame).
func strictMethod(method string) bool {
	return strings.HasPrefix(method, "events/") || slices.Contains(strictSkillMethods, method)
}

func rpc(err *events.Error) *acp.RPCError {
	if err == nil {
		return nil
	}
	return &acp.RPCError{Code: err.Code, Message: err.Message, Data: err.Data}
}

// strictFrame reads the envelope of a strict frame from its raw text by
// exact names. The transports' frame decoders match names without case
// and keep the last of two, so "Params" or "Method" could replace what
// the frame says under its exact name; a receipt, or a skill that must be
// the one the request named, must come from an unambiguous request. A
// strict frame is one whose exact method, or whose decoded method, is an
// events method (events/) or a method of the skills extension
// (strictSkillMethods): it must name nothing twice at any depth and have
// only jsonrpc, id, method and params at its top, else -32602. Its method
// and params are then the exact members, never the decoded ones. Any
// other frame is returned as it is.
func strictFrame(f acp.Frame) (acp.Frame, *acp.RPCError) {
	var top map[string]json.RawMessage
	var method string
	if json.Unmarshal(f.Raw, &top) == nil {
		_ = json.Unmarshal(top["method"], &method)
	}
	if !strictMethod(f.Method) && !strictMethod(method) {
		return f, nil
	}
	refuse := func(why string) (acp.Frame, *acp.RPCError) {
		return f, &acp.RPCError{Code: events.CodeInvalidParams, Message: "invalid params: " + why}
	}
	if err := events.Unambiguous(f.Raw); err != nil {
		return refuse(err.Error())
	}
	for k := range top {
		switch k {
		case "jsonrpc", "id", "method", "params":
		default:
			return refuse("the request has an unknown member " + strconv.Quote(k) + "; it takes jsonrpc, id, method and params")
		}
	}
	if method != f.Method {
		return refuse("method must be a string")
	}
	f.Params = top["params"]
	return f, nil
}

// pollParams are the params of events/poll and events/stream, each read
// by its exact name. Cursor and the bounds are kept raw, so absent and
// null are told apart from a value of the wrong type.
type pollParams struct {
	Name      string
	Arguments json.RawMessage
	Cursor    json.RawMessage
	MaxAge    json.RawMessage
	// MaxEvents is events/poll's; Heartbeat events/stream's.
	MaxEvents json.RawMessage
	Heartbeat json.RawMessage
}

// readParams reads the params of method (events/poll or events/stream):
// one unambiguous object (events.Object) whose members are only name,
// arguments, cursor, maxAgeMs, _meta and the method's own (maxEvents or
// heartbeatMs), by their exact names: a case variant is an unknown
// member. Binding and receipt both use what it returns.
func readParams(method string, raw json.RawMessage) (pollParams, error) {
	m, err := events.Object(raw)
	if err != nil {
		return pollParams{}, err
	}
	own := "maxEvents"
	if method == "events/stream" {
		own = "heartbeatMs"
	}
	known := errors.New(method + " takes name, arguments, cursor, maxAgeMs and " + own)
	var p pollParams
	for k, v := range m {
		switch k {
		case "name":
			if json.Unmarshal(v, &p.Name) != nil {
				return pollParams{}, known
			}
		case "arguments":
			p.Arguments = v
		case "cursor":
			p.Cursor = v
		case "maxAgeMs":
			p.MaxAge = v
		case own:
			if own == "maxEvents" {
				p.MaxEvents = v
			} else {
				p.Heartbeat = v
			}
		case "_meta":
		default:
			return pollParams{}, errors.New("unknown member " + strconv.Quote(k) + "; " + known.Error())
		}
	}
	return p, nil
}

// given says that a member was sent with a value other than null.
func given(raw json.RawMessage) bool {
	t := string(bytes.TrimSpace(raw))
	return t != "" && t != "null"
}

// bound is a checked and bound events/poll or events/stream request.
type bound struct {
	params pollParams
	// who is the caller, ctx carries its fence.
	who string
	ctx context.Context
	// The request's position, or FromNow; gap: its cursor was not one of
	// this caller's, so it starts from now and says truncated.
	after       int64
	epoch       string
	fromNow     bool
	gap         bool
	maxAge      time.Duration
	maxAgeGiven bool
}

// bindRequest checks a poll or stream request and binds its caller as a
// tool call binds it. In this order: the params (one unambiguous object of
// known members), the event name, the arguments, the cursor, maxAgeMs,
// then extra (the method's own member), then the binding.
func bindRequest(ctx context.Context, c Service, b Binder, sh events.Shape, method string, raw json.RawMessage, extra func(pollParams) *events.Error) (bound, *events.Error) {
	// One document, no member twice, no member it does not know by its
	// exact name: an ambiguous request changes nothing, before any
	// binding. The frame around it was checked the same way (strictFrame).
	p, err := readParams(method, raw)
	if err != nil {
		return bound{}, &events.Error{Code: events.CodeInvalidParams, Message: "invalid params: " + err.Error()}
	}
	if p.Name != events.EventName {
		return bound{}, unknownEvent(p.Name)
	}
	if _, _, err := sh.ParseArguments(p.Arguments); err != nil {
		return bound{}, &events.Error{Code: events.CodeInvalidParams, Message: "invalid params: " + err.Error()}
	}
	var cursor *string
	if given(p.Cursor) {
		var s string
		if json.Unmarshal(p.Cursor, &s) != nil {
			return bound{}, &events.Error{Code: events.CodeInvalidParams, Message: "invalid params: cursor must be a string or null"}
		}
		cursor = &s
	}
	maxAge, ok := whole(p.MaxAge, 0)
	if !ok {
		return bound{}, &events.Error{Code: events.CodeInvalidParams, Message: "invalid params: maxAgeMs must be a whole number of milliseconds or null"}
	}
	if e := extra(p); e != nil {
		return bound{}, e
	}
	who, _, err := b.Bind(ctx, harness.Call{Arguments: p.Arguments})
	if err != nil {
		return bound{}, refusal(err)
	}
	if who, err = c.Resolve(ctx, who); err != nil {
		return bound{}, refusal(err)
	}
	if f, ok := b.(fencer); ok {
		ctx = f.Fence(ctx, who)
	}
	out := bound{params: p, who: who, ctx: ctx, fromNow: true}
	if cursor != nil {
		if epoch, seq, ok := events.ParseCursor(who, *cursor); ok {
			out.after, out.epoch, out.fromNow = seq, epoch, false
			// maxAgeMs is read only with a cursor, and when given, 0
			// too: the floor is now minus it (the spec's "Cursor
			// Lifecycle").
			if given(p.MaxAge) {
				out.maxAge = time.Duration(min(maxAge, int64(1<<62)/int64(time.Millisecond))) * time.Millisecond
				out.maxAgeGiven = true
			}
		} else {
			// Not a cursor of this caller: start from now, and say so.
			out.gap = true
		}
	}
	return out, nil
}

// poll serves one events/poll: it checks the request, binds its caller,
// reads the cursor, and returns the caller's events with the cursor after
// them.
func poll(ctx context.Context, c Service, b Binder, sh events.Shape, raw json.RawMessage, next time.Duration) (map[string]any, *events.Error) {
	var limit int64
	r, rpcErr := bindRequest(ctx, c, b, sh, "events/poll", raw, func(p pollParams) *events.Error {
		var ok bool
		if limit, ok = whole(p.MaxEvents, service.MaxPollEvents); !ok || limit < 1 {
			return &events.Error{Code: events.CodeInvalidParams, Message: "invalid params: maxEvents must be a whole number from 1, or null"}
		}
		return nil
	})
	if rpcErr != nil {
		return nil, rpcErr
	}
	in := service.EventsPollRequest{Originator: r.who, Max: int(min(limit, service.MaxPollEvents)), After: r.after, Epoch: r.epoch,
		FromNow: r.fromNow, MaxAge: r.maxAge, MaxAgeGiven: r.maxAgeGiven}
	got, err := c.PollEvents(r.ctx, in)
	if err != nil {
		return nil, refusal(err)
	}
	handle := ""
	if sh.Handle {
		handle = task.HandleOf(r.who)
	}
	list := make([]map[string]any, 0, len(got.Events))
	for _, e := range got.Events {
		list = append(list, events.Occurrence(e.ID, handle, e.Text, e.At, nil))
	}
	return map[string]any{
		"events":     list,
		"cursor":     events.Cursor(r.who, got.Epoch, got.Cursor),
		"truncated":  r.gap || got.Truncated,
		"hasMore":    got.HasMore,
		"nextPollMs": next.Milliseconds(),
	}, nil
}

// stream serves one events/stream (the spec's "Push-Based Delivery"): it
// checks and binds the request as a poll's, then sends active, the
// events, heartbeats and transient errors as notifications with the
// request's id as the subscription id, until the client cancels it or its
// connection ends (no answer is read then), the binding ends or a newer
// stream replaces it (terminated, then the final result), or a
// notification is not written (the final result, if it can be). A refusal
// before active is the request's error: no stream opened. group bounds
// the streams of one remote grant ("" none).
func stream(ctx context.Context, c Service, b Binder, sh events.Shape, r ExtensionRequest, stdio bool, group string) (map[string]any, *events.Error) {
	if r.Notify == nil {
		return nil, &events.Error{Code: events.CodeUnsupported, Message: "Unsupported: this connection cannot carry a push stream; use events/poll"}
	}
	var heartbeat time.Duration
	req, rpcErr := bindRequest(ctx, c, b, sh, "events/stream", r.Params, func(p pollParams) *events.Error {
		ms, ok := whole(p.Heartbeat, 0)
		if !ok {
			return &events.Error{Code: events.CodeInvalidParams, Message: "invalid params: heartbeatMs must be a whole number of milliseconds or null"}
		}
		// Absent or null is the default; a given 0 is clamped.
		heartbeat = events.Heartbeat(time.Duration(min(ms, int64(1<<40)))*time.Millisecond, given(p.Heartbeat), stdio)
		return nil
	})
	if rpcErr != nil {
		return nil, rpcErr
	}
	id := r.ID
	handle := ""
	if sh.Handle {
		handle = task.HandleOf(req.who)
	}
	cursor := func(epoch string, seq int64) string { return events.Cursor(req.who, epoch, seq) }
	started, gap := false, req.gap
	var sendErr error
	send := func(sctx context.Context, item service.StreamItem) error {
		var method string
		var fields map[string]any
		switch item.Kind {
		case service.StreamActive:
			method = events.NotifyActive
			fields = map[string]any{"cursor": cursor(item.Epoch, item.Cursor), "truncated": gap || item.Truncated, "heartbeatMs": heartbeat.Milliseconds()}
			gap = false
		case service.StreamEvent:
			method = events.NotifyEvent
			fields = events.Occurrence(item.Event.ID, handle, item.Event.Text, item.Event.At, cursor(item.Epoch, item.Cursor))
		case service.StreamHeartbeat:
			method = events.NotifyHeartbeat
			fields = map[string]any{"cursor": cursor(item.Epoch, item.Cursor)}
		case service.StreamError:
			method = events.NotifyError
			fields = map[string]any{"error": refusal(item.Err)}
		}
		if err := r.Notify(sctx, method, events.Notification(id, fields)); err != nil {
			if sctx.Err() == nil {
				// Not the stream's end (its context): the transport's.
				sendErr = err
			}
			return err
		}
		if !started {
			// The stream took over: the request's admission is free.
			started = true
			r.opened()
		}
		return nil
	}
	err := c.StreamEvents(req.ctx, service.EventsStreamRequest{Originator: req.who, After: req.after, Epoch: req.epoch, FromNow: req.fromNow,
		MaxAge: req.maxAge, MaxAgeGiven: req.maxAgeGiven, Heartbeat: heartbeat, Group: group,
		Check: func(ctx context.Context) error {
			again, _, err := b.Bind(ctx, harness.Call{Arguments: req.params.Arguments})
			if err == nil {
				again, err = c.Resolve(ctx, again)
			}
			if err == nil && again != req.who {
				err = &service.Error{Code: service.PermissionDenied, Message: "This connection is bound to another caller now."}
			}
			return err
		}}, send)
	done := map[string]any{"_meta": map[string]any{events.MetaSubscriptionID: id}}
	switch {
	case ctx.Err() != nil:
		// Cancelled, or the connection ended: no answer is read.
	case !started && sendErr != nil:
		// The first notification was not written: no stream opened.
		return nil, &events.Error{Code: events.CodeInternal, Message: "internal error: the stream could not be opened; its first notification was not written"}
	case !started && err != nil:
		return nil, refusal(err)
	case err != nil && sendErr == nil:
		// The binding ended or a newer stream replaced this one.
		_ = r.Notify(ctx, events.NotifyTerminated, events.Notification(id, map[string]any{"error": refusal(err)}))
	}
	return done, nil
}

// integer is a JSON integer literal.
var jsonInteger = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// whole reads an absent or null value as def, else a JSON whole number of
// 0 or more; a larger one than int64 is the largest.
func whole(raw json.RawMessage, def int64) (int64, bool) {
	t := string(bytes.TrimSpace(raw))
	if t == "" || t == "null" {
		return def, true
	}
	if !jsonInteger.MatchString(t) || t[0] == '-' {
		return 0, false
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return 1<<63 - 1, true
	}
	return n, true
}

// unknownEvent is NotFound for an event this server does not offer.
func unknownEvent(name string) *events.Error {
	data, _ := json.Marshal(map[string]string{"kind": "event"})
	return &events.Error{Code: events.CodeNotFound, Message: "NotFound: unknown event " + strconv.Quote(name) + "; events/list names " + events.EventName, Data: data}
}

// refusal is a binding or service error as the extension says it: what
// the caller may not do is Forbidden with the service's text, what it can
// correct is invalid params, and the rest is internal.
func refusal(err error) *events.Error {
	var e *service.Error
	var be *harness.BindError
	switch {
	case errors.As(err, &e) && (e.Code == service.PermissionDenied || e.Code == service.NotFound || e.HandleRefused):
		return events.Forbidden(&events.Refused{Message: e.Message})
	case errors.As(err, &e) && e.Limit != "":
		data, _ := json.Marshal(map[string]string{"limit": e.Limit})
		return &events.Error{Code: events.CodeResourceExhausted, Message: "ResourceExhausted: " + e.Message, Data: data}
	case errors.As(err, &be):
		return events.Forbidden(&events.Refused{Message: be.Error()})
	}
	return events.AsError(mcpError(err))
}
