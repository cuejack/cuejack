# Menu bar: the limit cards

## Purpose

The provider limit cards of the Usage tab, below the Tokens and
Agents cards (the decision log, 2026-11-14, "Limit cards on the phone": the menu bar
draws the same merged document as the phone). The daemon
shapes the document (limits-view.md, usage.R63-R69): each card's
reading, its machine, the bar, the projection and its words, the reached
limits. The controller reads it and words its instants at each poll;
the page draws the model. Part of the menu bar module (menubar.md).
The card's look is menubar.R15 (menubar-presentation.md).

## Rules

- menubar.R180: One source. The cards are the daemon's limits document
  (`Client.LimitsView`, `GET /v1/limits/view`, usage.R69) in
  `Model.Limits`; the status's usage list draws no card (it stays for
  the 90 % and 100 % notifications, menubar.R4). The menu bar makes no
  percent, bar part, projection or sentence: they are the document's.
  Before the Usage tab asked, there is no model and no card. Tests:
  `TestLimitsRead`, `TestLimitCards`.
- menubar.R181: Reads. The document is read only after the Usage tab
  asked (its `tokens` action, menubar.R150) and while the popover is
  open, after the tokens and in the same poll: at once for a first read
  and after a failed one (Retry, or the tab's next ask), else at most
  once a minute. A choice of the Tokens page does not read it again. One
  call within 12 s (the daemon's 8 s for the paired machines are inside
  it). A failed read keeps the last good document and marks it. Test:
  `TestLimitsRead`.
- menubar.R182: The clock. Each poll words the kept document again at
  its own time: the age in the freshness slot, the reset labels; a card
  takes its `aged` state after its `staleAt` (`Account.At`, usage.R84)
  and a window resets at its `resetsAt` on this clock; a stale card and
  a reset window draw no projection, an old card keeps it (usage.R84);
  a forecast's time left is worded at this clock from the document's
  `fullAt` and the window's reset (`limitsview.FullIn`, usage.R98), in
  the window's line and the summary row, so a kept document counts down;
  a passed time, or one not before the reset as worded, is not said.
  Tests: `TestLimitCardsAgeOnThisClock`,
  `TestKeptLimitsDocumentCountsDown`, `TestFullWordsBeforeTheReset`,
  `TestLimitsRead`, `TestLimitCards`.
- menubar.R183: The card on the Limits page (the owner, 2026-11-20 and
  2026-11-23). Line 1: logo, provider name, then the qualifier in the quiet
  color only when
  two cards would look the same (the account key when a provider has
  cards of more than one, "default home" for the harness's default; the
  machine when a key has more than one card, menubar.R205; "MACHINE · no
  reading" for a card of refusals only), and the plan tag (the tier, usage.R78;
  none without one). Under it only the freshness slot (menubar.R196). The
  name's tooltip is "from SOURCE · MACHINE · AGE" (the readable source of
  menubar.R15). A stale card's fills and percents are faded; an old one's
  are not. "K of N windows unread" (usage.R79) is a quiet line of the
  card. Tests: `TestLimitCards`, `TestLimitUnreadLine`,
  `TestWebSamePathWorkspacesAndIdleSession` (accounts); `make menubar-shots`
  (`limits-old`, `limits-stale`, `limits-unread`).
- menubar.R184: A window on one line: its name (in one column as wide
  as the card's longest name, under its group's heading, usage.R79), the
  bar with the 90 % tick and the projection (a light segment from the fill to
  the projection's end, green, amber when the window will be full before
  its reset), the percent (the warning icon and `caution` at 90 % or
  more, menubar.R207). After its reset: "Reset · waiting for a read" in the bar's
  place and "—". A window no use started (usage.R80): 0 % faint, an
  empty bar. The projection and its words are drawn for a fresh and an
  old card, never for a stale one (usage.R84). A line under it only at
  90 % or more, with the projection's words, or with a limit reached on
  it: the words in amber (the warning
  color at 90 % or more, or "Limit reached"), then the reset label.
  Tests: `TestLimitCards`, `TestFullWordsBeforeTheReset`; `make
  menubar-shots` (`limits-NAME`).
- menubar.R185: "Limit reached" (an active usage limit, limits.R6): on
  the window that the limit is of (`window`), in the warning color in
  place of the words; a limit of no window is a line of the card
  ("Limit reached · MODEL · resets in 17 h 30 min"). Its life is its own
  reset time, never the reading's: after its own reset on this clock it
  is not shown (the document puts it on a window only when it ends with
  it, limits.R6). Test: `TestLimitReachedOnTheCard`.
- menubar.R189: A limit with no reset time (limits.R9) is a line that
  says so and when it was seen: "Limit reached · fable · reset time
  unknown · seen 20 min ago" (the card's age words; "seen Sun 17:22"
  after a day), never as a fresh fact (limits.R10). A kept document's
  limit goes at its `until` on this clock, else at its reset time.
  Tests: `TestUnknownResetLimitLine`, `TestKeptLimitDocumentEndsAtUntil`.
- menubar.R186: Lines above the cards: a failed read over the last
  document ("Not read · figures of HH:MM", Retry, which asks again), and
  each machine without an answer with the usage view's line and its
  reason as the tooltip. "No usage readings yet" when the document has
  no card; the document's cut line below the cards. Tests:
  `TestLimitCardsLines`; `make menubar-shots` (`limits-failed`,
  `limits-away`, `limits-none`).
- menubar.R187: The shots have the states
  (`limitstest.States`) worded at their clock (`TestLimitsFixture`
  writes them for `render.cjs`); the popover fixture's Usage tab has
  the state "over". Tests: `TestLimitsFixture`,
  `TestPopoverPresentationFixture`.
- menubar.R188: The page draws the model as it is, below the Tokens
  card: one card per account, the projection segments, the words and
  "Limit reached", with the page checks of menubar.R15 (sizes, weights,
  monospace for numbers, contrast, clipping) in both appearances.
  `make menubar-shots` (`limitsPass`, `limits-NAME`).

- menubar.R191: The Limits card (the owner, 2026-11-20: A+B, the label
  "Limits"; 2026-11-23: one slot, one kind). Under the Agents card: one row per
  card of the document, in its order:
  logo; line 1 the provider name with the card's qualifier (menubar.R183),
  the bar and the percent of the card's tightest window, chosen in Go
  (`top`): a limit reached on it, then full before its reset at its pace,
  then the highest percent; a reset window last. Line 2 is always the
  window (its name with its group), then its status: "Limit reached"
  (warning color), "full in 1 h 10 min" (amber, the projection's
  `short`); a card with no window shows its first line as the status. The
  freshness slot (menubar.R196) is under the bar and the percent, without
  the machine. The status is never shortened: at the popover's width a
  long name is cut with "…" before it (the shots check the
  drawn status at 380 px). A click opens the Limits page (a back
  row "Usage", the label "Limits", the quiet lines, the cards); the Usage
  tab and the back row return. Without a card: "No usage readings yet"
  and the card does not open. Tests: `TestLimitSummaryRows`,
  `TestWebDraftsFocusAndCheckedSurvivePolls`; `make menubar-shots`
  (`limits-summary-NAME`).
- menubar.R192: The time state (the owner 2026-11-20). While the pointer is on
  a window's line, the bar's fill is
  the time passed (from `startsAt` to `resetsAt` at the poll's clock),
  a marker stays at the use (amber when the window will be full, and
  at 90 % or a limit reached, faded on a stale card) and the
  value is the time left ("45m", "2h 30m", "1d 18h", "2d"), in 160 ms
  (none with Reduce motion); the line keeps its height and the line under
  it stays. Without a bar the words take its place: "Starts at first
  use" (usage.R80), "Length unknown" (with the time left), "Reset ·
  waiting for a read", "Reset time unknown". The line's tooltip is the
  full reset ("resets Sun 08:00"); its accessible label has the percent,
  the time passed and the reset always. Tests: `TestLimitTimeState`;
  `make menubar-shots` (`limits-hover`).
- menubar.R196: The freshness slot (the owner, 2026-11-23): one place, the
  right end under the bar on a summary row and under the name on a card, and
  one grammar over the
  document's typed state (usage.R84; `LimitFresh`, worded at each poll):
  fresh, the slot is empty; old, the age in the quiet color ("5 h ago"),
  not faded; stale, the read-error icon and the age in the warning color,
  the row or card faded, and on the card the reading's machine after the
  age unless the qualifier names it (menubar.R205). The icon and the age never shrink;
  a long machine name gives way with an ellipsis, and the tooltip and the
  accessible text keep it whole. The word "Stale" is not on the
  screen: the slot's tooltip and accessible label are the whole sentence
  ("Updated 5 h ago", "Stale · not read since 40 min ago on MacBook
  Pro"). The page computes no state. Tests: `TestLimitFreshnessSlot`,
  `TestLimitCards`, `TestLimitCardsAgeOnThisClock`,
  `TestLimitSummaryRows`; `make menubar-shots` (`limitsPass`: each row's
  slot, icon, fade and tooltip; a 40-character CJK machine name keeps
  the icon, the age and the percentage inside the 380 px popover in both
  appearances; `limits-old`, `limits-stale`, `limits-longname`,
  `limits-summary-morning`).
- menubar.R205: Two cards of one key. When the document has more than one
  card of a provider and account key (readings that show no one account,
  usage.R101), each card names its machine in the qualifier, and the
  stale slot then leaves the machine out: the qualifier names it (the owner,
  2026-12-02, the decision log "Limit cards merge only on reading evidence";
  the form before 2026-11-27, no new form). Tests:
  `TestLimitFreshnessSlot`, `TestLimitSummaryRows`; `make menubar-shots`
  (`limits-summary-morning`).

## Code map

- `internal/menubar/limits.go`: `LimitsView`, `limitsDue`,
  `readLimits`, `presentLimits`, `shapeLimits`, `limitCard`, `freshSlot`,
  `top`, `timeState`, `countdown`.
- `internal/menubar/web/index.html`: `limitsEntry`, `limitsPage`,
  `freshSlot`, `limitName`, `limitBar`.
- `internal/menubar/web/render.cjs`: `limitsPass`.
