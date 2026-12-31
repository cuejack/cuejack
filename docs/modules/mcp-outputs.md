# MCP: typed report fields and next calls

## Purpose

The typed fields of an executor's `task_done` report (`outputs.Typed`)
and their one validator: a reviewer's verdict and findings, the head, the
checks run and not run, and the executor's feedback on its tools. The
host checks them before it journals a report, the ledger keeps them with
the result (task.R80) and views show them. A refusal's next call is typed
too (R92, R93). Part of the MCP module; its
purpose, other rules and code map are in mcp.md.

## Rules

- mcp.R35: `task_done` takes optional typed fields at its top level
  (`outputs.Typed`): `verdict` (GO or NOGO, "Reviewer only: GO or NOGO for
  the commit in head. Leave it out when the task asks for no merge
  decision."; there is no third value), `head` (a full commit sha, 40 or 64
  lowercase hex digits), `findings` (each `id`, 1 to 64 bytes without spaces
  and unique in the report, `severity` P1, P2 or P3, `location`, `scenario`,
  and optional `evidence`, `cause` and `fix`: "Optional: a suggested fix.
  The worker still fixes by the cause."), `run` and `notRun` (each `check`
  with its `reason`). A verdict needs a head. `Typed.Check` bounds them: 50
  findings, 100 items a list, 2 KiB an item, 256 KiB encoded. The host
  checks before it journals a report and refuses an attempt's first invalid
  report, naming the field, and journals nothing: "… Fix it and call
  task_done again, or leave the typed fields out. A second invalid call is
  recorded without the typed fields"; the bridge returns it as a tool error,
  so the executor can fix it in the same turn. The next invalid report is
  journaled as it is: the ledger keeps its text with the typed fields
  unknown (task.R80): "… without the typed fields (reason): they are
  unknown". Refusals are counted in memory, so after a host restart one more
  is refused. A report without them works as before. A field left out is
  unknown, never GO; a misspelt key is refused (mcp.R120). No field depends on
  a role. A host older than its bridge drops the fields and
  records the report without them. Tests: `TestTypedFieldsCheck`,
  `TestEmptyTypedEncodesAsNothing`, `TestTypedReportEndToEnd`,
  `TestSecondInvalidTypedReportIsRecorded`,
  `TestSecondInvalidTypedReportCompletesTheTask`,
  `TestTaskDoneReportsToHost`.
- mcp.R38: `toolFeedback` is an optional typed field of every executor:
  at most 5 items, each `tool` (the tool or command), `problem` and
  `suggestion`, 1 to 300 bytes each, inside the 256 KiB bound of the
  whole. `Typed.Check` checks it as the other fields, so an invalid item
  is refused once and then recorded with the typed fields unknown
  (mcp.R35). The `task_done` description adds one sentence:
  "toolFeedback: optional; a tool or step that got in your way, the
  problem, and a suggestion." There is no new agent tool: an originator
  sees the `toolFeedback` of its own tasks' reports in `task`, as the
  rest of the report (task ownership, service.R9; a read cut to size
  leaves it out first and says so, `wholeReport` shows it, mcp.R108),
  and `cuejack feedback list` is the owner's collected view
  (service.R43). Tests: `TestTypedFieldsCheck`,
  `TestSecondInvalidToolFeedbackIsRecorded`, `TestToolFeedbackList`.

- mcp.R47: A report's `head` must be a commit of the repository at the
  session's working directory. The host asks git (`worktree.IsCommit`,
  worktree.R16) before it takes its lock. A sha git does not have is refused
  like an invalid typed field, once per attempt, counted apart from
  mcp.R35's refusal so both can be fixed in the turn: "head … is not a
  commit in this repository. Run git rev-parse HEAD in the work tree and
  give its full output as head, then call task_done again. A second call
  with this head is recorded with the head not verified". The next report
  keeps it with `headUnverified` "not a commit in the repository of the work
  tree". When git cannot tell (outside git, git missing, a timeout) the
  report is recorded with `headUnverified` "git could not check it: …". A
  head must itself be a commit object: an annotated tag's sha is refused
  like an unknown one. The mark is bounded apart (`MaxItem`), outside the
  executor's 256 KiB, so it never voids valid fields. The host clears a
  `headUnverified` the executor gives before any check, so the journaled
  mark is the host's own; import and transcript take it as journaled.
  The bridge answers "Report recorded … Its head is not verified: …". The
  mark is kept with the typed fields (no migration) and shown wherever the
  head is: the task view's report and attempt reports, the notice
  (`headUnverified`), its digest entry ("head … (not verified: …)"), a
  referencing brief, the transcript's report entry (cut to 300 bytes), a
  notice and task snapshot sent to a paired machine (cut as its head,
  `boundReport`) and the branches view's tasks; the branches view also
  checks a GO head itself (service.R52). A commit off the work tree's branch
  is not refused. Tests: `TestReportHeadIsChecked`,
  `TestFabricatedHeadIsMarkedNotVerified`, `TestHeadMarkIsBoundedApart`,
  `TestHeadMarkIsBudgetedApart`, `TestTranscriptEntryKeepsTheHeadMark`,
  `TestRemoteNoticeKeepsTheHeadMark`, `TestSlowHeadCheckDoesNotHoldTheHost`,
  `TestHeadMarkSurvivesHostRestart`, `TestTypedReportEndToEnd`,
  `TestResultEntryCarriesVerdictAndHead`.

- mcp.R49: The `task_done` description does not assume code review: "Give
  the typed fields (head, run, notRun, verdict, findings) only when the
  brief asks for them." `head` says it is for git work, `run` that a check
  can be a test, a build or a verified source, `notRun` that it shows
  what the result does not prove. The schema and `Typed.Check` are
  unchanged. Test: `TestTaskDoneReportsToHost`.
- mcp.R92: A refusal because the task ended, the agent ended or the state
  is unknown names the call that works next, in words and typed
  (`service.Error.Next`, a `delivery.Action`; the words come from the
  action, `refuse`). For an ended task (a message to it, or an accept
  without a report) the call comes from the current facts of its context
  (`continuation`): a `delegate` with its `contextId` and
  `referenceTaskIds` while the context is open and, for a peer context,
  its assignee still runs; a `delegate` with `referenceTaskIds` only once
  the context closed; `agents` once a peer context's assignee ended. An
  accept chooses it after its own close. A message to a peer task whose
  peer ended, a delegate to an agent that ended, a send to an agent that
  ended or stopped: `agents`. The test executes each call it gets. Test:
  `TestRefusalsNameTheNextCall`.
- mcp.R93: An MCP tool error carries a refusal's `next` action in its
  structured `error` beside `code` and `message`. Test:
  `TestNoticesNameTheReplyRoute`.

## Code map

- `internal/outputs/outputs.go`: a report's typed fields and their one
  validator, shared by the host, the ledger and the views.
- `internal/mcp/executor.go` (mcp.md) gives their schema in `task_done`;
  `internal/host/link.go` (host.md) refuses the first invalid report and
  checks the head and journals its own mark; `internal/executor/journal.go`
  imports the report with that mark.
