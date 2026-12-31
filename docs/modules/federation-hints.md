# Federation: dial hints

## Purpose

The dial hints that a machine gives with its routes: which hints B sends, and
how A uses them when a name does not connect. Part of the federation module;
its purpose, other rules and
code map are in federation-addresses.md and federation.md.

## Rules

- federation.R78: Dial hints, B's side. With its routes, B gives the IPs that
  each route's name resolves to on B,
  so that a peer whose DNS cannot resolve the name can still connect
  (evidence: the decision of R77). `DialHints` looks the names up with
  B's system resolver in the background: at the daemon's start, every
  10 minutes (`HintRefresh`) and at each wake. Bounds: 2 s per name
  (`HintLookup`), one name after another, the first 8 routes, at most 4
  IPs per name (`MaxHints`) in the resolver's order, a repeat once. Each
  IP passes `ParseHint`: `ParseDial`'s rules after an IPv4-mapped answer
  is unmapped, and no loopback address (it is B's own machine only). A
  route whose host is an IP address, a name that does not resolve and
  a failed or timed-out lookup have no hint; each refresh replaces all
  of them. The health answer reads the cache (`Get`) and never waits
  for a lookup; before the first lookup ended it has none, and the
  daemon's start does not wait for one. Wire: `Health.hints`, an object
  beside `routes`, route URL to IP texts, omitted when empty; `routes`
  is unchanged. An older A ignores the member; an older B sends none.
  The phone's stream answers do not carry hints: rc.R228 fixes `routes`
  for an epoch and hints can change inside one. Tests: `TestDialHintsLookup`, `TestHealthHintsWire`,
  `TestDialHintsEndToEnd`.
- federation.R79: Dial hints, A's side.
  - Kept: `Learn(routes, hints)` keeps a hint only with a `wss://`
    route of the same answer, by the route's text as the answer names it; an entry
    for any other address (one the machine does not advertise) is
    dropped, so a hint cannot be set for another machine's address or
    for a typed one the machine does not advertise. Each IP through
    `ParseHint`, the first 4, a repeat once; in memory only, replaced
    by each health answer like the routes. A typed `wss://` address
    without a pin whose host the machine also advertises takes that
    route's hints (`Candidates` keeps one candidate per host).
  - Order of trust at the dial of one candidate: a typed pin (R77)
    dials only the pin; else the name, by this Mac's own lookup; only
    when that dial gave no TCP connection (a lookup that did not find
    the name or did not answer, or a connect error of its addresses: a
    fake-ip proxy answers a name it cannot reach with an address that
    then refuses or does not answer), the hints in order, each to the
    address's port. The line is the TCP connection: a failure after it
    exists (TLS, the certificate, the upgrade, Noise) is the name's own
    answer and tries no hint. All of it is inside the candidate's one
    connect bound (4 s, R69), shared so that a black-holed address
    cannot use it all (`share`): the name's TCP connect gets half of it,
    hint i of n gets 1/(n-i+1) of the rest, so each next hint and the
    TLS handshake and upgrade after the last keep a part (one hint: 2 s,
    1 s, at least 1 s left). A working connect ends in milliseconds, so
    a part only cuts a connect that would not end. No parallel dial is
    added: the relay already runs beside the candidate (relay.R99), and
    a slow name can lose to it before a hint starts. One candidate keeps
    one identity (the address's host), one route memory entry and one
    cooldown (relay.R99-R101). An address without hints is dialed as
    before, with the whole bound.
  - The dial: `withHints` is R77's path, a clone of the transport with
    only `DialContext` changed (`redial`), so the request's Host, the
    TLS server name and the certificate check use the name, and the
    Noise key check is unchanged.
  - The race line has ` (hint IP)` after the host of a candidate that
    dialed by a hint, the IP of its last hinted attempt
    (`RaceRecord.Hints`, by host: a host has one candidate in a race);
    a pinned candidate has its ` (dial IP)` (its `Via`) and no hint.
  - Accepted exposure (decision "2026-11-12 — A machine tells its
    peers the IPs of its direct names"):
    a hint lets a paired peer bind a name it does not control to an IP.
    So this Mac can complete TLS for a third party's name, at an IP the
    peer chose, and send that party one upgrade request. Neither the
    name alone, nor the IP alone (the certificate has no IP SAN), nor a
    name the peer controls (the certificate is for another name) can
    cause this. What still holds: TLS verification of the name; the
    request carries no credential (the direct client has no proxy,
    cookie jar, client certificate or added header: `DirectTransport`,
    `DirectClient`, `connect`); Noise stops the third party from acting
    as the paired machine, so it gets no federation call. The owner
    accepted this added authority before the Noise handshake because
    paired machines are the owner's own. Test:
    `TestHintReachesNamedVirtualHost` (the exposure, and the three
    controls that do not reach it).
  - Failure cases: B's view of its name can be wrong for A (split
    horizon, a LAN or tailnet address that A cannot reach). Then the
    hinted dial fails like any direct candidate, cools down
    (relay.R101), and the relay serves.
  Tests: `TestLearnHints`, `TestHintedDial` (a loopback TLS listener
  for a `.invalid` name: the hints in order after not-found and after a
  lookup timeout, none after a name that connects, also when its TLS
  then fails, the typed pin wins, a wrong name fails at TLS),
  `TestHintAfterFakeIPConnectFailure` (a synthetic loopback DNS answer
  whose address refuses TCP), `TestHintAfterBlackHole` (the shared
  bound), `TestHintReachesNamedVirtualHost`, `TestHealthHintsWire`,
  `TestDialHintsEndToEnd`.

## Code map

- `internal/federation/address.go`: `ParseAddress`, `ParseDial`,
  `ParseHint`, `ParseTyped`, `TypedAddress`, `Routes`, `Unusable`, `Addresses`
  (`Learn`, `Candidates`, `Learned`).
- `internal/federation/hints.go`: `DialHints` (R78).
- `internal/federation/dialer.go`: `pinned`, the candidate's `Via`,
  `withHints`, `redial`, `RaceRecord.Hints` (federation-direct.md).
- `internal/federation/diagnose.go`: the resolve class
  (federation-diagnostics.md).
