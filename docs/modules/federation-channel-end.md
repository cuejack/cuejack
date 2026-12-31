# Federation: how a channel ends

## Purpose

How a federation channel ends and what it says: the carrier's typed end
cause (R80), the one end line per channel (R81), the kept transport's idle
close (R82) and the end of an unused channel (R83). The direct path is
federation-direct.md.

## Rules

- federation.R80: The end's cause (relay.R106). The carrier tells why it
  ends from what it saw, as typed state, never from an error's text.
  It records the first end that this side did not cause (`seen`) when
  the reader or a write sees it, before the error can reach any caller:
  the reader's failure (the socket's end, the silence, a decode, Noise,
  size or sequence failure, the peer's close) and an envelope error
  before `fail` publishes it and sends the protocol close; a write's
  failure before `Write` returns. So a close by this side after it
  (the transport's close after the failed read) never hides it.
  `EndBroken`: `seen` is set and is not the peer's orderly close
  (normal, shutdown, revoked); or the peer sent nothing for `PingWait`
  (15 s): only the liveness rule's close finds that, because the
  transport pings after `PingAfter` of silence and a live peer answers.
  Else `EndChosen`: the transport's idle close and its close of a
  drained connection, a local close, and the peer's orderly close. The
  reader's end runs the dialer's `End` before `readDone` closes, so
  before a read, and the transport, see the end: the record is settled
  before the next race. Tests: `TestCarrierEndCause`,
  `TestEnvelopeBeforeReaderEnd`,
  `RouteChannelTests.failureBeforeAChosenEndIsBroken`,
  `TestDialerEndsAtEveryClose`.
- federation.R81: One end line per channel, whoever ended it: `the
  channel to machine NAME ended: ROUTE, age AGE, HOW, CAUSE; memory:
  WHAT`, from typed state only (`ChannelEnd`; no error text, no address
  beyond the race line's). ROUTE is `relay` or `direct HOST` with the
  winner's `(dial IP)`. HOW is one of:
  - this side's close of a channel with no `seen` end, `closed here
    (REASON)`, in this order: `liveness` (silent for `PingWait`), `drain` (the
    next race had retired it, or the transport retired its pool,
    R100), `local close` (inside the transport's
    `CloseIdleConnections`), `idle` (inside its idle close, R82),
    `unused` (R83), else `http/2 close` (the HTTP/2 layer's own: a
    GOAWAY's drain without a next race, a protocol failure). Go has no
    shutdown close: the daemon's exit closes no channel;
  - else the `Diagnose` of the `seen` end (R80; also when this side
    closed after it): `envelope`, `peer close code=N`, `relay
    close …`, `socket end class=silence after=25s` (or `wake-probe`,
    `route-moved`, `life`, `asked`: Live's `EndError.Kind`), `deadline
    class=write-bound`, `socket close code=N` (a WebSocket close),
    `reset`, `eof`, `closed`.
  CAUSE is the one the memory got (`Settled.Cause`: the route's when the
  next race settled first). WHAT is `neutral`, `success`, `failure,
  streak N, cooldown D`, `not kept (relay)` or `dropped (before a wake)`,
  with `(at the next race)` when the race settled it. The record (R68)
  still counts only the ends this side did not close. Tests:
  `TestDialerEndsAtEveryClose`, `TestEnvelopeBeforeReaderEnd`,
  `TestFederationLogsUnknownCause` (each class);
  `TestDiagnoseKeepsTypedFields`, `TestEndSaysWhatTheMemoryDid`,
  `TestLiveEitherEnd` and `TestLiveParentEndFencesLaterIO` (the typed
  kind).
- federation.R82: The idle close is the kept transport's own
  (`Transport.Idle`, `linkIdle` 2 min): it closes the channel when no
  call was in flight for that long. Each idle period has a number; a
  call's begin ends it, and a timer callback closes only for the period
  that armed it (a started callback survives Stop and Reset). A call
  that begins during the close waits for it. The `http.Transport`'s
  `IdleConnTimeout` stays zero: net/http also reads it against when an
  HTTP/2 connection entered its idle list, which a shared one never
  leaves, so a call 2 min after a channel's birth raced again while the
  old one served (30 races an hour). Busy: one race. Tests:
  `TestBusyChannelKeepsOneRace`, `TestStaleIdleCallbackClosesNothing`.
- federation.R83: A channel closed here before this side wrote to it
  (`wrote`) ends `closed here (unused)`: net/http closes such a spare
  when its HTTP/2 pool has one. Test:
  `TestUnusedChannelEnd`.

## Code map

- `internal/federation/dialer.go`: `ChannelEnd`, `Routed.end`,
  `ownReason` (R81, R83); `client.go`: `Transport.CloseIdleConnections`,
  `Transport.Idle` and `idleClose` (R82). Both mapped with
  federation-direct.md.
- `internal/federation/carrier.go`: `endCause`, `whenEnded` (R80; the
  carrier itself is relay-rooms.md, relay.R86).
