# Status API: the bounds of a snapshot

## Purpose

What a snapshot does when there is more than it can hold: how it is cut to a
reader's bound, in which order, how it says what it left out, and which tasks
and stopped sessions stay past the ordinary windows. The snapshot itself is in
status.md; the change signal and the cost of a read are in status-reads.md.

## Rules

- status.R42: A task is live when it is submitted, working,
  input-required, or completed with a current report not accepted. A
  stopped session past the 24 hours of R23 stays shown, `stopped` with
  its R23 reason, place and order, for as long as it is the assignee of
  a live task; there is no upper bound. Its row is marked `holding`:
  agent lists and target lookups leave it out, a paired machine's too
  (federation.R25). After its last live task ends,
  R23 applies again. Stopped means end evidence: a session gone, not
  owner-forgotten, with a release time that parses (as for R23; the age
  test does not apply here). The holders come from their own bounded
  ledger read before observation (`StatusStoppedHolders`, at most
  MaxRoster, newest registered first), never from the task window, so a
  holder whose live task is past the window stays shown and the task is
  in the window's cut count. The task window is read after observation,
  as the attention counts are, so one snapshot describes a report once.
  The roster read takes those handles (`task.StatusAgents`) under its
  MaxRoster bound; the agent list is unchanged (roster.R45). The roster
  cut keeps the newest registered entries and does not put holders first
  (a residual; the cut is said in `notCovered`). This rule never shows an
  agent the owner chose to hide: an owner-forgotten session (roster.R17,
  R45), a left handle (roster.R45) or a hidden connected handle
  (roster.R40). An executor needs no such rule: its entry ends only when
  its context closes, and a closed context's tasks are shown only with
  `closed`, which shows its executor too.
  Tests: `TestStatusKeepsStoppedHolderOfLiveTask`,
  `TestStatusKeepsHolderPastTheTaskWindow`,
  `TestStatusReadsTasksAfterObservation`,
  `TestStatusHolderNeedsReleaseEvidence`.
- status.R43: A task in the window whose agent is not shown is left out.
  An ended one (not live, R42) adds no text: the task commands still
  read it. A live one is counted in `notCovered`, "N tasks are not shown
  because their agent is not in this snapshot.", when its agent is
  missing from the roster read or is one the owner chose to hide
  (owner-forgotten, left or hidden): unknown is not rest. The window's
  cut count (R4) still counts every task past the window, ended ones of
  agents not shown too (a residual, as before).
  Test: `TestStatusKeepsStoppedHolderOfLiveTask`.
- status.R35: Every bounded reader answers whatever the number of tasks.
  The federation view and the phone's status event and `status.read`
  fit their tasks in the one fit of their open prompts (`FitStatus`,
  service.R158), measured with the reader's own encoder on the whole
  answer (the phone: its shaped view). Over the bound with no prompt, the
  answer keeps the tasks that fit (status.R36) and counts the others in
  `notShown`, optional and additive: `tasks` by A2A state, and `agents`
  and `workspaces`, the executors and workspaces shown only for cut tasks.
  Shown plus not shown is the snapshot; `attention` and the phone's agent
  count stay the snapshot's, and the phone's cursor is read before the
  cut. Sessions and their workspaces are never cut. The status has no paging:
  the count is the statement. The owner socket (CLI, menu bar) has no byte
  bound: it gives the whole snapshot, whose task window is status.R4's. MCP
  carries no status. A cut list is partial evidence: with `notShown`, a task missing from it may
  still be open. Measured with 500 open tasks, the window's most, and with
  2,000 made only for the fit, each in its own worktree, titles of 160
  four-byte characters: federation 967 KB and
  3.9 MB whole (titles cut to 80), answered in 786 KB with 406 and 402
  tasks shown; the phone in one message, 369 and 363. A residual:
  sessions are never cut, so the roster's 500 (MaxRoster, held rows of
  R42 among them, not added) bound the answer. Measured: 500 stopped sessions
  each in its own repository: federation 581 KB with 255-byte paths; the phone
  676 KB with 100-byte and 851 KB with 150-byte paths, over its 1 MiB near 250
  bytes (300 such: 732 KB), and then the phone's status is unavailable as a
  whole. A held row's `holding` adds 15 bytes in both projections (7,500 for
  500), so near those bounds a snapshot that fit before the marker may not:
  500 held rows with peer tasks at about 250-byte paths (2026-12-12:
  the phone at 253 bytes, federation at 246 with 80-character titles).
  Accepted as contrived. Tests: `TestStatusTasksFitTheFederationView`,
  `TestStatusTasksFitThePhone`.
- status.R36: The order of the cut: tasks that wait for the owner
  (`input-required`, or an owner's wait, service.R137), then the other open ones (not
  ended, or completed and not accepted), then the rest, each newest
  first by `createdAt`; then executors with no task and workspaces with
  no agent, newest workspace first. An executor or a workspace goes with
  the last unit that holds it. The fit keeps the most units that fit
  (a search that measures each try); the open prompts are fitted first,
  on the answer with no task. Test: `TestStatusFitKeepsWhatNeedsTheOwnerFirst`.
- status.R37: A status within the bound is sent byte for byte as before,
  with no `notShown`. Test: `TestStatusFitLeavesASmallStatusAsItIs`.
- status.R47: `complete` (additive) says the snapshot left nothing
  out: no roster cap (R42, the final read's after discovery), no `tasksLeftOut` (R4, R43), no byte-bound
  cut (`FitStatus` clears it wherever it runs). Absent is not complete;
  never read from `notCovered`. Each source carries its own (this Mac,
  each paired Mac's view, the phone's view); a reader that claims a
  change from two snapshots needs it on the later one (menubar.R222,
  rc.R397). Tests: `TestStatusKeepsHolderPastTheTaskWindow`,
  `TestStatusRosterCapCrossedByDiscovery`,
  `TestFederationViewFitsPrompts`, `TestHomePeerCutIsNotComplete`,
  `TestPhoneMotionViews`.

## Code map

- `internal/service/promptfit.go`: the fit of bounded readers.
- `internal/task/status.go`: `StatusStoppedHolders`, the task window.
- `internal/service/status.go`: `complete`, `notCovered`.
