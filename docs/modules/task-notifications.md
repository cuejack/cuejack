# Task ledger: notification delivery

## Purpose

How automatic routes select notices, the executor's ask, and the
question summary. There is no urgency class of messages and no
notification mode (decision "2026-11-05 — Every message is delivered now").
Every message goes by the sender's queue, steer or interrupt rules; an idle
recipient wakes.
Noise is stopped at its source: the tool texts, `ask` for a needed answer,
progress as state on Home (activity, plan, the open ask), not messages.

## Rules

- task.R120: Removed (task.R152): there is no notification mode.
- task.R121: Removed (task.R152): no notice is routine.
- task.R122: Removed (task.R152): automatic routes have no eligibility
  filter beyond the queue rules.
- task.R123: Removed with Batch (task.R143): there is no recipient clock.
- task.R124: Removed (task.R152): a Mod poll reads the pending queue
  notices (`ReadNotices` with `QueueOnly`); there is no poll memory.
- task.R125: A known rejection of a digest keeps its content pending for the
  next selection. Never change the membership, order, routing versions or
  phase of a sending digest because a claim or subscription changed.
  Existing receipt and subscription fences still apply. Tests:
  `TestNotificationClaimDuringUnknownDigest`, `TestLateRefusalLeavesTheNewDigest`.
- task.R126: Removed (task.R152): no selection filters a notice.
- task.R127: NewestUnsent returns the newest queue notice beyond the page
  bound too; a result the originator accepted is settled first, so it
  rings nobody. Controls keep their solo route. Test:
  `TestNotificationNewestBeyondPage`.
- task.R128: Selection happens before transport I/O. Existing digests keep
  their membership order (`digest_notices.position`) when read again.
  Claims retain their route-version fence: an old receipt cannot
  acknowledge a newly claimed notice. Test:
  `TestNotificationClaimDuringUnknownDigest`.
- task.R140: An executor's ask is a peer message to its originator's roster
  handle with the ask mark `ask_task`, the task that asked; nothing else
  marks it. It is a steer by default (messages.R16). The import resolves
  the handle (the framing's "Your originator"); with none on the roster
  the ask is refused like a send (messages.R12): a message from Cuejack
  to the asking task. An ask and a send of the same
  text are two messages (`sibling_sends.ask` is part of the keyless
  identity). Tests: `TestExecutorAskAndTell`,
  `TestAskRefusedWithoutOriginatorHandle`,
  `TestSiblingSendBindsAtImport`.
- task.R141: Removed (task.R152): the delivery table had routine rows.
- task.R142: Removed (task.R152): Quiet and its release marks.
- task.R143: Removed (task.R152): All and Quiet.
- task.R144: An ask is open while no later message from the originator
  (a `messages` row of its task the originator wrote: no sibling sender
  and not from Cuejack, `byOriginator`) reached its task
  and the task has not ended; computed on read, with no answered state.
  A task and its status row carry `AskedAt`, the time of the oldest open
  ask. A sibling's message or a refusal from Cuejack (messages.R12) does
  not answer it. Test: `TestOpenAskRule`.
- task.R145: A form question's notice summary is the summary the import
  gave it (executor `questionSummary`: the message, the first choice
  field's title when the message lacks it, its choices when at most 8 and
  200 characters, and a note when the form has more questions); else its
  message. The message stays verbatim (task.R65). Tests:
  `TestQuestionSummaryNamesTheQuestion`, `TestQuestionNoticeSummary`.
- task.R152: Every message is delivered now. Lifecycle notices (result,
  approval, native question, idle without a report) and every message
  (an executor's send to its originator, a peer, cross-Mac or table send)
  are selected alike by every automatic route (BeginDigest, HandDigest,
  the Mod poll, PushCandidates, NewestUnsent): pending, carried by no open
  digest, queue messages and task notices in sequence order, at most one
  page, cut by Fit; a steer or interrupt goes alone (BeginSolo,
  NextControl). An executor's send to its originator is queued, whatever
  its task's state; a send to a sibling is task input. Accepted results
  are settled first. A table's `MessageFields` reads a `routine` field
  from another owner's older Cuejack and ignores it; this build never
  writes it. The local `SendRequest` and the federation `Send`
  (federation.R66) do not have it. Tests:
  `TestEveryMessageIsDeliveredNow`, `TestExecutorAskAndTell`,
  `TestExecutorTellGoesOnEveryRoute`.
- task.R263: A `task` read of the MCP tool that shows a task's report
  delivers the `result` or `update` notice of that attempt to the calling
  session (`ReportRead`: `read_route`, as task.R234 with its residuals), by
  the relation of notice and report that the notices read has, a swarm's
  report too, and withdraws a wake that nothing else needs. So the report
  does not come again as a turn of its own. The evidence is the
  read itself, bound to its session as every call (mcp.R6), not the early
  preview, which proves no reading. An owner's or CLI read, and a read
  before the report, mark nothing. The notice stays listed until the ack or
  the accept. A failed mark is no error of the read: the notice comes once
  more. Tests: `TestReportReadDeliversItsNotice`,
  `TestReportReadWithdrawsTheWake`, `TestSwarmOneOutcomeNoticeAndMemberNoticesInside`,
  `TestSwarmCallerSeesNoMemberIDs`,
  `TestTaskToolIsCompact`.

## Code map

- `internal/task/digests.go`: automatic selection, intent, hook handoff,
  receipt and discovery.
- `internal/task/notices.go`: explicit and poll reads (`ReadNotices`).
- `internal/task/asks.go`: the open-ask read (R144).
- `internal/task/siblings.go`: the ask and send rows at import (R140, R152).
- `internal/executor/question_summary.go`: R145's summary.
- `internal/task/baseline.go`: the tables.
