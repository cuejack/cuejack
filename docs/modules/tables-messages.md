# Tables: seats, the directory and table messages

## Purpose

Messages at a table (decision "Tables": standard A2A
wire, online only, records destroyed at
break-up): the owner seats sessions at a table, the host shares a
directory of A2A Agent Cards with every player, and agents talk with
A2A `SendMessage` carried in the table's channel (tables.md). Delivery into a
session is the peer-message delivery under a table sender class
(messages.R28-R32); the agent tools are mcp.R69-R71; handles and
presence are roster.R38-R39. Not built: group fan-out, delegate,
block.

## Rules

- table.R13: Seating. `table add TABLE AGENT` seats one of this owner's
  roster sessions at a table (hosted or joined); `table remove TABLE
  AGENT` takes it off. Nothing is seated by default. An executor is
  refused (only sessions take peer messages). At most 8 seats per owner
  per table; a seat that exists is kept. Seats live in the ledger
  (`table_seats`) and go with the table (table.R18). Only the owner seats
  (table.R12). Tests: `TestSeatsAndDirectory`,
  `TestTablesThroughTheDaemon`.
- table.R14: The directory. A player sends its seats (`seats`) when its
  link opens, at each seat change and every 30 s; the host keeps them in
  memory per player and sends every player the table's `directory` at
  the welcome, at each roster change, when a player's seats change, and
  when its own seats' presence changes (checked every 30 s). Each seat is
  an A2A v1 Agent Card with only the text of the session's recorded name
  (one line, at most 80 bytes; the handle when it has none) and, in one
  extension (`https://cuejack.dev/a2a/table-seat/v1`), its handle,
  harness, presence (`idle`, `working`, `offline`) and owner key; never
  a shown name and no source: each Cuejack decodes the text
  (`task.WireName`: the handle is no name) and shows it (roster.R51,
  R52). So a session whose recorded name equals its own handle shows as the
  nickname on another owner's table: display only, routing is by handle. The
  other required fields are fixed and it has no skills. No cwd,
  repository, task, workspace, file or model. A disconnected player's
  seats show `offline`; a kick or leave drops them. A handle an earlier
  seat holds is left out. A card that is not valid ends the link. Tests:
  `TestSeatsAndDirectory`, `TestTableInjectionStaysData`,
  `TestCardCarriesTheRecordedName`, `TestTableHandleNameMessage`,
  `TestTablesThroughTheDaemon`.
- table.R15: The wire. A table message is a JSON-RPC 2.0 `SendMessage`
  (A2A v1) in one `a2a` message of the channel: an A2A Message (role
  `ROLE_USER`, the sender being the client) with one text Part, its
  `messageId` the hash of the sender's handle and its key (the same on
  every try, so the recipient keeps it once), its `contextId` the thread;
  the metadata names the sender's session, the parent's A2A id
  (`replyTo`) and the delivery; the request's metadata names the
  recipient's seat (handle and owner key). Player → host → player: the
  host forwards it and adds the sender's owner key, person and card
  name (the card's text), which it vouches for; a send between the host's seats and a
  player's has one hop. The answer is a receipt Message, or a JSON-RPC
  error whose `data.reason` says why. A send to one's own seat is
  refused (use its local handle). Tests: `TestTableMessagesBothWays`,
  `TestTableSendIsIdempotent`, `TestTablesThroughTheDaemon`,
  `TestMultibytePersonName`.
- table.R16: Every hop checks, in a ledger transaction with the clock
  read inside it, the table's stored end and the places at the table:
  the sender's Cuejack that the table is here and the sender is seated;
  the recipient's Cuejack that the table is here and the recipient is
  seated and active. The host makes one admission per message: in one
  transaction it reads the stored end, both owner keys in the roster (or
  the host's own session seated), then, inside it and under the lock of
  its live state, the players' seats their links sent, the limits and
  the recipient's link, and queues the forward (or, for its own seat,
  commits the message) in that transaction. A forward on the link cannot
  be taken back: any error after it was queued (a canceled context, a
  failed commit) is `unknown`, never a refusal. A kick, leave or unseat takes
  the same write lock or state lock, so it lands wholly before or after;
  no transaction waits on the network. Online only: a recipient whose
  Cuejack is not connected now fails at once with `offline`; nothing is
  queued. The sender commits its copy `queued` before it sends anything,
  so a message the recipient commits always leaves the sender's retry
  record; a refusal deletes the copy that send made; an outcome that is
  not known (no answer in 8 s, a link that ended, the host's `unknown`)
  keeps it, and a retry sends it again under the same id until it is
  `delivered`. Person names are display names (40 characters, not
  bytes) at every boundary. Tests: `TestOfflineRecipientFailsFast`,
  `TestExpiryAndKickStopMessages`, `TestTableSendIsIdempotent`,
  `TestKickDuringRoutingStopsTheMessage`, `TestRefusedSendKeepsNoCopy`,
  `TestMultibytePersonName`,
  `TestAdmissionFailureAfterEnqueueIsUnknown`,
  `TestAdmissionFailureAfterEnqueueKeepsTheCopy`,
  `TestCopyWriteFailureSendsNothing`, `TestTablesThroughTheDaemon`.
- table.R17: Limits. A body is 1 byte to 16 KiB (messages.R3). The host
  counts, per table, 60 messages per player in a minute and 12 per pair
  of sessions (sender, recipient) in 10 minutes. A retry passes
  uncounted, so it is never refused by its first try: a retry is the
  same request (a digest of its target, thread, parent, delivery and
  text) under the same message id from the same authenticated owner and
  sender session, the scope in which the recipient keeps one message.
  The same id with another request is refused (`id-used`); another
  session's id is a new message. A recipient holds at most 50 unread
  table messages (messages.R30). Each link serves at most 16 requests at
  once (more are `busy`). A request holds its place from when it is read
  until its reply starts to be sent, or it ends without one, so a reply
  the other side read proves its place is free. The host frees the place
  and then queues the reply for its writer, which may send it at once (a
  full queue ends the link); a player sends replies one at a time, and
  one waiting for its turn keeps its place. A refused
  send tells the sender why at once.
  Tests: `TestTableRateLimits`, `TestRetryExemptionIsPerSessionAndRequest`,
  `TestTableQueueCapIsSeparate`, `TestPlaceFreeBeforeReplySent`,
  `TestPlacesHoldWaitingReplies`, `TestPlaceFreedWithoutReply`,
  `TestHostReplyFreesPlaceBeforeQueued`.
- table.R18: Records. Table messages are peer messages tied to the
  table (`table_id`): the sender's copy (`table_dir` `to`) and the
  recipient's message (`from`), each with the other side's qualified
  handle, card name and person. The host keeps no copy of a message it
  forwards. `DeleteTable`, the break-up on the host and on every player
  (table.R8), deletes in one transaction the table's seats, messages,
  their notices (and the digests' record of them) and the threads no other
  message uses. A kick or leave deletes the player's copy, so its side
  too. Tests: `TestBreakUpDeletesMessages`, `TestTableQueueCapIsSeparate`.
- table.R19: `table show` lists every seat at the table (yours by roster
  handle, a teammate's qualified, with person, harness and presence)
  and this Cuejack's last 20 table messages (time, from, to, state, the
  first line of at most 200 bytes). Tests: `TestTableMessagesBothWays`,
  `TestTablesThroughTheDaemon`.
- table.R27: Each message line also carries `fromName` and `toName`,
  the names the ledger knows for its two sides (a local session's
  display name, a teammate's name from its seat), omitted when empty.
  They are optional: a reader of an older Cuejack gets none. Test:
  `TestTableMessageLinesCarryNames`.
- table.R28: An owner UI names each side of a message line by its name,
  else by its handle: the iOS table page's "from → to · age" (rc.R93)
  and the menu bar's newest message. Tests: `TablesModel.messageNames`,
  `TestPresentTables`.

## Code map

- `internal/table/a2a.go`: Agent Cards, Message, JSON-RPC, refusal
  reasons and their words.
- `internal/table/seats.go`: seating, presence, the directory,
  teammates and qualified handles.
- `internal/table/messages.go`: the sender's send, the host's route,
  the recipient's receive, the limits, the link's waiting calls.
- `internal/task/table_messages.go`: seats, copies, received messages,
  the break-up's deletes.
- `internal/service/tablesends.go`: seat routes, `Describe` (presence),
  `agents(scope: table)`, the send path and its receipt.
