# CLI: the parts that follow an upgrade

## Purpose

After an upgrade the service and the menu bar change to the new build by
themselves (supervisor.R20). This page is the rest: the files beside the app that
are only Cuejack's. Part of the cli module; its purpose, other rules and code map are
in cli.md.

## Rules

- cli.R143: The daemon that the service manager runs brings each part to its build,
  once it serves and in the background. The parts are the Claude Code plugin files in
  the state directory (claude.R134), the skill in this HOME (skills.R8) and the
  adapter store (adapters.R16). Each is replaced as a whole, or stays whole.
  By itself the daemon writes nothing else: no `config.toml`, no `settings.json`, no
  registration of a plugin. For the plugin files and the skill it starts no CLI; the
  adapters are checked with discovery as in each upgrade (adapters.R3), which starts the
  CLIs of the set and no other. So a Codex
  entry or a registration that is out of date stays, with its row and Update; that is
  rare, because the entry's text is fixed for a binary path and a state directory.
  What is absent stays absent, and nothing is written beside it. A skill that somebody changed and a set that a rollback
  chose are `left`. Each part has one try for a start of the daemon. A daemon in a
  terminal updates nothing. There is no setting, and sessions are told nothing (as in
  mcp.R124).
  What became of each part is `updates` (setup.R10), and one line of daemon.log for
  one that was updated, left or failed. The log has no reason of a failure, which can
  hold a CLI's own words: it names the command that shows it. The setup read drops
  the reason of a part that it finds current (`TestSetupClearsASolvedUpdate`).
  Test: `TestPartsFollowAnUpgrade`.

## Code map

- `internal/cli/parts.go`: the parts, `followParts`.
- `internal/harness/claude/publish.go`, `internal/harness/skills/install.go` (`Refresh`),
  `internal/adapters/store.go` (`Upgrade.Unasked`): each part's own rule.
