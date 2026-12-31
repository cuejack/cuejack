# Harness plugins: chat labels and tool names

## Purpose

How a plugin names its harness on the owner's screens, labels a chat folder
without a project, and spells Cuejack's originator tool for its models. Part of the Harness plugins
module; its purpose, other rules and code map are in harness.md.

## Rules

- harness.R114: `Displayed.Display()` is the one source of how a harness
  shows on the owner's screens: `Name` ("Claude Code"), `Short` (its name on
  the cards of its account's limits, "Claude"; none when it is the name),
  `Logo`, `ShortModel` (a model's name in a narrow place) and `UsageFrom`
  (where a usage reading came from, by the reading's source; the short name
  for a source without its own). Every hosted and every attached plugin gives
  a name (the conformance test). The views that the menu bar's page and the
  phone read carry the words: `name` of a limits card (usage.R68) and of a
  harness group (usage.R59), `displayName` of a provider in the setup read,
  a row's label and short model. No client names a harness itself. A harness
  that no plugin names shows its key and its initial, never an empty place; its
  models show as they are. A sentence that names the harnesses Cuejack
  integrates with builds them from the integrators (`integration.Named`).
  Tests: `TestDisplay`, `TestCapabilityConformance`,
  `TestNewHarnessNeedsOnlyItsPlugin` (a made-up fourth plugin: its name, mark
  and model on the page and in the phone's files), `TestTokensView`.
- harness.R142: The logo is a path in a 24 × 24 box and a fill, in the
  plugin's `logo.go`. The menu bar draws it from the registry. The page's
  table (`logos` in index.html), the phone's (`App/Activity/HarnessLogos.swift`)
  and its asset sets `harness-*` are generated from the plugins:
  `CUEJACK_UPDATE_LOGOS=1 make test PKGS=./internal/cli
  RUN=TestHarnessLogosAreThePlugins`; the same test, which `make check` runs,
  fails when one differs or a set is left over. They are not sent with the
  view: the phone would need its own reader of SVG paths. Each build has
  every plugin, so a phone shows the logo of a harness that only one of its
  Macs has. A logo is optional; without one the screens draw the initial.
  Tests: `TestHarnessLogosAreThePlugins`, `TestIslandDrawsANewHarness`,
  `TestNewHarnessNeedsOnlyItsPlugin`, `TestCapabilityConformance`.
- harness.R33: Optional `NoProjectNamer.NoProjectLabel(cwd)` identifies a
  plugin-owned chat folder without a project. A nonempty label is display
  evidence, never authority or a roster identity. Core names no harness.
  Tests: `TestStatusListPlacement`, `TestNoProjectLabel`.
- harness.R34: The Codex plugin recognizes only its user's
  `Documents/Codex/YYYY-MM-DD/<chat>` app folders and returns
  `Codex chat · YYYY-MM-DD`. Invalid dates, sibling roots and other folder
  shapes are not matches. This path hint does not decide whether the folder
  is a project (service.R107). Test: `TestNoProjectLabel`.
- harness.R35: The capability performs no harness call and needs no live
  session. Status carries its label to both owner clients, including a
  paired machine, only without current Git or explicit-workspace evidence.
  Tests: `TestStatusListPlacement`, `TestStatusGitInChatRoot`, `TestListSections`.
- harness.R45: `ToolNamer` is an optional capability of an attached
  plugin: `ToolName(tool)` is the name its sessions' models call Cuejack's
  originator tool by. The core asks for it by the originator's plugin
  (`delivery.ToolsFor`) and never spells a harness's name itself
  (originator.R23). Test: `TestReplyNamesCuejacksToolBesideAnotherSend`.
- harness.R46: Claude Code spells `mcp__plugin_cuejack_cuejack__<tool>`
  (the plugin's server; an originator binds through the plugin), Codex
  `mcp__cuejack__<tool>` (`mcp__<server>__<tool>` for the server that
  `cuejack integrate codex` configures; Codex's own `send_message` is in
  another namespace). Codex's opt-in non-prefixed tool names
  (`non_prefixed_mcp_tool_names`) are not covered: such a session sees a
  name it does not have. Test: `TestReplyNamesCuejacksToolBesideAnotherSend`.

## Code map

- `internal/harness/display.go`: `Display`, `Logo`, `Displayed`, the registry's lookups and `ModelFamilies`.
- `internal/harness/{claude,codex,antigravity}/logo.go`: the logos.
- `internal/cli/logos_test.go`: the generator of the page's and the phone's logos.
- `internal/harness/attached.go`: the attached interfaces: delivery kinds, push sessions, modes and turns, roster reads (delivery.md).
