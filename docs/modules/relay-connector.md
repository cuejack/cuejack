# Relay: the relay service protocol and the host's side

## Purpose

The outer protocol between the endpoints and a relay service, a local relay
that speaks it (`internal/relay/devrelay`, for tests and development only),
and the host's side (`internal/relay/connector`): one outbound
WebSocket per room, which carries the channels of its players. The package
runs the host's side of each channel (relay.R2, relay.R7) and hands it to a
`relay.Handler` (the contract it shares with the direct listener,
rc.R227): the RC server for the phones' room, federation, a table. It knows
none of their operations. The rooms' admission, limits and keeper are in
relay-rooms.md, when this machine hosts one in relay-hosted.md.
Part of the relay module; the channel itself is in relay.md.

The connector's channels, its writer and its resources (relay.R11,
R17, R18, R48, R55, R57) are relay-connector-channels.md.

## Rules

- relay.R10: Forwarding. Every frame is one binary message of at most
  `MaxFrame` bytes; the relay reads only `relay.Header`. A player's first
  frame is a client hello whose channel id binds the socket (an id in use
  closes the new socket); every later frame is data of that id, else the
  socket closes. The host's hello, reject and data frames go to the socket
  of their id (none: dropped); the host's `KindEnd` closes that socket;
  a bound player socket that ends sends `KindEnd` to the host; the end of
  the host's socket closes every player socket (relay.R62). devrelay's
  forwarders hold one frame and write it with a blocking write: no queue or
  ping. Tests: `TestRouting`, `TestLoop`.
- relay.R13: Hostile relay. A dropped, reordered or repeated frame ends
  the channel on the side that reads it (relay.R4), and a repeated call
  is served once. Test: `TestHostileRelay`.
- relay.R46: Failed handshake diagnostics. Each failed `relay.Accept`
  logs one fixed cause class: authorization refused, handshake decrypt or
  protocol error, timeout, or transport closed. After message 1 authenticates
  the device key, it includes the first 8 bytes of SHA-256 of that public
  key in hex; before that it says unknown. No underlying error text, key,
  secret is logged. One limiter per socket: at most one line per class per window (relay.R111),
  five fixed buckets, with the suppressed count in the next line. A channel only
  queues a line without blocking (8 lines; a line the full queue cannot
  take counts as suppressed); one writer per socket does the sink
  I/O, so a blocked sink never holds a channel, cancellation or reconnect.
  A fifth class, busy (rc.R55), counts the hellos refused for want of
  a channel the same way (the room's bound, or the handler's `ErrBusy`).
  Tests: `TestHandshakeDiagnostics`, `TestHandshakeDiagnosticsFlood`,
  `TestHandshakeDiagnosticsBlockedSink`,
  `TestHandshakeDiagnosticsBlockedSinkDrops`.
- relay.R50: Paired-key interop. `RelayInteropTests.directThenRelay`
  pairs on the direct route alone (the text without its relay, while the Mac
  hosts its room) with a fresh key
  and name (rc.R63): the key is confirmed from the answer, the room comes
  from the authenticated answer, nothing
  waits for the owner, and a channel through the relay with that key
  serves the device; a fresh unknown key in the same room is refused once no
  code is live. Temporary state and synthetic workers only. A passing
  local test does not establish the phone's stored pin, device key,
  selected endpoint, network or binary.
- relay.R58: Socket log. `<name>: room connected at <time>` when the socket
  opens; `<name>: room connection lost at <time> after <life>: <cause>` when
  it ends, times in UTC. The cause is the first one: the relay's close
  code, the class of a failed read or write (relay.R113), a write past its timeout, 25 s
  without an inbound frame (a half-open socket, relay.R87), no answer
  after a wake (relay.R89), or a relay that did not take frames. Each
  loss ends every device channel of the socket. Tests:
  `TestMacSocketLoss`, `TestRoomClosesWithTheTable`. Device-channel
  routing evidence is exposed without changing I/O errors (relay.R84;
  `TestChannelDiagnosticError`).
- relay.R80: Last ping on the loss line. The loss line of relay.R58 ends with `; last ping answered <d>
  before` or `; no ping answered`. Every socket pings each 10 s
  (relay.R87), so an answer less than 10 s before the loss shows that
  the path carried
  traffic until the end: no idle timeout of the relay, the edge or a
  proxy ended it. Tests: `TestMacSocketLoss`, `TestLastPong`,
  `TestRoomClosesWithTheTable`.

## Code map

- `internal/relay/outer.go`: frame kinds, `KindEnd`, `Header`,
  `EndFrame`, `RejectFrame`.
- `internal/relay/devrelay/devrelay.go`: `Server` (with the `Tamper`
  hook of a hostile relay) and the forwarding; `rooms.go`: relay-rooms.md.
  `cmd/cuejack-devrelay` runs it on a loopback address; it is
  not shipped or installed.
- `internal/relay/connector/connector.go`: `Room`, `ServeRoom`, the socket's
  demux and channels; `rooms.go`: the keeper (relay.R85); `backoff.go`: its
  delay; `diagnostics.go`: bounded handshake logs.
