# MCP: providers tool and skill guidance

## Purpose

The originator server's `providers` result, compact by default, and the
lines of the Cuejack skill (`integrations/skill/SKILL.md`) that say how
originators use the tools. Part of the mcp module; its purpose, other rules
and code map are in mcp.md, the server's other tools and budget in
mcp-originator.md.

## Rules

- mcp.R41: `providers` without `provider` returns the compact list: per
  provider `name`, `available`, `unavailable`, `defaultMode` (mode, source,
  `highPermission`, and `error` when the owner's modes refuse it, as a call
  that names no mode is refused), `allowed` (the owner's nonempty
  `models`, `efforts` and `modes`; absent without limits), `speed` (the
  default tier), `steer`, `usage` and `limits`; per profile `name`,
  `provider`, `purpose`, `available` (false also when the owner turned it
  off, with `unavailable` saying so), and what a delegation naming only
  the profile runs with: `model` and `effort` (the profile's own; absent:
  the harness default), `speed` (the profile's, else `normal` when the
  provider has tiers), `mode` with `highPermission`, or `modeError`; and
  `steer`. A generic profile, which has no provider entry to list in
  full, also has `offered` after its first session (host.R92), fitted by
  mcp.R42: `model` and `mode` in effect, that model's `efforts`, the
  first `models` and `modes` ids that fit, `modelCount` and `modeCount`
  when a list is cut, and `at` (seconds). The result then has one
  `offeredNote` (they can be old; all values come with `provider:
  PROFILE`) and `offeredLeftOut`, the count of profiles whose offered
  values did not fit. `provider` names a provider or a profile without
  a provider: that profile's full entry with its whole catalog; a
  generic profile named like a provider is in that provider's detail.
  The tool's description and schema do not change (mcp.R5). `machines`, `machine` and `projects` stay (federation.R16), and
  `next` says how to get a provider's full list. `provider: NAME` returns
  that provider's full entry (catalog of models, efforts, speeds and
  modes, owner limits, as service.R12) and its profiles (with `without`,
  host.R40), without `configured`, `derived` and `capabilities`
  (mcp.R14); an unknown name is `invalid_argument` naming the providers.
  With `machine` the other machine still answers its full list and this
  server cuts it. The description says how to get the full list.
  `cuejack provider list` (the owner's) stays full. Tests:
  `TestProvidersCompactByDefault`, `TestOriginatorToolsOverStdio`,
  `TestMachineArguments`, `TestCompactProvidersKeepTheOwnerLimits`,
  `TestCompactProvidersOfferedOfAGenericProfile`.
- mcp.R42: On a realistic list (both plugins' seed catalogs, five
  profiles, usage, a limit, two machines) the compact result is at most a
  third of the full one and at most 2,000 bytes (measured 1,698 of 5,619;
  the result is also mirrored as text, mcp.R9, so a call carried about
  11 KB before); with nonempty owner limits on both providers, 1,903 of
  5,745. Offered values (mcp.R41) add at most 300 bytes
  (`offeredBudget`) to that result, measured with its encoder, with the
  note and the count left out: fitted in profile order, the smallest
  form first, then ids one at a time; room for the count is kept first.
  The test holds five profiles with a 50-model catalog within 2,000 bytes
  and 20 generic profiles of 50 models within the 300 added bytes, the
  first profile with its offered values (the test logs the content and
  wire sizes). Tests: `TestProvidersCompactByDefault`,
  `TestCompactProvidersWithOwnerLimitsStayShort`,
  `TestCompactProvidersOfferedOfAGenericProfile`.
- mcp.R43: The skill says what the calls do together; what one call does
  is in its tool text only. So the skill says: scope for a
  running task goes by `send`, when to interrupt it, and that the stopped
  turn's changes stay in the workspace (messages.R11); a running task keeps
  its settings, and `delegate` with its `contextId` changes them after it;
  a steer can cut a session's output and queue does not disturb it
  (messages.R13, R16); `agents` lists only the sessions Cuejack knows
  (Claude Code with the plugin, Codex conversations on the shared
  app-server of a known Codex home; roster.R2), so a Codex process that
  hosts its own conversation is found once it ran a Cuejack hook or tool,
  else `delegate` to an executor; an executor reads with `task` only its
  originator's tasks in its workspace, and `referenceTaskIds` puts other
  reports into its brief (the brief turn's lead says a report is claims to
  check, executor.R15, so the skill does not ask the orchestrator to say
  it); choose a profile whose purpose fits, else give `provider` and your
  own values; close's cleanup removes the worktree with its ignored files
  (worktree.R4), so an ignored artifact to keep is copied out first.
  Profiles are the owner's: the agent does not change them, and gives its
  user `cuejack profile --help` for the profile commands' flags (cli.R62,
  mcp.R50). The tool texts say: `providers` is compact, with `provider` for
  the full list; a new context needs a profile or a provider; a given value
  replaces a profile's, and a value that none gives is the owner's default, else
  the provider's (`providers`' description has this order); the owner's limits still apply. The results say: a queued
  message that is not held (messages.R22) and `cleanupNow` with the ignored
  paths. Tests: `TestSkillGuidance`, `TestOriginatorToolsStayShort`.

- mcp.R50: The skill describes delegation in general (decision "Cuejack
  stays general"): its description and opening say that any kind of
  work (research, writing, analysis, coding, review) can be a task, and
  "Delegate a task" gives the general steps (delegate, read the result,
  follow up or accept with close). That a task outside git works in cwd
  (service.R53) is in `delegate`'s text. The worker and reviewer review loop is one use, for
  code changes that must be reviewed. Tests: `TestSkillGuidance`,
  `TestFrontmatter`.
  Owner commands in agent text (the owner, 2026-12-09): text an agent reads
  never tells it to run an owner command itself, even when its user asks;
  it names the command, with its arguments, only in the form "give your
  user this command: cuejack …". An owner command is a registry command
  whose flags take no `--originator` (it runs on the owner socket or on
  the machine); an owner command family, a noun whose registered
  commands are all owner commands, given with or without a verb
  (`cuejack integrate`, `cuejack profile`); or any command with
  `--owner`. A command built at run time names a fixed, complete command
  or none (the no-address delivery status gives `cuejack integrate
  status`). So "Continue in a new
  session" has the user run `cuejack session handoff` (cli.R136, decision
  2026-12-08), and profile edits go to the user. A test reads the owner
  commands from the CLI registry and scans these sources, each mention on
  one line in that form: the shared skill; the Mod's hooks (plugin and
  notices); `internal/mcp`, `internal/executor`, `internal/host`,
  `internal/delivery`, `internal/service` and `internal/task` (tool
  descriptions and refusals, turn framing, digests, agent-socket errors
  and views); the Claude binder and the Codex binder, doorbell, roster
  and current-thread texts; and, rendered, the agent socket's error with
  no daemon on a direct call and on the long reads (notices, waiter
  poll), which keep the client's state directory, the start hint
  (`local.StartHint`, which `watch` on the agent route also gives), and
  the no-address delivery status (`delivery.NoAddress`). A listed
  directory covers its own .go, .js and .jsx files that are not tests,
  not its subdirectories. Not scanned: comment lines; files that no agent
  reads (`internal/mcp/clients.go`, `internal/service/setup.go`,
  `devices.go`, `connections.go`, `owner.go`, `machinenames.go`); the
  CLI's own help and output (`internal/cli`, read at a terminal); the
  harness integrate, install and status texts (for example
  `internal/harness/claude/integrate.go`,
  `internal/harness/codex/integrate_status.go`); the menu bar and the
  apps. Old texts that told an agent to run an owner command, or named a
  bare family, stay as cases the scan must find. Tests:
  `TestAgentTextGivesOwnerCommands`, `TestOwnerTextFinderFailsOldTexts`.

## Code map

- `internal/mcp/providers.go`: the compact view and one provider's
  detail; `internal/mcp/originator.go` (mcp-originator.md) serves the tool.
- `integrations/skill/SKILL.md`: the skill text (embedded by
  `integrations/skill/embed.go`, skills.md).
