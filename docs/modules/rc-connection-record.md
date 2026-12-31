# Remote Control: the phone's connection record

## Purpose

What the phone keeps of each connection to a Mac, to answer "why was it slow
or gone?" (decision "2026-12-23 — The phone's route: a record first, then the
LAN listener"). Part of the rc module. The race is in rc-routes.md,
reconnecting in rc-reconnect.md, the
background grace in rc-channel-app.md. The records stay on the phone, unless
the owner lets it send them to their Mac (rc.R421).

## Rules

- rc.R405: One record per attempt (`ConnectionRecord`), from its first dial
  (after its backoff wait) to the end of its channel: the start; the reason,
  which stays until a channel opens; the network's kind and whether a VPN is
  on; each route's outcome and step times; the time to the first view the
  phone applied; life, ping p50 and p95; the end. A channel lost in a check
  gets the check's reason. A pairing's own connect is not recorded.
  - Steps: DNS, TCP, TLS and the upgrade come from URLSession's metrics when
    the upgrade was answered or the dial failed (`MeasuredSocket`); the
    handshake is from the hello to the Mac's verified answer. A step without
    a number was not made or did not finish; nothing guesses which failed. A
    dial that the metrics call proxied says so and has no step times: they
    would be the proxy's.
  - The parts add up to `firstView`: the winner's `wait` (from the start to its
    dial), `connect` (from the dial to the hello handed to the socket) and
    `noise`; `open` (from the verified answer to the open channel: the
    confirmation, and the end of the other routes); and `view`: `ask` (to its
    request), `answer` (to the whole answer, with its size in `bytes`) and
    `apply` (to the view decoded and applied in the kit; what the app then draws
    is not measured, and a newer read can still replace that view first). What DNS, TCP, TLS and the upgrade leave of
    `connect` is shown as "other". A view that was asked for again, because an
    answer was dropped, shows in `ask`. Before the start are the backoff wait,
    the pairing store and the device key, once per app start.
  - A measurement belongs to its own dial (`DialTrace`): a route that dials
    again starts new, and what the older dial still tells is dropped.
  Tests: `ConnectionRecordTests.oneRecordFromTheDialToTheEnd`,
  `failuresNameTheirOutcome`, `anEndHasItsCause`, `stepsFromTheTimes`,
  `aLateMeasurementOfAnOlderDialIsDropped`, `theStepsOfACutDialAreAdded`,
  `DirectSessionTests.noRedirectAndNoCredential`.
- rc.R406: The file (`ConnectionLog`): the newest 200 records of all Macs
  together, in the order they began, in Application Support, out of the
  backup. All file work is on one queue, off the main actor; changes that come
  together are one write. The read is bounded (1 MiB); a file that is not
  a list of records starts empty, with a line in the app's log. A record
  without an end from an earlier run ends as "App stopped first". Forget
  ends the connection's lifetime, after which no record of it begins, then
  removes that Mac's records itself and saves once more. The load drops records
  of a Mac that is not paired, unless the paired Macs cannot be read. Tests:
  `theNewest200AreKeptInTheFile`, `anOddFileStartsEmpty`,
  `forgetRemovesTheRecords`, `noRecordBeginsAfterForget`.
- rc.R407: No field can hold an address, a name, a key or an
  error's text: each is a number, a time, a flag or a value of a closed list.
  A record names its Mac by four bytes of a digest of the machine's id.
  Tests: `noFieldCanHoldText`, `nothingOfTheRouteIsInTheFile`.
- rc.R421: "Send to this Mac", a switch per Mac in its Diagnostics, off at
  first, kept with the pairing entry as the route mode is (rc.R419). While it is
  on, the phone sends that Mac's finished records, those from before the switch
  too, the oldest first, when the switch goes on and after each channel's first
  view.
  - They go on the channel that was open then (`APIRequest.channel`) or not at
    all: they never cause a dial, and what was not sent stays for the next one.
  - Each once: a record is marked when the Mac answered. After a lost answer it
    goes again, and the Mac keeps the one it has. A refused call waits for the
    next channel.
  - 40 records a call are the phone's choice; the wire's bound is the 64 KiB of
    a call's arguments.
  - Off: no call starts after it; one on its way may still arrive.
  Tests: `theMacKnowsEveryValue`, `finishedRecordsAreSentOnceWhileOn`,
  `offStopsTheNextCall`, `theRecordsOpenNoChannel`,
  `BackgroundTimeTests.sendingIsTheOwnersChoice`; capture `47-machine-send`.
- rc.R422: On the Mac: `phone.connections` is a call of the channel key's device,
  never of a field. It is taken whole or refused whole (400): a field that is
  missing, null, unknown or given twice, a word outside the closed lists, a
  number that is negative or above 2^53, a fifth route or an empty call keeps
  nothing (`decodeExact`, the decoder of a paired Mac's usage answer). Both
  sides test their lists against `connection-values.json`.
  - The start, in microseconds, names a record among its device's. Of two with
    one start the first stays, also when the second has other content.
  - The ledger (`phone_connections`) keeps the newest 200 of a device, by
    arrival, not by the phone's clock. They hold only times and outcomes, and
    end with the device (a revocation, a new pairing of the key, the purge) or
    with that window; the phone's Forget does not delete them.
  - `cuejack device connections [--device ID] [--json]` reads them on the owner
    socket; no status, log or paired Mac has them.
  Tests: `TestPhoneConnections`, `TestPhoneConnectionValues`,
  `TestPurgeDevices`, `TestDeviceConnectionsText`,
  `RelayInteropTests.directThenRelay` (a phone's real records),
  `TestAgentSocketRejectsOwnerOnlyOperations`.
- rc.R408: Diagnostics shows the newest record's head ("Relay · 1s 640ms to
  connect · ping 450ms", "Not connected", "Connecting"; a channel's ping comes
  with its end). It opens the list, the newest first, with Copy for the same
  list as text. "Open now" is only a dial that won and has no end. Both are read
  again when the record changes, without polling. The words are the case names of the closed lists.
  It replaced the rows "Dead channels", "Relay busy" and "Failed reads in a
  row". Tests: `ConnectionWordsTests`,
  `BackgroundTimeTests.theRecordOfAMacIsObserved`; capture `46-connections`.

## Code map

- the phone app's ConnectionRecord.swift: the record,
  its file, `DialTrace`; `RelaySocket.swift`: `Meter`, `ConnectSteps`.
- `Channel.swift`: `begin`, `lose`, `finished`, `ack`, `cancelConnect` write it.
- `Machines.swift`, `OwnerClient.swift`: `sendConnections`.
- `internal/service/phone_connections.go`: the record's type and its check;
  `internal/task/phone_connections.go`: the table;
  `internal/cli/device.go`: `device connections`.
- the phone app's ConnectionWords.swift, `ConnectionsPage.swift`.
