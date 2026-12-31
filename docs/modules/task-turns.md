# Task ledger: a report and its turn

## Purpose

How an executor's report and the end of its turn meet in the ledger: the
report ends the task, the turn's own end ends the attempt. Part of the
task module; its purpose, other rules and code map are in task.md.

## Rules

- task.R89: A report ends its task (task.R33), not its turn: the
  executor may go on after `task_done` (a last message, a check), so the
  attempt stays `running`, and the session takes no next turn (task.R31),
  until the host journals the turn's end. That end moves the attempt to
  `ended` with its stop reason and end time, and one `attempt.ended`
  event, although the task has ended; the result stays as it was. A read
  between the two shows a `completed` or `failed` task whose attempt is
  `running`: that is the turn still open, not a lost state. The ledger
  never ends a turn because a report arrived. A host close
  waits for that end (a running turn refuses it), so a close does not
  leave the attempt running. Tests: `TestReportBeforeTheTurnEnds`,
  `TestFollowUpSkipsOwnerWaits`.
- task.R90: The read model classifies that window once: `TurnNote` gives
  `task.TurnEnding`, "reported; the turn is ending", for a `completed` or
  `failed` task whose current attempt is a live turn, else "". The live
  turns are `running` and `cancelling` (a report can land while a cancel is
  in flight; the turn runs until its turn end, which moves it to
  `draining`). Out: `pending` (no report comes from it), `draining` (its
  turn ended; it awaits stop evidence), `uncertain` (a report, then
  recovery: it shows its own phase and still holds its session),
  `interrupted` and the settled phases. `Settled` stays the occupancy fence.
  The note is `Task.Turn` on every task read, `StatusTask.Turn` on the
  status, `TaskStatus.Turn` on scope statuses and `Workspace.TurnNote` with
  `TurnOf`. Each view shows it as it is and infers none; a task read
  (`Service.Task`) classifies the attempt phase it returns, for the
  attempt's `note` and the task's `turn` alike. The service's task, status,
  branches, conversation and watch tasks show it as `turn`, the current
  attempt as `note` (its `phase` stays `running`); the watch printer and the
  menu bar show it after the state (menubar.R28). The
  wait of a task that starts once its workspace is idle reads the same note
  (`openTurn`, `turnWait`): "Task X reported; the turn is ending.", else
  "Task X has a turn that has not ended.". The turn's end removes each.
  Tests: `TestReportBeforeTheTurnEnds`,
  `TestReportThenUncertainIsNotEnding`, `TestTurnNoteMatrix`,
  `TestReportDuringCancel`, `TestTaskReadTurnCoherence`,
  `TestReportedTurnEndingIsNamed`,
  `TestReportThenUncertainShowsNoEndingNote`,
  `TestWatchPrinterShowsTheTurnNote`.
- task.R91: A context read (Context, CloseContext, CloseIfSettled) gives
  its workspace's `TurnOf`, the task whose turn has not ended in a
  session of a context of the workspace, and its `TurnNote` (`openTurn`,
  the same query the wait reads). A close's answer (`closedContext`,
  also of cancel with close) whose workspace no other open context uses,
  as last read for that answer,
  says first in `cleanupNow` "cleanup waits for the turn of task X to
  end", with " (reported; the turn is ending)" when the note is set,
  then what the cleanup would do (service.R41, `afterTurn`); a context
  still open waits for its close, so its preview stays as it was. Tests:
  `TestReportedTurnEndingIsNamed`,
  `TestReportThenUncertainShowsNoEndingNote`,
  `TestCloseNamesNoTurnWhenAnotherContextJoined`,
  `TestWorktreeCleanupKeepsWork`,
  `TestWorktreeBranchMergedIntoDefaultBase`.

## Code map

- `internal/task/turns.go`: `TurnEnding`, `TurnNote`, `turnNote` (the
  task read), `openTurn` and `turnWait` (the workspace wait and
  `Workspace.TurnOf`, `TurnNote`).

- `internal/task/sessions.go` (task.md): `applyTo` ends the attempt on
  `ObsTurnEnd` from `running` or `pending`, whatever the task's state;
  `report` (via `ObsReport`) changes the task only.
