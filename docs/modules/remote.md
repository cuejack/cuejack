# Remote MCP endpoint and grants

## Purpose

Remote access on one daemon and local only: the daemon's originator MCP
server in the join mode over Streamable HTTP, on a
loopback port, for callers that authenticate with a bearer token. A token
belongs to a **grant** the owner records for one application or
installation; the grant is the caller's principal, and its conversations
are joined handles that belong to it. The same endpoint can also be
reached through the Mac's ingress at the relay (remote.R9 to remote.R11;
transport: relay-ingress.md), off by default; its OAuth server is remote-oauth.md. Channel
plugins that wake connected agents add their methods here
(remote-channels.md). No owner web listener or gateway is here.

## Rules

- remote.R1: The endpoint is off by default. It serves only when the
  owner's `remoteMCPPort` setting names a port (1024 to 65535; 0 is off;
  `cuejack admin settings --remote-mcp-port`), read when the daemon starts
  (local.R32), at `http://127.0.0.1:<port>/mcp`, which both sockets' health
  names as `remoteMCP`. It has that one path: no `/v1` route, owner or
  agent, exists on it. Tests: `TestRemoteListener`, `TestRemoteEndpointChecks`.
- remote.R2: Every request is checked before any tool runs: `Host` must
  be `127.0.0.1:<port>` or `localhost:<port>` and any `Origin` (`null`
  too) is refused (403); `Authorization: Bearer` must name an active
  grant (401, `WWW-Authenticate: Bearer`, no reason); then POST only
  (405), `application/json` (415), a body of at most 1 MiB (413) with
  one JSON-RPC request object (a batch, a response or bad JSON is 400).
  A notification gets 202 and is ignored. The request headers of the
  spec (2026-07-28, streamable HTTP) are checked before dispatch,
  whatever the body holds: every POST carries `MCP-Protocol-Version`,
  equal to the body's `_meta` version; `Mcp-Method` on all requests;
  `Mcp-Name` from `params.name` or `params.uri` for `tools/call`,
  `resources/read`, `prompts/get` and a channel plugin's named method
  (openai.R10), its `=?base64?...?=` form decoded.
  In order: no `MCP-Protocol-Version` is 400 `HeaderMismatch` -32020; a
  version other than 2026-07-28 is 400 `UnsupportedProtocolVersionError`
  -32022 with `supported`, so a legacy client learns the version; then a
  missing or different `Mcp-Method` or `Mcp-Name`, an invalid value, or a
  body `_meta` version that differs, is -32020; a body without `_meta`,
  or a `_meta` without its version or without `clientCapabilities` as an
  object, is 400 -32602.
  `params.name`, `params.uri` and `_meta` are read under their exact
  names; a case variant of one (`Name`, `_Meta`) beside or in place of
  it is 400 before dispatch, -32020 for the name or uri and -32602 for
  `_meta`, so a handler never reads a value the checks did not (the
  stdio and relay sockets refuse it too, with -32602). Only
  then is the method dispatched. The stage, not the error code, sets the
  status (typed by the call that fails, never by the code): the frame,
  header and `_meta` checks above are 400; an unknown method is 404 with
  -32601; any other error a handler returns (an unknown tool, a poll's
  params) is 200 with its JSON-RPC error, as the SDKs answer, so a
  dual-era client does not read it as a reason to fall back. Only
  the modern era is served: an `initialize` with its era's version header
  gets -32022 (without the header, -32020); `Mcp-Session-Id` is ignored
  and never minted, and GET and DELETE are 405. Event streams and webhooks are
  events.md's. At most 64 requests run at once; one more is 503. A
  request holds its slot until its answer starts (status or first byte),
  so a client that decoded an answer may send again at once. A
  client that closes its request cancels it (a `notices` wait ends) and
  gets nothing.
  Tests: `TestRemoteEndpointChecks`,
  `TestRemoteHeadersCheckedBeforeDispatch`, `TestRemoteHandlerErrorIs200`,
  `TestRemoteMirroredAliases`, `TestCloudIngress`,
  `TestRemotePollAmbiguousFrame`,
  `TestRemoteClientDisconnectCancels`, `TestRemoteSlotFreeBeforeAnswer`,
  `TestResourceMetadataChallenge`.
- remote.R3: One implementation: the endpoint serves the
  daemon's originator server in the join mode (mcp.R6, roster.R11) over
  `mcp.AgentService`, the service with the agent role fixed, so authority
  is always agent and no owner operation is reachable. Its `tools/list`,
  instructions, arguments, results and errors are a modern relay client's
  in the join mode; the differences are `listChanged` false, since it has
  no subscription to tell of a change, and the capabilities and methods
  that channel plugins add (remote.R28). Lists carry `ttlMs` 0: a deploy can
  change them under the same URL. Test: `TestRemoteCatalogParity`.
- remote.R4: Grants are owner operations (`POST /v1/grants`,
  `GET /v1/grants`, `POST /v1/grants/{id}/revoke`; `cuejack remote grant
  --name`, `remote list`, `remote revoke GRANT`); the agent socket answers
  `permission_denied`. A grant has an id, a one-line name, its creation,
  revocation and last use (written at most once a minute). Its token is
  `cjk_` and 256 random bits (base64url), returned once by its creation and
  kept only as its SHA-256; no listing, log or error carries it. These are
  grants of kind `app`: only they are listed here and checked as tokens; a
  `machine` grant (federation.md) is a paired machine's key. The endpoint
  checks tokens through `mcp.Tokens` (`service.Authenticate`); with the
  ingress, the OAuth server's check (remote.R22) takes its tokens and these. A
  grant made by consent is the same kind of grant (remote.R23). Tests:
  `TestGrantTokens`, `TestOwnerOnlyOperationsRejectAgents`,
  `TestAgentSocketRejectsOwnerOnlyOperations`, `TestNounVerbCommands`.
- remote.R5: A grant's calls bind to it. Their joined connection
  generation (roster.R12) is `grant:<grant id>`, one per grant, so a
  handle stays bound across requests and daemon restarts. A handle
  records the grant that joined it (`grant_id`, "" for a local caller);
  `join`, `join(handle=)`, `leave`, every call's bind and the fence in
  every transaction and long-poll re-read check in the ledger that the
  handle is the caller's grant's and the grant is active. Another grant's
  handle, or a local one, is `not_found` to it; a local relay cannot bind
  or rebind a grant's handle. A remote join is keyed by its grant and key
  alone (native key `grant:<id>/<key>`), never by the self-reported
  clientInfo: a repeat with the same key through a client whose name
  changed returns the same handle, and another name or cwd is `conflict`
  as for a local join (roster.R11, whose identity per client, surface and
  connection stays for local joins). Limit: within one grant a rebind
  does not fence an older client instance; two conversations of one
  grant are kept apart by their handles, not fenced against each other.
  Tests: `TestGrantsFenceJoinedHandles`, `TestRemoteGrantIsolation`,
  `TestRemoteJoinKeyIgnoresClientInfo`.
- remote.R6: A leaked id gives another grant nothing. Task reads, notices,
  acknowledgments, reports, approvals and context controls were already
  scoped to the calling originator (`joined:<handle>`). A claim moves a
  task only within one grant: the holder's grant must be the claimer's
  (local callers are one, ""), else `not_found`; work in a connected
  agent's chain claims only tasks of that chain (service.R71). The roster is not
  limited by grant: a grant's caller sees and reaches every agent of this
  Mac, as a local caller does, other machines' only with Use all my Macs
  (service.R74); the owner's agent views name the `grant`.
  Tests: `TestRemoteGrantIsolation`, `TestRemoteCloudPeerFlow`.
- remote.R7: Revocation is final. In its transaction the grant's active
  handles leave (roster.R13, messages.R44). The next request with its
  token is 401; a commit or a waiting read's next re-read (within 250 ms)
  under its fence fails `permission_denied`. Work it delegated keeps
  running: revocation stops admission, not work. Revoking again changes
  nothing. Tests: `TestRemoteRevocation`, `TestGrantsFenceJoinedHandles`.
- remote.R8: Failure semantics are the local ones: the
  endpoint never repeats a request. A reply lost after the commit (the
  client gave up) is an unknown outcome to the client; its repeat with the
  same key, or the identical keyless call within the window (service.R15),
  returns the original task, with no second task or attempt. A cloud
  conversation is a peer as any joined one: an orchestrator delegates to it
  with `to`, the task is in its `notices`, it reports (a repeat keeps the
  original), and the orchestrator accepts. Test: `TestRemoteCloudPeerFlow`.

- remote.R9: The public route ("Open to agents outside this Mac") is off
  by default. The daemon opens the Mac's ingress (`connector.RunIngress`,
  relay.R76) only when the owner setting `cloudIngress` is on (`cuejack
  admin settings --open-to-agents on|off` or the menu bar's switch,
  menubar.R62; read when the daemon starts), at the relay setting's relay
  (`Settings.Relay()`: the public relay unless the owner set another,
  local.R54). Over the ingress it serves only the handler
  that the composition root builds (`Options.Ingress`): `oauth.Ingress`,
  the daemon's OAuth server for the route's base (remote.R13 to
  remote.R22) with, at `/mcp`, the remote MCP endpoint
  (`mcp.NewIngress`) with the checks and grants of remote.R2 to remote.R8,
  which takes its access tokens and `cjk_` tokens. No agent socket, owner socket,
  owner web or `/v1` route is reachable: every other path is 404. Both
  sockets' health names the public URL as `cloudMCP`, the status as
  `cloudURL` (the connector URL), and `admin settings` shows it in the row
  `open to agents`. With it off, every path of the route answers 404 or
  503 and nothing reaches the daemon's handler. Tests: `TestCloudIngress`,
  `TestPublicRouteEndToEnd`, `TestNounVerbCommands`.
- remote.R10: The public URL. `local.IngressBase` is `https://` (or
  `http://` for a loopback `ws://` relay), then the relay URL's host and
  path, then `/o/{id}`. The id is the SHA-256 (hex) of the Mac key's
  ingress secret (relay.R71), so it stays the same while the Mac key lives
  (on any relay), and a new Mac key gives a new URL. The MCP URL is the
  base plus `/mcp`. Test: `TestCloudIngress`.
- remote.R11: Host. A request through the ingress carries the Host that
  the client sent to the relay. `mcp.NewIngress` accepts only the host of
  the base URL, as the loopback endpoint accepts only its own authority
  (remote.R2). A request through another name of the relay is 403. The
  relay passes no client address and no cookie (relay.R74). Test:
  `TestCloudIngress`.

- remote.R38: An `events/stream` request (its `Mcp-Method`, which must
  equal the body's method, remote.R2) takes no slot of the 64: it is a
  long request outside the cap (SEP-3415 "Lifecycle"). It takes one of 64
  slots of its own until its answer starts (the stream's first message,
  or its error), is bounded then by the streams' own bounds
  (events.R16), and is answered with Server-Sent Events (events.R15).
  Tests: `TestRemoteEventsStream`, `TestRemoteStreamOutsideTheCap`.

## Code map

- `internal/mcp/remote.go`: the HTTP handler (`mcp.Remote`), its checks, the
  grant's join-mode server and `mcp.Tokens`.
- `internal/service/grants.go`: grant operations, token issue and check,
  and roster visibility (`sees`).
- `internal/task/grants.go`: the `grants` table, revocation, the grant check
  of binds and fences; `internal/task/agents.go` and `routing.go` call it.
- `internal/cli/remote.go`: `cuejack remote grant|list|revoke`.
- `internal/local/server.go` (local.md) owns the listener's lifetime;
  `internal/local/ingress.go` the ingress from the settings and
  `IngressBase` (remote.R9, remote.R10); `mcp.NewIngress` is in
  `remote.go`.
