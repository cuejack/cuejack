# Claude executor usage fixtures

Prompt results of claude-agent-acp 0.105.0: key names, value types and
numbers only. Source: a live probe of 2026-11-11.

- `normal.json`: recorded, case (a) turn 2. `usage` is 17099 and the
  model row 18286: the row also holds a title side call. The two are
  never added.
- `no-usage.json`: recorded, case (c0), a cancel before the first call.
- `fallback.json`: NOT recorded. The probe saw no result with `usage`
  and no model row (a running cancel had both). The adapter's source has
  that path (`dist/v1/acp-agent.js`, `settleCancelledTurn`); the file has
  that path's keys with the numbers of case (a) turn 1.

The probe recorded the key paths; the member lists of `token_count` are
the adapter source's (`dist/session-usage.js`, `quotaTokenCount`). Cases
with totals only (a subagent, a model switch, a running cancel) have no
file: their per-kind numbers were not recorded.
