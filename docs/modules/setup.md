# Setup read

## Purpose

One owner-only read of what the owner sets up once and checks again later:
the daemon, each harness integration, the macOS permissions the daemon's
agents need, and the policy in force. Its clients are the menu bar
(`internal/menubar/controller.go`) and `cuejack setup`
(`internal/cli/firstrun.go`, `readSetup`).
The operation is in `internal/service/setup.go`;
what names harnesses or the platform comes from the composition root
(`internal/cli/setup.go`) through `service.SetupOptions`, and the folder
check is `internal/permissions`.

## Rules

- setup.R1: `GET /v1/setup` is owner-only: the agent socket answers 403
  `permission_denied`, since it shows the owner's files, grants and
  policy. The typed client call is `Client.Setup`; `check` (repeated, a
  folder's path) asks for setup.R4's folder checks, the same read with no
  write power. One 7 s budget bounds every read it makes (integrations,
  the status snapshot, the folder checks); past it the read waits for no
  integration ("the check did not finish in time", setup.R3) or folder
  (setup.R4) and no identity lookup, so it answers inside the server's
  10 s write deadline; the route extends no deadline. Shape (abridged):
  `{"run", "daemon": {"version", "binary", "stateDir", "service",
  "environment"}, "integrations": [{"harness", "name", "state", "skill",
  "preapprovalOff", "delivery", "deliveryDetail", "home",
  "binary", "userHome", "configDir", "target", "command", "facts":
  [{"label", "value"}]}], "permissions": {"background",
  "folders": [{"name", "path", "pane", "uses": [{"path", "why"}],
  "state", "detail"}], "grants": [{"id", "state", "pane"}]}, "policy": {"providers",
  "profiles", "executorTools", "nestedDelegation"}, "adapters"}`.
  `run` is a random name of this start of the daemon, and the owner's status has the
  same one: a setup read is of now only while the two agree.
  Tests: `TestSetupReadsTheOwnersSetup`, `TestSetupRoute`,
  `TestAgentSocketRejectsOwnerOnlyOperations`, `TestSetupReadIsBounded`,
  `TestClaudeChildIsBounded`.
- setup.R2: Daemon and policy. The daemon section is its build version,
  binary, state directory, environment summary (supervisor.R11) and how it
  runs: `user service (<manager and label>)` when it started under the
  service, else `started by hand`; `held` says why an installed upgrade does not
  run (supervisor.R20); the daemon runs no service manager
  command for it. The policy is read-only: per provider its default mode
  with its source and `highPermission` (as `admin settings` shows it) and
  the owner's limits; per profile its approvals (`relay`, the default, or
  `reject`), its `autoAllow` and the mode a delegation with it runs in
  (as `Providers` resolves it); the bridge tools every
  executor runs without asking; and nested delegation. A provider with
  `unset` has no entry and no profile that says how to start it. It
  starts no catalog refresh. Test: `TestSetupReadsTheOwnersSetup`.
- setup.R3: Integrations. Each is read with `integrate status`'s own reads
  (its lines are the `facts`) in the daemon's environment: its
  `CODEX_HOME` (else `~/.codex`), the `claude` on its PATH, and this
  binary as the command a current entry runs (an entry written through a
  link to it, such as `~/.local/bin/cuejack`, is current: codex.R4,
  claude.R7). Codex reads only the local Cuejack app settings recorded in
  config (codex.R68-R71), never the live app catalog. Missing records stay
  unverified and ask the owner to run `cuejack integrate codex`. The state
  is `current`, `outdated`, `absent`, `foreign`,
  `disabled`, `unsupported` (no Mods) or `unreadable`; non-regular skill
  files are `outdated` without opening them. What was read is named, so a
  fix changes the same files: `home` (Codex), `binary` (claude),
  `userHome` and `configDir` (the HOME and CLAUDE_CONFIG_DIR the claude
  children ran under, empty when unset), `target` (config.toml, or Claude
  Code's configuration directory) and `command`. Claude Code costs three
  claude calls (`--version`, `plugin marketplace list --json`,
  `plugin list --json`), and six when the plugin is installed but not
  current with pre-approval on, since status then inspects again without
  it. Each claude call runs in its own process group, killed at the
  budget and again after the child is reaped, so no descendant holds the
  output; output unread at the deadline fails the call. An integration
  read still running at the budget, its plain file reads included, is
  `unreadable` and keeps running; a later read waits for it rather than
  start another, so at most one read per integration is outstanding.
  Delivery is `push` when the harness's plugin, by kind (harness.md),
  never by name, brings notices in (Codex's dispatcher sends them; Claude
  Code's Mod waiter fetches them and starts a turn); held by
  the harness's push setting (`Settings.Delivers`, which the waiter's
  poll also obeys), or with no plugin, it is `pull`: a session reads them
  on its next Cuejack tool call. The detail says which; the roster
  classifies alike (roster.R15). `preapprovalOff` marks an entry or plugin
  installed with pre-approval off. Tests: `TestSetupIntegrations`,
  `TestSetupReadsTheOwnersSetup`, `TestSetupDelivery`,
  `TestClaudeChildIsBounded`, `TestClaudeChildLeavesNothingBehind`,
  `TestBlockedIntegrationReadIsBounded`,
  `TestIntegrationReadsAreBoundedAndNeverPileUp`,
  `TestUpdateKeepsThePreapprovalSetting`,
  `TestIntegrateStatusAcceptsALinkedBinary`.
- setup.R10: `updates` (`service.PartUpdates`) is what the service's daemon did by itself
  after an upgrade (cli.R143): `{"done", "parts": {"claude" | "skill" | "adapters":
  {"state", "reason"}}}`. `state` is `absent`, `current`, `updating`, `updated`, `failed`
  or `left`, the last two with the reason. The runtime health has it too, so
  `service status --json` gives it to `install-release.sh`. An integration whose skill is
  out of date is `outdated`. Test: `TestPartsFollowAnUpgrade`.
- setup.R8: `notSignedIn` lists each hosted harness, configured or not, whose
  CLI says that it is not signed in (harness.R137): `{"provider", "name",
  "command"}`; `command` signs in from a terminal. One that is not listed can
  be signed out too. Each read asks again, inside the 7 s budget: a provider
  with an entry by its binary and environment, another by its CLI on the
  daemon's PATH. Test: `TestSetupReadsTheOwnersSetup`.
- setup.R4: macOS permissions, on macOS only (elsewhere `permissions` is
  absent). macOS asks for the daemon (a launchd job is its own
  responsible process), so every agent it starts asks as "cuejack" and
  the daemon makes the reads, never a client. Uses are each shown
  repository and workspace, each profile's `worktreeRoot`, each absolute
  PATH entry of the daemon, and the Codex home ("Codex home") and Claude
  Code's configuration root ("Claude config") that setup.R3 reads, each with its
  harness's name (the page's word for it), named without a read, a relative one resolved against the daemon's directory
  (the children's environment keeps it as set); those reads are normal
  daemon work, not gated by `check`, so their folder is never `not used`.
  Desktop, Documents and Downloads under the home always appear; each
  non-local `/Volumes/<name>` in use (statfs) appears, else one "Network
  volumes" row; a failed statfs is `unreadable` with the error, never
  local. A folder is read only when the read's `check` names its path (one
  that nothing uses too: the owner turns it on before an agent needs it,
  menubar.R276). Else one that nothing uses is `not used`, and a used one
  shows its last check in this daemon, `waiting` while it runs, or
  `used, not checked`, with its uses and why. A check opens the folder
  and reads one entry, never writes: `allowed`, `denied` on a permission
  error, else `unreadable` with the error. A used volume's statfs runs on
  every read. Checks start at once; past the read's budget a folder check
  is `waiting` ("macOS may be asking you on screen; answer it, then read
  again"), a statfs `unreadable` ("the check did not finish in time");
  either keeps running, and a later read of that folder or volume reports
  it at once without a new check or wait: at most one per folder. The
  background item is `allowed` when the daemon runs as the service, else
  `not used`. Each carries its System
  Settings pane (`x-apple.systempreferences:` URLs). Tests:
  `TestCheckPlacesUsesAndReadsOnlyUsedFolders`, `TestPathUses`,
  `TestDiskRead`, `TestChecksAreBoundedAndNeverPileUp`,
  `TestSetupReadIsBounded`, `TestSetupReadsTheOwnersSetup`,
  `TestIntegrationConfigIsAFolderUse`,
  `TestRelativeClaudeConfigIsAFolderUse`, `TestPanesOpen`.
- setup.R9: The grants for the whole of Cuejack: `screen` (Screen Recording),
  `control` (Accessibility) and `files` (Full Disk Access), each `allowed`,
  `not allowed` or `unknown`. A child of the daemon (`cuejack __grants`) reads them,
  because macOS judges a process by the one that is responsible for it: the child
  gets what an agent gets, a new process has no old answer, and the daemon loads no
  AppKit. The reads ask nobody: `CGPreflightScreenCaptureAccess`,
  `AXIsProcessTrusted`, and for all files, which has no call, whether
  `/Library/Application Support/com.apple.TCC/TCC.db` opens (closed at once, never read):
  every account may read it, and macOS refuses it without the grant (EPERM; any other error is `unknown`). The one in the home
  is not on every Mac. A `check` that names one
  asks macOS for it, which puts Cuejack into that pane's list; no other read does. A
  child that fails or a call that is not there is `unknown`. Tests replace the child
  and never read this Mac's grants. Tests: `TestSetupReadsTheOwnersSetup`,
  `TestGrantFunctionsExist`, `TestOpens`.
- setup.R5: Tests read the folders through a fake file system and the
  integrations in a temporary HOME, CODEX_HOME and a fake claude on PATH;
  the testenv stubs keep the owner's harnesses out (testenv.R1). Tests:
  `TestCheckPlacesUsesAndReadsOnlyUsedFolders`, `TestSetupIntegrations`.

- setup.R6: Adapters. The read carries `adapters` (`adapters.Status`,
  adapters.R4) when the composition root gives a reader: the set in use,
  the build's set and each harness CLI on the daemon's PATH with its
  version and state, plus the one line. It runs beside the other reads
  within the same budget; a `--version` still running at the budget is
  killed with its group and the version is unknown. The menu bar may show
  the line later. Test: `TestSetupReadShowsTheAdapters`.

- setup.R7: The daemon reports the digest of the profiles file it runs
  with as `profilesDigest` in health, owner socket only
  (`host.ProfilesDigest`: `sha256:` and 16 hex digits of the bytes, or
  `none` without the file). A daemon that reloads the file on change
  (host.R47) also says `profilesReload: on`, and health reads the file
  first, so the digest follows edits without a restart. `setup` step 4
  never restarts such a daemon, even when the digest differs from
  setup's read. Another daemon (an older build) is compared by digest:
  equal, nothing restarts; different, setup restarts it (hosts keep
  running) and waits up to 30 s for the file's digest, else fails naming
  the log. A file that does not load fails `service install`'s preflight
  first, so no restart is made for it. A daemon that does not answer
  fails the step. Tests:
  `TestSetupInstallsAndRepeatsAsACheck`, `TestSetupRetriesAMissedRestart`,
  `TestSetupDoesNotRestartForABrokenFile`,
  `TestSetupNeverRestartsADaemonThatReloads`,
  `TestHealthShowsTheEnvironment`.

## Code map

- `internal/service/setup.go`: `Setup`, its shape, the role check, the
  policy and the folder uses.
- `internal/permissions/permissions.go`: the folder check, the panes and
  the real reader; `volume_darwin.go` (statfs) and `volume_other.go`.
- `internal/menubar/appkit/grants_darwin.go`: `Grants`, the one native part.
- `internal/cli/setup.go`: the composition root's options, `readGrants`, and one
  integration read per integration plugin (`SetupRead`,
  harness-integration.md), which shares its read with `integrate status`.
- `internal/local/api.go`, `calls.go`: the route and `Client.Setup`.
