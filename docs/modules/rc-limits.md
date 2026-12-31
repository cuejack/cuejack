# Remote Control: the limit cards' call

## Purpose

The call that sends the Mac's limits view (limits-view.md, usage.R69) to
a paired phone. Split from rc-usage.md on 2026-11-15 by size; the rule
ids are unchanged. Part of the rc module.

## Rules

- rc.R311: `limits.view` is a call of the native channel (rc.R56). The
  answer is the document of `limitsview.Read` with the owner's readings
  (`rc.Owner`'s `LimitReadings`) as its reader, encoded as every reply:
  the document of `GET /v1/limits/view` (usage.R69). Nothing is shaped
  or cut here. Test: `TestLimitsViewCall`.
- rc.R312: Args: `seq` only, a whole number from 0 to 2^53, which comes
  back as sent. Another member, or a number out of range or of another
  type, is 400 with a sentence and no read. Test: `TestLimitsViewCall`.
- rc.R313: One call has the usage view's bound (`UsageViewWait`, 12 s;
  rc.R253), so the paired machines' 8 s are inside it and the Mac's
  refusal comes before the device gives up. Test:
  `TestLimitsViewWaitIsBounded`.
- rc.R314: The documents that the Swift model (`LimitsView`) decodes are
  this call's reply bodies over the states
  (`limitstest.States`), byte for byte, in
  `Fixtures/limits-views.json`; a change of the document fails here
  until the file is written again (`CUEJACK_LIMITS_FIXTURE=write`).
  Tests: `TestLimitsViewFixture`,
  `LimitsViewTests.modelHoldsTheWholeDocument`.

## The phone's screens

Decision "2026-11-14 — Limit cards on the phone". The phone draws the document and computes no
figure. It words the document's instants against the document's clock
(`LimitsModel.documentNow`): the Mac's `asOf` plus the time passed on the phone since
the document arrived, on a monotonic clock (ContinuousClock, which counts
through suspension and sleep). The phone's wall clock is never compared
with an instant of the Mac, so a skewed phone draws what the menu bar
draws. The document lives in memory only and its arrival time is kept
with it; a restart drops both. A kept document takes its `aged` state
after `staleAt` (usage.R84).

- rc.R326: One model (`LimitsModel`) for the Settings row, the Limits
  page and the Home line. One ask at a time; an answer ends an ask only
  with its number; a failed read keeps the last good document and says
  so; another Mac drops it; a Mac without the call is `needsNewer`. The
  row and Home read when they show and have no document of the last
  minute (Home also when the app comes back), as does the page when it
  opens; a pull and Retry read at once. No timer. Test: `LimitsModelTests.reads`.
- rc.R327: One Mac is asked (route B: it merges its paired machines),
  chosen as for the usage pages (rc.R259). The call is `limits.view`
  with the ask's number only (`OwnerClient.limitsView`). Test:
  `LimitsViewTests.call`.
- rc.R328: The Limits page and the push route: `SettingsRoute.limits`;
  the Home line and a limit push open it (push.R40). Test:
  `PushModelTests.tapRoutesEachKindFromAColdStart`.
- rc.R329: The Settings Usage group's third row "Limits". Its end:
  "Limit reached" in caution amber when the provider refused a
  turn (limits near their end are `caution`, never gold or rose); the time left in amber ("full in 1 h 10 min", worded at the
  document's clock from `soon`'s instant and again every 30 seconds,
  usage.R98) when a window will be full within 2 hours (`soon`, shown by
  rc.R332's rule), also of an old card, with no age (the page has it);
  else the fullest window's percent (the window's own text), muted; a
  spinner before a first read. Tests: `LimitsModelTests.entry`,
  `LimitsModelTests.keptDocumentCountsDown`,
  `LimitsModelTests.homeFollowsItsCard`.
- rc.R330: The page has one card per account, in the document's order.
  Line 1: the provider's logo and name, then the qualifier in the muted
  color only when two cards would look the same (`qualifier`), and the
  tier tag (the document's `plan`, none when the source gives none,
  usage.R78). The qualifier: the account key ("default home" for "")
  when the provider has cards of more than one key; the machine when a
  key has more than one card (rc.R380); "MACHINE · no reading" for a
  card of refusals only. Under it only the
  freshness slot (rc.R361) (the owner, 2026-11-23; before, a caption under the
  name mixed the account, the machine and "Stale · MACHINE · AGE"). Status
  lines under the rows: a limit of no window and "K of N windows
  unread" (N the windows, `windowsCut` and `windowsUnread`, usage.R79).
  Test: `LimitsModelTests.qualifier`, `LimitsModelTests.groupsAndUnread`.
- rc.R331: A window is one row (rc.R356): its name, the bar (8 points,
  the 90 % tick) with the projection's light segment from the fill to the
  projection's end, amber when the window will be full, and the percent
  (the warning icon and `caution` at 90 % or more; faint at 0 % for a
  window no use started, usage.R80, whose bar is empty). A reset window
  has "Reset · waiting for a read" in the bar's place and "—" as its
  value. The line under the row shows only when it matters: "Limit
  reached" (`caution`) with the reset when a limit is on the window;
  on a card that is not stale, the projection's words (`caution`) before the reset, or the reset alone at 90 % or
  more. Every other reset time is in the time state (rc.R355). No
  projection for a stale card or a reset window; an old card keeps its
  projection and its line (usage.R84); only a stale card's fill and
  value are faded; words whose time passed, or that are not before the
  reset as the line words it, are not said (usage.R98); a limit after
  its own reset is not shown, never by the reading's
  (limits.R6); a limit of no window is a line of the card. Tests:
  `LimitsModelTests.meter`, `LimitsModelTests.lineUnderRow`,
  `LimitsModelTests.fullWordsBeforeTheReset`.
- rc.R332: The Home line, under Need you, only when the document's
  `soon` holds at the document's clock: a refusal ("Claude · limit reached
  · resets 16:50") until its reset, or a window
  full within 2 hours ("Claude 5h · full in 1 h 10 min"), on the `well`
  card with a `caution` icon while its time has not passed, its window has words at the
  document's clock (usage.R98, with the window's reset), and its card
  (the one of the line's provider, account and machine, rc.R381) is not stale on the
  document's clock: the
  one rule that shows a projection on the Limits page (`projects`), so
  the page, the line and the Settings row agree; no such card, no line. The time left is worded at the document's clock
  (usage.R98). The line of an old card ends with the reading's age ("23
  min ago", muted, before the chevron; the line's `observedAt`). A tap
  opens the Limits page. Tests: `LimitsModelTests.home`,
  `LimitsModelTests.homeFollowsItsCard`,
  `LimitsModelTests.keptDocumentCountsDown`,
  `LimitsModelTests.fullWordsBeforeTheReset`.
- rc.R354: A limit with no reset time (limits.R9) is never drawn as a
  fresh fact (limits.R10): its card line is "Limit reached · fable ·
  reset time unknown · seen 2 d ago", the Home line "Claude · limit
  reached · reset time unknown · seen 2 d ago" and the Settings row
  "Limit reached · seen 2 d ago", by the document's `seenAt` on the
  document's clock. A kept document's
  limit goes from the card, the Home line and the row at its `until` on
  the document's clock, else at its reset time. Tests:
  `LimitsModelTests.unknownReset`, `LimitsModelTests.keptDocumentEndsAtUntil`.
- rc.R355: The time state (the owner, 2026-11-20: a tap). A tap on a row puts
  it in its time state; a tap on it again, or on another row, ends it (one row
  at a time
  on the page), and leaving the page ends it. In it the bar's fill is the
  share of the window's time passed, from the document's `startsAt` to
  `resetsAt` on the document's clock (the time color); a marker stays at the
  used percent, `caution` at 90 % or more or when the projection
  says full before the reset, else `live`, faded on a stale card; the
  value is the time left, whole minutes rounded up ("45m", "2h 30m",
  "3h", "1d 18h"). With no bar to draw the bar's place has words: "Starts
  at first use" (a window no use started, value "—"), "Reset · waiting
  for a read", "Length unknown" (no `startsAt`; the value still counts
  down), "Reset time unknown" (value "—"). The row's height and the line
  under it do not change; the switch takes 160 ms, ease-out. The row's
  accessible label always has the percent, the share of the time passed
  and the full reset ("resets 18:00" within a day, "resets Tue 09:00"
  later), and it is a button. Tests: `LimitsModelTests.timeState`,
  `LimitsModelTests.countdown`, `LimitsModelTests.tap`.
- rc.R356: One line per window (the owner's choice for the iPhone, 2026-11-20).
  The rows of a card share their columns: the name column as wide as the card's
  longest name, the bar, the value
  (66 points, right-aligned, monospace); each row is at least 28 points
  high. A window's `name` is on its row and its `group` is a heading
  (footnote, faint) above each run of one group, in the document's
  order. Test: `LimitsModelTests.groupsAndUnread`.
- rc.R361: The freshness slot of a card (the owner, 2026-11-23): the right end
  under the name, over the document's typed state (`LimitsWords.freshness`:
  Account.At's rule
  on the document's clock, fresh until `staleAt` and `aged` strictly
  after it; nothing else decides it). Fresh: no slot. Old: the age, muted ("5 h ago"), not
  faded. Stale: the read-error icon
  (`exclamationmark.arrow.triangle.2.circlepath`) and the age in the
  warning color, with the reading's machine after it unless the
  qualifier names it (rc.R380) ("40 min ago · MacBook Pro"). The icon and the age
  never shrink; a long machine name gives way with an ellipsis (shots `limits-longname`, `limits-longname-xl` with Dynamic
  Type one step up). "Stale" is not on the
  screen; the slot's accessible label is the sentence ("Updated 5 h
  ago", "Stale · not read since 40 min ago on MacBook Pro"), and a row's
  label still ends with "stale". The Settings row stays as it is
  (rc.R329). Tests: `LimitsModelTests.freshnessSlot`,
  `LimitsModelTests.freshnessTable` (limitsview's shared table),
  `LimitsModelTests.meter` (a kept projection aged on the phone),
  `LimitsViewTests` (the fixture's states).
- rc.R333: Quiet lines of the page: a failed read over the document
  ("Not read · figures of HH:MM", Retry), a Mac that needs a newer
  Cuejack, each machine without an answer (the document's line). With
  no document: "Reading limits", or "No machine answered" with the
  reason and Retry. "No usage readings yet" for a document with no
  card; the cut line below the cards. Test: `LimitsModelTests.quiet`.
- rc.R334: Shots (`limits-*`): the
  row, the page in each state, rows in their time state
  (`-cuejack-limits-tap CARD/WINDOW`, `limits-*-tap*`) and the Home
  line, on the documents' clock in UTC (`LimitsPreview`, Debug builds only).
- rc.R380: Two cards of one key. When the document has more than one card
  of a provider and account key (readings that show no one account,
  usage.R101), each card names its machine in the qualifier
  (`LimitsWords.twins`), and the stale slot leaves the machine out: the
  qualifier names it (the owner, 2026-12-02, the decision log "Limit cards merge
  only on reading evidence"; the form before 2026-11-27, no new form).
  Tests: `LimitsModelTests.qualifier`, `LimitsModelTests.freshnessSlot`.
- rc.R381: The Home line's card is the one of its provider, account and
  machine (`soon.machine`, limits.R14), never another card of the same
  key. Test: `LimitsModelTests.homeFollowsItsCard`.

## Code map

- `internal/rc/limits.go`: `limitsOp`, `Limits`;
  the phone app's Limits.swift: `LimitsView`,
  `limitsView(seq:)`.
- the phone app's Limits.swift: `LimitsModel`, `LimitsWords`
  (`caption`, `groups`, `time`, `countdown`, `accessible`, `toggle`);
  `LimitsPage.swift`: `LimitsPage`, `LimitCard`, `LimitRow`,
  `LimitsHomeLine`, `LimitsSource`, `LimitsPreview`; the row is in
  `SettingsView.swift`, the line in `SessionsView.swift`.
