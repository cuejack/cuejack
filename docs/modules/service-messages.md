# Service: messages to tasks

## Purpose

How a `send` to a task (mcp.R133; the CLI's `task message`) gives input to a task the caller holds: its
receipt and its refusals. Part of the service module; its
purpose, other rules and code map are in service.md.

## Rules

- service.R31: A message to a task returns `delivery` (steer, queue or interrupt),
  `deliveryNote` and a steer's state (messages.R16). A steer bound to a
  running turn waits at most `DefaultSteerWait` (5 s) for its host's answer,
  so the receipt says steered, queued with the reason, a new turn or
  unknown; past it the steer is still `pending`, the note says plainly that
  the adapter has not confirmed delivery yet, and the task view shows the
  outcome later. `providers` and `provider list` show `steer` per provider
  and profile: supported, unsupported or unknown, from the capabilities the
  adapter of its last session reported at initialize (unknown before any).
  Tests: `TestMessageSteersIntoTheRunningTurn`, `TestProvidersShowTheSeed`,
  `TestSteeringFromTheLastSession`.
- service.R17: `adjust` returns `adjustStatus: "pending: applied and verified
  before the next turn"` and the revision; the outcome (applied, or the error
  that failed that turn) is the task's and context's adjustment (service.R22).
  A message carries no settings (removed 2026-12-29): the ways to
  change a context are a `delegate` in it and `session adjust`. So the later turns
  of a task that runs on another machine keep their settings, unless its owner
  adjusts the context there. Test: `TestAdjustAppliedBeforeNextTurn`.
- service.R33: A refused message says its cause and the next step, one
  ledger error per cause (each wraps `task.ErrConflict`): an ended task's
  error gives the call that continues its work now (`continuation`: its
  context, or a new one when that is closed or a swarm's; `agents` when its
  peer ended); a wait for owner resolution, a cancel
  request, a key reused for another message and a peer task that takes no
  message now each say their own. A task id the caller does not hold
  (`task`, `send`, `cancel`, `accept`; a `referenceTaskId` of
  `delegate`) is `not_found` and says to claim it first if it was
  delegated before `/bg` or a fork. Test: `TestMessageConflictsSayTheirCause`.

## Code map

`internal/service/tasks.go` (owned by service.md): `Message`, `awaitSteer`, `endedTask`; the ledger part is
`internal/task/messages.go` (task.md).
