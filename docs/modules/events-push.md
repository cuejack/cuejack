# MCP Events: push

## Purpose

Push delivery of MCP Events (`events/stream`, SEP-3415 "Push-Based
Delivery") on the local stdio server and the remote endpoint. Part of the
events module; its purpose, the event,
poll, webhook and code map are in events.md. A stream is one long request:
it reads the ledger as a poll does and keeps nothing of its own, so a
stream ends with its request and leaves no row.

## Rules

- events.R14: The request. `events/stream` is served wherever events are
  (events.R3), with `delivery` `["poll","push"]` on stdio and
  `["webhook","push","poll"]` on the endpoint with webhook delivery. Its
  params are checked as a poll's (events.R5: one unambiguous frame and
  object, exact names, the name, the arguments, `cursor`, `maxAgeMs`),
  with `heartbeatMs` (a whole number or null; -32602) in place of
  `maxEvents`, then the caller is bound as a poll's. A refusal before the
  stream opens is the request's error and no notification is sent:
  -32023, -32602, -32024 (the binding, events.R16's routes) or -32025
  (events.R16's bounds); a connection that cannot carry notifications is
  -32026. A first notification that is not written is no stream either:
  -32603 where the transport can still answer (never a result in place
  of the stream). The heartbeat granted is 30 s when `heartbeatMs` is
  absent or null, else the suggestion, 0 too, clamped to 10 to 60 s on
  the endpoint and 30 to 300 s on stdio. Through the cloud ingress the
  stream is Server-Sent Events as on the endpoint, cut at the ingress's
  request lifetime (600 s, relay.R75), after which the client resumes
  with its cursor. Tests: `TestLocalEventsStream`, `TestStreamRefusals`,
  `TestRemoteEventsStream`, `TestLocalEventsPoll`, `TestRemoteEventsPoll`,
  `TestStreamHeartbeatClamps`, `TestCloudIngress`.
- events.R15: The stream. Each notification carries the request's id in
  `_meta["io.modelcontextprotocol/subscriptionId"]`. First
  `notifications/events/active {cursor, truncated, heartbeatMs}`, after
  the first pass, which is a poll's transaction (events.R6: its cursor is
  the receipt of what it passes; a gap or the `maxAgeMs` floor is
  `truncated`), whose cursor never passes an event that follows it; then
  each event as `notifications/events/event` (events.R9's fields, `cursor`
  the position after it). Later passes run at a wake of the originator's
  ledger changes, or when `heartbeatMs` passes quiet, and first bind the
  caller again (a handle's contact): their position is the stream's last
  cursor and they deliver nothing (`Hold`): a written event is no
  receipt; a later request whose cursor is at or past it is. Every send
  is fenced: none once the request ended or a newer stream replaced it
  (also one still waiting for its turn to be written), and the caller is
  bound again before each event, so a cancel, a replacement or the
  handle's leave stops a batch at once; what was not sent stays open, and
  the stream's position is the last item sent. A pass that
  sent nothing at a quiet interval sends `notifications/events/heartbeat
  {cursor}`; a gap mid-stream sends a new active with `truncated`; a
  failed read, of the ledger or of the binding, that is no refusal sends
  `notifications/events/error` and the next wake or interval tries again
  from the same position. A refused binding or route, or a newer stream of
  the originator (events.R16), sends `notifications/events/terminated`
  (-32024 with the service's text) and then the final result
  `{resultType: "complete", _meta: {subscriptionId}}`. On stdio the
  client's `notifications/cancelled` and the connection's end end the
  stream with no answer; on the endpoint the response is Server-Sent
  Events (one JSON-RPC message per `data:` frame, the final result last
  when the server ends it), and the client's abort ends it. Tests:
  `TestLocalEventsStream`, `TestRemoteEventsStream`, `TestStreamService`,
  `TestPollHold`, `TestStreamFencesEverySend`,
  `TestStreamTransientBindingRead`, `TestRemoteStreamOutsideTheCap`.
- events.R16: One route and the bounds. A stream lives in the daemon's
  memory for its request only, never in the ledger. While it is open it is
  its originator's only route: a poll and a handle's first webhook
  subscription are -32024 (their check and transaction hold the streams'
  lock, and nothing else runs under it: no file is read and no text made
  there, `TestPollReadsFilesOutsideTheLock`), a stream beside an active webhook subscription is -32024, and a
  newer stream replaces it (events.R15's terminated). At most 64 streams
  per daemon and 16 per remote grant; one more is -32025 with
  `data.limit` `streams`. Streams are outside the relay's and the
  endpoint's 64-request caps (mcp.R28, remote.R38); their opens have a
  cap of their own, 64 on each connection or endpoint, held until the
  stream sent its first message or its answer starts. A notification that
  has not started to be written in 10 s, its turn among the connection's
  writes included, ends the stream: on stdio through the relay link's
  own writer, nothing of it is written where the output is polled (the
  link) and the session goes on, while on another output the write is
  bounded the same and breaks it (no partial frame follows); on the
  endpoint, the response's write deadline, which the cloud ingress keeps
  too (relay.R76). Its events stay open, unknown, for a later cursor
  (events.R6). Accepted residual (orchestrator 2026-12-18): a notification can
  still wait behind another frame's write on the same connection (a
  legacy `roots/list` request to the client) up to that write's own bound
  (30 s, mcp.R28); no digest is lost or settled by it. A stream replaced
  before its active is refused as replaced (-32024), never as cancelled. A stdio
  relay whose input ends cancels its open streams, as its client's
  cancellation would (mcp.R28). Tests: `TestStreamService`,
  `TestLocalEventsStream`, `TestRemoteEventsStream`,
  `TestRelayEndsWithAnOpenStream`, `TestStreamOpenAdmission`,
  `TestStreamNotifyFirstByteBound`, `TestRemoteStreamOutsideTheCap`,
  `TestRound2TwoStreams`.
- events.R17: Every row of `channel_subscriptions` is a webhook subscription
  (orchestrator 2026-12-18), and a stream has no row. A grant's wake is
  `webhook` while one of its handles has one. Test: `TestRemoteEvents`
  (events.md).

## Code map

- `internal/events/stream.go`: the notifications, the subscription id
  key, the heartbeat grant and the write bound.
- `internal/service/streams.go`: `StreamEvents`, the streams' lock, routes
  and bounds.
- `internal/mcp/events.go` (`stream`), `internal/mcp/server.go` (the
  bounded notify, the cap exemption) and `internal/mcp/remote.go` (SSE):
  the transports.
