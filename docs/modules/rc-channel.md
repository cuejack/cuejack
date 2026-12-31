# Remote Control: the native channel

## Purpose

The native RC channel (decisions "2026-10-27 — Tables; the app shows task
reports; a native RC channel" and "The native
RC channel, first answers"): one long-lived channel per device key and
Mac, on both routes, over the relay's Noise IK channel (relay.R53,
R54). It carries pairing, typed calls of the owner operations, two push
streams with acks, and pings. It is the only RC protocol: it replaced the
HTTP-shaped protocol v1 and `/api/*`. Part of the rc
module: the listener and the view are
in rc.md, devices in rc-devices.md, device keys and the pairing text in
rc-relay.md, the channel's lifecycle logs in rc-channel-logs.md, its
direct route (rc.R53) and the listener's acceptor in rc-direct.md, the
app's side of the channel (rc.R78 to rc.R82) in rc-channel-app.md.

## Rules

- rc.R54: Identity is the device's relay key, which Noise authenticated; no field names the device. The handshake admits the key
  of an active device, or any key while a pairing code is live
  (`AuthorizeRelay`, `RelayPeer`), else reject 2; after it, a key that
  may do nothing gets close 3, and a key of no device may only pair
  (rc.R63). The key is checked again before each call, and by the
  channel's one writer before each event (error events included) and
  each pong: a revoked or idle device is closed with 3 then and gets
  nothing else. A revocation closes the live channel of that device with 3
  at once (`EndDevice`), before the phones' room may close (relay.R120). The
  registry knows the device that each channel acts for and picks the channel
  and ends it in one step, by the device id: a key that pairs again acts for
  another device, and a late end of the earlier one leaves its channel. While
  a pair call runs, its channel acts for no device. A use is recorded as rc.R49. Tests: `TestRevokedKeyPairsAgain`,
  `TestRevokedDuringThePairCall`,
  `TestChannelIdentity`, `TestRevokedPhoneRefusedInTheRoom`,
  `TestChannelRevokedDeviceGetsCloseNotErrorEvent`,
  `TestAcceptorRoleByTable`, `TestChannelPairEffectiveReply`,
  `TestPendingRelayKeyMayOnlyPair`, `TestRefusals`,
  `TestUsageViewChecksBeforeTheRead`.
- rc.R55: Bounds. At most 4 channels live across both routes
  (`MaxChannels`), one per device key: a new channel of a key replaces
  the old one after its whole handshake (the old one is closed with 0), and
  a hello whose handshake does not finish replaces nothing. This registry is
  the only owner of that rule; a fifth key gets reject 3 on
  the direct route (a hint checked in the handshake) and close 2 if the
  registry is still full after it. Tests: `TestChannelBound`,
  `TestRelayChannelReplaced`, `TestRelayReplacedAfterHandshakeOnly`,
  `ChannelRouteTests.oneConfirmation`,
  `ChannelRouteTests.relayWinsAndDirectIsClosedUnconfirmed`.
- rc.R56: Calls. `op` names one operation of the channel's dispatch
  (`channel.go` and what its default calls: `usageOp`, `limitsOp`, `tableOp`,
  `connectionOp`); each is described with its subject. Any other is 404.
  `args` is one JSON object with the operation's fields
  and the `id` or `handle` it acts on, and nothing else (unknown fields
  or anything after it: 400). Each call runs its `rc.Owner` call with
  the key's device as the writer (`view`, `taskView`); a service error
  is its status and `{"error"}` (`errorStatus`). Ids
  strictly increase (else close 1); at most 4 calls are open per channel
  (a fifth closes with 2), each from when it is read until the writer
  takes its reply, so its place is free before the reply's first byte is
  written and a device that read the reply may send another; each takes one of the 16 slots for its run
  (none free: 503); a call over 60 s is 504; a reply over 1 MiB is 500,
  never cut. Tests: `TestChannelCalls`, `TestChannelWrites`,
  `TestConcurrencyBound`, `TestUsageViewNotSupportedIsTyped`,
  `ChannelMessageTests.everyCallIsTyped`.
- rc.R57: Streams. `sub` of `status` or of one agent's `conversation`
  replaces the stream's earlier sub; `unsub` ends it. The Mac answers
  each sub with exactly one event at once, marked `Answer`. Every event
  names its sub (`Sub`: the count of the stream's sub and unsub messages
  read on the channel, which the device counts too). One writer sends
  every reply, event and pong; under the lock that sub and unsub take it
  drops an event of a sub that is no longer current and gives the
  others their seq, then sends at once, so once a sub or unsub is read
  no event of an older sub starts sending, even one queued behind a
  blocked send. A stream keeps at most one event the writer has not
  taken, its current sub's; a sub or unsub drops it at once, so an event
  that waits behind a blocked send holds no place and a device may
  switch subs at any rate. A place is held by a worker that can be in a
  service read (the current one, or one a newer sub cancelled that has
  not exited); a worker that waits for its event's send or ack holds
  none, and takes its place again, under the lock, only after the ack
  while its sub is current. A sub while the stream's 4 places are held
  closes with 2. The writer's queue never fills: the open calls'
  replies, one wake per stream and one pong. The status
  stream then reads today's long poll (`Status` since the last revision,
  30 s) after each ack and sends an event when the revision moves.
  Bodies are the status view (rc.R7) and the conversation page (rc.R15).
  A read that fails is one error event (its status and `{"error"}`) and
  ends the stream; the channel stays. Tests: `TestChannelStatusStream`,
  `TestChannelReplacedSubBlockedSend`, `TestChannelSubsBehindBlockedSend`,
  `TestChannelSubsWorkersBound`.
- rc.R58: The conversation stream runs today's live read after each ack
  (30 s wait, rc.R15's intervals) and sends an event when items came or
  the cursor moved; a conversation without a live cursor (unavailable)
  has only its first event. Test: `TestChannelResume`.
- rc.R244: Open prompts never make a stream's event or a reply too
  large. The status event and the `status.read` reply are built to fit
  one relay message, less its header as the relay encodes it; the
  conversation event carries a conversation answer, which is built to
  fit 256 KiB (service.R158). Each shows the prompts that fit and counts
  the others per session (`promptsNotShown`); they come in a later event
  when room frees. The tasks are fitted in the same fit, on the status
  before the view is shaped and measured on the shaped view; the view
  carries `notShown` (status.R35). Tests: `TestStatusPromptsFitEveryReader`,
  `TestStatusPromptsFitEveryReaderManySessions`, `TestStatusTasksFitThePhone`.
- rc.R59: Acks are flow control, not gap detection: a stream has at most
  one unacked event, and its next event is sent only after the ack of
  the last (window 1), so a newer status replaces one that waited
  (latest wins) and a conversation reads on from the acked cursor. `seq`
  counts a stream's events on the channel. An ack of an older seq is
  ignored; one of a seq never sent closes with 1. A sub starts the
  window again. No event log or replay buffer exists; per stream the Mac
  keeps its sub, seq and the one event in flight. Tests:
  `TestChannelStatusStream`, `TestRoutesOnEmptyAnswer`.
- rc.R60: Resume. After a drop the device subscribes again on its new
  channel with its epoch and cursors (the status revision; the
  conversation's live cursor). The answer names the Mac's own epoch and
  cursor first, and the body brings the device there: status at the
  current revision of this epoch has no body; behind it, the snapshot;
  another epoch or none, the snapshot with `Reset`. A conversation of
  this epoch gives the items after the cursor; another epoch, no cursor,
  or more changes than a page holds give a fresh tail with `Reset`
  (rc.R15). The epoch is one random id per daemon start. The answer's
  body also names the Mac's routes (rc.R228). Test: `TestChannelResume`.
- rc.R61: Liveness. The device pings every 15 s; the Mac answers the
  latest ping with a pong of its `n` after rc.R54's check (several
  pings may get one pong), and ends a channel with no message from the
  device for 45 s (`ChannelSilence`) with close 0. A channel the relay
  connector finds overloaded (relay.R57) closes with 2. Tests:
  `TestChannelSilence`, `TestChannelIdentity`,
  `TestStatusPromptsFitEveryReaderManySessions`.
- rc.R62: Writes are never repeated: the Mac never
  sends a call or its effect again, on any channel; input and stop keep
  their client keys (inputs.R1, R7), and decide, answer and cancel are
  idempotent by content and fence (rc.R8, R9). A channel that ends with
  a write open leaves its outcome unknown; a repeat of the key on a new
  channel reads it, which is how the app's one repeat of a keyed write
  (rc.R80) is safe. Tests: `TestChannelWrites`,
  `SendResilienceTests.unkeyedCallIsNotRepeated`.
- rc.R63: Pairing on the channel. A key of no device that the handshake
  admitted while a code was live may
  send pings, then one call, `pair`, with `{"code", "name"}`; the key is
  the channel's own (rc.R46), never a field (a `key` arg is 400). Any
  other call or a sub first closes with 3. The channel's reader runs the
  pair call itself and reads no other frame until its reply is decided:
  it runs the pairing (a call slot, the call's deadline), sends the reply
  through the writer and waits for that send's end (at most 10 s). Only
  a reply that carries 200 (`device`, `relayKeyFingerprint`, the relay
  identity while the connector runs, rc.R32) and was sent whole makes
  the channel the device's, and the reader then reads on: the next
  frame, a second `pair` included, is a device's. Any other reply (401
  for an unknown, spent or expired code; 400 for bad args or name; 409
  for a key of a waiting key request; 504 when the call's deadline
  passed, even after the pairing committed), a failed or late send ends
  the channel with close 0 after it. Meanwhile frames wait in the
  channel's bounded inbound queue; on the relay the socket's demux
  never waits on them (relay.R57). A device's own channel may send `pair` too: with a live
  code the channel is the new device's (rc.R46), else it gets the refusal and
  stays the device's. A pairing
  whose reply is lost or late stays committed (rc.R5). Tests:
  `TestChannelPair`, `TestChannelPairRefusals`,
  `TestChannelPairReplyBeforeDevice`, `TestChannelPairFollowUp`,
  `TestChannelPairEffectiveReply`, `TestLostPairingReply`,
  `TestAcceptorRoleByTable`, `TestChannelIdentity`, `TestPairAndRead`,
  `ReplyBeforeEndTests.versionRefusalBeforeTheCloseFreesTheCode`, `TestPendingRelayKeyMayOnlyPair`.

- rc.R76: `prompt.answer` takes `handle`, `promptId` and `choice` (an
  `option`, or `answers`: per question `labels` or `text`) and calls
  `AnswerPrompt` with the key's device (service.R69); the device is never
  a field; the choice may be a form `action` (harness.R22). The answer is
  `{"outcome"}`: `answered`; `settled` when the prompt was already
  answered without it on evidence, which the app shows as "Already
  answered in the terminal"; `unknown` ("Sent; the terminal did not
  confirm"). A prompt no longer open with no evidence is 404, an empty
  `promptId` 400 (service.R69). A missing choice or any
  other field is 400. The Mac never sends it again (rc.R62). Tests:
  `TestChannelAnswersAPrompt`, `PromptTests.answerArgs`,
  `FinalFence.promptAnswerFromTheQueue`.

- rc.R131: `settings.get` (no arguments) reads every setting with its
  class through the fixed owner service, including stored and running
  values for Start fields (service.R83). `settings.update` takes the
  existing settings patch and current revision; stale is 409. Owner
  fields use the same versioned write as PATCH. It adds no profile
  create/edit/remove operation and needs no phone change. No settings
  are added to the status stream. Test: `TestSettingsFromDevice`.
- rc.R359: The device's confirmation names its wire version
  (federation.R110): two bytes after the kind, big endian; an app before
  it sends none (version 0). On a channel of another version every call,
  a pairing too, and every stream's sub is answered 426 before the key's
  check or any read, with the Mac's sentence that names the older side:
  "Update the app: this Mac runs a newer Cuejack." or "This Mac needs a
  newer Cuejack: update Cuejack on this Mac." A pairing so refused
  spends no code, and the app's pairer frees that code;
  an uncertain end keeps it sent. The app reads 426 as
  `APIError.otherBuild`: the machine shows the sentence under its name
  and an arrow icon in place of its connection mark, polls again every
  10 s and recovers at the first good read. The Limits and Usage models
  carry the refusal (`refusal`, `current`): every projection (the Limits
  and Usage pages, the Settings rows, the Home limits line) shows the
  sentence or nothing, never the held figures as the Mac's now, until
  the first good read; branch cards are the held status,
  dimmed as stale. Federation and tables send the bare confirmation.
  Tests: `TestChannelWireVersion`, `TestOpArgShapesAreRecorded`,
  `cuejackVectors`, `PairingTests.aVersionRefusalFreesTheCode`,
  `LimitsModelTests.reads`,
  `UsageModelTests.failuresKeepTheLastGoodView`.

## Code map

- `internal/rc/channel.go`: `ServeChannel`, the registry, pairing,
  calls (`op`), streams, acks, pings and the silence timer.
- the phone app's Channel.swift: the app's
  channel (rc.R78-R82) and its read-only incarnation observations
  (rc-conversation.md rc.R125); `OwnerClient.swift`: the budgets;
  `Tests/CuejackKitTests/SendResilienceTests.swift`.
- `internal/relay/channel.go`: the messages (relay.md);
  `internal/relay/handler.go`: `Handler` (rc-direct.md rc.R227).
- `internal/local/server.go`: the Mac key for the handler (relay.R120).
