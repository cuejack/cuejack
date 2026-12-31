# Codex executor usage fixtures

Prompt results of codex-acp 2.6.0 with codex-cli 0.167.1: key names,
value types and numbers only. Source: a live probe of 2026-11-11.

- `normal.json`: recorded, case (a) turn 1.
- `no-usage.json`: recorded, case (c0), a cancel before the first call:
  `usage` and `token_count` are JSON null and there is no row.

No `fallback.json`: every recorded result with `usage` had its model
row, and the plugin declares no fallback.
