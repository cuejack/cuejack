# MCP Events

## Purpose

The MCP Events extension (SEP-3415, Final 2026-11-19,
`seps/3415-events-extension.md` in modelcontextprotocol/modelcontextprotocol)
on Cuejack's originator MCP servers, in the core. One event type,
`notices.new`: a digest of the caller's notices. Poll (`events/poll`) on every
modern server whose connection has
no other route for its notices, the local stdio server and the remote
endpoint; webhook (`events/subscribe`) on the remote endpoint; push
(`events/stream`) on both, in events-push.md. `internal/events` knows
the protocol (methods, parameters, errors, cursors, signatures);
`internal/mcp/events.go` binds each request to its caller; the service
and the ledger keep the digests an event carries, so a poll needs no
store of its own. The OpenAI plugin adds only ChatGPT's draft key
(openai.md). Subscriptions, the pusher and its outbox are
remote-channels.md.

## Rules

- events.R1: Capability. A server that offers events adds
  `extensions["io.modelcontextprotocol/events"]: {}` to its
  `server/discover` capabilities (no `listChanged`: no list change is
  sent); every result has `resultType: "complete"` (mcp.R72). On the
  remote endpoint the channel plugins' keys follow and never replace a
  core key (openai.R8). Tests: `TestLocalEventsPoll`, `TestRemoteEvents`.
- events.R2: The list. `events/list` returns one event, `notices.new`, no
  paging. `delivery` is `["poll","push"]` on the stdio server and
  `["webhook","push","poll"]` on the remote endpoint with webhook delivery
  (push: events.R14). Its
  arguments are `{handle}` (required, nothing else) where calls bind by a
  joined handle, else none (an empty object, absent or null; any property
  is refused). Its payload is `{digestId, text}` and, with a handle,
  `handle`; the text is the notices tool's. Tests: `TestShapeArguments`,
  `TestLocalEventsPoll`, `TestRemoteEventsPoll`.
- events.R3: Who is offered events: a connection whose notices have no
  other automatic route, the join mode (local relay or remote endpoint)
  and an explicit `--originator ID`. A harness binder (`--client claude`:
  the Mod stays Claude's route, the owner 2026-12-18; `--client codex`) and
  an executor's relay offer none: no capability, and `events/*` is
  -32601. Tests: `TestHarnessConnectionsOfferNoEvents`.
- events.R4: Cursors. A cursor is `<tag>.<epoch>.<sequence>`: 64 bits of
  the SHA-256 of the originator, the ledger's history epoch (a declared
  restore mints a new one, federation), and a position in the ledger's
  digests (their AUTOINCREMENT sequence, never a clock). One that does not
  parse, has a negative or non-canonical number, or carries another
  originator's tag starts from now with `truncated: true`; so does one of
  another history (R6), before any receipt. Tests: `TestCursor`,
  `TestLocalEventsPoll`, `TestPollOtherHistory`, `TestPollRestoreIsAGap`.
- events.R5: `events/poll`. An ambiguous request changes nothing: an
  events frame (its exact or its decoded `method` starts with `events/`)
  that names any member twice at any depth (two `params`, a cursor, a
  handle) or has a top-level member other than `jsonrpc`, `id`, `method`
  and `params` by their exact names (`Params`, `Method`) is -32602
  before it is served, on stdio and on the endpoint (`strictFrame`; it
  serves the exact `method` and `params`, never the decoded ones; the
  skills extension's methods are read the same way, mcp.R127; other
  methods are served as before), and so are params that are not one JSON
  object or have a member the request does not know by its exact name (a
  case variant such as `Cursor` is unknown; `events.Object`). Binding
  and receipt read the same decoded values. Then, in this order: the name (else -32023
  `NotFound`, `data.kind` `event`), the arguments (R2; -32602), `cursor`
  (a string, null or absent; -32602), `maxAgeMs` (a whole number or null;
  -32602), `maxEvents` (a whole number from 1 or null; -32602), then the
  caller is bound as a tool call is (mcp.R6: the binder, the call entry's
  resolution, the joined fence in every transaction). A refusal of the
  binding or of the route (R7) is -32024 `Forbidden` with the service's
  text. The result is `{events, cursor, truncated, hasMore, nextPollMs}`:
  at most 4 events (`maxEvents` above 4 is 4; the service refuses more),
  each `{eventId, name, timestamp, data, cursor: null}` (the null given,
  not left out) with the digest id as `eventId` and its creation as
  `timestamp`; `nextPollMs` 2000 on stdio, 10000 on the endpoint.
  `maxAgeMs` is read only with a cursor, and given, 0 too: the floor is
  now minus it (the spec's "Cursor Lifecycle"). On the endpoint the
  request carries `Mcp-Name` (R13). Tests: `TestUnambiguous`,
  `TestPollAmbiguousFrame`, `TestRemotePollAmbiguousFrame`,
  `TestLocalEventsPoll`, `TestRemoteEventsPoll`, `TestPollAmbiguousAndAge`,
  `TestPollServiceChecks`.
- events.R6: A poll in the ledger, one transaction (`PollEvents`). A
  position of another ledger history or above the top of the table is a
  gap before anything else: from now, `truncated`. Every open digest of
  the originator at or before the request's position is delivered
  (originator.R2: the client stored a cursor past it, which is its
  receipt; its notices are acknowledged). The digests after it are looked
  at oldest first, at most 256: one whose notices were all handled is
  closed and passed; one made before the `maxAgeMs` floor is withdrawn
  (closed without delivery, its notices stay for pull) and is a gap; one
  that ended earlier without delivery while a notice of it is still
  pending is a gap too, so a retry after a lost answer learns it again;
  an open one is sent again under its id. Until the first event the
  cursor passes the digests that are no event, never one it may still
  send. Then the pending notices no open digest carries form new digests
  (`BeginDigest`'s selection, `Fit`, the delivery settings) up to the
  bound. `hasMore` only when another event exists. The cursor is the last
  event's position, else the safe one above. A request from now gets no
  events and the top of the table, or the position just before the
  originator's oldest open digest. A failed read fails the poll and its
  transaction. A completed answer is never a receipt. Tests:
  `TestPollEvents`, `TestLocalEventsPoll`, `TestPollOtherHistory`,
  `TestPollGapSurvivesRetry`, `TestPollSelectionError`,
  `TestPollHasMoreNeedsAnEvent`, `TestPollAmbiguousAndAge`.
- events.R7: One route per originator. A poll for an originator whose
  prefix names an attached harness plugin, for a handle with an
  active webhook subscription, or beside an open push stream (events.R16)
  is refused (`Forbidden`); an expired
  subscription is ended in the poll's transaction (remote.R30) and the
  poll goes on. The other way, a handle's first webhook subscription is
  refused (`Forbidden`) in the subscribe's transaction while a digest a
  poll sent waits for its confirming cursor: it is never settled or sent
  by the webhook; the client polls once more, then subscribes. Tests:
  `TestRemoteEventsPoll`, `TestPollServiceChecks`,
  `TestSubscribeWaitsForPollReceipt`.
- events.R8: `events/subscribe` (webhook, remote endpoint). Checked in
  this order, before anything is sent: the event name (-32023), the
  arguments (-32602), `delivery.mode` (absent, null, `""`, not a string
  or given more than once: -32602; another string: -32026 `Unsupported`,
  `data` `{feature: deliveryMode, value}`), `delivery.url` (absolute
  https, no user or fragment, at most 2048 bytes; -32602),
  `delivery.secret` (`whsec_` and base64 of 24 to 64 bytes; -32602),
  `ttlMs` (absent or null: 7 days; a JSON integer is clamped to 1 h to 7
  days, beyond int64 too, never refused; a fraction or another type is
  -32602; no expiry is never granted), then the handle (an active handle
  of the caller's grant, checked again by the store's fence; else -32024
  with the service's text, remote.R28). Members are read by their exact names
  (`events.Object`): others, case variants too, are ignored; `cursor`
  and `maxAgeMs` are read as absent: a webhook event has no cursor. The id is `sub_` and 128
  bits of the SHA-256 of the grant, URL, event name and canonical
  arguments. The callback is verified: a signed `{"type":"verification",
  "challenge":…}` (`webhook-id` `msg_verification_` and another random
  value) whose 2xx answer echoes the challenge (constant-time); a URL
  verified for the same grant is not challenged again for 1 h; one
  destination host gets at most 10 verifications a minute, then -32025
  `ResourceExhausted` (`data.limit` `verifications`; a table of at most
  1024 hosts, a soft bound). A failure is -32027
  `CallbackEndpointError: the callback was not verified: <reason>` with
  `data.reason` `http_5xx`, `http_4xx`, `challenge_failed` (a 2xx without
  the echo, or a body over 64 KiB or broken), `tls_error`, `timeout` or
  `connection_refused` (also a destination that is not public), never
  the request error, status or body. The result is `{id, refreshBefore,
  cursor: null, truncated: false}`. A refresh with another secret keeps
  the old one 10 minutes, both signing. Tests: `TestRemoteEvents`,
  `TestRefusesLocalTargets`, `TestSubscribeErrors`, `TestVerifyReasons`,
  `TestVerifyTLSAlert`, `TestVerifyErrorKeepsNoURL`,
  `TestChannelHandleRefusalIsTyped`.
- events.R9: A webhook event. One POST per digest: `{eventId, name,
  timestamp, data, cursor: null}`, the digest id, its time (RFC 3339,
  UTC), `{handle, digestId, text}`, at most 256 KiB (a larger one is a
  refusal). Headers `Content-Type: application/json`, `webhook-id`
  (`msg_` and 128 bits of the SHA-256 of the length-prefixed subscription
  and digest ids: header-safe, one per message, the same on every attempt
  and after a restart, never the event id; accepted residual: the SEP's
  "MUST NOT be derived from eventId" names purposes this id meets, our
  event id being our own digest id, orchestrator 2026-12-11),
  `webhook-timestamp` (Unix seconds per attempt), `webhook-signature`
  (Standard Webhooks `v1,` and base64 HMAC-SHA256 of `id.timestamp.body`
  per key) and `X-MCP-Subscription-Id`; the body is made once and signed
  per attempt. Tests: `TestSign`, `TestPush`, `TestRemoteEvents`,
  `TestMessageID`.
- events.R10: Answers, by status only (the body is not read, and one over
  64 KiB or broken changes nothing): 2xx is the receipt; 410 and 413 refuse
  the event for good (`harness.ErrRejected`) and leave the subscription;
  any other answer or a request without one may pass (the pusher retries,
  remote.R32). A failed request is its `safehttp` class only
  (`invalid_destination`, `timeout`, `tls_error`, `connection_failed`,
  `too_large`), never the URL, whose path can be a secret; an answer
  whose head arrived keeps its status beside a body error. Tests:
  `TestPush`, `TestPushStatusIgnoresBody`, `TestPushErrorKeepsNoURL`,
  `TestChannelGivesUp`, `TestChannelGiveUpKeepsNoURL`.
- events.R11: Termination (SEP "Subscription Termination", the owner
  2026-12-18). A subscription whose handle ends (it leaves, or its grant
  is revoked) is marked terminated in that transaction (`terminated_at`, and
  `terminated_id`: the envelope's webhook-id, `msg_terminated_` and 128
  random bits, made once, the same on every attempt and after a restart;
  ordinary event ids stay R9's): no delivery address, its open digests
  released as at an unsubscribe, and no read of an active subscription
  sees it. One that had already expired ends as an expiry does, with no
  envelope. The pusher reserves each send until its end is recorded,
  checks after the reservation that the termination is still pending (a
  stale list never sends a finished one), and checks the horizon (from the
  end) and attempts before every POST, the first after a restart too: past
  them the row goes without a POST. It POSTs one signed
  `{"type":"terminated","error":{"code":-32024,"message":"Forbidden",
  "data":{"reason":…}}}`, answered as an event (R10) and retried as a push
  (remote.R32); 2xx, a refusal or the last attempt removes the row, only
  that termination. A replacement, an unsubscribe or an expiry sends none.
  Tests: `TestTerminate`, `TestRemoteEvents`, `TestTerminations`.
- events.R12: `events/unsubscribe` takes `name`, `arguments` and
  `delivery.url` (`delivery.mode` may be absent; present, it is `webhook`
  once, else -32602 or -32026; a refusal removes nothing), checked as in
  R8, and ends the caller's subscription with that key: `{}`. Without one
  it is -32023, `data.kind` `subscription`. Tests: `TestRemoteEvents`,
  `TestSubscribeErrors`.
- events.R13: `events/poll`, `events/subscribe` and `events/unsubscribe`
  (and `events/stream`) carry the event name in `Mcp-Name` on the remote
  endpoint, checked as for `tools/call` (remote.md): missing or different
  is 400 -32020. `events/list` has none. Tests: `TestRemoteEvents`,
  `TestRemoteEventsPoll`.

## Code map

- `internal/events/events.go`: the identifiers, codes, errors, the event
  definition and its arguments by shape.
- `internal/events/cursor.go`: cursors.
- `internal/events/strict.go`: the check of an ambiguous request.
- `internal/events/sign.go`: secrets, URLs, ids, signatures and bodies.
- `internal/events/webhook.go`: subscribe, unsubscribe, verification,
  push and terminate.
- `internal/mcp/events.go`: the methods on a modern server, binding,
  `events/poll`.
- `internal/service/events.go`: `PollEvents`, its route check and texts.
- `internal/task/events.go`: the poll's transaction and the terminated rows.
