# Worktree: setup script

## Purpose

Prepare a new context worktree with what a clean checkout lacks and
`.worktreeinclude` does not bring (generated code, or `node_modules` where the
volume cannot clone, worktree-include.md): the repository's shell script
`.cuejack/worktree-setup`, committed or, for a
repository that keeps tool files out of git, an ignored copy in the main
checkout, which the daemon runs once in each worktree it creates, before
the first turn. Part
of the worktree module; the other rules and code map are in worktree.md.
Decision: "Worktree setup: a committed script the daemon runs before the
first turn" (2026-10-21). The ledger record is task.R97 and R98; when the
driver starts and waits for it, executor.R19 and R20.

## Rules

- worktree.R17: `ReadSetup(repo, commit)` reads the script as the
  workspace's base commit has it (`git ls-tree -l --full-tree <commit> --
  .cuejack/worktree-setup`, then `git cat-file blob`): an uncommitted or
  edited copy of a committed script in the main checkout, and a copy from
  `.worktreeinclude`, never count, and no delegate argument can name a
  command. No path there is none: the main checkout's ignored copy may
  run (R21); without it, `""` without a reason. A symbolic link, a directory or a
  submodule, a file over 64 KiB, an empty base commit or a git error is a
  reason (`.cuejack/worktree-setup is over 64 KiB; it is not run`), never
  a script. A regular file runs whatever its mode: no exec bit is needed.
  There is no owner trust step: a worktree is a fork of the code, which
  already runs the repository's `post-checkout` hook (worktree.md).
  Tests: `TestReadSetup`, `TestWorktreeSetup`.
- worktree.R18: `RunSetup`, inside the supervisor (R20), runs `/bin/sh -c
  <script>` (`$0` is `.cuejack/worktree-setup`) in the worktree's root,
  never a subdirectory, in its own process group, behind a release gate:
  the group's leader reads one line on stdin and execs the script
  (keeping its group) only when the line is exactly the release token;
  end of file or any other line exits 125 and runs nothing. `Started`
  records the group id first; only then is the token written and stdin
  closed, so the script's stdin reads end of file. When `Started` fails,
  the group, which has run nothing, is killed and the run fails with
  "cannot record the script's process group, so it was not run: …". Its
  environment is the executors' (nothing removed), with
  `CUEJACK_SOURCE_CHECKOUT` (the main checkout, else the checkout the
  worktree was created from), `CUEJACK_WORKTREE` and `CUEJACK_BRANCH`,
  which replace inherited values. stdout and stderr go to one log file
  the caller names, outside the worktree; it keeps its last 4 MiB
  (rewritten with a first line `[cuejack] earlier output cut…` when it
  reaches twice that) and ends with a line that says how the run ended.
  The timeout (`SetupTimeout`, 15 minutes; the caller may shorten it)
  and the end of ctx kill the whole group with SIGKILL while its leader
  is unreaped; the script's own exit also kills what it left in its
  group, and the log waits at most 2 s more for output held by a process
  that left the group. The result is the exit code (-1 for a signal),
  timed out or stopped, a start error, the duration and `LogTail`: the
  log's last 20 lines, at most 2 KiB, cut on a rune boundary. Tests:
  `TestRunSetup`, `TestRunSetupKillsTheGroup`,
  `TestRunSetupWaitsForTheGroupRecord`, `TestWorktreeSetup`,
  `TestWorktreeSetupGroupStoppedAtExit`.
- worktree.R21: When the base commit has no script (no path: a path it
  has ends the choice even when its blob is empty or only newlines, which
  runs nothing; a reason there stays the reason), `ReadSetup` reads the main checkout's
  `.cuejack/worktree-setup` with the trust boundary of `.worktreeinclude`
  (worktree.R15): the main checkout is the one R15 finds (`MainCheckout`),
  whichever checkout the delegation came from, and none (a bare
  repository, a separate git dir) is no script; a git error while it
  looks for it is a reason. The copy counts only when `git check-ignore`
  (without `--no-index`) says the main checkout ignores it; a missing,
  tracked, staged or not ignored file is no script, without a word. An
  ignored one that is a symbolic link, has a link or a file on its path,
  is not a regular file or is over 64 KiB is a reason (`the main
  checkout's .cuejack/worktree-setup is over 64 KiB; it is not run`). The read
  (shared with R15) opens it through an `os.Root` of the main checkout,
  so a link swapped in after the checks is never read through (`path
  escapes from parent`); the opened file must be the one `Root.Lstat`
  saw, with the same size and time (ext4 gives a new file a removed one's inode), else `it changed while it was read`; it stops at the bound. These
  guard against a change during the read, not against other processes of
  the account. A committed script always wins.
  The driver reads the bytes once, when `Ensure` created the worktree,
  and gives them to the supervisor (R20); nothing reads the file again.
  `ReadSetup` says the source of the script or reason
  (`SetupFromCommit`, `SetupFromMainCheckout`), which the ledger records
  (task.R97) and the summary and the first turn say (executor.R19). The
  copy is not put in the worktree: the script runs in the worktree's root
  (R18), and the first turn names the main checkout's copy. Tests:
  `TestReadSetup`,
  `TestReadSetupFromMainCheckout`, `TestReadSetupEmptyCommitted`,
  `TestReadSetupSwapAfterChecks`, `TestWorktreeSetupFromMainCheckout`.

- worktree.R19: `Ensure` returns `Created` (with the `.worktreeinclude`
  report, worktree.R15) only when it ran `git worktree add`; a worktree it
  finds, recorded or left by a crash before its identity was recorded,
  returns nil, so its setup never runs again. The executor's own uses of
  a ready worktree verify it (worktree.R2) and never read the script.
  Tests: `TestInclude`, `TestIncludeNothing`,
  `TestWorktreeSetupSurvivesDaemonCrash`.
- worktree.R20: The setup runs under its own detached supervisor, as a
  session runs under its host: `cuejack __setup --dir
  <state>/workspaces/<workspace id>` (a hidden subcommand). `StartSetup`
  writes `setup.json` (script, worktree, source checkout, branch,
  timeout) atomically, starts the supervisor in its own session (stdin
  closed, stderr to `supervisor.log`) with the executors' environment,
  and waits until it writes `ready` on stdout. The wait ends with the
  caller's context (its error) or after 10 s (`SetupStartWait`; nil: the
  supervisor may still start, and `CheckSetup` settles it). A supervisor
  that exits without ready and without a result is a `StartError` whose
  `Tail` is the end of its log. A waiter that gave up does not kill it
  (SIGPIPE is caught; the script gets the default). `Supervise` takes an
  exclusive close-on-exec flock on `setup.lock`, waiting while a check
  holds it, so no descriptor goes to the script; a result already
  present ends it at once, so a setup never runs twice. It writes its
  pid into the lock file, says ready, and runs the script (R18), writing
  the group id to `setup.group` atomically before the gate lets the
  script run; a failed write is a `failed` outcome, and the script never
  ran. It writes `setup.result` atomically: `ok`, `failed` (exit code),
  `timed_out` or `stopped` (SIGTERM), with the duration and the log's
  tail, only after the script's leader exited and its group was killed,
  then exits. It never touches the ledger. `CheckSetup(dir)`: a held lock
  proves the supervisor lives (`Running`, with its pid). A free lock is
  taken for the check, so no supervisor starts meanwhile: a result is the
  outcome. Without one the supervisor died; the check never signals a
  recorded group. No group recorded (no command ran) or a group
  `kill(-group, 0)` says is gone: the check writes the result
  `interrupted`, and a supervisor that starts later runs nothing. A group
  that still exists: `Held`, with its id. `StopSupervisor` sends SIGTERM
  to the lock file's pid only while the lock is held. Tests:
  `TestSuperviseAndCheck`, `TestCheckSetupAfterTheSupervisorDied`,
  `TestWorktreeSetupSupervisorKilled`,
  `TestWorktreeSetupGroupStoppedAtExit`,
  `TestRunSetupWaitsForTheGroupRecord`,
  `TestWorktreeSetupStopBeforeReady`,
  `TestWorktreeSetupCheckBeforeALateSupervisor`,
  `TestWorktreeSetupCanceled`, `TestWorktreeSetupSurvivesDaemonCrash`.

The boundary: Cuejack tracks the setup's process group. The supervisor
stops the group at the script's exit, at the timeout and on a stop; a
process that leaves the group (setsid, a daemon it starts) is outside
what Cuejack stops, the same as background processes an executor
starts, and is the script's responsibility. A supervisor killed with
SIGKILL while its group runs is the only case Cuejack cannot settle by
itself: the setup stays held, and the owner resolves it.

What the script makes in the worktree must be ignored by the repository
(`node_modules/` in `.gitignore`): untracked files keep a worktree at
cleanup (worktree.R3), ignored ones never do (worktree.R4).

## Code map

- `internal/worktree/setup.go`: reading the committed script or the main
  checkout's ignored copy, the run in
  its process group, the bounded log and its tail, the main checkout.
- `internal/worktree/supervisor.go`: the detached supervisor, its files,
  starting it and checking a setup directory.
