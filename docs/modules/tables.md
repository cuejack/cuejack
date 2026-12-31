# Tables: agents of different owners at one table

## Purpose

Tables (decision "2026-10-27 — Tables; the app shows task reports; a native RC
channel"): membership and presence of a table between Cuejacks of
different owners. One owner key per Cuejack; the host's Cuejack holds a
table's roster, invitations and end in its ledger and keeps
the table's room open at Cuejack's relay (decision "2026-10-28 — Tables
go through Cuejack's relay; Funnel is deleted"); a player's Cuejack
reaches the host through the room and keeps one Noise IK channel of
`internal/relay` open per joined table. The relay's side of rooms is
relay-rooms.md. The owner drives it with the `table` noun. Seats, the
directory and table messages are in tables-messages.md. The owner's
devices and the menu bar are rc-tables.md and menubar-tables.md. Not built:
block, and the clearing of a durable table at its host (a player's copy ends
by table.R23). The daemon's part is local-tables.md.

The room at the relay (R20-R23, R29) is in tables-room.md.

## Rules

Seats, the directory and messages (R13-R19) are in tables-messages.md.

- table.R1: The owner key is `<state>/table/owner.key`, an X25519 key
  with the relay key's file and directory checks (relay.R1, through
  `relay.LoadOrCreateKey`): made at its first use (a table list, create,
  invite, preview, join or the first admission), never replaced. People
  see it as its fingerprint (the first 8 bytes of SHA-256, hex), which
  `table list` shows. Test: `TestOwnerKeyFile`.
- table.R2: `table create NAME [--as NAME] [--temporary --expires
  DURATION]` makes a table this Cuejack hosts. Names (the table's and the
  host's own, `--as`, by default the account's full name or login name)
  are display names (1 to 40 characters, local.R42). `--temporary` and
  `--expires` go together: a temporary table lasts 1h to 30d (`90m`,
  `12h`, `7d`); without them the table is durable. At most 32 hosted
  tables. Tests: `TestCreateInviteJoin`, `TestTableCommands`.
- table.R3: `table invite TABLE [--once|--reusable] [--expires DURATION]`
  prints a code: `cjt2.` and base64url JSON of the relay's URL (the
  `relayURL` setting, at most 200 bytes), the table's room id
  (table.R20), the host's owner key, a random 32-byte secret and the
  invitation's end. A code of another prefix (`cjt1.`, the deleted
  Funnel transport) is refused. The host keeps only the secret's
  SHA-256. A one-time invitation (the default) is deleted at its use; a
  reusable one counts its uses. It lasts 1h to 30d (default 24h) and
  never past its table's end; at most 32 open ones per table. Tests:
  `TestCreateInviteJoin`, `TestInvitationCode`, `TestTableCommands`.
- table.R4: A table channel is a WebSocket to the code's room at the
  relay (`<relay>/v1/table/<room>`, relay.R61), each frame one binary
  message, and in it the Noise IK channel of `internal/relay`
  (relay.R2–R8) with the prologue label `cuejack-table/v1` and the
  code's host key pinned, end to end: of the channel the relay sees only frame
  headers, sizes and timing (of the room, table.R20 and relay.R61). A peer of
  the owner relay's label never completes one. Each message is one JSON object
  (`op` and its fields). Tests: `TestProtocolLabel`, `TestCreateInviteJoin`.
- table.R5: Admission. The host completes the handshake with any key
  (pending), then the first message decides: `preview` with a secret
  answers the table, its host and players and changes nothing; `join`
  with a secret and a name checks the invitation and the table and uses
  up a one-time invitation and puts the key in the roster (a kicked key
  is refused, table.R9), in one
  transaction; `hello` names a table whose roster holds the key; `leave`
  takes the key out. A failed check answers an authenticated `refused`
  with its reason and closes; any other message closes. `table join CODE`
  shows the preview (table, host fingerprint, players) and joins nothing;
  with `--yes` it joins. The player refuses a code past its end, or to a
  table it hosts, before it dials. A saved copy is bound to its host key:
  a welcome from another host with the id of a table joined here (an id
  is the host's choice) changes no copy and no link. When the player
  cannot keep a table the host just admitted it to, what follows was
  decided by one read of its tables before the join was sent (a failed
  read stops the join with nothing sent): a table it had from the same
  host keeps the membership, the copy and its link (only the new
  channel closes); any other is left again with `leave` on the join's
  channel. The error says the code was used. Tests:
  `TestFailedNewJoinLeavesTheHost`,
  `TestFailedLocalReadAfterTheJoinKeepsTheMembership`,
  `TestFailedLocalReadBeforeTheJoinSendsNothing`,
  `TestJoinRefusesAnotherHostsTableID`, `TestFailedRejoinKeepsPriorMembership`, `TestCreateInviteJoin`,
  `TestTablesThroughTheDaemon`, `TestTableCommands`.
- table.R6: Bounds. The handshake within 10 s (relay.HandshakeTimeout),
  then the first message within 10 s, else the channel closes; a room's
  socket carries at most 48 channels (32 players and 16 before their
  first message; the relay admits as many player sockets, relay.R62), a
  hello over it is rejected busy; a frame is at most 64 KiB (the relay
  closes a larger one); a message over 256 KiB (a directory, or a 16 KiB
  table message with its JSON escapes) ends the channel; at most 8
  channels per key (the handshake is rejected busy); 32 players per
  table; 64 joined tables, checked before the join is sent (joins run one
  at a time, so the check holds until the copy is saved); a link that
  receives nothing for 90 s ends on both sides, and the player pings every
  30 s. A handshake reserves its key slot before its reply is sent and
  releases it after the handler and transport end, including a failed
  confirmation. Cancellation alone does not release the slot. Tests: `TestRoomBounds`, `TestLocalLimitBeforeTheJoin`,
  `TestPerKeyLimit`, `TestPerKeyHandshakeReservations`.
- table.R7: Ends follow the stored times. The table's and the
  invitation's ends are checked in the transaction of every admission
  (preview, join, hello) and before every later message on a link, not
  only by the sweep, with the clock read inside the transaction once it
  holds the write lock, so a code stops working exactly at its end even
  when the admission waited for the lock. Tests:
  `TestExpiryAtAdmission`, `TestExpiryDuringAConnection`,
  `TestExpiryWhileWaitingForTheLedger`, `TestCreateInviteJoin`.
- table.R8: Break-up. At a temporary table's end (the sweep runs at the
  next end and at least every 30 s, by the wall clock) or at `table
  close`, the host deletes the table with its roster, invitations and
  kicked keys in one transaction, then sends each connected player `end` (`expired`,
  `closed`) and ends its link. A delete that fails tells nobody, and
  `close` reports it (unavailable, "is not closed"); success only
  follows the commit. Once every channel of the table's room has
  answered and ended (at most 10 s), the room closes after the frames
  already queued (table.R21, table.R29). A player deletes its copy of the table
  and its records at that `end`, at an authenticated refusal that the
  table is gone, expired or does not hold its key, and at the end it was
  told, even when the host cannot be reached. Tests:
  `TestCloseReportsAFailedDelete`, `TestCloseDeletesRecordsOnBothSides`,
  `TestExpiryDuringAConnection`,
  `TestPlayerEndsATableItsHostCannotTell`, `TestRoomClosesWithTheTable`,
  `TestTablesThroughTheDaemon`. A player that misses the `end` follows
  table.R23.
- table.R9: `table kick TABLE --player NAME|FINGERPRINT` (host) takes the
  player out of the roster, records its key for that table and ends its
  link with `end kicked`, so the player deletes its copy. No invitation,
  one-time or reusable, admits a kicked key to that table again: the
  join is refused with `removed` ("you were removed from this table")
  and uses nothing up; other keys and other invitations are not
  affected. The kicked keys are deleted with the table (table.R8). `table leave
  TABLE` (player) ends the link, says `leave` to the host on a new
  channel and deletes the copy whether or not the host was reached, and
  says which. The host does not leave its own table; it closes it.
  Tests: `TestKickAndLeave`, `TestTableCommands`.
- table.R11: Presence. While the daemon runs, the player keeps one link
  per joined table, started from its copies when the daemon starts. A
  dropped link reconnects with `hello` after a backoff of 1 s doubling to
  60 s, times 0.5 to 1.5, reset by a link that lasted 60 s; a new link of
  the same key and table replaces the old one. A link that the relay
  refuses or closes says the relay's reason (`the host is away` while
  the host's room is closed). The host sends the roster
  (each player with whether it is connected now) at every join, connect,
  drop, kick and leave. `table show` on the host reads its live links; on
  a player, the last roster and the link's state. Tests:
  `TestReconnectAfterADrop`, `TestCreateInviteJoin`, `TestHostAway`.
- table.R12: Every table operation is the owner's: the agent socket's
  answer is permission denied. Agents have no table tool. Test:
  `TestTablesThroughTheDaemon`.

- table.R24: Owner UI rows preserve people/agent counts, host role,
  link availability and real expiry as distinct forms (menubar.R87,
  rc.R145). A missing link observation never implies connected.
  Tests: `TestPresentTables`; `TablesModel.lines`.
- table.R25: UI prominence changes do not change authority: host
  Close/Remove and player Leave retain named confirmation and deletion
  consequences; seated agents keep their actual owner and presence.
  Tests: `TestTableActionsReviewFirst`; simulator table confirmations.
- table.R26: Invitation UI may collapse its code and standing privacy
  help, but keeps QR, expiry, reuse semantics and the host fingerprint at
  join confirmation. Unknown write outcomes never cause an automatic or
  blind retry; check the table first (rc.R146).
  Tests: `TestTableActionsReviewFirst`; `TablesModel.failures`.

## Code map

- `internal/table/table.go`: `Runtime` (owner key, sweep, create, invite,
  kick, close, views), `Error` kinds.
- `internal/table/code.go`: the invitation code and secret.
- `internal/table/wire.go`: the WebSocket transport, messages, reasons,
  dial, `RelayError`.
- `internal/table/host.go`: admission, host links, roster.
- `internal/table/room.go`: the rooms (table.R20, table.R21), the
  relay setting, the shared backoff, the channel handler of the room's
  socket (`connector.ServeRoom`, relay.R67).
- `internal/table/player.go`: player links, backoff, preview, join,
  leave, the deletion of a copy.
- `internal/task/tables.go`: the ledger records and their transactions
  (tables in `baseline.go`).
- `internal/service/tables.go`: the owner role check and error codes.
- `internal/cli/table.go`: the `table` noun.
- Tests run two or three Cuejacks in one process with a local relay
  (devrelay) behind a TCP forwarder that can drop every connection, and
  a clock the test moves (`internal/table/table_test.go`); the daemon
  test runs two daemons and a local relay (`internal/local/tables_test.go`).

Test fixture SQL mutations use `testenv.OpenLedger`, with the store's
DSN and its existing 5 s busy policy on each connection (testenv.R6). Installing or removing a failure-injection trigger waits for
runtime writes; it does not retry a refused statement. Test:
`TestCloseReportsAFailedDelete` checks every held link's stop event at
the failed close, without a sleep.
