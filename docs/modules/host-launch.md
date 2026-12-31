# Host: own-adapter launches and launch modes

## Purpose

The host and profile side of a hosted harness that is its own adapter
(harness-own-adapter.md): the adapter command from the launch, a launch
mode held as the ACP mode underneath, and a profile's adapter in the
listings. Part of the host module.

## Rules

- host.R95: For a provider that is its own adapter (harness.R94),
  `Profile.Effective` requires `path` and sets the adapter command to
  `[path] + AdapterArgs(launch)`, with the launch mode of the profile's
  mode (R96); it does this on every call, so a snapshot that
  `Config.Resolve` gives after it set the mode (call, profile, owner
  setting or Cuejack default) has the command for that mode, and every
  start of the context's adapter (recovery included) uses it. profiles.json
  refuses an adapter command for such a provider, in a providers entry
  and in a profile ("set path to its binary and leave out the adapter
  command"); a profile without `adapter.env` takes its entry's env. A
  provider without an entry takes its launch from its profiles, compared
  without the command, so profiles of different modes agree. The owner's
  writes (`profile create|edit`, `provider set`) take `--env` alone as
  that env-only adapter; the daemon refuses an adapter with env and no
  command for any other provider and for a profile without one, judged by
  the entry's provider after the write (an edit that keeps its provider
  included), and the file stays (`CheckAdapterWhole`). Tests: `TestOwnAdapterCommandFollowsTheLaunch`,
  `TestEnvOnlyAdapterThroughTheDaemon`,
  `TestOwnAdapterProviderEndToEnd`.
- host.R96: A launch mode (harness.R95) is held as any mode is
  (discovery.R7, host.R20): a session whose snapshot mode is a launch
  mode starts the adapter in it, and each settings call (setup, restore,
  adjustment) sends the ACP mode underneath and reads that ACP mode in
  effect back as the launch mode, in the record, the ledger and the
  views; the owner's mode ceiling is checked on the mode read back. So
  the task's mode in effect is the launch mode and keeps its
  high-permission mark. A mode change inside one context into or out of
  a launch mode is refused before it is recorded (adjust, and
  a continuation with a mode): "mode M is set when the adapter
  starts. Start a new context to change into or out of M." The launch
  mode again, and changes between other modes, pass. Tests:
  `TestLaunchModeIsTheACPModeUnderneath`,
  `TestOwnAdapterProviderThroughTheService`,
  `TestOwnAdapterProviderEndToEnd`.
- host.R98: Each profile in the `providers` listing (and `profile list
  --json`) has `adapter`: the command a delegation with the profile and
  no options runs (the resolved snapshot's, so an own adapter shows the
  launch mode's arguments; the profile's own when it does not resolve)
  and the names of the env variables the profile sets, sorted, never
  their values. An agent's MCP `providers` result drops it, as it drops
  a profile's raw capabilities. Test:
  `TestOwnAdapterProviderThroughTheService`.

## Code map

- `internal/host/launchmode.go`: `OwnAdapter`, `Discovers`,
  `IsLaunchMode`, `LaunchModeChange`, `launchMode`.
- `internal/host/profile.go` (`Effective`, `launch`), `internal/host/provider.go`
  (`checkOwnCommand`, `fill`, `derive`): R95.
- `internal/host/settings.go` (`setSettings`), `internal/host/host.go`
  (`setupSession`, `adjustBeforeTurn`): R96; the refusal is
  `checkAdjust` in `internal/service/profiles.go`.
- `internal/service/profiles.go` (`adapterView`), `internal/service/wire.go`
  (`AdapterView`), `internal/mcp/providers.go` (`agentList`): R98.
