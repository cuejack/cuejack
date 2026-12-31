package mcp

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/cuejack/cuejack/internal/acp"
)

// ModernVersions are the per-request protocol versions this server serves,
// newest first (spec 2026-07-28, basic/versioning). server/discover lists
// exactly these, and so does an UnsupportedProtocolVersionError: a legacy
// version is served only through initialize, never through `_meta`.
var ModernVersions = []string{"2026-07-28"}

// Per-request `_meta` keys of the modern era (spec 2026-07-28, basic/index).
const (
	metaProtocolVersion    = "io.modelcontextprotocol/protocolVersion"
	metaClientCapabilities = "io.modelcontextprotocol/clientCapabilities"
	metaClientInfo         = "io.modelcontextprotocol/clientInfo"
	metaServerInfo         = "io.modelcontextprotocol/serverInfo"
	metaSubscriptionID     = "io.modelcontextprotocol/subscriptionId"
)

// CodeUnsupportedProtocolVersion is UnsupportedProtocolVersionError.
const CodeUnsupportedProtocolVersion = -32022

// listTTLMillis is the freshness hint of server/discover and tools/list
// where both are fixed for the life of the server process. Behind a relay
// the daemon can change under the client, so the hint is 0.
const listTTLMillis = 3_600_000

// modernSession checks a modern request's per-request `_meta` (the `_meta`
// stage, before any dispatch) and returns the request's session. Its error
// is a malformed `_meta`, an unsupported version or a missing required
// capability, never a handler's.
func modernSession(meta map[string]json.RawMessage) (*Session, *acp.RPCError) {
	var version string
	if json.Unmarshal(meta[metaProtocolVersion], &version) != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params: " + metaProtocolVersion + " must be a string"}
	}
	if !slices.Contains(ModernVersions, version) {
		data, _ := json.Marshal(map[string]any{"supported": ModernVersions, "requested": version})
		return nil, &acp.RPCError{Code: CodeUnsupportedProtocolVersion, Message: "Unsupported protocol version", Data: data}
	}
	var caps map[string]json.RawMessage
	if json.Unmarshal(meta[metaClientCapabilities], &caps) != nil || caps == nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params: _meta must contain " + metaClientCapabilities + " as an object"}
	}
	session := &Session{era: EraModern, protocol: version}
	_ = json.Unmarshal(meta[metaClientInfo], &session.client)
	return session, nil
}

// answerModern serves one request whose `_meta` modernSession accepted,
// statelessly: nothing it reads or writes is kept for later requests, and
// it never sends the client a request. notify sends a notification on the
// connection. Every error it returns is the handler's.
func answerModern(ctx context.Context, f acp.Frame, s Server, byName map[string]Tool, session *Session, push Push) (any, *acp.RPCError) {
	ttl := listTTLMillis
	if s.Relayed || s.Remote {
		ttl = 0
	}
	var out map[string]any
	switch f.Method {
	case "server/discover":
		out = map[string]any{
			"supportedVersions": ModernVersions,
			"capabilities":      s.capabilities(),
			"ttlMs":             ttl,
			"cacheScope":        "private",
		}
		if s.Instructions != "" {
			out["instructions"] = s.Instructions
		}
	case "tools/list":
		// Private: the list depends on how this server was started.
		out = map[string]any{"tools": s.Tools, "ttlMs": ttl, "cacheScope": "private"}
	case "subscriptions/listen":
		if !s.Relayed {
			// The list is fixed for the process: there is nothing to tell.
			return nil, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "method not found: " + f.Method}
		}
		return listen(ctx, f, push.Notify)
	case "tools/call":
		// Complete: the tool's result with the modern fields, from the
		// one function the tool also measures with (Call.Complete).
		return callTool(ctx, f, byName, session, func(r Result) map[string]any { return s.modern(r.wire()) })
	default:
		serve, ok := s.Extensions[f.Method]
		if !ok {
			return nil, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "method not found: " + f.Method}
		}
		var rpcErr *acp.RPCError
		if out, rpcErr = serve(ctx, ExtensionRequest{ID: f.ID, Params: f.Params, Push: push}); rpcErr != nil {
			return nil, rpcErr
		}
		if out == nil {
			out = map[string]any{}
		}
	}
	return s.modern(out), nil
}

// modern adds what every modern result carries: its type and the server's
// info.
func (s Server) modern(out map[string]any) map[string]any {
	out["resultType"] = "complete"
	meta, _ := out["_meta"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	meta[metaServerInfo] = s.Info
	out["_meta"] = meta
	return out
}

// capabilities are the modern server's: tools, and what its channel
// plugins add; a plugin never replaces tools.
func (s Server) capabilities() map[string]any {
	out := capabilities(s.Relayed)
	for k, v := range s.Capabilities {
		if _, set := out[k]; !set {
			out[k] = v
		}
	}
	return out
}

// listen serves subscriptions/listen behind a relay (spec 2026-07-28,
// basic/patterns/subscriptions). It acknowledges the subset of the filter
// it honors, which is the tools list change only: the other types are
// omitted, as the spec says, and nothing is ever sent for a type the
// client did not ask for. The subscription then stays open until the
// client cancels it (no answer) or the server stops (no answer: the relay
// keeps it for the next daemon). Within one connection the catalog does
// not change; the relay tells of a change after it reconnects.
func listen(ctx context.Context, f acp.Frame, notify Notifier) (any, *acp.RPCError) {
	var p struct {
		Notifications json.RawMessage `json:"notifications"`
	}
	var filter struct {
		ToolsListChanged      *bool    `json:"toolsListChanged"`
		PromptsListChanged    *bool    `json:"promptsListChanged"`
		ResourcesListChanged  *bool    `json:"resourcesListChanged"`
		ResourceSubscriptions []string `json:"resourceSubscriptions"`
	}
	if json.Unmarshal(f.Params, &p) != nil || len(p.Notifications) == 0 || p.Notifications[0] != '{' || json.Unmarshal(p.Notifications, &filter) != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params: notifications must be a subscription filter object"}
	}
	agreed := map[string]any{}
	if filter.ToolsListChanged != nil && *filter.ToolsListChanged {
		agreed["toolsListChanged"] = true
	}
	id := map[string]any{metaSubscriptionID: f.ID}
	_ = notify(ctx, "notifications/subscriptions/acknowledged", map[string]any{"_meta": id, "notifications": agreed})
	<-ctx.Done()
	// Ended by the server, though by then no one reads it: the client's
	// cancellation and the server's stop are not answered.
	return map[string]any{"resultType": "complete", "_meta": id}, nil
}
