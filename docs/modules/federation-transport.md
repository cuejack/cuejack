# Federation: the transport over the relay

## Purpose

How two paired machines reach each other through the relay (decision "2026-11-03 — Federation over the relay only"). Each machine with a
machine grant or an open invitation hosts one federation room at its relay (the
table rooms of relay-rooms.md, no Worker change). The paired machine
joins it as a player and runs Noise IK (relay.md) inside, and inside
that the federation API as HTTP/2 without TLS. Nothing is queued at the relay:
the ledgers are the outbox. The direct path that races it is in
federation-direct.md. Identity, pairing and admission rules are in
federation.md; the room helper and the carrier in relay-rooms.md
(relay.R85, relay.R86).

## Rules

- federation.R36: Admission by the Noise key. B's server reads the key
  that Noise authenticated for the channel (`relay.Conn.PeerKey`,
  carried to each request by the server's connection context), never a
  request field; its fingerprint is the hex SHA-256 of the 32-byte X25519
  public key (`federation.Fingerprint`), the form that grants
  (`grants.token_hash`), pairings and the ledger's key record store. The
  room's handshake admits any key below the room's per-key bound (the
  direct path admits grant keys only, federation.R73); a key without
  an active grant reaches only `pair` (federation.R7). Tests:
  `TestFederationSourceAdmission`, `TestFederationPairLimit`.
- federation.R37: One kept channel per pairing. A keeps one HTTP/2
  transport per pairing for the daemon's life, made at the first call
  from the pairing's key (which must be the one it recorded), the room
  URL and B's pinned key. Its one dial is a route race (federation.R69).
  It holds at most one connection: requests that
  find no channel (the first call, or after a drop) wait for one dial,
  and one at B's stream limit waits on it (R69).
  Every loop of the pairing (imports, views,
  owner sync, controls, waits) multiplexes on its one channel. The
  transport dials again after a drop; it pings by HTTP/2 only by R69 (the
  sockets ping, relay.R80, R85) and closes a channel that carried no
  request for 2 minutes (R82), which only an ended pairing or one in
  quarantine reaches. `Service.link` keeps its health read and epoch
  adoption and builds no transport per cycle. A Noise channel of another
  protocol label never completes (`cuejack-federation/v1` against
  `cuejack-table/v1`). Tests: `TestHTTP2OverCarrier`,
  `TestTransportDialsOneChannel`, `TestFederationSourceAdmission`,
  `TestFederationDropAndReconnect`, `TestUsageReadsKeepTheChannel`,
  `TestCallBoundBelowStreamLimits`,
  `TestCallBurstCompletesOnOneChannel`,
  `TestCallPlaceEndsWithBodyOrContext`,
  `TestCloudflareWorkerFederation`,
  `TestHTTP2LivenessEndsStalledChannel`,
  `TestStreamLimitQueuesOnOneChannel`.
- federation.R38: The federation room. Each machine hosts one room at
  its relay setting's relay while it holds an active machine grant, a
  revoked one whose machine must still learn of the end (its next call,
  however late, must reach this machine to hear the refusal that ends its
  side, federation.R24; federation.R115), an invitation neither used nor
  expired, or an unanswered back invitation of an active pairing
  (`Store.FederationHosted`): read at start, at each invitation, pairing
  back, revocation and removal, and every minute.
  The room's secret is HMAC-SHA256 under the Mac key of
  `cuejack-federation-room/v1`; the room id is its SHA-256 (as
  table.R20), derived, never stored, sent only to the relay. The room
  carries at most 48 channels and 8 per key; it is kept by the shared
  keeper (relay.R85) and drained when none of these is left. A
  drop of either socket ends the channels in it. Tests:
  `TestFederationDropAndReconnect`,
  `TestFederationPairRecovery`, `TestRevokeEndsBothDirections`,
  `TestRevokeReachesAPeerOfflineForLong`.
- federation.R115: When the ended pairing needs the room no more. A grant's
  `told_at` is the last time its machine was refused for the revoked key
  (`Admit`, a pairing call; at most one write a minute), or when the other
  machine ended the pairing itself, so it knows. The room stays 10 min after
  it: a machine that did not read the refusal calls again some seconds later, which
  starts the time again. A revoked grant with a newer one of the same machine
  needs nothing: a machine has one pairing (federation.R6), so it ended the
  old one. A machine that is away when the
  pairing ends keeps the room until it calls, however long. `told_at` says that it
  was refused, not that it read the refusal: one that lost the answer and then
  was away for these 10 min finds no room and stays paired on its side, until its
  owner removes the pairing there. Tests:
  `TestFederationHostedUntilTheEndIsHeard`, `TestRevokeEndsBothDirections`.
- federation.R39: Code v2 and the pairing key. A code is `cjm2.` and
  base64url JSON of B's machine id, suggested name, relay URL (a `wss`
  URL, `ws` only on loopback, at most 200 bytes), room id, Mac key (hex)
  and the secret and scopes (federation.R5). A stores the room's URL as
  the pairing's address and B's key as its pin. A `cjm1.` code (the TLS
  transport) is refused with "pair again". Each pairing has its own new
  X25519 key, `<state>/machines/<pairing id>/key` with relay.R1's file
  rules, made with the pairing's directory and never in its place: a
  re-pairing is a new pairing with a new key, so `conflict` and the
  revoked-key refusal (federation.R5) keep their meaning. Tests:
  `TestParseCode`, `TestOldCodeRefused`, `TestCodeLimit`,
  `TestMachineCommands`, `TestFederationPendingPairingReplacedKey`.
- federation.R41: The guarantee across drops, and no more. Work that B
  committed survives in B's ledger and reaches A by the next read or
  pull; one key never commits twice on B (R12, R13); a request in flight
  at a drop is `unknown` and settles by its key on a new channel (R14,
  R20); a send or message that was never written waits in its line and
  goes when B is back (R52, R53), one that was written settles by its
  key and is never written again; any other request that B never
  committed is not retried: settle commits a refusal and the caller
  makes a new request. Imports pull again from
  the stored cursor and a lost ack is sent again (R18); views read a
  whole snapshot again. No frame is replayed (relay.R4). Tests:
  `TestFederationDropAndReconnect`, `TestFederationLostReplyAndRestart`,
  `TestFederationRouteSwitchSettles`.
- federation.R42: A host away is a known cause. When the relay answers
  that the paired machine's host is away (a dial refused 503 `host
  away`, or a channel closed with that reason: `federation.HostAway`),
  the view and the import workers' backoff is capped at 1 s (250 ms,
  500 ms, then every 1 s) for the first 60 s of the away period; then
  it grows again, so a machine away for hours (asleep) costs few
  requests. Any other failure keeps the backoff, and nothing is resent
  (R41). Relay requests: each read of a host away is one dial (one
  Worker and one Durable Object request), so at most about 120 extra
  dials per pairing and away period (two workers, 60 s). Tests:
  `TestWorkersRetryHostAwayEverySecond`,
  `TestHostAwayThroughTheTransport`, `TestAwayPeerKeepsCooldown`,
  `TestCarrierCloseKeepsCause`, `TestDirectAfterPeerRestart`.
- federation.R43: The view's backoff follows the owner's grace. While a
  gap of a pairing's view is younger than 30 s (when the menu bar mutes
  the machine, menubar.R123), its backoff is at most 2 s, so a machine
  back within the grace is read again within 2 s; from 30 s it grows to
  8 s (R22). Test: `TestViewWorkerBackoff`.
- federation.R44: A wake cuts a worker's wait. After a wake from sleep or
  a network change (relay.R89, R90), a view or import worker in its retry
  wait reads again at once; one wake cuts at most one wait (the worker
  takes the wake signal anew at each read), and the backoff goes on.
  Nothing is resent (R41). A player upgrade still waiting 2 s after the
  wake is dropped (relay.R89), so the next read dials on the new path.
  Test: `TestWakeCutsWorkerWait`.
- federation.R59: A burst does not cost the link. All of A's traffic to
  B (sends, the pull loop, acks, views) shares A's one player socket in
  B's room, whose budget at the relay is 20 frames per second up to 200
  (relay.R63). The socket paces its writes below it (relay.R94), so a
  burst slows down and the relay never closes the socket with 1008
  `frame rate limit`. Test: `TestFederationSendBurst` (80 sends back to
  back through devrelay: each arrives once, no new relay connection).
- federation.R60: The cost of a send. A send to a session on B costs
  about 3 relay frames on A's player socket (3 on most sends, 4 on some, 6-7
  when B's acks ran beside it): Go's HTTP/2 writes the request's HEADERS and
  its DATA as separate carrier writes, each one channel message and one frame.
  So the first about 55 sends of a burst go at once and later ones at about 6
  per second. Merging HEADERS and DATA in the carrier would save at most about
  a third, at the cost of a write delay; not built. Test:
  `TestFederationThreadHops` (60 hops, paced from about hop 55).
- federation.R74: One live socket transport. The liveness of relay.R87-R89 and
  the 10 s write bound of relay.R88
  are one transport, `connector.Live`: protocol pings every 10 s beside
  the writes, the end after 25 s without inbound traffic, a 2 s probe
  after a wake, the end of a write past 10 s. `Live` owns the socket's
  end: its parent context's end, `End`, `Close`, a failed read or write,
  the silence and the write bound each request it, and the first request
  is the end. Its error and cause are published first: a read or write
  that starts after it returns that error with no socket I/O. Then one
  finish closes the socket (releasing a blocked read or write) and
  cancels `Context`; `Wait` returns after the finish and the liveness
  work. The error is typed (the write bound's `EndError` is an
  `errors.Is` of `context.DeadlineExceeded`, so `Diagnose` says
  `deadline`; the other ends of its own are of `net.ErrClosed`; each
  carries its rule as `Kind` (R81); a read
  failure keeps the WebSocket error, a relay's close code included), and
  its cause is the loss line's text. A player socket turns a relay's
  WebSocket close into `RoomError` (code, reason) at one boundary that
  Send and Recv share, so either direction carries the same typed close.
  The room socket keeps only its own: the demux, the bounded queue and
  the drain. The Mac's, an ingress's and a room host's socket
  (`serveSocket`) and a federation player's socket (`DialRoom` with
  `KeepAlive`) use it; a direct federation socket uses it on A (the
  dialer, federation.R69) and on B (`fedDirect`, through
  `rc.Transporter`): it works on either end of a WebSocket and is a
  `relay.Transport` of one binary message per frame. Tests:
  `TestDirectWriteBound`, `TestDirectWakeProbe`,
  `TestAcceptorHandlerTransport`, `TestHTTP2LivenessEndsStalledChannel`
  (the direct socket on each end: federation and local; the silence's
  end is the fake-clock `TestSilenceEndsSocket`), `TestLiveEitherEnd`,
  `TestLiveOwnsItsEnd` (parent end and peer close, dialed and accepted),
  `TestLiveWriteBound`, `TestPlayerWriteTimeoutIsDeadline`,
  `TestLiveParentEndFencesLaterIO`,
  `TestPlayerRelayCloseBothDirections`, and relay.R87-R89's tests of the
  room socket on it.
- federation.R109: The view and import workers log a failure in a row
  when its diagnosis (federation.R61, the text the log shows) differs from
  the one before, and the first failure after a success; an error's own
  text, whose address and port change at each try, is not compared. A paired
  Mac that is away for days would else fill the log. Test:
  `TestViewWorkerLogsAFailureOncePerState`.

## Code map

- `internal/federation/client.go`: `Protocol`, `Room` (the room dial),
  `NewTransport`, the room label, secret and id; the dialer is in
  federation-direct.md.
- `internal/federation/carrier.go`: the carrier (relay.R86).
- Diagnostics (`diagnose.go`, `latency.go`, `channelhealth.go`):
  federation-diagnostics.md.
- `internal/local/federation.go`: `macKeys`, `keepFederationRoom`,
  `fedListener`, `fedChannels`, `federationServer`.
- `internal/service/forwards.go`: `linkTransport`, `link`;
  `linkretry.go`: the workers' waits (R42, R43).
- `internal/task/federation.go`: `FederationHosted`.
