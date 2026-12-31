# Menu bar: the native process

## Purpose

The menu bar's macOS process: the main-thread rule for native calls, the
bundle resources, loading AppKit, WebKit and UserNotifications, completing
the launch, and one menu bar per state directory. The only purego/objc
boundary is internal/menubar/appkit. Part of the menu bar module
(menubar.md).

## Rules

- menubar.R5: Native UI calls stay on the primordial OS thread. Only Run
  initializes Cocoa; CLI and tests do not initialize or launch the GUI,
  ask for notification permission or drive real service jobs. Polling
  sends immutable models to the main thread. One background worker owns
  the controller and does all owner-socket and supervisor I/O; only
  question, open-link, permission and Quit effects return through the
  main-thread queue. Busy actions disable action buttons; Quit stays
  available. Quit at once closes owner action admission, cancels the
  worker and queue context and the installation handoff, and stops the
  current iteration before queued effects or updates. A successful
  installation uses a separate handoff exit that does not cancel its
  commit. Both NSString directions use explicit UTF-8 byte lengths.
  Foreign completion blocks are invoked synchronously through their
  Blocks ABI pointer, with the block as argument zero, never through
  purego's Go-block Invoke cache. UNUserNotificationCenter is used only
  inside the bundle; permission is asked only by the explicit Enable
  action. Native visuals, the permission flow and OS delivery need manual
  acceptance. Tests: `TestWorkerKeepsUIResponsiveDuringBlockedIO`,
  `TestQuitDropsPendingPermissionAndReview`,
  `TestCommittedHandoffExitDoesNotCancelInstallation`,
  `TestNSStringRoundTripIncludesNUL`, `TestForeignBlockABI` (Foundation/libSystem
  only, no GUI or real notification permission).
- menubar.R7: Bundle resources are assets/brand/AppIcon.icns and
  menubar-{idle,working,needs-you}.pdf. Idle and working are templates;
  needs-you keeps its gold badge (`needs` with `on-needs` per
  appearance, the owner 2026-12-17) and uses needs-you-dark.pdf by effective
  appearance, checked at most once a second without a data change and at
  once when the icon state changes. The state (decision 2026-12-18):
  needs-you when the sum of every source's `needCount` (`iconNeeds`) is
  above zero: this Mac's needs and waiting connections and each paired
  Mac's needs, a stale view's too. All sources, because the popover's
  machine filter is a view of the list, not the Mac's state; the header
  (menubar.R43) sums the same fields over its selected sources, so with
  all selected it shows this count. Else working when an agent
  works on this Mac or on a paired Mac fresh by its actual read (R220);
  else idle. The layers (R221) and the still images draw the same
  state. These images are the mark while menu
  bar animation is Off; otherwise layers draw it (menubar.R221). Unchanged event iterations do no native
  appearance or image work. `make app` requires and copies the exact
  AppIcon.icns and all four PDFs, and puts THIRD_PARTY_NOTICES.md
  (testenv.R66) beside them; marks missing in unbundled or damaged
  installs fall back to named SF Symbols and report it. `make app` builds
  CGO_ENABLED=0, writes Info.plist (dev.cuejack.mac, LSUIElement) and
  signs binary then bundle through scripts/sign.sh with $APP_SIGN_IDENTITY,
  else, when the environment has it, the Developer ID Application identity
  of $APPLE_TEAM_ID (with a secure timestamp), else the local identity, and
  names it. APP_SIGN=0 skips every signing and keychain operation.
  Hardened runtime needs no entitlement. Tests:
  `TestStatusImageAppearance`, `TestIconRefreshSkipsIdleIterations` (no
  AppKit initialization), `TestIconFollowsPairedMacs`,
  `TestIconCountsTheHeaderNeeds`, `TestMachineSections`.
- menubar.R234: The status item has no tooltip (the owner, 2026-12-22): neither
  its button nor the windows of the menu bar's motion set one; tooltips
  inside the popover stay. The button has an accessibility label with the
  state, "Cuejack · working", in every motion mode, set only when the text
  changes. Test: `TestStatusItemLabelChangesOnlyWithTheState`.
- menubar.R8: One menu bar per state directory: an advisory menubar.lock,
  held for the process lifetime, is taken before AppKit starts; ordinary
  duplicates exit successfully. A confirmed bundled service install holds
  a second handoff lock before bootstrap. The launchd --wait-for-instance
  process waits only while that handoff is active; it captures the
  installation token and, under the admission lock, requires that token's
  committed outcome. Cancellation or an absent or uncommitted outcome
  denies the waiter, even if the current process has exited. After
  success the installer removes its status item, quits and releases
  admission. A no-op install from the current launchd instance keeps it
  running; replacing its own changed job needs the CLI, so bootout cannot
  kill the installer. A quit loaded job is kickstarted without killing
  other processes. Failure cancels the handoff and keeps the current
  instance. Lock files are never unlinked; a crash releases their OS
  locks. Quit exits successfully with no ordinary waiting successor, so
  crash-only KeepAlive stays off.
  Tests: `TestSingleInstanceAndExplicitInstallHandoff`,
  `TestFailedInstallCancelsWaitingSuccessor`,
  `TestCanceledHandoffThenQuitRejectsWaitingSuccessor`, `TestInstallHandoffOnlyAfterSuccess`.
- menubar.R10: Before UI creation, load AppKit, WebKit and UserNotifications
  and require every native class used by the boundary. Bridge registration adds
  only resolved protocols and logs all missing protocol names once per startup;
  delegate selectors work without formal protocol conformance. Required startup
  objects return named errors on nil. An absent bundle identifier disables
  notifications for unbundled runs; an absent appearance selects light assets.
  A missing PDF uses an SF Symbol with a diagnostic; failure of both is an error.
  The native startup test loads frameworks, registers the actual bridge, checks
  classes and factory selectors, and loads the four PDFs without creating an
  NSApplication, window, status item or event loop. WebKit constructors
  remain in Run on the primordial thread; tests only query those selectors.
  Tests: `TestNativeStartupWithoutGUI`,
  `TestBridgeRegistrationWithMissingProtocols`, `TestMissingNativeObjectReturnsError`.
- menubar.R11: Complete NSApplication launching before creating the
  status item. Retain it until explicit removal on exit; give it a stable
  autosave name, disallow drag removal, and request visibility with a
  nonzero length and image. The manual loop uses the exported
  NSDefaultRunLoopMode value, not its symbol spelling, with a 100 ms
  deadline (longer at rest, menubar.R286), and drains each iteration's pool before an idle wait; an
  early nil event cannot cause a busy loop. Log bundle identity and path,
  LSUIElement, activation policy, mode, visibility, autosave name,
  behavior, item length, button frame and window number and image
  presence and size once after registration has had time to run. A
  Foundation-only timer test proves delivery in the correct mode. Real
  system hosting, launchd spawn classification, CPU, visibility and the
  owner's per-app "Allow in the Menu Bar" setting need a real GUI launch
  of the deployed bundle; isVisible alone is not proof of a drawn icon.
  Test: `TestNativeConstantsAndDefaultModeWithoutGUI`.
- menubar.R285: While the popover is closed its page gets a model only when that
  shows something else than the last one, for WebKit lays out each one, and a
  display link runs after it, though nobody sees it. What moves at each read is no
  change (`Model.Shown`): the read times, a paired Mac's "updated N s ago", and what
  the status revision leaves out, by which, with its run, the status counts. Any other script to
  the page and a page that has loaded make the next poll give the model again. An
  open popover's page gets every one. The poll reads the same parts open or
  closed but the service manager, whose read starts two children: a closed one
  keeps the last good read of it, except after a status read that failed, and the
  poll that follows the page's `tokens` action at an opening reads it.
  Tests: `TestClosedPageGetsWhatChanged`, `TestShownLeavesOutOnlyTheAges`,
  `TestClosedPollsLeaveOutOnlyTheServiceManager`,
  `TestOpeningReadsTheServiceManagerOnce`.
- menubar.R286: At rest the event loop waits for an event until its next look at the
  screen, at most 1 s: the icon's (menubar.R7), or an ear's for the display with the
  focus (`rest`). It rests while the popover is closed, no action runs, no play
  runs or waits, the ear does not change, no guide shows and the first start does
  not wait to open its page; else it waits 100 ms. An event ends the rest (`wake`)
  at each update of the worker, the program's end, a move of the item and a change
  of what covers one of the menu bar's windows. Tests:
  `TestLoopRestsOnlyWithNothingToDo`, `TestRestingEarFollowsTheFocus`; the event
  itself needs a running NSApplication, so no test has it.
- menubar.R282: The menu bar's launchd job follows an upgrade with the daemon's
  own `follow` (supervisor.R20), without the question whether the build can serve:
  it reads no state. It ends when its popover is closed and no action runs, with a
  failure, so that launchd starts the new build; Quit still stays quit. One opened
  by hand follows nothing. While the daemon stays on its build, the reason stands
  under the tabs with Restart (`setup.daemon.held`). Tests: `TestFollow`,
  `TestGivesWayWithTheClosedPopover`, `render.cjs`.

## Code map

- `internal/menubar/instance_unix.go`
- `internal/menubar/instance_other.go`
- `internal/menubar/appkit/run_darwin.go`
- `internal/menubar/appkit/run_other.go`
- `internal/menubar/appkit/icons.go`
- `internal/menubar/appkit/abi_darwin.go`
- `internal/menubar/appkit/startup_darwin.go`
