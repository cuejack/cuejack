# Remote Control: device keys, the pairing text and the Mac's room

## Purpose

The relay for RC (decision "2026-10-19 — Relay design"): a
device's relay key, which is its identity on the native channel of both
routes (rc-channel.md), comes with its pairing (rc.R46), and a later key
change is confirmed on the Mac; the pairing text names the Mac's routes
and key, and its answers name its room at the relay. Part of the rc
module: the listener and writes are in rc.md; the channel and the
connector are in relay.md and relay-connector.md. Requests through the
relay as HTTP (retired rc.R24) went with protocol v1.

## Rules

- rc.R25: Key registration. `relay.key` (rc.R56, either route, a
  paired device's channel) takes `{"key"}`, 64 lower-case hex characters
  of an X25519 public key (else 400), and records a request for the
  owner, valid 10 minutes (a key change): `pending` with its id and
  fingerprint, or `confirmed` when the key is already the device's. A
  repeat keeps the request; another key replaces it; a key of another
  device or request is 409; a revoked device registers nothing. The
  owner's confirmation sets the device's key (`devices.relay_key`, unique,
  kept after revocation), so the new key opens the next channel and the
  old one is refused. Tests: `TestRegisterRelayKey`,
  `TestChannelRelayKey`, `TestRelayRegisteredDevice`,
  `TestPendingRelayKeyMayOnlyPair`.
- rc.R27: The owner's confirmation. The status snapshot lists the keys
  that wait (`relayKeys`: id, device id, name, key, fingerprint; not on
  another machine's view), and the status mark
  moves with them. The menu bar shows each as a need with its
  fingerprint and notifies it once; its button reads the list again and
  confirms only a request that still waits with the shown key, after the
  owner's yes to a question with the device, the fingerprint and the
  effect. `cuejack device relay-keys` lists them and `device confirm-key
  --request --fingerprint` confirms by the fingerprint the device shows;
  the owner socket's `POST /v1/relay-keys/{id}/confirm` needs the full
  key, and the agent socket is refused. Tests: `TestRelayKeyConfirmation`,
  `TestWebRelayKeyNeed`, `TestRegisterRelayKey`,
  `TestAgentSocketRejectsOwnerOnlyOperations`, `TestNounVerbCommands`.

- rc.R29: The pairing text. Each enrollment also returns `pairing`
  (`service.Pairing`): `cjp2.` and base64url without padding of one
  JSON object with the code (`c`), the machine id (`m`), the host name
  (`n`), the Mac key (`k`, 64 hex), which the device's Noise handshake
  pins, the direct address (`d`: `https://host/` of the first
  address that this machine advertises, `advertisedRoutes`; absent without
  one, so a loopback host is never in it: a phone that dials it dials itself) and, when the relay answered, the relay URL (`u`) and the id of the
  phones' room (`r`, relay.R120). A field that earlier readers would misread
  is a new prefix; an optional one they ignore is not. The app refuses a
  `cjp1.` text with "Update Cuejack on the Mac, then make a new code."
  `device enroll` prints it. Tests: `TestPairingText`, `PairingTextTests`.
- rc.R418: A code needs a route. An enrollment opens the phones' room first
  (relay.R121) and stores a code only when the room is open, or when the Mac
  has a direct address (rc.R29): that alone is enough, and the text then
  names no relay. Else it fails as `unavailable` with one line and makes no
  code: "The relay HOST does not answer. No code was made.", or, when the
  relay refused the room, its reason and HTTP status. Tests: `TestPairingText`,
  `TestEnrollNeedsTheRelay`, `TestEnrollByADirectAddress`.
- rc.R30: Pair a device in the menu bar (Settings, Macs and phones; with the
  phone app only, menubar.R288): one
  press makes a code on the owner socket (action `enroll`, no name: the
  device names itself, rc.R46, menubar.R47); the view shows the code, its
  expiry, the pairing text with Copy, and its QR code (dark on white,
  with a quiet zone, drawn as SVG elements; none when the text does not
  fit one), until Done or the code's expiry. The code is not kept
  anywhere else. Tests: `TestPairingFromMenuBar`, `TestWebPairingView`.
- rc.R31: The QR code (`internal/qr`, standard library only): byte mode,
  level M, the smallest version of 1 to 40, all 8 masks scored by the
  four penalty rules. Golden symbols are checked by CoreImage's decoder
  (`internal/qr/testdata/check-qr.swift`, macOS, by hand). Tests:
  `TestGolden`, `TestVersionBoundaries`, `TestStructure`.

- rc.R32: The Mac's room in authenticated answers. While this Mac hosts the
  phones' room (`service.PhoneRelay`), the 200 of `pair` and the answers of
  `relay.key` and `relay.room` (404 without a room) carry `relay`: `macKey`
  (64 hex), `url` and `room`. The device keeps a room only from an answer
  whose `macKey` is the key its handshake pinned. Test:
  `TestRelayIdentityInAnswers`.
- rc.R44: The phone learns a changed room. Each start of a machine's status
  stream sends a `relay.room` call on whichever route carries the channel.
  CuejackKit keeps the answer's URL and room together when it names the
  pinned Mac key: a Mac that moved to another relay, or a machine paired by
  its direct address alone. Another Mac key changes nothing. The stream
  cancels its question when it ends, and an answer applies only under the
  same pairing and only when it was asked after the one whose room the
  machine holds. A replaced relay transport closes and the cached connection
  uses the new room. A phone whose only route was the old relay learns
  nothing: it uses its direct route once, or pairs again. Tests:
  `TestRelayIdentityInAnswers`, `RelayFieldTests`, `RelayLearningTests`,
  `AppChannelTests.statusAndConversationOverTheChannel`.
- rc.R419: One entry per Mac, and the route mode. The app's id of a Mac is
  its machine id from the pairing text, for the stored entry (the Keychain
  account), the connection, the poll, the row, the cache, the drafts and the
  push payloads (`cj.machine`); an address is only a route, so two Macs that
  name one address are two entries. A new pairing of a machine id takes the
  place of its entry with the new pin, keeps the owner's route mode (auto,
  direct, relay), and ends the old connection and poll. A Mac with a new
  machine id is another Mac, also with a kept key: the owner forgets the old
  one. A stored entry without a machine id as its id, or without a pinned key,
  is no machine of this app (`PairingStore.strangers`): it is never shown or
  dialed, and each start removes it with its connection records, drafts, cache
  and push links, the entry last, so a removal that fails is tried again.
  Direct and Relay stay exclusive (rc-routes.md). The picker shows the saved
  choice also while it cannot connect, with one line that says why
  (`RouteMode.missing`), which is also the channel's error. With no route at all
  the machine is not paired and the app asks to pair again. Tests:
  `StoredMachineTests`, `FinalFence.strangersGoAtTheStart`,
  `FinalFence.pairingAgainReplacesTheRow`,
  `FinalFence.anotherMacAtTheSameAddressIsAnotherRow`.
- rc.R420: A phone's burst. The most frames the app sends at once are 12:
  the hello and the confirmation, two subs and four calls of 64 KiB in two
  frames each (rc.R56 lets no fifth call out). File uploads have their own
  pace (rc.R432). After it come one ack per event, a ping each 15 s and the
  next calls, each after an answer. The
  relay takes 200 at once and 20 per second from a player (relay.R63), so
  the app does not pace. Test:
  `ChannelMachinesTests.theLargestBurstFitsThePlayersBudget`.

## Code map

- `internal/rc/relay.go`: `AuthorizeRelay`; `internal/rc/channel.go`:
  `pair`, `relay.key` and `relay.room` on both routes.
- `internal/service/relaykeys.go`: `RelayPeer`, registration,
  confirmation and the waiting list.
- `internal/task/relaykeys.go`: the `relay_key_requests` table and the
  device key.
- `internal/menubar/controller.go` (`relay-key`) and
  `internal/menubar/web/index.html`: the confirmation in the menu bar.
- `internal/cli/device.go`: `device relay-keys`, `device confirm-key`;
  `device enroll` prints the pairing text.
- `internal/service/pairing.go`: `Pairing`, `Phones`, `PhoneRelay`;
  `internal/local/server.go` sets them.
- `internal/qr/qr.go`: the QR encoder; `internal/menubar/controller.go`
  (`enroll`, `pairing-done`, `NewPairingView`) and `web/index.html`
  (`pairingRow`, `qrCode`): the pairing view.
