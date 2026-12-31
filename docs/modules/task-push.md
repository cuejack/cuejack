# Task ledger: push registrations and rows

## Purpose

The ledger's part of push notifications (push.md): a paired device's push
token, and one row per device and item that the push worker queued. The
rows record hints. Nothing reads them to decide a task, an approval or an
input. Part of the task module; its purpose, other rules and code map are
in task.md.

## Rules

- task.R185: `devices` has the columns `push_token` (64 to 400
  characters), `push_env` (`production` or `sandbox`) and `push_at`, all
  NULL without a registration. `pushes` has: device id (a reference to
  `devices`), item, kind, state (`queued`, `sent`, `failed`, `expired`,
  `settled`, `dropped`), attempts, Apple's `apns_id` (at most a UUID),
  status and reason, `created_at`, `updated_at`, `next_at` and `since`
  (when the row's item began to wait), with the primary key (device id,
  item). `agents.task_titled` (0 or 1) says whether an executor's task
  name is the title its originator gave. The name and this provenance are
  one write (`TaskNamed`, at the task's start): 1 for a title, 0 for a
  name taken from the brief's first line, also when both have the same
  text. A name set without a task (`SetAgentName`, also with the same text
  as a titled name) is 0. `Agent.TaskTitled` reads it. Tests:
  `TestSchemaConstraints`, `TestTaskNameProvenance`.
- task.R186: A device has at most one registration: a token of 64 to 400
  lower-case hex characters, held as a `redact.Secret` (push.R7), with its
  environment and the time it was first registered. The device's own
  writes are `RegisterPush` and `UnregisterPush`, ordered by their number
  (task.R211). Only a device that is not revoked and not deleted writes
  (`ErrNotFound`). `EndPushToken(device, token)` deletes exactly that
  token because Apple ended it, so an answer about an old token never
  deletes a newer one; it is not a write of the device and keeps the
  device's number. The token goes in the transaction that ends its device:
  `RevokeDevice` clears it, and `PurgeDevices` clears it and deletes the
  device's rows, for a device deleted whole and for a tombstone.
  `PushDevices(at, idle)` lists the devices that take pushes: with a
  token, not revoked, not deleted, used within `idle`; at most 64, the
  most recently used. Test: `TestPushRegistration`.
- task.R211: The ledger orders a device's push writes, so no client has
  to. `devices.push_seq` (0 to 2^53, 0 at first) is its number.
  `RegisterPush(device, token, env, seq)` and `UnregisterPush(device,
  seq)` are each one conditional UPDATE in one transaction: the write is
  applied only when `seq` is greater than the device's number, and then
  the number is `seq`. A write with an older or equal number changes
  nothing. The answer is the registration that holds after the call, with
  its number: the write was applied, or is the recorded one of an exact
  repeat, exactly when that number is its own. So the writes of a device
  end in the same state in every order of arrival. A registration with the
  token and environment the device has keeps its first time. A revoke
  keeps the number; the ledger has no renewal of a pairing: a new pairing
  is a new device at 0. A number outside the range is `ErrInvalid`. Tests:
  `TestPushWritesGoByNumber`, `TestPushWriteRepeatAndBounds`,
  `TestPushSeqAcrossRevokeAndNewPairing`, `TestSchemaConstraints`.
- task.R187: `QueuePush(device, item, kind, since, at)` records an item
  for a device once: a row that exists is returned as it is, except a
  `settled` one, which is queued again as a new row is (push.R3). A new row is `queued` at `at` and keeps `since`, the time its item
  began to wait, as its place in the order of sends. A device without a
  token queues nothing. Tests: `TestPushRows`, `TestDuePushesGoByWait`.
- task.R188: `MovePush(row, at)` records one decision or try (state,
  attempts, Apple's id, status and reason, the next try's time, and
  `at` as the time the row reached its state) on a `queued` row only: a
  row recorded as sent is never selected again, and a result never
  replaces a final state. `DuePushes` lists the queued rows whose next
  try is due by `since`, the longest wait first, then item, then device,
  at most 64; no id or write order decides. `DuePush(device, item, at,
  idle)` reads one queued row with its device's registration as both
  are now, in one read, only while the device takes pushes (push.R19).
  `SentPushes(device, except, since)` counts the rows Apple took at or
  after `since` without one kind, and `DroppedPushes` the rows dropped
  since: the hourly budget and its summary (push.R10).
  `PurgePushes(cutoff)` deletes the rows created before the cutoff.
  `ReplyInputs(since, itemPrefix)` lists the owner inputs a reply push
  can still answer (push.R4): delivered, recorded at or after `since`
  and after their device's token was registered, from a device that has
  a token now, and without an ended row of that device and item. At
  most 256, the newest, returned oldest first, with `cut` when older
  ones were left out. Tests: `TestPushRows`, `TestReplyInputs`,
  `TestReplyInputsKeepTheNewest`, `TestDuePushesGoByWait`.

## Rules: the Live Activity

- task.R214: A Live Activity has four columns in `devices`, all NULL without
  one: `activity_token` (64 to 400 characters), `activity_env`,
  `activity_id` (1 to 64 characters) and `activity_at`. No new number:
  `push_seq` orders these writes too. Test: `TestSchemaConstraints`.
- task.R215: A device has at most one activity. Its writes are each one
  conditional UPDATE under task.R211's rule and on the same number:
  applied only when `seq` is greater than the device's number.
  `RegisterActivity(device, activity, token, env, seq)`: the same
  activity keeps its start time (a new token does not start its time
  again); another activity replaces it and starts at the write.
  `EndActivity(device, activity, seq)`: an applied write takes the
  number, and it removes the four columns only when the device's
  activity is the named one. The answer is what holds after the call.
  An activity id is 1 to 64 letters, digits and hyphens. Only a device
  that is not revoked and not deleted writes. Tests:
  `TestActivityWritesGoByNumber`, `TestActivityEndNamesItsActivity`.
- task.R216: `EndActivityToken(device, token)` removes exactly that
  token and its environment, because this Mac ended the activity or
  Apple ended the token; the activity's id and start stay, and the
  device's number stays. `ActivityOf` reads a device's activity;
  `ActivityDevices(at, idle)` lists the devices whose activity takes
  updates: with a token, not revoked, not deleted, used within `idle`;
  at most 64, the most recently used. `RevokeDevice` and `PurgeDevices`
  clear the four columns in the statements that clear the push token.
  Tests: `TestActivityTokenEndAndDeviceEnd`,
  `TestActivityFinishWaitsForTheLedger`.
- task.R217: A device's push state is one record: `PushDevice` holds
  the registration, the number and `Activity`, all from one read of the
  row. The four writes (`RegisterPush`, `UnregisterPush`,
  `RegisterActivity`, `EndActivity`) return the record that their own
  transaction read after the write, and `PushOf` reads it in one
  statement. So an answer is a state that the ledger held: no answer
  joins two reads, and a write of the device that lands between a
  write and its answer is not in that answer (push.R22). Test:
  `TestPushAnswerIsOneLedgerState` (service).

## Code map

- `internal/task/pushes.go`: `PushToken`, `RegisterPush`,
  `UnregisterPush`, `PushOf`, `PushDevices`, `QueuePush`, `DuePushes`,
  `DuePush`, `NextPush`, `MovePush`, `SentPushes`, `DroppedPushes`,
  `PurgePushes`, `ReplyInputs`.
- `internal/task/push_activity.go`: `ActivityID`, `RegisterActivity`,
  `EndActivity`, `EndActivityToken`, `ActivityOf`, `ActivityDevices`.
- `internal/task/agents.go`, `sessions.go` (task.md): `TaskNamed`, the
  write of `task_titled`.
- `internal/task/devices.go` (rc-devices.md): `RevokeDevice` and
  `PurgeDevices` end a device's registration and rows.
