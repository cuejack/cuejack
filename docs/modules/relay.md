# Relay: the owner relay's end-to-end channel

## Purpose

The protocol that lets a paired device reach Remote Control through an
untrusted relay (decisions "2026-10-19 — Relay design" and "2026-10-19 —
The relay handshake is Noise IK, not a custom one"). `internal/relay` holds a
narrow Noise_IK_25519_AESGCM_SHA256 between a device and a Mac whose static key
the device pinned, the encrypted, framed and ordered channel over any
`Transport` that keeps message boundaries, the native channel's
messages (rc-channel.md), and the Mac key file. It uses only the Go standard
library and the shared wire version (`internal/wire`). The host's side and the
local relay use it (relay-connector.md); the RC channel is in rc-channel.md and
device keys in rc-relay.md.

## Rules

- relay.R1: The Mac key is `<state>/relay/mac.key`: the 32 raw bytes of the
  X25519 private key, mode 0600, written to a temporary file and linked into
  place, so it is created once and never replaced (a second creator keeps
  the first key). Creators make `<state>/relay` with mode 0700;
  on load and on create, the opened directory must be a directory owned by
  the user with no group or other bits, and the path's own entry must be
  that directory, not a symbolic link; every later file operation is
  relative to the opened directory (`os.Root`). The key is opened with
  `O_NOFOLLOW|O_NONBLOCK` (a FIFO does not block), and the opened file must
  be regular, the entry's own file (so no link), owned by the user, with no
  group or other bits and exactly 32 bytes before it is read. A directory or
  file that fails is an error, and nothing is replaced or written through
  it: a new Mac key means re-pairing every device. `MacKey` formats as a
  fingerprint of its public key (the first 8 bytes of SHA-256, hex); no
  `%v`, `%+v`, `%#v` or error shows the private key. `LoadOrCreateKey`
  keeps another static key under the same rules in its own directory
  (the table owner key, table.R1); `Private` gives it to a client
  configuration of the same owner. `KeyDir` (`OpenKeyDir`, `Read`,
  `Replace`) gives the same directory and file checks to a key file of
  another form, which may be replaced by one rename (the APNs key,
  push.R6; `TestKeyDirReadAndReplace`).
  `LoadKey` and `LoadMacKey` only open an existing checked directory. A
  missing directory or file remains missing and returns `fs.ErrNotExist`
  through `errors.Is`. These reads create no directory, key or temporary
  file. Creation remains explicit in `LoadOrCreateKey` and `OpenKeyDir`.
  Tests: `TestMacKeyStorage`, `TestMacKeyDirectory`,
  `TestMacKeyFileFormatting`, `TestLoadKeyDoesNotCreateDirectory`,
  `TestEndedPairingKeyReadKeepsDirectoryGone`.
- relay.R2: Handshake: Noise IK with the prologue `cuejack-owner-relay/v2` (or
  the configuration's `Protocol`,
  which both ends must name: Tables use `cuejack-table/v1`, table.R4) and
  the channel id, the Mac's key as
  the pre-message, and empty payloads; hellos are the frame header and
  the Noise message, of exact length and frame version 1; the protocol
  version is the label (relay.R53). The Mac checks the version (else reject
  1), the form and message 1 (else reject 4), then `Authorize` on the
  device key that message 1 authenticated (else reject 2; reject 3 when
  it returns `ErrBusy`, rc.R55), before it answers. The device refuses a Mac hello that does not decrypt; a Mac
  with another key cannot read message 1. A reject is unauthenticated
  and only reported (`RejectError`). A low-order key fails. Tests:
  `TestHandshakeAndMessages`, `TestHostileHandshake`.
- relay.R3: The Noise layer (`noise.go`: CipherState, SymmetricState,
  the IK HandshakeState, Split; AESGCM nonce 4 zero bytes and `n`) gives
  the published `Noise_IK_25519_AESGCM_SHA256` vectors of cacophony and snow
  (`testdata/noise-ik-vectors.json`, which names each source, its commit and
  its license) exactly: both handshake messages with payloads, the handshake
  hash, and the transport messages. `testdata/vectors.json` pins Cuejack's own session (fixed keys and
  ephemerals, the v2 prologue, hellos, hash, Split's keys and the frames
  of a confirmation, calls, replies, a sub, an event, an ack, a ping, a
  pong, a two-fragment reply and a close); the test makes it again (`-update` rewrites it) and opens
  the file's frames. Tests: `TestNoiseVectors`, `TestVectors`.
- relay.R4: Data frames: one Noise EncryptWithAd per frame, its direction's
  CipherState from Split, with
  the 27-byte header (version, kind, channel id, seq, flags) as the
  additional data; `seq` is the state's nonce `n` and must equal the
  receiver's. A frame over 64 KiB, under the minimum, of another
  version, kind or channel, out of sequence, with unknown flags or a
  failed tag, and a message over 1 MiB (stopped before it is kept) fail.
  Fail closed: the first failure, transport error or close closes the
  transport and every later Send and Recv returns it, whatever the
  arguments. One message's fragments are contiguous. Tests:
  `TestHostileTamper`, `TestHostileReplayReorderDrop`,
  `TestHostileSplice`, `TestHostileOversize`, `TestHandshakeAndMessages`.
- relay.R6: Close is an encrypted message (kind 4, one code byte), so the
  receiver's `*CloseError` comes from the authenticated peer; after it,
  the channel is ended on both sides. Test: `TestHandshakeAndMessages`.
- relay.R7: Explicit confirmation: the device's first transport message
  is the confirmation (message kind 5: one byte, and on the owner's channel
  two more with the device's wire version, rc.R359), which Dial sends at
  once. Accept returns a channel only after it decrypts within the
  handshake deadline, so the Mac dispatches nothing and sends no data
  before it; a replayed client hello gets a Mac hello and nothing more. A
  call or a repeated hello in its place, a second confirmation, or
  one sent to the device ends the handshake or the channel. Tests:
  `TestConfirmationBeforeData`, `TestHostileHandshake`.
- relay.R98: The confirm gate. A device's `ClientConfig.Confirm`, when set,
  runs once after the Mac's answer
  verified and before the confirmation: false closes the transport with
  no frame after the hello and Dial returns `ErrUnconfirmed`, so the
  Mac's Accept fails and no handler runs there; true or nil confirms
  (every caller of today). A handshake that does not verify never asks.
  A race of routes confirms only its first verified handshake, as the
  phone's `RelayChannel.dial(confirm:)` does. Tests: `TestConfirmGate`,
  `TestUnconfirmedGivesNoChannel`, `TestUnconfirmedCause` (connector:
  the handler never starts, the reservation is released once).
- relay.R8: The end is ordered against completion: a Recv
  checks the end after each transport read and completes a message only
  under the state lock with no end set; a Send checks before each
  fragment and after the last. So a Recv whose frame arrived but which
  completes after a Close or a failure of the other direction returns
  the error, not the message, and a fragmented Send overtaken by such a
  failure sends no more fragments and returns it. Test: `TestStickyEnd`.

- relay.R53: Protocol versions. The owner relay's version is the
  prologue's label: `ProtocolV2` (`cuejack-owner-relay/v2`, the native
  channel, rc-channel.md), the only one since protocol v1 and its
  envelope retired. A configuration names one label (`MacConfig.Protocol`,
  `ClientConfig.Protocol`; "" is `ProtocolV2`);
  a hello made with another label (v1, a Table's) does not decrypt and
  gets reject 4. The version is bound into the handshake, not readable
  or changeable by a relay. The frame's version byte stays 1, so the
  relay service needs no change. Test: `TestProtocolVersions`.
- relay.R54: Messages (`channel.go`). After the confirmation (5), with close
  (4) (relay.R6): call (1: id, op of 1
  to 64 printable bytes, args of at most 64 KiB of JSON), reply (2: id,
  status 100 to 599, JSON body), sub (6: stream, epoch of at most 64
  bytes, cursor of at most 4,096, and for a conversation only a handle
  of 1 to 255), unsub (7), event (8: stream, seq from 1, sub from 1, status, flags
  `reset` and `answer`, epoch, cursor, JSON body), ack (9: stream, seq),
  ping (10) and pong (11: n). Streams are 1 (status) and 2
  (conversation). Each message has one encoding; encode refuses and
  decode rejects any other kind for the direction, field out of bounds,
  unknown flag, invalid JSON or trailing byte (`ErrEnvelope`), and a
  reply or event over 1 MiB is `ErrTooLarge`, never cut. Tests:
  `TestChannelMessages`, `ChannelMessageTests.messagesBothWays`.

- relay.R81: `EndCause` maps typed/wrapped errors to fixed classes:
  `noise_auth`, `sequence`, `protocol`, `size_limit`, `peer_close`,
  `transport_tls`, `transport_timeout`, `transport_canceled`,
  `transport_closed`, `transport_other`, `relay_channel_end`,
  `relay_socket_end`. It never parses or logs error text. Tests:
  `TestEndCause`, `TestChannelDiagnosticLayers`.
- relay.R82: `Conn.DiagnosticEndCause` observes the sticky error. Only
  for `ErrClosed` may a transport's optional `DiagnosticError` add routing
  evidence. Unknown transport errors remain `transport_other`; missing
  TLS evidence is never inferred from a close. Test: `TestDiagnosticEndCause`.
- relay.R83: Latency experiments use ordered reliable transports. IP loss
  is a retransmission stall; dropping an encrypted frame outright instead
  trips the existing sequence rule, never simulates smooth packet recovery.
  Test: `TestChannelLatencyCurrentPath`, `TestHostileReplayReorderDrop`.
- relay.R84: Diagnostics do not change Noise, frame encoding,
  sequence checks, ACK window, limits, cancellation or I/O errors. The
  connector exposes `relay_channel_end` on a relay KindEnd and
  `relay_socket_end` when the shared socket's context ends. KindEnd does
  not identify the phone's TLS, WebSocket or OS cause. End evidence is an
  atomic marker published before cancellation; neither it nor its reader
  takes the queue lock. Cancellation precedes queue cleanup and must work
  with that lock held. Tests: `TestChannelDiagnosticError`,
  `TestChannelCancelWhileQueueLocked`, `TestVectors`.

## Code map

- `internal/relay/noise.go`: the Noise subset (CipherState,
  SymmetricState, IK HandshakeState).
- `internal/relay/handshake.go`: frame header, prologue, the client and
  Mac handshake steps over Noise IK, rejects.
- `internal/relay/conn.go`: `Transport`, `Dial` (with the confirm
  gate), `Accept` (with the confirmation) and `Conn` (fragments, sequence, close, the ordered,
  sticky end).
- `internal/relay/channel.go`: the messages and their bounds.
- `internal/relay/diagnostics.go`: fixed end classes and read-only transport evidence.
- `internal/relay/key.go`: `MacKey` and `LoadOrCreateMacKey`.
- `internal/relay/handler.go`: `Handler`, the contract of the relay
  connector and the direct listener (relay.R55, rc.R227).
- Tests use in-memory transports with a hostile relay hook
  (`relay_test.go`, `hostile_test.go`); `testdata/check-vectors.swift`
  checks both vector files with CryptoKit (by hand, macOS).
