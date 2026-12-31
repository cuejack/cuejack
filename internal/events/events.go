// Package events is the MCP Events extension (its final specification,
// seps/3415-events-extension.md in modelcontextprotocol/modelcontextprotocol)
// of Cuejack's originator MCP servers (docs/modules/events.md): one event
// type, new notices for an originator, offered by poll on every modern
// server and by webhook on the remote endpoint. It knows the protocol:
// methods, parameters, results, errors, cursors, signatures. It has no
// transport and no ledger: internal/mcp serves its methods, and the service
// and the ledger keep the digests that its events carry.
package events

import (
	"encoding/json"
	"errors"
	"strconv"
)

// ExtensionID is the extension's identifier (the spec's "Extension
// Identifier").
const ExtensionID = "io.modelcontextprotocol/events"

// EventName is the one event this server offers: new notices for the
// caller.
const EventName = "notices.new"

// Delivery modes (the spec's "Delivery Modes").
const (
	ModePoll    = "poll"
	ModePush    = "push"
	ModeWebhook = "webhook"
)

// The extension's error codes (the spec's "Error Handling"); each one's
// data says more.
const (
	CodeInvalidParams     = -32602
	CodeInternal          = -32603
	CodeNotFound          = -32023 // data.kind: event or subscription
	CodeForbidden         = -32024
	CodeResourceExhausted = -32025 // data.limit
	CodeUnsupported       = -32026 // data.feature, data.value
	CodeCallbackEndpoint  = -32027 // data.reason: a lastError category
)

// MaxBody bounds one event as the subscriber takes it (256 KiB): a webhook
// body, and each event of a poll result measured as it is encoded there.
const MaxBody = 256 << 10

// Error is a JSON-RPC error of an events method.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func invalidParams(msg string) *Error {
	return &Error{Code: CodeInvalidParams, Message: "invalid params: " + msg}
}

// rpcError is an extension error with its data.
func rpcError(code int, msg string, data map[string]string) *Error {
	b, _ := json.Marshal(data)
	return &Error{Code: code, Message: msg, Data: b}
}

// Internal is an internal error without its cause's text.
func Internal() *Error { return &Error{Code: CodeInternal, Message: "internal error"} }

// AsError returns err as an Error: as it is when it is one, else an
// internal error without its text.
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return Internal()
}

// Refused is the one refusal of the caller's binding (a handle that is not
// an active handle of the caller's grant, a route that is not events): the
// extension says it as Forbidden. Message is the core's text.
type Refused struct{ Message string }

func (e *Refused) Error() string { return e.Message }

// Forbidden is a refusal (Refused) as the extension says it; any other error
// stays as it is (AsError).
func Forbidden(err error) *Error {
	if err == nil {
		return nil
	}
	var r *Refused
	if errors.As(err, &r) {
		return &Error{Code: CodeForbidden, Message: "Forbidden: " + r.Message}
	}
	return AsError(err)
}

// Capabilities are what a server with events adds to its capabilities: the
// extension with an empty settings object, since no list change is ever
// sent.
func Capabilities() map[string]any {
	return map[string]any{"extensions": map[string]any{ExtensionID: map[string]any{}}}
}

// Named says that a method carries params.name in the Mcp-Name header (the
// spec's "Streamable HTTP: Routing Headers").
func Named(method string) bool {
	switch method {
	case "events/poll", "events/stream", "events/subscribe", "events/unsubscribe":
		return true
	}
	return false
}

// Shape is how a server's caller names whose notices an event carries: by
// a joined handle in the arguments, or by nothing (the connection names
// one originator).
type Shape struct {
	// Handle: the arguments are {handle}, and the payload names it.
	Handle bool
	// Modes are the delivery modes the server offers, in the spec's order.
	Modes []string
}

// Definitions are what events/list returns: the event, its subscription
// arguments and its payload.
func (sh Shape) Definitions() []map[string]any {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	input := map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}
	payload := map[string]any{
		"digestId": str("The id of this group of notices. An event with the same id is the same event."),
		"text":     str("The notices, as the notices tool shows them."),
	}
	required := []string{"digestId", "text"}
	if sh.Handle {
		input["properties"] = map[string]any{"handle": str("Your handle from join.")}
		input["required"] = []string{"handle"}
		payload["handle"] = str("The handle the notices are for.")
		required = []string{"handle", "digestId", "text"}
	}
	return []map[string]any{{
		"name": EventName,
		"description": "New Cuejack notices for your handle: results and updates of tasks that you delegated, " +
			"approvals, questions, and messages from other agents. The event has the same text that the notices tool returns. " +
			"Read and acknowledge the notices with the notices tool.",
		"delivery":    sh.Modes,
		"inputSchema": input,
		"payloadSchema": map[string]any{
			"type":                 "object",
			"properties":           payload,
			"required":             required,
			"additionalProperties": false,
		},
	}}
}

// Offers says that the server offers mode.
func (sh Shape) Offers(mode string) bool {
	for _, m := range sh.Modes {
		if m == mode {
			return true
		}
	}
	return false
}

// unknownEvent is NotFound for an event name this server does not offer.
func unknownEvent(name string) *Error {
	return rpcError(CodeNotFound, "NotFound: unknown event "+strconv.Quote(name)+"; events/list names "+EventName, map[string]string{"kind": "event"})
}

// Arguments are a subscription's arguments: the joined handle, or none.
type Arguments struct {
	Handle string `json:"handle"`
}

// ParseArguments reads a subscription's arguments against the event's
// inputSchema of sh: an object with handle and nothing else, or (without a
// handle) an empty object, absent or null. Canonical is their canonical
// JSON, the form a subscription's identity compares.
func (sh Shape) ParseArguments(raw json.RawMessage) (a Arguments, canonical string, err error) {
	var m map[string]json.RawMessage
	if !sh.Handle && (len(raw) == 0 || string(raw) == "null") {
		return Arguments{}, "{}", nil
	}
	if json.Unmarshal(raw, &m) != nil || m == nil {
		if sh.Handle {
			return Arguments{}, "", errors.New("arguments must be an object with handle")
		}
		return Arguments{}, "", errors.New("arguments must be an empty object")
	}
	for k := range m {
		if k != "handle" || !sh.Handle {
			return Arguments{}, "", errors.New("arguments have an unknown property " + strconv.Quote(k) + "; see the event's inputSchema")
		}
	}
	if !sh.Handle {
		return Arguments{}, "{}", nil
	}
	if json.Unmarshal(m["handle"], &a.Handle) != nil || a.Handle == "" || len(a.Handle) > 128 {
		return Arguments{}, "", errors.New("arguments.handle must be your handle from join")
	}
	b, _ := json.Marshal(a)
	return a, string(b), nil
}
