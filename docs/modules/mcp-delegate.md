# MCP: delegate tool

## Purpose

The originator server's `delegate` tool: its arguments and the compact
result it returns. An agent names and reuses workspaces through it; there
is no workspace tool. Part of the mcp module; its purpose,
other rules and code map are in mcp.md, and the server's other tools, binders
and budget in mcp-originator.md.

## Rules

- mcp.R14: `delegate` takes `name` (the agent's name, which also names a
  workspace the call creates; task.R76), `title` (task.R63; default the
  name; with `to` too), `worktree` (default true; false: a directory
  workspace), `base` and `workspace` (an existing one to work in, e.g. a
  reviewer in its worker's), and returns the context's `workspace`:
  `id`, `name`, `path` and `branch`
  (service.R20, R32). Agents in one workspace must not edit at the same
  time (no lock): a delegate into a workspace other contexts use returns
  them as `usedBy`, and, without `start: workspaceIdle`, `detail` "Shared:
  run one turn at a time in it (start workspaceIdle)." (service.R34). `start` (`now` default,
  `workspaceIdle`: start when no executor turn runs there; task.R70)
  does not count sessions Cuejack does not run. `provider`, `profile` or
  both take `model`, `effort`, `mode` and `speed` (service.R11, R37; a
  continuation changes the context's settings, task.R71). It returns the
  ids, `key`, `state`, `waiting` while held, `provider`, `options` the
  task runs with (the settings in effect with the targets on top;
  service.R29) with `sources` per option and `highPermission`,
  `requested` only where it differs from `options`, `optionsError` when
  they failed, and `pushDelivery` when set (mcp.R15). With `detail`
  (mcp.R45), `task`'s `options` are `requested` (when the call named
  any) and the context's settings now (`context`, `resolved` only where
  it differs from `effective`); each attempt carries the `settings` its
  turn ran with (task.R71). Tests: `TestDelegateResultIsCompact`,
  `TestDelegateSaysWhoSharesTheWorkspace`. `providers` (renamed from
  `profiles`, no alias) returns `{providers, profiles}`, compact unless
  `provider` names one (mcp.R41; service.R12); its description says an
  agent may use any listed value, high-permission modes too; a catalog
  that may be old has a `note` (service.R34). It drops the owner's
  provider detail `configured` and `derived` (`available` says it) and
  each profile's raw adapter `capabilities` (keeps the derived `steer`);
  `provider list` keeps them. Task and agent lines carry
  `highPermission` (discovery.R6), task lines `waiting` (task.R70).
  `task` with `detail` or `activity` returns the latest activity lines
  (default 20, up to 200; service.R22) and, with `waitSeconds` (at most
  30), first waits for the task's next activity line or state change
  counted from the call; an ended task returns at once (service.R21).
  The wait is a bounded read and never replaces notices. Tests:
  `TestOriginatorToolsOverStdio`, `TestCloseSaysWhoKeepsTheWorkspace`,
  `TestWorkspaceSharedByReviewer`; validation: `scripts/smoke.py`.

- mcp.R39: `delegate` takes `branch` (service.R47) and `defaultBase`
  (service.R48), each one short line; `base`'s line says the resolution
  order (the repository default, else the current branch). The
  `workspace` of a delegate that created a worktree carries `base`: the
  ref, its first 12 hex and the source in parentheses (`main 1a2b3c4d5e6f
  (current branch)`; service.R49); a repeat, a join and a directory
  workspace have none. A directory workspace's `branch` is the one checked
  out in it (service.R50). With the compact `providers` (mcp-providers.md)
  merged, the tool list budgets were the measured 10,770 and 13,608 bytes
  (mcp.R5). Tests: `TestOriginatorToolsOverStdio`,
  `TestOriginatorToolsStayShort`.

- mcp.R48: `delegate`'s `worktree` line says the default outside git
  ("Default: a new git worktree; cwd outside git. false: cwd."). The
  result's `workspace` of a directory workspace carries `kind:
  directory` (a worktree, the default, has none, so the result stays
  compact) and, when a cwd outside git made it a directory, `why`
  (service.R53). The `task` view's `workspace` carries `kind` the same
  way. Tests:
  `TestDelegateOutsideGitWorksInCwd`, `TestOriginatorToolsStayShort`.

- mcp.R63: `delegate` takes `keepSession` (boolean, one line: "Keep its
  harness session after close. Default: the owner's choice."): a new
  context keeps or deletes its executor's harness session at close
  (service.R54); with `contextId`, `to` or `machine` it is refused. `task`
  with `detail` returns the context's `harnessSession` (`keep`, and after
  close `cleanup` with `detail`); the report-first view leaves it out
  (mcp.R44). The tool list budgets are the measured 10,886 and 13,724 bytes
  (mcp.R5; 116 bytes for this argument). Tests:
  `TestOriginatorToolsStayShort`, `TestKeepSessionRefusals`,
  `TestTaskViewHarnessSessionOnlyWithDetail`.

- mcp.R128: The result has `idleWorkspaces`, one line, when the service counts
  them (service.R235): "You have no open task in 7
  workspaces. Read tasks with view branches." No line otherwise. Tests:
  `TestDelegateSaysHowManyAreIdle`.

- mcp.R129: The texts of `tasks` (`view`) and `accept` (`close`), the view's
  note and the skill name one list for finished workspaces:
  `closable.closeTaskIds`. Tests: `TestOriginatorToolsStayShort`,
  `TestSkillGuidance`.
- mcp.R131: A `title` over the limit is cut at a word, ending in "…", and
  the result says the one used in `titleCut`: the brief is not sent again
  for it. The CLI and the service still refuse one (task.R63). Test:
  `TestDelegateCutsALongTitle`.

## Code map

`internal/mcp/originator.go` (owned by mcp-originator.md): the `delegate`
tool and `delegation`.
