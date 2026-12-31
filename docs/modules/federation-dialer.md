# Federation: the dialer

## Purpose

The kept transport's one dialer between paired machines: how each dial
races the direct addresses against the room, how a direct socket is made
and checked, and the bounds of the connection and its calls. Part of the
federation module; its purpose, other rules and code map are in
federation-direct.md and federation.md.

## Rules

- federation.R69: The dialer. `federation.Dialer{Room, Addresses,
  Memory, Peer}` is the kept transport's one `DialContext`: each call is
  one `route.Race` and returns one carrier (R37 holds). A direct
  candidate is `websocket.Dial(address + /v1/federation)`, the socket in
  `connector.NewLive` (federation.R74), then `relay.Dial` with the
  federation label, the pinned key and the race's confirm gate
  (relay.R98), built with `route.Phased` (4 s to connect, 4 s for Noise).
  The upgrade request has no credential: an explicit client without a
  proxy, a kept connection or a redirect, HTTP/1.1, at most 16 KiB of
  response headers; a refusal is `DirectError` with its status, and
  nothing of its body is kept. The relay candidate is the room dial with
  the same gate. An address that is not B fails its handshake (the pin).
  The service has one `route.Memory`; the peer is the pairing id.
  The dialer is the owner of relay-route.md's contract:
  - Each returned carrier (`Routed`) keeps its race's `Result` and ends
    it at every close. `Routed.Close` is `Result.End`: the transport's
    close of an idle connection (2 minutes), of a failed one, of one
    that drained after a GOAWAY, and `CloseIdleConnections`. The
    channel's own end (its reader stopped: the peer's close, a socket
    error, the silence, the write bound) calls `End` too, from the
    dialer, without the transport. `End` settles the record once, with
    the cause of federation.R80, and closes the carrier once.
  - A close after the channel ended by itself does not hide why it
    ended: the carrier's reads and writes keep that cause (a host away,
    R42).
  - New requests use only the newest carrier. This rests on one
    property of the kept transport: it dials, which is one race, only
    when it has no connection that takes new requests (the first call,
    its connection ended, it drains after a GOAWAY, or R100 retired
    it). It never opens a
    second connection for load: `MaxConnsPerHost: 1` makes requests
    without a connection wait for one dial, and
    `HTTP2.StrictMaxConcurrentRequests` makes a request at the peer's
    stream limit wait for a stream on the one connection, within its own
    deadline (`TestStreamLimitQueuesOnOneChannel`; without it the
    transport dials again at the limit and later uses the retired
    carrier again). After a GOAWAY the old carrier keeps
    its accepted streams and ends when they did; the new race retires
    its record and does not close it (`TestGoawayDrainsOldChannel`).
  - Calls in flight. The kept transport (`federation.Transport`) admits
    at most `MaxCalls` = 64 calls of a pairing at once; one more waits
    for a place with its own context, outside the connection, and a
    deadline or cancel ends the wait. Cause: Go's strict queue (1.27.4)
    counts three things against the stream limit: open streams, the
    callers that hold the connection, and cancelled streams whose PING B
    did not answer yet (reset debt). When they fill the limit, the first
    writer waits for a stream and the other callers wait for its lock,
    so none sends. The bound keeps the callers alone from filling a
    limit. 64 is what B works on at once
    (`MaxWork`, R8: a call past it could only get B's 503). It is below
    the two stream limits: the 250 that B's server advertises
    (`MaxStreams`, now set, not Go's default) and the 100 that Go's
    client assumes until B's SETTINGS arrive. A call holds its place
    from admission until its round trip failed, its response body is
    closed or its context ended; the context's end also resets its
    stream. The pairing's 2 long polls hold 2 places for up to 38 s; 62
    are left for short calls. What the bound gives: no cycle while the
    reset debt is below the rest of the limit (250 − 64 = 186 streams;
    36 before SETTINGS). With more debt the callers wait for B's PING
    answer, each no longer than its own deadline; any PING answer clears
    all the debt. Tests: `TestCallBurstCompletesOnOneChannel`,
    `TestCallPlaceEndsWithBodyOrContext`,
    `TestCallBoundBelowStreamLimits`, `TestFederationServerBounds`.
  - HTTP/2 liveness. Live proves the socket, and on the relay route its
    pongs come from the relay, not from B. So the kept transport's
    connection has Live's rule for B's HTTP/2 layer: after 10 s without
    a frame from B (`PingAfter`, Live's ping interval) it sends an
    HTTP/2 PING, and when B does not answer in 15 s (`PingWait`) the
    connection ends, 25 s after B's last frame (Live's silence). The
    waiting callers are released, the next request dials (one race),
    and the reset debt is gone with the old connection. A PING and its
    answer are one relay frame each, at most one pair per 10 s in which
    B sent nothing. Residual, not closed: a B that keeps sending frames
    and answers no PING is never asked by the liveness rule (a frame
    resets its timer), so with enough reset debt it holds that pairing's
    calls at their deadlines. Such a B can leave requests unanswered
    anyway, so it gains nothing. Test:
    `TestHTTP2LivenessEndsStalledChannel` (debt at the threshold and one
    below it, short timeouts).
  - A wake from sleep or a network change (relay.R89, R90) calls
    `Memory.Reset` (`Service.WatchRoutes`).
  - A race's error fails the request that asked for the channel; nothing
    races again inside it. The workers wait by their backoff (R42, R43).
  A pairing without an address races the relay alone, as before.
  Tests: `TestDialerDirectOrRelay`, `TestDirectWhenRelayDown`,
  `TestStaleAddressFallsBack`, `TestDirectWrongKeyFails`,
  `TestUnconfirmedCause`, `TestDirectDialNoProxyNoRedirect`,
  `TestDialerEndsAtEveryClose`, `TestDialerEndsWhenChannelEnds`,
  `TestGoawayDrainsOldChannel`, `TestStreamLimitQueuesOnOneChannel`,
  `TestCallBurstCompletesOnOneChannel`,
  `TestCallPlaceEndsWithBodyOrContext`,
  `TestCallBoundBelowStreamLimits`, `TestFederationServerBounds`,
  `TestHTTP2LivenessEndsStalledChannel`,
  `TestCarrierCloseKeepsCause`, `TestWakeResetsRouteMemory`,
  `TestFederationRoutesEndToEnd`, `TestFederationRouteSwitchSettles`.

## Code map

- `internal/federation/dialer.go`: `Dialer`, `Routed`, `DirectClient`,
  `DirectTransport`, `DirectError`, `RaceRecord`, `RaceLog`.
- `internal/service/forwards.go`: `linkTransport` (the dialer of a
  pairing and its reader of the typed addresses), `link` (learns the
  routes), `WatchRoutes`.
- `internal/federation/client.go`: `DirectPath`, `Room`, `Transport`
  (`NewTransport`, the bound of calls, `Better` and its pools, R100), `MaxCalls`, `MaxWork`,
  `MaxStreams`, `PingAfter`, `PingWait`.
