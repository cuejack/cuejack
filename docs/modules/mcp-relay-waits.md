# MCP: relay waits and subscriptions

## Purpose

How a relay connection carries long waits and write bounds, and how the
daemon serves `subscriptions/listen` behind a relay and the relay holds
and sends again each subscription. Part of the mcp module; its purpose,
other rules and code map are in mcp.md; the relay itself is in
mcp-relay.md.

## Rules

- mcp.R28: A relay connection carries waits beyond the agent socket's 10 s
  deadlines (a 50 s `notices` wait), since the daemon clears them for it.
  Each write on every stream (relay to client stdout, relay to daemon,
  daemon to relay, executor bridge to its harness) ends within 30 s, or at once when its side stops; a write
  that fails, is short or times out breaks that stream for good: it is
  closed, which releases the blocked write, and nothing is written on it
  again, so no frame follows a partial one, and it says whether no byte was
  written (mcp.R25). On the daemon that ends the connection's session and
  cancels its requests; on the relay a broken link is a lost connection
  (mcp.R25), and a client that does not read its output for 30 s stops the
  relay with an error and a stderr line. Frames are at most 16 MiB
  (mcp.R11). One relay admits at most 64 requests (an `events/stream` is
  outside the cap, under its own 64 until it carries a stream or its
  answer starts, events.R16), each from when it is read
  until its answer starts to be written (its slot is free before the first
  byte, so a client that read an answer can send another request at once
  and is not refused) or is dropped; one more is answered at once with an
  error, and reading waits while answers cannot be written, so a slow
  reader bounds running requests and queued answers (64, plus the one
  answer being written). SIGINT, SIGTERM and the end of
  stdin stop the relay, even while the client is idle (mcp.R97, R98). At
  the end of stdin it first cancels every open `events/stream`, as the
  client's cancellation would (its final result is owed to no one), then
  writes every reply it owes (each request sent
  to the daemon is owed its answer, or the unknown outcome of a lost link);
  only a signal or a failed write stops output earlier.
  Stopping closes the link, stdin
  and stdout where it can. When the daemon stops it ends every relay
  connection and waits for their requests before closing the ledger
  (local.R31); the relay answers them with an unknown outcome, and a reused
  id later gets only the new daemon's answer. When a relay goes away, the
  daemon cancels its requests (a wait ends at once). Tests: `TestRelayEndsWithAnOpenStream`, `TestStreamOpenAdmission`,

  `TestRelayDeadlinesBackpressureAndShutdown`, `TestGoneRelayEndsItsWaits`,
  `TestRelayStopsWhenTheClientDoesNotRead`,
  `TestRelayStopsWhileTheClientIsIdle`,
  `TestDaemonEndsAStreamItCannotWrite`,
  `TestInflightIncludesBlockedAnswers`,
  `TestReadAnswerFreesItsSlot`,
  `TestEOFDuringDaemonShutdownWritesEveryReply`; validation:
  `scripts/smoke.py` (SIGTERM and end of input of the real binary).
- mcp.R29: Behind a relay the daemon serves `subscriptions/listen` to a
  modern client (spec 2026-07-28, basic/patterns/subscriptions) and says
  `listChanged: true` in `server/discover`; elsewhere (the executor
  bridge, a legacy request) it stays -32601 and `listChanged` false, since
  that catalog is fixed for the process. `params.notifications` must be
  a filter object, else -32602. The daemon first sends
  `notifications/subscriptions/acknowledged` with
  `_meta["io.modelcontextprotocol/subscriptionId"]`, the request's exact id,
  and the subset it honors: `toolsListChanged` when asked for; prompts and
  resources are omitted, as the spec says, not refused. The request stays
  open, holding one of the 64 admissions (mcp.R28), until the client's
  `notifications/cancelled` (no answer) or the end of the connection. The
  daemon sends no completion when it stops: the relay keeps the
  subscription for the next daemon. Within one connection the catalog does
  not change, so the daemon itself sends no list change. Tests:
  `TestSubscriptionTellsOfToolChanges`, `TestListenNeedsAFilterAndARelay`.
- mcp.R30: The relay holds each subscription the daemon acknowledged; the
  first acknowledgment reaches the client, and a subscription is owed no
  answer, so it never holds the relay at the end of its input. On a new
  connection the relay sends every held subscription again, unchanged,
  and keeps the new acknowledgment from the client. If the tools revision
  differs from the one the client last knew on
  that subscription and both acknowledgments agreed to tool list changes,
  the client gets one `notifications/tools/list_changed` with that
  subscription id in `_meta`; a change of the instructions alone sends
  nothing. A subscription ends, and is never sent again, when the client
  cancels it (also while the daemon is down), or its connection's daemon
  answers it (an older daemon's -32601 reaches the client) or cancels it
  (`notifications/cancelled`, which the client gets; spec
  basic/patterns/cancellation); when recovery stops, each gets the
  relay's error. One not yet acknowledged at a lost connection ends with
  an unknown outcome. An acknowledgment for a subscription the client
  ended is cancelled at the daemon. Tests:
  `TestSubscriptionTellsOfToolChanges`, `TestEndedSubscriptionIsNotRestored`,
  `TestServerCancelledSubscriptionIsNotRestored`.

## Code map

- `internal/local/relayclient.go`: the stdio relay (`local.Relay`): framing,
  link epochs, reconnect and replay, unknown outcomes, list change notice,
  held subscriptions.
- `internal/mcp/modern.go` (mcp.md): `subscriptions/listen` (`listen`).
- `internal/mcp/relay.go`: the daemon's side (`mcp.Relayed`): descriptor
  checks, the binder per connection, catalog revisions.
