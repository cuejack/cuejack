# agy executor usage fixtures

Prompt results of agy 1.5.12 ("Antigravity ACP Server"): key names and
numbers only. Source: a live probe of 2026-11-19.

- `normal.json`: a turn of that probe (`gemini-3.8-flash`, effort low). The
  `usage` member is as recorded: its six keys and their numbers.
  `stopReason` is the turn's; the probe did not record other members of the
  result, so they are not here.
- `no-usage.json`: **not recorded.** The probe had no turn without `usage`. It is
  the smallest result without one (a cancel before the first model call),
  for the conformance case that keeps nothing.

No `fallback.json`: agy's `usage` names no model, so every turn is read
under the model at the turn's end; `normal.json` is that case.
