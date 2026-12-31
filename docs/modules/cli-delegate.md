# CLI: task delegate

## Purpose

The `task delegate` command: its workspace, branch and base flags, the
requested options and how `task show` and `provider list` print them,
the request key and recovery advice, and the printed references. Part
of the CLI module; its purpose, other rules and code map are in cli.md.

## Rules

- cli.R37: `task delegate --to HANDLE|NAME --brief …` gives the task to a
  live agent session (peer.R1); `task list --assigned` lists the tasks
  other agents gave the caller's session (peer.R10). Test:
  `TestNounVerbCommands`.
- cli.R25: `task delegate` and `task message` send `--key` when given and no key
  otherwise, and print the request's key. A send that got no reply (transport
  error) is repeated up to twice with the same request. When the outcome may be
  unknown they print how to recover without a second one: re-run with `--key K`,
  or, without a key, re-run the same command within 10 minutes (service.R15). A
  deduplicated answer says so. Tests: `TestRecoveryAdvice`, `TestNounVerbCommands`.
- cli.R29: `task delegate` gives a new context a worktree of cwd's repository;
  `--base REF` picks its base, `--name` is the agent's name and names the
  workspace it creates (task.R76), `--workspace REF` runs in an existing
  workspace instead and `--no-worktree` runs in a directory workspace, cwd
  itself (service.R20, R32); it prints the workspace (display name, path,
  branch, or `directory`).
  `session close` says whether the workspace stays for other contexts or
  what cleanup did. `agent show` prints an executor's workspace and the
  roster key as `repository`. `task show` prints the workspace, the
  settings in effect and the adjustment's state, including a failed one that
  holds new turns. `session adjust` says the
  change is pending until the next turn applies and verifies it. Test:
  `TestNounVerbCommands`; validation: `scripts/smoke.py`.
- cli.R35: `task delegate` takes `--title` (task.R63), `--provider`,
  `--profile`, `--model`, `--effort`, `--mode`, `--speed` (service.R11,
  service.R37) and `--start` (task.R70) and prints the requested options.
  `task show` prints the requested options, what the latest turn ran with
  (`ran`), the context's resolved options, their `sources` and settings
  now (`context`) or why they failed (service.R29), and a `waiting` row
  while the task waits for its workspace; `task list` names the provider
  of a task without a profile. `provider list` prints each provider
  (availability, the owner's defaults and limits, the catalog's models with
  descriptions, efforts and speeds or
  `unknown until discovery`, its `speed` row (tiers, default), its modes
  with descriptions and `[HIGH-PERMISSION]` marks, its source (read when,
  or seed), the default mode with `(Cuejack default)` or `(owner
  setting)`, stale or refreshing, the last error), then the profiles with
  what they pre-fill, their `MODE` (mode, source, mark, or `refused:` and
  why; discovery.R7), what they turn off (`WITHOUT`, host.R40), and each
  provider's fullest usage window (usage.R4); `provider usage` is
  usage.R5. `daemon serve` prints each provider as configured, with its
  adapter from its profiles, or not configured. A task or executor in a
  high-permission mode shows `[HIGH-PERMISSION]` in `task list|show` and
  `agent list|show` (discovery.R6). Tests: `TestNounVerbCommands`,
  `TestModeText`; validation: `scripts/smoke.py`.
- cli.R49: `task delegate` takes `--branch` and `--default-base`
  (service.R47, R48) and prints a new worktree's base source, as
  `workspace create` does (service.R49); a directory workspace prints the
  branch checked out there. `admin repo-bases` (owner) lists each
  repository's default base with who set it and when; `--clear PATH`
  removes the default of the repository holding PATH (or of the key
  PATH). Test: `TestNounVerbCommands`.
- cli.R50: `task delegate` and `workspace create` print a directory
  workspace that a cwd outside git made with ", not a worktree: cwd is
  not inside a git repository" (service.R53); their `--no-worktree` and
  `--cwd` help say the default outside git. Test: `TestNounVerbCommands`.
- cli.R130: `task delegate` prints a `references` line per line of
  `ReferenceLines` (service.R207), then, after a cut, that `cuejack task
  message` can send more of it; nothing when there are none. Test:
  `TestDelegatePrintsCutReferences`.

## Code map

- `internal/cli/tasks.go`: `task` and `inbox` commands; request key minting.
- `internal/cli/workspaces.go`: `workspace` commands.
