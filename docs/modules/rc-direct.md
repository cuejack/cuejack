# Remote Control: the direct listener's acceptor

## Purpose

How a peer reaches the Mac without the relay (decision "2026-11-11 — Direct
routes race the relay"): the owner web listener (rc.md rc.R1, R2,
loopback only, reached through the
owner's proxy) upgrades a path to a WebSocket of relay frames with the
Noise handshake inside, and hands the channel to the path's handler. One
upgrade function serves every path. The native channel itself is in
rc-channel.md; the budgets and the federation path's keys are in
federation-direct.md (federation.R72, R73). Part of the rc module.

## Rules

- rc.R53: Routes. Through the relay the connector hands each channel to
  `rc.Server.ServeChannel` (relay.R55). Direct: `GET /v1/channel` on the
  owner web listener is a WebSocket of binary frames, one relay frame
  each, with the Noise handshake inside (rc.R227). It passes rc.R2's
  Host check; an `Origin`, which only a browser sends, must be the
  host's origin, else 403. It takes one count of the path's budget of 8
  before the 101 (none free: 503) and holds it until the socket closed;
  a refusal frees it before its answer is written (federation.R72).
  rc.R2's request slots do not reach the upgrade. Until the upgrade
  succeeds it keeps the listener's deadlines, so a refused or incomplete
  upgrade (426) ends as any request does; only a hijacked connection
  loses them. Without the Mac key (`SetMacKey`) every path is 404. The
  daemon's stop closes a direct channel with code 4. On this bodyless
  request net/http's `ReadTimeout` covers only the request read: it
  clears the read deadline before its background read. The
  `WriteTimeout`, set after the request read, stays until the 101 is
  written (the 101 is flushed before the hijack); the hijack then clears
  both deadlines, and rc adds no clear of its own. A timeout that passes
  before then fails the upgrade, so the test's listener holds every
  ordinary deadline, even one that expired before it was seen, until the
  channel is open; only a clear and net/http's forced read abort apply at
  once. The test then arms the held deadlines and calls after the latest
  one (order, not a margin); a connection that kept its deadlines ends
  when they are armed. The daemon's 30 s `ReadTimeout` and 75 s
  `WriteTimeout` (local remoteServer) leave the upgrade, which follows
  the Host, Origin and budget checks within milliseconds, far inside them.
  Tests: `TestChannelDirectRoute`,
  `TestChannelHeldDeadlineAgedBeforeHold`,
  `TestChannelHeldDeadlineKeptEndsChannel`, `TestChannelFailedUpgrade`,
  `TestChannelIdentity`, `TestChannelRefusalFreesCount`,
  `TestChannelBudget`, `TestConcurrencyBound`, `TestPairAndRead`,
  `TestRefusals`.
- rc.R227: One acceptor. `rc.Server.ServeHTTP` dispatches by path to one
  upgrade function. Each path has its own Noise label, budget and
  handler, set before serving with `SetChannelRoute(path, label, budget,
  handler)`; rc does not import federation. `/v1/channel` has
  `cuejack-owner-relay/v2`, 8 and the RC channel; the daemon adds
  `/v1/federation` (federation.R73). A label never completes on another
  path. A handler with `Open` (`rc.Opener`) that is closed makes its path
  404 before any count is taken. The handler contract is
  `relay.Handler`, declared once for this acceptor and the relay
  connector: `AuthorizeRelay` returns a release, which the acceptor runs
  exactly once after the handshake and the handler returned and the
  socket closed, on every exit: a Noise error, an unconfirmed
  handshake, the handler's end, the peer's close and the daemon's stop.
  An `AuthorizeRelay` error leaves nothing reserved: a release returned
  with it never runs. A context cancel alone releases nothing.
  `relay.MacConfig` is unchanged. A handler that is an `rc.Transporter`
  gives each accepted socket its transport, with the socket's life (the
  federation path: `connector.Live`, federation.R74); the acceptor
  closes it, and waits for it when it has `Wait`, after the handler
  returned and before the release. Without it a socket is one binary
  message per frame, with no liveness (the native channel has rc.R61).
  `HTTPSHosts` gives the owner's https Host names as `New` got them, for
  the routes a machine advertises (federation.R70). Tests:
  `TestAcceptorReleasesOnce`, `TestAcceptorLabelByPath`,
  `TestAcceptorClosedRoute`, `TestAcceptorRoleByTable`,
  `TestAcceptorHandlerTransport`, `TestServerHTTPSHosts`.

## Code map

- `internal/rc/direct.go`: `SetChannelRoute`, `channelUpgrade` (budget,
  upgrade, handshake, release), `directChannel` (the native channel's
  handler) and the WebSocket transport.
- `internal/rc/rc.go`: `ServeHTTP`'s dispatch by path.
- `internal/relay/handler.go`: `Handler`, the contract of both acceptors.
- `internal/local/server.go`: sets the federation path on the handler.
