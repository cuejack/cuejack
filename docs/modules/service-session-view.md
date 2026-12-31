# Service: the session view

## Purpose

One owner read for a tool outside Cuejack that shows, per agent
conversation, what Cuejack runs for it and which notices it was given. The
tool knows a conversation only by its harness's own session id. Part of the
service module; its purpose, other rules and code map are in service.md.

## Rules

- service.R218: `SessionView` (owner only, `GET /v1/sessions/view`,
  `cuejack session view`) takes up to 100 harness session ids (`session`,
  repeated; each 1 to 256 bytes) and answers one entry per id and role, in
  the asked order, a repeated id once (two harnesses with the same id are
  two entries): the id as asked, the harness, the roster kind
  (`session`), handle, shown name, recorded state, `stopped`, the role
  binding when there is one (`bound`, or `retired` with its `successor`,
  the session that continued it, and `servedBy`, the session bound to
  the role now, whose handle and name the entry shows),
  the `role`, then `tasks` and `notices`. An id the ledger does not know
  is an entry `{"sessionId": ID, "unknown": true}` with empty lists, not
  an error and not an empty answer. Without ids it lists the sessions
  the roster shows and those that have run no turn (roster.R55), read
  together in registration order, and the joined clients, one entry per
  role (the role's newest entry), when the role has an open task or a
  digest with handoff evidence (`Shown`; a failed check keeps the role):
  the 100 most recently registered of them, in registration order; the
  others with something to show are counted in `omitted`. A joined
  client has no harness session id, which its kind `joined` says.
  `tasks` are the role's own open tasks (submitted, working,
  input-required), read in the role's scope in one statement
  (`OpenTasksOf`), so no other role's tasks crowd them out, from the task
  view (`wireTask`), oldest first, at most 100 (`tasksOmitted` counts the
  rest, `tasksCut` says a session has some): id, title, executor, state,
  reason, `wait`, `waitFor`, `waiting`, `askedAt`, the plan's current
  step, created time, and for a swarm parent its `swarm` roster (swarm.R25).
  `wait` is whom the task waits for: `owner`, `caller` or `unknown`, as a
  member's; absent for no one. It is the page's one selection
  (service.R137, swarm.R27: `requestWaits`, `asWaits`, `taskWait`), so an
  approval that only the caller's liveness could decide is `unknown`, never
  `caller`: the read observes no session. A swarm parent has none for its
  members' requests: the roster has them. `waitFor` is the kind of the
  request that `wait` is by (`TaskWait.Reason`: `approval`, `question` or
  `owner-resolution`), as a member's `reason` is; present exactly with
  `wait`. The task's own `reason` is the state's: with several open requests
  it says approval before question, and `wait` the owner's before the
  caller's, so it can name another request than `waitFor`. A task
  that reported is not open, so a turn whose end is not known is not here
  after its report.
  The ledger keeps no time at which a task's state began, so the entry
  has none. `notices` are the notices handed to the role (task.R244), as
  items of the digest read (service.R215, `digestItems`: evidence, notice,
  task, harness, finalizer, how the `request` stands now (service.R232),
  cut) with their digest's id, phase, `handoff`, `handedAt` and
  created time, newest first, at most 20. Only a digest with handoff
  evidence is a notice: `handoff` is `delivered` (the session's receipt
  confirmed a push), `handed` (a pull read got it, `handedAt`) or `sent`
  (the push transport answered the send without an error; no receipt
  yet). A send intent with none of them (withdrawn, released, or whose
  send outcome is unknown) is not shown and takes no place.
  `noticesOmitted` counts older ones, a lower bound when
  `noticesOmittedAtLeast`; `noticesDeleted` counts members that every
  digest the read examined lost with their table (task.R241), and keeps
  the session in a listing; `noticesUnreadable` says the role's digests
  could not be read. `notCovered` names tasks on
  paired machines: they are on that machine's ledger. The agent socket
  is `permission_denied`; the read writes nothing. There is no change
  cursor: the ledger has no sequence that orders every change the view
  shows (a task's state, its plan step, a digest's phase), so a caller
  reads again. Tests: `TestSessionViewByHarnessSessionID`,
  `TestSessionViewUnknownAndListing`,
  `TestSessionViewTasksInTheirScope`, `TestSessionViewTaskWaits`,
  `TestHandoffBusyWithAnUnknownDelivery` (a peer task's unknown delivery),
  `TestSessionViewPushHandoffs`, `TestSessionViewNoticeRequests`,
  `TestSessionViewAfterNoticesRead` (through a push transport:
  delivered, sent without a receipt, a withdrawn intent),
  `TestSessionViewArguments`, `TestSessionViewBySocket`,
  `TestSessionViewServedByTheChainEnd` (a chain A → B → C: `successor` and
  `servedBy`).
- service.R219: The answer, as the route writes it (`EncodeJSON`, with its
  final newline), is at most 512 KiB. Each notice item is cut as on the
  digest read (service.R216). When the answer is larger, the oldest
  notice of the session that shows the most goes first, counted in its
  `noticesOmitted`; with no notice left, the first sessions go (the oldest
  registered in a listing), counted in `omitted`. `rosterCut` says the
  roster read (listed and untried sessions together, task.MaxRoster) cut
  older sessions. Each role is read on its own (`OpenTasksOf`,
  `RoleNoticesOf`), so the ledger connection is free between roles, and
  every statement seeks an index (task.R243). The waits of a role's tasks
  and their swarms' members come from three statements by task id for any
  number of them (`MemberRequestsOf`, at most 1,024 requests; at that
  limit no wait is `caller` but `unknown`, as a request that was not read may
  be the owner's; an `owner` one stays), and the settings are read once, only
  for an approval that needs them. The requests of a role's notices come
  from one statement for each kind, approvals and questions, and none when
  no notice is about one. So a poll costs what its
  sessions have, not what the ledger kept. The whole read has a server
  budget of 3 s (`SessionViewBudget`), a deadline on the service's
  monotonic clock that the ledger reads get as their context and that is
  checked after them, at each pass of fitting the answer and before a
  success: at its end the answer is `unavailable` "ask for fewer
  sessions", never a partial or late answer. The deadline and the context
  come from one clock (`budget`): a test's clock has no timer, so service
  tests run on a clock that does not move and only the budget tests, which
  move it, see the budget end. Each item takes the digest read's one
  classification path (service.R217): a notice whose task is gone is
  `gone`, one whose read fails `unreadable`, and neither loses another
  item. Tests: `TestSessionViewBounds`, `TestSessionViewItemEvidence`,
  `TestSessionViewKeepsDeletedEvidence`, `TestSessionViewArguments` (an
  expired parent), `TestSessionViewBudgetCoversTheFitting` (the server's
  own budget, a parent without a deadline),
  `TestSessionViewReadsUseIndexes`, `TestMemberRequestsReadUsesIndexes`,
  `TestSessionViewWaitsOfACutRead`.
- service.R220: Which stored value is the harness session id. A session's
  roster entry has its native key: the Claude Code session id that the
  Mod's waiter registers, a Codex thread id; its role is
  `<harness>:<native key>` (roster.R1). A verified continuation (task.R136)
  binds a new session id to the old role: asking the new id finds the
  role through its binding (`bound`), asking the old one shows `retired`
  and its `successor`; both show the role's tasks and notices, and a
  listing shows the role once, under the id that serves it now
  (`NativeOf`). `/clear` and a fork make a new session id with a new
  entry and role, which inherits nothing (roster.R1): the read then shows
  two sessions, the old one with what it originated. A resume keeps the
  id and the entry. An executor is not asked by a harness session id: its
  roster key is its context id, and its own harness session never joins
  the roster (roster.R2), so its id is `unknown`. Tests:
  `TestSessionsByNative`, `TestSessionViewByHarnessSessionID`,
  `TestSessionViewUnknownAndListing`.

- service.R221: Each open task (`tasks[].settings`) and each notice's
  task (`notices[].task.settings`, also on the digest read) carries what
  an attempt runs with: the task's current attempt, for a notice the
  notice's own attempt. `basis` is `effective` when that attempt's
  session reported its settings in effect at the turn (the attempt's
  recorded settings, as the task view's attempt `settings`): `model`,
  `effort` and `modelName`, the display name the harness gave the model;
  `requested` when the task's current attempt reported none yet or the
  task has no attempt: the context's resolved targets (provider defaults, profile,
  call, adjustments; the task view's `options.context.resolved`, else the
  call's `options.requested`); `unreadable` when the read of the
  attempt's settings failed (a value that cannot be decoded included):
  only that object is unknown, the task, its other facts and the
  session's other tasks stay. A past attempt (a notice's attempt that is
  no longer the task's current one) that reported no settings has no
  `settings` object: the ledger keeps no requested targets per attempt,
  and the context's targets now are the current attempt's.
  `provider` and `profile` are the task's. A value the source lacks stays
  absent. Both reuse the task view's
  projection (`wireOptions`, `attemptSettings`); the ledger read is one
  key lookup per shown attempt (task.R246), about 5.5 µs each in the
  normal build. A task without a title shows its brief's first line, as
  the status view does (`Title`), on both the task and the notice's task.
  Tests: `TestSessionViewTaskSettings`,
  `TestSessionViewNoticeSettingsAreItsAttempts`,
  `TestSessionViewUntitledTaskShowsItsBriefLine`,
  `TestSessionViewBadSettingsLoseNothingElse`,
  `TestSessionViewOldNoticeSurvivesANewerBadAttempt`,
  `TestSessionViewPastAttemptWithoutSettingsShowsNone`.

- service.R225: The view reads only what it shows of a task
  (task.R251), and shows what the whole task read would: a notice's
  item reads its task's row and context facts (`NoticeTask`), the
  settings of the notice's attempt and, only for a result or update
  notice, that attempt's result (`AttemptResult`), never every
  attempt's result; an open task reads its row, context facts, wait and
  oldest ask. The digest read (service.R215) shares `digestTasks`. A
  failed result read makes the task's items `unreadable`, as a failed
  task read does; an attempt without a result shows no report. On a
  temporary daemon with a synthetic ledger (one session with 5 open
  tasks and 20 handed result notices of 33, two asked ids, 3,037 roster
  entries, no planner statistics), the daemon's CPU per `session view`
  call, measured from its process time over 20 s of back-to-back calls
  (2026-11-28): 11.5 to 11.8 ms before, 5.9 to 6.1 ms after; an unknown
  id alone costs 0.3 ms. Test: `TestSessionViewReadsOnlyWhatItShows`
  (each item and open task equal to the whole read's).

- service.R224: Each notice carries `acknowledgedAt`, the time
  (RFC 3339, UTC) the ledger recorded the notice acknowledged: the
  notice's own `acked_at`, read with the notice in the same statement and
  snapshot (`RoleNoticesOf`), so it adds no statement and no index. It
  is absent when the ledger has no acknowledgement, and also when the
  notice row could not be read (the item has only the notice id): then
  it is unknown, not "not acknowledged". It belongs to the notice, not to
  the digest: a notice that two digests carried shows the same time in
  both. It is set once and never cleared, never by the owner, and only
  on the notice's role's side, by any session that serves the role (a
  bound successor too): an explicit ack (`ack`, the notices read's own
  acknowledgement), a confirmed push receipt of any digest that carried
  it (`DeliverDigest`), or an accepted report: a read that delivers
  settles the result and update notices whose result the role accepted
  (`settleAccepted`), at the time of that read, so the session may never
  have shown such a notice. A notice exported to a paired machine is
  acknowledged when that machine commits it (`AckExports`). A claim moves only unacknowledged notices to
  the claiming role, so an item in an earlier role's digest can show the
  acknowledgement of the role that claimed its task. It says the role
  confirmed or settled the notice, not that a person read it. Test:
  `TestSessionViewNoticeAcknowledgedAt`.

## Known costs

- What a call still costs grows with what it shows: about 20 statements
  for the notices (each read alone, task.R239) and 4 per notice task.
  The daemon's profile then shows statement preparation (about 12 %)
  and Go scheduler wake-ups (about 40 %) beside the view's own code.
  With planner statistics (`ANALYZE`, which Cuejack never runs) the
  notice statement is prepared again at each member and a call costs
  about twice as much.

- A notice's task read grows with the tasks of that task's own context
  (the first task by sequence from `tasks_context`, store.go): 60 notice
  tasks of one context took 49 to 50 ms at 61 tasks in it, 59 ms at 561
  and 125 to 127 ms at 5001 (after ANALYZE). It is inside
  the budget and older than this view.

## Code map

`internal/service/sessionview.go`; the ledger reads are task.R243-R244
(`internal/task/role_digests.go`).
