# Relay: the connector's channels

## Purpose

How a room's host socket carries its channels: how
many channels live, one channel per device key, the hand-off to the
handler, the bounded inbound queues, the one bounded writer and the
resources the socket side keeps. Part of the relay module; its purpose,
other rules and code map are in relay-connector.md and relay.md.

## Rules

- relay.R11: Channels. A socket accepts a client hello for a new
  channel id while fewer than `Room.MaxChannels` channels live (48 in the
  daemon's rooms, the relay's cap of players); a channel counts from its
  hello until every goroutine of the channel has exited, not until it
  leaves the table. One more gets
  reject 3 (busy) and `KindEnd` before any handshake. RC has its own bound
  of live channels (rc.R55). Each
  channel is a `relay.Transport` over the socket with a bounded inbound
  queue (relay.R57), and has one lifetime context: its end (`KindEnd` from
  the relay, the socket's end, its own close, a failed handshake)
  cancels every wait of the channel (socket send, handshake, handler,
  close write) and sends `KindEnd` once. No frame is delivered after
  its channel ended: the end drops the frames still queued, and a read
  returns the end, never a queued frame. `Authorize` runs
  in the handshake (relay.R2), and after it the channel goes to the
  handler's `ServeChannel` for its whole life (relay.R55). A handler may
  return a reservation release from `AuthorizeRelay`; the connector calls
  it once after the handler returns and the transport ends, also when a
  handshake fails, and never when `AuthorizeRelay` returned an error.
  Handler cancellation during overload does not release it. Tests:
  `TestLoop`, `TestMacSocketLoss`, `TestNoFrameAfterEnd`,
  `TestChannelEndWhileSendBlocked`, `TestAdmissionUntilGoroutinesExit`,
  `TestChannelReservationLifetime`. Cancellation happens before waiting
  for queue cleanup; diagnostics cannot gate it (relay.R84). Tests:
  `TestChannelCancelWhileQueueLocked`, `TestChannelPairRefusals`.
- relay.R55: Channels go to the handler. A socket accepts only its room's
  protocol label (`Room.Protocol`; "" is `ProtocolV2`, relay.R53) and hands
  each channel, after its handshake, to the `Handler`'s `ServeChannel`
  for its whole life; the package then only carries its
  frames. How many channels a key holds is the handler's: the phones' keeps
  one per device on both routes (rc.R55), federation's and a table's bound a
  player's. Tests:
  `TestChannelIdentity`, `TestChannelResume`, `TestChannelBound`.
- relay.R57: The demux never waits on one channel. Each channel's
  inbound queue holds at most 32 frames and 512 KiB it has not read;
  the demux queues a frame without waiting. A frame past either bound
  overloads the channel: its later frames are dropped, and its handler's
  context ends with `relay.ErrOverload` while its transport still sends,
  so the RC channel closes with 2 (rc.R61) and then ends; one line names
  the device key's fingerprint through the relay.R46 queue. Every other
  channel and the socket's pings go on. A device's normal traffic stays
  far below the bounds: at most 4 calls open with at most 64 KiB of args
  each (rc.R56), one unacked event per stream (rc.R59), a ping every
  15 s; frames wait only while a channel's reader is busy, as with a
  pair call (rc.R63). Tests: `TestInboundBound`,
  `TestRelayPairIsolation`, `TestRelayFloodingChannelEnded`.
- relay.R17: One bounded writer. Every frame to the relay (data,
  reject, end, an encrypted close) goes through one queue of 16 frames
  to the socket's single writer; no goroutine per write. Each write is
  bounded by the shared live transport (`connector.Live`,
  federation.R74): one timer for the write, which ends the socket when
  the write takes over 10 s. Pings go beside the writer (relay.R88), not
  through the queue. A channel's frame
  waits for room (backpressure); a control frame (reject, end) never
  waits: a full queue drops the socket. So a hostile relay that floods
  hellos and takes nothing denies relay service only, and the frames and
  goroutines kept for it stay fixed. Test: `TestControlWriteBound`.
- relay.R18: Resources. The connector creates only the goroutines,
  timers, buffers and queue entries that the socket side keeps (the demux, the
  writer, one inbound frame and one
  lifetime per channel), each with its owner, bound and release; a
  channel's calls, streams and terminal close are the handler's
  (rc-channel.md). Test: `TestChannelChurnGoroutines`.
- relay.R111: Each class keeps its last failure apart from when it may
  log next. A failure after a whole window with no failure (measured from
  that last failure, logged or not) is logged at once and starts again at
  10 s; failures closer together than the window double it after each
  line, up to 10 minutes. Failures further apart than
  10 s are each logged. Tests: `TestFailureAfterQuietIsVisible`,
  `TestHandshakeDiagnosticsRepeatsBackOff`.

## Code map

- `internal/relay/outer.go`: frame kinds, `KindEnd`, `Header`,
  `EndFrame`, `RejectFrame`.
- `internal/relay/connector/connector.go`: `Room`, `ServeRoom`, the socket's
  demux and channels; `diagnostics.go`: bounded handshake logs.
