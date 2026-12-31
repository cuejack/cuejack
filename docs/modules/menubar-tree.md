# Popover workspace tree

## Purpose

How the popover and the iOS app group agents: the
repository and workspace order, group names, and the one Other section for
every row that belongs to no workspace group. Labels, rows and styles are in
[Popover presentation](menubar-presentation.md); counts and the unverifiable
fold in [Menu bar](menubar.md) (menubar.R12).
Paired machines in the tree (the machine filter and the full view,
R43, R44) are in [Paired machines](menubar-tree-machines.md).

## Rules

- menubar.R17: In each repository, existing main-checkout rows come
  first. A local or directory row is in main when its `inMain`
  (status.R22) is set: the daemon that owns the row read it from its
  own checkout's `.git` metadata (symlinks resolved, file identity, so
  an alias counts), never from the common-dir path shape; the menu bar
  reads no files for it (R50). A repository is named by its observed
  main checkout's basename when there is one. A
  repository has at most one main row: the first local row at the
  checkout, else the first directory row there; every other row in main
  puts its agents under it once each, in incoming order, after main's
  own, and an agent of a row below the checkout ends with `· in
  <relative path>`. Only `worktree` rows become indented children, with a
  thin muted tree guide: one continuous trunk from the parent to the last
  child's elbow, past expanded agent rows and collapsed children (the
  popover: render.cjs measures it), in a stable order: by state group,
  most urgent first (needs you, then working, then the rest), a
  worktree's group being its most urgent agent's glow (R60); inside a
  group by the status's `seq` (task.R75), newest first, then stable
  identity. Activity times never reorder them: a worktree moves only
  when its group changes. The iOS app orders the worktrees of an
  orchestrator's opened tree by the same rule, from the executors shown
  there. Other
  directory and local rows stay flat after the children, in their
  incoming order. Repositories with no main checkout and plain-path
  groups stay flat in incoming order; never invent a main row. The page
  renders this order as Home (menubar.R111): a project folds as a whole,
  and worktrees are branch cards with no disclosure of their own. An idle agent with only queued open tasks shows
  `queued`; terminal tasks do not block that label, and working, owner
  needs and unknown roster status keep precedence. Roster status and
  known-live counts stay as they are.
  Tests: `TestPresentationWorkspaceTree`,
  `TestPresentationQueuedAgentDeliveryWord`, `TestWebWorkspaceTreeDisclosure`,
  `TestPopoverPresentationFixture`, `TestReviewerDirectoryInGitRepository`,
  `TestWebDirectoryInGitRepository`,
  `TestReviewerSeparateGitDirMain`,
  `TestPresentationDirectoryWorkspaceInMainCheckout`,
  `TestReviewerMainCheckoutAliases`.
- menubar.R50: One source for the main checkout: the grouping of R17 and
  R43 reads only the status's `inMain` (status.R22), for this machine
  and every paired machine alike, and never this Mac's files. A paired
  machine's tree is grouped by its own daemon's field, its paths absent
  here; shown as its own projects (R111), its worktrees nest under the
  main checkout as a local one's do. A view without the field (an older
  daemon) shows its groups flat, with no file read. Tests:
  `TestPresentationGroupsWithoutFileReads` (a real main checkout on disk
  in a view without the field stays flat), `TestMachineTreeFromInMain`,
  `TestWebMergedMachines`.

- menubar.R29: A repository group with no main checkout and the kind
  `directory` (status.R15) is named, with its rows named by
  path, by a readable path: a temporary folder (the process's own,
  `/var/folders/*/*/T`, `/tmp`, `/var/tmp`, also below `/private`) is
  `temporary folder`, a path below one `temporary folder/<rest>`; else the
  path with home as `~`; `<rest>` and a path keep at most their last two
  components after `…` (`temporary folder/…/coldstart/work`). Git
  repositories and groups without a kind keep their names (menubar.R17).
  Tests: `TestPresentationReadableRepositoryNames`,
  `TestWebTidyWorkspaces`, `TestPresentationDirectoryOtherPlace`.
- menubar.R30: Status `notCovered` is the bottom footnote (R100), except
  a text whose `unlisted` entry names no shown unknown session. Full reasons
  and commands remain unchanged. An item's summary and short reason come
  from the entry its `line` links (typed `harness`, `places`,
  `morePlaces`, `reason`, status.R16), never from parsing the text; a
  text without an entry shows its first sentence. Tests:
  `TestPresentationNotChecked`,
  `TestPresentationNotCheckedOnlyWhenItMatters`,
  `TestWebTidyWorkspaces`.
- menubar.R31: Replaced by menubar.R262 (2026-12-23): `unheard` in place of
  `probablyEnded`. Sessions that went quiet (R258, R262, R263) are in
  [menubar-quiet.md](menubar-quiet.md).
- menubar.R40: `other` carries the flat Lobby's actual session rows (R96),
  with handle, label and readable place. Their full tree identities remain
  available for details and are marked `other: lobby` to avoid duplicates.
  Unknown observations do not move a workspace row. Not-checked texts are
  separate footnote data. Tests: `TestPresentationOtherSection`,
  `TestPresentationDirectoryOtherPlace`, `TestListSections`,
  `TestWebOtherSection`, `FinalFence.otherSectionRows`,
  `ProjectContextTests.projectContext`, `ReadTests.statusOtherSection`.
- menubar.R41: A session without a directory is a Lobby row with no repeated
  no-directory badge or explanation; its original facts remain in detail.
  Tests: `TestPresentationOtherSection`, `TestWebOtherSection`.
- menubar.R42: Two kinds of rows stay in their workspace, never in the
  Other section, on every surface (the popover and the iOS app), from one
  presentation path:
  - the row of a load before its session (`unbound`, roster.R33), placed
    by its cwd, `inert`, with no tag and no text (it is no error: Codex
    names its thread only at a turn), also when it is old (it never folds
    as probably ended). Its second line is only its launcher in the
    popover and its project context (`cuejack · main`) in the iOS app,
    as for other rows there; its glow is calm (R60). An inert row offers no action on any surface: it opens
    nothing (no roster detail, no conversation), and has no Hide and no
    message; `inert` alone drives this and the calm glow. A load whose
    child named no cwd is in the Other section as `no directory`, detail
    "The session names no directory" (R41), and stays inert there: every agent-row path of a
    surface honors `inert` (in the iOS app one row view, `AgentLink`, serves
    the workspace list and the Other section).
  - a `background` session (roster.R34), with the short tag (`tag`) `in
    the background`: it
    is loaded and idle, not the one in front of its host, so it stays with
    its workspace and keeps its actions.
  Tests: `TestPresentationLoadAndBackgroundRows`,
  `TestPresentationUnplacedLoadStaysInert`,
  `TestWebWorkspaceTreeDisclosure`,
  `FinalFence.inertLoadRowsOpenNothing`,
  `ReadTests.statusRowTagAndInert`.
- menubar.R45: An executor with `asleep` (status.R19) stays in its
  workspace with all its actions. It adds nothing to needs-you and no
  notification: a sleeping executor needs nothing from the owner, and a
  message wakes it. Test: `TestPresentationAsleepExecutor`.
- menubar.R59: Asleep is a calm state, not a tag: an asleep idle row's
  `displayState` is `asleep` (also in place of "idle 3d", which stays
  dimmed); its words are for VoiceOver and the detail only. An idle row
  held awake past its window (`awake`, executor.R47) keeps its idle state
  and glow and adds why to the same words: `idle · awake: 1 background
  process` (also after "idle 3d"); a kind without words (`harness`,
  host.R91) adds nothing. The phone shows an executor's
  `displayState` as its conversation screen's subtitle and in its row's
  VoiceOver words, so it needs no change of its own. Test: `TestPresentationAsleepExecutor`.
- menubar.R60: The Aurora (amended 2026-12-16: only a live thing moves; the
  working light turns again). Each agent row's
  `glow` is its state at the avatar's edge, with stopped text as the
  exception (R80): `working` the green-cyan light (a conic gradient of
  `live` into `glow` on about two thirds of a 32 px disc, blurred) that
  turns once in 2.6 s, `needs-you` a still 1.5 px gold ring, `idle` a still 1 px
  `border` ring, `calm` (queued, background, not bound yet, whatever its
  status) a still `sep` ring, `off` (stopped, gone, closed or dimmed,
  R26) none and the row dimmed, `none` (asleep, unverifiable) nothing.
  Every glow sits behind the opaque 24 px avatar: only the part outside
  it shows, and an orbit's planets and the moon stay above it.
  The turn pauses while the popover is closed (the native side calls
  `cuejackShown`; opening renders it again on the clock) and stops while
  the scroll view does not show the row (an IntersectionObserver marks
  it `away`); back in view it starts where the clock and its key place
  it (R63). Under Reduce Motion the light stands still, no rotation; so
  does every working light of a view that is not current (a failed or
  slow read keeps the old view), the Connected rows too; an
  unreachable machine's stale rows have none. The right column keeps only a paired
  machine's source tag. Tests: `TestPresentationGlow`,
  `workspace-tree.test.cjs`, `make menubar-shots` (render.cjs: turns,
  stops away and comes back on the clock, keeps its place over a
  refresh, pauses closed, still under Reduce Motion and in a view kept
  after a failed read; shots `aurora-working-*`), `aurora-check.cjs`
  (render.cjs and home-render.cjs: in each place, an agent row, an
  orbit's center, a Connected row, with each glow, the avatar's inner
  square has the same pixels with and without the light, and the light
  shows around it).
- menubar.R61: An asleep row has no glow and no text for it, only a
  small gray moon at the avatar's lower right corner. Tests:
  `TestPresentationGlow`, `workspace-tree.test.cjs`.
- menubar.R63: Breaths and turns are out of step. Each one's phase
  comes from a stable hash of its key (FNV-1a, then a murmur3
  finalizer): an agent's handle for its Aurora's turn (2.6 s, `--td`), a
  task card's task id for its breath (the one breath's 2.4 s, `--bd`,
  menubar.R212). The renderer sets a negative delay that places it where
  the wall clock and its phase say, so a refresh never shifts its phase;
  a light that comes back into view is placed the same way.
  Tests: `workspace-tree.test.cjs` (hash stability and range, phase kept
  over a refresh), `make menubar-shots` (render.cjs: within .03 turn of
  the clock after 1.3 s away and after a refresh).

## Code map

- `internal/ownerview/presentation.go`: `present` (groups, the No directory
  group last) and `other` (the Other section).
- `internal/menubar/model.go`: `shapeMachines` (R43, R44).
- `internal/menubar/web/index.html`: `sources` (the selected machines'
  trees), `home` (menubar-home.md), `otherSection`, `machinesBar` (the
  filter), `remoteNeeds`; the phone app's SessionsView.swift
  shows the same rows.
