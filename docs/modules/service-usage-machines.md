# Service: usage calls to paired machines

## Purpose

How the owner's usage read reaches the paired machines (usage-machines.md
has the merged answer; federation-usage.md the route): who may fan out,
the time bound, and how an answer is read. Part of the service module
(service.md). The delegated work's query and admission (service.R191-R193)
are in service-usage-delegation.md.

## Rules

- service.R166: Only the owner's read asks other machines. The right
  comes from the socket, never from a request field: an
  agent's read (the originator tool, the agent socket) and a task's read
  are of this machine, in the shape they had (one `remote_delegations`
  entry with a count, no `machine` on a group, no `coverage` and no
  `name`), and an agent's `machines`, `by: machine` or `machine` is
  `invalid_argument`. The read
  calls only the machines of this machine's active pairings, over the
  federation link; it makes no other request.
  Tests: `TestUsageOwnerNamesMachines`, `TestFederationUsageBoundedWait`,
  `TestAgentUsageKeepsItsShape`.
- service.R167: Bounded waits. The paired machines are asked at once, each
  in its own call (health for the runtime id, then usage), while this
  machine reads its own ledger. The read waits for them at most 8 s
  (`remoteWait`, the bound of one call to another machine) from its
  start: a machine with no answer then is `slow`, whatever its call does
  later, and an answer that came is used. So the read answers within 8 s
  plus this machine's own read, and one machine never holds another's
  answer. Each active pairing is asked (one for one machine id,
  federation.R6), never this machine's id; a pairing without the view scope is `refused`
  with no call; at most 16 machines are asked, the others are
  `not_asked`. A failed call records the pairing's last error as every
  call does (federation.R14).
  Tests: `TestFederationUsageBoundedWait`, `TestFederationUsageNeedsView`,
  `TestUsageAsksAtMost16MachinesAtOnce`, `TestUsagePeersAreActivePairings`.
- service.R168: An answer is read whole or not at all, at one boundary
  (`readPeerUsage`): exactly one JSON document of shape
  `federation.UsageShape` that is what this build's encoder writes for
  what it read (`decodeExact`: no member twice, decode strictly, encode again, compare the
  two documents). So no member is unknown, and no member that the encoder
  always writes (the Go type's members without `omitempty`: `total`, each
  kind's sum and its counts, `notCounted`, `declared`, `machines`, a
  machine's `id` and `state`, a range's members) is absent, null or of
  another type. Then: the answer is that machine's alone (one `machines`
  entry, its id, `answered`, with `history`, `asOf` and `capturedSince`),
  for the selection and grouping asked; its `ranges` equal the effective
  ranges of that selection (`usageRanges`, the function that writes them,
  with the entry's own `capturedSince` and `itemsSince`), and its
  coverage is not `complete` where those ranges start late; each
  machine-local group names that machine and each remote delegation count
  its machine and history. Anything else is `unreadable` and gives no
  number. A failed call becomes a state by its typed cause: the
  bound `slow`; another wire version is `not_supported` (the machine is older)
  or `newer`; 404 or 405 (a machine without the route) and the refusal reason
  `zone` are `not_supported`; the reason `tooLarge` and a body
  over the bound `too_large`; another 4xx `refused`; the rest
  `unreachable`. The reason is fixed words, never the error's text (a
  refusal's message or code, a decode error, can be the other machine's):
  "the answer cannot be read", the size bound's sentence, else the typed
  diagnosis of federation.R61 (`status code=500 class=unavailable`).
  Tests: `TestUsageMixedVersions`, `TestUsageMalformedWhole`,
  `TestDelegationMalformedWhole` (every required member of the Go type
  removed, null and of another type), `TestUsageDecoderEquivalentForms`
  (forms of one document are read; a member the encoder does not write
  is refused), `TestFederationUsageBoundedWait`.
- service.R169: `LinkUsage` answers a paired machine: the owner's
  selection of this machine's ledger (`localUsage`), never another
  machine's, for a grant with the view scope (else `permission_denied`).
  It takes `since` and `until` as RFC 3339 times only, `by` (also
  `machine`: one group, this machine; never `session`, federation.R89)
  and `limit` with `by`; a duration, a machine filter or an originator is
  `invalid_argument`. It reads and
  changes nothing, so it also answers in quarantine, as the status route
  does. Test: `TestLinkUsage`.
- service.R170: Mixed versions. A machine of an older wire version, or without
  the call, is `not_supported`; its delegations stay not counted and the
  coverage is partial. A request for another shape, or with a parameter this
  build does not know, is refused with the reason `shape`, which a caller
  reads as `refused`. A change of the answer's members needs a distinct shape
  (price shape is federation.R91); the strict read makes a
  missed one fail closed. Fixtures of the two earlier builds are in
  `internal/service/testdata/usage-wire/`.
  Tests: `TestUsageMixedVersions`, `TestFederationUsageNeedsView`.

- service.R171: The one decision of what an answer covers (`outside`). A
  delegation is in an answer only of the history that took it: a forward
  records the history epoch of the machine it went to, and each machine's
  answer names the history of its ledger (`machines[].history`). After a
  machine put an older ledger back (the same machine id, a new history
  epoch) the count stays in `notCounted` with that `history`, and the
  machine's entry has `historyChanged: true`. With the same history, the
  answer's snapshot must not be older than the task: a machine's own
  answer gives, with each remote count, `newest`, the newest creation time
  that the other machine gave a task of those delegations (the reference's
  detail `createdAt`, which commits with the forward; no new stored
  state), and `untimed`, the number with no such time. Both times are the
  other machine's own clock; no time of this machine is compared. When
  `newest` is after the answer's `asOf`, the whole count stays listed for
  that read (an entry has one time, not one for each delegation); a
  delegation without the time is never cleared. Residual, by the nature
  of two snapshots: a task created just before a snapshot, or its later
  turns, can be outside both answers of one read; the next read holds
  them. Tests: `TestUsageOldEpochNotSilentlyCovered`,
  `TestUsageSnapshotExcludesKnownNewWork`, `TestUsageMergedNotAnswered`,
  `TestTokenUsageMarksText`.
- service.R172: The read across machines happens only when the request
  asks for it: `machines` (the CLI always sends it). A request without it
  gets this machine's answer, and without prices in the shape of v0.1.0-rc1-2816, for the
  owner as for an agent, and asks no machine; `by: machine` and `machine`
  need it. So an earlier CLI on the unversioned local route reads what it
  read before. The other direction: an earlier daemon ignores `machines`,
  and the CLI refuses an answer without `coverage` (cli.R101).
  Tests: `TestUsageOwnerNamesMachines`, `TestFederationUsageBoundedWait`,
  `TestTokenUsageOldDaemon`, `TestAgentUsageKeepsItsShape`.

- service.R173: Local UsageQuery.prices opts into reference amounts. Without
  it the answer has only the token fields. Holder/task/privacy selection does
  not change. The task detail is priced (usage.R104). Test: `TestUsagePriceDatedFold`.
- service.R174: Removed 2026-11-14 (the token-shape retry).
- service.R175: Strict peer admission requires every priced amount and compact
  machine price metadata, validates exact/rounded amounts, fixed states and
  nonnegative scalars/counters, and refuses price members in token shape.
  A nonempty sum without a number must carry partial/missing evidence.
  A malformed answer contributes nothing. Tests:
  `TestUsagePriceWireValidation`, `TestUsagePriceMissingAmountRefused`,
  `TestPriceMixedRuntimes`.
- service.R176: priceRefresh is a revisioned This Mac Start boolean, default
  true. OwnerSettings shows effective stored/running values and restart need.
  It is neither owner-synced nor exposed in agent settings. Disabling stops
  future public checks after restart; saved prices still work. No migration
  or live watcher. Test: `TestPriceLoopLifecycle`.
- service.R177: Local/federation/MCP fits include money and metadata before
  choosing a cut; a fixed projection that cannot fit is refused.
  Tests: `TestUsagePriceBounds`, `TestTokenUsagePriceCompatibility`.

- service.R178: Days of another cut never merge. The strict read
  (service.R168) also needs the answer's `zone` to be the zone asked,
  and absent when none was asked: an answer of UTC days to a request
  with a zone, or in another zone, is `unreadable` and gives no number.
  A refusal with the reason `zone` (the machine does not know the name) is
  `not_supported`. The zone goes to a paired machine only
  when it must cut days (`by: day` or a day series).
  Tests: `TestUsageZoneTwoMachines`, `TestFederationUsageZone`.
- service.R179: Removed 2026-11-14 with service.R174.
- service.R180: `LinkUsage` with `zone` cuts days in it and names it in
  the answer; a zone it cannot use is `ErrUsageZone`. Without `zone` it
  cuts UTC days and the answer has no `zone`: the request and the
  answer of a build before zones, unchanged.
  Test: `TestUsageZoneTwoMachines`.

- service.R181: One call a machine for a view. When the read has a day
  series (usage.R38), the call to each paired machine carries it with
  the selection, the grouping and the zone; no second call is made, so
  a machine is in the period and in the days or in neither.
  `LinkUsage` takes `days` only with a zone, with another grouping
  than `day`, as RFC 3339 times, and for a range that holds the
  selection's; else `invalid_argument`.
  Tests: `TestUsageDaySeriesMachines`, `TestUsageViewRoute`.
- service.R182: The strict read (service.R168) takes a day series only
  when one was asked, of the range asked, with plain day groups (no
  machine, no mark), a rest when it was cut, and no `daysCut` on the
  machine's own entry; a series that was asked and is absent is
  `unreadable` too. The price checks of service.R175 cover its sums.
  Test: `TestUsageDaySeriesMachines`.

- service.R183: The strict read takes a machine's cut of days in a
  named zone (the day series, or the groups of `by: day` asked with a
  zone) only when it says its first known day (`from`, usage.R38): a
  date, the key of the oldest day it shows, which leads its days, or
  any date when it shows none. Another cut says none, and the machine's
  own entry has no `daysFrom`. Else the answer is `unreadable`. The
  merge writes `daysFrom` on the entry before the size fit.
  Tests: `TestUsageDayCutSaysItsFirstDay`, `TestUsageDaySeriesMachines`.

## Code map

`internal/service/usage_machines.go` (mapped by usage-machines.md);
the delegated work's checks are in `internal/service/usage_delegation.go`
(mapped by usage-delegation.md).
