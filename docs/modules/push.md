# Push: tell the owner's phone what waits

## Purpose

The Mac tells the owner's paired phones, through Apple's push service
(APNs), that something waits for the owner and that no agent can settle
it, and that a session answered the owner's own message. Each Mac sends only
its own items, directly to Apple; the relay sends nothing (relay.R37).

A push is a hint, never the record: the ledger and the channel stay the
truth. The worker reads the owner status and writes only its own rows
and the tokens that Apple ended. Structure decides what is sent: no
agent has a tool that notifies the owner.

This page is the Mac side: selection, key, sender, payload, worker,
health. The ledger part is task-push.md, the channel calls rc-devices.md
(rc.R239-R242), the commands cli.md (cli.R92, R93), the app
rc-push.md (rc.R269-R285). What the Mac answers a device's push calls
(push.R21, R22) is push-calls.md; the limit reached push is
push-limits.md (push.R31-R33); two Macs that see one refusal send two
pushes (no shared collapse id, see there). The Live Activity
(push.R13-R17, R23, R24) is push-activity.md.

The key, the secrets, the sender and the health (push.R6-R8, R12) are
push-apns.md.

## Rules

- push.R1: The selection is one function, `attention.Needs(status)`, for
  the menu bar (menubar.R137), the pushes and the phone's Need you and
  badge (the view's `needs`, rc.R382). It lists, from the owner
  status: an approval that no live agent can answer once (the decision log,
  2026-12-12): one no agent can decide (`ownerOnly`, the ledger's fact
  that also makes task.R148's owner wait: escalated, or without both an
  `allow_once` and a `reject_once` option), or one its agent cannot
  answer now (`agentAnswers` false). `agentAnswers` holds only while all
  three hold: the originator is live (a loaded session row of that role
  has a trusted working, idle or waiting-on-user observation, read before
  an open prompt shows the row waiting on its user; a gone, stopped,
  unverifiable or dormant session, a connected agent, a machine's link
  handle and a role without a row are not); delivery to it is not held
  (its plugin's delivery off, as a poll decides it); and the
  request has waited less than `service.AgentWindow`, 3 minutes. The
  daemon keeps, in memory and for pending requests only, each window's
  end by the monotonic clock. Each status reading gives an end: the rest
  of the window by the ledger age at the service clock (0 to the whole
  window), from the monotonic now. The earlier of that end and the kept
  one is kept. So a restart starts from the ledger age; a wall clock set
  back cannot extend a window or open one that ended; a clock set
  forward only alerts sooner. Accepted residual: with
  more than one page of pending approvals, a late status read that
  replaces the kept ends with an older page, followed by a wall clock
  set back, can make one approval already shown to the owner quiet
  again until its window ends by the ledger age. An acknowledged notice
  or a turn that ended without an answer does not settle the request; the
  window's end changes the status, so a long poll on an unchanged ledger
  returns it. A persistent choice (such as `allow_always`) beside both
  one-time choices is the live agent's to
  leave to the owner, and escalation is how it does so; a question in URL
  mode or one that was escalated (an agent answers neither); a task whose
  turn has no known end (service.R137; after a report it is a need that no
  push tells, `Need.Alerts`); an open prompt of a session the user
  started (service.R68); a connection request that waits. Nothing else is
  a need: a result, a turn without a report, a failed task, a held
  message, a turn end, a new device and usage belong to the agent that
  delegated or sent, or to the menu bar alone. Tests: `TestNeedsSelection`,
  `TestEachPushRowGoesOncePerDevice`,
  `TestStatusApprovalOwnerOnlyAndAgentAnswers`, `TestApprovalAgentWindowEnds`,
  `TestApprovalHeldDeliveryIsNoAgent`,
  `TestApprovalReleasedSessionWithPromptIsNoAgent`,
  `TestApprovalWindowStaysEndedAfterClockBack`,
  `TestApprovalPushStaysAfterClockBack`.
- push.R2: The worker (`push.Worker`, a daemon loop) is triggered by the
  status, not by write paths: it long-polls the owner status
  (`Since`, `Wait`) and runs one step at each answer. A step selects what
  waits, records rows (R3) and sends at most one row that is due (R19).
  Without a usable key or without a device that takes pushes it reads no
  status and looks again every 30 s; a registration and a key import
  wake it at once, also out of a long poll. A device takes pushes while
  it has a token and is not revoked, deleted or unused for 30 days.
  Tests: `TestLoopIdlesUntilAKeyAndADevice`,
  `TestEachPushRowGoesOncePerDevice`.
- push.R3: One durable row per device and item (`pushes`, task.R187).
  The item key is the item's own identity: `approval:<id>`,
  `question:<id>`, `resolve:<task id>`, `prompt:<handle>:<digest>` (R18),
  `connection:<code>`, `reply:<input id>`. While its row is kept, a
  second read, a daemon restart and a new token of the same device never
  queue an item again, and a row recorded as `sent` is never selected
  again. A row `settled` without a send (its item stopped waiting before
  a try took it, such as an approval a live agent could answer again) is
  queued again when its item waits again: a stop of the wait is not
  settlement of the item. A restart is no baseline: an item that waits and has no row
  gets its push. This is not exactly-once delivery. The row is the
  Mac's record, not Apple's: a try whose answer did not reach the row
  (no answer, a stop or a crash after Apple's 200 and before the write)
  is tried again, so Apple can take one item twice; the collapse id (R5)
  makes the second replace the first on the phone. Rows are kept 30
  days (R10): an item that still waits after its row was deleted is
  queued again by a restarted worker. Tests:
  `TestRestartNeitherRepeatsNorBaselines`,
  `TestEachPushRowGoesOncePerDevice`, `TestSuppressedApprovalIsQueuedAgain`.
- push.R4: "Replied" (kind `reply`) is an approximation, not a receipt.
  It goes for an owner input from a paired device when the input is
  `delivered`, was recorded after its device's token was registered and
  within 24 h, and its session's status node is `idle` with a last turn
  start or end (`lastActive`, whole seconds) after the input's delivered
  time. It goes once, without grace, only to the device that sent the
  input. Its error bounds: (1) early or false: the status does not say
  which turn took an input, so any turn that ends after the delivery
  qualifies, also one that did not take the input; the real answer can
  come any time later, or never. (2) missed: a turn that ends in the
  same whole second as the delivery; a session that is not seen idle
  within 24 h of the input's record, or not in the status; an input
  beyond the newest 256 that still have no ended push (an input whose
  push ended holds no place; the worker logs a cut); a token that was
  replaced or ended. (3) no time bound relates the push to the real answer. The app
  must show it as "the session is idle again", and the conversation as
  the truth. Exactness needs typed evidence of the turn that took the
  input, which no harness gives today. Tests:
  `TestReplyToTheSendingDevice`, `TestReplyInputs`,
  `TestReplyInputsKeepTheNewest` (task-push.md).
- push.R5: The payload (`Alert.Encode`). Title: a name by R18; for a
  connection the client's name. Body: a fixed state word and the
  machine's display name: "Approval waits", "Question waits", "Task
  uncertain", "Permission waits", "Prompt waits", "Wants to connect",
  "Replied", "N more wait". No text of the item is in a payload
  (command, question, prompt title or options, brief, report, reply,
  path), and no badge: each Mac knows only its own count. `aps` has
  `sound: default`, `thread-id` `m:<machine id>/a:<handle>` and
  `interruption-level` `time-sensitive` for a need, `active` for a reply
  and a summary. `cj` has `v` 1, `machine` (this Mac's ledger
  machine id, R21), `kind`, `id` and `handle`; the app ignores a `v` it does not
  know. Headers: push type `alert`, priority 10, collapse id the item
  key (a digest of one over 64 bytes), expiration 24 h. The payload is
  measured as sent, at most 4096 bytes. Tests: `TestPayloadText`,
  `TestPushTitles`.
- push.R18: What leaves the machine is decided by provenance, carried as
  typed data, and denied by default (`sentName`, `wireID`). A name: an
  `owner` or `user` name goes; a `task` name goes only when the ledger
  recorded it as the title the task's originator gave (`taskTitled`,
  task.R185), after the nickname; a task name taken from the brief's
  first line is the brief's text and never goes: the next name in the
  roster's order is used, the harness's `auto` title, else the
  nickname; an `auto` name goes; a `preview` name (prompt text), no name
  and any other source give the nickname; never the handle. A name
  shared by another agent of the snapshot that has not ended gets its
  handle's short id ("General · 000013"). An id: one the daemon made
  (approval, question, task and input ids, a connection code, a summary's
  hour) goes as it is; a prompt's id comes from its session's harness or
  hook, so only its digest goes and is kept in the row key: the first 32
  hex characters of its SHA-256 (`cj.id`, with `cj.handle` its session).
  A handle goes only in the form the daemon makes. The client name of a
  connection and the machine's display name go as one cleaned line; both
  are the owner's or the client's own text, not an agent's. Tests:
  `TestPayloadText`, `TestPushTitles`,
  `TestStatusNodeCarriesTheTaskNameProvenance`,
  `TestTaskNameProvenance`, `PushTests.whatStillWaits` (task-push.md).
- push.R9: Grace. A need becomes a row only after it has waited 20 s
  (from its own time in the status, else from when the worker first saw
  it) and still waits: one that an agent or the owner at the Mac settles
  sooner sends nothing. The worker wakes when the next grace ends. Test:
  `TestGrace`.
- push.R10: The hourly budget of a device is 30 alerts that Apple took
  in the last hour, counted at each send from the durable rows by the
  time of Apple's answer (R20), so it holds across retries and restarts.
  The due rows go by their items' wait, the longest first: the wait's
  start is data on the row (`since`), never an id's or a write's order,
  and rows of one wait go by item, then device. A row that is due over
  the budget is recorded as `dropped`, so the newest waits are the ones
  dropped, with one summary row for that clock hour ("N more wait"); a
  summary uses no budget. A try that Apple did not take uses none; R11's
  backoff bounds the tries. Times are the wall clock's: a clock set back
  keeps rows in the window longer, one set forward ages them. Rows older
  than 30 days are deleted once a day. Tests: `TestHourlyBudget`,
  `TestHourlyBudgetCountsSends`, `TestOutcomeTimeIsTheAnswersTime`;
  the order and the deletion: `TestDuePushesGoByWait`, `TestPushRows`
  (task-push.md).
- push.R11: A queued row is tried again after 1 s, doubled, at most
  5 min, until it is sent, its item no longer waits (`settled`, nothing
  sent) or an hour passed (`expired`). Apple's last status and reason
  code are on the row. An ended token (R8) makes the row `failed` and
  deletes that token, only while the device still has it (task.R186);
  the app registers again at its next start. A refused key holds every
  send for 5 min and loses no row; a new import ends the hold. Tests:
  `TestRetryExpireAndSettle`, `TestEndedTokenIsDeleted`,
  `TestRefusedKeyHoldsTheRows`, `TestOutcomeTimeIsTheAnswersTime`,
  `PushRegistrationTests.oncePerStreamStart`.
- push.R19: Each send is decided on current state, as far as a read
  can give it. A step sends one row, so the status behind "still waits"
  was read for that send (a due row makes the next read not wait). Right
  before the request the worker reads the row and its device's
  registration again in one ledger read (`DuePush`): a device revoked,
  purged, unregistered or unused, a replaced token and a row that left
  `queued` are seen, and the request uses the token of that read. What
  stays, with no bound on its length: an item that is settled after the
  status was observed is still sent. That interval is the status build
  and all the step does after it: the reads of the machine, the devices
  and the owner inputs, the row writes (many at a first pass), the due
  and budget reads, then the last read and the request's start. Only
  the device and the row are read again; the status is not, and a
  snapshot cannot be one transaction with Apple. A request that has
  started is not recalled. A row of a device that takes no pushes is not
  sent; it is settled when a send decision reaches it. Tests:
  `TestNextSendSeesTheDeviceAsItIsNow`,
  `TestNextSendSeesTheStatusAsItIsNow`, `TestPushRows`,
  `TestActivitySendSeesTheActivityAsItIsNow` (task-push.md).
- push.R20: A time is read when its decision is made, never before a
  ledger read, a status read or a request and used after it
  (`Worker.clock`). The time of an outcome is read after Apple's answer:
  it is the row's sent time, the start of a retry's wait and of a
  refused key's hold, and the health's times. The grace, the row's
  lifetime, the budget window and the device's idle bound each read the
  clock at their own check. Tests: `TestOutcomeTimeIsTheAnswersTime`,
  `TestActivitySendDecidesAtItsOwnTime`.

## Code map

- `internal/attention/attention.go`: `Needs` (R1).
- `internal/push/key.go`: `ParseKey`, `ImportKey`, `LoadKey`, `Key`.
- `internal/push/sender.go`: `Sender`, `Request`, `Result`, `classify`.
- `internal/push/payload.go`: `Alert`, `sentName`, `wireID`,
  `agentNames`, `Encode`.
- `internal/push/worker.go`: `Worker` (`Run`, `step`, `send`, `replied`).
- `internal/redact/secret.go`: `Secret` (R7).
- `internal/service/push.go`: `RegisterPush`, `UnregisterPush`,
  `PushState`, `ReloadPush`, `PushHealth`, `PushMachine`.
- `internal/local/loops.go` starts the worker; `internal/local/api.go`
  serves `POST /v1/push/reload` on the owner socket.
- Tests use a generated P-256 key and a fake APNs HTTP/2 server
  (`internal/push/apns_test.go`); no test calls Apple.
