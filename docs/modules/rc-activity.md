# Remote Control: the Live Activity on the phone

## Purpose

The phone's side of the Live Activity (one activity for all Macs): the two
channel calls, the kit's content state, and the widget extension that draws the
Lock Screen
banner and the Dynamic Island. The Mac's side is push-activity.md. Part
of the rc module.

The views draw a function of the content alone: a widget keeps no memory
of the update before. The Mac writes every word that names an item or a
state of an item; the widget's own words are fixed ("working", "needs
you", "All quiet", "Since", "No update since", "not counted").

The app's part (rc.R304-R310) starts the activity when the app leaves
the foreground during work, chooses the sending Mac, gives it the
update token as the second wish of rc.R274, reports an end and takes
the tap; its rules are in rc-activity-start.md.

## Rules: the calls and the content

- rc.R296: `push.activity` (`activity`, `token`, `environment`, `seq`)
  gives this Mac the update token of the device's Live Activity. The
  device is the channel key's own (rc.R242); a field that names a
  device is 400. The answer is the push state (rc.R241) with `activity`
  (push.R13). The kit's call is `pushActivity`; `PushState.activity`
  reads the member; an answer without it has none. Tests:
  `TestChannelActivity`, `pushStateCarriesTheActivity`.
- rc.R297: `push.activityEnd` (`activity`, `seq`) says that the named
  activity is over; the Mac removes its token and sends nothing. The
  kit's call is `pushActivityEnd`. Test: `TestChannelActivity`.
- rc.R298: The content state is `ActivityContent` (CuejackKit), and the
  attributes `CuejackActivityAttributes` have no member. Its property
  names are the Mac's JSON names and its times are whole Unix seconds,
  because the system decodes a content state with its default
  strategies (a `Date` would be read as seconds since 2001). The
  contract is a file that the Go sender writes: `activity-contents.json`
  holds the bytes of `encodeActivity` for an update with a need, a quiet
  update and the end; `TestActivityFixture` (internal/push) fails when the
  committed file is not what the sender writes now (without the phone app it
  skips, testenv.R67), and the Swift test decodes it with a plain
  `JSONDecoder`. A content with a `v` that
  this build does not know shows the card and "Update Cuejack to see
  this". Tests: `TestActivityFixture`, `decodesTheSendersContentStates`.

## Rules: what the views draw

- rc.R299: The card is the face that the Mac names (`card`, push.R15): the
  gold card of the need that waits longest (`approval`, `question`,
  `uncertain`) or `back` at a quiet end. Without one, and in a content of a
  version the app does not know (no member of it is read), it is `mark`, the
  app icon's white card. A face that this build does not know shows a card at
  rest. Tests: `faceFollowsTheContent`, `cardMovesOnlyByWhatChanges`.
- rc.R477: The card's motions (film A, which the owner chose, 2026-12-27). A change of the
  side turns the card: the old side closes to its edge, then the new one opens,
  0.32 s. An approval that waits is bound by the briar: it grows after the turn
  from its root, 0.44 s, and at the answer lets go from its tip, the pieces falling,
  while the card turns, 0.58 s in all. A question and an uncertain task only turn;
  a quiet end turns to the back; at a task that ends and at a second need the
  card keeps its side and its briar and only takes its small new tilt (rc.R300); a refresh leaves it at rest. What turns or binds is the difference of `shownCard` (`side`,
  `bound`) before and after an update; nothing else is kept. So the first
  content of an activity stands complete, the updates that iOS joins play as one,
  and an answer during the motion turns back from where it is. In minimal, iOS
  may blur the old view into the new one instead.
  At rest a card is complete without motion: iOS plays none on Always On, and under
  Reduce Motion, where it would play ours, the card and its whole briar only fade,
  0.12 s. How: iOS moves each part between its two drawn states and runs none
  of our code between them, so every side is always
  in the view, edge-on while it does not show, and the briar is 14 pieces (9 in the
  small card), each with its own delay. An own `Transition`, a `trim`, a
  phase or keyframe animator plays as a fade.
  Test: `cardMovesOnlyByWhatChanges`. No automated test plays it: films
  of the real widget on a simulator did.
- rc.R478: The briar is the island's (menubar.R241): `BriarArt.swift` holds samples
  of the strand that `strandOf` computes from `bond_table.go` and its iron colours, the lower left winding of
  the large card at every size, because it leaves the "!" readable.
  `Briar` (CardMotion.swift) draws it behind the card and in front of it.
- rc.R300: The card's tilt is 6 to 18 degrees to either side, never
  upright, from an FNV-1a hash of the activity's id and
  what the views show (the counts, `ended`, the rows' names and
  states). So every presentation of one update has the same angle, a
  refresh keeps it, and a change of what is shown gives a new one.
  Swift's `Hasher` is not used: it is seeded for each process. Test:
  `tiltIsStableAndNeverUpright`.
- rc.R352: The card is the activity's only mark: no orbit, no ring and no
  planets. It is the card of every end in its small forms, from the same
  generated paths as the app's (rc.R404): 21 by 28 pt on the Lock Screen, 15
  by 20 in compact and minimal (no corner stars, as at every width below 16),
  27 by 36 in the expanded island; in a square box so the tilt moves nothing
  beside it; dim while stale. It has no harness logo: it stands for all the
  work or for a need. `mark` is the app icon's mark. On a
  light Lock Screen a card has the table's thin edge. The needs badge and the
  need's timer are gold, a failed change rose
  (`ActivityPalette`). No automated test draws it; the gallery shots show it
  (rc.R301).
- rc.R301: The Lock Screen banner: the card and one line
  while nothing waits. The first line is, in this order: a content of
  an unknown version: "Update Cuejack to see this"; ended: "All quiet"
  and "Since" with the time of `at`; stale: the dim "N working", a
  struck Wi-Fi icon and "No update since" with that time (the phone
  knows only that no update came, not why); a need: the needs count as
  a badge, the Mac's state word, the name, and the wait as a larger
  running timer; else "N working" and the newest change: an icon for
  its state (check, cross in signal, slash, play; no state word), the
  name and a running timer. A need adds its line on top, and the calm
  line ("N working" and the newest change) goes faint below it, under a
  hairline. Without a need, a machine that the sender does not see
  shows below as a faint second line: a struck Wi-Fi icon, "NAME not
  counted", or "N Macs not counted". Only the name is cut: the fixed
  words always show, also for a 32-character name (push.R15), because
  they say the counts leave the machine out. The banner has the dark or the
  light tokens by the colour scheme that iOS gives the widget. On the Lock Screen of
  iOS 27.3 that is dark in both appearances, also for a widget without any code or tint
  of ours (simulator, 2026-12-27); the light tokens, forced there, came out a muddy
  yellow. The app's screens stay dark. A running time is `Text(timerInterval:)`: on
  Always On iOS writes it "21:--" in the same width, and a text in the timer style in words that are cut.
  A start past the last date is that date, because the range would trap (`running(since:)`; test:
  `runningTimeTakesEveryStart`).
- rc.R302: A tap on any presentation opens the app with the content's
  `tapURL`: `cuejack://activity` with the need's `machine`, `kind`, `id`
  and `handle`, which `PushPayload(activityURL:)` reads as a
  notification's `cj`, so the tap takes the route of a notification of
  that item (rc.R277, R278). Without a need the URL has no item and the
  app opens as it is. The rows of the expanded island are not links.
  The app's handler is rc.R310. Test: `tapCarriesTheNeed`.
- rc.R303: The widget extension `CuejackWidgets`
  (`dev.cuejack.ios.widgets`, the phone app's project.yml) has one
  widget, the Live Activity. Dynamic Island: compact leading is the
  card, compact trailing one number (the needs badge while something
  waits, whole also with two digits in the narrow island of landscape and beside
  another app's activity; else the working count, faint while stale; none when ended or
  unknown); minimal is the card alone. The island is always dark. The
  app's Info.plist has `NSSupportsLiveActivities`; it does not ask for
  frequent updates. The extension has no entitlement: ActivityKit
  pushes use the app's `aps-environment`. The views are in
  the phone app, built into the extension and into the app (its Debug gallery).
- rc.R353: The expanded island: the card at the leading edge; at the
  center one faint note (stale: "No update since TIME"; else a machine
  not counted, drawn as on the banner, rc.R301; else the waiting need's state word) above the counts
  ("working", and "needs you" while something waits); below, rows with their
  timers in the Mac's order, the needs first: at most two (`islandRows`), which is what fits whole in the 160
  points that iOS gives the opened island. The space over the note is the camera's, so with a
  note the rows take 8 points from the free space under the counts. The text has
  fixed sizes, whatever the system's text size. Stale rows are dim,
  with gray dots and no timers. Ended: "All quiet" and "Since TIME",
  no rows; an unknown version: "Update Cuejack to see this". The
  gallery (`-cuejack-screen activity-island`) shows it, laid out and cut as iOS 27.3
  does it. Test: `openedIslandShowsTheRowsThatFit`.

## Not proved without a real phone

That iOS starts the activity at the move from active and gives an
update token while the app goes to the background, and that the
token's write reaches the Mac before the channel pauses (else it goes
at the next foreground); that a tap opens `cuejack://activity` in the
app without a registered URL scheme; that an update
by push arrives and redraws; that the motions of rc.R477 are as smooth
there and play for a pushed update as for one from the app; the stale look at the stale date; the look on the real Lock
Screen, in the island, in StandBy, on the Watch and in the Mac's menu
bar.

## Code map

- the phone app's LiveActivity.swift:
  `ActivityContent` (`face`, `shownCard`, `tilt`, `tapURL`), `CuejackActivityAttributes`, `PushActivity`,
  `PushPayload(activityURL:)`, `pushActivity`, `pushActivityEnd`.
- the phone app's ActivityViews.swift: `ActivityPalette`,
  `ActivityCard`, `ActivityBanner`,
  `ActivityChange`, `ActivityNotCounted`, `ActivityCompactCount`,
  `ActivityCounts`, `ActivityRows`.
- the phone app's CardView.swift, `CardArt.swift`: the card
  (rc.R404).
- the phone app's CardMotion.swift, `BriarArt.swift`: `MovingCard`, the turn and
  the briar (rc.R477, R478).
- the phone app's CuejackWidgets.swift: the widget bundle and
  `CuejackLiveActivity`.
- the phone app's ActivityStart.swift: `ActivitySystem`,
  `ActivityKeep`, `activityWish`, `readContent`, `activitiesRead`,
  `activityToken`, `activityEnded`, `leavingForeground`.
- the phone app's Push.swift: `Wish`, `Slot`, `take`,
  `reconcile`, `write`, `forgetting` (both wishes).
- the phone app's PushLive.swift: `LiveActivitySystem`.
- the phone app's ActivityPreview.swift: the Debug gallery
  (`-cuejack-screen activity`, `activity-island`).
