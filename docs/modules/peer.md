# Peer tasks

## Purpose

Let an agent hand a task to a live peer session, not only to a new executor.
A peer task lives in a context of kind `peer`: no executor
session, assignee = the peer's roster handle. Its brief reaches the peer as
a task notice on the peer's own stream (push into Codex, the Mod's pull for
Claude Code, `notices` for anyone), and the peer answers with `report` (outcome `declined` to refuse). Cuejack does not own the peer's process: there is no stop
evidence, no worktree and no `adjust`. The ledger part is
`internal/task/peer.go`, the service part `internal/service/peer.go`.

## Rules

- peer.R1: `delegate(to, brief)` (agent) creates a peer task. `to` is a
  handle or a name, as `send` resolves it (messages.R2), and only for a new
  request: the raw `to` is part of the request digest, so a retry by key or
  in the keyless window (service.R15) returns the original before `to`
  resolves again. It takes no provider, profile, options (speed included), cwd,
  worktree or base (`invalid_argument` saying to use `to` and `brief` only). The brief
  is at most 16 KiB of UTF-8 without control characters (tab and newline
  allowed), so one task notice always fits one digest. Refused, with what
  to do: an executor (`permission_denied`: delegate with a profile, or
  message its task), a `gone` or `left` handle (`conflict`), the caller's
  own session (`invalid_argument`), an unknown or shared name (messages.R2).
  An unverifiable handle is accepted: the task waits on its stream, and a
  joined handle reads it by pull. `delegate(contextId)` of a peer context is
  retry or rework to the same, still active, assignee. Tests:
  `TestPeerTaskThroughTheService`, `TestPeerDelegateRefusals`,
  `TestPeerDelegateTargetsAndRetry`, `TestPeerTaskRetryAfterReconnect`.
- peer.R3: Each attempt (the brief, or an originator's follow-up) is one
  `assigned` notice on the assignee's originator stream, framed "Task <id>
  (attempt <id>) from agent <handle> (<name>)", with the full text between
  markers that name the attempt id and how to `report` (or decline) with the ids. Digests carry it with queue delivery at idle (codex.R2,
  claude.R5). A running Claude main turn gets only an early preview; it
  does not confirm delivery or bind the attempt. The full digest still
  starts its own turn at idle. A claim never moves an `assigned` or
  `cancelling` notice: it moves the originator role, not the peer's task.
  Tests: `TestPeerTaskLifecycle`, `TestPeerTaskThroughTheService`,
  `TestPeerDelegateTargetsAndRetry`.
- peer.R4: Delivery has four states. `unsent` may be sent; `refused` (the
  harness proved it did not take it, or the owner confirmed with `admin
  release-digest` that it never arrived) may be sent again; `delivered` is
  never sent again; `unknown` (a send whose outcome is not known) is never
  sent again on its own. A push digest's send intent makes its attempts
  `unknown` in the same transaction, before the transport is called, so a
  crash between the send and its recorded answer leaves them unknown; only a
  proven refusal makes them `refused`. The receipt delivers: an ack (the
  Mod's ack after it showed the digest, or the reader's own `ack`) or a push
  receipt. It binds the attempt to the native turn that showed it when the
  transport knows it (the Mod: the turn whose prompt ends with the digest
  id, waited for up to 2 s after the submit returns and kept in the claim
  until an ack is confirmed, so a retried ack names it too; Codex: the turn
  whose history holds the `clientUserMessageId`); an agent's own
  `notices`+`ack` binds none, so that attempt's turn end is not watched.
  `delivered and acked` makes a submitted task `working`. Tests: `TestPeerTaskLifecycle`,
  `TestPeerReceiptBindsTheTurn`, `TestPeerSendIntentSurvivesACrash`.
- peer.R5: Recovery checks an unknown attempt only against its original
  receipt: Codex, the `clientUserMessageId` in `thread/read` (reconcile) of
  a digest whose transport never answered (an error, or a crash after the
  intent; one that answered waits for its receipt); Claude, the digest id
  in the transcript (the Mod's claim, reported unknown; the Mod then ends
  that round and shows the rest only from a new poll, whose digest leaves
  the task out). Claude previews have no delivery receipt and do not make
  an attempt unknown (claude.R5). When the check finds none the task becomes `input-required(owner-resolution)` with an
  `uncertain` notice; a receipt that shows later is the evidence and lets
  it work on; the owner's release lets it be sent again. Nothing is re-sent
  on its own, and `resolve` on a peer task is `invalid_argument` naming
  close, release and delegating again. Tests:
  `TestPeerUnknownDeliveryIsNeverResent`, `TestPeerUnknownDeliveryWaitsForTheOwner`,
  `TestPeerSendIntentSurvivesACrash`, `TestPeerTaskThroughTheService`; plugin
  tests "an unknown task ends the round".
- peer.R6: Transitions follow the contract table. `report(task, attempt,
  outcome, summary, …)` (the shape of `task_done`) for the governing
  attempt ends the task `completed` or `failed`, also under a cancel request
  (a report that lands first wins); another attempt's is kept with an
  `update` notice and changes nothing; a repeat returns the original
  (`recorded: false`); `applied` says whether it ended the task, and one
  that does retires the task's notices its peer has not read.
  `decline(task, attempt, reason)` (also `report` with outcome `declined`
  and the reason as `summary`, which takes no other field) for the
  governing attempt ends it `rejected` (a `declined` notice with the
  reason) or, under a cancel request, `canceled` with basis `confirmed`;
  any other decline is an event only. The bound turn ending without a
  report makes a working task `input-required(no-report)` with an `idle`
  notice, also under a cancel request; a later report still completes it.
  Other turns of the peer change nothing, but a newer turn proves the bound
  one ended. Only the assignee's handles may report or decline; anyone else
  gets `not_found`. Tests: `TestPeerTaskLifecycle`,
  `TestTwoPeerTasksAndAHumanTurnDoNotCross`, `TestPeerLateReport`,
  `TestPeerCancelAndDecline`, `TestPeerReportRetiresUnreadNotices`,
  `TestCanceledTaskWithLateReport`.
- peer.R7: Turn ends come from trusted evidence: the Mod's report of its
  turns (the bound turn not running, or a newer turn) and, for Codex, the
  session's last 50 turns in `thread/turns/list`, read once per session and
  pass after the delivery and on a budget of its own (backing off up to 30
  s while the turn runs). A bound turn not in progress, or not among the
  last 50 (turns are serial, so it is older than all of them), ended. The
  Mod's ack is end evidence too: it says whether the turn it names still
  runs (`turnRunning`, for a turn that load saw start), and an ack for a
  turn that already ended moves the task to no-report at once. The Mod's
  reported turns are kept (the newest 100 per session, and the turns of up
  to 100 running bound attempts), so an end reported before the receipt
  applies when it binds. A missing row is never read as ended: an ack
  without `turnRunning` (a reloaded Mod) for a trimmed turn leaves the task
  working, never sent again, until a newer turn is reported. `send(delivery:
  interrupt)` to the peer ends the bound turn (C2b), recorded as the turn
  ending, never as the work stopping. Tests:
  `TestTwoPeerTasksAndAHumanTurnDoNotCross`, `TestPeerReceiptBindsTheTurn`,
  `TestPeerTurnEndBeforeTheAck`, `TestPeerLateAckNeverLosesTheTurnEnd`,
  `TestPeerTurnWatchNeverStarvesDelivery`,
  `TestPeerTurnEndAcrossAContinuation`, `TestPeerNewerTurnEndsPastTheTrim`.
- peer.R8: The originator's message to the task makes a new attempt at once, only
  from `working` or `input-required(no-report)` and while the peer has not
  ended; a steer (the default) to a working task goes into the peer's
  running turn under the current attempt instead (messages.R18); interrupt
  and reject are `invalid_argument` pointing to `send` with `delivery:
  interrupt`. Cancel
  of a task whose assigned notice was never handed to anyone (`handed_at`:
  no read, poll or digest) withdraws it and cancels at once; otherwise it
  is a request: `cancelRequested`, and a `cancelling` notice asks the peer
  to stop and confirm with a decline. Closing the context (originator or
  owner) cancels its tasks with basis `closed-without-stop-evidence`,
  withdraws their unread notices and tells a peer that was handed one; it
  never says the work stopped. Tests: `TestPeerLateReport`,
  `TestPeerCancelAndDecline`, `TestPeerClose`,
  `TestFederationPeerControls`.
- peer.R9: A peer that went away (`gone`, `left`) keeps its tasks' states;
  nothing is sent again; a follow-up or a new delegation to it is
  `conflict` saying to close the context or delegate again. Test:
  `TestPeerGone`, `TestPeerDelegateRefusals`.
- peer.R10: The peer sees its tasks with `tasks(assigned: true)` and reads
  one with `task`; `agent show` of the peer lists its open peer tasks, with
  ids for the holder and counts for anyone else (roster.R8). Tests:
  `TestPeerTaskThroughTheService`.

- peer.R11: A peer task may come from a session of a paired machine
  (federation.R31): its context's originator is the link
  (federation.R11), and the context keeps the delegating session,
  qualified with this machine's name for that machine. Its assigned and
  cancelling notices are framed from that session and carry `machine`;
  a steer of the link's message goes from the link as that session.
  R1-R10 apply otherwise. Tests: `TestLinkPeerTaskFraming`,
  `TestFederationPeerControls`.

## Code map

- `internal/task/peer.go`: peer contexts and attempts, delivery states and receipts, turn ends, report, decline, cancel, close, follow-ups.
- `internal/service/peer.go`: delegate to a peer, report, decline, the pull driver's unknown report, the assigned listing and read.
- Elsewhere: the digest text (`delivery/digest.go`), receipt turns and the turn watch (`delivery/dispatch.go`, codex `Received`/`ReceiptTurn`), the tools (`mcp/originator.go`), the Mod (`register.js`, `logic.js`), CLI `task delegate --to` and `task list --assigned`.
