# ACP host: followUps held for a report

## Purpose

How the host holds an originator's followUp for a running turn and shows
it to the executor in place of that turn's first report (messages.R22).
The host never reads the ledger: the daemon hands it the followUps. Part
of the host module; its purpose, other rules and code map are in host.md.

## Rules

- host.R50: `_cuejack/followup` hands the host a followUp, named by
  incarnation, task, attempt and message id, with the text the executor
  reads (at most `MaxFollowUpText`, 1 MiB, else invalid). It is held, journaled as `followup_held` (replay class Safe)
  before the answer, only while that attempt's turn is the session's
  last, not ended, not reported and with no cancel asked; else the answer
  says why (`the turn reported first`, `the turn ended first`, `the turn
  is being stopped`, `the attempt did not run in this session`, `the
  session is closed`) and nothing is journaled. A repeat returns the held
  state (`held`, `shown`); the same message id for another attempt is a
  conflict. Tests: `TestFollowUpShownInPlaceOfTheReport`,
  `TestFollowUpYieldsToCancel`.
- host.R51: A valid report (host.R10, after the typed and head checks of
  mcp.R35 and mcp.R47) for a turn that has not ended and has no cancel
  asked, while followUps are held for its attempt that no refused report
  showed, is not recorded. The host takes the next batch: the oldest such
  texts whose JSON encodings together fit 1 MiB (one text goes alone even
  when larger; MaxFollowUpText keeps it far below acp.MaxFrame). It
  journals `followup_shown` with that batch's message ids only, then
  refuses with `CodeFollowUp` and the text "Not recorded: a message waits
  for this task. Read it, handle it, then call task_done again." (or "N
  messages ... wait"; with "M more wait: the next
  call shows them." when some stay held), followed by each text in the
  order held; each text names its writer (the originator, a sibling
  executor or Cuejack, messages.R22). The refused report's spool files
  go (files.R7); the next call stores its files again. A text not in the batch stays held and unshown, so the next
  report is refused with the next batch. Each followUp is shown once: the
  report after the last batch is recorded, so an executor that ignores the
  messages cannot loop. A late report and a report after a cancel are
  recorded as before (the cancel keeps its priority, task.R36). A
  restarted host knows from the journal what it held and showed. Tests:
  `TestFollowUpShownInPlaceOfTheReport`, `TestFollowUpYieldsToCancel`,
  `TestFollowUpsShownInBatchesThatFit`,
  `TestFollowUpBatchesSurviveARestart`, `TestCrashAtEachJournalStep`,
  `TestFollowUpsShownInBatches`, `TestSiblingSendHeldBeforeTheReport`,
  `TestHeldFollowUpWithFiles`.

## Code map

- `internal/host/followup.go`: `followUp` (host.R50), `showFollowUpsLocked`
  (host.R51); the records and replay are in `state.go`.
