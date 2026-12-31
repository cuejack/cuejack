# Agent roster: current step

## Purpose

Say what a working agent does now in one short line: its current step,
the title of its latest tool call (decision 2026-10-18: no todo tools; "a
current step is the last tool call's title"). Part of the roster module;
its purpose, other rules and code map are in roster.md.

## Rules

- roster.R20: An agent's `step` is optional and additive. It is set only
  while the agent's trusted status (roster.R5) is `working`, and it never
  sets or changes a status or a reason. It is cut
  out of the activity line the agent view already shows for that tool call,
  never made from a raw title (`harness.Step`): the line is bounded as the
  agent view bounds it, and the step is the text after the label up to the
  first end, without trailing spaces. So the label and the step are a prefix
  of that line, and the step never shows more than the line. A line without
  the label, or with nothing after it, is no step. Sources:
  - an executor: the latest titled tool line (`tool: TITLE (STATUS)`, label
    `tool: `, the status its end) among the last 50 timeline lines of the
    current attempt of its context's newest working task
    (`Store.StatusSteps`);
  - a Claude Code session: the Mod ring's latest step line while its turn
    runs, up to ` (error)` or `: ` (claude.R31);
  - a Codex thread: its running turn's newest tool item's step line, after
    its type (codex.R20), an optional read made only after every status read
    of the request (the roster's placement reads too), with what is left of
    its budget; a step it cannot read is empty and changes nothing else.
  This holds for an agent that reads another originator's executor too. A
  paired machine's session carries its view's step, bounded as an activity
  line; a stale view is unverifiable here and has none, and a peer from
  before steps sends none. The agents list (`agent list` JSON, the MCP
  `agents` tool, roster.R9), `agent show`, the status snapshot (outside its
  revision, status.R6), the menu bar (menubar.R32), the RC status answer (rc.R28)
  and the iOS app (optional; shown under the row while the agent works)
  carry it. Tests: `TestExecutorCurrentStep`,
  `TestSessionStepOnlyWhileWorking`, `TestObserveStepIsTheRingsLatestTool`,
  `TestStepsOfWorkingThreads`, `TestStepsNeverStarveAStatus`,
  `TestStepShowsNoMoreThanTheActivityLine`, `TestStepIsAPrefixOfItsLine`,
  `TestCodexStepShowsNoMoreThanItsActivity`, `TestRemoteStepOnScopeAll`,
  `TestPeerStepIsBounded`, `TestPresentationShowsTheCurrentStep`.

## Code map

`internal/task/status.go` (`StatusSteps`) reads executors' steps;
`internal/service/agents.go` (`observeNamed`, `currentStep`) adds them and
bounds every step and reads Steppers' steps last; Claude fills
`harness.Observation.Step`, Codex is a `harness.Stepper`.
