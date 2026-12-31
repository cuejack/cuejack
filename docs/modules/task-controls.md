# Task approvals, cancel and owner resolution

## Purpose

How the ledger records an executor's approval requests and their decisions,
a cancel of a task, a turn whose outcome is uncertain and the owner's
resolution of it, and a host refusal before a prompt. Part of the task
module (task.md).

## Rules

- task.R35: Approvals keep the tool call, options and request verbatim (host.R8), one row
  per host approval. A working task whose current attempt has an undecided
  request is `input-required(approval)`. A decision names an offered option
  and is immutable (a repeat returns it, also without its
  reason; another reason conflicts); an agent reviews only its own
  tasks' requests, picks only `OneTime` options (else `ErrOwnerOnly`), as
  does an owner's device (rc.R8), and may escalate, after which only the
  owner decides. The
  host's own outcome (link, cancel, policy) is recorded separately and closes the
  request. Test: `TestApprovalRoundTrip`.
  Accepted residual (2026-11-19, after two review rounds): a request the
  host answers at once (`autoAllow`, reject policy, oversized, cancel)
  still raises an approval notice that is superseded a few milliseconds
  later. Locally nobody sees it; a link export can carry it to the
  originator's other Mac, where answering it finds the approval already
  decided. It is harmless: nothing waits on it.
- task.R235: Removed before merge (2026-11-19): an approval the host answered at once was recorded
  resolved, with no notice.
- task.R36: Cancel may give a reason. A task with no running turn (submitted, or
  `no-report`; a held one, task.R84) is canceled at once; a running turn stays `working` with
  `cancelRequested` until the host's stop evidence, which a forced `cancelled`
  stop reason is not. A report that arrives first wins. A fenced cancel
  acts only at its attempt and generation (rc.R9). Tests:
  `TestCancelNeedsStopEvidence`, `TestReportBeforeSlowListing`.
- task.R37: An uncertain turn makes its task `input-required(owner-resolution)`;
  a message cannot clear it. `Resolve` needs the generation and evidence, may
  carry the owner's assertion that the work stopped, and only records the
  request on the uncertain attempt, with basis `verified` or `owner-asserted`.
  Host confirmation (host.R14) then makes the task `canceled` if a cancel was
  requested, else `input-required(no-report)` in generation + 1 with its partial
  activity and a `resolved` notice; only an explicit message continues it. A
  host refusal is recorded on the attempt, which keeps blocking its session; the
  owner may resolve again. A repeat with the same evidence returns the task.
  Test: `TestUncertainNeedsOwnerResolution`.
- task.R38: A host refusal before the prompt intent (`MarkUnsent`) fails the task
  with a `daemon` result naming it; nothing retries. Test:
  `TestUnsentAttemptFailsTask`.
- task.R40: A cancel of a pending attempt (committed, host acknowledgement
  unknown) never sends it: `NextAttempt` stops returning it and the cancel is
  relayed by attempt and nonce. The host's record that it never received the
  prompt ends the task `canceled`; a received prompt is cancelled as its own turn
  (task.R36). Test: `TestCancelPendingAttemptNeverSends`.
- task.R258: The outcome of an agent's own action that went as asked is
  recorded and readable but starts no push (the owner 2026-12-09). A cancel
  records, as typed data, its requester (`tasks.cancel_by`: the asking
  originator, NULL for the owner; only the first request sets it) and that
  requester's close (`tasks.cancel_close`: the reason of its `cancel` with
  `close`; a repeat with close adds it). A cancel that ends its task
  `canceled` after the request returned (stop evidence, the end of the
  session's own work, a peer's confirming decline) completes in that
  transaction (`notifyCanceled`). When the task's route is the requester:
  with close asked, `closeAfterCancel` closes the context by the check of
  close (`settledClose`, which `CloseIfSettled` uses too: no task of
  another route; none that waits, owner waits included, or has a report
  not accepted) and only when the task is the context's last. Its outcome
  is typed (`CloseOutcome`: `closed`, `other-route`, `waits`, `not-last`),
  recorded in `tasks.cancel_closed` and as event `task.cancel.closed` or
  `task.cancel.kept` (detail: the reason). The `canceled` notice is then
  recorded as handed to that route at its routing version (`read_route`),
  so no push digest, pull waiter poll or turn-end hook takes it (`unsent`)
  and no turn starts. The task read and the session's own notices read
  still return it; its ack rules are unchanged. A kept close is not what
  was asked: the notice carries that reason's own text
  (`CloseOutcome.Next`) and pushes. The deferred close is one recorded
  request: its identity (requester `cancel_by`, task, close, reason
  `cancel_close`, which says "no reason given" for none: it also says that
  close was asked) and its outcome (`cancel_closed`). A repeat is a cancel
  with close with the same identity, the same caller included, or without a
  reason (`SameReason`; only a blank reason is none, another is compared as
  written); it is answered from that record only, as one outcome (service
  `recordedClose`: `closing` with `recorded`, the context id, whether that
  close closed it, and `kept` with the reason; no context read now, so a
  later close does not change it); the task's workspace now is its own
  `workspace` line. A call of another requester (after a claim) or with
  another reason is a new close request, checked now (`CloseIfSettled`).
  Residual: a repeat for a task on a paired machine that gives another
  reason than before, or none, is a new request (its digest holds the
  reason), so it asks for the close that then happens.
  Still pushed, and never closed: an owner's cancel; a cancel that went
  another way (a report first: `result`; `uncertain`; the `canceled` after
  the owner resolved it); a route that a claim moved after the request
  (the claim raises the routing version). A peer's close by its originator
  adds no notice, by the owner a pushed one (closePeer); a schedule its
  route deleted adds none (schedule.R16). Tests:
  `TestOwnCancelStartsNoPush`, `TestOwnerCancelStillPushes`,
  `TestFailedCancelStillPushes`, `TestClaimedCancelPushesToTheNewHolder`,
  `TestPeerCancelConfirmedQuietly`, `TestOwnCancelWithCloseClosesLater`,
  `TestCancelCloseThatCannotRunPushes`, `TestFailedCancelClosesNothing`,
  `TestCanceledEntryCarriesTheKeptClose` (delivery),
  `TestDeferredCloseKeepsAnOwnerQuestion`,
  `TestRepeatedCancelReturnsTheRecordedClose`,
  `TestQuietCanceledOnlyByTheSessionsRead`,
  `TestKeptCloseNamesTheOtherHolder`, `TestKeptReplayAfterNewClose`,
  `TestRepeatWithoutAReasonIsNoNewClose`,
  `TestReasonsAreComparedAsWritten`,
  `TestOtherCallerCanCloseWithSameReason`, `TestKeptCloseNamesLaterTask`
  (service), `TestMCPShowsKeptOutcomeAfterLaterClose`,
  `TestReplayDoesNotClaimCurrentOwnerOnly` (mcp).

## Code map

- `internal/task/approvals.go`
