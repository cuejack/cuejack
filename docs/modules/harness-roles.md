# Harness: roles

## Purpose

The neutral capabilities of role binding: an originator is a role, a plugin may
verify native continuations, and the
binding entries answer the role. Part of the harness module (harness.md).

## Rules

- harness.R39: `Registry.For` gives the attached plugin of an originator
  only, never a native id: the native session that serves a role comes
  from the ledger's accessor (service.R122). `SessionNative` reads a
  caller's own session key at an identity entry, never a stored
  originator. A binder that needs its caller's native id keeps the one it
  bound (the Codex binder's thread for `PushDelivery`). No other
  production file splits a string on ":" except named non-originator
  values. Tests: `TestRegistryCapabilities`, `TestRegistryBindsByPrefix`,
  `TestNoOriginatorSplit`.
- harness.R40: `Continuations.ContinuedFrom(child)` is an attached
  plugin's reverse lookup, from the harness's own records, of the one
  session that continued in child. The child target names its native id,
  its address (when known) and its `Cwd`, since a first registration can
  come before the harness gives the transcript path. No parent, two
  parents or a record that cannot be read is no parent. Only plugins parse
  harness records. Tests: `TestRoleBindingNeedsAVerifiedLink`,
  `TestClaudeContinuedFrom`.
- harness.R41: A binder binds a call to the caller's session key; the
  daemon's call entry resolves it to the role (service.R123). A binder's
  `Liveness` answers `Live{Live, Reason}` for the waiter that serves the
  session, and is the daemon's refusal for a session that continued
  elsewhere. A prompt hook names its session key in `Open`, which answers
  the role; `Wait` and `Close` name that role. Tests:
  `TestBindingBindsTheSession`, `TestPromptHookPrintsTheChoice`.
- harness.R145: `SessionEnv` is an attached plugin's name of the variable that
  its harness gives a session's shell commands, with the session's native id:
  `CLAUDE_CODE_SESSION_ID`, and `CODEX_THREAD_ID` (codex-rs
  `protocol/src/shell_environment.rs` sets it under every policy).
  `Registry.ShellSessions` gives the session keys that a shell's environment
  names, more than one when a harness ran inside another's shell. testenv and
  smoke clear these variables (testenv.R4). Tests:
  `TestScheduleActsForTheSessionOfItsShell`, `TestTestEnvCoversHostedPlugins`.

## Code map

- `internal/harness/harness.go`: `For`, `SessionNative`;
  `roles_gate_test.go`: the split gate.
- `internal/harness/bind.go`: `Live`, `Continuations`, `BindOptions.Liveness`,
  `SessionEnv`, `ShellSessions`;
  `attached.go`: `Target` (with `Cwd`).
- `internal/harness/prompts.go`: `PromptLink`.
