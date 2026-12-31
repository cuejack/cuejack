# Codex plugin

## Purpose

Push notice digests into the Codex thread that delegated, and connect the
owner's Codex to Cuejack (`cuejack integrate codex`). Originator ids are
`codex:<threadId>`, bound by the MCP server from `tools/call._meta.threadId`
(mcp.R6). A direct push goes through the app-server control socket of the
session's CODEX_HOME, with structured input, never typed into a terminal;
without that socket the doorbell (codex-doorbell.md) and the turn hooks
deliver.

The plugin (`internal/harness/codex`) also has the hosted capability: the
`CODEX_PATH` wrapper, flags and the discovery config (offline features)
(host-profiles.md, host.R12; harness.R2). The executor bridge tools are
`task_done`, `ask`, `send` and read-only `task`. The wrapper pre-approves all four;
`task` reads only local tasks held by the executor's originator in its
workspace (service.R119-R121).

Owner input and stop (codex.R17, R19, R64-R66) are in codex-owner-input.md.

## Rules

Rules for `integrate codex` (R4-R7) are in codex-config.md; for its ChatGPT
app settings (R68-R71) in codex-apps.md.
Rules for usage reads (R14, R15) are in codex-usage.md.
Rules for the shell environment (R72-R76) are in codex-shell-env.md.
Rules for the hooks (R21–R23, R26, R27) are in codex-hooks.md; for the
doorbell (R24, R25, R47, R63) in codex-doorbell.md.
Rules for the thread's load (R36-R38, R48, R108) are in codex-roster.md;
for a thread's name, place and gaps (R39, R46, R93, R102, R103, R106) in
codex-roster-names.md.
Rules for session prompts (R49–R55) are in codex-prompts.md.
Rules for executor turn usage (R85, R86) are in codex-turn-usage.md; for a
joined session's token usage reports (R87-R91) in codex-usage-reports.md.
No-project chat directory labels use the neutral capability in harness.R33-R35.

- codex.R1: The client connects only to an explicit clean absolute `unix:///`
  socket through WebSocket, with no proxy and no redirects. It sends JSON in
  `delivery.Marshal`'s encoding (no HTML escaping, as the daemon). It correlates only
  responses and skips notifications and server requests. Only JSON-RPC
  -32600/-32601/-32602 replies wrap `harness.ErrRejected`. An internal error,
  a server-defined or malformed error, and transport loss leave the outcome
  unknown. Tests: `TestRejectionIsDistinctFromUnknownOutcome`, `TestDigestReceiptNeedsExactClientID`.
- codex.R2: The address is `{"codexHome": "/abs"}`, a clean absolute path,
  with no other field. A matching roster `thread/read` proves it without a
  Cuejack call or opt-in; after all known homes are enumerated,
  enumeration fills only an empty `originators.address`
  (`DiscoverOriginator`), never replacing a non-empty one (calls stay
  authoritative). A thread read under several homes in one pass registers
  nothing and is in `notCovered`. An address commit wakes delivery and
  drops the old address's backoff. Idle and receipt checks stay unchanged.
  Tests: `TestEnumeratedIdlePeerTaskPushesWithoutCall`,
  `TestEnumerationKeepsCallRegisteredAddress`,
  `TestEnumerationAmbiguousHomesRegisterNothing`,
  `TestEnumerationRegistersNewThreadAddress`. The endpoint is
  `<codexHome>/app-server-control/app-server-control.sock`; a missing socket
  makes this push wait with a visible error (then codex.R24), never using
  `~/.codex`. Before each wake `thread/read` must answer for the same thread, `idle`
  or `active` with no active flags; `notLoaded`, a waiting flag, another
  status or another thread's id makes notices wait with that reason.
  An unattended loaded thread is woken. All notices go only
  into an `idle` thread: while `active` they wait ("notices wait for the
  session to be idle") and the dispatcher backs off, so delivery can lag
  the turn's end by up to 30 s. Best effort: a turn the human starts can
  race it (phase-c probes 3). Tests: `TestReadyConfirmsTheThread`,
  `TestDispatcherPushesIntoCodex`.
- codex.R3: A digest is one `turn/start` text input whose `clientUserMessageId`
  is the digest id. Its receipt is exactly one `userMessage` item with that
  `clientId` in the thread's full history. Incomplete or ambiguous history, or
  a reply for another thread, is never a receipt. The turn whose history
  holds it is the turn a peer task's attempt is bound to (`ReceiptTurn`,
  peer.R4). Tests: `TestDigestReceiptNeedsExactClientID`, `TestDispatcherPushesIntoCodex`,
  `TestPeerReceiptBindsTheTurn`.
- codex.R8: `Probe` checks direct shared control only: a missing control
  socket or matching `thread/read` with `notLoaded` makes that route
  unavailable. Neither proves the thread ended or all automatic delivery
  failed. A waiting-on-user thread is still hosted; the dispatcher checks
  readiness separately. Hooks and the doorbell are separate routes
  (codex.R26). `integrate status` checks each addressed thread with
  `Open` and `Ready` when the shared app-server answers; otherwise its
  direct-control status points at the app-server row. A thread without an
  address is unverified. The previous dispatcher status stays separately
  available as `dispatcherStatus`. No status text becomes policy.
  Tests: `TestProbeNamesWhyPushCannotReach`, `TestIntegrateCodex`,
  `TestIntegrateStatusShowsTheLatestObservation`.

- codex.R9: One roster request (`harness.Pass`) has one reader per
  CODEX_HOME: one connection, cached metadata-only `thread/read` results
  and at most 40 calls in all. Unread threads are unverifiable; the next
  request reads budget-skipped threads first, and the error says so.
  `Observe` takes absolute `cwd`. `active` is working, or waiting-on-user
  with active flags; a loaded `idle` is idle at once (reachable, not
  watched, also in the unload-delay grace period and for daemon-restored
  threads without a client; the owner, 2026-10-12). Cuejack's own calls
  (`thread/read`, `thread/loaded/list`, `thread/turns/list`,
  `thread/items/list`, `turn/start`, `turn/steer`, `turn/interrupt`) never
  subscribe its connection; the app-server itself subscribes every open
  connection, Cuejack's too, to a thread created while it is open. A
  subscription does not prove a human client. Activity age, unload config
  and clocks do not decide idle. `notLoaded`, unknown statuses,
  wrong-thread replies, unknown homes and unreachable app-servers are
  unverifiable with a reason, unless the load gives the state (codex.R38).
  A successful matching `notLoaded` read, or the rejection `thread not
  loaded: <requested thread id>` matched whole with the requested id
  (never a prefix, a substring, or another method's `thread not found` or
  `no rollout found`), sets `dormant` in roster and status JSON ("Codex
  has no record of this thread."): not loaded where Cuejack sees it,
  never ended. Nothing else (other failures, exhausted budgets) sets it;
  each request observes it anew, status stays unverifiable, CLI rows
  remain, and only the menu bar hides dormant sessions without open work
  (menubar.R12). For idle threads, last activity comes from the last
  turn (`completedAt`, else `startedAt`) and its latest 40 items (prompt,
  agent text, up to 10 steps); it never hydrates `thread/read` turns.
  History is display-only; empty or failed history never changes idle.
  `Enumerate` returns only read, matching, non-`ephemeral` loaded
  threads, also from a partial listing (R2, R36, R46). `SessionName` is
  `name` (source `auto`; a user's rename looks the same, so both show
  dimmed), else `preview` (source `preview`); former hosted-terminal
  names (`cuejack · `) count as none.
  Tests: `TestObserveReadsThreads`, `TestEnumerateListsLoadedThreads`,
  `TestEnumerationCoversEveryThreadInTurn`, `TestObserveLoadedIdleThread`,
  `TestObserveUnverifiableThreads`, `TestObserveMissingThread`.

- codex.R10: For steer and interrupt (messages.R14) the plugin takes both
  modes (`Modes`), and its session acts on one turn by id: `turn/steer` with
  `expectedTurnId` and the digest id as `clientUserMessageId`, whose
  accepted answer counts as the receipt (the probes did not check that the
  item carries the client id); `turn/interrupt` with `turnId`; and
  `TurnStatus`, that turn's status among the last 10 turns. The app-server
  refuses a turn that is not active with -32600, which is a proven
  rejection (codex.R1). Tests: `TestTurnControlsNameTheirTurn`.

- codex.R20: Current step (roster.R20). `Steps` (`harness.Stepper`),
  which the service calls only after every status read of the request,
  reads each working thread's newest turn
  (`thread/turns/list`, one) and, while it is `inProgress`, its 5 newest
  items (`thread/items/list`, descending) give the newest item that is
  not a message or reasoning, as its activity step line (its type, then
  its command, `server.tool` or query, at most 160 runes); the step is
  that line after the type. Two calls a working thread, from what the
  status reads left of the request's budget; `Observe` reads no step. An
  ended turn reads no items. Tests: `TestStepsOfWorkingThreads`,
  `TestStepsNeverStarveAStatus`, `TestCodexStepShowsNoMoreThanItsActivity`.

- codex.R58: Cuejack's private app-server (decision "2026-10-30 — Read
  from the harness's record; control only where it allows"). For a
  CODEX_HOME without a shared app-server, Cuejack runs its own stdio
  `codex app-server`: the `codex` the plugin resolves on the daemon's
  PATH, under that CODEX_HOME, without the daemon's CODEX_SQLITE_HOME, in
  its own process group, with `experimentalApi`. One per CODEX_HOME,
  started at its first use, one caller at a time (a lease is a client of
  its own; a caller whose time ends while it waits gets nothing), ended
  60 s after its last call, or at once after a call that failed below
  JSON-RPC (a lost process, or a call cut by its time whose answer may
  still come); the next use starts a new one. Active stdio reads and
  writes observe their call's context: cancellation closes stdin, kills
  only the owned process group and reaps it before return, even when a
  full stdin pipe blocked the RPC before its response read. Normal Close
  retains its 2 s graceful-exit allowance. A completed call's context
  does not own the cached server's lifetime. It serves the conversation
  (codex.R59), owner input (codex.R60), the doorbell (codex.R24) and
  names (codex.R39). It never loads a thread: it reads the stored thread
  (probe `codex-embedded-read-send`: no DB content changed, no
  migration). Residual risk, accepted: a resolved `codex` newer than the
  one that runs the thread (cmux, the Codex app's bundled codex) runs its
  migrator on the shared DBs (`state_5`, `thread_history_1`, `queue_1`)
  when it opens them; the probe ran one version only. Tests:
  `TestThePrivateAppServerLivesWhileUsed`,
  `TestDoorbellThroughThePrivateAppServer`,
  `TestStdioTimeoutEndsOnlyItsOwnChild`,
  `TestStdioPrivateServerOutlivesSuccessfulCallContext`,
  `TestNamesWithoutASharedAppServer`.

## Code map

- `internal/harness/codex/client.go`: sequential bounded app-server RPC connection.
- `internal/harness/codex/private.go`: Cuejack's private app-server per CODEX_HOME (codex.R58).
- `internal/harness/codex/plugin.go`: the push plugin: address, socket, `thread/read` gate, send and receipt; `Reach` and `Probe` for status.
- `internal/harness/codex/roster.go`: roster observation (`thread/read`) and enumeration (`thread/loaded/list`).
- `internal/harness/codex/config.go`: the integrate entry: inspect, install and remove.
- `internal/harness/codex/toml.go`: the definition scanner and TOML string quoting.
- `internal/harness/codex/bind.go`: the call binder (`_meta.threadId`, address registration, roster join, push probe; mcp.R6, R12, R15).
- `internal/harness/codex/hosted.go`: the hosted capability (host-profiles.md).
- `internal/harness/codex/usage.go`, `oauth.go`: usage reads (codex-usage.md).
- `internal/harness/codex/doorbell.go`: the doorbell (codex-doorbell.md).
- `internal/harness/codex/prompts.go`, `requests.go`: session prompts (codex-prompts.md).
