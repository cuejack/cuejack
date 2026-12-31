# Claude Code turn usage

## Purpose

Where claude-agent-acp's prompt result holds the tokens of an executor
turn: the Claude plugin's implementation of harness.R48 and R49. Facts
are from the live probe of 0.105.0; what the probe did not
reach is from the adapter's source and says so. 0.106.0 keeps that
source (`dist/session-usage.js` unchanged; its `dist/v1/acp-agent.js`
changes touch no usage path) and its live turns gave `reported` rows. 0.107.0
changes in `dist/session-usage.js` only the context window it assumes (1M, was
200K) and drops the window guess from model names; the prompt result's
`usage` and `_meta.quota` paths are unchanged.

## Rules

- claude.R86: Shape `claude-agent-acp.1`. for the adapter named
  `@agentclientprotocol/claude-agent-acp` (any version; harness.R48). `_meta.quota.model_usage` lists
  one row per model with the turn's increment: `model` and `token_count`
  with `inputTokens`, `outputTokens`, `cachedInputTokens` (cache reads)
  and `cachedWriteTokens`. `reasoningOutputTokens` is 0 always, so
  reasoning is declared not given and is not kept. The rows hold the
  subagent calls that ended before the result and side calls (a title),
  so their sum can pass `usage` (the main loop only, no model): that is
  expected, and the two are never added. A turn cancelled while it ran
  has both; a model switch gives the turn's model, or two rows.
  Declared: four kinds, per-model rows, `includes` `subagents` and
  `side_calls`, a fallback, and `after_turn` not counted. Every row's use
  is `turn`. Tests: `TestCapabilityConformance` (H13, oracle
  `testdata/conformance.json`), `TestUsageDeclaration`.
- claude.R87: What the rows do not say alone.
  - A result with `usage` and no model row is read from `usage`, as the
    main loop only (`partial` `subagents`), under the model the host
    stated, or `unknown`. The probe saw no such result; the adapter's
    source has one cancel path that sends it. The 0.106.0 acceptance
    saw it once: a cancel during the first answer of a new session, all
    four counters 0, so `zero_or_missing` (the turn's real spend is not
    in the row).
  - Source only: the first result after a load or resume has main-loop
    rows, so `partial` is `subagents` (in the probe its row equalled
    `usage`; no subagent ran). A counter the adapter did not get is sent
    as 0: a turn with a reported 0 has the caveat `zero_or_missing`.
  - A cancel before the first call, or of a queued prompt, has no `usage`
    key: the turn is `absent`.
  - Not counted, and never 0: a follow-up turn the harness starts by
    itself has no prompt result, so no turn end and no row, and the next
    result does not carry it; the same holds for a subagent call that
    ends after the result. `usage_update.used` is context fill, not
    spend, and is not stored.
  Tests: `TestFallbackModel`, `TestPartialAfterStart`.

- claude.R117: The tier. claude-agent-acp (since 0.100.0,
  `src/auth-status.ts`) pushes `_auth/status_update` with `{authStatus}`
  at initialize, at each new session, after a sign-in or out and when a
  prompt starts, only when it changed. The plugin's tier
  (harness.R109) is `authStatus.account.plan` (Claude Code's
  `subscriptionType`, such as "max") when `kind` is `account`; another
  kind (an API key, a gateway, an external cloud, signed out) names no
  tier; a notice that does not decode is not the notice. Only `kind` and
  `account.plan` are decoded, never the email, organization, label or
  detail; the tier is one printable line of at most 40 runes. Test:
  `TestTierFromAccountNotice`.

## Measured size of `after_turn`

The usage audit of 2026-11-17
  found that the declared `after_turn` spend can be a large part of a
session's tokens. Most of it is model calls that the engine makes with no ACP
prompt open, after a background command or agent ends; a task can end by a
`report` in such a window, so `--by task` misses it too. No ACP event reports
these tokens (`usage_update` holds only context fill). A reconciliation read
of the transcript at idle or close was considered and not built: usage is best
effort (the decision log, 2026-11-17). The recorded turns themselves were exact.

## Code map

`internal/harness/claude/turn_usage.go`: the shape table and the three
methods. Fixtures: `internal/harness/claude/testdata/usage/`.
`internal/harness/claude/tier.go`: the account notice's tier
(claude.R117).
