# Harness plugins: owner input and stop

## Purpose

How a push session takes the owner's input and stop, and which input
timings a session declares. Part of the Harness plugins module; its
purpose, other rules and code map are in harness.md.

## Rules

- harness.R9: A push `Session` that also implements `Inputter` takes the
  owner's input (inputs.md) as its user's own: a new turn at idle or into
  the running turn, never an answer to a dialog. The core calls it only
  after `Ready` and after it recorded the claim; nil is taken,
  `ErrRejected` is proven not taken, anything else is unknown. A pull
  plugin's sessions take input through their driver's poll (inputs.R4);
  no harness name is in the core. Tests: `TestOwnerInputToAPushSession`,
  `TestOwnerInputStartsOrSteers`.
- harness.R11: A push `Session` that also implements `Stopper` ends its
  session's running turn for the owner (inputs.R7), bound to the turn id
  the owner saw, as Esc in its terminal. The core calls it only after
  `Ready` and after it recorded the claim; nil is ended, `ErrTurnMovedOn`
  (it wraps `ErrRejected`) is a turn that no longer runs, another
  `ErrRejected` a proven refusal, anything else unknown. A pull plugin's
  sessions take stops through their driver's poll (inputs.R8). Tests:
  `TestOwnerStopOfAPushSession`, `TestOwnerStopNamesItsTurn`.

- harness.R116: What a session gets of an owner input is `UserInput`: the
  text, which names each file by its path, and the paths of its pictures. A
  plugin whose sessions can open such a path declares it as a
  `FileInputter` (capability A21); without it no message to its sessions
  takes files (inputs.R21). Claude Code and Codex declare it. A plugin that
  has native image input also passes `Images`. Tests:
  `TestOwnerInputStartsOrSteers`, `TestOwnerInputNeedsItsFiles`.

## Owner input timing

- harness.R36: `Observation.InputTimings` declares supported owner input
  timings for that session. It is independent of peer `Moder.Modes`.
- harness.R37: `TimedInputter.InputAt` receives a claimed input id, user
  text, timing and turn id. A stale target must not stop or steer a newer
  turn; a lost control answer stays uncertain. `InputQueuer` supplies the
  explicit queue timing without a core queue worker.
- harness.R38: `PullInputModes` reads the current driver's support.
  Capability and poll version gates keep an older driver from treating a
  control as an ordinary queued input.

## Code map

- `internal/harness/attached.go`: the attached interfaces: delivery kinds, push sessions, modes and turns, roster reads (delivery.md).
