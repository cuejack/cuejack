# Relay: socket liveness, wake and network change

## Purpose

How the daemon's relay sockets find a dead path and come back fast
(decision "2026-11-04 — Reconnection: fast and unnoticed"). It covers every
socket of this process to a relay: a room host's socket (relay-connector.md),
the
ingress socket (relay-ingress.md), a federation
player's socket (relay-rooms.md, relay.R85). Dials, backoff and
`Retry-After` stay as relay.R85 says; nothing here resends
a frame or keeps one at the relay (relay.R4, federation.R41). The phone's
side is rc-reconnect.md.

## Rules

- relay.R87: Liveness by inbound traffic. Each socket pings the relay
  with WebSocket protocol pings every 10 s. Any inbound frame (a data
  frame, a control frame such as a channel's end, or a pong) proves the
  path. A socket that received nothing for 25 s ends with the cause
  `nothing received for 25s` on its loss line (relay.R58, with
  relay.R80's last ping). So a half-open socket (a proxy or the edge
  dropped it without a close, and writes still succeed) is found 15 to
  25 s after its last inbound frame, not 10 to 40 s as with the former
  30 s ping and 10 s pong bound. A failed ping alone ends nothing; the
  silence does. Cloudflare: protocol pings are answered at the edge and
  cost no request at the Durable Object, so the 10 s pings change no
  billed request count. Tests: `TestSilenceEndsSocket`,
  `TestPongsKeepSocket`.
- relay.R88: The ping never blocks a write. The socket's writer writes
  only frames, each bounded by 10 s (a write past it drops the socket:
  `a write did not finish in time`); each ping runs in its own goroutine
  beside it and waits for its pong at most 25 s, so no frame waits for a
  pong. A federation player's socket keeps its 10 s bound on each write.
  Tests: `TestPingDoesNotBlockWrites`, `TestLiveWriteBound`,
  `TestDirectWriteBound`.
- relay.R89: A wake. A wake reaches every relay socket and keeper of
  the process once, with its kind. A reader that reads kinds keeps its
  position in the wakes and reads the strongest kind since it, so one
  that reads late skips no wake (a number per wake, the latest number
  per kind; no queue). An open socket pings at once; then,
  after a wake from sleep (`connector.Wake`), it ends (`no answer after
  a wake`) when nothing arrives in 2 s, and one that answers stays;
  after a network change (relay.R90: a new gateway, or the network
  unreachable or reachable again on the same interface) it ends only by
  the silence of relay.R87, so a slow pong on a congested path does not
  end a live socket; after the default route moved to another interface
  it ends at once (`the default route moved to another interface`),
  because its path is gone. On every kind a keeper waiting in its
  backoff (the ingress's, a room host's) dials at once; a
  relay's `Retry-After` is never cut. A dial
  still connecting 2 s after a wake is dropped, and the next dial starts
  at once; a federation player's upgrade (`DialRoom`) is dropped at the
  same 2 s, and its caller dials again (federation.R44). Tests:
  `TestWakeProbe`, `TestNetworkChangeSlowPong`,
  `TestDefaultRouteMovedEndsSocket`, `TestWakeCutsBackoff`,
  `TestWakeFencesPlayerUpgrade`, `TestWakeBroadcast`,
  `TestDirectWakeProbe`, `TestWakeCursor`, `TestWakeResetsRouteMemory`.
- relay.R90: The daemon's watch. The daemon fires a wake after a wake
  from sleep or a network change and logs `relay: <cause>; checking the
  relay connections`. A wake shows by the clocks: every 5 s it compares
  the wall clock with the monotonic clock, which stops while the machine
  sleeps; a wall clock that moved more than 5 s beyond it is a wake. On
  macOS a network change is a change of the unscoped default routes
  (to `0.0.0.0` or `::`, IPv4 or IPv6, a VPN's split ones included):
  a routing socket message (`AF_ROUTE`, standard library, no cgo) that
  adds, deletes or changes such a route starts one check 1 s later,
  which reads the routing table (`NET_RT_DUMP`) and compares its
  default routes with the last check. Scoped default routes (one per
  utun, bridge, awdl or llw interface), host routes, interface and
  address messages start nothing, and a check that finds the default
  routes as they were fires nothing. A family whose default routes are
  on other interfaces than the last time it had one is a move
  (`the default route moved from <if> to <if>`); a new gateway or a
  default route again on the same interface (`the network is reachable
  again`) is a network change, and so is no default route (`the network became
  unreachable`). Events within 500 ms are
  one wake of the strongest kind (move, then sleep, then network change). Linux watches the clocks only. Untested
  on a real sleep; tests inject the clocks, routing messages and tables.
  Tests: `TestWatchClockWake`, `TestRelayWakesSettle`,
  `TestDefaultRouteMessage`, `TestParseDefaults`, `TestWatchDefaults`,
  `TestWatchNetworkStops`, `TestWakeResetsRouteMemory`.
- relay.R113: A failed dial, read or write is a class in the log, never
  the error's text. A close from the relay is `the relay closed it (code
  <n>)`; any other read or write failure is `<stage> failed
  class=<class>`, stage `read` or `write`. A dial that got no answer is
  one line per outage, `<name>: cannot connect: class=<class>`, from a room's
  and the ingress's keeper, and a `ReachError` (`reach the relay: class=<class>`) for a room
  host (its table's link error) and a federation player; the error keeps
  its cause for `errors.Is` and `errors.As`. Classes: `eof`,
  `unexpected-eof`, `reset`, `broken-pipe`, `refused`, `unreachable`,
  `closed`, `resolve`, `tls`, `deadline`, `canceled`, `os code=<errno>`,
  or `other type=<Go type>`. One classifier (`transportClass`) serves
  them all: every socket of `Live` (the ingress's and a room
  host's loss lines) and every dial. The
  WebSocket library's text (`failed to get reader: failed to read frame
  header: EOF`) is now `read failed class=eof`. Tests: `TestReadEndIsClassed`,
  `TestTransportCause`, `TestDialFailureIsClassed`, `TestMacSocketLoss`.

## Code map

- `internal/relay/connector/liveness.go`: `Live`, the one live
  WebSocket transport (federation.R74: liveness, write bound, cause);
  `liveness` (pings, silence, the wake kinds), `Wake`, `fire`,
  `wakeCursor`, `cutOnWake`. `serveSocket` (connector.go) and `PlayerSocket`
  (rooms.go, with `KeepAlive`) read and write through `Live`.
- `internal/relay/connector/watch.go`: `Watch`, the clock watch and the
  merge of events; `watch_darwin.go`: the routing socket,
  `defaultRouteMessage` and the default-route check `watchDefaults`; `watch_other.go`: no network watch.
- `internal/local/server.go`: the daemon loop that runs `Watch`.
