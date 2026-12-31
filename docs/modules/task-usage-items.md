# Task usage items

## Purpose

The ledger's record of the token usage that sessions report themselves, beside
the executor turns of task-usage.md. Part of `internal/task`. A series is one
native session's
observations; an item is one observation with its key; rows are deltas
and are never rewritten. The usage read of both sources is task.R193 and
R194 (task-usage.md); each item names its stored declaration (task.R192).

## Rules

- task.R178: The tables of usage items: `usage_loads` `(session, waiter)`;
  `usage_series` (key `session`: the harness, the role, the repository of
  the session's current roster entry, the integration, harness version and
  projection last reported, the first and last observation of a recorded
  item, `cut`, `unkeyed`, `lost_at`); `usage_items` (a receive sequence,
  `(session, key)` unique, the state and reason, agent, turn, observed and
  received times, the load, the origin `call` or `spool`, decoder, source,
  partial, caveat); `usage_item_tokens` (key `(item, model, use)`, the
  CHECKs of `usage_tokens`); `usage_spool_counts`, `usage_spool_seen` and
  `usage_lost` (task.R183, R184). No column holds a raw payload, a prompt
  or a transcript: an item stores its identity, bounded metadata and model
  names. A named string slot of a projection can still carry up to 128
  bytes of a harness's text; it is untrusted display data. Tests:
  `TestSchemaConstraints`, `TestUsageItemResults`.
- task.R179: Both registration paths of a session's waiter,
  `RegisterSessionWaiter` and `LinkWaiter`, write the native
  `(session, waiter)` pair to `usage_loads` in their own transaction; a
  session keeps its newest 8 loads by registration order (a sequence; a load
  that registers again gets the next one), never by the time written. The
  history is for usage only: it gives no authority to any other call.
  Tests: `TestUsageSeriesIdentity`,
  `TestUsageLoadsKeepTheNewestByRegistration`.
- task.R180: `RecordUsageItems` is the one operation that records a
  report, in one transaction, in this order:
  1. A spool file whose name the ledger settled before (task.R184) is a
     repeat as a whole; an item whose `(session, key)` is stored returns
     its stored state and reason as `repeat`, before any check refuses
     it. A later item of the same report with an earlier one's key is a
     repeat too.
  2. The report goes under the role the session's binding (task.R136)
     serves; a report states none.
  3. The session has a joined registration, by the ledger's own records
     (`usageSession`): a waiter, a roster entry of a session or a
     binding to a role; else `not_registered`. A delivery address alone
     is not one. Then, with a waiter, the pair is in `usage_loads`; else
     the items are stored as `refused` with `stale_load`, under the
     session's series. Without a waiter the session is not retired, else
     `retired`.
  4. The series row (made once), and each new item with its token rows.
  A refusal at step 2 or 3, other than `stale_load`, stores nothing for a
  call and adds no `cut` or `unkeyed`. This fences reports against
  accidents, not against a same-user process (usage.R12).
  With `Hold` (a young spool file, usage.R19), a report that step 3
  would refuse as `not_registered` or `stale_load` writes nothing and
  answers `Held`; steps 1 and 2 come first, so a repeat is never held.
  Tests: `TestUsageSeriesIdentity`, `TestUsageItemResults`,
  `TestUsageHold`, `TestUsageJoinedRegistration`,
  `TestNestedExecutorUsageCountsOnce`.
- task.R181: An item's state: `recorded` (its record passes
  `harness.TurnUsage.Check`; its token rows are stored), `unreadable` (the
  check's reason, no token rows), `unattributed` (tokens with neither a
  model nor a use: its rows are kept with an empty model and use, as a
  remainder that is never attributed) or `refused` (`stale_load`). Only a
  recorded item with an observed time moves the series' first and last
  observation; before the first, the series counts nothing (not 0).
  Test: `TestUsageItemResults`.
- task.R182: A series is `(harness, session)`: the native session the
  items were captured in, never the session that serves the role now. A
  continuation's items go to its own series under the role; a parent's
  queued items enter the parent's series through its load. A report's
  `cut` and `unkeyed` counts have no identity: a retried call counts them
  again; a spool file counts them once (task.R184). They are never token
  numbers. Tests: `TestUsageSeriesIdentity`, `TestSpoolFlagOutcomes`,
  `TestSpoolLossSticky`, `TestUsageHold`.
- task.R183: `RecordUsageLoss` sets the loss state a spool flag claims:
  for a joined session (the check of task.R180, step 3), its series' `lost_at` (the
  series is made when absent, without a first observation); for `""`
  (lost-any) the one `usage_lost` row. The state is set once, sticky and
  not scoped in time: a later item, flag or call never clears or moves
  it. A flag for a session without a record is refused
  (`not_registered`), counted once per flag name, and makes no series.
  Tests: `TestUsageLossAndSpoolCounts`, `TestSpoolCrashCommitted`,
  `TestUsageHold`.
- task.R184: The drain's ledger-wide record: `usage_spool_counts` counts
  by reason and plugin the spool entries refused (`CountUsageSpool`, once
  per name; the plugin is the one the entry's session names, '' when no
  plugin is known: a body that is not a report, a session of no
  reporting plugin, a drain removal), and `usage_spool_seen` keeps the
  newest 4096 settled spool names by settlement order (a sequence) (a
  report's or a refused entry's own name, or `other-<digest>` of a bad
  one), written in the same transaction as the entry's result and before
  its removal, so an entry found again after its commit (a crash, a
  removal that failed) changes nothing. A name pushed out of that window
  and found again would count again: it needs 4096 later settled files
  while it stays. Tests: `TestUsageLossAndSpoolCounts`,
  `TestSpoolRefusalsByHarness`, `TestTokensReportRecorded`,
  `TestSpoolSeenKeepsTheNewestBySettlement`.
- task.R190: The `partial` vocabulary of `usage_items` and `usage_turns` has
  `nested_calls` too (harness.R55), so the ledger stores every record that
  `TurnUsage.Check` passes. A recorded item keeps its `partial` and
  `source` as the decoder gave them. Tests: `TestUsageItemNestedCalls`,
  `TestSchemaConstraints`.

## Code map

`internal/task/usage_items.go`: `RecordUsageItems`,
`RecordUsageLoss`, `CountUsageSpool`, `recordLoad` (called from
`roles.go`) and the reads `UsageSeriesOf`, `UsageSpoolState`,
`UsageLoads`. `UsageSeriesOf` reads every row of one series, for tests
and diagnostics; the usage read streams by range (task.R193).
