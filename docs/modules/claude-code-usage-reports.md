# Claude Code usage reports

## Purpose

The token usage a joined Claude Code session reports itself: the Claude
plugin's implementation of harness.R50-R54, and the Mod's side, which captures
each turn, subagent turn and compaction and hands each one to the hook
command. The Mod is not a sender: the command writes a spool file and
the daemon's drain is the only sender (decision "2026-11-12 — A joined session hands its token items to the spool; the Mod is not a sender").
The facts are from the live probes and from Claude Code's Mod API types
(2.1.322: `ModelUsage`, `TurnUsage`,
`SessionCompacted`, `$.process.run`). `cuejack usage` reads these items
beside the executor turns (usage.R20), with the declaration of
claude.R89 stored by value (task.R192).
The hand-over to the hook command, the handler's reading, the drain and
compatibility (claude.R92-R97) are in claude-code-usage-handover.md.

## Rules

- claude.R89: The Claude plugin is a `UsageReporter` and a `UsageHook`
  (harness.R50) of kind `Pull`: its spool reports carry the load that
  captured them. Projection
  `claude-mod.1`: `event`, `turnId`, `agentId`, `id`, `at`, `usage.model`,
  `models.*.model`, `partial`, `capture` (strings) and the four counts at `usage.*` and
  `models.*.*` (`input_tokens`, `output_tokens`,
  `cache_read_input_tokens`, `cache_creation_input_tokens`). Declared:
  four kinds (reasoning not given: thinking is inside `output_tokens`,
  with no count of its own); per model (a row with a model holds that
  model's requests only); `side_calls` not counted: the session title
  and the prompt suggestion after each main turn are in no item, and
  `nested_calls` not counted (claude.R101); `asObserved`: a compaction's key
  is the load's, so two loads count one compaction twice;
  `modelUnknown` (harness.R53) for `turn`, `subagent` and `compaction`.
  Automatic compaction goes through the same hook (`trigger: auto`) but was
  not probed. Tests: `TestReportDeclares`, `TestReportModelUnknown`.
- claude.R90: `DecodeUsageReport` maps the Mod's fields.
  - Identity: a `turn.complete` item's key is `t:<turnId>`, with
    `@<agentId>` for a subagent's turn (its turns are its own items,
    never in the main turn); a `session.compact` item's key is
    `c:<id>`, the id the Mod made (the event has none). Any other event,
    or no id, is no identity: not stored.
  - Use: `turn`, `subagent` (an `agentId` on a turn) or `compaction`.
    Never `follow_up`: no trusted discriminator exists (a follow-up turn
    is a `turn`).
  - Model. A turn's `usage` holds its requests' counts summed and names
    only the last request's model (engine types, `TurnUsage`), so the
    turn's counts are never stored under that model. A turn has rows by
    model only from `models`, the Mod's sums of its `turn.step` results
    (each one request's counts and the model that answered it), sent
    when the Mod saw every step (claude.R100); which counts the item
    holds, and `source`, are claude.R102. Otherwise the turn is one row
    of its use with the model unknown. A compaction names no model: one
    row, model unknown. `partial` is claude.R101.
  - Counts: `input_tokens` is the uncached input, so it is the neutral
    input as it is; the cache counts are reads and writes. Every count
    went through a JavaScript number (the engine's and the Mod's), exact
    only up to 2^53 - 1: a larger one may have been rounded before the
    Mod saw it. So a count that is missing, negative, a fraction or over
    2^53 - 1 is unreadable, never 0, and the other kinds stay as they
    are; the path, not int64, sets the bound. Claude Code reads a count
    the response left out as 0: an item with a reported 0 has the caveat
    `zero_or_missing`.
  - `at` is the Mod's clock at the observation; an unreadable one is zero.
  The conformance table runs on fixtures of the probe's shapes without
  `models` (each one row) with `Depends` written from the fields' meanings
  (each count one kind; no kind is computed from another), both in the
  oracle `testdata/conformance.json` (harness.R86); the per-model
  split has its own test, since a missing per-model count leaves the turn
  one row and no kind unreported. Tests: `TestCapabilityConformance`,
  `TestClaudeItems`, `TestClaudeTurnModels`, `TestReportCountBounds`,
  `TestLastModelIsNotWholeTurnModel`,
  `TestUnsafeJSIntegerIsUnreadable`.
- claude.R91: Capture. In a session that is not an executor (claude.R2)
  and has a socket:
  - Ownership: an observation belongs to the session its work started
    in. At each `turn.start` (main or subagent) the Mod notes the turn
    with the session read then; a `turn.complete` goes to that session.
    The newest 256 open turns keep their per-model sums; older ones keep
    their session only (their end is sent without `models`), up to 4096
    open turns, the oldest out first. A subagent's compaction goes to the
    session of that agent's open turn; the main loop's to the session read
    before it runs.
  - Loss. An observation with no known session (its start was not seen
    by this load, its open turn was pushed out, or a session end came
    during the read) is put in no series: the Mod hands over a loss with
    no session (claude.R94). An item that cannot be built is a cut of its
    session.
  - `turn.step`: the steps must come in order, each with a result
    (claude.R100); a nested call marks the turn (claude.R101). Each
    result's `usage` adds to its turn's sums by the model that answered,
    in exact integers: a count or a sum outside the
    safe-integer range, a missing count, a model name that is not a short
    string, a fifth model or a step that fails leaves the turn without
    sums. A step with no usage adds nothing. The result is unchanged.
  - `turn.complete` hands over one item for each turn with `usage`, with
    its sums as `models` when it has them, before anything else, and
    returns `next(e)`'s result unchanged (a changed text is shown to the
    user; probe "capture": no added tokens). A turn without `usage`
    (nothing counted) gives no item. The `session.compact` hook hands over
    one item from its result's `usage`, of any trigger: a precompute runs the
    summarizer, and the compaction that reuses its summary has no usage;
    a hook's or a reused summary's result has none and gives no item. The
    result is returned unchanged.
  - An item holds the event's ids, the time, the counts, a turn's model
    and its sums only: no prompt or answer text. A count goes as the
    engine gave it; the only arithmetic is the sums, exact as above.
  Tests (plugin): `an item forwards the event fields only…`, `a turn's
  steps give exact per-model sums…`, `a turn's requests give its
  per-model sums…`, `an item goes under the session its work started
  in…`, `a turn pushed out of the newest 256 keeps its session…`.

## Not verified

No live run of this hand-over with the Claude handler (the spike used
the Codex handler and scripts). Automatic compaction; a compaction in a
subagent (`agentId` on `session.compact`); a precompute's result usage;
a Mod unload during a run; the desktop and IDE surfaces. The steps
against `turn.complete` and the advisor: claude-code-usage-steps.md.

## Code map

`internal/harness/claude/usage_reports.go`: projection, declaration and
decoder; `usage_hook.go`: the handler's reading; fixtures in
`internal/harness/claude/testdata/reports/`. `install.go`: the
`usageHook` line of config.js.
`integrations/claude-code/plugin/hooks/logic.js`: the items, the open
turns and their sums. `hooks/register.js`: the hooks and the hand-over.
Tests: `internal/harness/claude/usage_reports_test.go`,
`usage_hook_test.go`, `internal/cli/usagehook_test.go`,
`integrations/claude-code/plugin/tests/tokens.test.ts`.
