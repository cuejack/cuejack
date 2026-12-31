# Remote Control: push on the phone

## Purpose

The phone's side of push: the iOS permission, the device token,
its registration on each paired Mac, what a tap opens, the delivered
notifications that the status settles, the app badge, the Settings row
and the Diagnostics lines. The Mac's side is push.md and push-calls.md; the
three channel calls are rc-devices.md (rc.R239-R242). Part of the rc module.

The app composes no notification text: iOS shows the title and body of
the Mac's payload as they are (push.R5). The app reads only the payload's
`cj` member. A notification is a hint; the status read stays the truth.
The Live Activity is rc-activity.md. The token and its registration
(rc.R271 to rc.R275) are in rc-push-registration.md.

## Rules: permission and the Settings row

- rc.R269: iOS asks for notifications at two moments only: at the end of
  a successful pairing while iOS has not asked yet, and when the owner
  presses the Settings row that reads "Allow". Never at launch. iOS
  shows its alert once, with its own words (alert, sound, badge); after
  an answer the app never asks again. The pairing's outcome does not wait
  for the answer. The permission is read at launch and at each return to
  the foreground, because the owner changes it in iOS Settings. Tests:
  `askedAtTheFirstPairingOnly`, `notAskedThenAllowed`, `denied`;
  on the simulator's iOS, `testNotificationsRowAsksThenOpensIOSSettings`.
- rc.R270: Settings has one row, "Notifications", in its own section
  after the machines. Its value is the iOS permission: "Allow" (not
  asked; a press asks), "On" or "Off" (a press opens iOS Settings at this
  app, where the switch is). Off has a struck bell. It is not a mode and
  the app has no switch of its own (rc.R190). Tests: as
  rc.R269. Tests: `PushPermissionTests.denied`,
  `PushPermissionTests.notAskedThenAllowed`.

## Rules: taps

- rc.R276: A tap gives the app the payload's `cj` member and the title
  that iOS showed. A payload the app does not know (no `cj`, another
  `v`, an unknown kind, a missing or mistyped member) opens the app as
  it was. Tests: `ignoresWhatItDoesNotKnow`, `tapWithoutATarget`,
  `PushDesk.tapRoutesEachKindFromAColdStart`.
- rc.R277: Where a tap leads. A need (`approval`, `question`, `resolve`,
  `prompt`, `connection`) opens Need you with its card in focus
  (rc.R278); a `reply` opens its session's conversation; a `summary`
  opens Need you. The Mac is the one the payload names, whichever
  machine the Home filter shows, and only among the machines paired
  now: a Mac that revoked this phone keeps its entry and its cached
  snapshot, and neither is a destination (a need then opens Need you
  without a focus, a reply the app as it was). `cj.machine` is the app's id of
  the pairing too (rc.R419), so a tap that starts the app finds it once the
  stored machines are read. A payload of a Mac that is not paired opens Need
  you without a focus, and a reply the app as it was. An open sheet closes.
  The tap is held in memory only: a later
  launch has none to replay. Tests: `tapRoutesEachKindFromAColdStart`,
  `tapWithoutATarget`, `revokedMachineIsNoDestination`,
  `coldStartTapForASilentMacTurnsSilentAtItsBound`.
- rc.R278: The focus. While the item is in the queue, its card is
  scrolled to and outlined once (2.5 s); it stays first until the owner
  leaves Need you (rc.R347). A prompt is
  matched by the digest of its id (push.R18). When a current read shows
  the item settled, Need you shows, first in the list, the notification's
  title with "No longer waiting" (rc.R77's words) until the owner
  removes it; "Nothing
  waits for you." does not show beside it. Current means: the app was in
  front with its stream up at the tap, or a status read came after the
  tap. A snapshot from before the background says nothing: it cannot
  have an item that came since. A prompt missing from a cut list
  (service.R158) stays unknown. Until a read speaks, the card from the
  notification shows (rc.R346, R348). A focus whose Mac is not paired
  any more ends. The background ends a focus. Tests:
  `settledItemAfterTheTap`,
  `coldStartTapForASilentMacTurnsSilentAtItsBound`,
  `revokedMachineIsNoDestination`,
  `PushDesk.tapRoutesEachKindFromAColdStart`.

## Rules: delivered notifications and the badge

- rc.R279: At each good status read of a Mac the app removes that Mac's
  delivered notifications whose item the read shows as settled, by the
  item's own identity, and its "N more wait" summaries (the list now
  shows everything). This waits for no write, and no write or Forget
  waits for it. The lookup of delivered notifications is an await.
  After it the app checks again: the pairing is still present and this
  read is still the latest accepted one; else it removes nothing, and
  the latest read is looked up next. One lookup is open at a time for a
  Mac, so a lookup that iOS never answers holds only later removals. A
  notification that iOS delivered after the read was taken stays: that
  read cannot speak for it. So do one of an item that waits, of another
  Mac, of a prompt in a cut list, and one with an unknown payload. A
  cached snapshot removes nothing. The Mac sends no removal push.
  Tests: `removesSettledNotifications`, `whatStillWaits`,
  `olderQuietReadRemovesNothing`,
  `removalNeedsACurrentPairingAndAnOlderNotification`,
  `lookupThatNeverAnswersBlocksNothing`,
  `removalFollowsTheStatusAndTheConversation`.
- rc.R280: A "Replied" notification is no item of the status. It is
  removed when the owner opens that session's conversation on that Mac.
  Test: `removalFollowsTheStatusAndTheConversation`.
- rc.R281: The app icon's badge is the Need you tab's count, merged over
  all Macs (rc.R99, rc.R160). The app sets it when the count changes:
  after a status read, a forget, a revocation, and when it goes to the
  background. No payload carries a badge (push.R5), so the badge does
  not change while the app does not run. Test: `badgeIsTheNeedYouCount`.
- rc.R382: The view's `needs` (kind, id, and a prompt's session handle)
  are `attention.Needs` of its records (push.R1), the selection of the
  menu bar and the pushes. Need you, its tab's count, the Home banner
  and the badge take only the approvals, questions, owner-resolution
  tasks, prompts and connection requests that `needs` names, so the app
  keeps no copy of that rule. An approval a live agent answers once, a
  question that is neither URL nor escalated, and a task without a
  report stay out; Home follows the
  same selection (rc.R385), so such a task is a neutral stall card
  there (rc.R384). Every pending
  approval and question that `needs` does not name, from the view's
  whole lists, is in a fold after the queue, "Agents answer these · N",
  closed and outside the count; open, it shows their cards, so the phone
  can open and answer each one whatever its Home row offers. Home's
  Review or Answer keeps its request until the card is reached: Need
  you opens the fold that holds it, scrolls until the card's row exists
  (the list is lazy), then outlines it once; the request ends there, or
  when its record leaves, or after 10 s. A push item `needs` does not
  name no longer waits (`StatusView.waits`). A view without `needs` (a
  status cache an older build wrote; the Mac always sends a list) has an
  unknown selection, never an empty one: Need you then hides none of its
  records (every approval, question, connection, prompt and task that
  waits for the owner, as before this rule) but draws them neutral, with
  no tab badge and no Home banner from them, the fold names none of
  them, a push item of it neither waits nor not, and the badge keeps its
  last count until a live view brings the selection. A decision made on the phone is "settled" only
  when its record left the status, in the queue or not. Tests:
  `TestViewNeedsAreTheSharedSelection`, `needYouIsTheSharedSelection`,
  `cacheWithoutTheSelectionIsUnknown`, `agentAnsweredDoesNotWait`,
  `ContractTests.nativeChannel`; on the simulator,
  `testReviewFromHomeLandsOnItsCard`.
- rc.R282: In front, the app shows no banner and plays no sound for a
  push: Need you already has the item. No automated test: it is iOS's
  delegate call (needs a check on a device).

## Rules: Diagnostics, the payload contract, the project

- rc.R283: A machine's Diagnostics (rc.R139) has three push lines after
  "Last pong", from `push.state` (rc.R241), read when the screen shows:
  "Push" (Registered, with "sandbox" for a sandbox token; else Not
  registered, Not asked yet, or Off on this phone; while the phone's
  wish is not settled, rc.R274, "Not confirmed yet", and "Not accepted
  by this Mac" when it is refused: the Mac's state is shown as this
  phone's only when the Mac took this phone's wish), "Last push" (when
  Apple last took one for this device) and "Push sender" (the Mac's
  sender: Ready, No key on this Mac, Key refused by Apple, Key
  unreadable, Off). When iOS gave no token, a line shows iOS's reason.
  Tests: `diagnosticsState`, `callsAndState`.
- rc.R284: The payload contract is a file that the Go sender writes:
  `push-payloads.json` holds the bytes of `Alert.Encode` for every kind,
  and `TestPayloadFixture` (internal/push) fails when the committed file
  is not what the sender writes now. The Swift tests decode that file
  and route its payloads, so the two sides cannot drift. The app ignores
  a `cj.v` it does not know. Tests: `TestPayloadFixture`,
  `decodesTheSendersPayloads`, `ignoresWhatItDoesNotKnow`.
- rc.R285: The project definition (the phone app's project.yml) has the
  two entitlement entries: `aps-environment` (Push Notifications) and
  `com.apple.developer.usernotifications.time-sensitive`. The app sets
  no interruption level and asks for no time-sensitive option: the level
  is the payload's (push.R5), and iOS applies it only with the
  entitlement. Check: `release-check.sh` reads both from the built app.

## Not proved without a real phone

The simulator gets no APNs push. These stay for a check on a device: that iOS issues a token for the signed build; that a
push arrives and shows the Mac's text; time-sensitive delivery through a
Focus; a tap from the lock screen and from a cold start through iOS's
own delegate call; the foreground silence (rc.R282); removal from the
real Notification Center; the badge on the Home Screen.

## Code map

- the phone app's Push.swift: `PushPayload`,
  `StatusView.waits`, `PushState`, `PushEnvironment`, the three calls.
- the phone app's Push.swift: `PushModel` (`Wish`, `Link`,
  `renew`, `reconcile`, `write`, `nextSeq`, `forgetting`, `lookUp`),
  `PushSystem`,
  `AppStore.destination(for:)`, `focusState`, `refreshBadge`.
- the phone app's PushLive.swift: `LivePushSystem`, the app
  delegate's callbacks, `NotificationsRow`, `PushDiagnostics`,
  `PushGoneCard`.
- the phone app's AppStore.swift (`runPoll`, `pair`, `forget`),
  `CuejackApp.swift` (`takeTap`), `NeedYouView.swift` (the focus).
- the phone app's PushTests.swift: the row on the simulator's iOS.
- Debug launch controls (`Launch`): `cuejack-push`, `cuejack-push-token`,
  `cuejack-push-tap`, `cuejack-open-diagnostics`; none in a Release
  build (`release-check.sh`).
