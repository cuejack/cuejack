# Token usage reads

## Purpose

The read of the token usage record: one service operation folds this
machine's records into a total and groups for the owner's `cuejack usage`
(cli-usage.md), the originator tool `usage` (mcp-usage.md) and the
originator's task view (service.R148). A **record** is an executor turn
(task-usage.md) or an item that a session reported
(task-usage-items.md); both have one shape. The read says what it does
not know: a kind that no record reported is null, a record without
usable data is counted by state, and spend that no record holds is
listed, never 0. It names no harness mechanism (the decision log 2026-11-12).
Opt-in reference amounts are in usage-price.md; there is no rollup. The owner's read also covers the paired
machines: usage-machines.md merges each machine's answer of
this page. Days and their zone are in usage-days.md; the delegated work
that the owner's read gives beside the tokens is in usage-delegation.md. Part of the usage module (usage.md); quota windows stay there.

## Rules

- usage.R8: `Service.Usage` is the one read; the CLI, the MCP tool and the
  task view use it, with no other aggregation.
  - The owner reads every record of this machine: every turn row, a turn
    without an attempt included, and every reported item (usage.R20).
  - The originator's task view reads that task with the caller as its
    holder, in one snapshot (task.R176): a claim after the view's check
    gives the old holder none of the new holder's turns.
  - An agent reads the turns of the tasks its originator holds now
    (`COALESCE(route, originator)`): a claimed or transferred task counts
    for its new holder; a continued role keeps its tasks, since the MCP
    entry resolves the caller to its role (service.R123). Referenced and
    assigned tasks are out. The agent socket needs `originator`.
  - `since` and `until` are RFC 3339 times, a duration back from now
    (`90m`, `24h`, `7d`) or a date (usage.R36); `until` is exclusive.
    `by` is `day` (the local date of the record's time in the read's
    zone, usage-days.md), `repository`, `harness` (`provider` is its earlier
    name), `model`, `use`, `task`, `session` or, in the owner's read across
    machines, `machine`; `limit` (1 to 200) needs `by`. Other values are `invalid_argument`.
  Tests: `TestUsageScope`, `TestTurnUsageReachesTheTaskView`.
- usage.R9: The answer: `total` covers every selected record. Per kind
  (`input`, `output`, `cacheRead`, `cacheWrite`, `reasoning`, part of
  output): `tokens`, `partial`, `incomplete`, `notGiven` (usage.R21).
  Also `records`, `unknownRecords` by state (`recovered`, `not_captured`,
  `absent`, `unreadable`, `cut`, `refused`, `unattributed`,
  `scope_unknown` of usage.R60; task.R174
  gives `recovered`), `partialRecords` by what they lack (`subagents`,
  `nested_calls`), `caveats` by name and `fallbackModelRecords` (a row
  whose model the host stated). With `by`, `groups` have the same fields
  and a `key` ("" when not known). By model or use a record is in the
  group of each of its rows' values, and a record without numbers in "":
  token sums add up across groups, record counts do not. `notCounted` and
  `declared` are usage.R22; `machines` holds this machine (usage.R11,
  R23) and, in the owner's read, the paired ones (usage.R25). `since` and
  `until` are the requested range; `zone` and `days` are usage.R35 and
  R38.
  Test: `TestUsageAnswer`.
- usage.R10: Groups are ordered by reported input, output and cache
  tokens (then key), days by date; the first `limit` (default 50) are
  shown and `rest` sums the others, with `groupsCut {shown, of, reason:
  "limit", kept}` (usage.R24). Then, while what a wire sends is over 256
  KiB measured with that wire's own encoder, the shown groups are halved
  into `rest` (`reason: "size"`): the service measures the local API's
  document (one `json.Encoder` document), and the MCP tool measures its
  whole result (mcp.R95) with the same cut (`FitUsage`), on the completed
  result of its connection's era. `total` is never cut, and groups plus
  rest equal it. Day groups are then listed by date.
  Tests: `TestUsageReadBounds`, `TestUsageResultFitsTheWire`,
  `TestUsageResultFitsEachEra`, `TestUsageResultFitsTheRemoteEndpoint`.
- usage.R11: `machines` holds this machine:
  `{id, state: "answered", asOf, capturedSince, coverage, ranges}`.
  `capturedSince` is the ledger's record of when usage capture was known
  to be on (task.R177); from it on, every ended prompted turn is counted,
  with a row or as `recovered`, also when no row exists at all. `coverage`
  is `partial` when the range starts before it: there, a turn without a
  row is not known and not counted (never 0), while turns with a row are
  counted. `ranges` gives each source's effective range (`since`
  inclusive, `until` exclusive, "" open): `turn_rows` and
  `remote_delegations` the requested range, `recovered` from
  `capturedSince`; a task's read has no remote range. Tests:
  `TestUsageCoverage`, `TestUsageAnswer`, `TestViewCountedSinceMachines`.
- usage.R20: One shape for both sources. An item is a record with its
  series' session key, harness and repository, the time of its
  observation (its receipt when it states none), no task and no attempt;
  a recorded item reads as a reported turn does. Items are in the owner's
  read only: an agent's read and a task's read select by task, and an
  item has none. No token is counted on both paths, by one mechanism: an
  executor's processes carry the executor marker and publish no usage
  report (service.R165, with its residual). Apart from that, token items
  are taken only for a session with a joined registration (task.R180,
  service.R162): a report for any other session is refused whole as
  `not_registered`, stores no number and shows as a `refused` entry
  outside the counted scope (usage.R23). What an executor's own child
  threads spend stays in the turn rows' declared `notCounted`.
  Tests: `TestUsageBothSources`, `TestUsageNoDoubleCount`,
  `TestNestedExecutorUsageCountsOnce`.
- usage.R21: The one rule of a sum. `tokens` adds only the counts that
  selected records reported, and is null when none did (0 is a reported
  number); no number is invented. `partial` is true when the records hold
  an amount of that kind that `tokens` does not: a record without numbers
  (every `unknownRecords` state; an unattributed item's tokens have
  neither a model nor a use and are in no sum), a count that was
  unreadable (`incomplete` rows) or that its source never gives
  (`notGiven` rows), a record marked partial, a reported 0 under the
  caveat `zero_or_missing`, or a sum over the largest number (`overflow`:
  `tokens` is null, also after a merge into `rest`). So a sum is whole
  only when `partial` is false; coverage (usage.R11, R23) says what is
  outside the records. Tests: `TestUsageSumsAreChecked`,
  `TestUsageAnswer`, `TestUsageMergeTwoLedgers`.
- usage.R60: A turn stored `unreadable` with reason `scope_unknown`
  (harness.R64) counts in `unknownRecords` under `scope_unknown`, not
  `unreadable`: its adapter reported tokens whose scope is not known, so
  they are in no sum and each kind of the sum is `partial`. A read says
  how many turns that is; it never shows their tokens or a 0. Test:
  `TestGenericUsageScopeUnknown`.
- usage.R22: What was not counted comes from the declarations stored with
  the selected records (task.R192), never from a plugin at read time.
  `notCounted` lists `{source, harness, records}`: each stored name with
  the harness label of the records that name it and their number, then
  `running_turns` with the number of the scope's turns that run now
  (task.R259; `harness` is the context's provider): their usage comes
  with their turn end, so a later read counts them; then
  `remote_delegations` with the `count` of the scope's committed
  delegations to paired machines in the range (task.R175; in the owner's
  read by machine, and only for a machine without an answer, usage.R27). `declared`
  sums the rest: `records` with a stored declaration, `notRecorded`
  without (a row from before the declarations, a turn without a row: what
  they do not count is unknown), `asObserved` (observations, each counted
  once: not proved complete, not a lower bound), and `includes` and
  `modelUnknown` by name. Only names are given, never a plugin's sentence.
  Tests: `TestUsageStoredDeclaration`, `TestEveryTurnOfATaskCounts`.
- usage.R104: A task's `usage` (service.R148) is priced as the `usage`
  tool is (usage-price.md): `total.amount` is the reference USD at list
  price from the same price snapshot and the models the records carry,
  and `machines[0].prices` names that table. An unpriced record is
  counted in `unpricedRecords`, never priced 0. The amount covers the
  records only: with `notCounted` not empty it is a floor (usage.R32
  keeps the two apart; the CLI text says it, cli.R137).
  Test: `TestEveryTurnOfATaskCounts`.
- usage.R23: The reported items as a source of the machine, in the
  owner's read: `itemsSince` is the first recorded observation of any
  series ("" when none), and `ranges` has `session_items` from it. `loss`
  lists the evidence the ledger has, each `{evidence, scope, reason?,
  count?, series?, since?}`, in two classes (partial only for gaps in the counted scope):
  - `scope: "counted"`, a gap in what the machine counts: `cut`,
    `unkeyed` (task.R182), `lost` (series with the loss state),
    `lost_any` (task.R183), and `refused` reports whose reason does not
    prove another scope (the 16 largest, then `other`; task.R184). Such
    evidence has no time: the ledger cannot say when the observations
    were lost. So it is never filtered by the range and makes `coverage`
    `partial` for every range, for good; the ledger has no acknowledge.
  - `scope: "outside"`: `refused` reports of sessions that this source
    does not count, by reason (service.R164). They are listed and change
    no coverage and no total: a ledger that holds only these reads
    `complete`.
  `coverage` is `partial` also when no item exists or when the range
  starts before `itemsSince`. A refused item of a joined series
  (`stale_load`) is a record of its own time (`unknownRecords.refused`,
  usage.R21), not machine evidence.
  Tests: `TestUsageItemsCoverage`, `TestUsageOutsideRefusalsKeepCoverage`.
- usage.R73: A `refused` entry of scope `outside` has one entry per
  reason and plugin, with `harness` the plugin that the refused reports
  named (task.R184; absent when none is known, as for every count from
  before the plugin was recorded). A gap of the counted scope stays one
  entry per reason, its plugins summed. The outside entries are bounded:
  two reasons, and a plugin is one of the daemon's plugins. The known
  source of `not_registered` reports: background requests of the Codex app, in
  no session that Cuejack manages; they are not counted, by decision (usage is
  best effort, 2026-11-17). Tests: `TestUsageItemsCoverage`,
  `TestUsageOutsideRefusalsKeepCoverage`, `TestSpoolRefusalsByHarness`.
- usage.R24: A cut says what stayed: `kept` is `newest` for days (the
  newest days are shown, the older ones are in `rest`; `from` names the
  first known day, usage.R38) and `largest` for every other group. Only groups are cut; the other members are bounded
  by their vocabularies (a declaration has at most 16 names a list).
  Tests: `TestUsageDayCutKeepsNewest`,
  `TestUsageResultFitsWithEveryMember`, `TestUsageDaySeriesBounds`,
  `TestViewCutAndLackingDays`.

## Code map

`internal/service/usage_reads.go`: `Usage`, `localUsage` (this machine's
read, every group), `tokenUsage` (it, bounded), the fold (`UsageSum.add`),
`usageDeclared`, `usageMachine`, `usageLoss`, `boundGroups`, `FitUsage`
and the time parse; `taskUsage` serves the task view in `tasks.go`. The
ledger read is `internal/task/usage_reads.go` (task.R173-R177,
R193-R194). The route is `GET /v1/usage` in `internal/local/api.go` with
`Client.Usage` in `calls.go`.
