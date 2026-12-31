# Remote Control: devices and pairing

## Purpose

The owner's paired devices: the device operations on the owner socket, the
one-time pairing code that a device spends with its relay key and name, the
notice on the Mac after a device pairs, and the deletion of devices unused for
30 days. Part of the Remote
Control module (rc.md).

## Rules

- rc.R4: Devices are owner operations (`POST /v1/devices`, `GET
  /v1/devices`, `POST /v1/devices/{id}/revoke`; `cuejack device enroll
  [--name]`, `device list`, `device revoke DEVICE`); the agent socket
  answers `permission_denied`. Enrollment returns a pairing code once:
  130 random bits as 26 base32 characters in groups of five, valid for
  10 minutes, stored only as the SHA-256 of its normal form (upper case,
  no separators); a new enrollment deletes codes that expired unused.
  The name is optional (`service.DefaultDeviceName`, "Paired device",
  without one): it names only a device that does not name itself.
  `device enroll` prints the code and the pairing text (`cjp2.`, rc.R29)
  that the iOS app reads; the `#code=` links retired with the HTTP API.
  Tests:
  `TestStatusShowsPairedDevices`, `TestAgentSocketRejectsOwnerOnlyOperations`,
  `TestNounVerbCommands`.
- rc.R5: Pairing spends a code in one immediate transaction: an unknown,
  spent or expired code (or an unreadable expiry) is 401 and makes no
  device, so a code works once. It records a device (id, its own name or
  else the enrollment's, creation, last use, revocation, relay key). A
  device is refused when revoked, unused for 30 days, or its last use is
  unreadable; its last use is written at most once a minute (rc.R49).
  Revocation is final and ends the device's channel at once with close 3
  (`EndDevice`, rc.R54). A pairing whose reply is lost stays committed: the code is
  spent and the device is in `device list` as new; the owner revokes it
  and enrolls again. The code appears in no answer, listing, log or
  ledger row (only its SHA-256 is kept); the view names the device by
  `deviceId`. Tests: `TestDeviceCodesAndSessions`, `TestPairAndRead`,
  `TestRefusals`, `TestLostPairingReply`, `TestCredentialsStayOut`,
  `TestCancelFromPage`, `TestChannelPairEffectiveReply`,
  `TestChannelPairRefusals`.
- rc.R6: Pairing notice. A device paired within a day and not revoked is
  new: `device list` marks it, and the status snapshot lists it in
  `devices` (status.R12), so the menu bar shows and notifies it
  (menubar.R18) and a leaked code is noticed. One function decides "new"
  for both. Tests: `TestStatusShowsPairedDevices`,
  `TestPolicyTellsPairedDeviceOnce`.
- rc.R46: Pairing with the key and the name. The channel's `pair` call (rc.R63)
  takes `code` and an optional `name` (one
  line of 1 to 128 bytes, no control characters, trimmed); the key is
  the channel's authenticated key. The code, shown only on the Mac, is
  the owner's consent: the transaction that spends it records the device
  with its key and name, with no fingerprint step and no request that
  waits. A bad name is 400 and a key of a waiting
  key request is 409, both before the code is spent. A key that a device of
  this Mac already has, revoked or not, pairs with a live code: that device
  ends (revoked, without its key) and the new one takes its place, so a phone
  can pair again. The 200 carries
  `device`, `relayKeyFingerprint` (the key the device now has) and the
  relay identity (rc.R32). A key change of a paired device keeps the
  owner's confirmation (rc.R25). Tests: `TestPairWithKey`,
  `TestNounVerbCommands`, `RelayInteropTests.directThenRelay`,
  `FinalFence.pairingSendsTheDeviceName`, `RelayInteropTests.relayOnly`
  (task), `TestChannelPair`, `TestChannelPairRefusals`,
  `TestPairWithKeyAndPurge`.
- rc.R48: Unused devices are purged. At its start and every 24 hours the daemon
  purges every device whose last use (its
  pairing, if never used) is over 30 days old (`DeviceRetention`), active
  or revoked, in one transaction: its relay key, its spent enrollment
  and its key request go. A device that no write names
  is deleted whole. One that writes name (approvals, questions, events,
  owner inputs and stops) stays as a tombstone (`deleted_at`) with its id
  and name: those writes keep their source, so an input key stays bound to
  its device (inputs.R1) and attribution holds (rc.R8); its key is
  dropped, and no list, key check or revoke finds it. A device whose times
  cannot be read stays. Each purge is one log line; no notice (the device
  was refused from 30 days, rc.R5). A purged key is unknown, so it pairs
  again only with a new code. Tests: `TestPurgeDevices`,
  `TestSchemaConstraints` (an enrollment binds its device),
  `TestPairWithKeyAndPurge`, `TestOwnerInputToAPushSession`.
- rc.R49: A channel's use is a use. The key check (`DeviceByRelayKey`,
  in each handshake, call, event and pong, rc.R54) records the device's
  last use at most once a minute and only while the device is active, so
  a device in use is never deleted. Tests: `TestRelayUseStampsDevice`,
  `TestDeviceCodesAndSessions`.
- rc.R50: The QR code on a terminal. `device enroll` prints the pairing
  text's QR code (`internal/qr`) after the text when stdout is a
  terminal (`terminalOutput`, the window-size ioctl) at least as wide as
  the symbol: two module rows per line with the upper half block, each
  cell black on white set explicitly, so it reads on light and dark
  terminals, with a quiet zone of 4 modules. A narrower terminal (a
  relay text is about 85 columns) gets "Widen the terminal to N columns
  to show the QR code, or paste the pairing text.", since a wrapped line
  cannot be scanned; a text too long for a QR code gets a note. `--no-qr`
  and output that is not a terminal (a pipe, a file, `/dev/null`,
  `--json`) print none. Tests: `TestTerminalQR`, `TestQROnlyWhenItFits`,
  `TestNounVerbCommands`.
- rc.R51: The app's pair sheet. It opens on "Scan the QR code" as the primary
  action when the camera can scan
  (`QRScanner.available`), with "Paste a pairing text instead" under it;
  a scanned pairing text pairs at once. Without a camera it opens on the pasted text. Unsupported hardware
  and denied permission have distinct hints; help and outcomes follow R138. The pairing text is the only input: it carries the Mac
  key the channel needs, which a link or a typed host and code did not.
  `PairDraft.start` decides. While Pair cannot act, a line under it says
  why: "Paste the pairing text from the Mac." for an empty field, "This
  is not a pairing text. Copy it again from the Mac." otherwise (an earlier
  Cuejack's text: rc.R29).
  Test: `AppBoundary.pairSheetStart`.
- rc.R52: The app's pairing (CuejackKit `Machines.pair`). It opens a
  channel for the pairing only, from the text: direct
  (`wss://host/v1/channel`) when it names `d`, the relay's room
  when it names `u` and `r`, with the device's key and the text's
  Mac key `k`; it sends one `pair` call with the code and the device's
  name (`UIDevice.current.name`), then closes that channel, and the
  machine's connection opens its own. A code is sent at most once; a
  pairing whose channel did not open sent nothing (`notSent`) and may be
  tried again; a lost reply is `mayHavePaired`. A 200 marks the device
  key confirmed at once; nothing waits for the owner. A machine is
  paired while it has a pinned Mac key, a confirmed device key and a route; what
  is no machine of this app is removed at its start (rc.R419). Close 3 ends the machine's pairing in the
  app. Tests: `RelayPairingTests`, `AppBoundary.pairingSendsTheDeviceName`,
  `RelayInteropTests`.
- rc.R239: `push.register` (`token`, `environment`, `seq`) is the calling
  device's write "this token" on this Mac (task.R186): the token is the
  app's APNs device token in hex, 64 to 400 characters, either case; the
  environment is `production` (TestFlight, App Store) or `sandbox` (a
  debug build); `seq` is the write's number, required (push.R22). The
  Mac applies the write only when `seq` is greater than the device's
  last applied number; anything not valid, and a call without `seq`, is
  400. The app sends it at each start of a machine's channel while iOS
  allows notifications, so a token that iOS changed arrives then. It
  wakes the push worker (push.R2). The answer is the device's push state
  (rc.R241) with the write's `outcome`. Test: `TestChannelPush`.
- rc.R240: `push.unregister` (`seq`, required) is the calling device's
  write "no token" on this Mac, under the same rule (push.R22): the
  switch for one machine, and the app's Forget. A device without a token
  keeps none; the answer is its push state with the write's `outcome`.
  A token also ends with its device (revoke, purge; task.R186) and when
  Apple says it ended (push.R11); neither changes the device's number.
  Test: `TestChannelPush`.
- rc.R241: `push.state` (no fields) reads the calling device's push
  state, for the app's Diagnostics row: `registered`, `environment`,
  `registeredAt`, `lastSentAt` (when Apple last took a push for this
  device) and `sender`, this Mac's sender state: `ready`, `no key`,
  `key refused`, `key unreadable` or `off` (push.R12), `machine`,
  this Mac's machine id as its payloads name it (push.R21), and `seq`,
  the number of the device's last applied write (push.R22). A registered
  device gets pushes only while the sender is ready. No answer of the
  three calls carries the token. Test: `TestChannelPush`.
- rc.R242: The device of the three push calls is the channel key's
  device, never a field: a `deviceId` or any other unknown
  field is 400 and changes nothing, and one device's call never reads or
  changes another's registration. Test: `TestChannelPush`.

## Code map

- `internal/service/devices.go`
- `internal/task/devices.go`
- `internal/cli/device.go`; `internal/cli/qr.go`: the terminal QR code.
- `internal/local/loops.go`: the daily purge loop.
- `internal/service/push.go`, `internal/task/pushes.go` (push.md,
  task-push.md) and `internal/rc/channel.go` (`op`): the push calls.
- the phone app's Pairing.swift (`Pairer.send`,
  `PairingIdentity`), `Machines.swift` (`pair`);
  the phone app's PairDraft.swift and `SettingsView.swift`
  (`PairSheet`).
