# Task ledger: originators and digests

## Purpose

The ledger's originator records and routes, push digests, pull waiters and offers. Part of the task module; its purpose, other rules and code map are in task.md.
What a digest holds and shows (R80, R106, R239, R240, R241, R242) is in task-digests.md.

## Rules

- task.R44: The originator role of a task and of a context is held by its
  route, `COALESCE(route, originator)`, which every ownership check reads.
  Notices record the route and its version (from 1). `Claim` bumps the version
  of each named task the claimer does not hold, moves its pending notices and
  gives it and its context to the claimer, in one transaction with a
  `task.claimed` event; the request key keeps its delegating namespace. An
  unknown task fails the whole claim. An ack with a differing nonzero version is
  `ErrRouteChanged` and acknowledges nothing; version 0 acks the current route.
  Tests: `TestClaimVersionsNoticeRouting`, `TestClaimTransfersTheOriginatorRole`,
  `TestClaimRoutesFutureNotices`.
- task.R45: `BeginDigest` commits a push digest's send intent: up to 100 of the
  originator's pending notices (messages.R7, task.R152) that no open digest of its route carries at
  their current version, under an id derived from the originator and those
  notices with their versions. With the plugin's push delivery off
  (read in the same transaction), it yields none.
  Test: `TestDigestHeldBySettingsAndReleasedOnRejection`.
- task.R46: Only `DeliverDigest` (the receipt, by the digest's own originator)
  and `HandDigest` acknowledge a digest's notices: those still routed there at
  the carried version; the rest count as stale. A repeat is a no-op.
  `HandDigest` serves a session's own turn hook (codex.R22): in one
  transaction it takes what `BeginDigest` would (task.R45), and delivers it
  at once, bound to the hook's turn. It records the call on an existing
  originator record even when nothing is pending, and returns none then. A
  context that ends before the commit hands nothing. Tests also:
  `TestHandDigestAfterTheDeadlineHandsNothing`. A sending digest
  otherwise stays open, is never begun again, and records why in `detail`.
  `ReleaseDigest` ends a sending digest only for a proven rejection, and
  `OwnerReleaseDigest` only on the owner's confirmation (task.R55).
  `CloseSettledDigest` closes one whose notices were all handled.
  Tests: `TestDigestDeliveryNeedsReceipt`, `TestDigestReceiptAfterClaimIsStale`,
  `TestHandDigestHandsOnceAndNeverAPushedNotice`, `TestHandDigestHeldBySettings`.
- task.R231: Removed before merge (2026-11-18): turn hooks
  handed the steers of their turn.
- task.R232: Removed before merge (2026-11-18): a
  hook hand was held until the relay confirmed it wrote the reply.
- task.R233: `PendingFor` counts an originator's notices not yet
  delivered that a digest of a plugin's automatic routes would take
  (`unsent`, no steer or interrupt message, no result or update whose
  result the originator accepted), 0 while the settings hold that
  plugin's deliveries, as `HandDigest`. It reads one snapshot in a
  read-only transaction and writes nothing: no settlement of accepted
  results (a later delivering read settles them), no hook record, no
  digest, no `handed_at`; another connection's `data_version` does not
  move. The PostToolUse pointer reads it (mcp.R115). Test:
  `TestPendingForCountsAndWritesNothing`.
- task.R234: A notices read by the session itself (`ReadOptions.Delivered`,
  the notices tool and `task notices`) delivers what it returns to that
  session (decision "2026-11-18 — A notices pull delivers"): it records
  the notice's routing version in `read_route` (NULL before any such read).
  `unsent` leaves such a notice out while `read_route` equals its
  `route_version`, so push digests, `HandDigest`, `NewestUnsent` (the
  doorbell), `PendingFor` and `NextControl` do not take it again; the
  pull waiter's poll (`ReadOptions.Automatic`) leaves it out too. The
  pull lists it until it is acked or its result is accepted. A claim
  raises the routing version, so the new session gets it. A pulled task
  start keeps its attempt's delivery until the ack (peer.R4 unchanged).
  The mark does not wake a poll (`wakeOriginators` leaves `read_route`
  out). Accepted residuals: the mark commits before
  the reply is written, so a pull whose reply never reaches the session
  still stops the automatic routes and the pointer; the agent sees its
  notices call fail, and every later pull lists the notice until the ack.
  A push digest begun before a pull can still hand the same notice once
  after it. Neither loses a notice, and closing them needs a receipt from
  the model that no harness gives. Tests:
  `TestPullDeliversToTheSession`, `TestPostToolUsePointsUntilPulled`,
  `TestAckWithNothingLeftWithdrawsTheWake`,
  `TestAcceptedResultIsNotPulled`, `TestHookToolPointsAfterAToolCall`,
  `TestSendResolvesNames`.
- task.R47: An originator record holds the address its session registered (a
  JSON object of at most 4 KiB, stored compact, replaced on re-registration),
  the latest delivery status and when its session's own turn hook last called
  (`hook_at`; `HandDigest` sets it on an existing record only); a status
  for one that never registered creates a record with the empty address.
  `DiscoverOriginator` writes to the same table, filling only a missing
  record or an empty address. Its condition holds in the write
  transaction, so a concurrent call registration wins; no non-empty
  address is replaced by discovery. Tests: `TestOriginatorRegistration`,
  `TestDiscoveredOriginatorPrecedence`.
- task.R48: Settings also hold push delivery per plugin (a missing plugin
  delivers; `Delivers`) and `nestedDelegation`, off by
  default. Plugin names follow the profile name pattern. Tests:
  `TestDigestHeldBySettingsAndReleasedOnRejection`, `TestClaimAndRegistration`.
- task.R53: A pull waiter (an id per load) registers for an originator,
  replacing any other and clearing a release. A replaced waiter's poll is
  `ErrSuperseded`, a released or missing one's `ErrNotFound`; only the current
  waiter releases. The originator is live while its waiter is
  registered, unreleased and seen within `WaiterTimeout` (90 s). Registration
  and release update its roster entry (roster.md); a valid poll also revives an
  owner-forgotten entry under the same waiter fence (roster.R18). An originator that never had a
  waiter (its harness lists the session, or it is pushed) is released on
  its plugin's proof (`ReleaseRead`), also after a release, only while its incarnation and its newest
  registration (`agents.registered`) are those that the read saw: a registration without a waiter moves
  only the second. Tests:
  `TestWaiterLiveness`, `TestForgottenWaiterReturnsOnlyOnCurrentContact`,
  `TestAListedSessionEndsOnProofAndComesBack`, `TestALateEndLeavesANewRegistration`.
- task.R95: `OriginatorOfWaiter` returns the originator whose waiter has the
  id, released or not: a load that reconnects, also to a restarted daemon,
  finds the session it bound (roster.R33). None is `ErrNotFound`. Tests:
  `TestOriginatorOfWaiter`,
  `TestLoadShowsBeforeItsThreadAndBindsAtFirstCall`.
- task.R96: A registration is its waiter and the originator's incarnation
  after it (`Originator.Incarnation`, also returned by `RegisterWaiter`).
  `ObserveRegistration` and `TouchRegistration` are `ObserveSession` and
  `TouchWaiter` fenced by one registration: after a newer registration
  with the same waiter id they are `ErrSuperseded` and change nothing;
  `ReleaseObserved` releases only that registration. `RegisterOriginatorAt`
  is the shared address registration with that fence (a load's push
  address): superseded `ErrSuperseded`, released `ErrNotFound`, nothing
  written; without a fence the registration is unchanged. Tests:
  `TestRegistrationFence`, `TestADelayedPushAddressCannotOverwriteANewerOne`.
- task.R55: `OwnerReleaseDigest` needs a reason of at most 4 KiB and a
  `sending` digest (else conflict). In one transaction it ends the push send
  (task.R240: a row that a read handed stays `handed`) and records a
  `digest.released` event, naming the digest and the reason, on
  each task it carried; its still-pending notices go into the next digest
  under the same id. Test: `TestOwnerReleasesUnconfirmedDigest`.
- task.R62: A pending `result` or `update` notice whose own result (by its
  attempt) the originator accepted is acknowledged, not delivered: the
  originator read the report, so a delivery would only start a turn with
  nothing to do. `BeginDigest` and `ReadNotices` (the `notices` tool and a
  pull waiter's poll) do this first, in the transaction that selects. A
  notice of another, unaccepted attempt's result is still delivered.
  Selection happens at release: the push dispatcher begins a digest only
  when the session is idle (originator.R5), and the Claude Mod polls again
  when it releases a held one (claude.R5), so what the originator acked or
  accepted while the session was busy is never sent.
  Tests: `TestAcceptedResultIsNotPushed`, `TestAcceptedResultIsNotPulled`,
  `TestNoticesHandledWhileHeldAreNotPushed`, `TestReleasePollLeavesOutHandledNotices`.
- task.R54: `Offer` records and returns up to 100 tasks of the plugin's other
  originators without a live waiter that have not ended or have unacknowledged
  notices, each offered to an originator once. The same transaction checks
  that the caller is the originator's current waiter; a replaced or released
  one gets a refusal and uses up no offer. An answer lost after the commit is
  a lost hint. Tests: `TestOfferCandidatesAndAtMostOnce`,
  `TestOfferNeedsTheCurrentWaiter`.

## Code map

`internal/task/routing.go`, `internal/task/digests.go`, `internal/task/waiters.go`, `internal/task/settings.go`.
