# Remote Control: tables

## Purpose

Tables on the owner's devices:
the status carries this Mac's tables, and the native channel carries the
owner's table operations. They are the service's own operations
(tables.md, tables-messages.md) with the owner role fixed: no new table
semantics. Part of the rc module; the channel is rc-channel.md, the menu
bar's side menubar-tables.md.

## Rules

- rc.R90: The status (service `Status.Tables`, owner only, never on
  another machine's view) has this Mac's tables, each as `table show`
  reads it (people with presence, invitations on the host, the link,
  seats with person and presence) with only its newest 5 messages
  (`table.Runtime.Overview`), and this Mac's owner key fingerprint.
  Without a table it is left out, so the status is the one another
  machine views (federation.R22), and no owner key is made (table.R1).
  A failed read leaves the tables out and adds "Cuejack could not read
  the tables now." to `notCovered`. The view (rc.R7) has them as
  `tables` (a list, never null) and `tableFingerprint`, with
  `tablePerson`, the default name for a create or a join (the account's
  full name, else its login name, as the CLI's `--as`; the menu bar uses
  the same). A test that writes a view to a fixture gives the server a
  synthetic name, so the file is the same on every computer and holds no
  real one. Table changes reach the status stream as any other change
  of the snapshot (rc.R57). Tests: `TestPhoneMotionViews`,
  `TestPhoneSwarmViews`, `TestTableCallsAcrossOwners`,
  `TestTableMessagesBothWays`, `TestOwnerKeyFile`,
  `ContractTests.nativeChannel`.
- rc.R91: Calls (rc.R56): `table.create` (`name`, `as`,
  `expiresSeconds`), `table.invite` (`id`, `reusable`, `expiresSeconds`;
  the answer's `code` is also the QR code's text), `table.preview`
  (`code`; joins nothing), `table.join` (`code`, `as`), `table.seat` and
  `table.unseat` (`id`, `agent`: a session of this Mac), `table.kick`
  (`id`, `player`), `table.leave` (`id`) and `table.close` (`id`). Each
  calls the service's table operation through `rc.Owner` with the
  owner role; its errors are the service's (a spent code or a host's
  leave is 409, a session not seated 404). The table operations record
  no device. All but the preview are writes that a device never repeats
  (rc.R62, rc.R80). Tests: `TestTableCallsAcrossOwners`,
  `ContractTests.nativeChannel`.

### The app's side

- rc.R92: Home ends with one Tables section for all shown Macs with a snapshot:
  each table with its people's initials and
  presence, count/host/link badges (R145), and the
  time left (minutes and hours rounded down, days to the nearest; the
  `caution` under 2 h); the Mac's tag (rc.R453) beside the name when several are shown; a Mac without a table has no
  line. New and Join, quiet pills, are on the one header, also without a table;
  with several Macs their sheets ask which one ("On"), and another Mac is a
  fresh sheet: nothing typed or read for one goes to another. Tests (AppModelTests): `TablesModel.timeLeft`,
  `TablesModel.lines`.
- rc.R93: The table page lists the seats (presence, name, person, "you"
  or "away") and the newest messages ("from → to · age", names else
  handles, table.R28). Invite and Seat are primary. The ⋯ menu has host Close/Remove
  (by fingerprint) or player Leave (R145). Close, remove and leave ask first.
  Seat mine offers only this Mac's live sessions not seated yet; one's
  own seat can be taken off. Tests: `TablesModel.lines`,
  `TablesModel.seatCandidates`.
- rc.R94: Join takes a code from a QR scan or a paste (the first word
  that starts with `cjt2.`), previews it (the table, its people, its
  end, the host key in blocks of four, what the table sees) and joins
  only at "Join as NAME" (`tablePerson`, else a typed name). Join uses
  the code that produced the preview shown, never the text again: a
  change of the text drops the preview and a preview answer asked for
  before it, so Join waits for a new preview ("Use another code" goes
  back to the entry). Tests: `TablesModel.codeInText`,
  `TablesModel.fingerprint`, `TablesModel.joinUsesThePreviewedCode`,
  `ContractTests.nativeChannel`.
- rc.R95: Table writes are sent once (rc.R80): Retry only when known unsent; unanswered writes show Unconfirmed
  and Check tables first (R146). Invite makes a code only at
  the owner's press (one-time, or reusable when chosen) and shows it as a
  QR code and as text with the share sheet. Tests: `TablesModel.failures`,
  `ContractTests.nativeChannel`.

## Code map

- `internal/rc/tables.go`: `rc.Tables` (part of `rc.Owner`), its
  `OwnerService` methods and the calls.
- `internal/rc/rc.go`: the view's tables.
- `internal/service/tables.go`: `PersonName`, `StatusTables`.
- `internal/table/table.go`: `Overview`.
- the phone app's Tables.swift: the types and
  calls; the phone app's Tables.swift (model) and `TablesView.swift`.
- `the phone app's contract_fixture.py --tables`: a local devrelay and a
  second daemon that hosts a table, for the contract test and the shots.
