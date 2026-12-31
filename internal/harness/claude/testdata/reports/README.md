# Claude Mod usage report fixtures

Items as the Cuejack Mod forwards them in a usage report's `tokens.items`
(claude.R89): the event's name, its ids, the Mod's time of observation
and the event's `usage`, member by member. No prompt or transcript text.
Shapes: the live probe's recording Mod on Claude Code 2.1.322
(probe 1: `turn.complete` `turnId`, `agentId?`, `usage` with four counts and
`model`;
`session.compact`'s result `usage`, four counts, no model). The id
strings are not the probe's (it recorded types, not ids).

- `subagent.json`: the one subagent `turn.complete` of probe 1, its
  numbers as recorded (6 / 135 / 19 297 / 26 456).
- `compaction.json`: the `session.compact` usage of probe 1, as
  recorded (2 388 / 1 215 / 36 611 / 0). `id` is the Mod's (load id and
  counter): the event has none.
- `turn.json`: a main `turn.complete`. Probe 1 recorded only the sum of
  its five main turns (18 / 336 / 234 969 / 16 121); these numbers are
  NOT recorded, in that range.
- `turn-checked.json`: a main `turn.complete` as the Mod sends it since
  claude.R100-R102: `capture: "checked"` and `partial: "nested_calls"`,
  no `models` (a turn whose steps were not all seen). The counts are recorded
  ones (2026-11-12).
