# Federation: direct addresses

## Purpose

Which direct addresses a race to a paired machine tries: the ones the machine
advertises (learned), the ones the owner types, the IP that a typed address can
dial (decision "2026-11-12 — A typed address can name the IP to dial"),
and the dial hints that a machine gives with its routes.
How a candidate connects and races is federation-dialer.md
(federation.R69), federation-direct.md (federation.R71) and relay-route.md (relay.R99-R102).

The dial hints (federation.R78, R79) are federation-hints.md.

## Rules

- federation.R70: Addresses, learned and typed. `Health` carries
  `routes`: what
  B's running direct listener accepts, read once at the daemon's start
  from the https Host names its rc server got (`HTTPSHosts`), never from
  a later settings value. The value is fixed for the daemon's life, and
  the phone's stream answers name the same one (rc.R228, whose answers
  without a body rest on that). Each is `wss://host[:port]`; loopback names are
  left out, a repeat is one, the order is the owner's, and the first 8
  stay (a cut is logged at start). Without a listener it is empty. A
  keeps the set per pairing in memory (`federation.Addresses`), with the
  dial hints of its routes (R79): each health read replaces it, and an
  empty answer (the listener is off) drops it. An address is `wss://host[:port]` of at
  most 200 bytes, a DNS name or an IP address (IPv6 in brackets; the
  phone's parser shares the cases of `testdata/addresses.json`,
  rc.R229), in ASCII (checked on the bytes, before the lower case),
  without userinfo, path, query or fragment, in lower case and without
  `:443`; `ws://` only for
  a loopback host. An entry that is not one is dropped alone.
  Typed: A's owner can type up to 8 addresses per pairing (`cuejack
  machine address`, cli.R91, service.R149), for a machine that
  advertises none or a name only A's side knows, each with an optional
  IP to dial (R77). They are stored with the pairing (task.R172,
  task.R189), in the same form, checked by the same parser
  (`ParseAddress`, `ParseTyped`); an invalid one is refused, never stored. A stored
  entry that the parser now refuses is skipped by the race, shown as
  not valid and removed by its text (service.R149). They are
  A's view of that machine: the owner settings sync (owner.R10) does not
  carry the pairing, so another Mac does not get them. The dialer reads
  them from the ledger at the start of each race (`Dialer.Typed`; a
  failed read fails the dial, nothing races), so a change takes effect
  at the next race and does not close a live channel (relay.R102).
  A race's order: the typed addresses in the owner's order, then the
  learned ones, the address of the last direct channel first, then B's
  order; an address is in the list once, at its first place. The first 3
  that are not in cooldown race (relay.R99); a typed address has the
  same memory and cooldown as any other (relay.R101). Accepted: a paired
  machine names hosts that A sends one upgrade request to. Tests:
  `TestAddressParse`, `TestRoutesAdvertised`,
  `TestHealthReplacesAddresses`, `TestTypedAddressesFirst`,
  `TestTypedAddressRaces`, `TestRoutesFromRunningListener`,
  `TestServerHTTPSHosts`, `TestFederationRoutesEndToEnd`,
  `TestTypedAddressEndToEnd`, `TestLegacyTypedAddressLeaves`,
  `TestStaleAddressFallsBack`, `TestUpgradeRaceReadsTypedAddresses`.
- federation.R77: The dial IP of a typed address. The owner can give a
  typed address one IP to dial (`machine address NAME --add URL --dial
  IP`, cli.R94, service.R156), so that a direct route does not depend on
  this Mac's DNS (evidence: the decision). It is a neutral capability.
  - Form: one parser, `ParseDial`: an IPv4 address in dotted decimal or
    an IPv6 address without brackets, at most 45 bytes. Refused: a name,
    a port, brackets, a prefix, a zone (`%en0`), an IPv4-mapped IPv6
    address (write the IPv4 form), an IPv6 link-local address (it needs
    a zone), the unspecified address and a multicast address. Stored as
    `netip.Addr.String()` (lower case, IPv6 compressed). Only a `wss://`
    address can have one (`ParseTyped`): `ws://` is plain text and
    loopback only.
  - One pin per address: an add of a typed address with another dial IP
    replaces its pin in place, an add without one removes it (task.R189).
  - One typed entry per host. The race keys a route on its host and runs
    one candidate per host (relay.R99), so `ws://` and `wss://` of one
    loopback host, or a second spelling of one host, would leave one
    entry that never runs. The service refuses such an add with
    `conflict` (service.R156); a remove of the first in the same call
    lets it in. `Candidates` keeps one address per host too (the first:
    typed before learned), so every candidate is one that runs; an old
    stored duplicate is skipped there.
  - Only typed addresses. A learned address never carries a dial IP:
    `Learn` takes the machine's texts and `ParseAddress` refuses any
    other form. A typed address that is also learned races once, at its
    typed place, with its pin, and without the machine's hints. What a
    peer can add is a dial hint, used only after the dial by the name
    gave no TCP connection (R79).
  - The dial: the connection goes to the dial IP and the address's port
    (443 without one). The request's Host, the TLS server name and the
    certificate check use the address's name, as without a pin; the
    Noise handshake checks the machine's key as before. The pin adds no
    trust and removes no check. `pinned` clones the direct client's
    transport and changes only its `DialContext`, so R69's rules stay
    (no proxy, no kept connection, HTTP/1.1, 16 KiB of headers).
  - The race is unchanged: the candidate's identity, its route memory,
    cooldown and the record's host are the address's host
    (relay.R99-R101). The pin is part of the candidate that runs
    (`route.Candidate.Via`, `dial IP`) and the race line reads it from
    that candidate's attempt (`Attempt.Via`), so it names only an IP that
    was dialed, and the failure of a stale pin names its IP; `machine
    address` and `machine list` show `wss://name (dial IP)`.
  - A name that does not resolve fails with its own class, from the
    error's type (`*net.DNSError`): `resolve class=not-found`, `timeout`,
    `canceled`, `temporary` or `failed`, for any candidate and any
    `Diagnose` caller, in place of `network class=dial`. It is tried
    before the deadline: Go's resolver wraps a context's end in its
    DNSError, and a lookup that timed out is `resolve class=timeout`; a
    bare deadline stays `deadline`.
  Not built: the phone's typed addresses, the LAN
  listener. Tests: `TestDialParse`, `TestLearnedAddressNoPin`,
  `TestPinnedDialVerifiesName`, `TestRaceAttemptVia` (a loopback TLS
  listener with a certificate for a `.invalid` name; the wrong name
  fails at TLS), `TestResolveClass`,
  `TestPinnedRecordUsesFirstHostCandidate`,
  `TestResolveTimeoutWithDeadlineCause`, `TestTypedAddressPin`,
   `TestMachineAddressPin`,
  `TestMachineAddressOneHost`, `TestMachineAddressCommand`.

## Code map

- `internal/federation/address.go`: `ParseAddress`, `ParseDial`,
  `ParseHint`, `ParseTyped`, `TypedAddress`, `Routes`, `Unusable`, `Addresses`
  (`Learn`, `Candidates`, `Learned`).
- `internal/federation/hints.go`: `DialHints` (R78).
- `internal/federation/dialer.go`: `pinned`, the candidate's `Via`,
  `withHints`, `redial`, `RaceRecord.Hints` (federation-direct.md).
- `internal/federation/diagnose.go`: the resolve class
  (federation-diagnostics.md).
- `internal/service/machineaddress.go`: `MachineAddress`, the owner's
  typed addresses and the learned ones of a pairing (service.R149,
  R156).
- `internal/task/machines.go`: `TypeAddress` (task.R172, R189).
