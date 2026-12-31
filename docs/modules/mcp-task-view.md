# MCP: the task view

## Purpose

What the originator tool `task` returns: report first, the rest with
`detail`. Part of the MCP module; its purpose, other rules and code map
are in mcp.md (the view's shared rules: mcp.R9 in mcp-results.md).

## Rules

- mcp.R44: `task` is report first. It drops ordinary detail, never what
  says that something failed, is unknown or blocks work. By default it
  returns the task (state, reason, waiting, the report with its typed
  fields, cut as mcp.R108 and R109 say), the workspace as `id`, `path`, `branch`, `head`,
  `state`, `detail` and `include` (what `.worktreeinclude` copied and
  skipped, worktree.R15), the attempts that mcp.R110 keeps (phase, stop reason, error,
  times), each message without its text (`messageId`, `state`,
  `delivery`, `steer`, `deliveryNote`, so a steer pending or unknown
  shows), an adjustment that failed or blocks the context (with `next`,
  `task.AdjustHeld`, while it blocks), and what waits for the caller (an
  approval or question). `head` is the branch's commit now, read with
  git as the `branches` view reads it (`headUnknown` with git's error,
  `headFrom` for a directory; service.R50), on a workspace neither
  pending nor removed, only for a read that asks (`TaskQuery.Head`,
  `head=true` on the socket): the tool asks; the owner's reads (the menu
  bar's 5 s poll of a selected task, the iOS app's rereads), wait
  polls, receipts and notice snapshots do not, and run no git. A remote
  task's explicit read asks its machine (`head=true` on federation's
  tasks route), which reads the head; a new commit shows at an unchanged
  task version, since an equal version replaces the reference's detail.
  An older peer ignores the request and answers without a head. An
  attempt can be `running` on an ended task while its turn runs
  (task.R89, mcp.R46).
  Tests: `TestTaskToolIsCompact`, `TestTaskReadGivesTheBranchHead`,
  `TestTaskReadAsksForTheHead`, `TestRemoteTaskReadAsksForTheHead`,
  `TestTaskViewShowsABlockedAdjustment`, `TestTaskViewShowsAnUnknownSteer`.
- mcp.R45: `detail: true` adds the rest: the messages with their text,
  the last activity lines, the options, the adjustment once one was
  asked for and each attempt's
  settings, and the whole workspace. `activity` (a count) also returns
  that many activity lines without `detail`. The tool text is general:
  it names no role or verdict. `cuejack task show` (the owner's) stays
  full. Tests: `TestTaskToolIsCompact`, `TestTaskViewShowsOptionsOnce`,
  `TestTaskViewShowsTheSettingsInEffectNow`, `TestOriginatorToolsOverStdio`.
- mcp.R46: A task that ended with its report while its turn still runs
  (task.R90) says so once in `task`, with and without `detail`: its
  current attempt has `note` "reported; the turn is ending" next to its
  unchanged `phase`; the task's own `turn` is left out of this view. A
  task list's line has `turn`, and a cancel or close's workspace line
  carries `cleanupNow` as it is (task.R91). Test:
  `TestTaskViewNamesTheEndingTurn`.

- mcp.R67: `task` lists the task's sends (service.R60) with and
  without `detail` (without it only the newest, mcp.R110), with their
  text (one line): a watcher's findings are its interim results. A task with
  none has no `sends` field. Test: `TestTaskViewListsSends`.
- mcp.R68: `task` shows a routine's `routine` block (service.R66) with
  and without `detail`, and its `waiting` line names the next run; a
  task with none has no `routine` field. No originator tool takes a
  routine parameter. Test: `TestTaskViewShowsRoutine`.
- mcp.R94: A line of `tasks`, the `task` view and a pulled notice about
  a task carry `executor`: the nickname of the task's executor
  (service.R147), beside `profile` ("executor":"Tarf", "profile":"worker").
  Each task of one context has the same one, so the orchestrator sees
  that a fix round went to the same worker. It is no address and the
  handle is not shown there; `agents` gives handles. No field for a peer
  task, or for a task or notice of another machine. Test:
  `TestTaskOutputsCarryTheExecutorNickname`.

- mcp.R96: `task` with `detail: true` adds the task's `usage`
  (service.R148): its token total on this machine, `unknownRecords`,
  `notCounted`, `declared` and `machines`; without `detail` it is left out (ordinary
  detail, mcp.R44). Test: `TestUsageTool`.

- mcp.R103: A request that waits shows what it asks in the first `task` read:
  whole up to mcp.R104's bound, else its first page; read and join every page
  before you answer. Its `approval` has `input`: the
  exact JSON text of the tool call's `rawInput` (else of the tool call,
  which then has none, else of the whole request; `inputOf` says
  `rawInput`, `toolCall` or `request`: that is all the request says),
  carried as one JSON string, so no key of it can be read as a member of
  the view, and decoded only after all pages are joined. The text keeps
  every token, string and field boundary, type, key order and repeated
  key; Cuejack's encoders may only drop white space between tokens and
  write <, >, & and U+2028/2029 as \u escapes, which decode to the same
  value. `summary` beside it is host.RequestInput,
  cut to 1 KiB with "…": display text that can show two inputs alike,
  never what an answer approves. The view replaces the raw request with
  these. The task's other requests that wait for the caller are in
  `otherApprovals`, oldest first (at most 16, then
  `otherApprovalsOmitted`). `approvalId` shows another request of this
  task for this caller, in any state; one of another task, or none, is
  `not_found`; a task on a paired machine is `invalid_argument` (it is
  answered there). One id rule: the read's answerable `approvalId` (top
  level) is the id of the request whose input and options it shows, the
  same as `approval.approvalId`; every other waiting request is only in
  `otherApprovals`. A `tasks` line, the branches view and a notice name
  the first waiting request, which a default read shows. A decision
  applies only to the request it names. Who may read a request does not
  change (service.R13). Tests: `TestTaskReadShowsEachRequestWhole`,
  `TestTaskReadInputIsExact`, `TestApprovalInputsReadApart`,
  `TestApprovalSelectedIDNamesShownRequest`.
- mcp.R104: The input adds at most `ApprovalInputMax` (32 KiB) to the
  completed result, measured with each wire's encoder (`Call.size`); the
  result carries it twice (mcp.R9) and the text mirror escapes it again,
  so up to 16 KiB of JSON text is whole, less with many quotes or escapes. A
  larger input is cut into pages of the JSON text at rune boundaries, and
  `inputCut` says `missingBytes` and `next`: "Call task with approvalId <id>
  and inputFrom <n> for the rest." `inputFrom` (with `approvalId` only, at
  most the input's size) shows the text from that byte (`inputFrom` in the
  answer when not 0). Pages are exact byte ranges of one text; a page can
  parse as another JSON value, so every page of a cut input (the last one too)
  has `inputRule` "input is JSON text: join its pages in order, then decode
  it." Each byte of the raw input that does not start a valid UTF-8 rune is
  shown as one U+FFFD (per byte, not per run); `inputReplacedBytes` counts
  them (absent when 0) and `inputNote` says they cannot be shown as text.
  `inputBytes`, `inputFrom`, the cut and `missingBytes` count the shown text,
  so paging stays consistent. Such a request is answered as any other: the
  answer selects an option and does not depend on how the input shows. Tests:
  `TestTaskReadCutsALargeRequestAndSaysHow`, `TestTaskReadInputIsExact`,
  `TestApprovalInvalidUTF8IsShown`, `TestPageResultSaysJoinThenDecode`.

- mcp.R108: Without `wholeReport` a `task` read shows a report of at
  most `ReportShownMax` (4 KiB) of JSON, measured with the wire's
  encoder; a worker's report and most reviews fit whole. A larger one is
  cut in order: it leaves out `toolFeedback`, `commits` and `checks`
  (the lists an originator reads least), then cuts every text (summary,
  questions, the items of `run`, the findings' and notRun's texts) to
  the longest length that fits, ending in "…", at least 80 bytes. Then
  it trims `run`, `questions`, `findings`, `notRun` and the report's
  `files` (whole entries) from their ends, one item from each in that
  order per round, down to each list's first item; only then do those
  first items go, in the same order, the files last of all. So the first finding and the first `run` and `notRun`
  items stay while any other item can go: the evidence (`run`,
  `notRun`) is what an originator judges a report by on its first read.
  The size is tracked per item, so a long list costs no encoding of the
  whole per item. The typed state (outcome, verdict, head, branch)
  stays. `reportCut`
  says it: `bytes` (the whole report), `left` (items left out per
  field), `textMax` (when texts are cut) and `next` "Call task with
  wholeReport true for the whole report." `wholeReport: true` shows it
  whole, as `cuejack task show` and the executor's `task` do, and alone
  (`taskId`, `contextId`, `state`, `report`) when the task ended and
  nothing in the view failed, waits or is unknown and no other argument
  asks for more. For a typical
  review (report 4603 bytes) the read was 6929 bytes, now 5636 (first, every
  run and notRun item kept), 2081 (repeat) and 6013 (`wholeReport`). Tests:
  `TestTaskReadCutsALargeReport`, `TestTypicalReviewReadSizes`,
  `TestReportCutKeepsFirstItems`, `TestReportCutBoundaries`,
  `TestReportCutCountsFiles`.
- mcp.R109: A read of the report that this server showed the same
  caller before (the same task, report attempt and time) shows only its
  state, its summary's first line (delivery.OneLine) and no lists;
  `reportCut` has `shownAt` (that earlier read) and counts each list in
  `left`. A new report of the task, or `wholeReport`, shows it again.
  The memory is the server's: a relayed connection keeps it for its
  life, at most 512 caller and task pairs (the oldest is forgotten and
  shows once more); a remote request's server is new each time, so it
  shows every read as a first. Only a read that succeeds counts as
  shown: a read refused after the task was read (an `inputFrom` past
  the request's input) leaves the memory as it was. Tests:
  `TestTaskReadRepeatsAReportOnce`, `TestTaskToolIsCompact`,
  `TestRefusedReadShowsNoReport`, `TestRefusedReadShowsNoReportOverMCP`,
  `TestReportCutBoundaries`, `TestTypicalReviewReadSizes`,
  `TestRepeatReadCountsFiles`.
- mcp.R110: Without `detail` a `task` read shows the task's current
  attempt and each other attempt that has not ended or says more than a
  plain end (an error, idle, a resolution, a note or its own report);
  `attemptCount` gives the total when some are left out. It shows the
  newest send only, beside `sendCount`. `detail: true` shows all
  attempts and the newest 20 sends (service.R60). An attempt's report
  keeps its files (paths, or why each was removed; files.R12), with and
  without detail. Tests: `TestTaskViewKeepsTellingAttempts`,
  `TestTaskViewListsSends`, `TestTypicalReviewReadSizes`,
  `TestLateReportFilesInTheTaskView`.

## Code map

- `internal/mcp/originator.go` (mcp-originator.md): `detail` builds the
  view (`taskView`, `messageState`, `workspaceHead`, `adjustmentView`,
  `approvalView`; `taskView.fit` cuts a request's input, mcp.R104).
- `internal/mcp/taskreport.go`: `cutReport`, `repeatReport` and
  `shownReports`, the report a read shows (mcp.R108, R109).
- `internal/service/tasks.go` (`pending`) adds the waiting requests and
  the one `TaskQuery.ApprovalID` names; `internal/task/approvals.go`
  (`WaitingApprovals`) reads the waiting ids per task.
- `internal/service/tasks.go` and `branches.go` (`headNow`) read the head
  for a `TaskQuery` that asks; `internal/local` carries it as `head=true`,
  and `forwards.go`, `receipts.go` (`LinkTasks`) and
  `internal/federation` carry it to the machine that runs the task.
