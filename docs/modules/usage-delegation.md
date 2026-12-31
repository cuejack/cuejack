# Usage: the delegated work

## Purpose

How much Cuejack delegated, for the "Agents" page and its entry card (the owner, 2026-11-14; the unit is the task). The
owner's usage read
(usage-reads.md, usage-machines.md) gives it beside the tokens, from the same
snapshot of each machine, and the shaped view (usage-view.md) gives it as the
member `delegation`. The unit is the task: one brief with its own outcome.
Part of the usage module (usage.md). The view's member (usage.R52, R54, R56,
R57) is in usage-delegation-view.md. The ledger read is task.R205-R207
(task-usage.md); the query and the federation route are service.R191-R192
(service-usage-delegation.md); the phone's frame is rc.R286
(rc-usage-route.md).

## Rules

- usage.R49: The read. `delegation: true` in the owner's read across
  machines (`UsageQuery.Delegation`) gives `delegation` in the answer, from
  the ledger read of the tokens (one read transaction, task.R205) and
  folded a second time. Of the tasks created in the selection's range:
  `tasks`; `outcomes` {succeeded, failed, canceled, open};
  `profiles`, the tasks by `tasks.profile`, the largest first;
  `connected`, the tasks given to a connected session. Of the
  day series' range: `days`, the tasks by the date of `tasks.created_at`
  in the read's zone (the cut of usage.R36), dates with a task only. The
  outcome of a task is its state with its current attempt's result:
  `completed` is succeeded, or failed when that result's outcome is
  failed; `failed` and `rejected` (unused) are failed; `canceled` is
  canceled; `submitted`, `working` and `input-required` are open. Open
  changes later. No count of the tasks that reached the owner exists
  (the owner, 2026-11-15, "Needed you is not shown"; usage.R71 keeps an
  empty member for one release). A delegation to a connected
  session (a context of kind `peer`) has no profile: its group is
  `{key: "", session: true}`; an executor task without a profile is
  `{key: ""}`. Each machine says `tasksSince`, its first task ("" when it
  has none). Test: `TestDelegationOutcomes`, `TestDelegationFold`,
  `TestDelegationQuery`.
- usage.R50: Agents at work, amended 2026-11-14 (the owner's decision). `hours {unit: "second", days, leftOut,
  sessions}`: the hours are the hosted executor sessions, the agents that
  Cuejack runs in the background. For each date of the selection's range
  in the read's zone, 24 values of session-seconds: the time in each
  hour of the zone's clock that an executor session ran an attempt (an
  attempt with an executor session, task.R206). An attempt's time is
  from its creation to its end, or to now while it has none (pending,
  running, cancelling, draining). The times of one session's attempts
  are joined (their union) before they are cut at the clock's hour
  bounds and at the range, so a queued attempt counts once: one session
  gives an hour at most 3600 seconds, and sessions add. `sessions`
  counts the sessions with time in the range. Delegated work on a
  connected session (an attempt delivered to a session that the owner
  runs, from delivery to report) is counted as tasks (usage.R49,
  `connected`) and has no hours: it is in no value and not in
  `leftOut`. A hosted attempt that is uncertain or resolved (its end is
  the time the daemon marked it, not the time the work stopped), an
  ended one without an end, or a time that does not parse is in no
  value, and `leftOut` counts it. A value is null for an hour after the
  time of the read and for the hour that the clock skips; the slot of
  the hour that the clock repeats holds the larger of its two hours (low
  by the smaller one, so still at most 3600 a session). Each part is
  rounded down to whole seconds, so a value is never high. The time
  holds queue and approval waits. No peak exists: hours of machines add,
  a peak does not. Tests: `TestDelegationFold`,
  `TestUsageHoursFoldOverlapPerSession`,
  `TestDelegationRepeatedHourLarger`,
  `TestDelegationConnectedSessionHasNoHours`, `TestViewConnectedNote`.
- usage.R51: Across machines. Each machine reads its own `tasks` table
  only, so a task that A gave to B is in B's answer, and no task is in
  two (as usage.R30). The hours are hosted executor sessions, in
  session-seconds, at most 3600 a session an hour (usage.R50); an
  executor session runs on one machine, so machines add their sessions
  and their values. Delegated work on connected sessions is counted as
  tasks (`connected` adds) and has no hours. The answers merge by
  sums: profiles by key and
  `session`, days by date, hours by date and hour (a null and a number
  give the number), `leftOut` adds. `machines` lists the tasks of each
  machine that answered. A machine without an answer, or of a build
  before this read, adds nothing; its entry has its state (usage.R27,
  "needs a newer Cuejack"), so a figure can be low, never high. A
  machine lists at most 50 profiles, the largest; the others are
  `profilesRest {groups, tasks}`, and the merge keeps 50 the same way
  (`groups` is an upper bound across machines). Test:
  `TestDelegationMachines`, `TestUsageViewRoute`.
- usage.R53: Bounds. A machine's member is at most 50 profiles, 202
  days of the series (service.R191) and 93 rows of 24 hours; with every
  number near its largest (2^53 seconds) the hours of 90 days are about 40 KB; at 30 days with values of 5 digits, about 5.4 KB. The
  view's largest document (usage.R44, with this member at its largest:
  50 profiles and a rest, 17 machine groups, 90 chart days and 90 rows of
  24 hours) is 141,121 bytes (`sessions` is in the machines' answers,
  not in the view). The view at 30 days has 720 hour values
  for all machines together. Test: `TestViewBounds`,
  `TestUsageViewFitsOneMessage`.

- usage.R58: Two readers (2026-11-14; amended
  2026-11-15 and 2026-11-21: no older build is served). Between machines
  the reader is strict (service.R168: an answer with a member it does not
  know, or without a member that its encoder always writes, is refused
  whole, tokens included); a machine of another build is `not_supported`
  or `unreadable`, never read in part. A member is in an answer only when
  the ask named it. The view's readers are not strict, so an older phone build
  reads a newer Mac's view: a reader ignores a member it does not know and
  never refuses the view for it; and a screen draws every sentence of `notes`
  and of `hours.notes` where the sender put it, and classifies none. Tests:
  `TestDelegationMalformedWhole`, `TestUsageViewRoute`, `TestWebTokens`,
  `UsageViewTests.viewOfALaterBuild`, `UsageModelTests.delegatedNotes`.
- usage.R71: No owner count (the owner, 2026-11-15, "Needed you is not
  shown"; it retires usage.R55). No read counts the tasks that reached
  the owner, and no screen shows it. Neither the delegated work between
  machines nor the view has `neededOwner`, `todayNeededOwner` or a day's
  `neededOwner`; such a member between machines is one this build does
  not know and is refused whole (service.R168), and the federation route
  refuses `dayOwners` like any unknown parameter (federation.R84). Tests:
  `TestViewHasNoOwnerCount`, `TestDelegationMalformedWhole`,
  `TestUsageViewRoute`, `UsageViewTests.modelHoldsTheWholeDocument`.

## Example

The member of a Today view over the synthetic set of `usageview/viewtest`
(the chart cut to its last two days):

```json
{"figure": {"tasks": 36, "exact": "36"},
 "today": 36, "todayExact": "36", "spark": [{"date": "2026-11-13", "label": "Fri 13", "tip": "Fri 13 Nov", "tasks": 36, "counted": true}],
 "sparkTop": 120,
 "days": [{"date": "2026-11-12", "label": "Thu 12", "tip": "Thu 12 Nov", "tasks": 70},
          {"date": "2026-11-13", "label": "Fri 13", "tip": "Fri 13 Nov", "tasks": 36, "counted": true}],
 "top": 120, "ticks": [{"value": 120, "label": "120"}, {"value": 60, "label": "60"}],
 "outcomes": [{"key": "succeeded", "name": "Succeeded", "tasks": 27, "exact": "27", "percent": "75%", "share": 0.75},
              {"key": "failed", "name": "Failed", "tasks": 3, "exact": "3", "percent": "8.3%", "share": 0.08333},
              {"key": "canceled", "name": "Canceled", "tasks": 2, "exact": "2", "percent": "5.6%", "share": 0.05556},
              {"key": "open", "name": "Open", "tasks": 4, "exact": "4", "percent": "11%", "share": 0.11111}],
 "hours": {"unit": "second", "top": 10800, "leftOut": 0, "now": 12, "notes": [],
           "rows": [{"date": "2026-11-13", "label": "Fri 13", "tip": "Fri 13 Nov",
                     "seconds": [7320, 60, 0, 1620, 0, 0, 0, 0, 0, 1080, 6300, 2280,
                                 null, null, null, null, null, null, null, null, null, null, null, null]}]},
 "profiles": [{"key": "claude-impl", "name": "claude-impl", "tasks": 18, "exact": "18", "share": 0.5},
              {"key": "", "name": "Connected sessions", "session": true, "tasks": 2, "exact": "2", "share": 0.05556}],
 "machines": [{"key": "m_mini", "name": "Mac mini", "tasks": 22, "exact": "22", "share": 0.61111},
              {"key": "m_mbp", "name": "MacBook Pro", "tasks": 14, "exact": "14", "share": 0.38889}],
 "notes": []}
```

## Code map

- `internal/task/usage_delegation.go`: `DelegationSelection`, the tasks'
  and the attempts' reads.
- `internal/service/usage_delegation.go`: `UsageDelegation`, the fold
  (`delegationFold`), `mergeDelegation`, `checkDelegation`,
  `delegationBounds`.
- `internal/usageview/delegation.go`: the view's member.
- `internal/usageview/viewtest`: `Tasks`, the synthetic delegated work.
- Cost (`BenchmarkUsageViewRead`, 2,000 tasks with briefs of 4 KB and
  2,100 attempts with one usage turn each): the read of 30 days 15.5 ms with
  the tokens only, 22.4 ms with the delegated work; Today 5.7 ms and 8.5 ms.
  The owner mark (two lookups a task, 2026-11-14 to 2026-11-15) is gone from
  the read.
