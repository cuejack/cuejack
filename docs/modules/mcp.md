# MCP

## Purpose

Serve Model Context Protocol tools over stdio, hand-written for the few methods
needed. It is dual-era (spec 2026-07-28, basic/versioning): a request with the
modern per-request `_meta` is served statelessly (`server/discover`,
`tools/list`, `tools/call`), and `initialize` selects the legacy handshake
(`initialize`, `ping`, `tools/list`, `tools/call`). Two servers use it:

- the executor bridge `cuejack mcp --executor`, which the host passes to its ACP
  session through `session/new` `mcpServers`; reports and sends use the host,
  task reads use the local agent socket;
- the originator server of `cuejack mcp --client codex|claude`,
  `cuejack mcp --originator ID` or a bare `cuejack mcp --originator` (join
  mode), the orchestrating agent's primary surface. The daemon serves it,
  and those commands are stdio relays to it over the agent socket
  (mcp-relay.md). It holds no operation policy: the
  service decides authority, scoping and errors (service.R1, R9).

Tool results and errors (R7, R9) are in mcp-results.md.

## Rules

Rules for the originator server (R5, R6, R10, R14, R12, R13, R15, R17, R20, R21, R22) are in mcp-originator.md;
the relay's (R23–R27) in mcp-relay.md and its waits and subscriptions
(R28–R30) in mcp-relay-waits.md; the turn hook tool's (R51, R52) in mcp-hooks.md; `task_done`'s typed fields (R35, R37) in
mcp-outputs.md; `providers` and the skill's guidance (R41–R43) in
mcp-providers.md; the skills extension (R125–R127) in mcp-skills.md.

- mcp.R1: Reports and sends use only the host socket and incarnation the host
  put in the bridge's environment, and work while the daemon is down. Task
  reads use the daemon (R76). A missing identity is a startup error. Tests:
  `TestExecutorNeedsHostIdentity`, `TestBridgeWorksWhileTheDaemonIsDown`.
- mcp.R16: The bridge offers `task_done`, `ask(text)` (mcp-asks.md), `send(to,
  text, files?)` and read-only `task(taskId, brief?, activity?)` (R76-R78).
  `send` and `ask` mint one send id per call, so its own retries while the host is
  unreachable (as mcp.R3) record the message once, and returns the host's
  journal receipt: stored for delivery, never delivered. A host refusal is
  a tool error; no answer is an unknown result ("may have been stored"),
  and an identical retry within 10 minutes is stored once (messages.R12).
  Originator tools are refused to executors unless the owner allows nested
  delegation (mcp.R13). Tests: `TestBridgeSendStoresForDelivery`, `TestBridgeSendLostReplyIsUnknown`,
  `TestNestedDelegationIsRefused`.
- mcp.R2: `task_done` requires `attemptId`, `outcome` and `summary`. A missing
  attempt id is a tool error and never reaches the host. The bridge forwards the
  attempt id it received and never looks up a current attempt. Its
  description tells the executor to keep its turn until `task_done`,
  except to wait for an answer to `ask`, because a turn that ends without
  it shows the originator that the task stopped. It does not tell the
  executor how to use its shell (the owner 2026-11-24: an earlier sentence
  about long checks was workflow guidance fitted to some harnesses' tools, not
  Cuejack's rule; a brief, profile or skill can ask for it; 134 bytes less per
  executor). It does not repeat what a structure decides: the attempt fence
  refuses a wrong `attemptId`. Tests: `TestTaskDoneReportsToHost`,
  `TestTaskDoneValidationAndHostAnswers`.
- mcp.R66: A report the host refuses with `CodeFollowUp` (host.R51) is a
  tool error whose text is the host's message as it is: the waiting
  messages and the next action, with no "report rejected" prefix. The
  `task_done` description does not say it (since 2026-11-18): the refusal
  itself names the next action when it applies. Test:
  `TestTaskDoneShowsWaitingMessages`.
- mcp.R3: While the host is unreachable, the bridge retries the same report for up
  to 30 seconds, and writes each failed try to stderr. Connect, write and the
  answer share one deadline (`host.DialContext`, `Link.Call`), so a host that
  accepts and never reads cannot hold a report (`TestTaskDoneWriteIsBounded`). Any host answer ends the retries. Success comes only after the host
  journaled the report. A rejection or duplicate is reported to the model as a tool
  result. Tests: `TestTaskDoneRetriesUntilHostReachable`,
  `TestTaskDoneValidationAndHostAnswers`.
- mcp.R4: The era is chosen per request. A request whose `_meta` has
  `io.modelcontextprotocol/protocolVersion` is modern (mcp.R18), whatever
  came before on the process; every other request is legacy. `initialize`
  echoes a supported requested legacy version (2025-11-25, 2025-06-18,
  2025-03-26, 2024-11-05) and otherwise answers with the newest one; it
  sets the process's clientInfo and roots capability, which only legacy
  calls see. Legacy results carry no modern fields. Tests:
  `TestTaskDoneReportsToHost`, `TestDiscoverProbeAndBothEras`.
- mcp.R18: A modern request is served statelessly: its version must be
  2026-07-28, else `UnsupportedProtocolVersionError` -32022 with
  `data.supported` (the modern versions only, as `server/discover` lists)
  and `data.requested`; then `io.modelcontextprotocol/clientCapabilities`
  must be an object, else -32602. Its clientInfo comes from its own `_meta`
  (self-reported, display and the join surface only). Modern methods are
  `server/discover` (`supportedVersions`, `capabilities`, `instructions`,
  `ttlMs`, `cacheScope`), `tools/list` (with `ttlMs` and `cacheScope`),
  `tools/call` and, behind a relay only, `subscriptions/listen` (mcp.R29);
  `ping`, `initialize` and others are -32601. Every result carries
  `resultType: "complete"` and `_meta` serverInfo. `cacheScope` is
  `private`; `ttlMs` is one hour (0 behind a relay, mcp.R26, and on the
  remote endpoint, remote.R3). A modern request never makes the server
  write a request: `Session.Roots` has none. A dual-era client (Claude
  Code 2.1.292+) stays modern; Codex 0.161.0 stays legacy. The bridge
  shares this. Tests: `TestDiscoverProbeAndBothEras`,
  `TestBridgeServesModernRequests`. Spec:
  https://modelcontextprotocol.io/specification/2026-07-28/server/discover
- mcp.R19: `notifications/cancelled` with the `requestId` of a request
  being answered, in either era, cancels that request's context (a
  `notices` or `task` wait ends, an operation in flight is like a lost
  reply, mcp.R10) and the request gets no answer. An unknown or finished
  id is ignored, and so is a `requestId` that is not a string or a
  number. Ids match by exact value: two integers above 2^53 stay two ids.
  A cancel names the id as the request spelled it; another spelling of a
  large number (1e16 for 10000000000000000) is not matched.
  Other notifications are ignored. Tests:
  `TestCancelledRequestGetsNoAnswer`, `TestCancelledNoticesWaitStops`.
- mcp.R11: A line that is not JSON is answered with a parse error (-32700) and a
  JSON value that is not a JSON-RPC message with an invalid-request error
  (-32600), carrying its id when it has a usable one; serving continues. A frame
  over 16 MiB is answered with an error and ends the server with a nonzero exit.
  A read error other than end of input is the server's error; at end of input
  it finishes the answers it started and exits 0. The first answer that
  cannot be written ends the server: nothing more is written, its requests
  are cancelled, and that write error is the server's error (mcp.R28). Tests:
  `TestMalformedFramesAreAnswered`, `TestOversizedFrameFails`,
  `TestReadErrorsPropagate`; validation: `scripts/smoke.py`.

- mcp.R31: `respond` answers what waits for the caller: an approval
  (`approvalId` with `optionId` or `escalate`, service.R28) or a question
  (`questionId` with `content`, `decline` or `escalate`, service.R35);
  `reason` is optional. Exactly one id; an argument of the other kind is
  `invalid_argument` before any daemon call; the rules are the service's.
  It returns the approval's or the question's line. Its text says "task shows the request ids, options and form fields", and that only
  the owner can accept a question that asks to open a link. Every task line
  names the question the caller can answer (`questionId`), a no-report
  task's too, whose `next` then adds "A question of the task waits…"; a
  pulled notice names it too; `tasks` with `reason` `approval` or
  `question` lists the tasks that wait. A line whose request was
  escalated says it waits for the owner. Tests: `TestQuestionTools`,
  `TestNoReportTaskLineNamesItsQuestion`, `TestOriginatorToolsOverStdio`.
- mcp.R72: Extensions. A modern server may carry methods and
  capabilities beside its core cases (`Server.Extensions`,
  `Server.Capabilities`, merged by `Server.extend`, the `extensions`
  map by extension): the events methods where its binder offers
  them (events.R3), the skills extension (mcp.R126), and on the remote endpoint the channel plugins'
  capability keys (remote.R28). `server/discover` merges the
  capabilities after its own (never replacing `tools`), and a method that
  no core case serves goes to its extension, else -32601. Tests:
  `TestRemoteEvents`, `TestLocalEventsPoll`,
  `TestHarnessConnectionsOfferNoEvents`.

- mcp.R73: Removed (task.R152): the originator `send` has no routine
  argument.
- mcp.R74: The ask mark passes through its own host method and the host's
  durable send record into import. The bridge's receipt still proves only
  journal storage. Test: `TestBridgeSendStoresForDelivery`.
- mcp.R75: Notices views expose ask metadata (mcp.R80), and no routine
  field. Test: `TestAskDigestAndWire`.

- mcp.R76: The executor `task` tool reads state, report, messages and activity
  through the existing local task-read service path. Its host socket fixes
  the state directory (`<state>/hosts/<session>/host.sock`), independent of
  HOME and cwd; its environment supplies the incarnation, never tool input.
  Scope checks and returned ledger data share one read transaction
  (service.R119). It offers only taskId, `brief` and activity (default 20, maximum
  200), and uses the originator task view with message text and activity.
  `brief` is the originator tool's argument (one schema, `alsoBrief`, and one
  view, `detail`): without it the view gives only `briefBytes`, with it the
  whole brief, never cut. It opens no other task: the scope is mcp.R77's, and
  the reader's own task gives its own brief.
  Test: `TestExecutorTaskOverAgentSocket`.
- mcp.R77: The service decides executor read scope (service.R119-R121).
  Beside its workspace, an executor reads, in any workspace on this machine
  and with the whole report, a reference that the brief of its current
  turn carries (executor.R15): the references, recorded at delegate
  (task.R28), of the task whose turn its session runs now (its unsettled
  attempt's, else the task its own background work holds live, as in an
  approval or question wait), checked against that task's holder; for a
  swarm member also its parent's, checked against the parent's holder
  (swarmReferences). A turn that ended without a report opens nothing and
  lends nothing to a later task. There is no listing (the owner 2026-12-16: a
  referenced report cut in the brief could not be read whole in another
  workspace; tested under service.R120).
  Tool text states the local originator/workspace/reference limit and the
  referenceTaskIds or forwarding route for other reports; it has no control
  operation, so it does not say it cannot accept, cancel or steer. A claim
  of the read task alone by another originator denies the read.
  Control tools remain absent; unknown fields in a read are refused.
  Tests: `TestExecutorTaskOverAgentSocket`,
  `TestBridgeSendStoresForDelivery`.
- mcp.R78: Only reads depend on the daemon. An unavailable daemon returns
  an unavailable read error without a host journal record or retry loop;
  task_done and send keep their host delivery path (R1, R3, R16).
  Tests: `TestExecutorTaskOverAgentSocket`, `TestBridgeWorksWhileTheDaemonIsDown`.
- mcp.R116: A server's state lines (the era line of mcp.R21, and "no
  originator tools are listed" with its reason, mcp.R20) are written
  once per process, not once per connection: the daemon's relayed and
  remote servers each share one log of lines already written (at most
  256 kept, then it starts again). Else each executor start writes both lines.
  Test: `TestStateLinesOncePerProcess`.

## Code map

- `internal/mcp/server.go`: MCP server for tools over a stream (stdio, or a relay connection: `Relayed`; the remote endpoint's per-request use: `Remote`, remote.md); the era switch, the legacy handshake, cancellation; passes `_meta` and the session (clientInfo, `roots/list`) to tools; framing errors.
- `internal/mcp/modern.go`: the modern era (spec 2026-07-28): `_meta` checks, `server/discover`, result fields.
- `internal/mcp/joined.go`: the `join` and `leave` tools of the join mode.
- `internal/mcp/executor.go`: executor bridge: host reports/sends and local service task reads.
- `internal/mcp/binder.go`: the harness-neutral originator binders (explicit, joined handle), the explicit mode's originator check (`Checked`, service.R135) and the nested guard; a harness plugin's binder comes from `harness.Binding` (harness.md).
- `internal/mcp/originator.go`: originator tools over a `Service`, their views and errors.
- `internal/mcp/relay.go`, `internal/local/relayclient.go`: the daemon's side of the relay and the stdio relay (mcp-relay.md).
