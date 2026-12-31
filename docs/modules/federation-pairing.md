# Federation: two-way pairing

## Purpose

Two-way pairing: one pairing ceremony gives each machine
a grant on the other, and revocation on either machine ends both
directions. Here A ran `machine add` with B's code (federation.R6) and B
gave the grant (federation.R5). Identity, pairing and admission are in
federation.md; the receipt gate in federation-requests.md.

## Rules

- federation.R23: Pairing back. `machine add CODE [--project DIR...]`
  records, with the pairing, the roots (canonical, at most 16) of the back grant: `view` and no project
  unless `--project` names them. Every code fits
  `federation.MaxCode` (4,096 encoded bytes): invite checks its code
  before it commits, and `machine add` refuses, with nothing committed or
  sent, roots whose back code would not fit. At each start and when a
  pairing becomes active or a pairback commits, every pairing is
  advanced, except in quarantine (federation.R4: no machine is called and
  no back invitation is made; `machine release` resumes): one in progress
  calls `pair` again with its stored code (R6); an active out pairing
  whose machine holds no active grant of A gets its back invitation,
  whose code names A's own federation room (federation.R38, R39). A
  first writes the code to `<state>/machines/<pairing id>/back`
  (synced), then commits the back invitation (one per pairing, bound to
  B's machine id), so a restart reuses the stored code. It sends that
  same code on `POST pairback` (each call at most 8 s) until B answers;
  the retry delay starts at 1 s and doubles up to 30 s (a wake starts it
  at 1 s again). Then it records the answer and deletes the file. A 401 marks the
  pairing revoked (R24). B's route runs the receipt gate (federation.R12)
  keyed by the secret: the same code again gets the same answer; the same
  secret with another code is `conflict`. The code must be of the
  grant's machine (403), the grant active, and no pairing with that
  machine in progress or active (else `conflict`, federation.R6); a pairing name another
  pairing holds is `conflict`. A's R5 gate takes a back invitation
  without the 10-minute expiry, but pairs only the machine it is bound to
  (else `conflict`) and only while its pairing is active (else
  `revoked`). A one-way pairing becomes two-way the same way. `machine
  list` gives each pairing `made` (out or back) and `direction`: `both`,
  `out only` with why, or `in only` on B while its pairing back waits or
  failed, with the error.
  Tests: `TestPairBackRepeat`, `TestLinkPairBackGate`,
  `TestPairBackUnreachable`, `TestPairBackQuarantine`,
  `TestPairBackCodeBound`, `TestPairBackLostReplyAfterReverse`,
  `TestCodeLimit`, `TestBackInvitation`, `TestPairBackReceipt`, `TestPairAgainAfterRemoval`,
  `TestFederationReciprocalViewsStayQuiet`, `TestParseCode`.
- federation.R24: Revocation ends both directions. A pairing and a grant
  are one relationship when the grant came from the pairing's back
  invitation (on A) or the pairing from a pairback through the grant (on
  B). `machine revoke` revokes the grant and removes its pairing of the
  relationship; `machine remove` removes the pairing and revokes its
  grant; each in one transaction, then the removed pairing's credential
  is deleted. A worker that retained an active snapshot before removal
  still checks its key on each call, including with a cached transport;
  a missing credential directory stays absent (relay.R1). A read neither
  recreates its files nor restores ledger authority. The other machine's
  next call is refused for its key
  (401): that marks its pairing `revoked` (federation.R14) and revokes
  its grant of the relationship in the same transaction; its view worker
  calls within seconds. A pairing back that A refuses as `revoked` fails
  and revokes its grant too. Each machine changes only its own grants;
  the pinned refusal is the evidence. A grant and a pairing paired by two
  separate ceremonies (both ways by hand) are two relationships.
  When the other machine notices depends on its next successful connection.
  Only two waits on the way are bounded: one status read is held at most
  20 s, and the pairing loop pauses at most 30 s between its rounds (a round
  calls each waiting machine in turn).
  Tests: `TestRevokeEndsBothDirections`, `TestRevokeCouples`,
  `TestEndedPairingKeyReadKeepsDirectoryGone`,
  `TestRepeatWhoseHealthEndsThePairingGivesTheEnd`,
  `TestRevokeReachesAPeerOfflineForLong`.
- federation.R48: The end of a pairing settles what waits on it. Nothing
  comes back through a pairing that is removed or revoked (imports,
  settles and reads need it active, federation.R15, R18), so in the
  transaction that ends it: an `unknown` forward through it stays
  `unknown` with the reason "The pairing with machine b ended. This
  forward stays unknown; its owner can check that machine."; a copy
  of a message through it that is `queued` or `delivered` becomes
  `undeliverable` as in messages.R8 (it may have been read there), with
  the delivery note "The pairing with machine b ended before the message
  was acknowledged. It may have been read there.", and its sender gets
  one `undeliverable` notice that names the pairing's end; a `queued`
  forward was never sent and is refused first (federation.R55). An acked or
  refused copy and a committed forward stay. Every later outcome write
  of a forward checks its pairing in its own transaction: through an
  ended pairing, the call still sending (a receipt, a refusal or an
  error, after the pairing ended), a settle in flight and a restart's
  stop of a sending forward all leave it `unknown` with that reason, the
  original forward kept by its id. Every call of a forward (`send`,
  `delegate` with `machine` or `to`, and `send`, `cancel`, `accept` of a
  remote task) answers from one outcome boundary that reads the forward
  as the ledger has it after all of the call's I/O (a settle, a health
  read whose 401 ended the pairing): committed; refused with that
  machine's reason; unknown through an active pairing with that call's
  "call again"; unknown through an ended pairing with the stored reason
  and no "call again".
  Tests: `TestPairingEndSettlesWaits`, `TestRevokedPairingSettlesWaits`,
  `TestEndedPairingFencesForwardOutcomes`,
  `TestSettleAcrossPairingEndKeepsTheEnd`,
  `TestLateReceiptAfterPairingEndRecordsUnknown`, `TestForwardOutcomeMatrix`,
  `TestRepeatWhoseHealthEndsThePairingGivesTheEnd`,
  `TestUndeliverableNoteNamesTheEndedPairing`, `TestMessageDigestText`.

## Code map

- `internal/task/machines.go`: back invitations, `PairBack`, the coupled
  ends (`machineEnd`, `RevokeMachineGrant`); `internal/task/forwards.go`
  `pairingEnded`.
- `internal/service/machines.go`: the pairing loop, `pairBack`,
  `LinkPairBack`, directions.
- `internal/local/federation.go` routes `pairback`; `internal/local/loops.go`
  runs the loop.
