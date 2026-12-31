# Relay: the route memory

## Purpose

What a dialer remembers of past route outcomes, per peer and direct
address, and how a channel's end is settled into it. Part of the route
module; the race, its numbers, the owner contract and the code map of
`route.go` are in [Route race](relay-route.md).

## Rules

- relay.R101: Memory, per peer and direct address (`Candidate.Host`),
  in process memory: a failure streak and the cooldown's end.
  - Failure of an attempt: its error, panic or timeout. The attempt's
    own timers count, and so does the race's 10 s bound for an attempt
    that still runs then, and a claimant that failed after the claim.
    The streak grows by 1; the cooldown is 5 min × 2^(streak−1), at
    most 30 min, from the race's end. Not in a cooldown: relay.R110.
  - Neutral: verified but without the claim; ended by the win, by the
    caller's cancel or deadline, or by a newer race; a claimant whose
    channel the last step did not install.
  - A channel is settled once (by the record's identity), by the time
    it was the peer's installed channel (from its install to its owner's
    `Result.End` or the peer's next race, whichever is first) and the
    cause of its end (relay.R106, R107). The dwell or more is the
    success, and only this clears the streak. Less is a failure of its
    address when the route ended it, and neutral when one side chose
    the end. A win clears nothing, and time alone clears nothing. A
    later `End` only closes.
  - Accepted cost: a direct channel that the next race retires before
    the dwell for a reason that is not its fault (a GOAWAY at 30 s whose
    streams drain well) gives its address a cooldown (relay.R107). This
    costs the direct preference for that time, not reachability.
  - In a cooldown the relay has priority: it does not wait for a cooled
    address, and a cooled address is tried only when the relay attempt
    failed or the race has no relay. An address that is not cooled
    keeps its head start beside a cooled one, and is picked before a
    cooled one (relay.R99): a cooled address is in a race only when
    fewer than 3 addresses are not cooled.
  - A race writes its failures in its last step, and only if it is
    still the peer's newest race.
  - A wake or a network change (relay.R89, relay.R90): the owner calls
    `Memory.Reset`. It clears all streaks and moves the epoch: a failure
    of a race, and the dwell result of a channel, from before it are
    dropped. Installed records stay.
  - Bound: 32 addresses per peer; at the bound the entry whose cooldown
    ends first goes. An address that is no candidate of a race and has
    no cooldown is forgotten at that race's start.
  Tests: `TestFlapKeepsStreak`, `TestFlapSeenByNextRace`,
  `TestChannelSettledOnce`, `TestCooldownRelayFirst`,
  `TestChosenEndIsNeutral`, `TestLostRaceIsNeutral`,
  `TestDwellClearsStreak`, `TestWakeFencesMemory`, `TestMemoryBound`,
  `TestRacePicksPastCooled`, `TestDialerEndsAtEveryClose`,
  `TestStaleAddressFallsBack`, `TestWakeResetsRouteMemory`,
  `RouteChannelTests.cancelledConnectIsNeutral`,
  `RouteRaceTests.cooldownRelayFirst`,
  `RouteRaceTests.cooledSkippedAndGoodFourthFound`,
  `RouteRaceTests.flapReachesCooldown`,
  `RouteRaceTests.lostRaceIsNeutral`, `RouteRaceTests.memoryBound`,
  `RouteRaceTests.oneWinnerWhenTwoVerifyTogether`,
  `RouteRaceTests.slowDirectLosesToTheRelay`,
  `RouteChannelTests.staleAddressFallsBack`,
  `RouteChannelTests.wakeAndNetworkChangeReset`,
  `RouteRaceTests.wakeResetsTheMemory`.
- relay.R106: The end's cause. The owner ends a channel with its cause,
  typed data from its `End` to the settle (`EndCause`, never read from
  an error's text). `EndChosen`: one side chose the end (the owner's
  idle close, its local close or shutdown, a result it no longer wants,
  a mode change, the peer's orderly close). `EndBroken`: the route ended
  it (a read or write failure, the liveness rule's silence, no pong, the
  peer's abnormal close). A young channel's chosen end is neutral, as a
  lost claim and a cancel are: the dwell exists to catch a route that
  handshakes fast and then dies, and a chosen end says nothing about
  the route. `End` returns what the memory did (`Settled`: outcome,
  the cause it used, streak, cooldown, settled at the next race) for
  the owner's end line (federation.R81). Tests:
  `TestChosenEndIsNeutral`, `TestEndSaysWhatTheMemoryDid`,
  `TestDwellClearsStreak`, `TestDialerEndsAtEveryClose`,
  `TestEnvelopeBeforeReaderEnd`,
  `RouteChannelTests.backgroundIdleCloseIsNeutral`,
  `RouteChannelTests.everyEndReachesEnd`,
  `RouteChannelTests.failureBeforeAChosenEndIsBroken`,
  `RouteChannelTests.writeToAnEndedChannelReachesEnd`; Swift
  `chosenEndIsNeutral` (rc.R249).
- relay.R107: An end not told. A record that the peer's next race
  retires (its owner did not call `End` before it) is settled as
  `EndBroken`: its cause is not known, and so a flap whose `End` comes
  late is still seen. A later `End`, of any cause, changes nothing.
  The exception: a relay record that the race after a true `Upgrade`
  settles was retired by the owner's choice (relay.R112); it is
  `EndChosen` with `Settled.Upgrade`, and the end line says `closed
  here (drain), chosen; memory: not kept (relay) (replaced at an
  upgrade)`, never `broken`. Tests: `TestFlapSeenByNextRace`,
  `TestUpgradeRetiredRelayIsReplaced`, `TestUpgradeRelayEndLine`,
  `TestDialerEndsAtEveryClose`, `TestEndSaysWhatTheMemoryDid` (federation);
  Swift `nextRaceRetiresAndDoesNotClose`.
- relay.R109: Back to direct. Per peer the memory keeps when
  each direct host was last a candidate of a race, run or not (32
  hosts; the oldest leaves first; `Reset` clears them). A host is worth
  a try when it is not in a failure cooldown and was never a candidate
  or last was one the upgrade wait (relay.R112; 5 min at first) ago or
  more. `Memory.Upgrade(peer,
  hosts)` is true when the installed channel is a relay one and a host
  of `hosts` is worth a try; that host is a candidate from then, so it
  gives one true per upgrade wait and per `Reset`. The owner retires the
  channel and races once (cost: federation.R100). A neutral end gives
  no cooldown; a direct channel never gives way.
  Tests: `TestUpgradeBound`, `TestUpgradeAlternatingHosts`,
  `TestAlternatingAddressesRetireOnce`, `TestAwayPeerKeepsCooldown`,
  `TestUpgradeRaceReadsTypedAddresses`.
- relay.R112: The upgrade backoff. Per peer the memory counts the
  upgrades in a row whose race the relay won again: a race that
  installs a channel after a true `Upgrade` (the next one, whatever pool
  dialed it) and installs the relay. The upgrade wait is `Cooldown`
  doubled for each such upgrade after the first, at most
  `MaxUpgradeWait`: 5, 10, 20, 40, then 60 min. A direct channel
  installed by any race, a change of the host set that `Upgrade` is
  asked about (typed or learned), a `Reset` (a wake) and a daemon start
  (a new memory) end the count. A race that no `Upgrade` asked for
  counts nothing. The race and its claim are unchanged. Cost: one
  address that works only by direct after the relay won gives upgrades
  at 0, 5, 15, 35, 75 min and then 1 an hour, in place of 12 an hour.
  Cause: the relay often wins at its handshake while the direct dial still
  runs. Not chosen, after two review rounds: a second dial beside
  the channel, and a race that waits for direct. Tests: `TestUpgradeBackoff`,
  `TestUpgradeBackoffResets`, `TestLateDirectClaimFailureLeavesRelay`,
  `TestUpgradeRelayEndLine`, `TestUpgradeRetiredRelayIsReplaced` (route);
  `TestUpgradeRaceReadsTypedAddresses`,
  `TestCloseWhileUpgradeDialsLeavesNoChannel`,
  `TestDirectEndBeforeNextCallKeepsPost`, `TestLateUpgradeKeepsNewerRelay`,
  `TestRetiredPoolReconnectDoesNotWaitForUpgrade`,
  `TestLateDirectConfirmationFailureKeepsPost` (federation,
  upgrade_race_test.go).
- relay.R110: A failure in the address's cooldown changes nothing: no
  streak, no longer cooldown. The cooldown already says that the
  address fails, and an attempt in it is a last resort after the relay
  failed. So the streak grows at most once per cooldown (5, 10, 20,
  30 min), by a failure after its end. Cause: a peer that restarts is away for
  some seconds, and its owner races it about once a second (federation.R42).
  Each race's relay failed (`host away`), so the cooled direct address was
  tried and failed: a few races would give the 30 min cooldown, and the relay
  carry the peer that long after each restart, also with a relay.R109 upgrade.
  Now the direct route is back 5 min after the peer is (relay.R109: 5 min
  after its last candidacy). The phone's memory has the same rule (rc.R229).
  Tests: `TestAwayPeerKeepsCooldown`, `TestCooldownRelayFirst`,
  `TestChannelSettledOnce`, `TestDirectAfterPeerRestart` (two daemons); Swift
  `awayMacKeepsCooldown`.

## Code map

- `internal/relay/route/memory.go`: `Memory` (`begin`, `current`,
  `commit`, `ended`, `settle`, `Reset`, `Upgrade`); `NewMemoryAt` gives it a clock
  for tests on real sockets, which cannot run in a bubble.
