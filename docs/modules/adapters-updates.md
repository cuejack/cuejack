# Adapters: updates and the release preflight

## Purpose

How a new adapter set is reviewed and accepted, and how a release checks
its pins against npm's latest versions first. Part of the Adapters
module; its purpose, other rules and code map are in adapters.md.

## Rules

- adapters.R7: Follow the latest stable releases of both official adapters
  (the owner, 2026-10-31), not of the ACP SDK (the owner, 2026-12-23): each
  adapter brings the SDK version it names, and the lock records it. Each
  update still uses the exact manifests and lock of R1, source and protocol
  review, synthetic tests, and separately authorized harness acceptance
  before recording its `checkedWith` versions. `adapter upgrade` still
  installs this build's set, never an unreviewed npm `latest` at runtime.
  Tests: `TestBuildSetIsPinned`, `TestStatusComparesCLIVersions`.



- adapters.R15: An install says one line before npm starts (what, about how
  large on disk (90 MB), that it takes minutes) and, every 20 s while npm runs, for how
  long it runs and how much is in the new directory (`Upgrade.Progress`). npm's
  own output is never read or shown (adapters.R10). A run that installs nothing
  says nothing of this. When that size is the same for 2 minutes, one line,
  once an install, says "nothing new for 2 minutes. A slow network can do this.
  If it goes on, stop with Ctrl-C, " and the advice of adapters.R10. Nothing acts
  on it: a mirror that gives a package only when it has all of it looks the same
  as a download that stopped, and an install behind one is healthy (2026-12-25). npm itself ends a download that stopped after its
  `fetch-timeout` (5 minutes by default), without another try; a second run takes
  the packages that arrived whole from npm's cache. Tests:
  `TestInstallShowsItsProgress`, `TestQuietInstallIsLeftToRun`,
  `TestInstallSaysNothingNewOnce`.


## Code map

- `internal/adapters/set/`: the embedded files.
