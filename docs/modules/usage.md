# Provider usage

## Purpose

Show each provider account's subscription usage (rolling windows, plan,
credits) to the owner, and each provider's fullest window to agents
(decisions "Provider usage sources"): from a source that needs no credential
where one runs, else
from the harness's own sign-in, read only. A reading is an observation of one
moment: it never sets or clears a limit (limits.md), never makes a
provider unavailable, and Cuejack never refuses, holds or moves work
because of it. Codex is read (codex-usage.md), agy too
(antigravity-limits.md); Claude pushes. What a read opens (a sign-in, a
process) is on the provider's page; when reads happen is in usage-read-gates.md.

## Rules

- usage.R1: The daemon keeps one in-memory table keyed by provider and
  account (the harness home, "" for the default; limits.md account rule)
  with each account's last reading: windows by id, source, `observedAt`,
  plan, credits, reached type and the last read's failure. It is empty
  after a restart (no ledger step): a view says "no reading yet". Each
  account's time is its newest applied observation. A full read is
  observed when its request is sent: the reader reports
  `harness.RequestSent` just before it sends (after any connection
  setup), and the first report counts. A successful answer's `observedAt`
  is that send time, whatever the reader put on it, and an answer with no
  reported send is refused with "the usage reader did not report its
  request", the last reading kept. A sparse reading is observed when it
  arrived. With no read running, an observation older than the account's
  time is dropped whole, full or sparse, so nothing older is half applied
  or brings back a removed window; a removed window comes back only from
  a push newer than the read that removed it. From the send on, each
  sparse reading the account applies (not one it drops as older) that is
  not older than the send is also merged into the read's overlay, bounded
  by window ids and fields, so nothing is evicted. A push applied before
  the send (while the reader connects) is only applied: the answer
  replaces it. A reader that fails before sending collected nothing. The
  answer is dropped only if older than what the account had applied when
  the read started; else it replaces the reading (a window it lacks is
  gone; its plan, credits and reached type as it says, absence included)
  and the overlay is applied over it once, which equals applying those
  readings again in order. So pushes never make a read lost: a read that
  completes is applied, and full-only data is at most one read old
  (usage-read-gates.md says when the next may start). A failed read
  keeps the reading before and says why. A sparse reading (one a plugin
  receives on a connection it holds, `harness.UsageReader.WatchUsage`)
  merges only what it carries and never clears: a window's used percent,
  and its length, label and reset time when it has them; the plan,
  credits and reached type when set. The table keeps its own copy. A
  reading never changes a recorded limit. Tests:
  `TestStatusUsageReadsKnownAccounts`, `TestUsageReadsAreGatedAndSingle`,
  `TestSparseUsageMerges`, `TestPushesDuringAReadApplyOverIt`,
  `TestStalenessBoundWithRepeatedOvertakes`,
  `TestManyPushesSurviveTheLanding`, `TestRejectedPushesStayRejected`,
  `TestOverlayOpensAtTheRequestSend`, `TestCodexPreparationIsNotInTheOverlay`,
  `TestAnswerWithoutASendIsRefused`, `TestAnswerTimeIsTheSend`,
  `TestRemovedWindowStaysRemoved`, `TestOlderReadIsNeverHalfApplied`,
  `TestReadingKeepsTheLedgerLimit`.
- usage.R3: `Status.usage` (owner only, only when asked) has one entry per
  provider and account, sorted by provider then account: `provider`,
  `account`, `supported`, `source`, `observedAt`, `plan`, `windows`
  (`id`, `label`, `windowMinutes`, `usedPercent`, `resetsAt`, and `reset`
  once its reset time passed, which voids its percent), `credits`, `stale` (usage.R91), `reading`,
  `retryAt` (usage.R75) and `error`: why there is no reading ("no reading
  yet", or the read's failure in the plugin's words, never a credential),
  or why the last
  read failed, and `reached`, why the harness holds the account now. A
  hosted
  provider with no usage source (usage.R6) has one entry with `supported`
  false and nothing else, never a guess or 0 %. Strings from a harness
  are cut to one bounded line. The agent socket refuses it (status.R1).
  An unchanged window confirmed by a new source observation refreshes
  the reading's time. Session activity alone does not: without a new
  observation the reading still becomes stale, since other sessions or
  devices may use the account. The Claude Mod confirms on measurements
  under claude.R58-R59; it has no usage heartbeat.
  Tests: `TestStatusUsageReadsKnownAccounts`, `TestStatusRoute`,
  `TestSlowUsageReadDoesNotHoldTheStatus`.
- usage.R4: `providers` (decision E) shows, beside a provider's limits, its
  fullest window over all its accounts' readings: the highest used
  percent among windows whose reset has not passed, with its label, reset
  time, the reading's `observedAt` and `age`; no account, plan or
  credits. Without a reading it says "no reading yet"; with only reset
  windows, that they reset since. A provider with no usage source has no
  `usage`. Test: `TestProvidersShowTheFullestWindow`.
- usage.R5: `cuejack provider usage` (owner socket) prints one row per
  provider, account and window (used percent, or "reset"; reset time in
  the viewer's zone; source; age, marked stale), "no reading yet" or "not
  supported" rows, a line per account for its plan, credits, the reason
  it has no reading or its last failure, with what happens next
  (when a read can start again, usage.R75), then the limits Cuejack has
  seen (`Status.limits`). `--refresh` reads every account at once
  (within the floor); while
  a read still runs it long-polls the status for up to 20 s. `--json`
  prints `usage` and `limits`. Tests: `TestShowUsage`, `TestShowUsageNextRead`,
  `TestNounVerbCommands`.
- usage.R103: In `cuejack provider usage` a window with a group shows its
  title (`Gemini Models · week`), so two groups' windows of one length
  differ; a reset time that is missing, unreadable or the epoch (a
  source's "no reset time") shows `-`. `--json` is unchanged. Test:
  `TestShowUsageGroupsAndNoResetTime`.

- usage.R6: A plugin whose harness pushes usage (`harness.UsagePusher`)
  makes its provider supported, with or without a reader. Its accounts
  are the default, its profiles' homes and the table's; it is never read.
  Without a reading an account says "no reading yet: " and the plugin's
  reason. Two pushes, each a sparse reading merged by usage.R1 (never
  clearing or inventing a window, never touching a limit): an attached
  session's driver posts `POST /v1/agents/usage` (agent socket,
  `{originator, waiter, usage}`, at most 16 KiB) under its current waiter
  (a replaced one is `conflict`, a released one `not_found`); the plugin
  reads its account and windows from `usage`, observed when it arrived;
  one without a usable window changes nothing. And the
  host, at a turn's end, journals the last rate limit of each type the
  turn's usage updates carried (the Claude adapter's
  `_meta["_claude/rateLimit"]`, as sent, at most 8 of 2 KiB), with when
  the last came, the provider and the profile's account; once imported
  the driver pushes them (`executor.Options.Usage`), observed when the
  host received them. Tests: `TestPushedUsageSourceWithoutAReading`,
  `TestModUsageReports`, `TestExecutorUsagePushes`,
  `TestTurnEndRecordsTheRateLimits`, `TestTurnEndRateLimitsArePushed`.
- usage.R78: A card's plan is the account's subscription tier from a
  typed field only, none when the source gives none: never guessed, never
  credits or a read's state (the owner, 2026-11-20). Codex's is the reading's
  `planType`. Claude's comes from the executor's adapter's account notice
  (host.R102, executor.R57): `Service.ExecutorTier` keeps it in the
  account's entry apart from the reading, so it never moves the reading's
  time or source and makes no reading by itself; the view's `plan` is the
  reading's own plan, else that tier. A later notice of no tier clears
  it. Only a live notice comes here (executor.R57), in the order notices
  reach the daemon; the latest stands, and no clock orders it; the reading's `observedAt` stays its own. The table is
  in memory: after a restart the tier comes back with the next executor
  turn's end; a machine that runs no Claude executor has none. Tests:
  `TestExecutorTierIsThePlan`, `TestTierClearAfterClockStepBack`,
  `TestTierTag`.
- usage.R7: Token usage (the tokens executor turns spent) is a record
  apart from the windows of this page: it is kept in the ledger per turn
  and model (task-usage.md), never as a cost, and read by usage-reads.md.
  The owner's task view gives each attempt `usage`
  (`cuejack task show --json`), one entry per imported turn end, with the
  turn's state and, when reported, its model rows; a kind without
  `tokens` was not reported and is never 0. An agent's view has no
  per-turn rows; the originator's and the owner's have the task's total
  (service.R148).
  Test: `TestTurnUsageReachesTheTaskView`.

## Code map

`internal/harness/usage.go` is the capability (`UsageReader`, `Usage`);
the Codex reader is `internal/harness/codex/usage.go` (codex.R14), the
Claude pushes `internal/harness/claude/usage.go` (claude.R18).
`internal/service/usage.go` keeps the table, picks the accounts, gates
and starts reads and builds the views; `status.go` asks for them and
`profiles.go` adds the fullest window. The host journals rate limits in
`internal/host/limit.go` and `turn.go`; the driver hands them over in
`internal/executor/driver.go`. A plugin's merge target
(`WatchUsage`) is set by `service.New` and may be process-global in the
plugin (the Codex plugin is a stateless value): it assumes one Service
per daemon process, the last one created wins. The route's `usage` and `refresh`
parameters are in `internal/local`; the CLI is `provider usage` in
`internal/cli/sessions.go`. The limit cards' document, merged across
machines, is limits-view.md.
