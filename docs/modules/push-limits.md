# Push: limit reached

## Purpose

The one push of the limit cards (the decision log, 2026-11-14, "Limit cards
on the phone"): when the provider refused a turn (an active usage limit,
limits.R1-R3), the owner's phones hear it once, because no agent can
tell the owner: the orchestrator is stopped too. The 90 % and 100 %
readings stay on the Mac (ios-push plan). Part of the push module
(push.md): the same worker, rows, grace, budget and sender.

## Rules

- push.R31: The item. The worker's source is the owner status it reads
  (push.R2): each limit of `Status.limits` with kind `usage` and state
  `active` is an item, `limit:<digest>`, where the digest is the first 32
  hex characters of the SHA-256 of provider, account and reset time. So
  there is one item per provider, account and reset time: a limit of
  another model with the same reset is the same item. It waits since the
  limit was seen, has the need's grace of 20 s (push.R9) and goes to
  every device that takes pushes, through the rows of push.R3: a row
  that was sent is never sent again, also when the limit clears and the
  provider refuses again with the same reset; a new reset time is a new
  item. A limit that clears within its grace, or before its row is sent,
  sends nothing (`settled`). A rate or capacity limit and one that may
  be lifted send nothing. Each Mac sends only its own rows: two Macs
  that both saw a refusal of one account send one push each. A collapse
  id of provider and reset time was considered (2026-11-14) and
  not built: Apple's coalescing of two sends was not checked and gives
  no one-alert guarantee, and it would also merge two accounts of a
  provider with the same reset. Test:
  `TestLimitReachedPush`.
- push.R32: The payload. Title: the provider's key with its first letter
  in upper case ("Claude"). Body: "Limit reached", then " · resets 16:50"
  (a reset within a day) or " · resets Tue 09:00", in the Mac's local
  zone, then the machine's name (push.R5); with no reset time
  "Limit reached · reset time unknown · seen 15:30" (push.R42). No model, account, window name or text of the
  harness's error. `interruption-level` is `active`, never
  time-sensitive; the collapse id is the item key; cj has `kind`
  `limit`, `id` the digest and no handle. Tests: `TestLimitReachedPush`,
  `TestLimitAlertWords`.
- push.R42: A limit with no reset time (limits.R9) says when it was
  seen, in the same clock words as a reset: a push sent late (a
  restarted worker, a new device; push.R3) is not a fresh fact
  (limits.R10). Test: `TestLimitAlertWords`.
- push.R33: The route. `cj.open` is `limits`: the app opens its Limits
  page (push.R40). An app that does not know the member ignores it (cj.v
  stays 1). Test: `TestLimitReachedPush`.
- push.R39: The payload fixture that the app's tests read
  (`push-payloads.json`, rc.R284) has the limit push, written by the
  sender. Test: `TestPayloadFixture`.
- push.R40: The app reads the kind `limit` and `cj.open` (a string; any
  other type is not this app's payload). A tap whose `open` is `limits`
  opens Settings › Limits, whichever Mac sent it. Tests:
  `PushTests.limitPayload`, `PushModelTests.tapRoutesEachKindFromAColdStart`.
- push.R41: A limit is no need: it is not in Need you, and no status
  item waits for it (`waits` is nil), so a read never removes its
  notification. Tests: `PushTests.limitPayload`,
  `PushDesk.removesSettledNotifications`.

## Code map

- `internal/push/payload.go`: `KindLimit`, `OpenLimits`, `limitItem`,
  `limitAlert`, `Alert.Open`.
- `internal/push/worker.go`: the limit loop of `step`, beside the needs;
  `Options.Zone` (tests).
