# Push: the Live Activity, the Mac side

## Purpose

One Live Activity on the owner's phone shows the owner's delegated work
that runs now: how many agents work, how many items wait for the owner,
and the newest change. The phone starts the activity and
gives its update token to one Mac. That Mac sends the content for itself
and for the machines it sees. An update is a state, never an alert: the
alerts of push.md stay the one sound for a need, and each Mac still
sends only its own alerts.

This page is the Mac side: token custody, the content, the sends. The
ledger part is task-push.md (task.R214-R216), the phone's side
rc-activity.md, the rest of the module push.md. No push-to-start token
is stored: the app starts every activity (decision 2026-11-14).

## Rules

- push.R13: One activity for each device. The phone gives the Mac the
  activity's update token with `push.activity` (`activity`, the
  activity's identity from iOS; `token`; `environment`; `seq`) and says
  that the activity is over with `push.activityEnd` (`activity`, `seq`);
  the device is the channel key's own (rc.R242). These writes go by the
  device's one number, with the alert token's writes (push.R22,
  task.R211): the greatest number holds, in every order of arrival, and
  there is no second ordering. So a write of one kind that arrives after
  a write of the other kind with a greater number is `superseded`, and
  the phone sends it again with a new number (rc.R274). The answer is
  the push state with `activity` (`active`, `activity`, `startedAt`,
  `until`), `seq` and `outcome`, all from one read of the device's row
  (task.R217): `applied` when the Mac holds the
  write's number and the state it asked for (this activity, token and
  environment; or no token of the named activity). An end names its
  activity: the end of an earlier activity takes the number and leaves
  the current one. The alert token's writes leave the activity as it
  is, and the activity's writes leave the alert token: iOS has one
  switch for each. A device with an activity and no alert token is
  read for too (push.R2). The update token is a secret by type
  (push.R7): no log line, health field or answer has it. Tests:
  `TestChannelActivity`, `TestActivityWritesGoByNumber`,
  `TestActivityEndNamesItsActivity`,
  `TestActivitySendSeesTheActivityAsItIsNow` (task-push.md),
  `TestActivityUpdateRequest`, `TestPushAnswerIsOneLedgerState`,
  `TestActivityCallsAreOwnerOnly`.
- push.R14: The end of an activity has one path. One function decides
  it, from the row, the loop's memory and the clock (`activityFate`),
  and gives a typed reason: quiet (nothing works and no need waits for
  5 minutes, `ActivityIdleEnd`), life (4 hours after this Mac first
  registered the activity, `ActivityLife`), or over (at or past the
  deadline, one hour after the life, or a start that cannot be read).
  Each bound is closed on the side of the end: at the bound the
  activity ends. The deadline reads only the row and the clock: no
  answer of Apple, no held key, no missing sender and no retry time is
  in it. One function sends (`sendActivity`): after its own read of
  the row it asks the same decision again at that moment (push.R20),
  so a plan made before a bound carries nothing across it; quiet and
  life send the `end` event with a dismissal date 15 minutes later
  (quiet with `ended: true` while nothing works; life with the content
  as it is); over sends nothing. An end that was sent and not settled
  stays that end (the loop's memory): work that comes back does not
  turn it into an update; another activity of the device, the deadline
  and a daemon restart drop it. One function finishes
  (`finishActivity`): it removes exactly that token, keeps the
  activity's identity and start (task.R216), so the same activity
  registered again cannot start its 4 hours again, and drops the
  loop's memory with its two alarms. It runs for an end that Apple
  took or refused for good, a token that Apple ended, and over. Its
  ledger write comes first: the memory, the alarms and the health
  count change only after the write succeeded. When the write fails,
  the memory keeps the decision with the token it is for (`finish`),
  the step reports the failure, and the decision function says over
  for that row: each pass tries the write again at its start (after
  the loop's 5 s wait for a failed step) and sends nothing for that
  activity, also when work comes back. The token is the fence: a
  registration that the phone makes meanwhile is not removed. Limit,
  not built for: a daemon restart while a finish waits for the ledger
  loses the decision, and the row still has the token. The new loop
  then updates it as a living activity. A token that Apple ended is
  finished by the first send's answer; otherwise the updates go until
  the row's own bounds, the end at its 4 hours and at the latest the
  deadline one hour later. The window is one failed ledger write
  followed by a restart before the next pass. The
  two alarms (`activityAlarms`) are apart: a send's time, which a held
  key delays, and the next bound of a fate, which nothing delays; the
  loop without a sender wakes for the bound too. The quiet time is the
  loop's memory: a daemon restart starts it again; life and deadline
  are the row's and hold. Tests: `TestActivityEnds`,
  `TestActivityEndBoundaries`, `TestActivitySendDecidesAtItsOwnTime`,
  `TestActivityBoundWakeIgnoresTheKeyHold`,
  `TestActivityStartedEndStaysAnEnd`,
  `TestActivityDeadlineHoldsForEveryOutcome`,
  `TestActivityFinishWaitsForTheLedger`.
- push.R15: The content is one document, `service.ActivityContent`,
  built by one function (`buildActivity`) from the typed status; the
  worker sends it and the app starts with it (push.R23), so no second
  builder exists. `v` 1; `at`; `working`: the agents whose status is
  working (executors and sessions in a turn); `needs`: the count of
  `attention.Needs` (push.R1) after the alerts' grace (push.R9), so a
  need that an agent settles in its first 20 s never shows; `need`: the
  one that waits longest, with the alert's fixed state word, the name
  by push.R18, its time, and the members of an alert's `cj` (machine,
  kind, id, handle) for the tap; `card`: that need's face
  (`attention.Need.Face`: `approval`, `question`, `uncertain`), `back` at a
  quiet end, else absent; `last`: the newest change of a task
  (its executor's name; `started` at the task's creation while it
  works, else `done`, `failed` or `canceled` at its last update);
  `rows`, at most 3: the needs, the longest wait first, then the agents
  that have worked longest (a session has no start time and comes
  last); `notCounted`; `ended`. All machines: the same function reads
  this Mac's status and the view of each paired machine that this Mac
  sees (`Machines[].View`, federation.R22), each with its own names and
  its needs' own times. A machine without a view, or not reachable, is
  named in `notCounted` (at most 4, 32 characters) and adds nothing: a
  count can be low and is never high. A view that its machine cut to a
  byte bound (status.R35) is counted as it came, also low, and a view
  has no connection requests, so one that waits on another machine is
  not counted here (its own Mac sends the alert). A name is
  one line of at most 64 characters. Times are Unix seconds: iOS
  decodes a content state with its default strategies. No text of an
  item, no handle where iOS shows text and no name from a brief is in
  it (push.R5, R18). The payload is measured as it is sent, at most
  4096 bytes; one over the bound goes without its rows, and one still
  over is not sent. Tests: `TestActivityContent`,
  `TestActivityRowsOrder`, `TestActivityPayloadBound`,
  `TestActivityRead`.
- push.R16: The worker plans the activities at each step, from the
  step's snapshot (`planActivities`). An activity gets an update when
  its content differs from the last one Apple took (a digest without
  `at`), at most one in 15 s (`ActivityCoalesce`): changes in between
  go as one, with the newest state. The same content goes again after
  10 minutes (`ActivityRefresh`), so a living Mac's activity does not
  turn stale. Priority 5; priority 10 only for an update whose needs
  count is above the last one Apple took. `Worker.wait` takes the
  nearest of these times, the idle end, the 4 hours and the end of a
  grace on another machine. One send a step (push.R19): when an alert
  row and an activity are both due, the kind that was not sent last
  goes, so an update waits for at most one alert send (10 s) and an
  alert for one update. Updates do not count against the alerts'
  hourly budget and write no `pushes` row. What the loop remembers of
  an activity (digest, time, needs count, idle time, tries) is memory:
  a restart costs at most one extra update. Tests:
  `TestActivityCoalesceRefreshAndPriority`,
  `TestActivitySendSeesTheActivityAsItIsNow`.
- push.R17: The request (`encodeActivity`): push type `liveactivity`,
  topic `<bundle id>.push-type.liveactivity`, no collapse id; `aps` has
  `timestamp`, `event` (`update` or `end`), `content-state`, and
  `stale-date` 15 minutes later for an update (`ActivityStale`; it is
  also the request's expiration) or `dismissal-date` for an end. An
  activity request never has `alert`, `sound`, `badge` or `cj`: one
  fact makes one sound, the alert's. Tests: `TestActivityUpdateRequest`,
  `TestActivityEnds`, `TestActivityFixture`.
- push.R23: `push.state` has, in `activity.content`, the content now,
  built by `Worker.Activity` from a status read for that call: the app
  starts its activity with the Mac's document. A daemon without a push
  worker, and a status that was not read, give none; the rest of the
  state stands. The read keeps no memory of the loop: a need whose
  time the status does not give counts 20 s after that read. Test:
  `TestActivityRead`.
- push.R24: Each send reads the device's activity again right before
  the request (push.R19): a revoked device, an activity that the phone
  ended or replaced and a new token are seen, and the request uses the
  token of that read. A send that can pass later (429, 5xx, no answer)
  is tried again after 1 s, doubled, at most 5 minutes. A token that
  Apple ended (410, or 400 for the token) is removed, and only it
  (task.R216); the alert token stays. A refused key holds activity
  sends with the alerts (push.R11). Every outcome is decided in one
  place for an update and an end alike (`sendActivity`), so no event is
  due again at once. A refusal for good (another 4xx, and a payload
  over the bound, which is refused before any request): an update's
  content is not sent again before the refresh; an end is finished
  (push.R14), because a refused end has no later form that can pass.
  The health has `activities`, the count of activities this Mac
  updates; a finish lowers it at once. Tests:
  `TestActivitySendSeesTheActivityAsItIsNow`,
  `TestActivityRefusedEndIsNotSentAgain`, `TestActivityEndBoundaries`,
  `TestActivityStartedEndStaysAnEnd`.

## Not proved without a real phone

No test calls Apple. Delivery, the system's timing of updates at
priority 5, and the look are for the device acceptance.

## Code map

- `internal/push/activity.go`: `gracedNeeds`, `buildActivity`,
  `activityDigest`, `encodeActivity`.
- `internal/push/activity_worker.go`: `Worker.Activity`,
  `activityFate`, `finishActivity`, `liveActivities`,
  `activityAlarms`, `planActivities`, `sendActivity`, the bounds.
- `internal/push/worker.go`: `step` (one send a step, the two kinds in
  turn), `wait`.
- `internal/service/push_activity.go`: `ActivityContent`,
  `PushActivity`, `RegisterActivity`, `EndActivity`.
- `internal/rc/channel.go`: `push.activity`, `push.activityEnd`.
- Tests: `internal/push/activity_test.go` (the fake APNs server),
  `internal/rc/push_activity_test.go`,
  `internal/service/push_activity_test.go`.
