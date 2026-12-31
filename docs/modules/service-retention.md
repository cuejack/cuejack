# Service: activity retention

## Purpose

The daemon's daily run of the activity retention (task.R107, R219), the
line a view shows where it deleted a task's activity, what the owner
sees of the ledger, and the owner's compact. Part of the service module.

## Rules

- service.R80: `RunActivityRetention` calls `DeleteOldActivity` at the
  daemon's start and then every `ActivityRetentionInterval` (24 h) until
  its context ends. Each run reads the setting `activityRetentionDays`
  (settings route, owner only to change; 7 when absent, 0 for no end by age,
  the budget of service.R204 still holding, at most
  `MaxActivityRetentionDays` 3650) and deletes the lines of contexts
  closed before now less that many days. A change of the setting through
  `UpdateSettings`, a committed merge that changes the effective value,
  or Use mine for that key wakes the loop for one run at once, so a shorter period
  deletes now, not at the next daily run. Tests:
  `TestActivityRetentionRunAndViews`,
  `TestActivityRetentionRunsAfterSettingChange`,
  `TestOwnerSettingsAcrossMachines`.
- service.R81: Where the retention deleted lines of a context
  (task.R108), every stream of its activity has one item at the place
  of the cut, before the lines that remain, and a reader that draws
  lines draws it. Its text is the statement: "The activity of this
  closed work was deleted on YYYY-MM-DD." (the UTC day of the last
  deletion), or "Earlier activity of this closed work was deleted on
  YYYY-MM-DD." when lines of the scope remain. A cut by the budget ends
  ": the ledger was over its limit for kept activity." in place of the
  full stop. Its type is `deletedActivity` (`at`, `by`: period or
  budget, `remains`). The forms: a watch line with `deletedActivity`,
  first in a snapshot (on a full page also an entry of kind
  `activity_deleted`); a conversation item of kind `activity_deleted`
  on the page that reaches the oldest kept item; the first line of an
  agent view's journal lines; and the first string of a task read's
  `activity`, with `deletedActivity` on the task, because that form
  has no type of its own. `tailWire` and `withCut` are the one path of
  the tails; `convPage` adds the conversation's item. The cut is part
  of a watch cursor's and a conversation cursor's digest: a read that
  continues from a cursor of before the cut gets a fresh snapshot or
  tail as a new read does, once; a cursor of work never cut stays good.
  A reader draws the item as a line and may style it by its type: it
  is read in full where it shows, it is no counted line, and alone it
  shows without a click. An older reader shows it as a line (a task
  page), as an item of a kind it does not know (a conversation: plain
  text), or not at all (a full watch page: the Mod skips an unknown
  entry kind). The status page's newest line of a task is not a place
  of a cut and has no item. A paired machine's bounded answer that
  drops a task's lines keeps the item (`fitTask`, federation.R12).
  Tests: `TestBoundedTaskAnswerKeepsTheRetentionCut`,
  `TestActivityRetentionRunAndViews`, `TestActivityBudgetRunAndViews`,
  `TestTaskViewSaysASizeCut` (every read form of the service,
  `activityReaders`), `TestWatchCursorStatesARetentionCut`,
  `TestWatchPrinterActivityDeleted`,
  `TestAgentViewShowsTheRetentionCut`,
  `TestTaskToolShowsTheRetentionCut`, `TestPhoneReadsTheRetentionCut`,
  `TestWebKeepActivity`, the Mod's "a snapshot during a continuing read
  draws the retention cut item", `TaskViewTests.missingOptionalFields`,
  `ConversationStateTests.deletedActivityItem`.
- service.R204: One run of the retention (`DeleteOldActivity`) is: the
  period's deletion (service.R80, nothing at 0), then `TrimActivity`,
  which deletes while the kept bytes are over `task.ActivityBudget`
  and sums them in each deletion's transaction (task.R219). The budget is a constant, not a setting. The run returns
  a `RetentionRun`: the lines and bytes each rule deleted, the kept lines
  and bytes after it, and `OverBudget` when only open contexts' lines
  are left over the budget. `RetentionLine` is its line for the daemon's
  log: empty for a run that deleted nothing within the budget. Test:
  `TestActivityBudgetRunAndViews`.
- service.R205: `Runtime` (owner) carries `ledger`: the file's bytes and
  free bytes (`Space`), the period in days, the budget in bytes, the kept
  lines and bytes of this daemon's last finished run with its time
  (zero before the first), `overBudget`, and `lastCut`, the time of the
  last deletion of any context, read from the ledger as a time (omitted
  when none). Test:
  `TestActivityBudgetRunAndViews`.
- service.R82: `Compact` is owner only (PermissionDenied on the agent
  socket) and returns the ledger's size before and after (task.R109).
  Test: `TestCompactIsOwnerOnly`.

## Code map

`internal/service/retention.go`: `RunActivityRetention`,
`DeleteOldActivity`, `RetentionLine`, `ledgerHealth`, `tailWire`,
`withCut`, `activityDeletedLine`, `Compact`, `Settings.ActivityRetention`.
`Task` (tasks.go), `watchSnapshot` (watch.go) and `Agent` (agents.go)
read their tails through `tailWire` or `withCut`; `convPage`
(conversation.go) adds the conversation's item.
