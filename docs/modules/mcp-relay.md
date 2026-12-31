# MCP: the relay

## Purpose

The daemon owns the originator MCP server; `cuejack mcp` in an originator
mode (`--client codex|claude`, `--originator ID`, bare `--originator`) is an
opaque stdio relay to it over the agent socket (decision "The daemon owns
the MCP server; `cuejack mcp` is a relay"). After a daemon update a long-lived
relay serves the new daemon's schemas, argument checks and result views at
once. Part of the mcp module;
its purpose, other rules and code map are in mcp.md and mcp-originator.md.
The executor bridge (`--executor`) is not a relay: it talks to its host
only (mcp.R1) and keeps working while the daemon is down.

Long waits, write bounds and subscriptions (mcp.R28-R30) are in
mcp-relay-waits.md.

## Rules

- mcp.R23: The daemon serves every originator tool: both eras, the
  binders, catalog, instructions, argument decoding, result views and
  errors (`mcp.Relayed` over `mcp.AgentService`, the agent role fixed as
  the agent socket fixes it, local.R21). The relay holds no tool, schema
  or result type. Of a frame it reads only the JSON-RPC envelope, and of a
  `tools/call` whose arguments carry `files` as a list of strings those
  paths: it reads the files and puts upload tokens in their place
  (files.R1), the frame's other members unchanged (and of
  the handshake the protocol version and `listChanged`, of a
  subscription's acknowledgment its id and whether tool list changes were
  agreed, mcp.R30), and copies frames both ways unchanged: unknown
  fields, content blocks, error data and exact ids (above 2^53 too). Its
  launch descriptor carries only the binding mode, an explicit
  originator, the harness home of a binding that takes one (`home`;
  Codex: `--codex-home`, else the relay's `$CODEX_HOME`, harness.R6), the
  executor marker (`CUEJACK_ROLE=executor`), a
  random relay instance id and, for a `--client` relay outside an executor, its
  process (mcp.R62); it is decoded strictly and no field selects
  authority. The daemon builds the binder from it alone, never from its
  own environment (harness.R6). Tests: `TestRelayServesTheDaemonsTools`,
  `TestOldRelayGetsTheNewDaemonsBehavior`, `TestRelayRouteIsAgentOnly`,
  `TestRelayReadsFiles`.
- mcp.R24: Routing is per relay connection. The daemon's legacy session
  (clientInfo, roots) is per connection, modern state per request, and
  request ids are scoped by the connection. The daemon's own requests to
  the client (`roots/list`) reach it under an id of the relay
  (`cuejack-relay-<link>-<n>`); an answer goes back to the link that asked,
  and one for an earlier link is dropped. A cancellation goes on only for
  a request in flight on the live link, which then gets no answer. Codex
  threads, Claude sessions and joined conversations on one relay, and
  relays with equal ids, never see each other's calls, cancellations,
  roots or answers; a call with wrong or missing binding metadata fails
  before any service work. Test: `TestRelaysNeverCrossRoute`.
- mcp.R25: A relay outlives the daemon. While no daemon serves it, a
  request waits up to 5 s from the loss of the connection, then for one
  connection attempt made at once; then it fails unsent (`unavailable`,
  "was not sent"). The relay reconnects with backoff (0.1 s to 2 s) and
  never starts a daemon. On a new connection it replays only the
  client's legacy handshake (`initialize` under the relay's own id, whose answer
  the client never sees, then `notifications/initialized`). Requests in
  flight on a lost connection end once with an unknown outcome (a tool
  call as an `unavailable` tool error saying the outcome is unknown and
  how to retry, mcp.R10; another request as JSON-RPC error -32000). The
  relay never sends a request again and drops a late answer. A request
  is in flight once any byte of it may have reached the connection (a
  partial or unfinished write counts); one of which no byte did (given to
  a connection whose daemon had gone, before the relay saw it end) was
  not sent: that connection takes no more requests, and the request
  waits for the next one as a new one does. A connection whose reads the
  relay has seen end gets no request, even one its daemon would still
  read.
  A daemon that refuses the replayed handshake, or settles another
  protocol version, stops recovery: every request then fails saying to
  restart the MCP client. A daemon of another relay protocol (HTTP 426)
  or without the relay (404) is an error that says so; nothing older
  serves in its place. Tests: `TestKilledDaemonNeverDuplicatesWork`,
  `TestRequestOnADeadLinkIsNotSent`, `TestNoDispatchAfterReadEOF`,
  `TestRelayRefusesADaemonWithoutTheRelay`,
  `TestRelayDeadlinesBackpressureAndShutdown`,
  `TestEOFDuringDaemonShutdownWritesEveryReply`.
- mcp.R26: A connection's catalog has two revisions: of the tools (names,
  descriptions, schemas) and of the tools with the instructions, per
  binding mode. When a new connection's tool revision differs from the
  last one, a legacy client that was told `listChanged: true` gets
  `notifications/tools/list_changed`; the daemon advertises
  `listChanged: true` only in the legacy `initialize` it answers a relay. A change of the instructions
  alone is not announced: the relay writes to stderr that the client sees
  them when it reconnects. A modern client is told only on a subscription
  that asked for it (mcp.R29, R30), never otherwise; its lists carry
  `ttlMs` 0 behind a relay, which the spec allows next to `listChanged`
  (server/utilities/caching, "Interaction with Notifications"). A
  client that ignores the notification keeps its old list; its calls are
  served by the new daemon all the same. Test: `TestCatalogChangeIsAnnounced`.
- mcp.R27: The owner sees, per session, the relay protocol and the
  revision of the catalog the daemon served its relay next to the era
  (`relay`, `catalog` in `agent show` and `agent list --json`, mcp.R21);
  a stdio server reports neither. Test: `TestAgentShowsTheRelay`.
- mcp.R124: An open session gets a new daemon's tools, checks and results
  with no action (mcp.R23, R25, R26). Only what its relay runs itself stays
  of the relay's build: the envelope and the reading of `files`. A reconnect
  of the MCP server or a new session renews it. Nothing says so to the agent
  or the owner, and the relay does not renew itself (decision "An open
  relay is not renewed in place"); one that the daemon cannot serve gets the
  error of mcp.R25. The descriptor's `build`, which the relays of sessions
  opened before that decision send, is accepted and not read. Tests:
  `TestOldRelayGetsTheNewDaemonsBehavior`, `TestCatalogChangeIsAnnounced`,
  `TestRelayDeadlinesBackpressureAndShutdown` (another relay protocol).
- mcp.R65: The end of stdin (the client closed) and SIGTERM are a normal
  end: the relay closes its own link, logs no lost daemon and exits with
  status 0. A link that ends while the relay runs (the daemon stopped or
  failed) is still logged as "lost the connection to the daemon: ERR".
  Test: `TestClientEOFIsAQuietEnd`.
- mcp.R97: `cuejack mcp` in every form (`--client codex|claude`,
  `--originator`, `--executor`) exits with status 0 within 0.5 s of SIGINT
  or SIGTERM, with or without a call in flight. It cancels its calls and
  writes no more answers: the client gets no answer to a call in flight,
  or a truthful unknown outcome that was already on its way. A relay's
  closed link has the daemon cancel the call (mcp.R28); the executor
  bridge ends its retries to the host at once, and a report or message the
  host may have journaled stays journaled. Nothing is sent again. Neither
  form waits for a read of stdin that closing cannot end (a pipe or a
  terminal in blocking mode), nor for a write to a harness that keeps
  stdout open but does not read: both forms write stdout through the
  bounded writer of mcp.R28, which the signal stops at once, breaking and
  closing the stream so no frame follows; the write already started is
  left to the process exit. So an answer in the middle of its write (a
  large one, or one the harness does not read) can end as a partial frame
  without a newline, then end of file; the client must take it as a
  cancelled transport whose result is unknown.
  Tests: `TestMCPExitsOnSignalsAndEndOfInput`,
  `TestExecutorOutputThatIsNotReadEnds` (cmd/cuejack, the real command
  as a child process, also with an unread stdout),
  `TestExecutorBlockedOutput`.
- mcp.R98: At the end of stdin, `cuejack mcp` in every form writes every
  answer it owes, then exits with status 0; there is no cut of its own.
  The wait is the longest bound of a call in flight. Relay forms: a
  request first waits for a daemon connection (5 s, then one more attempt:
  5 s to connect, 10 s for the replayed initialize); in the daemon, the
  `notices` wait is at most 50 s and the `task` wait at most 30 s; other
  tools do not wait; the answer's write ends within 30 s (mcp.R28). The
  executor bridge: a report, send or ask retries an unreachable host for
  30 s and each try ends within 30 s, so at most 60 s; a `task` read ends
  within 15 s; each answer's write ends within 30 s, else the output
  breaks and the bridge ends with an error. A signal during the wait ends the process at once
  (mcp.R97). When the reader of stdout is gone, the first answer written
  ends the process (SIGPIPE, as for any write to a closed pipe on stdout).
  Tests: `TestMCPExitsOnSignalsAndEndOfInput`,
  `TestExecutorOutputThatIsNotReadEnds`.

- mcp.R62: A `--client` relay outside an executor says what its process
  is: its pid and its parent's (the harness process that started it),
  each with its start time, and its cwd, the session's
  (`harness.LoadProcess`); a value it cannot read is left out. For a
  Loader plugin (harness.R16) the daemon gives the connection's binder a
  load, which opens when the connection starts serving and closes when
  it ends (roster.R33). The connection owns it; its bind, reports and
  close go through it, never through the instance id, which a reconnect
  reuses (roster.R35). It closes with release when the relay ended the
  connection (stdin's end or SIGTERM, mcp.R28), without when the daemon
  stops. A relay that says nothing of its process, or one of an
  executor, has no load and binds as before: an older `cuejack mcp`
  connects to the new daemon without `process` and keeps working without
  a load (`TestOnlyASessionsChildHoldsALoad`). A daemon from before
  the field refuses a relay of this version (strict decoding), so a
  machine updates its daemon and binary together. Tests:
  `TestTheCodexRelayIsTheThreadsLoad`, `TestOnlyASessionsChildHoldsALoad`,
  `TestRelaySaysWhatItsProcessIs`.

- mcp.R114: Removed before merge (2026-11-18): a
  relay-side bound on hook calls.

## Code map

- `internal/local/relayclient.go`: the stdio relay (`local.Relay`): framing,
  link epochs, reconnect and replay, unknown outcomes, list change notice,
  held subscriptions.
- `internal/mcp/modern.go` (mcp.md): `subscriptions/listen` (`listen`).
- `internal/mcp/relay.go`: the daemon's side (`mcp.Relayed`): descriptor
  checks, the binder per connection, catalog revisions.
- `internal/local/relay.go` (local.md) owns the route and its connections;
  `internal/mcp/service.go` (mcp-originator.md) the service interface.
