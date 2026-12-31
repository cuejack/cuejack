# Remote Control: push token and registration on the phone

## Purpose

How the phone gives its APNs device token to each paired Mac and takes
it back: the token, the environment, the numbered wish that orders the
writes, and unregister on denial and on Forget machine. Part of the rc
module's push on the phone; its purpose, other rules and code map are
in rc-push.md.

## Rules

- rc.R271: At every start of a Mac's status stream (launch, return to
  the foreground, a pairing), at the stream's first good read, the app
  takes a new wish for that Mac with a new number (rc.R274) and sends
  it: `push.register` (rc.R239) while iOS allows notifications and the
  app has a token. It does so also when the token did not change: the
  Mac deletes a token that Apple ended (push.R11) and tells no one, and
  only a greater number registers again. More reads of one stream send
  nothing. Tests: `oncePerStreamStart`,
  `registersOnEachPairedMacAtEachStart`,
  `GateSystem.oldAnswerAcknowledgesOnlyItsOwnNumber`.
- rc.R272: The token is the APNs device token that iOS gives, in hex. The
  app asks iOS for it at each permission read while notifications are
  allowed, so a token that iOS changed arrives. A token that comes after
  a stream's read, and one that changed, go to every Mac whose stream has
  read; the same token again sends nothing. The token is held in memory
  only, sent to paired Macs only, and never logged or shown. When iOS
  gives none, Diagnostics shows iOS's reason (rc.R283). Tests:
  `tokenArrivesOrChanges`, `diagnosticsState`,
  `PushTests.callsAndState`, `PushRegistrationTests.oncePerStreamStart`.
- rc.R273: The environment is the build's, never a setting:
  `sandbox` for the simulator and for a build whose provisioning profile
  has `aps-environment` `development`; `production` for a profile that
  says so and for a build without a profile (TestFlight, App Store).
  Tests: `environmentFromTheProvisioningProfile`,
  `PushRegistrationTests.oncePerStreamStart`.
- rc.R274: One rule decides what the phone sends a Mac; the Mac orders
  the writes (push.R22), so the phone orders nothing. For each paired
  Mac the phone has a wish: what it wants the Mac to hold now (this
  token and environment, or none; no wish before iOS asked or gave a
  token). A wish is settled only by an answer `applied` for its own
  number. While it is not settled it is sent with a new number: when it
  is new (a token or permission change, and every stream start with a
  good read, rc.R271), when the Mac answered `superseded`, and at the
  next status read after a call without an answer. A new number is above
  every number this install used for any Mac and above every number a
  Mac returned, and not below the clock's milliseconds; the counter is
  kept in the user defaults. So an install that lost its counter and has
  its clock behind gets `superseded`, learns the Mac's number and sends
  the same wish above it. Calls may overlap and none waits for another.
  An answer or a failure of an older number changes nothing of the
  wish: it settles no newer wish, holds none and revives none. Bounds:
  a wish that the Mac answers `superseded` is sent at most 3 more times
  between two status reads, then it stands as refused. The phone keeps
  no evidence that lets it skip a wish: "none" is sent at each of these
  moments like a token, because another writer of the device, or a
  write whose answer was lost, may have registered one since. Accepted
  limit: when the counter or a Mac's number is at 2^53 no greater number
  exists; the wish is refused without a call and the row says "Not
  accepted by this Mac". Clocks do not reach it (milliseconds reach 2^53
  in the year 287396); only a writer that holds the device's credential
  can set it. Diagnostics shows a wish that is not settled (rc.R283). What is not a write has its own
  check (an answer counts only for what is still asked, as rc.R268): a
  pairing that ended applies nothing; of two permission reads that
  overlap, the older answer is not applied; a status poll that was
  replaced while it waited for its connection starts no stream. Tests:
  `reinstallBehindTheMacsNumberIsRepaired`,
  `wishThatTheMacNeverTakesIsRefusedNotHealthy`,
  `noneIsSentAgainAboveANewerWriteOfAnotherWriter`,
  `oldAnswerAcknowledgesOnlyItsOwnNumber`,
  `oldFailureHoldsNothingNewer`,
  `oldAnswerDoesNotAcknowledgeAFailedNewerWish`,
  `failureHoldsOnlyItsOwnWish`, `lateAnswerDoesNotReplaceANewerState`,
  `denialDuringARegistrationHolds`,
  `numbersRiseAcrossMacsLaunchesAndAReinstall`, `failedCallStaysDue`,
  `olderPermissionReadIsNotApplied`, `cancelledPollStartsNoStream`,
  `TestClock.activityWishThatTheMacNeverTakesIsRefused`,
  `TestClock.bothWishesGoAtEachStreamStartAndAfterAFailure`,
  `PushTests.callsAndState`,
  `GateSystem.forgetSaysWhenTheMacDidNotTakeIt`,
  `PushRegistrationTests.unregisterWhileDenied`.
- rc.R275: `push.unregister` (rc.R240) is the wish "none", under rc.R274
  like every wish. (1) iOS refuses notifications: it is sent at each
  stream start with a good read and when the permission turns to
  refused while the app runs. Allowed again registers again. Before iOS
  asked, nothing is sent. (2) Forget machine. The action is for the
  pairing it was confirmed for; a model that a new pairing replaced (a
  delayed or repeated confirmation) is refused before any push call.
  The wish "none" is sent with a new number while the Mac is reached;
  on `superseded` it is sent again above the number the Mac returned,
  at most 3 more times. It waits for nothing else; a call without an
  answer is not sent again (Forget has no next read). A registration
  still on its way has a smaller number, and the Mac ignores it. Then
  the phone drops what it kept of that pairing, whatever the outcome,
  and an answer that comes later revives nothing. The outcome is typed
  (`PushForget`): `applied`, `notReached`, `noAnswer`, `refused` (also
  when no greater number exists, rc.R274: no call). Only `applied` says
  that the Mac holds no token of this phone. For every other outcome
  Settings shows, under the machines, until the next Forget: "NAME may
  still hold this phone's push token. Revoke this device on that Mac: cuejack
  device revoke" (the command takes the device's id, `cuejack device list`),
  but only when this install ever gave a Mac a token, the alert token or an
  activity's (rc.R309; one fact, set before the call, kept with the counter, never reset): a phone that
  never did has no token on any Mac. That fact is not evidence
  about a Mac or a pairing and takes no part in rc.R274: it must never
  skip a wish. A second Forget of the same pairing is the
  same wish and gets its outcome; nothing else is sent for that pairing
  once Forget began. The cleanup is the pairing's alone: when a new
  pairing of the same Mac replaced it while Forget waited, Forget
  removes nothing of the new one (the kit's entry by its pairing id,
  the app's row by its object, the push state by its link), and the new
  pairing's registration has a greater number than the old unregister.
  Accepted residual: a Mac that did not answer `applied` keeps the token
  until Apple ends it or the owner revokes the device there.
  Tests: `unregisterWhileDenied`, `forgetUnregisters`,
  `registrationLandingAfterForgetLeavesNoToken`,
  `secondForgetIsTheSameWish`, `nothingIsSentAfterForgetBegan`,
  `forgetBehindTheMacsNumberIsRepaired`,
  `forgetSaysWhenTheMacDidNotTakeIt`,
  `forgetNoteSaysWhenTheMacMayStillHoldTheToken`,
  `noForgetNoteForAPhoneThatNeverRegistered`,
  `oldForgetRemovesNothingOfANewPairing`,
  `forgetOfAnEarlierPairingDropsNothingOfTheNext`,
  `staleForgetActionTouchesNothingOfTheNewPairing`,
  `denialWinsOverARegistrationOnItsWay`,
  `newPairingAfterAnEndedForgetIsKept`, `forgetIsFencedByThePairing`,
  `TestClock.activityOnlyForgetShowsTheNote`,
  `GateSystem.lookupThatNeverAnswersBlocksNothing`,
  `GateSystem.noForgetNoteForAPhoneThatNeverGaveToken`,
  `GateSystem.noneIsSentAgainAboveANewerWriteOfAnotherWriter`.

## Code map

- the phone app's Push.swift: `PushPayload`,
  `StatusView.waits`, `PushState`, `PushEnvironment`, the three calls.
- the phone app's Push.swift: `PushModel` (`Wish`, `Link`,
  `renew`, `reconcile`, `write`, `nextSeq`, `forgetting`, `lookUp`),
  `PushSystem`,
  `AppStore.destination(for:)`, `focusState`, `refreshBadge`.
- the phone app's AppStore.swift (`runPoll`, `pair`, `forget`),
  `CuejackApp.swift` (`takeTap`), `NeedYouView.swift` (the focus).
