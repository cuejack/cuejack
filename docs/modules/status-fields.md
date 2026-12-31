# Status snapshot: limits, devices and agent details

## Purpose

Optional, additive fields of the owner status snapshot: provider limits,
recently paired devices, an attached session's launcher, last-seen times, a
repository's kind, a row's place in the main checkout and the links of
Not checked texts. Part of the status
module (status.md).
The Home facts of tasks and workspaces (R31, R32, R33, R39, R40) are in
status-fields-home.md.

## Rules

- status.R11: A snapshot's `limits` are every recorded provider limit,
  cleared ones with what cleared them (limits.R3); a limit's change moves
  the mark. Test: `TestLimitsAreShownAndWarned`.

- status.R12: A snapshot's `devices` are the devices paired within a day
  and not revoked (rc.R6), newest first, at most 100: `id`, `name`,
  `pairedAt`, never a last use, so a device's own reads (which record its
  use) change neither the mark nor the revision. The mark moves with a
  pairing or a revocation; a device that turns a day old leaves at the
  next rebuild. The field is left out when empty. Test:
  `TestStatusShowsPairedDevices`.
- status.R13: An attached session also carries `launcher`, the app it was
  started from (roster.R19), left out when unknown. It changes only at a
  registration, so it keeps the revision stable otherwise (status.R6).
  Test: `TestLauncherRecordedAtRegistration`.
- status.R14: A session or joined conversation carries `lastSeen` (RFC
  3339), optional and additive: the latest time the roster records the
  daemon saw it, of its trusted observation's last activity, its waiter's
  last poll, its last Cuejack tool call (daemon memory) and its
  registration; left out when none is known. An executor has none. It
  only says when the daemon last saw the session, never that it is idle or
  ended, and changes no status or reason. It
  moves with every waiter poll, so it is outside the revision (status.R6).
  A connected agent's (roster.R5) is only its handle's last contact, which
  its row's line shows and which moves at most once a minute, so it is
  inside the revision: a new request reaches a waiting or resumed reader.
  More facts of a session, no judgment, all inside the revision:
  `processGone`, this read saw its process gone (claude.R116); `daySilent`,
  the `lastSeen` of an unverifiable one is over 24 hours before the read, so
  the day's end and a contact each change the revision; and, on a dormant or
  unverifiable or stopped one, `waitingMessages` (notices it did not acknowledge and
  owner's inputs not given to it) with `openTasks`, the count, from one read
  (`StatusWaitingWork`). A task is open by the ledger's own rule
  (`taskWaits`): also an ended one whose current attempt is uncertain. A
  closed context's task never counts, as the default task window (R4, without
  `closed`) leaves it out too: a record that its host sends after the close (uncertain, an approval, a
  question) stays readable on the task. A
  delegation to a paired machine is open until the pairing ended or that
  machine showed an end and a current attempt that is not uncertain; what it
  did not show counts. The `why` of a gone process says both counts. `hidden` says
  that the owner hid this session (roster.R58); the status still gives it, with all
  that waits for it. If the
  read fails, `workUnknown` is set, which counts as open work, and the rest
  of the status is whole.
  Tests: `TestStatusShowsLastSeen`, `TestLastSeenIsTheLatestRecordedSighting`,
  `TestConnectedAgentOnTheRoster`, `TestChannelConnectedLastRequest`,
  `TestStatusSaysTheProcessIsGone`, `TestStatusCountsWorkOnAPairedMachine`,
  `TestFailedWaitingCountBreaksNothingElse`, `TestWaitingWorkCountsTasksAndMessages`,
  `TestWaitingWorkCountsEachState`, `TestWaitingWorkLeavesClosedContextsOut`,
  `TestUncertainAttemptKeepsTheCallerOpen`,
  `TestDaySilentIsInTheRevision`.
- status.R15: A repository with a key carries `kind`, optional and
  additive: local rows use current checkout evidence (`IsGitCheckout` or a
  bare Git directory), not the key saved at registration. Recorded workspaces
  use `git` when the key is a Git directory (a `HEAD` file with
  `objects` and `refs` directories, read without running git:
  `worktree.IsGitDir`; ordinary, separate git dir, submodule and linked
  checkouts alike) or a worktree workspace is in it, else `directory`.
  Any positive Git evidence makes the repository Git; local Lobby placement
  still uses that row's current checkout. It is evidence, never a name shape.
  Tests: `TestStatusRepositoryKind`, `TestStatusGitInitAfterRegistration`,
  `TestIsMainCheckout`.

- status.R16: Homes the roster cannot list give one `notCovered` line
  per plugin and reason, never one per home: at most 4 lines per plugin
  (the last for every other reason). Each bound is measured on the whole
  text as EncodeJSON writes it, never on raw bytes (JSON escapes one byte
  up to six): one function, `fitText`, keeps a line within 2048 bytes. A
  line names at most 3 places, chosen while the line without its reason
  leaves 512 bytes for it; the other places are counted ("and N more
  places"). Then the reason is cut to its longest prefix on a rune
  boundary that fits, followed by the cut mark `…`. A short reason is
  fitted the same way within 80 bytes. So a plugin's lines are at most
  4 x 2048 encoded bytes, and each place in `unlisted` is one its line
  holds within that bound. `unlisted`,
  optional and additive, has one entry per such line with typed data
  only: `line` (its index in `notCovered`), `harness`, `places`,
  `morePlaces`, the short `reason` (harness.R56) and the `handles` of the
  shown sessions in those homes (the address as canonical JSON) whose
  status is `unverifiable` and not `dormant`: the sessions whose state
  the missing listing leaves unknown. An empty list means no shown
  session there; a text without an entry is not a home. The sentence is
  only in `notCovered`, so agents read it once. Owner clients hide a line
  with no handles (menubar.R30, rc.R28). A daemon before this shape
  (rc1-2790) sends entries with the text and handles only; a reader of
  this shape links none of them. An rc1-2790 reader of this shape links
  none either and shows each line with its first sentence. Any number of
  homes gives at most four lines per plugin, so the gaps keep the paired
  view within its bound (federation.R22). Tests:
  `TestUnlistedHomeNamesItsUnknownSessions`,
  `TestGapsKeepThePairedViewWithinItsBound`, `TestGapLinesAreBounded`,
  `TestGapLinesFitTheEncodedLine`,
  `TestCodexGapLineFitsItsEncodedBound`, `TestPresentationNotChecked`.
- status.R17: A task carries `sends`, optional and additive: how many
  messages its executor sent that the import bound to it
  (messages.R24), counted in the snapshot's task query; left out when
  none. A send writes an event, so it moves the mark (status.R6). The
  task view lists them (service.R60). Test:
  `TestWatcherSendsListedUnderTheTask`.
- status.R18: A working task in a routine's wait between runs
  (schedule.R22) has the routine's `waiting` line ("Next run at 15:00
  (routine 'NAME')." or "Final summary pending …"), read for the open
  tasks in one query; a hold of task.R84 gives its own line first. Test:
  `TestStatusShowsRoutineWait`.
- status.R19: An idle executor whose adapter sleeps carries `asleep`,
  optional and additive (roster.R37), read from the driver's sleepers
  when the snapshot is built. It is no ledger fact, so it shows at the
  next rebuild (at most 5 s, status.R6), and it is part of the revision.
  A working, waiting or unverifiable executor never carries it.
  `cuejack status` shows it after the state: `idle · asleep`. An idle
  executor that stays awake past its window carries `awake` instead
  (`kind`, and `count` where the kind has one; executor.R47), read the
  same way; the text is `idle · awake: 1 background process`, and plain
  `idle` for a kind without words (`harness`, host.R91), which the JSON
  keeps. The
  snapshot's `prewakes` (executor.R31), optional and additive, is read
  from the sleepers the same way, and left out of another machine's
  view. Tests: `TestIdleExecutorSleepsAndAMessageWakesIt`,
  `TestStatusShowsAsleep`, `TestReadPrewakesAndSleepsAgain`,
  `TestBackgroundProcessShowsWhyAwake`.
- status.R20: A snapshot carries `keepAwake`, optional and additive:
  the `setting` (`onPower` or `off`, local.R44; "" before the keeper's
  first successful read) and the `state` now:
  `holding`, `off`, `not supported on this system` or `failed: <reason>`
  (local.R45, R46), read from the daemon's keeper when the snapshot is
  built. It is left out without a keeper and on another machine's view
  (federation.R22). It is no ledger fact, so it shows at the next rebuild
  (at most 5 s, status.R6), and it is part of the revision. `cuejack
  status` prints `keep awake: off`, `keep awake: on power, <state>` (the
  state alone with no setting), and
  while it holds says the display still sleeps and a closed lid without
  an external display still sleeps; the menu bar's Settings show it as
  one read-only line, "Keeps this Mac awake on power" (with the same
  words, and the state when it does not hold), "Off", or "Keep awake"
  with the state when no setting was read, with no toggle.
  Tests: `TestKeepAwakeThroughTheDaemon`, `TestStatusShowsKeepAwake`,
  `TestWebSettingsShowKeepAwake`.

- status.R22: A local or directory workspace of a repository with a key
  carries `inMain`, optional and additive: its place in the
  repository's main checkout, read by this daemon from its own files
  (the snapshot's one observation of the path, status.R8: the path
  resolved through symlinks, the checkout holding the physical path
  found by worktree.R8's `Checkout` and compared by file identity with
  `IsMainCheckout`): `.` for the checkout itself (or an alias of it),
  else the relative path below it, so a symbolic link from outside into
  a directory of the checkout keeps its place; left out when the row is
  not in it, cannot be read or its observation is unknown. Worktree rows never carry it; they
  belong to the main checkout by their repository. It is bounded by the
  row's own path and travels unchanged in a paired machine's view
  (federation.R22), so every owner surface groups a machine's tree by
  that machine's own files (menubar.R17, R50). Tests:
  `TestStatusMarksMainCheckout`, `TestStatusSymlinkIntoMainCheckout`,
  `TestIsMainCheckout`,
  `TestMachineTreeFromInMain`, `TestReviewerDirectoryInGitRepository`.

- status.R30: One directory is one node. An agent whose checkout (the
  nearest directory with `.git`, else its directory) is the path of a
  workspace record not removed (worktree or directory, the first record
  at that path) is placed in that record, never in a second local row at
  the same path; a directory record without a branch takes the
  checkout's. So a directory promoted from Lobby (`workspace create
  --no-worktree`) shows once, with its sessions.
  Tests: `TestStatusListPlacement`, `TestStatusSamePathWorkspaces`.
- status.R38: A directory workspace outside every repository (its
  repository key is no Git directory) whose chain tasks (status.R33) all
  have one originator, and that originator has a session row in a
  project with a key, outside Lobby, is in that project, and its `title` is its
  directory's base name (decision "2026-11-17 — A scratch directory's
  card is its orchestrator's"). With several originators, or none with
  a row, it stays its own project; a directory workspace inside a
  repository is unchanged. A swarm in such a directory has no workspace
  record, only a Lobby directory (status.R27): that is in the project of
  the swarm's caller by the same conditions, while its agents are all
  members of swarms of that one caller, and is then not `lobby`. A
  session or another caller's swarm in the directory keeps it in the
  Lobby. So the menu bar and the phone show such a
  card under its orchestrator's project, named "c7-odd-tile", not as a
  project named by its temporary path (menubar.R111, rc.R183).
  Tests: `TestStatusDirectoryCardJoinsOriginatorProject`,
  `TestStatusSwarmFolderJoinsCallerProject`.
- status.R34: Every reader of the status reads it: the open prompts
  never make an answer pass its bound. A bounded reader gets the prompts
  that fit and each session's `promptsNotShown` (service.R158); the
  owner socket (the CLI; the menu bar, which shows the first prompt's
  title as the session's activity) has no bound and gets every prompt.
  Readers: the owner socket, the federation view, the phone's status
  stream and `status.read`, and the session conversation (rc.R244). MCP
  tools read no prompt: the status and the conversation are owner calls.
  The phone adds the count to its "N more waiting." line under the
  prompt card. A cut list is partial evidence: a prompt missing from a
  session's list with `promptsNotShown` above 0 may still wait. The app
  then drops its card and counts it in the "N more waiting." line (no
  new UI; a kept card would need a new state, as the app could not say
  whether it still waits). It makes no "No longer waiting" line from a
  cut list, and lists a cut session's prompt with an unconfirmed answer
  (sent, not confirmed; not sent) as still waiting; only a complete list
  or the Mac's own result (answered, settled) says a prompt left. An
  older app, which does not read the count, reads a cut list as
  complete: a prompt that was shown and then cut shows "No longer
  waiting" while it still waits. That needs more open prompts than a
  reader can carry; the app and the Macs ship together, and no
  compatibility layer is kept. Tasks are fitted by the same fit
  (status.R35).
  Tests: `TestStatusPromptsFitEveryReader`,
  `TestStatusPromptsFitEveryReaderManySessions`; AppModel
  `PromptModel.notShownCountsFromTheSourceShown`,
  `PromptModel.reviewCutDoesNotClosePrompt`.

## Code map

The code is in the files of status.md.
