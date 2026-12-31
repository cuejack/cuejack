# The limit cards' document

## Purpose

One document that the phone's Limits page and Home line and the menu bar draw
(the decision log, 2026-11-14, "Limit cards on the phone"). One Mac reads
its own provider readings (usage.md) and asks its paired machines for theirs,
merges them and computes the projection. A screen computes no figure. The
limit rows that it shows are limits-cards.md's (limits.R5-R7); the projection (usage.R65, R66) is in
limits-projection.md; the readings route between machines is
federation-usage.md (federation.R102-R105); the phone's call is
rc-limits.md (rc.R311-R314). Part of the usage module (usage.md).

## Rules

- usage.R63: The merged reading. `limitsview.Read` makes one owner read
  across machines (`Service.LimitReadings`): this machine's own readings
  and, at the same time, each viewable paired machine's (federation.R102),
  with the usage view's bounds (remoteWait of 8 s for all peers,
  usagePeersMax). The readings of one provider and account key (a
  harness home path, "" for the default) are grouped by the evidence of
  their windows (usage.R99-R101; the owner, 2026-12-02, the decision log "Limit
  cards merge only on reading evidence"): a group's newest reading
  (`observedAt`) is its card, taken whole, with its machine; no window
  comes from another reading. Clocks of two Macs are compared as they
  are. A card is fresh only
  while that newest reading is not past its stale age (usage.R91),
  then old or stale (usage.R84); `staleAt` says when. A machine that does not answer, or answers 404 or a
  answer of another wire version (federation.R110), is in `machines` with its typed state and in `away` with
  the usage view's line (usage.R42); its readings are not guessed. Tests:
  `TestMergeTakesTheNewestWhole`, `TestKeysHaveTheirOwnCards`,
  `TestMergeNamesTheAbsentMachines`,
  `TestLimitsViewRoute`.
- usage.R99: Evidence windows. A window of two readings of one key is
  evidence of their account when it has the same id on both and on both
  a known reset after the document's time (`runningWindows`): so not the
  epoch (agy's 1970-01-01) and not a passed window, and not the unstarted
  shape on either side (the read's time plus the length, usage.R80). A
  Claude week at 0 % after its reset counts: its reset is the account's
  fixed anchor, not the read's time. A used percent alone is no evidence.
  Two resets match when they differ by at most 2 seconds (the owner,
  2026-12-15: Codex gives integer epoch seconds, and readings of one
  account on two Macs can differ by 1 s; the old 5 minutes only added
  collisions). A window that one reading did not carry (`windowsUnread`,
  `windowsCut`) is no evidence and cannot conflict. Tests:
  `TestSameAccountMergesOnMatchingResets`, `TestResetsMatchWithinTwoSeconds`,
  `TestUnusedOnBothMacsStaysApart`, `TestTwoAccountsStayApart`.
- usage.R100: Merge pairs and conflicts (`relate`). A conflict is an
  evidence window whose resets do not match, or whose used percent on
  the newer reading is 2 points or more under the older one's (2 points
  cover two roundings of one figure; readings less than 2 minutes apart
  are unordered and give no decrease). A merge pair has at least one
  evidence window, no conflict, and on each reading one of its longest
  running windows (by `minutes`) among the evidence, and, when the
  provider's plugin declares its longest window (usage.R102), an
  evidence window of that length on both readings (one side's length alone let
  the machine order decide). So a match of Claude's 5 h window alone (its
  resets fall on whole hours) never merges: also when both readings lack the
  week or carry it without a reset, the cards stay apart. One
  rule for every provider, no table and no provider name in limitsview. Known
  cost: a blanket reset of a provider's counters looks like a decrease and
  splits one account until the older Mac reads again. Tests:
  `TestDecreaseOnTheNewerReadingSplits`,
  `TestClaudeFiveHourMatchAloneDoesNotMerge`,
  `TestDeclaredLongestWindowMustMatch`, `TestDeclaredLengthOnBothReadings`,
  `TestTwoAccountsStayApart`.
- usage.R102: The longest window, declared. A plugin may declare the
  length of its provider's longest usage window in minutes
  (`harness.UsageLongest`, as `UsageMinAger` declares the least age);
  the document takes it from this build's plugins
  (`Service.UsageLongestWindow`, the reader's `Plugins`), also for a
  paired machine's readings. Claude declares the week (10080): its 5 h
  resets fall on whole hours, so two accounts can share them. Codex and
  agy declare none: their resets agree to the second, and an account
  without a week window would never merge. A provider that declares
  none keeps usage.R100's longest running window of each reading.
  Tests: `TestDeclaredLongestWindowMustMatch`,
  `TestDeclaredLengthOnBothReadings`,
  `TestClaudeDeclaresTheWeekAsItsLongestWindow`.
- usage.R101: Groups (`groups`). Readings stay apart by default; merge
  pairs are edges and the groups are connected components. A component
  with any conflicting pair becomes one card per reading (per Mac), so
  no order of the machines' answers decides; ties of time are ordered
  by machine id. Nothing is kept between documents: when the evidence
  goes (a window resets, an idle Mac's longest window passes) the
  readings split until both read again; a Mac whose short window passed
  stays merged while its longest runs. Two Macs that read no use of a
  provider show two 0 % cards until the first use (the owner, 2026-12-02).
  Accepted residual: two Claude accounts whose weekly anchors fall in
  the same hour of the week, with no decrease and no 5 h window in
  another hour, show as one card. Tests:
  `TestThreeMacsDoNotDependOnOrder`,
  `TestSameAccountMergesOnMatchingResets`,
  `TestUnusedOnBothMacsStaysApart`.
- usage.R67: Bounds. A machine sends at most 16 readings
  (`ReadingAccounts`) of at most 8 windows (`ReadingWindows`) and 16
  active limits (`ReachedRows`); the newest stay and `cut`, `windowsCut`
  count the rest. The document has at most 16 cards and 16 limits a card
  (`reachedCut`), and is at most 64 KiB (`Max`) measured with the local
  API's encoder (`service.EncodeJSON`): the oldest cards are cut first,
  and `cut` with `cutLine` ("3 older readings are not shown.") says how
  many readings are not shown; the Home line is of the cards that stay.
  With every field at its bound (8 windows a reading, ids, labels and
  groups of 80 characters, and 16 limits on one card), 10 cards fit: the
  document is 60,893 bytes and the size bound cuts the rest (2026-11-20,
  with the groups and the time state's members). Tests: `TestBounds`,
  `TestOwnReadings`.
- usage.R68: The strings. A window has `text` ("68%"), `fill` (0 to
  100), `hot` (90 % or more, not reset), `reset`, `minutes` and
  `resetsAt`; a card has its machine's id and display name, `source`,
  `plan` (usage.R78: the tier, its first letter upper case, "Max"),
  `observedAt`, `staleAt`, `freshness` and `aged` (usage.R84). Instants
  are RFC 3339 times, which a screen words against its own clock (a
  cached document takes `aged` after `staleAt`); every percent and
  projection is the Mac's. The provider is
  its key, with its `name` for the card ("Claude", harness.R114). Test:
  `TestWindowStrings`.
- usage.R69: Reads. `GET /v1/limits/view?seq=` on the owner socket (the
  agent socket refuses it) and `limits.view` on the channel (rc.R311)
  answer the same document; `seq` comes back as sent, so a page drops an
  older answer. It is a status read with usage for this machine and for each
  machine asked: it starts the providers' reads that are due (usage.R2, R74,
  R75) and waits at most 3 s, only for accounts with no reading yet. Tests:
  `TestReadIsOneRead`, `TestOwnReadings`, `TestLimitsViewRoute`.

- usage.R79: Groups and unread windows. A reading's window may have a
  `group` (harness.UsageWindow.Group, a typed field: agy's quota group,
  antigravity.R17); the document's window has `group`, `name` (its own
  label, "5h") and `label`, the window alone with its group ("Gemini
  Models · 5h", `UsageWindow.Title`), which an older screen, the Home
  line, the agents' fullest window (usage.R4) and the 90 % notification
  show. A screen draws the group as a heading over its windows and
  splits no label. A reading's `windowsUnread` (the windows its source
  gave that its read could not read) is the card's `windowsUnread`; the
  screens word it "K of N windows unread" (N: the windows, `windowsCut`
  and the unread). Tests: `TestGroupsAndUnread`,
  `TestReadingsKeepGroups`, `TestLimitCards`, `TestLimitUnreadLine`,
  `TestUsageReadKeepsWhatItSaw`, `LimitsModelTests.groupsAndUnread`,
  `LimitsViewTests.members`.
- usage.R80: A window no use started (`notStarted`). A 0 % may be a
  rounded small use, so it needs evidence of no use: the window's
  `unused` (harness.UsageWindow.Unused), which a provider's parser sets
  before rounding only when its exact figure is none (agy: a remaining
  fraction of 1; Claude: utilization 0; Codex's ChatGPT read: 0; Codex's
  app-server gives whole percents, so none), with a reset that is no
  running window's: at or before the reading's `observedAt`, or the
  unstarted shape (`unstarted`: the read's time plus the length, within
  5 minutes, which an unused agy window gives). Without
  that evidence (a build before 2026-11-20, a source of whole percents)
  only the epoch reset (agy's 1970-01-01, which no running window has)
  proves it. Such a window has no `resetsAt`, no `startsAt`, no reset and
  no projection, so an older screen shows 0 % and "reset time unknown".
  Decided here from typed data; nothing is read from text. A used window
  with a past reset stays a reset. Tests: `TestNotStartedWindows`,
  `TestRoundedClaudeUse`, `TestUsageReading`, `LimitsViewTests.members`.
- usage.R81: The time state's data. A window with a length and a reset time has
  `startsAt`, the reset time
  minus the length; the screens draw the time passed from it to
  `resetsAt` on their own clock, and the time left. The words of a projection
  are usage.R98's. Test: `TestTimeStateData`.
- usage.R83: How a reading came (`harness.UsageArrival`, the reading's
  `arrival`): `pushed` when the harness told it unasked (a UsagePusher's
  session report, `ReportUsage`, or executor turn, `ExecutorUsage`),
  `pulled` when Cuejack read it (a UsageReader's read, or its watched
  connection). The service sets it from the path the reading took; a
  plugin's own value, a provider's name and a source text ("mod") are
  never read for it. A sparse reading's arrival replaces the account's,
  as its source and time do, so the newest observation decides. The
  readings route carries it; a peer's reading of another or no arrival
  is unreadable (federation.R105). As built: Claude pushes only (its Mod
  and its executors' turns); Codex and Antigravity are read. Test:
  `TestReadingArrivalIsThePath`, `TestReadPeerReadingsIsStrict`.
- usage.R84: The card's freshness, typed once here for every screen
  (the owner, 2026-11-23): `fresh` until `staleAt` (the reading's time plus its
  reader's least age and
  `UsageStale`, usage.R91: 15 minutes for Claude and Codex, 30 for agy),
  then `aged`: `old` for a pushed reading (nobody pushed
  again: no read failed) and `stale` for a pulled one (Cuejack's own read
  failed or stopped); a reading of no known arrival is stale, never
  merely old. `freshness` is the state at `asOf`; a screen that keeps the
  document takes `aged` strictly after `staleAt` (`Account.At`; the
  menu bar on this Mac's clock, the phone on the document's clock,
  rc.R361) and decides nothing else. A stale card has no projection and
  no Home line; an old card keeps both, beside its age (the owner,
  2026-11-27; before, only a fresh card had them): nothing failed, and the age
  says how old the
  number is. A screen that keeps the document hides a card's projection
  when the card is stale on its clock. Only a stale card is faded. A card with no reading has neither. Go and Swift check one
  table (`TestFreshnessTable` writes
  `Fixtures/limits-freshness.json`, `LimitsModelTests.freshnessTable`
  reads it): documents made fresh and aged, one second each side of the
  cutoff, the phone's clock an hour behind and ahead. Tests:
  `TestFreshnessIsTyped`, `TestFreshnessTable`, `TestLimitCards`,
  `TestLimitCardsAgeOnThisClock`, `TestMergeTakesTheNewestWhole`,
  `TestProjectionNeverClaimsMoreThanTheData`,
  `LimitsModelTests.freshnessSlot`, `LimitsViewTests.members`,
  `LimitsModelTests.meter`.

## Code map

- `internal/limitsview/view.go`: `View`, `Read`, `Shape`, `bound`, the
  Home line (`soonOf`).
- `internal/limitsview/merge.go`: the evidence groups (`groups`,
  `relate`, `runningWindows`).
- `internal/limitsview/project.go`: the projection (`pace`, `publish`).
- `internal/limitsview/limitstest/limitstest.go`: the states as
  machines' parts, for the tests and the phone's fixture.
- `internal/service/limit_readings.go`: `Reading`, `Readings`,
  `ownReadings`, `LinkReadings`, `LimitReadings`; `askEach` in
  `usage_machines.go` asks the peers for the usage read and for this one.
- The owner route is in `internal/local/api.go`; the client call is
  `Client.LimitsView`.
- The menu bar's cards (menubar-limits.md) and the phone's Limits page
  (rc-limits.md) draw this document.
