# Federation: the outbox of sends and messages

## Purpose

(Decision 2026-11-09, "Remote sends commit first; the ledger delivers".) A
cross-machine `send` (federation.R29) and a `send` to a remote task
(federation.R20)
commit their forward first, whatever the other machine's state; the
call makes one try; a drain per pairing sends what waits, oldest first,
when the machine is back. The ledger is the outbox: no queue beside it,
no relay mailbox, and an uncertain write is settled by its key, never
written again. An interrupt, `delegate`, `cancel`,
`accept` and tables keep their fail-fast paths. Forwards, settle and
the receipt gate are in federation-requests.md, sends in
federation-messages.md, controls in federation-controls.md.

## States of a forward of kind send or message

The line of a pairing is its forwards of these two kinds under the epoch
A accepts now, in the states queued, sending and unknown, by rowid.

| From | Event | To | Who |
|---|---|---|---|
| (none) | the call commits it (queue, steer, followUp) | queued | call |
| (none) | the call commits an interrupt after a good health read | sending | call |
| queued | health read fails, or B is in quarantine | queued (stop) | call or drain |
| queued | pick or claim while A is in restore quarantine | queued (stop) | call or drain |
| queued | pick or claim: pairing ended, or epoch not the accepted one | refused, notice | call or drain |
| queued | claim: admitted and the head of its line | sending | call or drain |
| queued | an older forward of the line waits | queued (stop) | call or drain |
| queued | 24 h after created_at | refused, notice | sweep, drain |
| queued | the pairing ends; B's epoch changes | refused, notice | that transaction |
| sending | receipt | committed | call or drain |
| sending | 4xx | refused (notice when the drain sent it) | call or drain |
| sending | the relay refused the dial `host away` (not written), admitted | queued | call or drain |
| sending | the same, pairing ended or epoch changed meanwhile | refused, notice | call or drain |
| sending | any other failure; a restart | unknown | call or drain; start |
| unknown | settle by key: receipt or refusal | committed or refused, notice | drain |
| unknown | settle fails | unknown (the line stops) | drain |

Wake sources of the drain: the call that commits a forward, a repeat
(task.R159), the view worker's good health read (every 1 s while B is
away, federation.R42; the view's long poll while B is there), and the
start. Only one drain runs per pairing; a wake during a pass makes one
more pass. Every transition out of `queued` or back into it (the
drain's pick, the claim, the requeue) runs one admission check in its
own transaction (`admit`): A outside restore quarantine (federation.R4;
else it stays queued until the owner's release), the pairing active and
the forward's epoch the accepted one (else refused and told). So a
restore with work already queued sends nothing until release, and an
epoch adopted while a claimed send's dial failed refuses it instead of
queuing it again. Interleavings: a call and the drain both try one
forward, the claim (admitted, and the head of its line) lets one send; the end of a pairing refuses the queued
forwards in its own transaction, so a later claim finds none, and a
send already in flight records its outcome through federation.R48; a
restart turns sending into unknown and keeps queued; an epoch change
refuses the queued forwards in the transaction that adopts it, and the
old epoch's unknown forwards leave the line (they never settle).

## Rules

- federation.R52: Commit first. A new `send` to another machine's
  session, and a new `send` to a remote task, check A's quarantine and
  the pairing (active, `view` for a send; the reference's epoch for a
  message) and commit the copy and forward as `queued`; the peer's
  reachability is not checked first. A qualified `h@b` whose view has no
  snapshot yet is committed too (B decides `not_found`); an unqualified
  name still needs the snapshot. The call then makes one try (8 s): a
  health read, the claim, the send. A receipt answers as federation.R29
  and R20 say; a 4xx is B's refusal, answered at once; a forward that
  stays `queued` answers a receipt with status `queued` and the note
  "Machine b is away. Cuejack sends it when b is back, until T. Do not
  send it again."; one that is `sending` or `unknown` answers status
  `sending` and "Cuejack confirms it with machine b. Do not send it
  again." An interrupt reads B's health first and fails at once
  when B is away ("Machine b is not reachable. Nothing was sent.") or
  when a forward of the line waits queued or unknown; it is never held.
  B in quarantine (health `restored`) leaves the forward queued until
  its owner releases B. Tests: `TestOutboxHoldsWhileAway`,
  `TestFederationPartitionGate`, `TestForwardOutcomeMatrix`,
  `TestOutboxKeepsTheStoredMode`, `TestResolveAcrossMachines`,
  `TestStaleControlKeepsTheNewerLevel` (a qualified handle without a
  snapshot too), `TestOutboxInterruptFailsAtOnce`,
  `TestOutboxHoldsRemoteMessage`, `TestFederationSendOffline`.
- federation.R53: The drain. One per pairing, one forward at a time,
  oldest first, by the table above. An unknown forward blocks the line
  until a settle (federation.R13) commits or refuses it; a refusal does
  not block. A send whose dial the relay refused as `host away`
  (`federation.NotWritten`) was not written and is `queued` again; any
  other failure after the claim is `unknown`. A refusal the drain
  records (B's 4xx, a settle's refusal) tells the sender: a send's copy
  becomes `refused` with why as its delivery note and its sender gets
  the `undeliverable` notice (messages.R8: "Not sent: ..."); a message's
  originator gets a `dropped` notice that names the task, the machine,
  why and the text. At start the drain replaces `SettleForwards` for
  these two kinds; a repeat no longer settles them itself. A call's own
  try is its own: the drain leaves a head that a call tries now, and the
  call wakes the drain when done. A forward keeps the submitting call's
  scope origin by reference (`origin_grant`, `origin_context`: the grant
  or chain root that `callerOrigin` resolved, a nested executor's
  included, as a context records it) and goes under that origin as it
  is then (`OriginNow`), read again in the claim's transaction, after any
  files went before it (federation.R112), whose level the request
  carries: a grant revoked meanwhile ("Its sender's grant
  was revoked. Nothing was sent.") or without Use all my Macs now
  refuses it, told; a message carries the level of that moment
  (federation.R20, service.R74). An unknown forward of an earlier epoch
  of B leaves the line and never settles; its call says so ("Its ledger
  history changed, so Cuejack cannot confirm it."). When the outbox
  stops it starts no drain after that and waits for the running ones; a
  later start drains again. Tests:
  `TestOutboxUnknownBlocksRefusalDoesNot`, `TestOutboxStopRacesWake`,
  `TestOutboxSenderScopeAtTheClaim`,
  `TestOutboxClaimOnce`, `TestOutboxSenderScopeWhenItGoes`,
  `TestOutboxNestedSenderScope`, `TestOutboxQuarantineHoldsQueued`,
  `TestOutboxEpochChangeWhileUnwritten`, `TestFederationSendLostReply`,
  `TestFederationSendEpochChange`,
  `TestFederationControlRepeatsAndSettle`,
  `TestFederationDelayedControls`, `TestFederationReplyToUnknownSend`,
  `TestHeldLine`, `TestOutboxHoldsRemoteMessage`,
  `TestRepeatWhoseHealthEndsThePairingGivesTheEnd`,
  `TestStaleControlKeepsTheNewerLevel`,
  `TestUnknownForwardReasonKeepsNoPeerText`.
- federation.R54: The hold. A `queued` forward is refused at
  `created_at` + 24 h, by the sweep each minute and by the drain
  before it sends a head past it, with the note "Machine b was away for
  24 hours. Nothing was sent." At most 100 forwards wait (queued, sending
  or unknown) in a pairing's line; the next send or message is
  `unavailable` "Machine b is away and 100 messages wait for it. Nothing
  was sent." Tests: `TestHoldExpires`, `TestOutboxHoldBound`.
- federation.R55: Ends. In the transaction that ends a pairing (remove,
  revoke, a 401 from B), its `queued` forwards are refused with the note
  "The pairing with b ended before the message was sent. Nothing was
  sent." and the sender is told (R53); unknown forwards and committed
  copies follow federation.R48. In the transaction that adopts a new
  epoch of B, its `queued` forwards are refused with "Machine b's ledger
  history changed before the message was sent. Nothing was sent.": they
  were never sent, so B's old history is not touched. Tests:
  `TestOutboxPairingEnd`, `TestFederationSendOffline`,
  `TestOutboxEpochChangeWhileUnwritten` (removed and epoch).
- federation.R56: The age line. A sets `queuedAt` on `POST send` (its
  forward's created_at) only when the hold was over 1 min. B keeps it
  as the message's `queued_at` and the recipient's entry says "sent T,
  held N min while the machines were apart". Amended 2026-11-10: the
  health capability `heldMessages` that gated it is removed; every
  supported peer reads `queuedAt` (only the current version is
  supported, decision 2026-11-08). Tests:
  `TestOutboxQueuedAtAfterAMinute`, `TestLinkSendKeepsQueuedAt`,
  `TestHeldLine`.

## Code map

- `internal/task/outbox.go`: the line, the claim, requeue, the hold's
  sweep and the notices of a refusal; `internal/task/forwards.go`,
  `remotesends.go` commit `queued`.
- `internal/service/outbox.go`: the drain (`RunOutbox`, `wakeOutbox`,
  `push`); `remotesends.go` and `controls.go` call it;
  `internal/service/views.go` wakes it; `internal/local/loops.go` runs it.
