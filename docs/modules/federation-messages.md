# Federation: messages across machines

## Purpose

Messages across machines: `send` reaches a session of a paired machine as it reaches a
local one. The sending machine (A) commits its copy of the message and
a keyed forward before it sends anything; the other machine (B) commits
the message from the link through the one receipt gate as a peer
message (messages.R10); B's resolver decides its mode; its later states
come back to A in B's link stream, in order. A reply is a plain `send`
to the qualified sender. Nothing is sent twice. Identity and admission
are in federation.md, the receipt gate and settle in
federation-requests.md, the stream and its import in
federation-notices.md, resolution in federation-agents.md, local
messages in messages.md.

## Rules

- federation.R28: B's send route. `POST send` (behind admission,
  federation.R7) takes the forward id as its key, the message and
  thread ids A minted, `to` (the session's handle on B), `replyTo`,
  the text, the delivery mode and the sender's handle and name on A.
  Only checks of the request's own form run before the one receipt gate
  (federation.R12): the key, one-token handles, a name of at most 512
  bytes, a mode, and text of 1 byte to 16 KiB (messages.R3; the same
  limit as A's). Then, in the effect: the grant needs `view` (else
  `permission_denied`), and the message is refused as a local send to
  that session is (messages.R5: an executor, a session that ended, 100
  messages not acknowledged). A message id this
  machine holds, or a thread it holds for a message without `replyTo`,
  is `conflict` (ErrIDUsed), nothing stored. `replyTo` and its thread
  continue the sender's thread, as a local send may continue a thread
  onto a new recipient (A checked that the sender sent or received the
  parent, messages.R5). Identity: the other machine is
  its immutable machine id, never a grant or a name (both change on a
  re-pair). A message here is that machine's when it came through any
  grant ever given to that machine id, or when it is a copy to that
  machine id that was not refused; a session is its handle on that
  machine, unqualified. Only the current request's grant admits it;
  older grants are read for provenance and never admit anything.
  Sharing: a copy that was sent (committed, sending or unknown) shares
  its thread and is a parent, since A chose to send it there and ids
  are random; a refused copy committed nothing there and is neither,
  and a reply settles no forward (the keyed settle does). A parent this
  machine holds must be of that thread (else `conflict`) and one of
  that machine's messages with the sender's handle as its remote party
  (else `not_found`). A parent it does not hold is kept as an external
  reference (`msg_` form, no row here); its thread, when held here,
  must have a message of that machine (else `conflict`), or is
  opened. The message commits with its receipt from `link:<grant>`, with the sender kept as
  `<handle>@<this machine's name for A>` (its pairing to A, else the
  grant's name) and its name; the recipient's notice says "Message m
  from agent h@a (name)", carries `machine`, and a reply goes back with
  `send(to: h@a, replyTo: m)`. A steer or interrupt is stored
  unresolved: the resolver (messages.R16; it decides interrupts too)
  binds it to the turn the recipient's plugin observes, else queues it
  with why; no plugin is asked on the request path. The receipt carries
  the message without its text, every field at most 256 bytes
  (`federation.Sent`); a settle of the key answers the same. Tests:
  `TestLinkSendGate`, `TestLinkSendIDs`, `TestLinkAgentsNeedTheScope`,
  `TestFederationSendReplyParent`, `TestLinkSendMachineIdentity`,
  `TestFederationReplyToUnknownSend`,
  `TestFederationReplyToSendInFlight`, `TestFederationSendBounds`,
  `TestFederationSendModes`, `TestFederationSendEndToEnd`.
- federation.R29: A's send. `send` to a session `to` resolves on
  another machine (federation.R26) is a forward of kind send. A repeat is
  matched on the request as sent before resolution (messages.R4): by the
  sender's key, or keyless a copy whose forward is queued, sending
  or unknown at any age, else an identical one within the window that
  was not refused. It answers with its forward as it is (task.R159);
  nothing is sent again, and its drain settles an unknown one
  (federation.R53). A new send needs this machine outside quarantine and
  the pairing active with `view`; that machine's reachability is not
  checked first (federation.R52; an interrupt is). One transaction
  checks quarantine, the pairing and its name again, refuses a
  `replyTo` the sender neither sent nor received, and commits the copy
  (recipient the qualified handle, the name as listed, no notice on A;
  a steer or interrupt with the mode asked and the note "Machine b binds
  it to its running turn, else queues it.") and the forward under the
  accepted epoch, `queued` (an interrupt `sending`). The call makes one
  try (8 s). A receipt of that message under the forward's epoch,
  through the pairing still active, commits the forward; a 4xx is B's
  refusal ("Machine b refused the message: ..."): the copy becomes
  refused in the forward's transaction and its hop no longer counts; a
  machine away leaves it `queued`; anything else is unknown, written
  under the outcome bound of federation.R14, and the call answers status
  `sending` (federation.R52).
  A state change from B also settles a sending or unknown forward as
  committed (federation.R30), so a later repeat asks B nothing. The
  receipt is the copy's: the mode asked while B has not decided, then the
  mode in effect, and its state now. Each machine counts every message of
  the thread it commits, as in messages.R6.
  Tests: `TestFederationSendLostReply`, `TestFederationSendOffline`,
  `TestFederationSendRepeat`, `TestFederationSendEpochChange`,
  `TestFederationThreadHops`, `TestFederationSendEndToEnd`,
  `TestSendRemoteCopy`, `TestResolveAcrossMachines`,
  `TestFederationSendBounds`, `TestFederationSendStateSettles`,
  `TestImportStateSettlesUnknownSend`.
- federation.R30: Outcomes back to the sender. On B, each change of
  a link sender's message (state, mode in effect, control, why) adds, in
  the same transaction, a notice of kind state to the link's stream
  (federation.R17), with the message id and a detail of at most 4 KiB
  (no body). A's import (federation.R18)
  applies it, with the cursor move, to its copy sent through that pairing
  under that epoch: mode, control and why as given, the state only
  forward (queued, delivered, then acked or undeliverable). Such a change
  proves B committed the message (B commits it with its receipt and
  refuses an id it holds for another), so a sending or unknown forward
  becomes committed in the same transaction; nothing waits for a later
  replay. A copy that becomes undeliverable gives its sender the notice
  of messages.R8, naming the machine. A change of no copy, of a copy of
  another history or refused, or one A cannot read is kept, not applied;
  each is recorded once, and a changed duplicate stops the page
  (ErrChangedDuplicate).
  Tests: `TestLinkMessageStateItems`, `TestImportMessageStates`,
  `TestImportStateSettlesUnknownSend`, `TestFederationSendStateSettles`,
  `TestFederationSendGoneRecipient`, `TestFederationSendModes`,
  `TestFederationSendEndToEnd`, `TestFederationReplyToSendInFlight`,
  `TestFederationSendRepeat`.
- federation.R66: The send has no `routine` field. No supported build sends
  it, so the bridge that read and ignored it is gone: `Decode`, which refuses
  unknown fields, refuses a send that carries it. The local `SendRequest`
  keeps its field for `cuejack mcp` processes of older builds (task.R152).
  Test: `TestWireBridges`.

## Code map

- `internal/task/remotesends.go`: A's copy and forward (`SendRemote`),
  `CommitSent`, the import of state changes; `internal/task/peers.go`
  stores both directions (`RemoteParty`); the tables are in
  `internal/task/baseline.go`.
- `internal/service/remotesends.go`: A's send (`sendRemote`, repeats)
  and B's route (`LinkSend`); `internal/service/peers.go` calls them.
- `internal/federation/wire.go`, `client.go`: the route and its types;
  `internal/local/federation.go` routes it.
