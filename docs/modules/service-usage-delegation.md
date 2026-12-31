# Service: the delegated work from paired machines

## Purpose

How the owner's read asks paired machines for the delegated work
(usage.R49): the query's bounds, the federation call, and what the strict
read admits. Part of the service module (service.md); the other usage
calls to paired machines are in service-usage-machines.md.

## Rules

- service.R191: The delegated work (usage.R49) is asked with
  `delegation: true` in the owner's read across machines only, with the
  day series, `since` and `until` both set, a range of at most 92 days
  (its hours are sent) and days of at most 201 days. Another query is
  `invalid_argument` before any read; an agent's read is refused.
  Test: `TestDelegationQuery`.
- service.R192: The same call a machine. The federation usage route
  takes `delegation=true` (another value is `invalid_argument`) with
  `days=true` and the bounds of service.R191; the answer has
  `delegation` and the machine's `tasksSince`. A machine of another
  build is refused by its wire version (federation.R110), "needs a newer
  Cuejack" (usage.R27), with no number of that machine, tokens included. The strict read
  (service.R168) takes the member only when it was asked, with every
  member the encoder writes (a list never null), unit `second`, counts
  that are not negative, outcomes and groups that add up to `tasks`,
  at most 50 profiles, a session group
  without a key, no `machines` (the merge writes them), dates in order
  and 24 values a date; a `tasksSince` that is a time and only with the
  member. Else the answer is `unreadable`.
  Tests: `TestDelegationMalformedWhole`, `TestUsageViewRoute`.
- service.R193: What the admission is for, rewritten 2026-11-14
  (the owner's decision). A paired machine is the owner's own
  machine running the same code. The strict read refuses a malformed or
  impossible delegated work whole (`unreadable`); nothing is cut down to
  fit. It checks form and bounds, and only identities that hold for
  every valid answer at any selection: counts are whole numbers from 0;
  the outcomes sum to `tasks`; the profiles with `profilesRest` sum to
  `tasks`; `connected` is not over `tasks`; the days are ordered and
  inside the asked day range in the asked zone (a day is `{date,
  tasks}`); the
  hours are the asked dates, in order, 24 values each; an hour value is
  null or 0 to 3600 times `hours.sessions`. Otherwise a machine's figures
  are taken as that machine's statement, as its tokens are: a check that
  compares its members with each other cannot make a figure true. No
  relation of the days' sum to `tasks` is checked. The local read
  always passes: one read transaction (task.R205), and a session gives a
  slot at most 3600 seconds (usage.R50).
  Tests: `TestDelegationAdmission`, `TestDelegationMalformedWhole`,
  `TestDelegationPeerValidMatrix` (25 valid answers in five zones).

## Code map

The delegated work's checks are in `internal/service/usage_delegation.go`
(mapped by usage-delegation.md).
