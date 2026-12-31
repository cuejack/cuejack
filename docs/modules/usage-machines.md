# Token usage reads: several machines

## Purpose

The token usage of several machines: the owner's read covers this
machine and its paired machines. Each machine answers the read of its own
ledger (usage-reads.md); the asking machine merges the answers and stores
none of them. The calls and their bounds are in
service-usage-machines.md, the route in federation-usage.md, the text in
cli-usage.md. An agent's and a task's read stay of this machine
(service.R166). Part of the usage module (usage.md).

## Rules

- usage.R25: The owner's `Service.Usage`, when the request asks for it
  (`machines`, service.R172), asks each paired machine it may view for
  that machine's own answer to the same selection and gives one merged
  answer. The selection is resolved once: `since` and `until` go to
  every machine as times, never as a duration. `total` and the groups are
  merged by the rule of usage.R21 (`UsageSum.merge`): reported tokens add
  up with the overflow check, `partial` and `overflow` stay once set,
  `incomplete`, `notGiven` and the counts by name add up. `notCounted`
  names add up by name and harness, `declared` by member. `machines` has
  one entry for each machine, this machine first, each answered entry as
  that machine gave it, with `name` (the owner's display name, else the
  pairing's name; this machine: its host name). `by: machine` gives one
  group for each machine that answered, its `key` the machine id and its
  sum that machine's total; the groups add up to `total`. A machine's
  answer is its own truth: this machine never computes another machine's
  records again and never stores them.
  Tests: `TestUsageMergeTwoLedgers`, `TestFederationUsageCountsOnce`.
- usage.R26: `machine` keeps the read to one machine: a paired machine's
  name, pairing id or machine id, or `this` (or this machine's id). The
  answer names it in `machine` (its id), has that one entry, and asks no
  other machine. A name that no active pairing has is `not_found`.
  Tests: `TestUsageOwnerNamesMachines`, `TestFederationUsageCountsOnce`.
- usage.R27: A machine that gave no answer is an entry `{id, name, state,
  reason}` and nothing else: no number, no coverage, no range. `state` is
  `unreachable` (no call reached it, or it failed there), `slow` (no
  answer within the bound), `refused` (no view grant, or a request it
  refuses), `not_supported` (an older build, or a call or zone it does not
  know), `newer` (a newer build), `unreadable` (an answer that this
  build cannot read whole), `too_large` (an answer over the bound) or
  `not_asked` (more machines than one read asks); `reason` is one bounded
  line for the owner. The answer's `coverage` is `complete` only when
  every machine answered with complete coverage, else `partial`; no sum's
  `partial` changes for a missing machine (usage.R21: coverage says what
  is outside the records). Remote delegations: each machine counts them by
  the machine and the history of it that took them (task.R175). In the
  merged answer, the delegations to a history whose answer is in this read
  are not listed: its records are in that answer. Those to a history with
  no answer in the read (a state above, the machine filter, no pairing,
  an answer of another history, or an answer whose snapshot is older than
  the task, service.R171) are `{source:
  "remote_delegations", machine, history, count}`, summed over the
  machines that answered. The count is of delegations in the range, not of
  tokens: a delegated task's turns are counted by their own times, on
  that machine as on this one, so a turn outside the range or after the
  machine's `asOf` is outside the selection, not a gap.
  Tests: `TestUsageMergedNotAnswered`, `TestFederationUsageCountsOnce`,
  `TestUsageOldEpochNotSilentlyCovered`.
- usage.R28: Keys across machines. A day is a local date of the read's
  one zone on every machine (usage.R37), so day groups merge as they
  are. `harness`, `model` and `use` keys are names and
  merge by equal key. `repository`, `session` and `task` keys are one
  machine's own paths and ids: in the read across machines each such
  group has `machine` (the id of the machine whose ledger holds it), also
  with one machine, and two machines' groups never merge, with equal keys
  too. The key stays as its machine gave it; the machine is a member,
  never a part of the key text. By `session`, this machine's sessions have
  their keys, and every other machine is one group `{key: "", machine,
  allOfMachine: true}` with that machine's whole sum: a machine gives its
  session keys to no other machine (federation.R89). The same for every
  harness. Tests: `TestUsageMergedKeys`, `TestUsageMergeTwoLedgers`,
  `TestFederationUsageCountsOnce`.
- usage.R29: Bounds of the merged answer. Each machine is asked for 200
  groups and keeps its own answer in its own bound (federation.R85). The
  merged groups are then bounded as usage.R10 says (the query's `limit`,
  then 256 KiB with the local API's encoder); `total` is never cut and
  groups plus `rest` equal it. A machine's `rest` cannot be split again:
  when a machine cut its own groups, its `rest` is merged into `rest` and
  its `machines` entry has `groupsCut: true` (the answer's
  `groupsCut.reason` is `machine` when no other cut applied). A group that
  merges across machines, whose key that machine did not show, lacks that
  machine's part: the group has `lacking: true` and every kind of it is
  `partial`; a group whose key every such machine showed is whole. The
  mark is constant in size and set before the cut is chosen, so the one
  fitting pass measures it: `"lacking":true,` is 15 bytes a shown group
  (at most 3,000 for 200 groups) and `"groupsCut":true,` 17 bytes a
  machine (at most 272 for 16). The kinds are made partial after the cut,
  which adds no byte. Money uses the shown-group projection of usage.R34.
  A cut merges a group's sums only, so `rest` and
  `total` keep their unmarked sums. `of` counts such a key once more: an
  upper bound. One read asks at most 16 machines, so `machines` is
  bounded. The day series (usage.R38) merges by the same function. Days
  in a named zone, the series and the groups of `by: day`, are marked by
  the first known day, which also speaks for a date with no group.
  Tests: `TestUsageMergedCut`, `TestUsageCutGroupWhole`,
  `TestUsageMarksFit`, `TestTokenUsageMarksText` (200 groups, 16
  machines that cut).
- usage.R30: No record is counted twice across machines, by structure: a
  record is written only by the daemon of the machine where the turn ran
  or the session reported; no call stores usage on another machine; a
  machine's answer is the read of its own ledger and never asks another
  machine (federation.R88), so it holds no other machine's records; the
  merge takes each machine id once (one pairing for one machine id, federation.R6, never
  this machine's own id). So work that A gave to B is in B's answer only,
  also when B gave work back to A or on to C, and a joined session is in
  the ledger of the machine it runs on.
  Tests: `TestFederationUsageCountsOnce` (three machines; a repeat gives
  the same), `TestUsageMergeTwoLedgers`.

## Code map

`internal/service/usage_machines.go`: `ownerUsage`, `usagePeers`,
`askPeers`, `askPeer`, `readPeerUsage`, `decodeExact`, `usagePeerState`,
`mergeUsage`, `mergeBounded`, `allOfMachine`, `LinkUsage`, `fitLinkUsage`. The local read it merges is `localUsage` in
`usage_reads.go`.
