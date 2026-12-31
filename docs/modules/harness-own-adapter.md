# Harness: a hosted harness that is its own adapter

## Purpose

Let a hosted plugin whose harness binary is its own ACP server (no npm
adapter of the set serves it) declare what the core needs, with no
harness name in core (the decision log, 2026-11-19, "Antigravity CLI: a
hosted harness plugin"). Each difference is one interface or one declared
field: `OwnAdapter`
(binary plus arguments, version anchor), a launch mode in the seed, and
`Undiscovered`. The host side is host-launch.md; status and setup are
adapters.R13 and adapters.R14. A synthetic plugin
(`internal/harness/owntest`) carries the tests; it names no real
harness.

## Rules

- harness.R94: A hosted plugin may be its own adapter
  (`harness.OwnAdapter`): its sessions start `Launch.Path` with
  `AdapterArgs(launch)`, the arguments for the checked launch with its
  launch mode applied (R95). A profile or providers entry of such a
  provider gives the binary as `path`, required and absolute, and no
  adapter command (`adapter.env` is allowed); the core computes the
  command for each snapshot (host.R95). The adapter set is unchanged:
  such a harness is not in `harnesses.json`, and `adapter status` never
  names its profiles as outside the set (adapters.R13). Tests:
  `TestOwnAdapterCommandFollowsTheLaunch`,
  `TestOwnAdapterProviderEndToEnd`.
- harness.R95: In the seed of a plugin that is its own adapter, a mode
  with `acpMode` is a launch mode: the adapter process starts in it
  (`AdapterArgs` applies `Launch.Mode`), and its sessions report the ACP
  mode `acpMode` underneath. It can carry `highPermission` and be the
  `cuejackDefaultMode`. Only such a plugin has launch modes (its
  arguments are where a launch flag goes; the host reads no other
  plugin's), and the registry checks its seed: it refuses a launch mode
  whose `acpMode` is itself or another launch mode, and one that is the
  `limitedDefaultMode`. No adapter lists a launch mode, so every catalog
  read from an adapter (discovery, a session) gets the seed's launch
  modes added at the end, with the seed's marks (`WithLaunchModes`).
  Tests: `TestLaunchModesAreDeclared`,
  `TestOwnAdapterProviderThroughTheService`,
  `TestOwnAdapterProviderEndToEnd`.
- harness.R96: An own-adapter plugin has its own version anchor
  (`Anchor`: `Command` and `CheckedWith`), the version fields an
  attached surface declares (harness.R88), instead of the
  set's `harnesses.json`. The registry refuses one without a version
  command. Its hosted column of the capability map takes the anchor,
  checked as a surface's is: a version is a version, and the records
  that list its cells confirm them (harness.R88); a `CheckedWith` needs
  one. `adapter status` compares the CLI with `CheckedWith`
  (adapters.R13). Tests: `TestOwnAdapterNamesItsVersionCommand`,
  `TestOwnAdapterIntegration`.
- harness.R107: An own-adapter plugin whose harness writes a log of its
  own declares `AdapterLogger.LogArgs(file)`, the arguments that send
  it to file; the host passes a file in the session's host directory
  (host.R100), so the log goes with the session and does not pile up in
  the harness's own log directory (agy's `log/`).
  Test: `TestAdapterLogInTheHostDirectory`.
- harness.R97: A hosted plugin may declare no discovery
  (`harness.Undiscovered`, with a one-line reason): the refresher never
  runs it, at start or for a listing. Its catalog in `providers` is the
  seed (source `seed`) until a session of the provider reports its
  options, then what the provider's last session offered (source
  `session`, `probedAt` its time, note `ProviderSessionNote`): the
  newest session configuration of any context whose snapshot names the
  provider (`task.Store.ProviderConfig`), read as host.R92 reads a
  generic profile's, with the seed's launch modes and marks. Efforts are
  known only for that session's model. Its H8 cell says "Seed, then the
  last session". Tests: `TestNoDiscoveryNeverRuns`,
  `TestOwnAdapterProviderThroughTheService`,
  `TestOwnAdapterProviderEndToEnd`, `TestOwnAdapterIntegration`.

## Code map

- `internal/harness/own_adapter.go`: `OwnAdapter`, `Anchor`,
  `Undiscovered`, `Catalog.LaunchMode`, `WithLaunchModes` and the
  registry check; `Choice.ACPMode` and `Launch.Mode` are in catalog.go
  and hosted.go.
- `internal/harness/owntest/owntest.go`: the synthetic plugin, and `Back`,
  the same under another name with a capability H21 declaration
  (harness.R111).
- `internal/harness/capability/integrations.go`: the hosted column's
  anchor; `internal/discovery/discovery.go`: the skip;
  `internal/service/profiles.go` (`adapterCatalog`) and
  `internal/task/sessions.go` (`ProviderConfig`): the catalog.
