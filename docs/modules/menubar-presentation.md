# Popover presentation

## Purpose

Local display text and the embedded menu bar popover. The service wire
snapshot remains intact; presentation does not change roster authority.
Native actions and notification policy are in [Menu bar](menubar.md).
The workspace tree's order, group names and the Other section (R17,
R29, R30, R31, R40, R41) are in [Workspace tree](menubar-tree.md).
Pairing, revoke and the direct address (R18, R46, R47, R48) are in
[Pairing and remote control](menubar-presentation-pairing.md).

## Rules

- menubar.R14: The role tokens of menubar.R207 and system font stacks only, but for the headings
  (menubar.R283). Monospace only for numbers, times, versions,
  commands, states and the uppercase eyebrow labels, set with letter
  spacing (menubar.R25). Every enabled small text keeps at least 4.5:1
  contrast on its background in both appearances. Repository captions show names, paths in tooltips.
  Workspace rows show a name, `worktree` for a worktree and the live
  count (empty with none; the unknown disclosure stays for visible rows)
  or Needs you. Agent rows show a harness avatar with its Aurora glow
  (R60), no state words except stopped (VoiceOver reads them), a name and a second line: `in <launcher>` when it has one (R21), then,
  joined by ` · `, activity on working agents or a needs-you reason; only
  the activity and the name truncate. Detail shows the launcher as
  "Started in". Names are the roster's shown names (`StatusAgent.Shown`,
  roster.R51): an unnamed agent shows its nickname. An agent named as
  the original workspace title, except a main-checkout session, shows
  its full profile, else readable harness name, plus the short model
  when known; never a role from profile tokens or session kind, or a
  guessed label. A main checkout row that would repeat the repository
  name shows its branch (else main); main custom titles stay intact;
  worktree rows use Name, else the path's basename; full title, branch
  and path stay in tooltip and detail. Dormant attached sessions with no
  open work are hidden from presentation only (R12), local row detail
  too. Workspace and agent rows open local detail from the current
  snapshot (full model, branch, path, kind, tasks); selection and
  unknown disclosure key on the ledger workspace ID or, for local rows,
  a stable repository/kind/path identity, never a shared path, refresh
  across polls and clear on removal. Known commands are humanised,
  unknown ones stay in task detail; a working row's step shows as given
  (R32). Tests: `TestPresentationLabelsActivityAndCounts`,
  `TestHumanActivity`, `TestPresentationOwnerReasonAndProfile`,
  `TestPresentationNamesMainCheckoutAndEmptyCount`,
  `TestUnnamedAgentFallback`, `TestWebSamePathWorkspacesAndIdleSession`,
  `TestWebDraftsFocusAndCheckedSurvivePolls`, `TestWebRestyledRows`.
- menubar.R15: Usage has the Tokens, Agents and Limits cards; the Limits
  page has one card per provider account (logo, name, plan tag, a caption
  only when it says something) and one line per window (name, bar with
  the 90% tick, percent) with a threshold warning icon; no footnote
  (amended 2026-11-20; the cards and the page are menubar-limits.md, the Tokens
  card menubar-usage.md). The
  source and age of a reading are the provider name's tooltip, with
  readable source names; the account identity is the caption when a
  provider has several accounts; paths stay sans and wrap rather than
  hide the identity. Use relative reset durations below a day. Later resets use weekday and local
  clock time. Invalid times stay unknown; never fabricate a reading or reset.
  The header uses the known-live agent count with correct plurals.
  Tests: `TestUsageRelativeTimesAndSources`, `TestPopoverPresentationFixture`,
  `TestWebSamePathWorkspacesAndIdleSession`,
  `TestWebDraftsFocusAndCheckedSurvivePolls`. The optional `web/render.cjs`
  renders all three pages in both appearances with headless Chromium and
  temporary fixture state, without native effects or GUI. It checks
  complete-page typography (menubar.R14 sizes, weights and the monospace
  rule), WCAG AA contrast of every enabled text (through ancestor
  opacity, on its painted background), clipping, counts, the inline
  usage warning, and that the page itself does not scroll after a wheel past
  the end of `main` on every page and a long task page (menubar.R25).

- menubar.R16: Service button visibility uses typed manager observations,
  independent of socket reachability or a status string. Show Install when
  either daemon or menu bar unit is absent or differs from the current unit.
  The existing Start daemon
  action shows only for an installed daemon without a running job PID.
  Restart remains available, or Start in its place while Start shows
  (menubar.R130); a stopped daemon's line under the tabs offers Install,
  Start or Restart (menubar.R134). Status read failures leave Install/Start unknown
  and hidden; never keep stale visibility or interpret a failed read as absence.
  Offline cards use the same facts. Tests:
  `TestServiceControlsFromJobState`,
  `TestServiceStatusControlsRefreshAndErrorsStayUnknown`,
  `TestWebDraftsFocusAndCheckedSurvivePolls`,
  `TestServiceReadKeepsValueWithoutRawError`.

- menubar.R19: Settings › Agents, Connect another app (menubar.R132) offers exactly the shared MCP client configs
  from `integrate mcp --print` (cli.R48), computed once at startup and
  preserved across polls. Copy posts the exact text through the native
  bridge (R3); only `CopyAnswer` yes earns success. Disclosure and local
  recovery follow R90. Tests: `TestWebMCPConfigurationMatchesTheCLI`,
  `TestBridgeValidation`.

- menubar.R20: An executor waiting on its own background work stays
  working (its status, task.R84); its row's activity is "Waiting AGE: "
  and the task's `waiting` line, AGE from the wait's `since` (under 1
  min, N min, N h, N d), instead of its latest activity line. Test:
  `TestPresentationShowsTheWait`.
- menubar.R21: A row whose agent has a `launcher` (status.R13) shows it
  as `in <launcher>` at the start of its second line (menubar.R14); its
  detail shows it as "Started in". A row without one shows nothing in its
  place. Tests: `TestWebShowsTheLauncher`, `TestWebRestyledRows` (actual
  embedded script).

- menubar.R25: The popover. The header shows the
  Cuejack mark (the path of assets/brand/menubar-working.svg, filled `brand`,
  evenodd) before
  Cuejack, the counts and the online dot, then the now strip
  (menubar.R208); segmented tabs follow. Agent
  avatars are a plain round tile with the harness logo (Claude Code
  `#d97757`, Codex in the ink colour); another harness shows its first
  letter, no harness the name's first letter. Needs-you cards offer every
  option of the item. Settings is a first page and
  its pages of grouped lists (menubar.R269). The page builds icons with
  `createElementNS` and inserts no markup. Only `main` scrolls; the page
  itself never does. `main` is positioned, so it is the containing block
  of every absolute element inside it (the screen-reader `.sr` texts
  among them) and none escapes its scroll area. Tests:
  `TestWebRestyledRows`, `TestWebMarkAndNoMarkupInsertion`,
  `TestWebIdleSessionsSharePresentation`,
  `TestWebMainContainsItsAbsoluteContent`; render.cjs checks the layout.
- menubar.R26: An agent shown as `idle` (not `queued` or needs-you) whose
  valid `lastActive` is two or more whole days old is `idle Nd` and is
  dimmed, without glow: a faded avatar and muted text, never opacity on text. A missing or invalid time is unknown and never dims. Tests:
  `TestPresentationDimsLongIdleAgents`, `TestWebRestyledRows`.
- menubar.R289: An idle session's reason (roster.R59) stands in its row where
  a working one's step does. Test: `TestPresentationSaysWhyMessagesWait`.
- menubar.R28: A task that ended with its report while its turn still
  runs (the status's `turn`, task.R90) shows the note after its display
  state, as `delivered · reported; the turn is ending`
  (`display.WithTurn`), in the agent's task list and the task detail;
  `cuejack status` shows it the same way; the status, task and
  conversation answers carry `turn` for the iOS app. Test:
  `TestShapeNamesTheEndingTurn`.
- menubar.R32: A working agent's `step` (roster.R20), as the service
  bounds it, is its row's activity in place of the latest task line; a
  wait (R20) and a needs-you reason keep precedence. Test:
  `TestPresentationShowsTheCurrentStep`.
- menubar.R64: A Connected agents section shows each agent whose status is
  `connected` (roster.R5: an app grant's handle,
  such as ChatGPT), only when one exists, after Lobby and before Tables.
  The presentation's `connected` (a list, never null) holds the rows in
  tree order and marks each tree row `other` "connected", so no workspace
  or Other row shows it; a paired machine's tree has its own. A row: the
  cloud glyph instead of a letter, the agent's name, a line with what it
  last did and when (the newest known task title and age while an executor
  it delegated has open work; else the age of its last request: just now, N min ago, N h ago, yesterday, N
  days ago), the Aurora glow (needs you, working while that work is open,
  else idle) and its machine on the right; no "no directory" tag.
  Manage on the header opens Settings › Outside agents. The status
  field is neutral: no harness names. Tests:
  `TestPresentationConnectedSection`, `TestPopoverPresentationFixture`,
  `workspace-tree.test.cjs`, `ReadTests.statusConnectedSection`.

- menubar.R80: A stopped session stays in its workspace, under the R93 disclosure, dimmed, with its
  name (R95 for an unnamed session), visible state word `stopped` and no Aurora glow. The row
  has no sentence; its detail carries the roster.R45 reason, wrapped in full. It does not enter Other merely
  because it stopped. Its detail reads bounded conversation pages with
  Show older and Hide; Latest appears only on an older page. No input
  or process control is offered. Hide
  takes it off the list at once (menubar.R263). Tests: `TestStoppedPresentation`,
  `TestStoppedConversationRoute`, `TestStoppedHistoryReadsWithoutNativeActions`; visual proof: stopped row in both themes.

## Code map

- `internal/ownerview/presentation.go`: labels, activity and counts.
- `internal/menubar/limits.go`: usage times.
- `internal/menubar/web.go`, `web/index.html`: embedded page and row details.
- `internal/menubar/web/fixture.json`, `presentation_fixture_test.go`: synthetic
  fixture shaped through the real Go code.
- `internal/menubar/web/render.cjs`: optional headless PNG rendering.
- `internal/menubar/web/mcp-config.test.cjs`: the MCP configuration section
  in a synthetic DOM.

## Headless visual proof

`make menubar-shots` runs both steps below and `home-render.cjs` into
`SHOTS_DIR`; the menu bar baseline copies its PNGs. By hand:

Export the deterministic fixture through the actual Go shaping code:

```sh
mkdir -p /tmp/cuejack-popover && CUEJACK_POPOVER_FIXTURE=/tmp/cuejack-popover/popover.json CUEJACK_TOKENS_FIXTURE=/tmp/cuejack-popover/tokens.json CUEJACK_LIMITS_FIXTURE=/tmp/cuejack-popover/limits.json make test PKGS=./internal/menubar RUN='TestPopoverPresentationFixture|TestTokensFixture|TestLimitsFixture' GATE_FRESH=1
node internal/menubar/web/render.cjs /path/to/playwright-core /path/to/chrome-headless-shell /tmp/cuejack-popover/popover.json /tmp/cuejack-popover-preview
```

The fixture has five live agents: codex-impl working and codex-review queued
in harbor-lights, cuejack-orchestrator idle in main, Tree worker idle in the
collapsed amber-fields child, and a named session in robin-services idle for
two days (dimmed). One approval with an owner-only option needs the owner, and
the direct address is configured. Main has one unverifiable session and
relay-accept two, in one collapsed fold of the Other section. The helper also
renders dark Workspaces with main collapsed and its children still visible.
Claude's five-hour/week windows are 2%/91%, Codex's week is 17%. PNGs are 380
× 720; Settings retains normal scrolling. Fixture checkout metadata is
materialized only under the test temporary directory. Browser paths are
explicit: this helper installs nothing and adds no runtime or test dependency.
Native WebKit and OS appearance still need manual acceptance.
