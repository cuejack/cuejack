# Claude Code plugin

## Purpose

Let a Claude Code session delegate through Cuejack and receive notice digests
as a new turn at idle, with early previews during a running turn, without touching the human's draft. Claude Code runs Cuejack's
plugin, `integrations/claude-code/plugin`, whose Mod (`hooks/register.js`) is
the whole Claude driver: it registers the session with the daemon, long-polls
its notices over the agent socket, appends a short preview to the running main turn
and submits the full digest while idle, binds Cuejack tool calls to the session and offers orphaned tasks to a
fork. A Claude session is the pull originator `claude:<session id>`
(delivery.md). The Go side names the plugin to the daemon and installs it
(`cuejack integrate claude`).

The plugin also declares the MCP server (`.mcp.json`: `cuejack --state-dir
<state> mcp --client claude`). One install and one removal then cover both,
nothing is added through `claude mcp add`, and the tools exist only while the
plugin is enabled. Claude Code names them `mcp__plugin_cuejack_cuejack__<tool>`.

Hosted executors use the separate `cuejack_executor` bridge: `task_done`,
`ask`, `send` and read-only `task`. The host auto-allows all four named tools
(host-profiles.md). `task` reads only local tasks held by the executor's
originator in its workspace (service.R119-R121).

Mods need Claude Code 2.1.287 or later, a capability minimum. A Mod that does
not load (`--bare`, `--safe-mode`, `CLAUDE_CODE_SIMPLE`, `disableAllHooks`,
managed policy, a disabled plugin, a load error) says so only in Claude Code's
debug log; the MCP server's fail-closed error (mcp.R6) is the human's signal.

Registration, its recovery and failure hints, and headless pacing
(claude.R4, R49-R51, R98, R99) are in claude-code-registration.md.

## Rules

Rules for `integrate claude` (R7, R8, R9, R11) are in claude-code-install.md.
Rules for the roster and usage reports (R13, R16, R18) are in
claude-code-roster.md; the band and the `/cuejack-ui` pane (R19-R23) in
claude-code-view.md; the digest's transcript row (R120, R121) in
claude-code-notice-rows.md; the hosted session's wakes (R26) in claude-code-wakes.md; Claude Code's own
session records (R29) in claude-code-sessions.md; steer, interrupt,
owner input and owner stop (R14, R24, R28) and the append safe point (R32)
in claude-code-controls.md. The hosted session's executor bridge
(R112, R113) is in claude-code-bridge.md.

- claude.R1: The Go plugin is the pull plugin `claude`. It refuses every
  delivery address: a session's Mod registers a waiter (service.R23).
  `daemon serve` registers it beside Codex. Test: `TestClaudeBindsLiveSessions`.
- claude.R2: With `CUEJACK_ROLE=executor` in its process environment (read with
  `$.env.get`, which a Mod may call only with a literal name), the Mod does
  nothing but refuse nested delegation (claude.R12): no registration, poll,
  submit, release, offer, rewrite or pre-approval. Plugin test: "is inert in
  a Cuejack executor session".
- claude.R3: Before a Cuejack tool call (`mcp__plugin_cuejack_cuejack__*`,
  or `mcp__cuejack__*` added by hand) goes on, the Mod's `tool.call` hook
  gives the daemon its tool-use id and session (`POST /v1/calls`,
  service.R238); Claude Code sends the same id with the MCP call
  (`_meta["claudecode/toolUseId"]`). The input stays as the model wrote it:
  in auto mode Claude Code refuses every other call of a response in which a
  hook changed one. While no daemon answers, the hook tries again; one deadline
  of 5 s bounds its requests and
  pauses. A hook that fails denies the call, and so does a `session_id` in
  the input: the model wrote it. A Mod loaded before this rule still writes
  one; the binder reads it when no pair is there, and refuses the call when
  the two differ, an id has two sessions, or a field comes twice or in a
  wrong form. Tests: `TestBinderChecksEachWayToNameTheSession`; plugin tests
  "names the call to the daemon first", "denies a call the daemon refused to
  bind", "refuses a session_id that the model wrote", "stops at one deadline
  while the daemon stalls".
- claude.R5: A session delivers the daemon's bounded digest (up to 100
  notices and 64 KiB, originator.R5) as its own plugin turn at idle, after a
  0.5 s settle; if a turn starts during the settle it waits for idle again.
  A release poll leaves out notices already handled. Idle keeps the claims,
  transcript recovery, exact read routing versions in the ack and observed
  submitted-turn binding (peer.R4); an unknown idle peer-task submit is held
  for owner resolution (peer.R5). While a main turn runs, the Mod appends a
  short early preview through `$.session.append`, as a labelled user-role
  meta row, only at a safe point (claude.R32); a turn without one previews
  nothing. A 3 s window coalesces bursts. The preview covers only the first
  digest page (claude.R13). It says the notice will be delivered again after
  the turn and needs no action now unless the model chooses to act early. It
  holds short notice metadata, not the full digest or its recovery marker.
  It never acknowledges or confirms delivery, even if a model request
  follows, and writes no durable state or delivery report. Both paths use
  `/v1/waiters/poll` without ack: it does not mark messages delivered
  (service.R23, messages.R7), and it can settle results the originator
  already accepted (task.R62), independently of the preview. In-memory
  dedupe allows at most 20 notice ids per main turn, each once, plus one
  `and more` line; a line is at most 160 UTF-8 bytes, an append below 4 KiB.
  A refused or unknown append is not retried in that turn; idle still
  delivers, with a note of what the preview carried (claude.R111). Dedupe clears at turn end, session end and `/clear`; a reload
  can repeat a preview. Subagents neither set the main turn nor get
  previews. Compaction other than precompute holds both paths, with a
  heartbeat every 15 s. Before append or submit, after all awaits, the Mod
  checks the session id, epoch, ended id, registered id and turn and
  compaction state synchronously with the API call, the safe point included.
  A session switch writes nothing to the new id; a turn that ends before the
  preview falls back to idle delivery. Steer and interrupt messages are
  claude.R14. Tests: plugin tests "notice previews", "delivery", "a release
  poll in flight", "peer tasks"; `TestReleasePollLeavesOutHandledNotices`.
- claude.R6: The Mod treats a session whose `classic.SessionStart` has
  `source: "fork"` (`/bg`, a branch) as a fork. A fork linked to its
  parent's role asks for none (claude.R76). Otherwise, before each poll for ten
  minutes it asks for claim offers (task.R54), which covers a late release and
  a silent waiter's 90 s expiry, and submits them once as a turn naming task
  ids and states only, asking the model to claim the ones it delegated. It
  submits only in the epoch it asked in: a session end meanwhile, also one with
  a same-id resume, drops the offer. Tests: plugin tests `role binding` ("an
  offer is submitted once the fork is idle", "an offer of an ended epoch is
  not submitted: the same id resumed").
- claude.R10: Cuejack never resumes a Claude Code session. Resuming a
  background session after the supervisor's idle stop stays disabled until a
  trusted idle-stop signal and attach/resume mutual exclusion are proven.

Claude Code 2.1.291 resolves `localSettings` to the canonical repository
root: a "don't ask again" option (`allow-with-updates`, kind `allow_always`)
picked for an executor in a context worktree writes the rule into the main
checkout's `.claude/settings.local.json`, where it also applies to the owner's
sessions. The executor's cwd is the worktree; the location is Claude Code's.
Only the owner may pick such an option (service.R28).

- claude.R12: In an executor session (claude.R2) the Mod's `tool.check`
  answers each originator tool of the plugin's own server,
  `mcp__plugin_cuejack_cuejack__<tool>` by exact name for every tool
  `integrate` lists in `config.js` (`originatorTools`, with or without
  pre-approval), with `deny` "nested delegation is disabled…" (the text of
  mcp.R13, naming no command that changes the setting), after the
  engine's verdict. The call fails at once instead of asking: an ask would
  reach the orchestrator as an approval. Only the owner's
  `nestedDelegation`, read with `GET /v1/settings` over the agent socket at
  each check, passes the engine's verdict through; no socket or an unreadable
  setting refuses, as the MCP server does (mcp.R13). Any other tool, a server
  added by hand as `cuejack`, and every tool outside an executor session keep
  their verdict. Tests: `TestIntegrateClaude`; plugin tests "nested
  delegation in an executor session".

- claude.R47: Both Mod preview and idle delivery use Poll's ledger
  selection (task.R152): a repeated preview returns the same pending
  notices until they are acknowledged. Test: `TestExecutorTellGoesOnEveryRoute`.
- claude.R48: Removed (task.R152): there is no mode for Poll to apply.

- claude.R72: A digest claim moves from `submitting` to `presented`, and its
  notices are acked, only on proof that this session showed the digest: the
  turn whose prompt ends with its id started in the epoch and under the
  session id taken before the submit, the id read from the host at that
  turn's start, not a cached registration (waited for up to 2 s), or the
  transcript marker.
  A returned submit or an elapsed wait is no proof. Without proof the claims
  stay `submitting`, so a session end or identity change at any await after
  the submit cannot promote or ack them. The next round of that session
  checks the transcript: its digest marker proves it was shown and permits
  ack. That ack names a turn only from a receipt of the same session id and
  epoch; every read of the turn receipts goes through one accessor that
  returns no other session's receipt. An assigned notice without that proof is unknown and waits for owner
  resolution (peer.R5). It is never submitted again on that evidence. A
  proof is not undone by a later end: the proven ack still runs. Plugin
  tests: `peer tasks` (submit overtaken by session.end, with and without
  transcript evidence; end during the turn-binding wait; same-id end and
  resume before the submit continues; end held across the final claim
  save; an end, or an end and restart, at each await after the submit; a
  turn after an id change without session.end, and under the same id;
  transcript recovery with a turn seen in another or the same session).
- claude.R73: Ack HTTP 409 acknowledges nothing. Every claim stays pending,
  and the delivery runner yields (claude.R51), including idle and control
  delivery. Only the HTTP status selects this result, never response text.
  The load whose waiter the daemon still serves after the yield pause, or
  a later load, recovers the claims and acknowledges the notices with their
  current route versions and original turn, never submitting them again.
  Other failed acks keep the claims for retry; only a successful ack
  removes them. Plugin tests: `peer tasks` (ack 409, current route
  recovery and failed-ack retry).

## Code map

- `internal/harness/claude/plugin.go`: the pull plugin, its roster observation and the Claude Desktop client name (harness.R5).
- `internal/harness/claude/bind.go`: the call binder (the session the Mod named, live-session check; mcp.R6).
- `internal/harness/claude/hosted.go`: the hosted capability: `CLAUDE_CODE_EXECUTABLE`, the bridge's tool names (host-profiles.md).
- `internal/harness/claude/install.go`: version, marketplace files, install, remove and inspect through the claude CLI.
- `integrations/claude-code/embed.go`: embeds the plugin's fixed files; the skill comes from `integrations/skill` (claude.R15).
- `integrations/claude-code/plugin/hooks/register.js`: the Mod (JavaScript Claude Code runs; not Go).
- `integrations/claude-code/plugin/hooks/view.js`, `draw.jsx`, `types/index.d.ts`: the view's pure parts, trees and state contract (claude-code-view.md).
- `integrations/claude-code/notices/`: the companion plugin `cuejack-notices` that draws the digest rows (claude-code-notice-rows.md).
- `integrations/claude-code/plugin/hooks/logic.js`: its pure parts; `tests/mod.test.ts` and `tests/registration.test.ts` run under `claude plugin test` in `make check` (`scripts/plugin-test.sh`).
- `integrations/claude-code/plugin/hooks/config.js`: the source copy the tests load (a socket no daemon serves, answered by a mocked `$.http.fetch`); integrate writes the installed one.
