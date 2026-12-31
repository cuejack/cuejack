# CLI: token usage

## Purpose

`cuejack usage`, the owner's read of the tokens used on this machine and
its paired machines: executor turns and the items sessions reported
(usage-reads.md, usage-machines.md).
Part of the CLI module (cli.md); quota windows are `cuejack provider
usage` (usage.R5).

## Rules

- cli.R89: `cuejack usage [--since T] [--until T] [--by day|repository|
  harness|model|use|task|session|machine] [--limit N] [--machine M]
  [--zone Z] [--json]` is owner only (the owner socket) and calls
  `Service.Usage` through `GET /v1/usage`, the read the originator tool
  uses for this machine (usage.R8). `--since` and `--until` take a
  date (`YYYY-MM-DD`, cli.R107), an RFC 3339 time or a duration back
  such as `7d`; the service checks every value. `--json` prints the answer as the service
  gives it, within the service's bound (usage.R10).
  Test: `TestNounVerbCommands`.
- cli.R90: The text output leads with a table: with `--by`, one row per
  shown group (`-` for an unknown key; days are cli.R108), a `rest` row
  when groups were cut, and the `total` row; columns input, output, cache
  read, cache write, reasoning, records, unknown records. A kind without
  a number (no record reported it, or its sum is too large) is `-`, never
  0. Test: `TestTokenUsageText`.
- cli.R98: After the table, one short line for each thing the total does
  not hold, only when it applies: records without usage by state, kinds
  unreadable, kinds not reported, sums too large, caveats, fallback
  models, `partly counted: N records (...)` by what they lack, `not
  counted: ...` (each stored name once), `declaration not recorded: N
  records`, `as observed: N records`, and cut groups with what was kept.
  The partly counted line and the not-counted line are single lines after
  the table, never its lead or a column. The line of a partial reference
  amount names the models that lack a price with `--by model` (each one
  quoted value, the first 10 and how many more), else says that `--by
  model` names them; a machine's partial price check says that `cuejack
  price refresh` on it names the models. Tests: `TestTokenUsageText`,
  `TestUsagePartialNamesModels`.
- cli.R99: For a machine with `partial` coverage, a line for each cause
  (usage.R11, R23): the capture start before which turns without usage
  are unknown; the first reported item, before which the usage of
  sessions is unknown, or that no session reported usage; and one `loss:`
  line with the evidence of the counted scope, which holds in any range.
  A complete coverage prints none of these. With or without them, the
  reports refused from sessions outside the counted scope have their
  lines (cli.R131).
  Tests: `TestTokenUsageCoverageText`, `TestTokenUsageText`.
- cli.R100: Every line is the same for every harness and names none: a
  name that two harnesses declare is printed once, and a harness shows
  only as a group key of `--by harness` and in the lines of cli.R131,
  from the answer's `harness` (no name is in the code). A state or a
  name is printed as the answer's neutral name, with `_` as a space.
  Test: `TestTokenUsageText`.
- cli.R131: Each `refused` entry of scope `outside` (usage.R73) is one
  line that says what the sessions are and how many reports were not
  counted: "reports from Codex sessions that Cuejack does not manage:
  47, not counted" (`not_registered`; the plugin's name with a capital
  first letter, or "sessions" when the entry names none), "reports from
  sessions that no plugin counts: N, not counted" (`not_a_reporter`),
  and for a reason this build does not know "reports from sessions
  refused as REASON: N, not counted". The JSON is the answer's entry;
  an agent reads the same member. Test: `TestTokenUsageOutsideText`.
- cli.R132: `cuejack price refresh [--json]` is owner only and calls
  `POST /v1/prices/refresh` (price.R13), waiting up to its bound. The text
  says the state, the last full check, "new prices for N models: ..."
  and "rates changed for N models: ..." (each model id one quoted value
  with control characters escaped, so it cannot add a line; `--json`
  keeps the id as is), or "no rate changed". A partial check says that
  some quotes could not be used and names their models ("quotes not used
  for N models: ... and M more", price.R13); it does not say which rates
  stayed and which became unknown (price.R7). A failure says its reason and that the
  last prices stay in effect; a repeat within 10 minutes says that no new
  fetch ran and when the shown check was. A refusal is the command's
  error. Agents run it as the owner's CLI; there is no agent-socket route.
  Tests: `TestPriceRefresh`, `TestPriceResultText`,
  `TestPriceIDIsOneLine`, `TestPricePartialNamesModels`.
- cli.R96: `cuejack __usage-hook --client NAME` is the hidden command a
  `harness.UsageHook` plugin's hook runs (Codex: codex.R89). It prints
  nothing and returns success in every case, so it adds no text and no
  error to a session; it does nothing under `CUEJACK_ROLE=executor` or
  for a client that is not a `UsageHook`. It never talks to the daemon
  and needs no socket. It reads stdin up to `harness.MaxHookInput` (64
  KiB), passes what it read to the plugin with a new nonce (16 random
  bytes, hex) that names this run, and publishes at most one spool
  report through `usagespool.Publish` (`Prepare` first; the agent
  directory must exist): the item, or no item and `cut: 1` for an
  observation over a bound. On `ErrFull` it ends silently; the spool has
  set its loss flag. The whole run is bounded by 2 s, under the hook's
  own timeout. Tests: `TestHookHandlerSilent`, `TestHookHandlerFull`.
- cli.R97: The command copies the neutral fields of the plugin's
  `HookReport` (harness.R54) and names no harness: `Waiter` becomes the
  spool report's `waiter`, `HarnessVersion` its `harnessVersion`; a
  report with `LostAny` publishes no report file but the flag `lost-any`
  (`usagespool.PublishLostAny`, usage.R18). For the Claude client its
  stdin is the Mod's document (claude.R95). Of its environment it reads the
  executor role (such a run ends at once), never a credential, and no value of
  it is in any file the command writes. A binary whose plugin for the named
  client is not a `UsageHook` (an older
  cuejack asked for `--client claude`) prints nothing, writes nothing
  and exits 0: no token data. `integrate status` has a "token data" fact
  for Claude Code as for Codex (claude.R97). Tests:
  `TestClaudeHookHandler`, `TestClaudeHookDrains`,
  `TestClaudeTokenStatus`.

- cli.R101: Several machines, the same table. The command always asks
  for the read across machines (`machines`, service.R172). A daemon of
  another build is refused before its answer is read (local.R85): the
  error says which side is older and what to restart, and no number is
  printed. `--machine M` keeps one machine (usage.R26).
  After the table, a machine has lines only when it gave no answer,
  "machine NAME: no answer (STATE); its usage is not in the total" with
  its reason, or when its coverage is partial: the lines of cli.R99, led
  by "machine NAME: " when the answer covers more than one machine. The
  not-counted line names the machine that took remote delegations
  ("remote delegations to NAME 3"), and a machine that cut its own groups
  has one line (usage.R29). A machine whose history changed
  (service.R171) has one line, and the delegations to its earlier history
  say "(its earlier history)". A machine shows by its name in the answer,
  else its id. Tests: `TestTokenUsageMachinesText`, `TestNounVerbCommands`,
  `TestTokenUsageOldDaemon`, `TestTokenUsageMarksText`.
- cli.R102: Keys in the text. With `--by machine` a row is a machine's
  name. With `--by repository`, `session` or `task` and more than one
  machine in the answer, a row is `NAME:KEY` (the group's machine, then
  its key as that machine gave it; `-` for an unknown key); with one
  machine the key alone. With `--by session` another machine is one row,
  `NAME:(all its sessions)`. Day, harness, model and use rows are the
  merged keys; days are local dates (cli.R108); a row that lacks a machine's
  part is `KEY (part)`, and the machine that cut its groups says so once. The same words for every harness.
  Tests: `TestTokenUsageMachinesText`, `TestTokenUsageMarksText`.

- cli.R103: usage requests prices locally and keeps the existing coverage
  refusal for daemons too old to cover machines.
  Test: `TestTokenUsagePriceCompatibility`.
- cli.R104: The table has one REFERENCE USD column. Null/overflow is -, known
  zero is 0.00. Partial/unpriced and overflow have separate evidence lines;
  JSON retains exact picoUSD and typed reasons.
  Test: `TestTokenUsagePriceCompatibility`.
- cli.R105: admin settings --price-refresh true|false sets the machine-local
  Start setting and prints that it is read at daemon start. Normal daemon serve
  starts exactly one owned price loop through its composition root.
  Tests: `TestNounVerbCommands`, `TestPriceCompositionRoot`,
  `TestTokenUsagePriceCompatibility`.
- cli.R106: Answered machines show price state and last full check (or never
  checked). Failed/disabled/partial/unavailable are explicit states. Same text
  for all harnesses.
  Test: `TestTokenUsagePriceCompatibility`.

- cli.R107: `--zone Z` names the time zone of days and dates (usage.R35)
  and goes to the daemon as it was typed; without it no zone is sent and
  the daemon uses its local zone. A date of `--since` or `--until` goes
  as it was typed too: the daemon reads it as the start of that day in
  the zone (usage.R36). The command converts no time. A zone that the
  daemon does not know is its `invalid_argument`.
  Tests: `TestTokenUsageZone`, `TestNounVerbCommands`.
- cli.R108: The header of `--by day` is `DAY (<zone>)`, the answer's
  `zone`; `--json` has the member.
  Tests: `TestTokenUsageZone`, `TestTokenUsageText`.
- cli.R109: With `--by day` and cut days, one line after the cut line
  names the first known day (`groupsCut.from`, usage.R38): "days: known
  from DATE; before it a day can have no row or lack a part, and its
  usage is in the rest row". The table has rows only for days with a
  group, so a day without a row is a day without usage only from that
  day on. Test: `TestTokenUsageText`.
- cli.R137: `task show` prints the task's `usage` (usage.R104), when the
  view has one, as rows under `usage`: the tokens by kind ("-" for a
  kind without a number) and the records; then "reference cost USD X at
  list price", with ", partial" for a partial amount and ", at least:
  some spend is not counted" when `notCounted` is not empty ("reference
  cost -" without a number); then the lines of the usage read
  (`usageNotes`), with what is not counted, its turn coverage and its
  prices. A task's read has no session items (usage.R8), so its notes
  state no session coverage; the owner's `usage` read states it.
  `--json` has the member.
  Test: `TestTaskUsageText`.

## Code map

`internal/cli/usage.go`: the command and the text output.
`internal/cli/usagehook.go`: the hook command.
