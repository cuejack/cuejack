# Claude Code usage: a turn's steps and nested calls

## Purpose

Which counts a joined Claude Code session's turn item holds, and what it
says it does not hold. It is split from claude-code-usage-reports.md
(claude.R89-R97), which keeps the projection, the capture and the
hand-over. The facts are from the live run of 2026-11-12 and from
the code of Claude Code 2.1.322 that runs the Mod's `turn.step` hook.
Decisions "2026-11-12" on usage: never overcount; say what is not
counted.

## Rules

- claude.R100: The Mod sees every step of a turn (capture). For each
  open turn (claude.R91) the Mod keeps the index it expects next
  (starting at 0) and whether a step is open. At each `turn.step` of
  the turn it marks the step open. If the step's `index` is not the
  expected one (a gap, an index seen before, a first step it did not
  see), or a step is still open, the turn loses its sums. A result
  closes the step and advances the expected index. A step that throws or
  ends without a result leaves the step open. The turn's `models` go with
  its item only when the Mod saw its `turn.start`, every step gave a
  result, and the indices were 0..n-1 with no gap and no repeat. Facts
  observed in 2.1.322, not guaranteed: the index comes from a per-turn
  counter that advances once for each model call; the hook runs once for
  each call; the result's `usage` is that of the last message the call
  kept (a streaming fallback or a server fallback drops the earlier
  messages). So a step is not revised, and the same index twice means
  something that the Mod cannot place: the turn falls back to
  turn.complete's counts (claude.R102), never both. Tests (plugin):
  `claude.R100 the sums stand for the turn only when…`, `claude.R100
  claude.R101 the recorded shapes of 2026-11-12…`. Tests:
  `TestClaudeHookDrains`, `TestOldModRepeatNeverOvercounts`.
- claude.R101: Nested calls. The API runs some server tools inside a
  request with a model of their own and reports that model's usage
  only in `usage.iterations[]`. No typed Mod field has those counts, so
  no item holds them (the advisor's can be a large part). The step result's
  `serverToolUses` names each server tool use. When one is named `advisor`
  (the one such tool that was seen; web search was not seen to bring another
  model's tokens), the Mod marks the turn. The item of that turn, also a
  subagent's turn, has `partial: "nested_calls"`, and the decoder sets the
  item's `partial` to `nested_calls` (harness.R55). The Mod keeps only the
  mark: no id, input or count of the uses. A turn pushed out of the newest 256
  keeps its mark. A step that the Mod did not see (a gap, a throw) can hold a
  nested call that leaves no mark. The declaration names the class
  `nested_calls` in NotCounted, and `integrate status` says it. Tests: plugin
  tests `claude.R101 a step that names a nested call…`, the recorded shapes
  above; `TestClaudeNestedCalls`, `TestHookReadsAnAllowlist`,
  `TestReportDeclares`, `TestClaudeHookDrains`.
- claude.R102: The turn's counts (decoder). Every turn item of a Mod
  with claude.R100 has `capture: "checked"`: the Mod's statement, typed
  at the item's boundary, that it sends `models` only after those
  checks. The projection id cannot say it (the hook command sets it, not
  the Mod), nor can the harness version (one Claude Code runs both Mods).
  When the item has `models` that are usable rows (1 to 4 distinct model
  names of at most 128 bytes, one of them the turn's last model, every
  count reported, each kind's sum within int64): if their sums equal
  turn.complete's kind by kind, the rows are the sums by model; if they
  differ and the item has `capture: "checked"`, the rows are the sums by
  model and turn.complete's counts are not used. Else (no usable sums,
  or sums that differ in an item without the statement: an older Mod
  noted every result with no index check, so one response seen twice
  counts twice) the turn is one row of turn.complete's counts with the
  model unknown. The hook keeps `capture` on a turn only with the value
  `checked`. `source` records which counts the item holds, for these
  items:
  - `usage`: the item holds turn.complete's counts (split by the steps
    when their sums equal them kind by kind, or one row with the model
    unknown).
  - `model_usage`: the item holds the steps' sums, which differ from
    turn.complete's in one kind at least.
  A later acceptance counts the turns where the two differ by
  `source`. The steps can be larger than turn.complete (a step before an
  automatic mid-turn compaction; the harness's own ledger equals the steps).
  Accepted unknowns: whether a retried or restarted response can report a step
  twice (not reachable in the probe; claude.R100's observed facts say no);
  steps smaller than turn.complete (never seen; the steps are used and
  `source` marks it); the last step cannot be proved to be the last, since
  turn.complete closes the turn. Tests: `TestClaudeStepsRule`,
  `TestClaudeTurnModels`, `TestOldModRepeatNeverOvercounts` (an item made by
  the base commit's logic.js), `TestHookReadsAnAllowlist`,
  `TestCapabilityConformance` (`turn-checked.json`), `TestClaudeHookDrains`.

## Code map

`integrations/claude-code/plugin/hooks/logic.js`: `stepStarted`,
`noteStep`, `modelsOf`, `turnItem`. `hooks/register.js`: the
`turn.step` hook. `internal/harness/claude/usage_reports.go`:
`stepSums`, the `partial` path. `usage_hook.go`: the `partial`
allowlist. Tests: `integrations/claude-code/plugin/tests/tokens.test.ts`,
`internal/harness/claude/usage_reports_test.go`, `usage_hook_test.go`,
`internal/cli/usagehook_test.go`.
