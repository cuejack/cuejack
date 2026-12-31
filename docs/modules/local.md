# Local service

## Purpose

Expose the service over two local Unix sockets, agent and owner; own the database,
sockets and daemon lifetime. Operation policy lives in the service module.
The daemon's background loops, its TCP listeners and the federation
start gate (R25, R27, R30, R32, R34, R35, R38) are in local-lifetime.md.

## Rules

The settings rules (R7, R36, R40-R46) are in local-settings.md.

- local.R1: One cooperating daemon owns a state directory through an advisory file
  lock. Restart removes stale sockets only after acquiring that lock.
  `daemon serve` takes it (`LockState`) before its start-up work (log
  rotation, environment) and hands it to `ServeWithOptions`. Tests:
  `TestUnixSocketLifecycleAndOwnership`; daemon SIGKILL probe in `scripts/smoke.py` (`make smoke`).
- local.R80: Closing the state lock (`StateLock.Close`) releases the flock
  before it closes the file. flock belongs to the open file description,
  which a child forked by any goroutine shares until it execs; a close
  alone left the directory locked after `ServeWithOptions` returned, and
  a restart on it was refused under load. Test:
  `TestStoppedDaemonReleasesItsLock`.
- local.R81: Removed before merge (2026-11-18): a relay
  descriptor's `receipts`.
- local.R2: State and socket directories must be private (0700); database and
  socket mode is 0600. The final state directory, socket directory and file
  components must not be symlinks. The OS account
  is the trust boundary, not individual executor names. Test:
  `TestUnixSocketLifecycleAndOwnership` (private modes; symlink rejection untested).
- local.R3: JSON requests reject unknown fields, trailing JSON and bodies
  above 1 MiB; a file upload's body is files.R1's.
  Validation errors cannot queue work. Test: `TestMalformedRequestsCannotQueueWork`.
- local.R4: Client transport connects only to the Unix socket and does not use an
  HTTP proxy. Cancellation shuts down the server before closing its ledger. Test:
  `TestUnixSocketLifecycleAndOwnership`.
- local.R21: The daemon listens on `<state>/agent/agent.sock` and
  `<state>/owner/owner.sock`, each alone in its own private directory, under the
  one state lock and daemon lifetime. Each listener's handler carries a fixed
  role; every route exists on both and the service enforces it, so owner-only
  routes answer 403 `permission_denied` on the agent socket. Confining an agent
  to the agent socket requires a sandbox that allows only `<state>/agent/`;
  same-account processes can still reach the owner socket. Clients choose the
  socket by role. Tests: `TestUnixSocketLifecycleAndOwnership`,
  `TestAgentSocketRejectsOwnerOnlyOperations`.
- local.R22: Handlers only decode bodies, parse path and query values, call the
  service with their role and encode. Service errors keep their code and message;
  any other error is written as `internal` without its text. Clients return the
  decoded `*service.Error`. Test: `TestErrorResponsesCarryCodes`.
- local.R23: Body decode errors name the JSON field and the expected JSON kind
  ("field generation must be an integer"), or say the body is not valid JSON or
  not an object. They never contain Go type or struct names. Test:
  `TestDecodeErrorsNameJSONFields`.
- local.R24: `POST /v1/notices?wait=` and `POST /v1/waiters/poll?wait=` (zero
  through one minute), `GET /v1/watch?wait=` and `GET /v1/status?wait=` (zero
  through 30 s) extend the server's write deadline (to the wait plus 5 s; a
  few owner actions that take long, such as a purge, extend it to their own
  bound; a status read ends within its wait plus 3 s, status.R8); the client extends its
  timeout per call without mutating concurrent calls. Waits end with the
  request's context, so disconnect and shutdown are errors, not empty digests.
  Tests: `TestNoticesServerWait`, `TestNoticesWaitSocketDeadlinesAndShutdown`,
  `TestWatchRoute`, `TestStatusRoute`, `TestStatusStaysWithinItsDeadline`.
- local.R82: A request whose context ended (client gone, shutdown) and that
  failed without a typed error, or with `internal`, answers
  `service.ErrCancelled` (503 `unavailable`) on every listener: a ledger
  call the context's end cut returns the driver's error (an interrupted
  statement, a commit after database/sql rolled back), not the context's.
  Typed errors keep their code. A write may have committed before the cut
  (an enrollment, then its next read), so the answer says
  the outcome is unknown and to read the state first, never "retry"; the
  relay MCP and owner channel answer a cancelled call with the same error.
  Tests: `TestEndedRequestAnswersTheCancellation`,
  `TestCancelledAfterCommitAdvisesNoRetry`.

API paths (JSON; originator-scoped reads take `?originator=`):
`GET /v1/health`, `GET /v1/profiles`, `POST /v1/delegate`,
`GET /v1/tasks?state=&reason=&all=&cursor=&asking=` (a page: `tasks`, `nextCursor`), `GET /v1/tasks/{id}?activity=&executorIncarnation=` (executor read scope,
service.R119-R121),
`POST /v1/tasks/{id}/message|cancel|accept|resolve`, `POST /v1/notices`,
`POST /v1/notices/ack`,
`POST /v1/calls`, `POST /v1/waiters`, `POST /v1/waiters/release|offers|delivery|unknown|input|stop`, `POST /v1/waiters/poll?wait=`,
`GET /v1/agents?originator=&scope=&cwd=&gone=`, `GET /v1/agents/{handle or name}?originator=&scope=&cwd=`,
`POST /v1/agents/forget` (owner, roster.R17), `POST /v1/agents/observe`, `POST /v1/agents/usage` (usage.md),
`GET /v1/originators?plugin=&cursor=`, `GET /v1/watch?task=|context=&cursor=&wait=&limit=&detail=lines|full`,
`GET /v1/status?closed=&since=&wait=` (owner, status.md), `GET /v1/setup` (owner, setup.md),
`GET /v1/approvals?all=&cursor=` (a page: `approvals`,
`nextCursor`), `GET /v1/approvals/{id}`,
`POST /v1/approvals/{id}/decide`, `POST /v1/contexts/{id}/adjust|close`,
`GET|PATCH /v1/settings`, `GET /v1/events?task=&after=`,
`POST /v1/mcp/relay` (agent, upgrade; local.R31),
`POST /v1/grants`, `GET /v1/grants`, `POST /v1/grants/{id}/revoke` (owner, remote.md),
`POST /v1/devices`, `GET /v1/devices`, `POST /v1/devices/{id}/revoke` (owner, rc.md). Errors return
`{"code","message"}` (service.R4) with 400 `invalid_argument`, 403
`permission_denied`, 404 `not_found`, 409 `conflict`, 503 `unavailable` or 500
`internal`. A route the daemon does not serve answers the router's own 404
or 405, never a service error (test: `TestPreRelayRoutesAreGone`). `GET /v1/health` names the socket's role and says where the daemon's environment came from; the owner socket also lists the variable names, never values (supervisor.R11; test: `TestHealthShowsTheEnvironment`). The only TCP listeners are the remote MCP endpoint (local.R32), the owner web listener (local.R34) and the federation listener (federation.R8).

- local.R26: The client offers one typed call per route its Go callers use
  (`calls.go`), shared by the CLI, the menu bar and tests, so none builds
  paths or bodies itself. Agents' tool calls reach the service through the
  relay (local.R31), not through these routes.
  `Delegate` and `Message` repeat a call that got no reply (a transport error,
  never a service error) up to twice, a second apart, with the same request; its
  key, or the keyless window (service.R15), returns the original task or
  message. A call that got no reply says to start the daemon only for a
  refused connection or a missing socket; a timeout, before the headers
  or while the body is read, wraps `ErrSlow` ("the local daemon is slow to
  answer"), and any other transport error says the daemon did not answer.
  A malformed body stays a JSON error. Tests: `TestClientRepeatsLostReplies`,
  `TestClientSaysWhenToStartTheDaemon`.
- local.R28: Responses are encoded with `service.EncodeJSON` (no HTML
  escaping), the encoding watch pages are measured in (service.R26), so a
  page's byte bound holds on the wire. Test: `TestResponsesEncodeAsMeasured`.
- local.R31: `POST /v1/mcp/relay` serves the daemon's MCP server
  (`Options.MCP`, given by the composition root) to a relay
  (mcp-relay.md). It is the agent socket's only: the owner socket answers
  `permission_denied`. It needs `Upgrade: cuejack-mcp-relay` and
  `Cuejack-Relay-Protocol` equal to this binary's relay protocol (else 426
  with what to do), decodes the descriptor strictly (local.R3), lets the
  MCP server refuse it with a service error, and then answers 101 with the
  catalog revisions and hands the connection over, its server deadlines
  cleared and its writes bounded (`boundedWriter`, 30 s,
  `Options.RelayWriteWait` for tests): a failed or late write closes the
  connection (mcp.R28). At most 256 relay connections are served. The daemon tracks
  them, since `Shutdown` does not: when it stops, it ends them and waits
  for their requests before the loops and the ledger stop. Without
  `Options.MCP` the route answers `unavailable`. Tests:
  `TestRelayRouteIsAgentOnly`, `TestRelayDeadlinesBackpressureAndShutdown`,
  `TestDaemonEndsAStreamItCannotWrite`.

- local.R37: Both sockets keep each connection in its requests' context;
  `POST /v1/waiters` gives the service the pid of the process at the other
  end, as the kernel recorded it (macOS `LOCAL_PEERPID`, Linux
  `SO_PEERCRED`; 0 elsewhere, on another transport or on a failed read),
  for the launcher (roster.R19). It is a display fact, never authority or
  identity: the socket alone sets the role. Test:
  `TestPeerPIDOfASocketConnection`.
- local.R39: Both sockets serve the schedule routes: `POST
  /v1/schedules`, `GET /v1/schedules` (`originator`, `all`), `GET` and
  `PATCH /v1/schedules/{ref}` and `POST /v1/schedules/{ref}/pause|resume|
  delete|run|claim`; the socket sets the role and the service checks it
  (service.R62-R64). Test: `TestScheduleCommandsThroughTheDaemon`.
- local.R57: The owner socket serves the connected agents' routes:
  `POST /v1/grants/{id}/scope` (remote.R23), `GET /v1/connections` and
  `POST /v1/connections/{code}/decide` (remote.R18); the agent socket
  answers `permission_denied`. Test:
  `TestAgentSocketRejectsOwnerOnlyOperations`.
- local.R66: Each socket's request entry (`checkedEntry`) applies
  service.R135 to every name a writing request gives an identity key
  (`originator`, a schedule's `route`): each value of the key in the
  query, and each string member of the key in a JSON object body, every
  occurrence, read by a token walk of the top-level object. A key matches
  as the routes' encoding/json decoder matches it (case and Unicode fold).
  The route's struct decode leaves a string field equal to one of those
  members (a later null keeps the earlier string; another type fails the
  decode), so a route never acts on a name the entry did not check. Tests:
  `TestEntryRefusesAnUnregisteredSessionKey` (both sockets: duplicate,
  null and other-spelling members, query, schedule originator and route),
  `TestEntryRefusesAnUnregisteredForward` (two paired daemons),
  `TestEntryKeyFoldMatchesEncodingJSON`.
- local.R84: The relay route's bootstrap is of this build or refused
  whole: a relay protocol other than `RelayProtocol`, or a descriptor
  that this daemon cannot read (a member it does not know, as a relay
  before 2026-11-14 sends `codexHome`), gets 426 with "Restart the MCP
  client", never a 400 that the relay would try again.
  A relay outlives a deploy, so it keeps this narrow contract and not
  the wire version (federation.R110); a change of the descriptor that
  this daemon cannot read raises `RelayProtocol`. The relay stops on a
  426 and answers every call with its sentence. Tests:
  `TestRelayRouteIsAgentOnly`, `TestRelayDeadlinesBackpressureAndShutdown`.
- local.R85: The owner socket carries the wire version
  (federation.R110): its clients, the CLI and the menu bar, are replaced
  by a deploy. Every answer has `Cuejack-Wire`; a request without it or
  with another is 426 before anything reads it, with the sentence that
  names the older side and what to restart. The owner client sends it
  and reads no answer of another version (`WireError`): "the Cuejack
  daemon is older than this cuejack …: restart the daemon with cuejack
  service restart", or newer: "use the cuejack that is installed now,
  and restart the menu bar". Owner health names the daemon's `build`;
  `service status --json` has it as `daemonBuild` only from an answer of
  this version, which the installer waits for.
  `service status` says the daemon runs, of another build, and prints
  none of its runtime, push or channel lines;
  `cuejack usage` prints no number; the menu bar shows its typed fault
  (menubar.R134). The agent socket has no such check: its clients (the
  Mod, MCP processes, hooks) outlive a deploy. Tests:
  `TestOwnerSocketWireVersion`, `TestHealthShowsTheEnvironment`,
  `TestDaemonOfAnotherBuild`, `TestServiceStatusOtherBuild`,
  `TestTokenUsageOldDaemon` (the CLI's: cli.R88, cli.R101; the menu
  bar's: menubar.R134).

## Code map

- `internal/local/server.go`: private state, lock, both sockets, the remote MCP and owner web listeners, daemon lifetime.
- `internal/local/loops.go`: the daemon's background loops: executor driver, discovery, send resolver, schedule timer, push dispatcher.
- `internal/local/api.go`: request decoding, query parsing, routing and error encoding.
- `internal/local/entry.go`: each socket's request entry, the originator check (local.R66, service.R135).
- `internal/local/client.go`: role-selected socket client and typed error decoding.
- `internal/local/calls.go`: typed calls, one per operation, and key-preserving repeats.
- `internal/local/peer.go`: the peer pid of a request's socket connection (`harness.PeerPID`).
- `internal/local/relay.go`: the relay route, its descriptor and connections; the stdio relay is `relayclient.go` (mcp-relay.md).
