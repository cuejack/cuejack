# Remote Control: conversation freshness

## Purpose

The iOS conversation's cached text, catch-up, read retry and reading
position through channel changes. Part of the rc module; conversation
content is in rc-conversation.md, the native channel in rc-channel.md,
and the display-only disk cache remains owned by the existing app model.
It adds no unread persistence, a second cache or a reconnect owner.

## Rules

- rc.R125: Conversation freshness (the owner, 2026-10-31). Cached and last
  accepted text stay readable throughout a channel loss, catch-up and read
  failure. The app observes the existing
  channel's incarnation, without another reconnect controller. A down
  channel shows the no-connection icon beside the navigation title, with
  the Mac's name as its short subtitle. A connected channel awaiting
  history shows a small spinner beside the title. Their accessible labels
  are "Reconnecting to <Mac name>" and "Updating messages". Only an
  accepted, completed catch-up on the current channel ends updating,
  including an empty answer. A handshake, status answer or discarded
  history answer cannot do so.
  The screen follows rc.R192's gap grace with the same policy
  (`ReadGap`, the store's): a gap starts at a channel loss or the return
  to the foreground and ends with that accepted catch-up, judged on the
  state it installs (after a new epoch the replaced state still says
  updating), so each later loss gets its own full quiet time. For its first
  2 s the screen shows what it showed before (no indicator, no Retry);
  then the states above; a channel still down at 30 s also dims the
  thread (opacity 0.6, as a machine's rows). The model keeps the channel's
  own state (`channelFreshness`) apart from what shows; a known stop (the
  connection's lifetime ended) shows at once.
  An unavailable answer keeps the owner waiting on the same stream,
  without polling or another subscription; a replacement channel requests
  one catch-up. Foreground return requests catch-up even on the same
  channel. The existing bounded display-only disk cache supplies no
  cursor or controls.
  Tests: AppModel `ConversationFreshnessTests` (cache, discarded answer,
  empty catch-up and channel replacement); `ConversationGapTests`
  (`lossIsQuietAtFirst`, `lossShowsThenDims`, `shortLossShowsNothing`,
  `acceptedEpochCatchUpEndsGap`);
  the phone app's checks (`FreshnessTests`).
- rc.R126: History read retries. The first failed follow or older-page
  read shows a circular-arrow Retry button in the trailing navigation item
  (accessible label "Retry") and keeps the text. Its owner
  (`ConversationModel`) retries after 1, 2, 4, 8, 16, then at most 30 s;
  success resets that read's delay. Retry cancels the delay or in-flight
  read and reads at once; it requests a new stream answer even without
  new messages. A live answer cannot clear a failed older page. Pause,
  close and connection replacement cancel old reads and delays; stale
  answers cannot clear freshness or the current error. These retries send
  only reads: the outboxes and operation keys keep rc.R62, R80. Tests:
  AppModel `ConversationFreshnessTests` (controlled clock, bounded backoff,
  immediate Retry, pause/close, older-page error and unchanged cursor),
  existing `TaskReportBoundary` and CuejackKit `SendResilienceTests`.
- rc.R127: Reconnect while reading keeps rc.R109. Status shares the
  inline navigation title and Retry uses its trailing item (the owner,
  2026-10-31). There is no status band or reserved space above the thread.
  The navigation bar keeps its height across states. It neither replaces
  the thread nor changes its scroll position or follow state. A
  connectivity change is not new content and adds no jump-button dot. Common states and actions use icons, a spinner and
  buttons, not sentences (the owner, 2026-10-31). The composer disables Send
  while it cannot send; it adds no line to repeat that state. Tests:
  the phone app's checks (`FreshnessTests`: real drag on the conversation thread, then reconnecting, updating, failed and fresh
  keep the same reading row and jump state); `ScrollTests` still checks
  growing output, fresh tails and older pages. Shots capture the three visible states in the app's dark design, on synthetic
  cached rows using the real conversation thread, with no Mac or harness.

## Code map

- the phone app's ConversationModel.swift: cached text, channel
  freshness, follow and older-page read retries (rc.R125-R126).
- the phone app's Channel.swift: read-only channel
  incarnation observations; no additional connect or retry policy.
- the phone app's Machines.swift: accepted
  catch-up's channel and explicit refresh of a conversation subscription.
- the phone app's ConversationScreen.swift: the shared navigation
  title/status, trailing Retry and the display-only probe (rc.R127);
  `FollowScroll.swift` keeps rc.R109's scroll behavior.
- the phone app's ConversationFreshnessTests.swift:
  synthetic channel orderings and a controlled retry clock.
- the phone app's FreshnessTests.swift: states and the reading row.
