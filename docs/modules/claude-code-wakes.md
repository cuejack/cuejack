# Claude Code: wakes

## Purpose

How the hosted Claude plugin reads the session's own background work from
claude-agent-acp (0.90.0, SDK 0.3.296; first probed on 0.86.0) into the
neutral wakes record (host-wakes.md). The frames of the probe of 2026-10-14 are
the fixture `internal/harness/claude/testdata/wakes-probe.json`. Part of the
claude
module (claude-code.md).

## Rules

- claude.R26: session/new and session/load ask for the raw SDK messages
  `background_tasks_changed`, `task_started`, `task_notification`,
  `task_updated` and `session_state_changed`
  (`_meta.claudeCode.emitRawSDKMessages`); the adapter sends them as
  `_claude/sdkMessage`, also between turns. The reader keeps no state
  across adapter processes, and its result never depends on the order of
  the messages about one change.
  - The background set is the level: each whole valid set replaces the
    membership. An absent or null `tasks`, an entry without `task_id` or
    a malformed message is no evidence; the membership stays. Every
    listed task is a wake; its kind is that of the tool call its
    `tool_use_id` joins (Bash shell, Monitor monitor, Agent or Task
    agent; a Monitor's `task_type` is `local_bash`), else that of its
    `task_type`.
  - A task that left the set stays a wake, `ended`, until its
    `task_notification` and an `idle` after it have both come; nothing
    else ends it, and nothing counts results.
  - `due` is the task's first sight plus its declared timeout: a Bash's
    `timeout` (default 30 min, at most 2 h), a Monitor's response
    `timeoutMs` (none when persistent; before the response its
    `timeout_ms`, default 5 min, at most 30 min). An agent has none. A
    huge declared value gives the maximum, never no due.
  - A ScheduleWakeup response with `scheduledFor` is the session's one
    pending wakeup, `due` at that time, labelled with its `reason`; a
    later one replaces it, a `stop` or an explicit `scheduledFor` 0
    clears it, and a `running` at or after its due fires it. A response
    without `scheduledFor` (null, empty, an error, `stopped: false`), or
    with one outside the window, is no evidence: the pending wakeup
    stays. The window, from when the response is observed, is 5 s back to
    3600 s plus 2 min ahead. Calls in a self-started cycle count the
    same.
  - `session_state_changed` `running` and `idle` are the cycle edges;
    `requires_action` is none.
  - Every time the reader stores is UTC, so a record encodes in any local
    zone.
  - Evidence: probes on adapter 0.86.0 and 0.90.0.
  Tests: `TestWakesFromTheProbe`, `TestWakesIndependentOfOrder`,
  `TestWakeupStopClears`, `TestBackgroundSetIsALevel`,
  `TestMissingSetKeepsMembership`, `TestIncompleteWakeupResponseKeepsTheWakeup`,
  `TestHugeTimeoutGetsTheMaximum`, `TestWakeupOutsideTheWindowKeepsTheWakeup`,
  `TestWakesEncodeInAnyZone`, `TestSessionMetaAsksForRawMessages`.
- claude.R135: Claude Code's own file watcher is no work of the agent
  (harness.R141). Claude Code 2.1.358 can list the files that a Bash command
  changed; at the first such command it starts `git fsmonitor--daemon run`
  for the rest of the session. It does so when its user setting
  `bashEditDiffEnabled` is on or Anthropic's gradual rollout chose the
  installation, so one Mac has it and another with the same version does
  not. `Helpers` names the watcher only as a whole:
  - a shell that the CLI started itself, first of its own process group, with
    the arguments `/bin/sh -c SCRIPT sh GIT … fsmonitor--daemon run`. SCRIPT is
    exactly Claude Code's text; GIT is any path to a `git`, and git's options
    between (`…`) are not checked, as they vary;
  - each process in its group or under it has these arguments or the git
    command's.

  Anything else there, an argument list that cannot be read, another text in a
  later version, or the same command under a tool command's shell counts as
  the agent's work: the session then stays awake as before. Tests:
  `TestHelpersAreTheWholeFileWatcherOnly`,
  `TestTheCLIsFileWatcherKeepsNoSessionAwake`,
  `TestAnAgentsFileWatcherKeepsItAwake`.

## Code map

`internal/harness/claude/wakes.go`: the filter (`SessionMeta`) and the
reader. The tool calls and task joins it keeps are bounded (256 each,
oldest first out); a task whose join is gone keeps its type's kind.
`internal/harness/claude/helpers.go`: the CLI's own file watcher.
