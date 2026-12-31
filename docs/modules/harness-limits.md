# Harness plugins: limits and streamed failures

## Purpose

How a hosted plugin reports limits, names streamed failures and its CLI's
own helper processes, and recognizes its adapter for a generic profile. Part of the Harness plugins
module; its purpose, other rules and code map are in harness.md.

## Rules

- harness.R59: A hosted plugin whose adapter reports limits is a
  `LimitReader`. The host gives each update of a turn to the plugin's
  `TurnLimits` reader, which keeps its own evidence and names the window
  an update reports on (the host journals it for the usage table,
  usage.R6), and at the turn end asks it to `Classify` the prompt's RPC
  error into the neutral `Limit` (limits.R1). The host knows no adapter's
  error fields or texts; a session whose plugin is no reader has no
  limit. Tests: `TestHostedLimitConformance` (the one table: every hosted
  plugin has a row and each reader's limit is neutral),
  `TestLimitOfClassifiesHarnessErrors`.
- harness.R60: A hosted plugin whose adapter streams its own failures as
  a plain agent message (without a messageId) is an `ErrorStreamer`:
  `StreamedError` says whether the turn's last plain message is one of
  its failure texts, which the host then takes as the harness error
  (host.R21). The session's streamers: its provider's plugin; for a
  generic profile, the plugin that recognizes the agent (harness.R62),
  else, when no plugin recognizes it, every streamer, each knowing only
  its own texts. Under a streamer a plain message never proves a model
  response (limits.R1). Tests: `TestHostedLimitConformance`,
  `TestHarnessErrorOnlyFromDiagnostics`.
- harness.R112: An `ErrorStreamer` whose adapter fails the prompt of a
  turn the provider refused with a typed RPC error, not ACP's stopReason
  `refusal`, is also a `RefusalReader`: `Refusal` decides from the RPC
  error's code and data alone whether the turn was refused. Codex:
  since codex-acp 2.16.0 a failed turn is `-32603` with data `{message:
  "Codex turn failed.", codexErrorInfo}` (#874); a refusal is data that
  is one JSON object with exactly one `codexErrorInfo` field (no other
  field of that name in any case), whose value is the string
  `cyberPolicy`; extra fields do not matter. The streamed text is never
  read: a warning streams in the same framing (createWarningEvent), so
  its source is not known. Text alone never
  makes a refusal (codex-acp 2.13.0 to 2.15.0 ended the turn with
  `end_turn` and only the text; update 26 replaced that reading). The
  host then types the turn `refused` (host.R108). Claude needs none: its
  adapter ends a refusal with ACP's stopReason.
  Tests: `TestRefusalOnlyFromStopReasonOrTypedError`,
  `TestRefusalReadsOneExactField`, `TestIdleRecordsTheRefusal`.
- harness.R136: A hosted plugin whose adapter lives on after its agent
  process ended is a `LossReader`: `AgentLost` reads a prompt's RPC error
  (host.R110). Claude: claude-agent-acp 0.119.2 answers `-32603` without data,
  so the plugin matches exactly that: the code, one of two whole messages, no
  data. A turn's own failure with the same text looks alike; it costs one
  restart of the adapter. Codex needs none:
  codex-acp 2.18.0 starts its app-server again itself on the next request. A
  generic profile asks the plugin that recognizes its agent.
  Tests: `TestAgentLost`, `TestAdapterThatLostItsAgentIsReplaced`.
- harness.R141: A hosted plugin whose CLI runs helpers of its own outside the
  adapter's process group is a `HelperStarter`: from the processes there
  (pid, parent, group, arguments, and whether a process of the adapter's group
  started it) `Helpers` names those that the CLI runs for itself. The host
  leaves exactly these out of the background work (host.R21, host.R53). What
  is not certain is not named, so it counts as the agent's work. Tests:
  `TestHelpersAreTheWholeFileWatcherOnly`,
  `TestTheCLIsFileWatcherKeepsNoSessionAwake`,
  `TestAnAgentsFileWatcherKeepsItAwake`.
- harness.R62: A hosted plugin that knows its adapter by the name the
  agent declares in its ACP initialize answer (`agentInfo.name`;
  `@agentclientprotocol/codex-acp`, `@agentclientprotocol/claude-agent-acp`)
  is an `AgentRecognizer`. A generic profile's session (no provider) is
  read by the plugin that recognizes its agent; never by a profile's name.
  Tests: `TestGenericProfileReadsTheDeclaredAgent`,
  `TestHostedLimitConformance`, `TestHarnessErrorOnlyFromDiagnostics`.

## Code map

- `internal/harness/limits.go`: the neutral `Limit` and the optional limit and failure capabilities of a hosted plugin (limits.md); `helpers.go`: `HelperStarter`; `roles_gate_test.go`: the harness-name gate.
