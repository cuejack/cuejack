# Remote Control: a tapped notification while the app connects

## Purpose

What the iOS app shows between the tap on a notification and the first
read of its Mac (decision "2026-11-15 — After a tap on a notification: a
card from the notification while the app connects"). Part of the rc module:
where a tap leads and the focus are rc.R276-R278 in rc-push.md. Nothing here
decides an
item before a read: a notification has no words of its item (push.R5).

## Rules

- rc.R346: The card from the notification. A tapped need (`approval`,
  `question`, `resolve`, `prompt`, `connection`) whose item is not in the
  queue, or is there only in a snapshot from before the tap (in memory
  after a resume, or the disk cache), shows, at the top of Need you, a
  card drawn from the notification. Only a read that can speak for the
  item (rc.R278's current) gives its live card; until then its cached
  row is left out of the list, so one item has one card. The card has
  its title (agent and task title), the Mac's name, the
  age from iOS's delivery time, the harness and project when the cached
  snapshot knows the agent, and the live card's eyebrow word
  ("Approval", "Question", "Uncertain", "New connection"; "Prompt" for a
  prompt, whose kind comes only with the read). The live card's main
  controls show disabled (Reject and Allow once; Deny and Approve;
  Answer; Show the task; a prompt has none), with "Connecting to MAC…".
  The tap carries the notification's body and delivery time
  (`PushTap`). A second tap replaces the first; a Mac this phone has no
  pairing for gives no card, and one not paired any more ends it.
  Tests: `tapCardUntilTheReadThenTheLiveCardAtTheTop`,
  `cachedNeedsWaitForTheirLiveRead`, `currentTapFindsTheLiveCardAndKeepsIt`,
  `newItemWaitsThenIsReplaced`, `secondTapReplacesTheFirst`,
  `noCardForAMacThatIsNotPaired`.
- rc.R347: The live card. When a read has the item, the live card takes
  the card's place at the top, outlined once (rc.R278), and stays first
  while the owner stays on Need you. Leaving Need you (another tab, a
  pushed page) ends the focus; the next visit shows the list in its
  order. A shown card that leaves the queue (decided, settled) ends the
  focus: the list says the rest, with no "No longer waiting" for it.
  Tests: `tapCardUntilTheReadThenTheLiveCardAtTheTop`,
  `shownCardThatLeavesTheQueueEndsTheFocus`,
  `PushTapCardTests.currentTapFindsTheLiveCardAndKeepsIt`.
- rc.R348: The silent Mac. When no read speaks for the item within 30 s
  (`PushFocus.bound`) of the tap or of the last Retry, the card stays,
  dimmed, with "MAC did not answer. It may still wait." and Retry. Retry
  starts the 30 s again and dials the Mac at once, without its backoff
  (`reconnectNow`, the network change's call, rc.R193). A read that
  comes later still replaces the card. Tests:
  `coldStartTapForASilentMacTurnsSilentAtItsBound`,
  `retryStartsTheWaitAgainAndDials`,
  `PushTapCardTests.cachedNeedsWaitForTheirLiveRead`.
- rc.R349: Need you never says "Nothing waits for you." while a read is
  pending or failed (rc.R161), with a tap or without one: it says it
  only when every paired machine's snapshot is current (a live answer,
  no gap since). Else, with nothing else to show, each such machine has
  one line: "Connecting to MAC…", or "MAC is not reachable" when its
  read failed for the gap's 30 s (rc.R192). The start of a gap is
  observed state (`MachineModel.gapSince`), so the sentence goes away
  at once when a read becomes pending; the other views show the gap
  through `reconnecting` and keep rc.R192's grace. Tests:
  `noEmptySentenceWhileAReadIsPending`,
  `pendingReadInvalidatesTheEmptySentence`,
  `failedReadInvalidatesTheEmptySentence`.
- rc.R350: A summary tap from the background or a cold start shows one
  line at the top of Need you: the notification's body and
  "Connecting…" ("3 more wait · mac-mini · Connecting…"), until a read
  of its Mac after the tap; then the real cards show. In front with a
  current snapshot no line shows. Past 30 s it says the Mac did not
  answer, with Retry (rc.R348). Tests: `summaryLineEndsWithTheRead`,
  `PushDesk.tapRoutesEachKindFromAColdStart`.
- rc.R351: A reply tap opens its conversation (rc.R277); while the
  conversation's read is pending, its last line is "New reply ·
  Connecting to MAC…". The read that ends it is fresh (the reply came)
  or failed (the conversation's own failure state shows, rc.R125). A
  state seen before any pending read changes nothing. Leaving the
  conversation, a need's tap and the background end it. Test:
  `replyLineFollowsTheConversation`.

## Code map

- the phone app's Push.swift: `PushTap`, `PushFocus`,
  `PushFocusState`, `ReplyWait`, `AppStore.take`, `focusState`,
  `focusItem`, `needYouItems`,
  `silenceFocus`, `retryFocus`, `focusShown`, `leftNeedYou`.
- the phone app's AppStore.swift: `MachineModel.current`,
  `reconnectNow`, `readPending`.
- the phone app's NeedYouView.swift: `TapCard`, `EmptyNeedYou`,
  the pinned live card.
- the phone app's ConversationScreen.swift: the reply line.
- the phone app's PushLive.swift: the tap's body and delivery
  time.
