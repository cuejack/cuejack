# Relay: the route race

## Purpose

One policy for how a dialer picks between direct addresses and the relay
(decision "2026-11-11 — Direct routes race the relay"). `internal/relay/route`
has the race and the memory and nothing else: no ledger, HTTP or WebSocket. A
candidate is a kind, a host and a
dial function. The Go federation dialer (federation.R69) and the phone
(rc.R229, rc-routes.md; `RouteRace.swift`) follow this page; the confirm gate that an attempt calls is relay.R98
(relay.md). The memory of outcomes (relay.R101, R106, R107, R109, R112) is
in [Route memory](relay-route-memory.md).

Prior art: RFC 8305 §5 (staggered attempts, a delay of 100 ms to 2 s,
the next attempt at once when one fails, cancel the others at the first
success; it advises against simultaneous starts, and the 3 direct
attempts at once are a bounded adaptation); RFC 6555 §4
(remember outcomes, forget them on a new network); the phone's race
(`Channel.swift`, rc.R55: one claim, losers close unconfirmed, and
`finished` checks again before it installs); Paseo (`switchToConnection`
checks again before it activates); Orca and t3code (dwell and cooldown).

## Numbers

Go and Swift have the same numbers but for the head start (Swift:
`RouteTiming`, rc.R229).

| Name | Go | Swift | Meaning |
|------|----|-------|---------|
| `MaxDirect` | 3 | 3 | direct candidates one race tries (plus 1 relay) |
| `HeadStart` | 300 ms | none | direct attempts alone before the relay starts; on the phone all start together (rc.R229) |
| `RaceTimeout` | 10 s | 10 s | one race, every attempt included |
| `ConnectTimeout` | 4 s | 4 s | a direct attempt's connect and upgrade |
| `NoiseTimeout` | 4 s | 4 s | a direct attempt's Noise handshake |
| `Dwell` | 60 s | 60 s | life of a won channel that counts as a success; a shorter one ended by the route is a failure |
| `Cooldown` | 5 min | 5 min | after the first failure; × 2 per failure after it |
| `MaxCooldown` | 30 min | 30 min | so the cooldowns are 5, 10, 20, 30, 30 … min |
| (internal) | 32 | 32 | addresses the memory keeps per peer |

The relay attempt keeps its own handshake bound (`relay.HandshakeTimeout`,
10 s on both sides) inside its dial. Swift's connect bound ends when the
hello was handed to the socket; its memory is one per machine. On the
phone the relay candidate may dial again inside a race after "host away"
(rc.R194); it stays one candidate.

## Rules

- relay.R99: Attempts. A race makes at most 4 attempts: 3 direct
  candidates (a repeated host is one: the first runs) and the first
  relay candidate. A candidate's `Via` (how it connects, for the log
  only, federation.R77) goes to its own `Attempt`, never to another
  candidate's.
  The pick of the 3: the first addresses that are not in cooldown, in
  the owner's order, then cooled ones while places are left. So a stale
  first three do not hide a good fourth, and a cooled address counts
  against the same bound. Direct attempts that are not in cooldown start
  at once. The
  relay starts after the head start, or at once when no such direct
  attempt still runs (each failed, or there is none); the phone has no
  head start. Each bound is its
  own timer under the race's 10 s: `Phased` gives a direct dial 4 s for
  the connect and upgrade and then 4 s for Noise. At its bound the race
  cancels what still runs and ends with `ErrTimeout`. A dial must return
  when its context ends: `Race` waits for it, and has no other bound for
  a dial that does not. A panic in a dial is that candidate's failure
  (`ErrPanic`), with one log line `route: PANIC in the dial of …` (the
  stack cut to 4 KiB). The line and the error show a runtime error's text
  (types and numbers only), else only the value's type: a dial holds keys
  and the peer's bytes, and the stack names the line that panicked;
  `Phased` closes the
  connection when the Noise step panics. Tests: `TestRaceRelayStart`,
  `TestRaceSlowDirectLosesToRelay`, `TestRaceLeavesNoAttempt`,
  `TestRaceBounds`, `TestRaceDialPanicIsFailure`,
  `TestRacePicksPastCooled`, `TestRaceAttemptVia`,
  `TestInstallAtTheBound`, `RouteRaceTests.blackHoleLeavesNoAttempt`,
  `RouteRaceTests.cooledSkippedAndGoodFourthFound`,
  `RouteRaceTests.hostAwayDialsAgainInsideTheRace`,
  `RouteRaceTests.noiseBoundStartsAfterTheConnect`,
  `RouteRaceTests.theRelayGoesOnWhenEveryDirectFailed`,
  `RouteRaceTests.slowDirectLosesToTheRelay`,
  `RouteChannelTests.staleAddressFallsBack`.
- relay.R100: Commit. A peer has at most one installed channel: the one
  its owner uses for new requests. A race hands over at most one
  channel, and the memory keeps one installed record per peer. This is
  not a promise of one open socket: a retired channel can stay open
  while its owner drains it.
  - Claim. An attempt calls `confirm` once, when its handshake verified
    (relay.R98). Under the race's mutex the first caller gets the claim
    if the race still runs; every other attempt, a late one too, gets
    false and ends unconfirmed, and the claim cancels the others. The
    claim is given once: if the claimant then fails, the race has no
    channel and starts nothing more. A cancel reaches an attempt only
    after its cause is written under the mutex, so an outcome is never
    guessed from an error. A race that is already not its peer's newest
    gives no claim; this only spares the peer a confirmation, it does
    not decide the install.
  - Join. `Race` returns after every attempt's goroutine ended: its dial
    returned, and a channel returned without the claim is closed.
  - Last step. Then one step decides, and no channel leaves `Race` by
    another path. It looks at the caller's context and the race's bound
    itself, and the memory checks in one locked step that the race is
    still the peer's newest (each `Race` for a peer takes a new
    generation), writes the race's failures and makes the claimant's
    channel the peer's installed channel. If the caller cancelled, the
    bound passed or a newer race began at any time before this step,
    also after the winner's dial returned, the race closes the channel
    and returns that cause (`ErrTimeout`, `ErrSuperseded`, the
    context's error).
  - Across races. A race first retires the peer's installed record: it
    settles it (relay.R101) and forgets it. It does not close that
    channel. A call for a new channel does not prove that the old one's
    requests ended: after an HTTP/2 GOAWAY the transport dials for new
    requests while accepted streams end on the old connection.
  - Who closes. A channel that a race handed over is closed only by its
    owner: `Result.End` (it settles the record if it is still the
    installed one, then closes its own channel), or the owner itself.
    `Race` closes only what it never handed over: a channel without the
    claim, a late claimant's, a claimant's that the last step refused.
  - Close contract, for those and for `End`: `Close` returns in bounded
    time and is safe to call twice, after the channel ended and from any
    goroutine. (`federation.Carrier.Close`: once, at most 2 s.)
  - Not promised: zero overlap at the remote end. A confirmation in
    transit when the race ended installs there; this side closes it.
  - `Policy.Memory` nil is a memory of that race alone.
  Tests: `TestRaceOneWinner`, `TestRaceCrossGeneration`,
  `TestDelayedConfirmOverlap`, `TestRaceClaimIsFinal`,
  `TestRaceClaimEndsWithTheRace`, `TestRaceClosesUnclaimedChannel`,
  `TestRaceFinalStep`, `TestRaceLastLook`, `TestInstallAtTheBound`,
  `TestRaceBoundIsExclusive`, `TestRaceJoinsRejectedClose`,
  `TestRetiredChannelStaysOpen`, `TestDialerEndsAtEveryClose`,
  `TestGoawayDrainsOldChannel`, `TestLateDirectClaimFailureLeavesRelay`,
  `TestStreamLimitQueuesOnOneChannel`,
  `RouteChannelTests.cancelledConnectIsNeutral`,
  `RouteRaceTests.channelWithoutTheClaimIsClosed`,
  `RouteRaceTests.claimIsFinal`, `RouteChannelTests.everyEndReachesEnd`,
  `RouteRaceTests.lateResultOfAnOlderRace`,
  `RouteRaceTests.nextRaceRetiresAndDoesNotClose`,
  `RouteRaceTests.olderClaimantIsRefusedAtTheLastStep`,
  `RouteRaceTests.oneWinnerWhenTwoVerifyTogether`,
  `RouteChannelTests.staleAddressFallsBack`,
  `RouteChannelTests.writeToAnEndedChannelReachesEnd`.
- relay.R102: Switch. A race runs only inside `Race`, when its owner
  asks for a channel for new requests (the first call, after a drop, or
  when the old one takes no new requests). The package has no timer or
  goroutine outside a race and closes no channel it handed over, so
  nothing closes a live channel to change its route; the way back from
  the relay is R109. Tests: `TestNoRaceWithoutRequest`,
  `TestRetiredChannelStaysOpen`, `TestGoawayDrainsOldChannel`,
  `TestTypedAddressEndToEnd`,
  `RouteRaceTests.nextRaceRetiresAndDoesNotClose`,
  `RouteChannelTests.staleAddressFallsBack`.

## Owner contract

What an owner calls: `Race` when it needs a channel for a peer's new
requests (R109 too); `Result.End(cause)` once for every channel a race handed
over, with the end's cause (relay.R106), before the peer's next race
when it can; `Memory.Reset` at a wake or network change. Changed
2026-11-12: `End` takes the cause; before, every young end was a
failure. One `Memory` per owner;
`Policy.Peer` is the owner's name of the peer (a pairing id). A dial
passes `confirm` to the gate (`relay.ClientConfig.Confirm`), calls it
once and is built with `Phased` when direct.

- The owner routes new requests only to the installed channel, the
  newest one `Race` returned for the peer. An older one is retired: the
  owner lets its requests end and then calls `End`.
- Federation transport (federation.R69, `federation.Dialer`):
  `DialContext` runs `Race` and returns the carrier. Each carrier keeps its `Result` and calls `End` on every
  close: its reader ended, a local close, the 2 min idle close. The
  carrier tells the cause from what it saw (federation.R80): its
  reader stopped by itself (but for the peer's orderly close), a write
  failed, or the peer was silent for `PingWait` (the liveness rule's
  close) is `EndBroken`; else `EndChosen`. The reader's end is settled
  before a read sees it, so before the transport dials again. "New
  requests only on the newest channel" rests on one property of the
  kept transport (`federation.NewTransport`): it dials only when it has
  no connection that takes new requests. `MaxConnsPerHost: 1` and
  `HTTP2.StrictMaxConcurrentRequests` give it: at the peer's stream
  limit a request waits on the one connection, and no second one opens
  for load (`TestStreamLimitQueuesOnOneChannel`); the transport admits
  at most 64 calls at once, so that wait always makes progress
  (federation.R69, `TestCallBurstCompletesOnOneChannel`). After a GOAWAY the
  pool sends new requests to the new connection and closes the old one
  when its streams ended (`TestGoawayDrainsOldChannel`). The daemon's
  wake calls `Reset`.
- Phone (rc.R229, rc.R249, `Channel.swift`): every end of a live
  channel calls `end` with its cause at the loss, so before the next
  race; a result that came back
  when it is no longer wanted (stale) gets `end`; a foreground wake or
  network change calls `reset`, and a connect it cancels is the older
  race. The list of ends is in rc-routes.md.
- A missed `End` leaks a socket that the owner still holds. The memory
  is not harmed: the next race settled that record (relay.R107). The leak shows at
  the peer: the key's channel count fills (8 per key) and new channels
  are refused there.
- Orders. `End` before, after or without the next race, repeated, with
  a `Reset` anywhere: the record is settled once and each `End` closes
  only its own channel. Two races for one peer at once: the older hands
  over nothing (`ErrSuperseded`). No call waits on another race: the
  memory's lock is never held over a dial or a `Close`.
- Backoff. `Race` never retries. After an error from `Race` the owner
  waits by its own backoff before the next race for that peer, and does
  not race again inside the same request. This matters most for a
  relay claimant that fails after the claim: the relay has no cooldown.
  Today: federation's workers wait 250 ms doubling to 8 s; the phone
  500 ms to 30 s with jitter. `Result.Attempts` has the typed record
  (kind, host, outcome, `Claimed`, handshake time, error) for that and
  for the race line.
- Tests use `routetest.Fault` (scripted delays, failures, late results,
  a confirmation in transit, slow cleanup and `Close`, a panic) inside a
  `testing/synctest` bubble, on the fake clock.

## Code map

- `internal/relay/route/route.go`: the numbers, `Candidate`, `Phased`,
  `Policy`, `Result` (`End`), `Race` (`advance` starts attempts,
  `confirm` is the claim, `finish` records a dial's end, `install` is
  the last step).
- `internal/relay/route/memory.go`: [Route memory](relay-route-memory.md).
- `internal/relay/route/routetest/fault.go`: `Fault`, the fault
  transport of the tests.
