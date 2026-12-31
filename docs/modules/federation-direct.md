# Federation: the direct path

## Purpose

The direct path between paired machines (decision "2026-11-11 — Direct routes
race the relay"). B serves the federation channel on its owner
web listener, beside
the phone's native channel, through rc's one acceptor (rc.R227). A's kept
transport (federation.R37) dials it when B advertises an address that
works, and B's room otherwise (federation-transport.md): pairing happens
only in the room, and the room is the fallback. A direct address is an
https name that the owner's proxy maps to the loopback listener. The race
policy and its memory are relay-route.md (relay.R99-R102); the socket
rules of both ends are federation.R74 (federation-transport.md). The
owner can also type addresses for a paired machine. Which
addresses a race tries, the dial IP of a typed one and the dial hints
are federation-addresses.md (federation.R70, R77) and
federation-hints.md (federation.R78, R79).

The dialer (federation.R69) is federation-dialer.md.

## Rules

- federation.R71: The route in the record. The record of a pairing's
  channel (R67, R68) names the newest channel's route, `direct` with the
  address's host or `relay`, and keeps one latency window per route
  kind: a call is counted in the window of the channel that carried it.
  The owner's runtime health gives `route`, `host`, the window of that
  route kind and `other`, the other kind's window when it has calls;
  `service status` prints `machine NAME: direct (HOST), ...` or `relay,
  ...` and the other window after it (cli.R78). The daemon's log has one
  line per race, from typed fields only (`RaceRecord`); a race without a
  winner that ended as the race before it did is counted, not logged,
  and the next line says how many (`RaceLog`), so a machine that is away
  for hours does not fill the log: `federation:
  route race to machine NAME: winner direct HOST in 12ms; direct HOST won
  handshake 11ms; relay not started`, or `no winner (CLASS)`; each
  attempt has its outcome, `(in cooldown)`, its handshake time when the
  handshake verified, and its failure class when it failed (`Diagnose`:
  `network`, `resolve class=not-found`, `deadline`, `direct refusal
  code=404`, a relay refusal); a pinned address has `(dial IP)` after its
  host (federation.R77), one that dialed by a hint `(hint IP)`
  (federation.R79).
  Tests: `TestDialerDirectOrRelay`, `TestUnconfirmedCause`,
  `TestRaceLogCountsRepeats`, `TestMachineChannelNamesRoute`, `TestServiceStatusChannels`,
  `TestFederationRoutesEndToEnd`.
- federation.R72: Direct budgets. Each path of the direct listener has
  one count per socket, taken before the 101 (none free: 503 as an
  ordinary answer) and held until the socket closed, so it covers the
  unauthenticated handshake (at most `relay.HandshakeTimeout`, 10 s) and
  the live channel: 8 for `/v1/channel`, 48 for `/v1/federation`. A
  refused upgrade frees its count before its answer is written. The
  room's 48 and rc.R2's request slots do not reach these paths. Accepted:
  whoever reaches the listener can hold a path's budget, 10 s per
  socket; peers then use the relay. This bounds the `/v1/channel`
  handshakes, which had no count before. Tests: `TestChannelBudget`,
  `TestFederationDirectBudget`, `TestChannelRefusalFreesCount`,
  `TestChannelFailedUpgrade`, `TestConcurrencyBound`.
- federation.R73: Grant keys only. `/v1/federation` (label
  `cuejack-federation/v1`) admits at the handshake only the key of an
  active machine grant (`Service.GrantedKey`), within the 8 channels per
  key it shares with the room (federation.R38). Any other key (made by
  the peer, a device's, a revoked grant's) is refused at the handshake,
  for the cost of one Noise answer; a revoked peer hears its refusal on
  the relay. Requests are admitted as the room's are (federation.R7). The
  path answers 404 while no room is hosted (federation.R38's condition,
  as the room's keeper last read it). Tests:
  `TestFederationDirectGrantOnly`, `TestAcceptorRoleByTable`,
  `TestAcceptorClosedRoute`.

- federation.R100: A relay channel gives way to a direct route
  (relay.R109). The kept transport asks `Better` as each call begins, unless a
  retire still waits for its first dial. `Dialer.Better` is `Memory.Upgrade`
  with the hosts of the typed addresses that the last race read and of the
  learned set now; it reads no ledger. True retires the channel for new
  requests, as a GOAWAY does: that call and the later ones go to a new pool
  (an `http.Transport` with R69's settings), whose first call dials, one race;
  the old pool takes no new call, its calls in flight end as they would, and
  its connection is closed when the last one ended: `closed here (drain)`
  (R81). Two connections live only during that drain; the 64 places of R69 are
  shared. The bound (relay.R109): a direct address that works is tried at the
  next call once it is known and was never a candidate, or after a wake; else
  at the end of its failure cooldown and no sooner than 5 min after its last
  candidacy. A's loops call at least every 38 s, so the next call is near.
  Cost of addresses that never work, per pairing: an upgrade race needs a host
  worth a try and makes it a candidate, so N hosts give at most N upgrade
  races per 5 min, plus N after each wake, however the learned set changes
  (two black holes that alternate: 2 races per 5 min, 24 an hour). Each race
  is one relay dial (the relay wins again) and up to 3 direct dials. One
  stable address: 12 races an hour while its attempts end without a failure
  (the relay wins while a black-holed connect still runs, neutral) and the
  relay wins them, at 0, 5, 15, 35, 75 min and then 1 an hour (the upgrade
  backoff, relay.R112; before 2026-11-28: 12 an hour); after failures, the
  failure cooldowns (5, 10, 20, 30 min). The cause it fixes: `Addresses` is in
  memory and a daemon start begins empty (R70), so a restarted A's first race
  had the relay alone; the health read on that channel learned B's address,
  and the busy channel was never retired until B's restart ended it. A call is
  counted on its pool in the step that picks the pool, and a retired pool
  closes at zero calls: no call meets a retire's close. After B's restart:
  relay.R110. Tests: `TestBetterRetiresChannel`,
  `TestRetireUnderCallsLosesNone`, `TestAlternatingAddressesRetireOnce`,
  `TestDirectAfterRestart`, `TestUpgradeRaceReadsTypedAddresses` the upgrade
  race tests (upgrade_race_test.go, relay.R112), `TestDirectAfterPeerRestart`,
  `TestUpgradeBound`.
- federation.R101: Known, not in use. A machine on the relay route has
  `known` in the owner's runtime health: the hosts of the direct
  addresses a race would try now (typed and learned, `Candidates`
  order). `service status` prints `machine NAME: relay, direct known
  (HOST, ...), ...` (cli.R78). Cooldowns are not shown. Tests:
  `TestMachineChannelNamesRoute`, `TestServiceStatusChannels`.

## Proposals (not built)

- Own the connection instead of resting on the pool. Go 1.27 has
  `http.Transport.NewClientConn` and `http.ClientConn`. The kept
  transport could hold one `ClientConn` per carrier, take a place with
  `Reserve`, wait with the caller's context when it fails, and race
  only when the connection takes no new requests. In 1.27.4 a reserved
  `RoundTrip` never waits; `Available` is 0 after a GOAWAY. Open: `Err` is nil for a connection that drains after a
  GOAWAY, so "full" and "takes no more" need another signal; the pool's
  retry of a request on a lost connection, the idle close and the
  `GotConn` trace (R67's measure) would be ours to build or check. It
  would replace `MaxConnsPerHost`, the strict setting and the bound of
  calls with one owner; the liveness rule stays. R82 shows the pool's
  rules can break the one-channel contract. The owner decides.

## Code map

- How a channel ends (R80-R83): federation-channel-end.md.
- `internal/federation/dialer.go`: `Dialer`, `Routed`, `DirectClient`,
  `DirectTransport`, `DirectError`, `RaceRecord`, `RaceLog`.
- `internal/federation/latency.go`: the windows per route kind.
- `internal/service/forwards.go`: `linkTransport` (the dialer of a
  pairing and its reader of the typed addresses), `link` (learns the
  routes), `WatchRoutes`.
- `internal/local/federation.go`: `fedDirect` (the path's handler and its
  socket transport), `advertisedRoutes`, `fedChannels` (the per-key count
  shared with the room, and `hosted`), `fedDirectChannels`.
- `internal/local/server.go`: `SetChannelRoute` for the path, the routes
  and the route memory of the service.
- `internal/federation/client.go`: `DirectPath`, `Room`, `Transport`
  (`NewTransport`, the bound of calls, `Better` and its pools, R100), `MaxCalls`, `MaxWork`,
  `MaxStreams`, `PingAfter`, `PingWait`.
- `internal/service/machines.go`: `GrantedKey`, `Federation.Routes`.
- `internal/rc/direct.go`: the budget and `Transporter` (rc-direct.md).
