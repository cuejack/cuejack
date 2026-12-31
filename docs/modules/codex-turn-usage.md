# Codex turn usage

## Purpose

Where codex-acp's prompt result holds the tokens of an executor turn: the
Codex plugin's implementation of harness.R48 and R49. Facts are from the
live probe of 2.6.0 with codex-cli 0.167.1.

## Rules

- codex.R85: Shape `codex-acp.1`. for the adapter named
  `@agentclientprotocol/codex-acp` (any version; harness.R48). `_meta.quota.model_usage` has one row,
  for the turn's model: `model` and `token_count` with `inputTokens`,
  `outputTokens`, `cachedInputTokens`, `cacheWriteInputTokens` and
  `reasoningOutputTokens`. Input is without the cache counts (input,
  cached and output add up to the total); reasoning is part of output.
  The first turn after a load or resume is a turn's increment as any
  other. Declared: five kinds, per-model rows, nothing included
  beyond the root thread, no
  fallback (`usage` holds the same counts as the row), and
  `child_threads` not counted: the counts are the root thread's, and a
  child thread's tokens reach no frame. Tests:
  `TestCapabilityConformance` (H13, oracle `testdata/conformance.json`),
  `TestUsageDeclaration`.
- codex.R86: When Codex reported no usage (an early cancel) the adapter
  sends `usage` and `token_count` as JSON null and no row. Nothing is
  kept, so the turn is `absent`, never a row of zeros. A reported 0 has
  no caveat. `usage_update.used` is context fill and is not stored.
  Test: `TestUsageNullKeepsNothing`.

## Code map

`internal/harness/codex/turn_usage.go`: the shape table and the three
methods. Fixtures: `internal/harness/codex/testdata/usage/`.
