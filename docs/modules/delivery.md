# Delivery

## Purpose

Deliver notice digests to the sessions that delegated, through the attached
harness plugins (harness.md). The core knows no harness: an originator id
`<name>:<native id>` belongs to the attached plugin of that name. An
originator without one (an explicit `--originator` id) reads its own notices.

This module was `internal/originator` until 2026-10-08. Its rule IDs keep the
prefix `originator.R`; the interfaces they name (`Attached`, `Pusher`,
`Session`, `Moder`, `Turns`, `Observer`, ...) and the registry (R1) are now
in `internal/harness`, the dispatcher and digest in `internal/delivery`.

Two delivery kinds:

- **push:** the plugin delivers each digest into the session and confirms its
  receipt. The dispatcher (`Run`) drives it for the daemon's lifetime.
- **pull:** the session's own waiter fetches digests over the agent socket and
  acknowledges them. Claude Code's Mod is this kind (`claude-code.md`).

The plugin side is `Attached`, `Pusher` and `Session` in
`internal/harness/attached.go` (harness.md).

A connected agent's joined handle with a channel subscription is pushed
too: the dispatcher runs the channels' pusher for it, with its coalescing
window and outbox (remote-channels.md, remote.R31, R32); every other
joined handle reads by pull.

The ledger keeps the durable side: digests, send intents and routing versions
(task.R44–R47). The dispatcher never touches a session except through a plugin.

The text of digest entries (originator.R12-R15, R21, R23-R26) is in
delivery-entries.md.

## Rules

- originator.R1: The registry binds an originator id to a plugin by the prefix
  before its first colon. The id must have a non-empty native part. Names are
  lowercase, are unique, and have a known kind. A push plugin must open
  sessions. A nil registry binds nothing. Test: `TestRegistryBindsByPrefix`.
- originator.R2: Only a confirmed receipt delivers. A send without one leaves
  the notices pending, and the digest's receipt is reconciled on later passes.
  Test: `TestReceiptIsTheOnlyDelivery`.
- originator.R3: A digest is never sent twice by itself. A send whose outcome
  is unknown (any error but `ErrRejected`) keeps its intent with a visible
  detail, and its notices stay readable by pull. Later notices form a new
  digest. A digest whose notices were all handled elsewhere closes. Only the
  owner, after confirming the session never received it, releases it
  (service.R24); its pending notices then go out again under the same id. A
  digest that vanishes mid-pass is only logged. Tests:
  `TestLostReceiptIsNeverResent`, `TestOwnerReleaseOffersTheDigestAgain`.
- originator.R4: A send the session proved it did not accept (`ErrRejected`)
  releases the digest, so its notices go into the next one under the same
  deterministic id. Test: `TestRejectionReleasesForTheNextDigest`.
- originator.R5: One digest carries pending notices (task.R152), up to 100 notices
  and 64 KiB of text (`Fit`, messages.R9). A queue digest goes only into a
  session `Ready` reports idle; a pass that finds it running backs off with
  that status (messages.R7, codex.R2). When `Open` or `Ready` fails, the
  notices wait and the error becomes the originator's visible status. It
  clears on delivery, when a pass reaches the session again with nothing
  held (a pass that only reconciles an open digest, whose detail says why
  it waits), and when a pass finds nothing left to deliver (the notices
  were acked while the session was busy), so the status never outlives the
  observation. The originator backs off (interval doubling, capped at 30
  s), so a waiting session is not polled every pass. A committed address
  change wakes `Run` (`Store.Wake(WakeDelivery)`) and discards the failed
  address's backoff, including a missing-address wait; unchanged addresses
  keep theirs. A pass runs after a commit (task.R266), at most one a second
  but for an address, and at the time that the pass before it named: a second later
  while a step runs or a session's receipt is awaited, or when the soonest
  backoff ends. With nothing to deliver there is none. A change during an
  in-flight step is caught by the next pass (normally within one second). Test:
  `TestEnumeratedIdlePeerTaskPushesWithoutCall`. Tests:
  `TestDigestCoalescesWhileNotReady`,
  `TestStatusFollowsTheLatestObservation`,
  `TestNoticesHandledWhileHeldAreNotPushed`.
- originator.R6: A report after a delivered idle notice reaches the session as
  a new `update` digest (task.R33). Test: `TestLateReportAfterIdleArrivesAsUpdate`.
- originator.R7: The plugin's disabled push delivery holds
  new sends, and the reason becomes the status. Reconciliation of open digests
  continues while it holds. An originator that never registered an address
  waits with a status that names `cuejack integrate`. Test:
  `TestDeliveryHeldBySettingsAndAddress`.
- originator.R8: The digest text is the same for every harness, except the
  tool names of a reply line (R23). It names notice
  kinds, task ids, outcomes, one-line summaries, approval ids and Cuejack's
  tools, and never an originator binding or a native session id. A peer message shows in full under its sender's
  handle and name (messages.R9), its lines that look like a frame marker
  tagged `[quoted] `, as in a task's text (messages.R21). Tests:
  `TestReceiptIsTheOnlyDelivery`, `TestDispatcherPushesIntoCodex`,
  `TestMessageDigestText`, `TestQuotedMarkerLines`.

- originator.R9: The roster (roster.md) reads sessions through optional
  plugin interfaces. An `Observer` returns, per target, a status (`idle`,
  `working`, `waiting-on-user` or `unverifiable`; never gone), a reason, the
  cwd when the harness tells it, the last turn start or end it knows and, when asked, the current or last turn
  (`Activity`). Each harness has its own source: Codex reads `thread/read`
  live (codex.R9); Claude reads what its Mod reported under its current waiter
  (`Target.Report`, claude.R13). An `Enumerator` lists the sessions an
  address hosts, with a successful read proving each returned id at that
  address, including partial results. The roster gathers all addresses
  first, rejects ambiguity and fills only empty push originator addresses.
  A `Namer` reads a session's display name (Claude's reported
  title, Codex's thread name). Every call of one roster request carries
  the same `Pass`, where a plugin keeps its reads and its budget for the
  request; the service closes it. Tests:
  `TestObserveReadsThreads`, `TestRosterStatusFromTrustedObservations`,
  `TestRosterSharedNamesShowButDoNotResolve`.

- originator.R11: Peer tasks (peer.md). A receipt is recorded with the turn
  the session says holds it (`ReceiptTurner`); a send with an unknown
  outcome marks its peer attempts unknown, and a reconcile whose receipt
  check finds none holds their tasks for the owner. A pass also visits each
  session with watched peer turns, even with nothing pending: after the
  delivery and on a budget of its own, it reads the session's recent turns
  once (`RecentTurns`) and records each bound turn that is not in progress,
  or not among them, as ended.
  Tests: `TestPeerUnknownDeliveryWaitsForTheOwner`, `TestPeerReceiptBindsTheTurn`,
  `TestPeerTurnWatchNeverStarvesDelivery`.
- originator.R10: Delivery modes (messages.R13, R14). A plugin whose
  sessions take steer and interrupt says so (`Moder`); a push session that
  can act on one turn by id is a `Turns` (`Steer`, `Interrupt`,
  `TurnStatus`), and a session without it gets queue only. A pass handles
  at most one steer or interrupt message, alone and before the queue
  digest, which never carries one (`NextControl`, `BeginSolo`). Tests:
  `TestSteerGoesAloneIntoItsTurn`, `TestStaleControlsFallBackToQueue`,
  `TestInterruptRecoveryChecksTheSameTurn`, `TestInterruptUnknownButLandedEndsTheTurn`.

- originator.R16: When `Open` or `Ready` cannot reach a push session while
  notices are pending and delivery is allowed, a plugin that is a
  `harness.Ringer` gives the status in place of the error and may wake the
  session (codex.R24): its own hooks then take the notices in the turn the
  wake starts (codex.R22). The dispatcher knows no harness and records
  nothing of the wake. Just before the call it reads the sequence of the
  newest pending notice that a digest would take (`NewestUnsent`); with none
  (a hook's handoff, task.R46, took them) it does not call. The plugin wakes
  at most once per newest notice. A hook that takes the notices after that
  read costs one empty turn. Test: `TestDispatcherRingsOnlyOutsideTheSharedServer`.

- originator.R17: All automatic routes use the ledger selection of
  task.R152 before committing an intent or handoff. Test:
  `TestExecutorTellGoesOnEveryRoute`.
- originator.R18: Removed (task.R152): no class leads; a digest is in
  sequence order.
- originator.R19: Removed (remote.R35): there is no channel cadence hold.
- originator.R20: Removed (originator.R21): no routine line.
- originator.R22: The originator's status, a digest's detail and the
  daemon's log keep a push plugin's failure as the plugin's error text
  (Open, Ready, Send, Steer, Received) or Ring's status words. Each
  plugin keeps that text to fixed words and codes (codex.R80-R82,
  openai.R5-R7): the dispatcher adds no other text from a peer. Tests:
  `TestDispatcherStatusKeepsNoCodexText`, `TestChannelGiveUpKeepsNoURL`.

## Code map

- `internal/delivery/dispatch.go`: the push dispatcher: reconcile, hold, send intent, send, receipt.
- `internal/delivery/digest.go`: the digest text, its byte fit, the loop note and the typed next calls (`Action`, `Tools`).
- `internal/harness/attached.go`, `harness.go`: the interfaces, delivery kinds, the registry and the roster interfaces (harness.md).
