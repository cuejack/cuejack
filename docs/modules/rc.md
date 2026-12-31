# Remote Control: owner web listener and devices

## Purpose

The phone app is not in the beta. The `rc` pages describe the computer's side
and the app to come.

RC1 of Remote Control: from a paired
device (the iOS app) the owner sees what the menu bar shows, reads a task's
report and activity, decides an approval with a one-time option, answers a form
question and cancels a task. The daemon serves the native channel
(rc-channel.md) on its own loopback listener and through the relay; an
ingress (`tailscale serve` first) carries the listener to the owner's
devices. The owner web page and the HTTP API (`/api/*`, its cookie
sessions) retired (decisions "2026-10-27 — Next directions" and "The native RC channel, first answers"). Identity is
the device key that the channel's Noise handshake authenticated, which
the owner bound to a device with a one-time code made on the Mac
(the network path and proxy headers prove nothing). The
owner also sends text to a session the user started, as the user's
input (inputs.md); peer messages are not here. How the app draws an
agent row (nesting, orbit, glow, now line, project context: rc.R64,
R87, R89, R102 to R104, R107, R130) is in rc-rows.md.

See [iOS action and state forms](rc-forms.md) for client presentation and recovery.

## Rules

Rules for devices and pairing (R4, R5, R6) are in rc-devices.md.

- rc.R1: The listener is off by default. It serves only when the owner's
  `ownerWebPort` setting names a port (1024 to 65535; 0 is off; `cuejack
  admin settings --owner-web-port`), read with `ownerWebHosts` when the
  daemon starts (local.R34), at `http://127.0.0.1:<port>/`, which both
  sockets' health names as `ownerWeb`. It never shares a port or handler
  with the remote MCP endpoint. `ownerWebHosts` (`--owner-web-host`,
  repeatable, replacing the list) holds at most 16 lower-case host names,
  each with an optional port: the `Host` values the listener is reached
  by through an HTTPS proxy. Tests: `TestOwnerWebListener`,
  `TestOwnerWebSettings`, `TestNounVerbCommands`.
- rc.R2: The listener serves only the channel paths (rc.R227): the
  native channel (`GET /v1/channel`, rc.R53) and the federation path
  (federation.R73); every other path is 404. Every request is checked first:
  `Host` must be the loopback authority (`127.0.0.1:<port>`,
  `localhost:<port>`, its port kept) or one of `ownerWebHosts`
  (case-insensitive), else 403 (DNS rebinding). An owner host is reached
  through an HTTPS proxy: `name` and `name:443` are one host however the
  owner wrote it, with origin `https://name`; another port must match
  exactly. No CORS header is ever sent. At most 16 calls run at once
  across both routes; one more is 503. An upgrade has its path's budget
  instead (federation.R72). Proxy identity headers
  (`Tailscale-User-*`, `Cf-Access-*`, `X-Forwarded-User`,
  `Authorization`) are never read. Tests: `TestRefusals`,
  `TestConcurrencyBound`, `TestHTTPSProxyHosts`, `TestPairAndRead`.
- rc.R7: The channel calls the daemon only through `rc.Owner` (the
  status read, pairing, the key check, rc.R8's reads and writes, rc.R10's
  input, settings, the relay identity and key requests), with
  the owner role fixed (`rc.OwnerService`), as `mcp.AgentService` fixes
  the agent role. The view is the menu bar's shaping (`ownerview.Shape`):
  repositories with the main checkout first and its worktrees as a tree,
  directory workspaces in the main checkout under main (menubar.R17),
  agents with label, state, activity and tasks, waiting approvals and
  questions, attention counts, the pairing notice, what the snapshot did
  not cover and connected agents; no usage (token usage is its own
  call, rc-usage.md). Every view carries the
  epoch, a random id per daemon start, and is a full snapshot; live
  updates are the status stream (rc.R57). Test: `TestPairAndRead`.

- rc.R8: Writes. A task's read (`task.read`) is its state, cancel request, attempt id,
  generation, report and last 20 activity lines (first a retention
  cut's statement, typed `deletedActivity`, service.R81; no brief, messages or
  transcript). An approval's read is the executor's request and options
  verbatim, with its detail (host.R39). A device decides only with
  `allow_once` or `reject_once`; the others are decided on the Mac, and
  a decide (`approval.decide`) naming another is 403 in the
  decision's transaction (task.R35), even as the repeat of a Mac
  decision. A form question takes content or a decline; a URL question
  is read-only and any answer to it is 403. Each write records the
  device: `device_id` beside `decided_by`, `answered_by` and on the cancel's
  event; the role stays `owner` and the channel's reasons are fixed, so a
  repeat of a lost reply is the same write and returns the record with one
  effect. A different decision or answer, or a request no longer pending,
  is 409; the Mac's writes have no device. The id is the channel key's
  device, set in process, never from a call's field. Tests: `TestDecideFromPage`, `TestAnswerFromPage`,
  `TestPersistentOptionRefusedOnRepeat`, `TestAnswerRepeatAfterClose`,
  `TestDeviceIDIsNotARequestField`, `TestCancelFence`,
  `TestCancelFromPage`, `TestPhoneReadsTheRetentionCut`.
- rc.R9: A cancel (`task.cancel`) names the attempt id and generation the device read and
  acts only while the task is still at both, compared in the cancel's
  transaction before its terminal check: an earlier attempt, or the same
  attempt after owner resolution raised the generation, is 409 ("The task
  moved on.") and changes nothing; a repeat of a cancel that landed
  returns it. The fence is optional on the sockets (`attemptId`, `generation`), so
  other callers are unchanged. Tests: `TestCancelFromPage`,
  `TestCancelFence`.
- rc.R10: Owner input. Only a session the user started (`kind` session)
  takes input; the daemon refuses one to an executor (inputs.R5).
  `agent.input` takes `handle`, `text` and `key` and calls `SendInput`
  with the key's device (inputs.R1); the answer is the input with its
  state (recorded, delivered, refused with the reason, unknown). A client
  makes the key once per message and keeps it until the daemon answers:
  after no reply or a 5xx the same text and key are the same input; a 4xx
  recorded nothing. Repeating the same text and key returns the input with
  its state now and gives nothing again (inputs.R1). A session's open inputs,
  whatever device sent them, are in its conversation and in `agent.inputs` (rc.R221, rc.R233). Tests:
  `TestInputFromPage`, `TestOwnerInputToAPullSession`.

The conversation reads (RC2) are in rc-conversation.md (rc.R12 to
rc.R18); device keys, the pairing text and the Mac's room are in
rc-relay.md (rc.R25, R27, R29 to R32, R44, R418 to R420); pairing with the key and
name and the deletion of unused devices are in rc-devices.md (rc.R46 to
rc.R52); the native channel of both routes and pairing on it are in
rc-channel.md (rc.R54 to rc.R63); the direct route and the listener's
acceptor are in rc-direct.md (rc.R53, rc.R227); the phone's routes are in
rc-routes.md (rc.R228, rc.R229); the status's tables and the
table calls are in rc-tables.md (rc.R90 onward); token usage on the
phone is in rc-usage.md (rc.R250 to rc.R267) and
rc-usage-delegated.md (rc.R288 to rc.R294); the limit cards' call is in
rc-limits.md (rc.R311 to rc.R314).

- rc.R23: The native app's fields. In the status answer's `repositories` tree
  (rc.R7, otherwise the menu
  bar's presentation) these are stable: a repository's `name` and
  `workspaces`; a workspace's `identity`, `label`, `agents` and, when
  set, `branch`; an agent's `handle`, `name`, `kind`, `status`, `label`,
  `displayState`, `tasks` and, when set, `harness`, `profile`, `model`,
  `needsYou`, `dim`, `currentActivity` and `step` (rc.R28); a task's `taskId`, `state`, `title`,
  `updatedAt` and, while it waits, `reason` (the ledger's input-required
  reason: `no-report` gives its task card the stall face, rc.R384; an
  agent needs the owner, on Home as in Need you, only when the view's
  `needs` name its record, rc.R382, rc.R385). A task's `state` here is a display word
  (`display.TaskState`), not the A2A state; the app keys on `reason`.
  Words stay display text. Test: `TestStatusTreeFieldsForApp`.
- rc.R28: The view's `notCovered` is the menu bar's Not checked texts
  (menubar.R30), never the raw list, so a home that leaves no shown
  session unknown is left out; it is an empty list, never null. A
  working agent's `step` (roster.R20) is its row's activity, as in the
  menu bar (menubar.R32). Tests: `TestNotCoveredOnlyWhenItMatters`,
  `TestStatusTreeFieldsForApp`.
- rc.R43: The status answer has `other`, the shared flat Lobby projection
  (menubar.R40), a list, never null; an agent's `other` marks its placement.
  The app merges selected machines' Lobby rows after Workspaces. Test:
  `TestStatusTreeFieldsForApp`.
- rc.R108: The status answer has `connected`, the menu bar's Connected
  agents section (menubar.R64), a list, never null; each row has
  `handle`, `label`, `line` and `glow`. The Workspaces tab shows one
  Connected agents section for the shown machines, after their agents
  and before Tables, only when one has a row: the cloud glyph with the
  glow (`glow` as the daemon gives it, but gold only from the needs
  selection, rc.R385), the name, the line and, with
  several Macs, the machine's tag (rc.R453); Manage opens Settings › Connected agents. Tests:
  `TestStatusTreeFieldsForApp`, `TestChannelConnectedLastRequest`;
  (CuejackKit) `statusConnectedSection`; (AppModelTests)
  `connectedGlowAndPlace`.

- rc.R77: A session's open prompts (service.R68) are in its status node
  as `prompts` (each with `promptId`, `kind`, `title`, `detail`, `options`
  or `questions`, `note`, `createdAt`) and its status is then
  `waiting-on-user`, so the app's Need you lists it; the conversation
  page and its stream carry the same `prompts`. A prompt with a `note`
  has no choices: the app shows it with the note and no buttons. Each
  view carries `promptsRevision` (service.R68); the app keeps the
  prompts of the higher one within an epoch. A prompt that leaves the
  status without an answer from the phone leaves a line that says only
  "No longer waiting": the status gives no reason. Tests:
  `TestAnswerReachesTheHook`, `TestSettledAndTerminalPrompts`,
  `PromptTests.decodesPrompts`, `FinalFence.promptAnswerFromTheQueue`.

- rc.R132: RC task reads carry optional latestPlan, with full bounded
  entries, source binding, counts and availability; status has only the
  small per-task summary (status.R24). Tests: `TestPlanTaskView`,
  `TestPlanHumanViewsOnly`.
- rc.R133: CuejackKit decodes optional LatestPlan and PlanSummary
  additively, including explicit empty and unavailable plans. Old answers
  without these fields still decode. Test (CuejackKit): `additivePlanData`.
- rc.R134: Plans invalidate human status only through semantic revision;
  they cause no model notices or device notifications. Human row rendering
  is deferred until design. Test: `TestPlanHumanViewsOnly`.

- rc.R135: Removed (rc.R195): there is no notification mode for
  settings.get to expose (task.R152).
- rc.R136: Removed (rc.R195): there is no notification mode for
  settings.update to patch.
- rc.R137: Removed (task.R152): there are no notification modes.
- rc.R195: settings.get has no `notificationMode` field, and
  settings.update patches Owner fields with the same revision, owner
  document and conflict rules as the owner socket; a stale revision is
  409. Test: `TestSettingsFromDevice`.

## Code map

- `internal/rc/rc.go`: the handler (`rc.New`), its Host check, the view
  and the error mapping. No page or HTTP API: they retired.
- `internal/rc/owner.go`: `rc.Owner` and `rc.OwnerService`.
- `internal/service/devices.go`: enrollment, pairing, list, revocation
  and the pairing notice.
- `internal/task/devices.go`: the `devices` and `enrollments` tables.
- `internal/cli/device.go`: `cuejack device enroll|list|revoke`.
- `internal/local/server.go` (local.md) owns the listener's lifetime.
