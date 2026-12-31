# Peer messages

## Purpose

Let one agent send another a light, reliable message with no task state
machine. A message goes from the sender's roster handle to the recipient's
(roster.md), is persisted
before the receipt returns, and rides the recipient's existing notice stream:
push into Codex, the Mod's pull for Claude Code, `notices` for anyone. On the
wire a thread is the A2A `contextId` and a message is an A2A `Message` with
no `taskId`, role `agent`, its text as one part and the sender named in its
metadata. Delivery is `steer` (the default), `queue` or `interrupt`
(C2b, messages.R16); executors reach their siblings and originator with
the bridge's `send`, and an originator redirects its executor with
`send` to its task and `delivery: interrupt`.

The owner's own text to a session is not a peer message: it goes
through owner inputs (inputs.md), a separate path that `send` never takes,
so messages.R10 holds.

Executor sends and asks (R12, R15, R24, R25, R35, R37, R38, R41) are in
messages-executors.md.

## Rules

Rules for delivery (R7, R8, R9, R10, R18, R19, R20, R21) are in messages-delivery.md.
Rules for steer and interrupt (R11, R13, R14, R16, R17) and for a followUp
shown before a report (R22, R23) are in messages-steer.md.

- messages.R1: The ledger keeps `threads` (id, hop count) and
  `peer_messages` (key, sender, `to` as written, the recipient handle it
  resolved to, thread, `replyTo`, body, delivery mode, hop, state). They are not task messages and use no
  task or session. A notice has a task or a message, never both, and the
  kinds `message` (to the recipient) and `undeliverable` (to the sender)
  carry a message. Reads join tasks and messages optionally; a message
  notice's `contextId` is its thread.
- messages.R2: `send(to, text, replyTo?, delivery?, key?)` (agent). The
  sender is the caller's own roster entry, never a request field; an
  originator with none (an explicit `--originator`, a session not on the
  roster) is `permission_denied`. `to` is a handle (any state) or a name,
  resolved only for a new request (messages.R4): a name resolves among the
  agents on this machine that have not ended, as a listing last recorded
  them, and is never an identity. A name two agents
  share is `conflict` listing each handle with its cwd; an unknown one is
  `not_found` pointing to the agents tool. Names resolve on the machine,
  not the caller's workspace, so a send never needs the caller's directory.
  The sessions of paired machines take part (federation.R26); a send to
  one crosses machines (federation.R28-R30).
  Tests: `TestSendResolvesNames`, `TestNicknameShowsButDoesNotResolve`,
  `TestShownNameBySource`.
- messages.R3: The message and its notice commit in one transaction before
  the receipt returns: `messageId`, `thread`, `status` (the message's state:
  `queued` when new), `to`, `toName`, `key`, `hop`, `delivery` (in effect),
  `deliveryNote` (why it differs from the request, roster.R12),
  `deduplicated` and the loop `note`. A body is 1 byte to 16 KiB of UTF-8 with no control
  character but tab, newline and carriage return; anything else is
  `invalid_argument` and is refused whole, never cut. Tests:
  `TestSendIsIdempotent`, `TestSendRefusals`, `TestSendRefusalsSayWhatToDo`.
- messages.R4: A retry is matched on the request as sent, before `to` is
  resolved: `to` as written, body, `replyTo` and delivery. A key is the
  sender's: the same key returns the original, and other content under it
  is `conflict`. Without a key the service mints one and compares the
  request with the sender's sends within the keyless window (service.R15),
  newest first. Both paths return the original with `deduplicated`, even
  when the name now belongs to another session; the ledger repeats the
  match in the send's transaction. A repeat never counts a hop. The MCP server mints no key (mcp.R10), so a send repeated
  after a lost reply, an MCP reconnect or a daemon restart returns the
  original. Tests: `TestSendIsIdempotent`, `TestSendRetryReturnsTheOriginal`,
  `TestSendRetryAfterReconnect`, `TestRetryAfterTheNameMoved`.
- messages.R5: A new send is refused, with what to do: an executor's handle or
  name `permission_denied`, with the way that works: the id of its task in `to`,
  which `tasks` lists (the refusal does not say which task or who holds it); a `gone`
  or `left` recipient `conflict`; oneself `invalid_argument`; a `replyTo`
  the sender neither sent nor received `not_found`; a recipient holding 100
  messages it has not acknowledged (`queued` or `delivered`) `conflict`,
  nothing sent; an unknown `delivery` `invalid_argument`. Tests: `TestSendRefusals`, `TestSendRefusalsSayWhatToDo`,
  `TestJoinedHandleReadsByPullAcrossReconnects`.
- messages.R6: A send without `replyTo` opens a thread; with it, the reply
  joins that message's thread. Hops count per thread. From hop 10 the
  receipt and the recipient's digest carry the note "Reply only with an
  answer or an action that the other agent still needs; else let the
  thread end." (a concrete rule instead of "Wrap up", 2026-11-18). A thread has no hop limit: long work can need many
  messages, and of the counts only the recipient's unacknowledged cap (R5)
  refuses a send.
  Tests: `TestSendRefusals`, `TestMessageDigestText`,
  `TestFederationThreadHops`.

- messages.R45: Who took part in a message is a session, not a handle: a
  local session can have an entry per surface (roster.R57), and its sends
  come from one while a reply reaches another. `sameParticipantSQL` is the
  one test: the same handle, or two session entries of one originator. It
  decides, in the send's transaction, whether the sender sent or received
  `replyTo` (R5), also at a table, and whether it sends to itself. The
  sender's handle and so its key (R4) do not change. A joined handle, an
  executor, a link and a teammate are only themselves. In a send to another
  machine `replyTo` needs the sender's own handle, since that machine knows
  a participant by its handle alone (federation.R28). Tests:
  `TestOfferedReplyAcrossTheSessionsHandles`, `TestParticipantIsTheSession`,
  `TestTableReplyFromTheSessionsOtherEntry`.
- messages.R31: `send` to a table teammate's qualified handle
  (roster.R38) is a table send (table.R15, table.R16), matched before it
  goes as R4 matches: a key, or keyless the window. A repeat of a
  `delivered` copy returns it (`deduplicated`); a repeat of a `queued`
  copy (outcome not known) sends it again under the copy's key and id.
  A new one needs the sender seated at that table; `replyTo` must be a
  message of that table the sender sent or received (else `not_found`).
  The receipt's `status` is `delivered` once the recipient's Cuejack
  committed it, with a `deliveryNote` that names the person and the
  table. A refusal is `conflict` with the reason and "Nothing was
  sent."; an outcome not known is `unavailable` and says to send again.
  Tests: `TestTablesThroughTheDaemon`, `TestTableSendIsIdempotent`.
- messages.R32: The wire view of a table message carries
  `metadata.table` (id, name, person, direction `from` or `to`); `from`
  is the teammate's qualified handle on a message from it, `to` on the
  copy. Tests: `TestTablesThroughTheDaemon`.

- messages.R33: Removed (task.R152): a send has no `routine` flag; one
  that names it is refused as an unknown field.
- messages.R34: Removed (task.R152): no envelope carries routine; it is
  no part of send identity.
- messages.R36: Removed (task.R152): there is no recipient mode.
- messages.R43: Removed (R44): a reply acknowledged the replied message;
  a reply proves no read on the recipient's machine.
- messages.R44: When the recipient's session ends (R8), a message its own
  `notices` read returned (`delivered`) stays `delivered`: no new state,
  settle or notice; the sender's `delivered` is the true fact. Only a
  message still `queued` for that recipient becomes `undeliverable`. No ack
  is added: read is not handled. Nothing new crosses the wire; schedules,
  tables and pairings keep their rules. A new send answers `queued`. A repeat can answer
  `delivered` or `acked`, and its `deliveryNote` says what that confirms: the
  agent got it, and did or did not acknowledge it; for a table message
  the other Cuejack's acceptance (R31). The tool text does not list them (2026-12-29).
  Tests: `TestSendRetrySaysWhatTheStatusMeans`, `TestReadMessageStaysDeliveredAtTheEnd`.

## Code map

- `internal/task/peers.go`: threads, messages, send with deduplication and refusals, delivered and acked states, undeliverable on a handle's end.
- `internal/task/delivery.go`: steer and interrupt controls, the solo digest, the queue-only filter.
- `internal/task/siblings.go`: sibling sends bound at import, the siblings an attempt's framing names.
- `internal/task/sends.go`: the sends a task lists (R24, R25).
- `internal/service/peers.go`: send (sender, name resolution, refusal texts), the A2A wire view.
- Elsewhere: digest text and `Fit` (`delivery/digest.go`), the idle gate (`delivery/dispatch.go`, codex `Ready`), the `send` tool (`mcp/originator.go`).
