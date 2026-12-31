# Remote Control: the app's start of the Live Activity

## Purpose

The app's part of the Live Activity: the start when the app leaves the
foreground during work, the choice of the sending Mac, the update token
as the second wish, the report of an end and the tap. Part of the rc
module's Live Activity; its purpose, other rules and code map are in
rc-activity.md.

## Rules

The model is `PushModel` (Push.swift, ActivityStart.swift). ActivityKit
is behind `ActivitySystem`: the app's is `LiveActivitySystem`
(PushLive.swift), the tests' is synthetic, so the model is tested
without a device. Tests are in `ActivityModelTests`.

- rc.R304: The start (2026-11-14). When the scene moves
  away from active (iOS starts an activity only while the app is
  visible, so the move from active is the last moment; Control Center
  is such a move too), while iOS allows Live Activities and no
  activity of this app lives, the app starts one with the sender's
  content (push.R23) as it is and a stale date 15 minutes later, when
  that content shows work: `working` or `needs` above 0, and not
  `ended`. The app builds no content of its own. The content comes
  from `push.state`, read at a status read at most once in 15 s for
  each Mac (the bound counts attempts, so a failed read waits too, and
  the last good content stays), one read at a time, and only while iOS
  allows Live Activities. A start that iOS refuses keeps nothing; the
  next leave tries again. No push-to-start. Tests:
  `startsWhenTheAppLeavesWhileWorkRuns`, `refusedStartKeepsNothing`,
  `failedContentReadKeepsTheBound`.
- rc.R305: The sender. A Mac can send when the app reaches it, its
  stream read, its push sender is `ready` and it gave a content. At
  each leave the sender stays while it can send; else the app takes
  the Mac with the fewest machines not counted, the first of the
  app's order among equals. A living activity only changes its sender,
  and the old sender is told by rc.R306. Tests:
  `senderIsChosenStaysAndMoves`, `macThatCannotSendIsNotChosen`.
- rc.R306: The activity is each Mac's second wish under rc.R274, beside
  the alert token, with the one counter and the same code (`take`,
  `reconcile`, `write`): settled only by `applied` for its own number,
  sent with a new number when it is new, at each stream start's first
  good read, after `superseded` (at most 3 more times between reads)
  and at the next read after a call without an answer. The Mac orders
  both kinds by the device's number and a write of one kind leaves the
  other (push.R13), so a write that lands behind the other kind's
  greater number is `superseded` and goes again above it, in either
  order. The wish: for the sender of the living activity, once iOS
  gave its token, `push.activity` with that activity and token; for
  every other Mac that this phone gave an activity's token (`given`,
  kept before the call, because a call without an answer may land),
  `push.activityEnd` of that activity, until the Mac answers
  `applied`; else nothing. Tests:
  `alertWriteBehindTheActivityWriteIsSentAgain`,
  `activityWriteBehindTheAlertWriteIsSentAgain`,
  `bothWishesGoAtEachStreamStartAndAfterAFailure`,
  `activityWishThatTheMacNeverTakesIsRefused`,
  `TestClock.macThatCannotSendIsNotChosen`,
  `TestClock.senderIsChosenStaysAndMoves` the rc.R274 tests.
- rc.R307: The end. iOS reports the activity `ended` or `dismissed`
  (the owner removed it, the Mac's own end arrived, or iOS's bound):
  the app drops it and its sender, and the sender's wish becomes its
  end (rc.R306). An end of another activity changes nothing. The next
  leave with work starts a new one. Tests: `endedByIOSIsReportedOnce`,
  `endedByTheMacTakesTheSamePath`,
  `TestClock.restartAfterIOSEndedItReportsTheEnd`.
- rc.R308: A restart. The user defaults keep the activity's id, its
  sender and `given` (no token: iOS gives it again to each launch that
  watches the activity). At launch the app reads iOS's activities: the
  kept one that iOS still shows is watched again and keeps its sender;
  one that iOS ended while the app did not run is dropped, so its
  sender gets the end at its first read; an activity that iOS shows and
  the keep does not name is taken, without a sender until the next
  leave. Tests: `restartKeepsTheActivityAndItsSender`,
  `restartAfterIOSEndedItReportsTheEnd`.
- rc.R309: Forget (rc.R275) ends the activity on that Mac too: after
  "none", `push.activityEnd` of the activity given to it, by the same
  loop (a new number; on `superseded` again, at most 3 more times; no
  resend of a call without an answer). The outcome is `applied` only
  when the Mac took both. Then its `given` entry goes, and when it was
  the sender the activity has none until the next leave. An activity
  token counts for the Forget note (rc.R275) as the alert token does:
  the one fact is set before either call. Tests:
  `forgetEndsTheActivityOnThatMac`,
  `forgetSaysWhenTheActivityEndGotNoAnswer`,
  `activityOnlyForgetShowsTheNote`.
- rc.R310: The app opens `cuejack://activity` (rc.R302) as a tap on a
  notification with the URL's item and no title (rc.R276-R278): a need
  opens Need you with its card in focus; a URL without an item opens
  the app as it is. Test: `tapOnTheActivityTakesTheNotificationsRoute`.

## Code map

- the phone app's ActivityStart.swift: `ActivitySystem`,
  `ActivityKeep`, `activityWish`, `readContent`, `activitiesRead`,
  `activityToken`, `activityEnded`, `leavingForeground`.
- the phone app's Push.swift: `Wish`, `Slot`, `take`,
  `reconcile`, `write`, `forgetting` (both wishes).
- the phone app's PushLive.swift: `LiveActivitySystem`.
