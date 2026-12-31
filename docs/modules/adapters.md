# Adapters

## Purpose

Install and select the ACP adapter set a Cuejack build was checked with,
so a new Mac gets working adapters from `cuejack setup` and an upgrade
cannot leave the owner without one (decision "The adapter set is owner tooling,
not a Go dependency"). The package `internal/adapters` knows sets, their
directories and the
pointer; it starts no harness and names no plugin in Go code. The CLI
(`adapter status|upgrade`, `setup`, cli-setup.md) finds the harness CLIs
and checks a set with discovery.

Adapter updates and the release preflight (adapters.R7, R8, R11) are in
adapters-updates.md.

## Rules

- adapters.R1: Each build embeds one set (`internal/adapters/set`):
  `package.json` with exact versions of the two official adapters
  only, `package-lock.json` locking each at that version, and
  `harnesses.json`: per provider its CLI command, its adapter executable
  in `node_modules/.bin` and the CLI version the set was checked with. A
  range or a lock that disagrees fails the build's tests. The set id is
  `set-` and 12 hex digits of the three files' SHA-256, so a change to any
  of them is a new set. Tests: `TestBuildSetIsPinned`, `TestMain`.
- adapters.R2: Installed sets live side by side in `<data>/acp/` (data is
  `~/.local/share/cuejack`; tests use a temporary HOME or store), each in
  its own directory `<set id>.<random>`, made fresh for each install and
  never renamed; its identity comes from its manifests, not its name. The
  symlink `<data>/acp/current` names the current set's directory and
  `previous` the one before; `retired` names a directory a repair or a
  rollback moved `current` off, until the next switch or repair replaces
  it (it is never a rollback target). Each is replaced atomically. A
  providers entry names an adapter as
  `<data>/acp/current/node_modules/.bin/<adapter>` (`Store.Command`), so a
  switch needs no profile edit; profiles with other absolute adapter
  commands keep working unchanged, and `adapter status` and `setup` name
  them (R9). Running hosts keep their adapter process
  (its modules resolve to the real set directory); new sessions start the
  current set's adapter. The discovery fingerprint follows the link, so a
  switch makes the catalog stale (discovery.R9). A directory any of the
  three links names is kept, so on every completed path (switch, repair,
  rollback) a directory stays at least until the second switch after it
  was current. Accepted residuals: a host whose session outlives two
  switches runs from a set directory that a later prune removed; and a
  repair or rollback that rotates `retired` and then stops before it
  publishes `current` drops the earlier retired directory, so a host still
  running from a twice-repaired generation can lose it after one switch.
  Either way that host's adapter fails on its next module load and the
  attempt follows the host's normal failure path; nothing is re-run.
  Tests: `TestUpgradeSwitchesOnlyAfterTheCheck`,
  `TestFingerprintFollowsTheCurrentSet`,
  `TestSetupInstallsAndRepeatsAsACheck`.
- adapters.R3: An upgrade (`Upgrade.Run`) holds the store's lock file
  (a second run fails at once, naming it). It first prunes: every set
  directory that `current`, `previous` and `retired` do not name (from a
  switch, a failed check or a run that stopped midway) and the links'
  temporary files are removed; a directory a link names never is. It always runs the check (the CLI runs
  discovery, cli.R52), also when the set is current: a repeat is the
  check, and a failed check fails every run until its cause is repaired;
  a failed check never moves a link. A current directory that holds the
  set (by its manifests) is checked where it is; else the previous one,
  when it holds the set; else the set is staged in a new directory,
  installed with `npm ci --no-audit --no-fund --omit=optional` from the
  embedded lock. The lock's optional packages are only the harness programs
  per platform (`@anthropic-ai/claude-agent-sdk-<platform>`,
  `@openai/codex-<platform>`), about 700 MB that Cuejack never runs: a
  profile's `path` names the person's own (host.R12). A lock with another
  optional package, or a platform package that is not optional, fails the
  build's tests. A set installed with them stays as it is until the next set
  replaces it. (npm must be on PATH; 15 minutes at most; a failure is adapters.R10's; the
  manifests are written last), and checked there. The flat install from before
  sets (`<data>/acp/node_modules`) is
  left as it is. A failed install or check removes only that new directory. A
  passing check moves the links: for an upgrade, `previous` to the old
  current directory, then `current` to the new one, then `retired` goes
  (its directory has outlived two switches); for a repair (the current
  directory does not read), `retired` to the old current directory, then
  `previous` when it named the same directory, and `current`, to the new
  one. A same-set check moves no link. Then it prunes again. No
  directory a link names is renamed, rebuilt or removed, so a stop at any
  step (a crash) leaves `current` naming a complete directory that passed
  its check, and the next run prunes what the stop left. Tests:
  `TestUpgradeSwitchesOnlyAfterTheCheck`, `TestRepairNeverRemovesALiveSet`,
  `TestCrashAtEachStepKeepsTheStablePath`, `TestOneRunAtATime`,
  `TestFailedCurrentCheckKeepsFailing`, `TestInstallNeedsNPM`,
  `TestSetBringsNoPlatformProgram`.
- adapters.R4: Status reads the current set and compares each harness CLI
  found on PATH with the version the set was checked with: `checked`,
  `unverified` (newer: a hint, never a block), `older`, `unknown` (no
  version read) or `not found`. Its one line names the set, its package
  versions, each CLI and its state, and a build whose set differs ("run
  cuejack adapter upgrade"); without a set it says "run cuejack setup".
  `adapter status`, `service status` and the setup read (setup.R6) show
  this line. A CLI of the set also carries `adapter`, its adapter
  package's version. Tests: `TestStatusComparesCLIVersions`,
  `TestSetupInstallsAndRepeatsAsACheck`.
- adapters.R6: Rollback (`Store.Rollback`, `cuejack adapter rollback`)
  holds the same lock as an upgrade. It needs a previous set that reads
  (else it fails and changes nothing), runs the upgrade's check on it
  (cli.R52), and only when the check passes moves the links in an order
  that leaves a link on both directories at every step: `retired` to the
  directory that was current, then `current` to the checked previous
  directory, then `previous` to the directory that was current (or
  `previous` removed when that directory does not read); then it prunes.
  A failing check leaves the links as they were. A rollback to a set
  other than the build's says that `setup` and `adapter upgrade` switch
  to the build's set again. Tests:
  `TestRollbackSwitchesBackAfterTheCheck`, `TestRollbackFromABrokenCurrentKeepsTheFallback`,
  `TestFailedCurrentCheckKeepsFailing`.
- adapters.R9: `adapter status` and `setup` (step 3) name each adapter
  command of `<state>/profiles.json` that resolves (after `~` expansion
  and symlinks, `Store.Locate`) outside `<data>/acp/current`: a profile
  that sets its own `adapter`, and a providers entry (status only; setup
  already names a providers entry it leaves). A profile filled from its
  entry is that entry's case. Each line names the command, the npm
  package above the resolved file (`name@version`, or `not found`) and
  the fix, chosen from the parsed file. For a profile: "Remove `adapter`
  from profile NAME; providers.H supplies the current set." only when an
  explicit providers entry of its harness resolves inside the set (host.R19
  fills a gap only from an explicit entry) and the profile's adapter has
  no `env` to lose; otherwise "Set profile NAME's adapter command to PATH."
  with the set's exact `Store.Command`, its other keys kept. For an entry:
  the `Store.Command` path. Such a command still works: the line
  says it is outside the set, not that it is wrong. Nothing edits
  profiles.json. Status JSON carries `outside`; a file that does not load
  fails status and is setup's step 4 failure. Tests:
  `TestProfilesOutsideTheSet` (no entry, entry inside, entry outside;
  each fix applied must load and run from the set),
  `TestSetupInstallsAndRepeatsAsACheck`.
- adapters.R10: One `npm ci` is bound to 15 minutes. Its output is never
  read: with the owner's login environment (cli.R110) it can hold a
  secret, such as an authenticated proxy URL. A failure's error holds
  only typed facts: how npm ended (the bound, from the context's cause,
  with the time it ran and "the cause is usually the network or a
  missing proxy"; the parent's cancel with its cause; or the exit
  status; for the bound and the exit status also what to do,
  `InstallAdvice`: "check the network or HTTPS_PROXY, and run the command
  again"; or a start failure with its path error), then the fixed
  sentence "npm's own log of the run is in npm's log directory (npm
  config get logs-dir; by default ~/.npm/_logs)". npm gets no
  `--logs-dir`: the log's place, retention and permissions are the
  owner's npm configuration. A start failure keeps its path: a path of
  an executable or of HOME is not a secret, every Cuejack command names
  paths in its errors, and hiding it would remove what the owner needs
  to fix the start. The new set directory is removed. Tests:
  `TestNPMFailureShowsNoOutput`,
  `TestAdapterUpgradeFailureHidesLoginSecret`.

- adapters.R12: `Status` also takes rows of attached integrations
  (`CLI.Attached`, harness.R88): their `CheckedWith` comes from the
  integration's declaration, not from the set, and their state is the
  same comparison. The line names each as `attached <integration>` when
  it is checked, unverified or older, and says nothing of one whose
  version is unknown or not found; `adapter status` prints a newer
  attached CLI as a hint, never a block. When the declarations are
  refused (harness.R84), the attached rows are missing and
  `attachedError` and the line say why; the command still answers.
  Tests: `TestStatusComparesAttachedIntegrations`,
  `TestRefusedDeclarationIsAStatusError`.

- adapters.R13: A hosted harness that is its own adapter (harness.R94)
  is outside the set: `adapter status`, `service status` and setup find
  its CLI by its plugin's anchor command (harness.R96) after the set's
  harnesses, and compare it with the anchor's `CheckedWith` (`CLI.Own`),
  not with `harnesses.json`; its line reads as a set harness's (`; CMD
  VERSION checked`, `unverified (checked with V)`, `not found`, or the
  version alone when the anchor has none). Its profiles are never named
  outside the set (R9). The set's check (`verifySet`) does not run it.
  Tests: `TestStatusComparesOwnAdapterHarnesses`,
  `TestSetupWritesAnOwnAdapterEntry`.
- adapters.R14: Setup's step 3 writes a providers entry for each such
  harness found that has none: `{"path": BINARY}` with no adapter
  (host.R95 computes the command), and says `added (adapter its own,
  path P)`; a repeat finds it current; an owner's other entry stays as
  written (cli.R54). Test: `TestSetupWritesAnOwnAdapterEntry`.

- adapters.R16: A rollback pins the store (`pinned` beside the links, written under
  the store's lock before the switch); an upgrade that a person asks for takes the pin
  away when it succeeds. `Upgrade.Unasked`, the daemon's own (cli.R143), leaves a
  pinned store (a mark that cannot be read counts), one without a set and one whose set does not read. The mark is in the
  store because each state directory of a HOME uses the same one. npm runs in its own
  process group, which ends with it. Tests: `TestPartsFollowAnUpgrade`,
  `TestCancelledNPMLeavesNoChild`.

## Code map

- `internal/adapters/adapters.go`: the embedded set, its checks and version
  comparison.
- `internal/adapters/store.go`: the store, links, staging, prune, `Upgrade`
  and `Rollback`.
- `internal/adapters/status.go`: `Status` and its line.
- `internal/adapters/locate.go`: `Locate` and `Outside` (R9); the CLI
  reads profiles.json for it (`outsideAdapters`, `internal/cli/adapter.go`).
- `internal/adapters/set/`: the embedded files.
- The CLI side (finding CLIs, the discovery check, setup) is in
  `internal/cli/adapter.go` and `internal/cli/firstrun.go` (cli-setup.md).
