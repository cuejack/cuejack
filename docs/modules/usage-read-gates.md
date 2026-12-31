# Provider usage: when reads happen

## Purpose

When the daemon reads a provider account's usage: the requests that
read, the age gates between two reads, a reader's least age and the backoff
after failed reads. Part of the usage module; its purpose, other rules and code map are in usage.md.

## Rules

- usage.R2: Reads happen only on a status read that asks for usage
  (`usage=true`, owner socket) or a refresh (`refresh=true`); `providers`
  and a status without usage read nothing. The accounts read are those
  Cuejack knows for each provider whose plugin reads usage: the default,
  its profiles' homes (`host.Profile.Account`), its registered
  originators' addresses (`UsageAccount`) and the table's; a ledger read
  that fails there fails the status read, never leaving an account out
  silently. An account is read again only when its last read started at
  least `UsageFresh` (60 s) ago, failed or not; a refresh (a long poll's
  first snapshot only) reads at once, but never within
  `UsageRefreshFloor` (30 s) of the last read: inside it the last reading
  stands. One read per account runs at a time; callers wait on it. A
  read has its own 15 s bound, not the request's. An account with a
  reading answers at once with it and `reading` set while its read runs;
  a status read waits, within its live-read budget (`StatusBuild`,
  beside the roster's reads), only for accounts with no reading yet. The
  next snapshot shows the result, so a long poll that asks for usage
  wakes when a read ends, about once a minute while a client keeps
  asking. Tests: `TestUsageReadsAreGatedAndSingle`, `TestRefreshFloor`,
  `TestSlowUsageReadDoesNotHoldTheStatus`,
  `TestCachedReadingAnswersAtOnce`, `TestAccountListFailureIsNotSilent`,
  `TestStatusUsageReadsKnownAccounts`.
- usage.R74: A reader whose read costs more than a call (a harness
  process, its log, network) may declare a least age between two reads of
  one account (`harness.UsageMinAger`). The service reads it no more often
  than that, for status reads and refreshes alike, nor than `UsageFresh`
  and `UsageRefreshFloor`; inside it the last reading stands. Claude and
  Codex declare none; agy declares 15 minutes (antigravity.R13). Tests:
  `TestReaderMinimumAge`, `TestStaleAfterReadersLeastAge`,
  `TestUsageDeclarations`.
- usage.R91: A reading is stale its reader's least age (usage.R74) plus
  `UsageStale` after its time (`Service.UsageStaleAfter`): an agy
  reading (least age 15 minutes) is stale after 30 minutes, so its card
  is not marked stale before its next read is even allowed. A reader with no
  least age, or a provider with no reader, keeps `UsageStale`. Every judge of
  staleness takes it from here: the owner status's `stale` (so the CLI and the
  menu bar's notification gates) and the limit cards' `staleAt` (usage.R84),
  which `limitsview.Read` takes from its reader by provider. A paired
  machine's reading is judged by this build's plugin; no field is added to any wire or document. Tests:
  `TestStaleAfterReadersLeastAge` (service and limitsview).
- usage.R75: After failed reads, a reader with a least age (usage.R74)
  is read again sooner: after 60 s (`UsageFresh`), doubled per further
  failure, never past the least age (60 s, 2, 4, 8, 15 minutes for agy).
  This floor holds on every path, an owner refresh too;
  a good read restores the least age. No failure stops the reads (the owner,
  2026-11-27, decision "Limits: fewer defenses, simpler cards"; the hold
  and its reason, usage.R76, were deleted). What the owner is told next
  is this table's state, never a reader's: `retryAt`,
  the earliest time a read may start (the failed read's start plus the
  gate), shown only while it is ahead and no read runs. A read starts
  only when a client asks for usage, so `retryAt` is no promise of a
  read; `provider usage` words it "a read can start again at 09:31, when
  usage is asked for" (usage.R5). A reader without a least age keeps the
  gates of usage.R2. Tests: `TestReaderBackoff`,
  `TestAntigravityUsageBackoffState`, `TestAgyPlainFailureRecovers`,
  `TestShowUsageNextRead`.

## Code map

`internal/service/usage.go` picks the accounts, gates and starts reads;
`status.go` asks for them. A reader declares its least age with
`harness.UsageMinAger` (`internal/harness/usage.go`).
