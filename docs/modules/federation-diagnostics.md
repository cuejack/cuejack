# Federation: diagnostics of the channel

## Purpose

What the federation channel tells the owner: the log line of a failed call
or an ended room with its typed cause (R61), the latency windows (R67) and
the channel record of the runtime health (R68). The transport itself is
federation-transport.md.

## Rules

- federation.R61: The log keeps a cause, in typed fields only. A
  diagnosis (`federation.Diagnose`) takes from an error its kind
  (deadline, canceled, relay close, relay refusal, peer close, status,
  decode, redirect, envelope, socket end, socket close, reset, eof,
  closed, resolve (a name that did not
  resolve, federation.R77), network, other), a code (the
  WebSocket close code, the HTTP status, the peer's close code), the
  relay's reason class (`connector.ReasonClass`: one of the reasons the
  relays give, else `other`) and a class (a status's code when it is in
  `RefusalCodes`, the codes Cuejack's refusals use, else `other`; `unread` for a refusal not read as one whole document; a network
  operation; else the error's Go type). It never copies the error's text: a refusal's
  message or a body can reflect what the request carried. The send
  boundary of a delegate (to a machine or a session), send or control
  (`recordOutcome`) owns the forward's diagnostic, and no other log line
  prints a forward's error or stored reason: it logs `cuejack:
  federation: forward <id> to machine <name>: outcome unknown:
  <diagnosis>` once when the forward the store returns is unknown (a
  send error; a receipt of an old history or an ended pairing, `answer
  not accepted`; a 4xx after the pairing ended), and nothing when the
  store kept a committed or refused outcome (a notice that came first).
  A settle, which shares the receipt code, logs nothing; the settle at
  start logs only `cuejack settle: <n> forwards stay unknown`. The
  pairing, notice and machine view loops log a diagnosis, not the
  error's text. When a pairing's channel ends and A did not close it,
  the log gets `cuejack: federation: the channel to machine <name>
  ended: <diagnosis>`; `connector.RoomError` keeps the relay's close
  code for it, its text unchanged. The trust boundary: Noise hides only
  the channel's frames. The WebSocket upgrade and its authentication
  (the room host's `Authorization: Bearer <room secret>`) are plaintext
  to the TLS endpoint, so a relay's refusal body and close reason are
  untrusted and can reflect them; the room host's refusal line logs
  `<name>: the relay refused its room (HTTP <status>, <reason class>)`.
  An unknown forward stores the diagnosis
  (federation.R14). The federation test fixtures keep each
  daemon's log and print it when a test fails. Tests:
  `TestFederationLogsUnknownCause`, `TestFederationLogKeepsNoBody`,
  `TestFederationLogUnknownOnce`, `TestFederationRestartLogKeepsNoBody`,
  `TestFederationNoticeBeforeSendErrorLogsNothing`,
  `TestRecordOutcomeLogsByStoredState`,
  `TestRecordOutcomeLogsLateRefusal`, `TestDiagnoseKeepsTypedFields`,
  `TestRefusalCodesCoverTheService`,
  `TestHostRefusalLogKeepsNoCredential`, `TestRoomEndedNotForOwnClose`,
  `TestRoomEndedPeerCauseSurvivesClose`,
  `TestRoomEndedKeepsRelayCloseCode`,
  `TestPlayerRelayCloseBothDirections`,
  `TestPlayerWriteTimeoutIsDeadline`,
  `TestUnknownForwardReasonKeepsNoPeerText`.
- federation.R67: Call latency, in memory. Each pairing's kept
  transport (R37) has one `federation.Latency`: the round trips of its
  newest 64 calls (`LatencyWindow`; an older call leaves the window),
  the newest one, and p50 and p95 by nearest rank over the window. A
  round trip runs from when the call has the channel (httptrace
  `GotConn`, so a dial is not in it) until its answer's header came; it
  includes B's work for the call. The two long polls, the notice pull
  and the status view, are not measured. A round trip enters the window
  in `Client.call` when its answer's header came with status 200;
  nothing after the header (the body, its decoding, an endpoint's own
  checks) changes that, and a transport error before the header or any
  other status admits nothing. The record is evidence about the route,
  and the measured span is complete at the header. Nothing is stored and
  no wire field changes; a daemon start begins empty. Tests:
  `TestLatencyWindowKeepsNewest`, `TestLatencyMeasuresCallsNotDialsOrPolls`,
  `TestLatencyAdmitsAt200`, `TestFederationChannelRecord`.
- federation.R68: Route and reconnects, read by the owner. The record
  also counts the channels the transport opened, the newest one's open,
  and its end when this side did not close it (R61's `Ended`; shown
  until the next open). `Latency.Dial` publishes a channel's number
  before it watches the channel's end (`Carrier.OnEnd`), so an end that
  comes during the open is kept, an older channel's late end never
  marks a newer one, and a failed dial opens nothing. The route is
  federation.R71's. The
  owner's runtime health (service.R132, owner socket only) lists each
  active pairing that has a transport since the start, by name, and
  `service status` shows one line for each (cli.R78): `machine NAME:
  relay, connected 3m ago, 2 connects; 64 calls, last 420ms, p50 380ms,
  p95 1.2s`, after `channels: in memory since the daemon started; p50
  and p95 of the newest 64 calls`. Tests: `TestLatencyConnectAndEnd`,
  `TestLatencyEndDuringOpen`, `TestFederationChannelRecord`,
  `TestServiceStatusChannels`, `TestRuntimeChannelsOwnerOnly`.

## Code map

- `internal/federation/diagnose.go`: `Diagnose` (R61).
- `internal/federation/latency.go`: `Latency` (R67, R68).
- `internal/service/channelhealth.go`: the channels' part of the
  runtime health (R68, rc.R226).
