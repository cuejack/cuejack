# Remote Control: the phone's routes

## Purpose

How the phone picks a route to a Mac (decision "2026-11-11 — Direct routes race
the relay"): the Mac names its direct addresses in its stream
answers, and the app races
them and the pairing's base URL against the relay by the rules of
relay-route.md (relay.R99 to R102). A pairing whose Mac names no address
connects as before: the base URL, then the relay. Part of the rc module.
The channel itself is in rc-channel.md; reconnecting is in
rc-reconnect.md.

## Rules

- rc.R228: Addresses in the answers. The event that answers a sub
  (`Answer`, rc.R57) names the Mac's advertised routes in its JSON body,
  field `routes`, on both streams: the status view and the conversation.
  The value is federation.R70's, from one source: the daemon computes
  `advertisedRoutes` once at its start and gives the same slice to the
  federation health and to `rc.Server.SetAdvertisedRoutes`. A Mac that
  advertises nothing sends no field. A later event of a stream names
  none.
  - Invariant: the routes do not change within an epoch. The epoch is
    one id per `rc.Server` (one daemon start, rc.R60), and the routes
    are set at most once before serving: a second
    `SetAdvertisedRoutes` panics. A change that makes the routes
    mutable must move the epoch with them, or give every answer a body.
  - So the status answer without a body (rc.R60: the device is at this
    epoch's cursor) needs no field and its envelope is unchanged: the
    device holds a snapshot of this epoch, and that snapshot's body
    named this epoch's routes. A device with a snapshot of another epoch
    gets a body, with the routes.
  - The app (`MachineConnection.learn`) replaces its learned set at each
    answer that has a body and whose epoch it accepted: the first 8
    entries that are addresses, each once; another entry is dropped
    alone; a body without the field drops the set. An answer without a
    body keeps it. The set is in memory, with the connection: an app
    start begins without one, and its first status answer has a body.
  - The field is optional between builds of one wire version (rc.R359): an app
    without it ignores it, and a body without it gives no learned address.
  Tests: `TestRoutesOnEmptyAnswer`, `TestRoutesFixedForTheEpoch`,
  `TestRoutesFromRunningListener` (one source);
  `RouteChannelTests.answersReplaceTheLearnedSet`,
  `DirectAddressTests.learnedSetAndBase`.
- rc.R229: The phone's race. The candidates of a connect are the
  pairing's base URL (bootstrap data, kept for good: the first channel
  has nothing else), then the learned addresses, the one of the last
  direct channel first, then the relay. A learned address equal to the
  base URL is one candidate. The race (`RouteRace`) and its memory
  (`RouteMemory`, one per machine connection, in memory) follow
  relay.R99 to R102 with the numbers of relay-route.md: up to 3 direct
  attempts at once, the first that are not in cooldown; the relay starts
  with them, with no head start, and the first verified handshake wins; 4
  candidates at most; a
  direct dial has 4 s until its hello was sent (connect and upgrade) and
  then 4 s for Noise, under the race's 10 s; the relay keeps its 10 s
  handshake bound. One claim per race; a loser or late attempt closes
  unconfirmed (relay.R98's gate, `RelayChannel.dial`); the last step
  installs at most one channel.
  - Why no head start (2026-12-24): the relay's first dial waited up to 300 ms
    for a direct route (less when each one failed before), and after each app
    start, return and network change, because these reset the memory. Both
    routes make about the same round trips, so a direct route that is much
    nearer mostly answers first; nothing promises it. When the relay wins by a
    little, the channel stays on it until its end. The cost: a connect that a
    direct route wins has dialled the relay too, more than once while the relay
    says that the Mac is away (rc.R194). The Mac's own race keeps its 300 ms:
    its channels live for hours and it can return from the relay (relay.R109).
  - Address form: `DirectAddress` reads what `federation.ParseAddress`
    reads (federation.R70): both run the cases of
    `internal/federation/testdata/addresses.json`.
  - Owner contract (`Channel`). A live channel keeps its race result and
    ends only in `lose` (the socket's end, the Mac's close, a message
    that is not valid, a write to an ended channel, no pong, the
    cut in the background, `close`, a mode that excludes its route) or
    in `deinit`; both call the result's `end` once, at the loss and so
    before the next race. A result that is not wanted any more when it
    comes back (`finished`: the connect was cancelled or the connection
    closed) gets `end`; so does one whose `Channel` is gone. The race
    closes what it never handed over. No code closes a live channel to
    change its route: a new learned set only changes the next race.
    The two ends in `finished` and after a gone `Channel` have no test
    in the package: a deterministic one needs a scheduling hook in
    production code. The review's probes held those schedules in a
    temporary archive, and removing either `end` failed its probe.
  - The return to the foreground and a network change (rc.R82, rc.R193)
    reset the memory and move its epoch: a race from before, cancelled or
    not (rc.R411), is neutral.
  - Host away (rc.R194) stays: the relay candidate dials again inside
    the race while a direct attempt still dials. It is the same
    candidate.
  - Modes keep their meaning: Auto races all; Direct uses the base URL
    and the learned addresses only; Relay dials no direct address.
  - Session of a learned address (`DirectSession`): an ephemeral
    `URLSession`, an empty proxy dictionary (no system proxy), no cookie
    storage, no cache, no credential storage; its delegate refuses every
    redirect and cancels every authentication challenge but the server's
    certificate. The request has no `Authorization` header. The base
    URL's dial is unchanged.
  - Shown: the machine's Diagnostics "Address" row names the learned
    host while a direct channel on it is live, else the pairing's host
    as before; "Route" and "In use" say Direct or Relay as before
    (`RouteDiagnostics.activeHost`).
  - Not in Swift: Go's "a panic in a dial is that candidate's failure"
    (a trap ends the process).
  Tests (CuejackKit): `RouteRaceTests` (`oneWinnerWhenTwoVerifyTogether`,
  `lateResultOfAnOlderRace`, `olderClaimantIsRefusedAtTheLastStep`,
  `slowDirectLosesToTheRelay`, `fasterDirectBeatsTheRelay`,
  `theRelayGoesOnWhenEveryDirectFailed`,
  `flapReachesCooldown`, `nextRaceRetiresAndDoesNotClose`,
  `chosenEndIsNeutral`,
  `cooledSkippedAndGoodFourthFound`, `cooldownRelayFirst`,
  `awayMacKeepsCooldown` (relay.R110),
  `lostRaceIsNeutral`, `ownerRefusesTheClaim`, `wakeResetsTheMemory`,
  `blackHoleLeavesNoAttempt`, `noiseBoundStartsAfterTheConnect`,
  `claimIsFinal`, `channelWithoutTheClaimIsClosed`,
  `hostAwayDialsAgainInsideTheRace`, `memoryBound`);
  `RouteChannelTests` (`staleAddressFallsBack`, `lastSuccessIsFirst`,
  `wrongKeyFails`, `everyEndReachesEnd`, `cancelledConnectIsNeutral`,
  `writeToAnEndedChannelReachesEnd`, `modesKeepTheirMeaning`,
  `wakeAndNetworkChangeReset`);
  `DirectAddressTests.sharedVectors`; `DirectSessionTests`
  (`configuration`, `noRedirectAndNoCredential`, `delegateRefuses`).
  Tests: `TestAddressParse`, `DirectAddressTests.learnedSetAndBase`.

- rc.R249: The end's cause on the phone (relay.R106, as Go's
  federation.R80). `lose` passes it to `end`: `.chosen` for the ends
  that are not a failure (the cut in the background, `close`, a mode
  that excludes the route, the Mac's shutdown or revoke) and for the
  Mac's normal close (still a failure for the backoff); `.broken` for
  the others (the socket's end, no pong, a write to an ended channel,
  a message that is not valid, the Mac's abnormal close). A result that
  `finished` refuses, one whose `Channel` is gone, and `deinit` end
  `.chosen`. A chosen end of a channel whose `failure` was already set
  by itself (not `.closed`, not the Mac's orderly close) is `.broken`:
  `RelayChannel.fail` records the first end before the reader's report
  reaches the actor, and a chosen `lose` can run between them. Tests: `RouteRaceTests.chosenEndIsNeutral`,
  `RouteChannelTests.failureBeforeAChosenEndIsBroken`,
  `RouteChannelTests.everyEndReachesEnd`.

## Swift and Go

The rules are the Go package's; the shape is not (`RouteRace.swift`'s
head comment). A cancelled Swift task sees no cause, so the race writes
the cause under its mutex and cancels after it, outside the mutex
(`Task.cancel` runs cancellation handlers at once on the caller's
thread). Attempts are unstructured tasks, because a task group cannot
cancel one child; the race joins them itself and returns only after
each one ended and dropped what it must not keep. The caller's cancel
halts the race and does not end its wait. Timer tasks are cancelled, not
joined: one may run a last step that finds nothing to do. The owner's
part of the claim is an actor hop before the claim under the mutex. A
connect is a task that can outlive its `Channel`: its result then gets
`end`.

## Code map

- `internal/rc/rc.go`: `SetAdvertisedRoutes`, `View.Routes`;
  `internal/rc/channel.go`: the answer events (`followStatus`,
  `followConversation`, `conversationAnswer`);
  `internal/local/server.go`: the one source.
- the phone app's RouteRace.swift: `RouteClock`,
  `RouteMemory`, `RouteCandidate`, `RouteRace` (`advance`, `confirm`,
  `finish`, `install`), `RaceResult.end`.
- `DirectAddress.swift`: the parser, `learn`, `DirectSession`.
- `Channel.swift`: `candidates`, `connect`, `finished`, `lose`,
  `setLearned`; `Routes.swift`: `RouteTiming`, `RouteDiagnostics`;
  `Machines.swift`: `MachineConnection.learn`, `RelaySetup.learned`.
- Tests' fake transport and clock: `RouteSupport.swift` (`FakeRoute`,
  `ManualClock`).
