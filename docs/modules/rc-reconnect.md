# Remote Control: the phone's reconnection

## Purpose

How the iOS app comes back after a dropped channel, fast and without the
owner noticing (decision "2026-11-04 — Reconnection: fast and
unnoticed"). Part of the rc module: the native channel, its liveness and its
backoff are in
rc-channel.md; the Mac's sockets are in relay-connector.md. Nothing here
resends a call (rc.R62, rc.R78-R80) or adds a reconnect owner beside the
channel.

## Rules

- rc.R191: "Host away" is a known cause, not a failure. The relay answers
  a device's upgrade with 503 and no `Retry-After` while the Mac's socket
  to it is not connected (its "full" 503 has `Retry-After: 5`); the kit
  reads that as `RelayError.hostAway`. While the Mac has been away for
  less than 60 s, the wait is the backoff's step capped at 1 s times 0.8
  to 1.2 (so 0.25-0.5 s, 0.5-1 s, then about 1 s): the first short steps
  stay, and no wait grows past the cap; from 60 s on, the usual backoff
  applies (0.5 s doubling to 30 s, equal jitter). A
  good channel, a network change and the return to the foreground start
  the period again. The status poll after a read that sent nothing
  (`TransportError.unsent`) starts its next read at most once a second, so
  the channel's own wait spaces the dials; other failed reads still wait
  3 s. Relay requests: one Worker request and one Durable Object request
  per dial, so at most about 60 extra dials (120 requests) per away
  period, and only in the foreground. Tests: `ReconnectTests.hostAwayIsKnown`,
  `hostAwayDelay`, `hostAwayRetriesAtTheShortInterval`,
  `hostAwayKeepsTheShortSteps`, `hostAwayFallsBackToTheBackoff`.
- rc.R192: The read gap. A gap starts with a failed status read or the
  return to the foreground, and a good read ends it. For its first 2 s
  nothing changes: rows stay bright and no indicator shows. From 2 s the
  machine shows "Updating…" (the existing indicator, rc.R159). From 30 s
  it is not reachable: rows are dimmed and the wifi.slash form shows,
  however many reads failed. A timer moves the phases, so they change
  while a read waits for a channel. A known stop (a revoked device, an
  ended pairing) shows at once, and a cached snapshot at launch still
  shows "Updating…" at once until its first live answer. The background
  stops the gap's timer. Tests: `ReconnectTests.readGapThresholds`,
  `AppChannelTests.statusAndConversationOverTheChannel` (fake clock),
  `AppBoundary.readGapGrace`, `AppChannelTests`.
- rc.R193: Network path changes. The app watches the network path
  (`NWPathMonitor`; the first path it reports is not a change). In the
  foreground, each change acts on every paired machine's channel, without
  changing the background state, as rc.R410 and rc.R411 say. The background only
  notes the path. The return and Retry (`Channel.retry`) reset the backoff and
  the host-away period, and start a dial in progress again. Tests:
  `PathMoveTests.retryRestartsTheDial`, `ReconnectTests.networkChangeCutsTheBackoff`,
  `networkChangeChecksTheChannel`, `AppBoundary.networkChangeChecksChannels`.
- rc.R410: A move is a change of the real link: the path's first interface
  that is no tunnel (as relay.R89 on the Mac). What was made on the old link,
  a live channel or a dial, ends at once, with no check, no failure of its
  route and no close message. After a move, and when a network comes back (also
  one whose link a tunnel hides), the
  backoff and the host-away period are reset and the next dial starts at once,
  but no sooner than 3 s after the last one began, so a flapping phone makes no
  storm. "No network" is not a move; a dial made before iOS told a path counts
  as made on the first one. A move in the background is seen at the return.
  Tests: `PathMoveTests.aMoveConnectsAtOnce`, `movesDialAtOnceEachTime`,
  `movesInARowWaitThreeSeconds`, `aMoveRestartsTheDial`,
  `aDialBeforeTheFirstPathMovesToo`, `aMoveInTheBackgroundIsSeenAtTheReturn`,
  `pathUpdatesDoNotDialAMacThatIsAway`.
- rc.R411: Any other change (a VPN that comes or goes over the same link)
  resets nothing and moves no deadline. It, and a network that comes back,
  lets a dial go on, whose own bounds end it (rc.R229), and checks a live
  channel with one ping: a channel that answers stays, with its open calls; no
  pong within 3 s ends it. Tests:
  `PathMoveTests.aVPNOverTheSameLinkKeepsTheChannelAndItsCall`,
  `aVPNThatBreaksThePathIsFoundByThePing`, `theSameLinkKeepsTheDial`,
  `pathUpdatesDoNotDialAMacThatIsAway`,
  `ReconnectTests.networkChangeChecksTheChannel`.
- rc.R362: The return to the foreground writes the status re-subscribe
  together with its ping, not after the pong. The re-subscribe is needed
  on a live channel: rc.R192's gap, which the return starts, ends only
  with a good read, and a live stream sends an event only when the
  revision moves (rc.R57), so without a sub's at-once answer a current
  view would show "Updating…" and then dim; an event that waited while
  the app was suspended may be older, and a sub drops it on the Mac. The
  sub carries the held epoch and revision, so an unchanged status has no
  body (rc.R60). A dead channel still ends within the check (3 s); the
  poll's wait ends with it and the poll subscribes again on the next
  channel. Answers stay fenced by the status generation, which the return
  bumps before the sub. Test: `ReconnectTests.resumeSubscribesWithThePing`.
- rc.R376: "The launch ended" and "the stored machines were read" are
  two facts (`loaded`, `listRead`). "No machines" needs
  both and an empty list: only a read that succeeded can find none. A
  failed read shows as a failure outside the empty state ("Machines not
  read", its reason and Retry on Home; the reason in Settings and
  Connected agents); Retry reads again and starts the polls of what it
  finds. Test: `MachineListReadTests.failedListReadIsNotAnEmptyList`.
- rc.R363: The phone shows "No machines" (Home, Settings, Connected
  agents) only once the launch ended (its stored machines and its
  notification permission read): before that it has not observed that it
  has none. The machines and their cached snapshots (display only, marked
  as updating, rc.R217) show as soon as the list is read, before the
  permission read. No status poll starts while the launch runs, whatever
  starts it (a background and foreground round trip too): the launch
  then starts one for each paired machine listed at its end, so one
  forgotten meanwhile starts none (rc.R271). Test:
  `PendingIdentityTests.noMachinesOnlyAfterLoad`.
- rc.R364: A status answer or failure is delivered only while its fence
  (the status generation, the caller not cancelled) still holds after
  the kit's last suspension (the routes learned, the ack): an answer
  applied before a return to the foreground and returned after the
  return's newer one is dropped. The app then applies an answer or a
  failure (view, cache, push) only while its poll still owns the machine:
  not cancelled, on the machine's current connection, for a machine
  still listed. Test: `ReconnectTests.staleAnswerAfterItsAckIsNotReturned`.
- rc.R194: Host away inside the route race. In auto mode a route that
  answers "host away" while another route still dials (a Direct dial
  stuck on an old or unreachable path) dials again inside the same
  connect attempt after rc.R191's wait, without waiting for the other
  route to fail; past the 60 s period, or once the attempt ended, it
  stops and the race ends as before. It is the same relay candidate of
  the race (rc.R229), inside the race's 10 s. The race keeps one
  confirmed winner (rc.R55): the first handshake confirmed ends the
  others, which close unconfirmed. The route mode, the attempt's identity fence (`mayConfirm`)
  and keyed writes do not change. Tests:
  `ReconnectTests.hostAwayRetriesBesideAStuckDirect`,
  `RouteRaceTests.hostAwayDialsAgainInsideTheRace`.

- rc.R217: A cached launch is display only (rc.R192). A cached snapshot
  that lacks a live approval, question or prompt is replaced whole by the
  first live answer, so the Need you queue then has it, keyed by its id;
  the cache never supplies the epoch or revision, so a resume cannot
  skip it. A reconnect with no new event gets no body (the revision is a
  digest of the snapshot, approvals, questions and prompts included,
  rc.R60; every change that adds or removes a waiting card moves the
  status mark) and keeps the held live snapshot. Tests:
  `PendingIdentityTests.cachedLaunchWithoutTheCardGetsItLive`,
  `ChannelStreamTests.statusApplyAckResume`; the Mac's side is rc.R60's test.
- rc.R218: A one-shot answer whose reply is lost reads the record again
  (`question.read` of the same id, never a second `question.answer`) and
  shows what the Mac recorded (rc.R80).
  An answer to a question that ended with no answer is refused with the
  Mac's sentence (service.R146): ended, never "no answer" and never a
  recorded answer. Tests: `PendingIdentity.lostReplyAfterCommitShowsTheRecord`,
  `PendingIdentity.answerToAWithdrawnQuestionIsRefused`.

## Code map

- the phone app's RelaySocket.swift:
  `RelayBackoff.awayDelay`, `WebSocketRelaySocket.refusal`.
- the phone app's Channel.swift: `noteFailure`
  (host-away period), `networkChanged`, `recheck`.
- the phone app's ReadGap.swift: the gap's
  thresholds.
- the phone app's AppStore.swift: `gapBegan`, `gapEnded`,
  `networkChanged`, the poll's wait after an unsent read.
- the phone app's NetworkPath.swift: the path monitor;
  the phone app's PhoneState.swift: the app's phase
  and open sockets (rc.R409), the newest path and what a move is.
