# Menu bar: action and state forms

## Purpose

Forms of actions and states, by the owner's decision "List sections and familiar
UI forms". Uppercase section
labels, the workspace organization and Aurora glows remain as specified.

## Rules

- menubar.R84: Add requires a trimmed absolute path, Create a trimmed
  table name, and Join an invitation-shaped `cjt2.` value. The disabled
  state survives polls, draft restoration and busy-state changes. The
  server still validates all facts the form cannot establish.
  Tests: `TestWebTablesSection`, `render.cjs`.
- menubar.R85: Successful status reads establish the paired-device
  baseline. A newly observed device gets one checkmarked confirmation,
  dismissed with Done; repeated snapshots do not repeat it. Settings
  reads every non-revoked device, with name, pairing day ("Paired Oct
  20") and Revoke. A failed read keeps the last rows with "Not read ·
  Retry" (menubar.R134), never an empty list claim.
  Revoke retains menubar.R48's named destructive review.
  Tests: `TestPairedDevicesSettings`, `render.cjs`.
- menubar.R86: Stopped detail has a Stopped badge, the actual reason,
  the session's tasks (the idle detail's task rows; status.R42 keeps a
  stopped holder of live tasks) and a read-only compact conversation.
  A long unbroken task title wraps inside its task button, here and in
  the idle detail, in both appearances.
  Reading history uses a spinner;
  unavailable history retains its reason. Latest and Show older retain
  their paging identities. Hide (menubar.R263) is separate from history navigation.
  Tests: `TestStoppedPresentation`, `workspace-tree.test.cjs`
  (`TestWebWorkspaceTreeDisclosure`), `render.cjs` (`taskTitleFit`,
  `stoppedScreens`, `make menubar-shots`).
- menubar.R125: In that conversation, an item of kind `notice` (rc.R86)
  or `event` with an event line is a centered muted line of that line,
  not a You or Agent bubble; its whole text, when different, is the
  line's tooltip. Test: `render.cjs`.
- menubar.R87: Tables use typed people/agent counts, a host crown,
  wifi-slash for a missing/down link and the real expiry time. Full host
  identity and working-agent count belong in expanded detail. An empty section
  has an icon/title form with New and Join still available.
  Invite and Seat remain primary; More holds Close/Leave; each asks first.
  Tests: `TestPresentTables`, `TestWebTablesSection`, `render.cjs`.
- menubar.R88: Keep awake is a switch (menubar.R131); its row has the
  circled-info button before the switch, which opens display/lid behavior
  and a failure's reason inline below. No separate Info label is shown.
  Sync conflicts keep their count/disclosure and expanded old/new values,
  source, time, Use mine and Dismiss. Sync policy is field help; the
  default name is the Name field's placeholder (menubar.R130). Sync's info button sits beside the conflict-count row;
  the count's chevron opens the list. Per-Mac sync reasons and ages stay visible.
  Tests: `TestWebMyMacs`, `render.cjs`.
- menubar.R89: Connection consent keeps client identity, comparison
  code, explicit all-Macs and risky-step controls, and the selected risky
  mode's consequences beside the control. Repeated capability help is
  behind the circled-info button beside the client request, with the
  accessible name What it can do. Consent does not repeat its two scope
  controls as badges. Grant rows keep name, scope badges and last use;
  Edit scope contains the controls and Revoke, delivery diagnostics fold.
  These immediate-save controls follow the latest persisted grant, not
  unsubmitted-form drafts. A write combines only the edited field with
  the current snapshot's other field, including after a refused write.
  Read errors keep the reason and Retry. Revoke still asks (menubar.R255).
  Tests: `TestWebConnections`, `TestConnectedAgents`, `render.cjs`.
- menubar.R90: Connect another app opens in place: a select of the clients
  with Copy beside it, the shared note, the paste destination and the exact
  selectable config. A native yes alone earns a check;
  failure shows a local warning and Retry Copy. No global
  success is inferred from a press. Tests:
  `TestWebMCPConfigurationMatchesTheCLI`, `render.cjs`.
- menubar.R91: Usage keeps account identity, source age, real percent,
  meter and reset time. Warnings/stale/unavailable use badges and a
  disclosure for the reason. The threshold has a warning icon; reset is
  a distinct badge, never zero percent. Unknown percent remains unknown.
  Tests: `TestUsageRelativeTimesAndSources`, `render.cjs`.
- menubar.R92: Version/build lives in Settings About with native Copy; a version of the
  beta has the word Beta beside it.
  The global footer retains Quit, without the build readout. New forms
  use a 4px spacing scale and one 12px/2px-stroke icon context. Labels
  and buttons omit trailing periods. Collapsible rows have explicit
  chevrons; prose info buttons open text inline below their own row.
  Tests: `render.cjs`.

- menubar.R93: Within each machine list or workspace group, non-stopped
  rows keep their order. Folded rows follow them in one disclosure,
  `N stopped` and those not heard from in a day (menubar.R262), with a chevron. It starts closed. Empty groups have no
  disclosure. The section and workspace layout does not change.
  Tests: `workspace-tree.test.cjs`, `render.cjs` (menu bar);
  `Aurora.stoppedList`, temporary iOS simulator captures (iOS).
- menubar.R94: Opening the stopped disclosure shows the existing dimmed
  rows, state word, readable history and Hide. A resumed row returns
  to the non-stopped list. Disclosure state belongs to the client and
  survives its status updates; no server state or ordering changes.
  A stopped parent must not hide a live executor in its fold.
  Tests: `workspace-tree.test.cjs`, `render.cjs` (menu bar);
  `Aurora.stoppedList`, temporary iOS simulator captures (iOS).
- menubar.R95: An unnamed session shows its nickname (roster.R51; the
  presentation gives it, so a client has no word of its own for one).
  A real name keeps its current label. Raw handles remain available in
  session details, never as the unnamed session's list title.
  Tests: `render.cjs` (menu bar); `Aurora.unnamedSessions` (iOS).

## Code map

- `internal/menubar/web/index.html`: forms and state presentation.
- `internal/menubar/controller.go`, `model.go`: paired-device and grant reads.
- `internal/ownerview/tables.go`, `internal/menubar/connections.go`: typed row presentation.
