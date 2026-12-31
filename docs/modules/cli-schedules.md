# CLI: schedule commands

## Purpose

`cuejack schedule create|list|show|edit|pause|resume|delete|run|claim`, and the
routine flags of `task delegate`: one CLI for the owner and for agents,
learned from
`--help`. Part of the cli module; the code is
`internal/cli/schedules.go` and `tasks.go`. The operations are
service.R62-R66.

## Rules

- cli.R66: Each `schedule` verb takes `--originator ID` for the agent
  socket, acting on that originator's own schedules, and otherwise acts for
  the session of its shell or for the owner (cli.R144); `--json` prints the view. `create NAME`
  takes one target: `--delegate` with the task flags (`--profile` or
  `--provider`, `--model`, `--effort`, `--mode`, `--speed`, `--cwd`,
  `--brief` or `--brief-file`, `--title`, `--base`, `--no-worktree`,
  `--keep-session`, `--ref`), `--agent HANDLE|NAME` or `--task TASK`, with
  `--text` or `--text-file`; one of `--every`, `--cron`, `--at`; and
  `--tz`, `--start`, `--until`, `--max-runs`, `--grace`, `--retain`, and
  for the owner `--route`. `edit NAME` takes the same flags (a
  `--delegate` replaces the whole template), `--rename` and `--unset`.
  `--at` also takes a time from now, `+30m`, `+2h` or `+1d`. `claim ID` moves
  a schedule to the caller; the owner names it by
  name with `--owner`. Test: `TestScheduleCommandsThroughTheDaemon`.
- cli.R144: With neither `--originator` nor `--owner`, a `schedule` verb acts
  for the session whose shell runs it: the harness's plugin names the
  variable (harness.R145), the daemon resolves its value after the verb's own
  checks (service.R244), and the CLI knows no harness. It is routing, not
  authentication. Without the variable, and for a session the daemon does not
  know, it is the owner. A session that continued, was released or ended is
  refused, since a shell can outlive it; so is one that cannot be read (no
  daemon), an executor's shell (`CUEJACK_ROLE=executor`: an executor has no
  schedules, and may have inherited the variable) and a shell with the
  variables of two harnesses. `create` with no `--agent`, `--task` or
  `--delegate` then sends to that session; for the owner, and with
  `--originator`, a missing target is refused (service.R62), as is a
  lone target that is given but empty. An empty `--originator` is an error. The text output, and
  the error of a verb the daemon refused, end with whom it acted for
  (`scheduleCall`): "acting as session HANDLE NAME", "acting as originator
  ID", or "acting as the owner" (without `--originator`: "on every
  originator's schedules"); JSON output has no such line. No other command has this
  default. Tests: `TestScheduleActsForTheSessionOfItsShell`,
  `TestScheduleOfASessionNeedsTheDaemon`.
- cli.R67: `create`, `edit`, `show`, `pause`, `resume`, `delete` and
  `claim` print the schedule: name, id and state; target and delivery;
  cadence, who set it and the route; limits; next due, runs and skips;
  the last occurrence, the run in flight, the open runs (accepted ones
  marked) and each warning. `show` adds its runs and skips and its events, newest first;
  `list` prints one row per schedule, with its id. Times show in this computer's
  zone. Test: `TestScheduleCommandsThroughTheDaemon`.
- cli.R68: `--machine` is refused before any daemon contact with
  "Schedules run on this machine only.", and a task flag without
  `--delegate` is refused. Test: `TestScheduleCommandsThroughTheDaemon`.
- cli.R69: `cuejack schedule --help` lists the verbs with examples, and
  each verb's `--help` every flag; the examples parse. Tests:
  `TestHelpExamplesParse`, `TestScheduleCommandsThroughTheDaemon`.

- cli.R70: `task delegate` takes `--every D` or `--cron EXPR` to make the
  task a routine (service.R65), with `--tz`, `--until`, `--max-runs` and
  `--grace`; those four without `--every` or `--cron` are refused before
  any daemon contact. The answer and `task show` print the routine in one
  line ("'NAME' (ID)  every 1h  active  next run …  runs 2 of 8  until
  …"), `task show` also its last run or skip. Test: `TestRoutineFlags`.
- cli.R71: `schedule create --task TASK --routine` makes an open task a
  routine (schedule.R20); `--text` is optional there. Tests:
  `TestRoutineFlags`, `TestHelpExamplesParse`.

## Code map

`internal/cli/schedules.go` (the verbs, scheduleSummary); the noun and the
examples are in `cli.go` and `help.go`.
