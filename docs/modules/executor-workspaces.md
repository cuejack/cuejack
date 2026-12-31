# Executor driver: workspaces

## Purpose

How the driver creates or checks a context's worktree before its host runs
and cleans up a workspace after the last of its contexts closes. Part of the
executor module; its purpose, other rules and code map are in executor.md.

## Rules

- executor.R7: A context's worktree exists before the host spec names it as
  the session's cwd: after the incarnation commits and before
  `host.Prepare`, the driver creates or finds it (worktree.R2) and records it
  ready with its identity, one session of a workspace at a time (later ones
  verify the recorded identity). A directory is used as it is. Before each
  new turn (never a resend, which its host may already hold) the driver
  checks the worktree is still the recorded one. If creating or checking
  it fails (say its directory is missing), that turn fails before
  any host receives it, with a `daemon` result naming why (task.R38), and
  the reason shows on the context; nothing recreates or repairs it. A
  resent attempt whose directory went missing is refused by the host
  before its intent (host.R4) and fails the same way. Work of a disabled
  profile stays submitted. A relaunched host starts regardless, for recovery. A closing
  session without a spec never ran a host and is closed directly. Tests:
  `TestWorktreeLifecycle`, `TestWorktreeCreationFailureFailsTask`,
  `TestWorktreeMissingFailsTurn`, `TestPendingAttemptAfterWorktreeDeleted`,
  `TestCreateThenDelegateWorkerAndReviewer`.
- executor.R8: When every context that uses a workspace has closed (every
  task ended, executor.R1's close), the driver first claims the workspace
  (task.R60), so no context can join it, and only then checks the hosts of
  the sessions the claim returned. While one still runs (its host is still
  stopping) it touches nothing and keeps the claim; a later pass checks
  again. It decides from the workspace the claim returned, never the listed
  one. Once none runs it cleans up the worktree (worktree.R3; with the
  owner's force, worktree.R10), with the repository's default base read from
  the ledger then (service.R51), or records a directory workspace `closed`,
  removing nothing, and records the outcome once. A context closed while
  another still uses the workspace leaves it as it is. Task and context
  views report kept work. A joined workspace is only verified at launch
  (worktree.R2). A session that is open in a worktree without joining its
  workspace keeps it (worktree.R34; `Options.Sessions`, the daemon's
  service.R239). Tests: `TestWorktreeLifecycle`,
  `TestWorktreeCleanupKeepsWork`, `TestWorkspaceSharedByReviewer`,
  `TestCleanupWaitsForTheHostOfALateJoiner`,
  `TestOwnerForcesAKeptWorkspace`, `TestOpenSessionsKeepAWorktreeFromEveryClose`,
  `TestDaemonKeepsTheWorktreeOfAnOpenSession`,
  `TestDirectoryWorkspaceClosesAndRemovesNothing`,
  `TestLateJoinCancelsAForcedRemoval`,
  `TestWorktreeBranchMergedIntoDefaultBase`.
- executor.R19: Only a worktree `Ensure` created (worktree.R19) runs its
  setup script, under the workspace's lock, after the `.worktreeinclude`
  copy and before the host spec, so the first turn starts after it and the
  workspace's other contexts wait for it. The driver reads the script once
  (worktree.R17, R21), records the workspace ready with the setup and its
  source as it starts (task.R97), starts its supervisor (worktree.R20) with
  the host environment in `<state>/workspaces/<workspace id>/` and waits
  (R20). A supervisor that does not start is a `failed` setup ("the setup
  supervisor did not start", its log's end as the tail). A failure never
  fails the task or the creation; the first turn still runs. A daemon stop
  during the wait records an outcome it read, starts no host and fails
  nothing; the supervisor goes on. Each context's first turn says the
  outcome, after the referenced reports, naming the script by its source
  ("the committed .cuejack/worktree-setup", "the main checkout's
  .cuejack/worktree-setup"; a setup without a recorded source says only the
  file): on success one line ("Worktree setup: the committed
  .cuejack/worktree-setup ran before this turn and succeeded in 2.1s.");
  otherwise what happened (exit code, did not run and why, time limit,
  stopped and why), the log's last lines fenced with its path, and "What it
  sets up (for example, dependencies) can be missing. If your work needs it,
  run the committed .cuejack/worktree-setup yourself in the worktree root."
  Tests: `TestWorktreeSetup`, `TestWorktreeSetupFailure`,
  `TestWorktreeSetupNone`, `TestWorktreeSetupFromMainCheckout`,
  `TestWorktreeSetupSharedRunsOnce`,
  `TestWorktreeSetupShutdownStartsNoHost`,
  `TestWorktreeSetupStartFailure`.
- executor.R20: The wait (`awaitSetup`) polls `CheckSetup` and records the
  outcome the supervisor wrote: `ok`, `failed`, `timed_out` (the
  supervisor's 15 minute bound, which kills the group) or `stopped`. When
  no task of the workspace wants a turn (`SetupWanted`: a cancel or a
  close) it asks the supervisor to stop once (`StopSupervisor`); it is
  `stopped`, "no task of the workspace wants it any longer (canceled)". A
  daemon crash or restart does not interrupt a setup: before its first
  pass the driver waits, under the workspace's lock, for each setup
  recorded `running` and records its real outcome (a session that
  launches there waits for the same lock, and one that finds it still
  running waits again); a deploy restart during setup only delays the
  first turn. A supervisor gone with no
  result: if the script's group is gone or never started, the setup is
  `interrupted` ("the setup supervisor stopped; the script's process
  group has ended"), never run again, and the
  turn starts. Else nothing is signalled: the setup stays `running` with
  the reason as its detail (task.R98), the step fails without failing
  the turn and retries with backoff, the task stays submitted with no
  attempt, and the context shows `setup running: its supervisor was
  stopped, and the script's process group N still runs; …` until the
  owner stops that group or cancels the task. Tests:
  `TestWorktreeSetupTimeout`, `TestWorktreeSetupCanceled`,
  `TestWorktreeSetupSurvivesDaemonCrash`,
  `TestWorktreeSetupSupervisorKilled`,
  `TestWorktreeSetupSupervisorKilledGroupGone`,
  `TestWorktreeSetupShutdownStartsNoHost`.
- executor.R21: The wait for the supervisor's ready (worktree.R20)
  ends with the daemon's stop: `ensureWorktree` returns the stop and the
  setup stays `running`, so no host starts and the next driver's check
  settles it: a late supervisor runs it and the driver records its
  outcome, or the check finds no supervisor and writes `interrupted`
  first, and the late supervisor then runs nothing. After the 10 s
  deadline with no ready, the setup also stays `running` and the wait
  of executor.R20 settles it; it is never recorded failed while its
  supervisor may live. Tests: `TestWorktreeSetupStopBeforeReady`,
  `TestWorktreeSetupCheckBeforeALateSupervisor`,
  `TestWorktreeSetupReadyDeadline`, `TestWorktreeSetupStartFailure`.
- executor.R16: When the driver starts, before its first pass, and in each
  pass that has a workspace to clean up, it records as removed the kept
  workspaces whose directory and branch no longer exist (task.R64,
  worktree.R9); it removes nothing. Test:
  `TestKeptWorkspaceRemovedOutsideCuejack`.
- executor.R58: A branch the cleanup kept for commits the base lacked
  (worktree.R29) is recorded with the cleanup (task.R238), with the
  repository and its identity that Clean saw under the repository's
  lock, and looked at
  again (`LookAgain`, worktree.R30): at the driver's start, in the
  background, for every repository, and after each worktree cleanup the
  driver records, for that cleanup's repository only (by its key,
  worktree.Repository), skipping the workspace it just recorded. Each
  look reads the newest 64 that wait (`BranchLooks`); there is no timer.
  A deleted branch, or one gone, moved, symbolic or checked out, ends the
  wait (`BranchLooked`); one still unmerged, or that git cannot check,
  waits for the next look. Looks run one at a time, so two never settle
  one branch. Test: `TestKeptBranchLookedAgain`.
- executor.R38: A worktree that the check before a turn finds unusable
  stores its reason (`Workspace.Detail`, the `worktree.unusable` event)
  and logs it as git's command and exit code (worktree.R23), never git's
  stderr; a repaired repository clears it at the next turn. Test:
  `TestWorkspaceTroubleKeepsNoGitText`.

## Code map

`internal/executor/workspaces.go`: worktree creation and its setup before launch, cleanup after close.
