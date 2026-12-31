# Relay: rooms

## Purpose

The one carrier of a Mac's phones, its paired Macs and tables (decisions
"2026-10-28 — Tables go through Cuejack's relay; Funnel is deleted" and
"2026-12-23 — The phone uses the Mac's room at the relay"). A room
is an open service of the relay: any Cuejack can open one, and nothing is
registered. The host opens its room with the room's secret and
keeps one socket to it; players reach the host through the
room. Their channel runs end to end inside (Noise IK, relay.R2):
the relay sees frame headers, sizes and timing, never plaintext, and
checks no membership (the host does, in the handshake). Both relays
serve rooms the same way: the Cloudflare Worker (`relay/`, the `Room`
and `Address` Durable Objects) and devrelay. When this machine hosts its
phones' and its federation room is in relay-hosted.md; a table's room is
table.R20 and table.R21. Part of the relay module.

## Rules

- relay.R61: Admission. `GET /v1/table/{room}/host` is the host's socket,
  `GET /v1/table/{room}` a player's; `{room}` is 64 lower-case hex, and
  any other path is not a room. In order: a method other
  than GET is 405; a request without a WebSocket upgrade is 426; a host
  whose `Authorization: Bearer` value is not a 43-character base64url
  secret whose SHA-256 (hex) is the room id is 401 `room secret refused`
  (constant-time compare); a host over its address's limits is 429
  (relay.R64). The `Bearer ` prefix is required as written; both relays
  refuse the same malformed values
  (`internal/relay/testdata/room-authorizations.json`). Every refusal has
  a short reason as its body. Tests (relay/test/rooms.test.ts): "refuses
  with a status and a reason", "refuses a malformed host authorization";
  `TestRoomRefusals`. Test: `TestCloudflareWorkerRooms`.
- relay.R62: A room is one object per room id (`idFromName`) and pairs
  the host's one socket with player sockets (relay.R35, relay.R36: frame
  checks, binding by channel id, `end` frames, hibernation from tags and
  attachments). A second host
  socket replaces the first (1008). A player is refused with 503 `host
  away` while no host socket is live, and with 503 `room full` and
  `Retry-After: 5` at 48 sockets other than the host's: the cap counts
  sockets still attached, so closing ones (a peer that never answers the
  Close) and those of an earlier host socket count until the runtime removes
  them ("counts sockets that never answer Close",
  `TestCloudflareWorkerClosingCap`). The end of the
  host socket closes every player socket with 1001 `host away`. The room
  stores nothing: it exists only while its host socket is connected.
  Tests: "forwards between the host and its players, and closes them
  when the host leaves", "caps the players of a room", "routes after
  hibernation"; `TestRoomForwardsAndClosesWithItsHost`,
  `TestRoomCapsPlayers`. Tests: `TestCloudflareWorkerRooms`,
  `TestHostAway`, `TestRoomBounds`.
- relay.R63: Socket limits. A frame is at most 64 KiB (1009). Each
  socket has a frame budget, a token bucket of 200 frames per second up
  to 2,000 for the host and 20 up to 200 for a player; a frame over it
  closes the socket with 1008 `frame rate limit`. A host socket lives at
  most 24 hours: the room sets an alarm at the host's open (devrelay: a
  timer) that closes it with 1000 `socket age limit`, events or not, and
  its players with `host away`; the host then opens the room again. A
  player socket never outlives its host socket. Tests: "closes a socket
  over its frame rate", "closes a silent room at its age by its alarm";
  `TestRoomFrameRate`, `TestRoomSocketAge`. Test:
  `TestFederationSendBurst`.
- relay.R64: Limits per client address (`CF-Connecting-IP`; an IPv6
  address counts by its /64), for the host's socket only: at most 60
  room opens in the last minute, else 429 `too many room opens from this
  address`; at most 64 open rooms, else 429 `too many open rooms from
  this address`; both with `Retry-After: 60`. An open room is a lease
  that the Worker takes from the address's `Address` object before the
  room accepts the host socket, and that the room gives back when that
  socket stops being live (its close, its replacement, its age). A lease
  older than 24 hours and 5 minutes is of a socket the age alarm closed
  even if its give-back was lost. `Address` keeps at most 124 rows and
  its alarm deletes them once no lease is current. devrelay counts the
  live host sockets per remote address the same way. A Mac's ingress
  socket (relay.R71) counts as one open room of its address, and its
  opens as room opens, with the same reasons. Tests: "counts an
  address's open rooms until their sockets close", "limits room opens
  per minute per client address", "counts an IPv6 client by its /64";
  `TestRoomOpensPerAddress`, `TestRoomOpenRoomsPerAddress`.
- relay.R65: Parity. devrelay's rooms are the Worker's: the same paths,
  statuses, reasons, close codes and limits. Both tests read the limits
  from `internal/relay/testdata/room-limits.json`. Tests: "uses the
  limits devrelay uses"; `TestRoomLimitsMatchTheWorker`. Test:
  `TestPaceBelowTheRelayBudget`.
- relay.R66: Cost. The `Room` object stores no key, opens no outbound
  socket, makes no fetch and forwards one frame per event; it sets one
  alarm per host open (relay.R63) and calls its address's `Address` once
  when the host socket ends (relay.R64). Only `Address` stores, a few
  rows per address, with one alarm.
  A room costs one host socket per hosted table, its players' sockets
  and their frames; the limits above bound one address's share. Other
  owners' table traffic uses the owner's Cloudflare account; on Workers Free a
  used-up quota refuses requests (fail closed, no billing). Deploying this
  needs the migrations and the owner's go (relay.R40). Test: "forwards between
  the host and its players, and closes them when the host leaves" (no field,
  no stored key).
- relay.R67: The host's side. `connector.ServeRoom` serves a room socket
  with a demux, a single
  writer, inbound bounds and channel lifetimes (relay.R11, relay.R17,
  relay.R57), the room's protocol label, its channel bound (a
  player's link, preview and leave can be open at once), and a drain:
  once the drain closes, the writer writes the frames already queued and
  closes the socket with 1000 `closed` (table.R8). It returns the
  socket's first cause (relay.R58; a drain's is `the room was closed`),
  and the keeper (relay.R85) logs it with relay.R58's lines; the name is
  `table <id>`, `federation`, `phones` or `ingress`. Tests:
  `TestRoomClosesWithTheTable`,
  `TestPerKeyLimit`, `TestRoomBounds`, `TestCloudflareWorkerRooms`.
- relay.R68: Conformance with the Worker. `ServeRoom` and a player's
  channel run against `wrangler dev` in temporary state, as relay.R39:
  `host away` before the host, another secret refused, two players'
  200 KiB messages echoed end to end, the drain, the player's close with
  1001 `host away`, and `host away` again after it. It skips unless `make
  relay-test` sets `CUEJACK_RELAY_WORKER_DIR`. Test:
  `TestCloudflareWorkerRooms`.

- relay.R85: The room helper that every host shares
  (`internal/relay/connector/rooms.go`). `RoomSecret` is HMAC-SHA256
  under the host key's private key of a label (a table's label and id,
  federation's, the phones' or the ingress's), `RoomID` its SHA-256, `RoomURL` the player path.
  `KeepRoom` dials the room's host socket with the secret, serves it
  with `ServeRoom`, and after a drop dials again with `RoomBackoff` (1 s
  doubling to 60 s, times 0.5 to 1.5), at least the relay's
  `Retry-After` (at most 15 minutes); a socket open for 60 s resets the
  backoff; there is no breaker and no state that waits for the owner; a wake cuts the backoff, never a `Retry-After` (relay.R89); a
  drain or the end of its context stops it. `DialRoom` opens
  a player socket and runs Noise IK to the pinned host key; a refused
  upgrade is a `RoomError` with the relay's status and reason. With
  `KeepAlive` (federation's players) the socket has the liveness of
  relay.R87-R89 (10 s pings beside the writes, the end after 25 s
  without inbound traffic, the wake probe) and a 10 s bound on each
  write; table players keep their in-channel ping (table.R11). Tests:
  `TestTablesThroughTheDaemon`, `TestRoomClosesWithTheTable`,
  `TestFederationDropAndReconnect`, `TestCloudflareWorkerFederation`,
  `TestBackoff`, `TestBackoffReset`.
- relay.R86: The carrier (`internal/federation/carrier.go`): a
  `net.Conn` over a `relay.Conn` for HTTP/2, with an envelope of its own
  (`relay.Conn` and the Worker are unchanged). `relay.Conn` reserves a
  message's first byte (4 a close, 5 the confirmation) and an HTTP/2
  write can start with any byte, so every message the carrier sends is
  `0x46` and 1 to `MaxMessage − 1` bytes of the stream; a longer Write
  is cut into such chunks in order under one lock, so two Writes never
  interleave. Read takes the next message, requires the marker and at
  least one byte after it, and otherwise closes the channel with
  `CloseProtocol`; every later Read and Write returns that error. The
  rest of a message waits for the next Read. Deadlines apply to a Read
  or Write in progress without ending the channel; Close sends the
  channel's close (relay.R6). Tests: `TestCarrierEveryFirstByte`,
  `TestCarrierRandomStream`, `TestCarrierChunks`,
  `TestCarrierConcurrentWrites`, `TestCarrierRefusesOtherMessages`,
  `TestCarrierDeadlineAndClose`, `TestHTTP2OverCarrier`; through
  `wrangler dev` (as relay.R68, `make relay-test`),
  `TestCloudflareWorkerFederation`.
- relay.R94: A player paces its writes. A `PlayerSocket` (federation's
  and tables' players) takes a token before each frame from a bucket of
  18 frames per second up to 180, a tenth below the relay's player
  budget (relay.R63); the relay's bucket starts full at its accept,
  before the player's, so the relay never closes a player for its rate.
  Below the burst a frame waits for nothing; past it a frame waits for
  the refill; the end of the write's context ends the wait at once. The
  budget is `relay.PlayerRate` and `relay.PlayerBurst`, which devrelay
  enforces and which `room-limits.json` checks against the Worker
  (relay.R65). Pings are control frames and not counted. Only player
  sockets pace: the host's budget is ten times larger and shared by its
  players. Tests: `TestPaceBelowTheRelayBudget`,
  `TestPacerWaitsOnlyPastTheBurst`, `TestPacerWaitEndsWithItsContext`,
  `TestFederationSendBurst`.
- relay.R95: A relay records a host socket (a room's host, a Mac's ingress socket) before its upgrade answer goes out, so a
  player, device or public request sent once the host's dial returns
  finds it. The Worker records it (`acceptWebSocket` and its attachment)
  in the same event that returns the 101; devrelay records a candidate
  before `Accept`, and a peer that comes meanwhile waits for its upgrade
  to end. The live host stays until the candidate's upgrade succeeds: a
  refused upgrade leaves it as it was, and a later candidate wins over
  an earlier one. Tests: `TestHostRecordedBeforeItsUpgrade`,
  `TestRefusedUpgradeKeepsTheHost`.

## Code map

- `relay/src/index.ts`: `openRoom` (relay.R61), `Room` (relay.R62, relay.R63), `Address` (relay.R64); a
  host socket's admission, lease and age alarm (`openHost`, `leaseOf`,
  `releaseLease`, `ageAlarm`) are shared with the ingress.
- `relay/src/protocol.ts`: the room path, limits, `roomOf`, `addressKey`,
  `spend`.
- `relay/test/rooms.test.ts`: the Worker's room tests.
- `internal/relay/devrelay/rooms.go`: devrelay's admission and limits; the
  forwarding is in `devrelay.go` (`runHost`, `runPlayer`).
- `internal/relay/connector/connector.go`: `ServeRoom` (relay.R67).
- `internal/relay/connector/rooms.go`: the shared room helper (relay.R85).
- `internal/relay/connector/pace.go`: a player's pace (relay.R94).
- `internal/federation/carrier.go`: the carrier (relay.R86).
- `internal/relay/testdata/room-limits.json`: the shared limits.
- `internal/relay/connector/rooms_cloudflare_test.go`: relay.R68.
