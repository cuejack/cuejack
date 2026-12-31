# Claude Code usage reports: the hand-over

## Purpose

How the Mod hands each usage observation to the hook command, how the
handler reads it into the spool, and how the drain records it. Part of
the Claude Code plugin module; its purpose, other rules and code map are
in claude-code.md. Capture and decoding are in claude-code-usage-reports.md.

## Rules

- claude.R92: removed 2026-11-12 (decision "2026-11-12 — A joined session hands its token items to the spool; the Mod is not a sender"): the Mod's queue,
  senders and answer classification. See claude.R94.
- claude.R93: removed 2026-11-12 (the same decision): the HTTP sender's
  series and compatibility text. A `/clear` and a fork still give a new
  session id, so a new series (claude.R91's ownership); compatibility is
  claude.R97.
- claude.R94: The hand-over. For each observation of claude.R91 the Mod
  awaits one `$.process.run(argv, { stdin, timeoutMs: 3000 })` inside
  the capturing hook: no shell, the argument vector `usageHook` of
  config.js (`<cuejack> --state-dir <dir> __usage-hook --client claude`,
  always written by `integrate claude`; the child gets no Cuejack
  variable, so the state directory is named), and one JSON document on
  stdin: `{waiter, session, harnessVersion, configDir, item}`, or
  `{waiter, session, harnessVersion, configDir, loss: "cut"}`, or
  `{loss: "any"}`. `session` is the native id of the owning session,
  `waiter` this load's, `configDir` config.js's (the account of the
  turns, limits.R12). The Mod
  keeps no queue, tries nothing again and holds no state for sending:
  no roles, no registration knowledge, no loss count, no answer. A run
  that cannot start, passes its time or ends with an error writes one
  debug line (its class only, claude.R84) and changes nothing else. The
  hook's result is unchanged and the answer is not delayed (spike: about
  20 ms a run; the answer is on screen while the hook waits). Awaiting
  the run puts the item on disk before the hook returns, so a normal
  exit after a turn keeps it; an exit while the run is in progress loses
  that item (absent, never partial). An executor session hands over
  nothing. Tests (plugin): `a
  turn, a subagent's turn and a compaction each await one run…`, `the
  hook waits for the run…`, `a run that fails changes nothing else…`,
  `an executor session hands over nothing`. Test:
  `TestConfigNamesTheUsageHook`.
- claude.R95: The handler's reading (`ReadUsageHook`, for cli.R96 and
  cli.R97). It reads an allowlist: of the document `waiter`, `session`,
  `harnessVersion`, `configDir` (kept as the report's home only when a
  clean absolute path of at most 1024 bytes), `loss` and `item`; of the item the projection's
  fields only, from which it builds the published item again, so
  nothing else of stdin reaches the spool. A count that is not a JSON
  number and a model name over 128 bytes are left out (the decoder then
  reads unreadable or unknown); per-model sums are kept for a turn only,
  four at most. Outcomes: an empty stdin is nothing. A document that
  cannot be read, one over 64 KiB, `loss: "any"`, or one without a
  session and a waiter of 1 to 128 printable bytes is a loss with no
  session (`LostAny`). `loss: "cut"`, an item that cannot be read or has
  no identity (the event's id, 1 to 128 bytes), or one over 1 KiB as the
  wire encodes it is a cut of its session; sums that take an item over
  1 KiB are left out first (the turn is then one row with the model
  unknown, not a cut). Else the report is the item with its session
  `claude:<session>`, the waiter and the harness version. Tests:
  `TestHookItemsPassTheTable`, `TestHookReadsAnAllowlist`,
  `TestHookLossesAndBounds`.
- claude.R96: The path end to end: the handler publishes one spool
  entry; the drain records it through this plugin in `claude:<sid>`
  under the load that captured it (the `(session, waiter)` pair of
  `usage_loads`, task.R180). A turn whose sums split it exactly has a
  row per model; one without has one row, model unknown; a subagent's
  turn and a compaction have their use. A report of a load that has not
  registered yet waits in the spool (usage.R19) and is recorded after
  the registration; the same turn handed over twice is a repeat (its
  key is the turn, not the run); a cut is counted in the series; a loss
  with no session sets the ledger's loss state through the flag
  `lost-any`. Test: `TestClaudeHookDrains`.
- claude.R97: Compatibility and status. An older cuejack that is asked
  for `--client claude` does nothing and exits 0 (cli.R97), and an older
  plugin's Mod has no `usageHook`: both give no token data, with no
  error in the session. `integrate status` says it in the "token data"
  fact: no plugin, a loaded plugin with no usage hook command, a loaded
  plugin that is not this binary's current payload (its command may be
  an older cuejack), or the hand-over in place. Tests:
  `TestConfigNamesTheUsageHook`, `TestClaudeTokenStatus`.

## Code map

- `internal/harness/claude/usage_hook.go`: the handler's reading.
- `internal/harness/claude/install.go`: the `usageHook` line of config.js.
- `integrations/claude-code/plugin/hooks/register.js`: the hooks and the hand-over.
