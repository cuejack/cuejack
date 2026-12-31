# Menu bar: the first start

## Purpose

The page that sets a new Mac up from the popover, with one press and without a
terminal (decision 2026-12-25). Part of the menubar module. The setup itself is
`cuejack setup`'s (cli.R53,
cli.R141); how the popover opens by itself and the hand-over between two menu
bar processes are here and in menubar-native.md (menubar.R8).

## Rules

- menubar.R271: The start page is there while no Cuejack was ever here: the ledger
  (`tasks.db`) of the state directory and both unit files are each known to be absent,
  read again at each poll, also while the look runs. What cannot be read is not absent, and with a ledger there is
  no start page and no look for agents, whatever is missing. Nothing on disk says more of it:
  Later holds until the menu bar starts again, and the page of a setup that runs or
  failed lives in the memory of the menu bar that ran it. The permissions and ready stay
  until the owner leaves them with Done or Later. The empty file `show-permissions` is
  there while these pages are offered; Done, Later and `setup --remove` (cli.R142) end it, and
  `service uninstall` does not. Before the commit of a take-over the first menu bar puts
  it in place whole, and only then looks if the owner left, so that a Later while the
  setup's last step runs counts too (a crash between the two shows the pages once more);
  when that fails nothing is taken over, and a take-over that is cancelled removes it. Each start of the menu bar reads it, only as
  a small regular file, never opens it and leaves it there. A removal that fails
  is said. So a quit, a crash, macOS's Quit & Reopen (its default button at a
  permission) or a restart of the Mac shows the pages again, always from the permissions:
  their marks are of now, and Continue leads to ready. After that their rows stand in
  Settings. The terminal's setup writes nothing for the page. Tests:
  `TestFirstStartIsThisProcesssOwn`, `TestWhatTheNextMenuBarReads`,
  `TestTheGuideOutlivesQuitAndReopen`, `TestALateLaterEndsTheGuide`,
  `TestTheOfferEndsWithItsFact`, `TestTheSetupIsForANewMac`.
- menubar.R272: The look and the setup run beside the worker, one at a time, and
  their news go through it, so polls and other presses go on. A press on Set up,
  or Try again looks first, then the setup runs when nothing is
  missing. A failed step keeps its cause on its row; Try again repeats the whole
  setup, which is idempotent. The first run reads the fact of R271 again when it holds
  the setup's lock, and ends without a step when Cuejack is there now. No service action starts while it runs, and no second
  setup (cli.R141): the page then says "Another setup is running", with no Try again, keeps
  what it had found, and the next poll decides by R271. The last step installs the menu bar's job and commits the
  hand-over; only then this process quits, so a failure before it stays on the page.
  Closing the popover or Later does not stop the setup; Quit does, and no step starts
  after it. Tests: `TestFirstStartRunsBesideTheWorker`, `TestNoSetupStartsAfterQuit`,
  `TestFirstStartRunsTheRealSteps`, `TestTheOfferEndsWithItsFact`,
  `TestTheSetupIsForANewMac`.
- menubar.R273: The popover opens by itself once for each start of the menu bar while
  it has this page: in the app that was opened, in the installed menu bar that took
  over, and in each that starts before the page is left. Until then a click elsewhere
  does not close the popover; the icon does. Test: `TestPopoverOpensItselfAtTheFirstStart`.
- menubar.R274: What the page shows. A card and a row (name, version) for each
  agent that is installed and that Cuejack can start; one that is not installed
  is not named, but where nothing is found: then the names of all that Cuejack can
  start. No harness name and no count of them is in the page or in this package:
  names, titles and steps come from the registry. An agent whose own CLI says that it is
  not signed in (harness.R137) has "Not signed in" and the command to copy; it does not
  stop the setup, and nothing is said of the others. Missing is Node.js with npm, any
  agent, or a place to install from (macOS runs a downloaded app that was not
  moved from a copy that goes away). Setting up has a row for each step: the
  adapters (none when no installed agent needs them), the service, "Connect NAME"
  for each agent, and the menu bar. A card is at work until its agent is connected.
  "What it changes" lists the paths that the install itself uses, and what the owner agrees to with the setup (`Info.Consent`: Codex's trust in Cuejack's hooks, codex.R112). Ready speaks only of
  agents that the daemon's setup read of now shows as connected (menubar.R280): the
  sentence to paste into the first one with an integration, with another as the worker,
  or itself when it is alone. A connected agent that the setup read has in `notSignedIn`
  (setup.R8) is in no such sentence and has the offer's "Not signed in" with its command, under
  the first task; when that is every connected agent, the title is "Ready. Sign in first", the
  step stands first and there is no task. With none, an agent that is installed and not connected has
  Connect, which opens its row in Settings; else the command that adds Cuejack to the
  agent (its form of mcp.R37), or the command of the MCP server. Then an agent that is too old. The page says nothing of the trust in the hooks:
  where it is missing, Codex itself asks. Under it, only on a press: another agent (Settings' MCP configuration, mcp.R37),
  and an iPhone (a pairing code; menubar.R288). Test: `first-start-render.cjs`.
- menubar.R275: Later and Done leave the page: before the setup for this process, after
  it for good (menubar.R271). A setup that is
  not complete is then offered in one line: under the tabs, in place of "Daemon
  stopped", and on Settings at the top (menubar.R133), counted once on its badge.
  A complete one asks for nothing more. A page of Settings that the page opened
  goes back to it, and so does the popover's next opening. Test:
  `first-start-render.cjs`.
- menubar.R276: The permissions stand between the setup and ready, on macOS, until
  Continue; the owner: the guide turns them on, because an agent in
  the background that meets a missing one has nobody at the screen. Four rows in one
  list, of one rank, with the names of macOS's panes: Notifications, Full Disk Access,
  Screen & System Audio Recording, Accessibility. The folders have no row here: Full
  Disk Access covers them. A row has Allow, or a check mark when
  the state says allowed; unknown never has one. The state is the daemon's (setup.R4,
  setup.R9), so it is what the agents get; only the notifications are the menu
  bar's own, read from macOS when the popover opens and after an answer. Allow has
  the daemon ask macOS; for a grant it then opens the pane that the daemon named,
  with the guide, and each poll reads the setup until the grant is there, for 3
  minutes at most. It opens nothing without a fresh answer that has the grant, and says
  that the permissions were not read. A folder that was refused has Open Settings and Check, which reads
  it again; polls do not. Notifications that were refused open their pane. The same rows
  stand on Settings › Agents, but the notifications, which have their page; there a row
  Folders is for an owner without Full Disk Access, and goes while that is allowed. An
  unused folder that was refused is not something to fix. Tests:
  `TestAskForAPermission`, `TestAnAskNeedsAFreshAnswer`,
  `first-start-render.cjs`.
- menubar.R281: While a permission is missing and was not refused, the main button is
  Allow all, with a quiet Continue without below it, which always works; else it is Continue.
  Allow all is a walk in the page's memory, so a restart does not go on with it: it asks for the first that is missing, in the
  order of the rows, its row says Waiting, and when the state
  says allowed it asks for the next by itself. An old read is no answer. It stops at a
  refusal, at an error, at a press that leaves the page (before it is sent), when the popover closes, when System Settings closes and the
  grant is not read within 8 s (one more poll), and after 3 minutes. Then the button is
  there again, and goes on with those that it did not ask for yet (a request that was not sent does not count), then with the others.
  What was refused has its own way (menubar.R276). A row's own Allow takes a walk there.
  Settings has no such button: its popover closes at the first press in System Settings.
  Tests: `first-start-render.cjs`, `TestGuideFollowsSystemSettings`.
- menubar.R277: The guide is one small panel: "Turn on Cuejack in this list". It
  stands under the window of System Settings, or at its foot when the display ends
  there, follows it, hides while another window is before it, and goes for good when
  the daemon has the grant, when the window closes, or after 20 s without one. It
  takes no focus and no click, and it reads only the owners and places of windows,
  which need no grant. Tests: `TestGuideFollowsSystemSettings`, `TestGuidePlace`.
- menubar.R278: Settings › Agents has Connect at an agent whose command is there and
  that is not connected (its integration is absent, or `unset`, setup.R2), and Update at
  one whose integration is out of date; the adapters have the same button (id `adapters`),
  which is `cuejack adapter upgrade`. For an agent it does that agent's work alone (`env.connect`):
  the adapter set when there is none, its providers entry when the daemon has no way to
  start it (`unset`; an entry from a profile is one), and its integration, in the files
  that the daemon's setup read names (setup.R3), with the owner's choices kept (harness.R73). It never touches the service
  or another agent, and holds the setup's lock. The error is the popover's, as for every
  action. Tests: `TestConnectIsForOneAgent`, `TestConnectNamesItsAgent`,
  `TestConnectWorksOnWhatTheDaemonUses`,
  `first-start-render.cjs`.
- menubar.R284: The menu bar writes parts (adapters, providers, integrations, skill, plugin)
  only through `lockSetup`, which asks the daemon for its build first; the setup, its Try
  again and every Connect and Update pass there. An old menu that stayed open over an
  upgrade would put its own parts back, so when a daemon of another build
  answers, nothing is changed, and the page and Settings say the same: the two builds, and
  to close the menu; closed, an old menu gives way to the new one (menubar.R282).
  With no answer the setup goes on, because no daemon is its normal start, and Connect stops.
  The service's Install, Start and Restart do not ask: they are how two builds become
  one. Tests: `TestAnOldMenuWritesNoParts`, `TestConnectIsForOneAgent`.
- menubar.R279: A command that Settings or the page gives to copy names this cuejack by
  the path of the MCP configuration (mcp.R37), with the state directory when it is not
  the default, so it runs without a link on PATH. Test: `first-start-render.cjs`.
- menubar.R280: One function (`setupNow`) decides if the setup read behind a page is of
  now: the daemon answered the last poll, the read did not fail, and the daemon's run
  that gave it is the one that the status names (`run`, setup.R1); the menu bar reads the
  setup again at once when they differ. When it is not, every
  check mark and count from it is "Not read", on the first-start page and in Settings,
  and Settings' badge counts nothing from it. Tests: `first-start-render.cjs`,
  `TestSetupReadFollowsTheDaemonsRun`.

## Code map

- `internal/menubar/firststart.go`: the facts, the page's state and its actions.
- `internal/cli/firststart.go`: what `cuejack setup` gives the page.
- `internal/menubar/appkit/run_darwin.go`: `opensItself`, `holds`.
- `internal/menubar/appkit/grants_darwin.go`: the grants' reads and asks, the guide.
- `internal/menubar/web/index.html`: `firstStart`, `startOpen`, `startOffered`,
  `grantRows`, `noteRow`; the walk: `allowAll`, `walkTo`, `walkOn`.
- `internal/menubar/web/first-start-render.cjs`: every state, in the four dark
  themes and light.
