# Remote Control: channel lifecycle logs

## Purpose

Bounded lifecycle logs of the native RC channel (rc-channel.md) on both
routes, and the test-only latency transports and model that measure the
channel. Part of the rc module. The logs change no channel behavior.

## Rules

- rc.R83: Direct channel lifecycle logs are specified by rc.R176-R178.
  Test: `TestChannelDirectLog`.
- rc.R176: Both routes log an authenticated channel's open and end, UTC
  time, millisecond-rounded duration and the 8-byte SHA-256 device key
  fingerprint (never a raw key). Relay uses `ServeChannel`; direct uses
  the same observer after its upgrade/Noise handshake. No payload or raw
  error text is logged. Test: `TestChannelDirectLog`,
  `TestChannelLatencyCurrentPath`.
- rc.R177: End classes use relay.R81-R82. `device_silence` is no inbound
  message within the silence bound; `inbound_overload` is relay.R57.
  `local_close code=N` is the Mac's existing close, `peer_close code=N`
  the authenticated device's close. A relay routing end is observed
  separately, including when handler cancellation already selected code 4.
  Neither route's close behavior changes. Test: `TestChannelDiagnosticLayers`,
  `TestChannelSilence`, `TestChannelDiagnosticAfterCancellation`,
  `TestRelayChannelDiagnosticLayers`.
- rc.R178: Logging is optional, bounded and nonblocking for channel work:
  one sink writer, eight queued lines, one line per route/class per 10 s
  with the suppressed count on the next admitted line. Open has its own
  class; keys and close-code values do not create buckets. A blocked sink
  cannot delay protocol work. A full queue suppresses the line; no later
  event means no suppression summary. Test: `TestChannelLogBound`.
- rc.R179: Test-only latency transports inject RTT, deterministic jitter
  and recovered packet loss while preserving WebSocket order. Measure
  source change to device receipt on the actual RC conversation path;
  exclude source discovery and UI rendering. Test: `TestChannelLatencyCurrentPath`.
- rc.R180: A deterministic comparison model distinguishes FIFO window 1
  from current pull-after-ack coalescing. It changes no window or route
  policy. Test: `TestChannelLatencyModel`.

- rc.R226: The channels as seen, in memory. The Mac keeps each device
  key's newest channel (`DeviceChannels`): its route (`relay` or
  `direct`), its open and its end (zero while live), for at most 16
  keys; a new key takes the place of the key whose channel ended first.
  The Mac sends no ping, so it has no round trip of its own; the device
  measures it (rc.R61). The owner's runtime health lists the channels of
  devices not revoked by name (service.R132, owner socket only), and
  `service status` shows `device NAME: direct, connected 2m ago` or
  `relay, ended 5m ago` (cli.R78). The app's `ChannelStats` keeps the
  newest 64 ping round trips with p50 and p95 by nearest rank, and the
  time of the newest reconnect; machine Diagnostics shows them in its
  Ping (`120ms · p50 110ms · p95 300ms`) and Reconnects (`2, last 3m
  ago`) rows. This window is not stored or sent (the optional record is
  rc-connection-record.md's); a restart of the daemon or the
  app begins empty. Tests: `TestDeviceChannelRecord`,
  `TestDeviceChannelRecordBound`, `TestRuntimeChannelsOwnerOnly`,
  `TestServiceStatusChannels`, `ChannelLifeTests.pingWindowKeepsTheNewest`,
  `ChannelLifeTests.reconnectKeepsItsTime` (CuejackKit).

## Code map

- `internal/rc/diagnostics.go`: the observer, the end classes and the
  bounded sink writer for both routes; `seen.go`: the channels as
  seen (rc.R226).
- `internal/rc/latency_test.go`: the latency transports and the
  comparison model (rc.R179, R180).
