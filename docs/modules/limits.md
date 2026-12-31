# Provider limits

## Purpose

Remember the usage, rate and capacity limits a harness reports when it ends
an executor turn, per provider, harness account and model, so `providers`,
the status API and `delegate` can say so before a new task fails on its
first turn. A limit is information, never policy: Cuejack does not refuse,
hold or move work because of one, since the owner can lift a
usage limit early. Usage figures (windows, percentages, credits) are
usage.md's; a usage reading never clears or sets a limit. The limits on
the cards, the Home line and the push, and the end of a limit without a
reset time (limits.R5-R10) are in limits-cards.md.

## Rules

- limits.R1: A turn end is a limit only by typed error data of the
  session's own provider, never by session/update text: the provider's
  plugin reads it (`LimitReader`, harness.R59; the host's `limitOf` asks
  it); a session without a provider, or whose plugin reads no limits,
  journals nothing. A Codex
  diagnostic that arrives only as text (a model at capacity, a quota or rate
  limit message without an RPC error) is not detected: a missed limit is
  acceptable, a false one is not. Codex: the prompt's RPC error code
  ACP's Quota exceeded (`-32003`; codex-acp 2.14.0 gives it for Codex's
  usage and spend limits, with the Codex message) is a usage limit. Its
  data's `poolId` other than the shared plan `codex` and `credits` is the
  requested model's pool: the limit is model-scoped, named by the
  message's model when Codex names one, else by the pool's limit id (one
  `limit:` prefix dropped). The reset is the data's `resetsAt` when it is
  after the adapter's answer (a stored pool time can have passed), else
  the message's "try again at" time when that is after it, else unknown;
  any other code is none (the adapter types no rate or capacity limit,
  and from 2.14.0 its RPC data has no `codexErrorInfo`). Claude: the
  prompt's RPC error `errorKind` (`rate_limit` is usage when the message
  starts as one of the SDK's usage limit texts, kept verbatim, else rate;
  `billing_error` usage; `overloaded` capacity), and an RPC message that
  starts as one of those texts without an `errorKind`; a rejected
  `_claude/rateLimit` in a usage update of the turn makes a rate or usage
  error a usage limit with its `resetsAt` and window. The RPC error's
  `rateLimit` (claude-agent-acp 0.107.0+, a `rate_limit` failure; the same
  shape, read by the same decoder, unknown members ignored) is the turn's
  latest event, so it wins over the usage update's: never older, and the
  only one of a turn refused before its first usage update. A member that
  is absent or null is not in an event (either path). The error's event
  gives each member it has. A window or reset that it lacks comes from the
  usage update's event only when both are the same refusal: the same
  status and no member present in both that differs (the error's event is
  the turn's latest, so one with fewer members and nothing contrary is the
  same refusal). When a member differs (another window, another reset),
  the error's event stands alone: its status sets the kind and no reset
  of another window is shown. An
  event without a status is no event: the usage update's event stands, and
  a usage update without a status keeps the turn's last one. One with a
  wrong non-null member type does not decode and is ignored; the usage
  update's event, or the `errorKind` alone, gives the limit. Model-scoped:
  `seven_day_opus`, `seven_day_sonnet`, Codex's "usage limit for {name}" and
  every capacity limit; the rest are account-wide. The Codex reset in the
  message is its "try again at" local time ("3:05 PM" today, else "Oct 9th, 2026 3:05 PM")
  in the TZ of the adapter's environment (a profile's adapter env wins over
  the host's), only in forms Codex reads the same way: no TZ while the host
  has none either (the OS zone); a zone database name that loads, other than
  "Local"; an absolute path to a TZif file that loads (each optionally after
  one ':'). Any other form ("Local", ":", an empty TZ, a POSIX rule, a
  relative path, an unreadable file) leaves the reset unknown. A date-less
  time is on that zone's day. It is tried at every offset the zone uses
  around it; a wall time with no instant or several, or an unreadable text,
  leaves it unknown. `turn_end` journals the limit, with `observedAt`, the
  time the adapter answered (before the process listing), and the profile's
  provider, its account (CODEX_HOME or CLAUDE_CONFIG_DIR in the adapter env;
  "" for the default; a relative value is refused when the profile loads)
  and the model the adapter reported in effect; or, without a limit,
  `respondedAt`: the time of the turn's last model output (a thought, a new
  tool call, a plan, a message with a messageId, the report, or, unless
  the adapter streams its own errors (`ErrorStreamer`, harness.R60:
  Codex), its last plain message when no harness error ended it); never
  a tool's result or the turn end. Tests:
  `TestLimitOfClassifiesHarnessErrors`, `TestLimitNeverFromAgentOutput`,
  `TestRespondedAtIsTheModelOutput`, `TestCodexResetAt`,
  `TestProfileAccount`, `TestTurnEndRecordsTheLimit`,
  `TestLimitObservedBeforeTheProcessListing`, `TestZoneOf`,
  `TestLimitResetInTheAdapterZone`, `TestTurnEndWithoutProviderHasNoLimit`,
  `TestObserveTurnEndLimit`, `TestLimitFromTheErrorRateLimit`,
  `TestLimitFromAPartialErrorRateLimit`, `TestHostedLimitConformance`.
- limits.R2: The ledger keeps one row per provider, account and model
  (`provider_limits`): its latest limit and its latest model response,
  the response kept even without a limit. Evidence is ordered without
  wall clocks: by the attempt's ledger sequence, then by the host
  journal's sequence. A limit replaces the row's limit when it is later,
  and is refused when it is not later than the key's response, whatever
  order the journals are imported in and however a clock moved. A limit
  is cleared while the key's response is later than it; the clearing
  names that response's attempt and time. A response from an attempt
  older than a limit's never clears it (a missed lift is acceptable); a
  failure from an older attempt than the response is stale. A response
  never clears another model's or account's row. The model is its
  limit key (limits.R11); a joined session's response is limits.R12.
  Wall times are for
  display (the limit's observation, the response's) and a usage limit's
  reset time; a passed reset time proves nothing. Tests:
  `TestProviderLimitsRecordAndClear`,
  `TestOlderResponseDoesNotClearANewerLimit`,
  `TestLateOlderLimitIsRefused`,
  `TestLimitOrderSurvivesRestartAndClockChange`,
  `TestSameTurnLimitWins`, `TestLimitShowsItsObservationTime`,
  `TestObserveTurnEndLimit`,
  `TestRekeyMergesResolvedIdRowsByTheEvidenceOrder`,
  `TestRespondedAtIsTheModelOutput`, `TestTurnEndModelIsItsLimitKey`,
  `TestUnknownResetEndsAtTheBound`.
- limits.R3: A limit's state is `cleared` after a response, else
  `may-be-lifted` once a usage limit's reset time (without one, its
  `UnknownReset`, limits.R9) or a rate or capacity limit's `ShortLimit`
  (10 minutes) has passed, else `active`. `providers`
  lists each provider's rows not cleared (state, kind, scope, model,
  account, reset and seen times, source, the harness error line), and the
  provider stays available. The owner's status lists every row, cleared
  ones with what cleared them; a row change moves the status mark. A new
  delegate whose provider, account and model (the context's effective
  model, else the profile's, else the catalog default) have an active
  limit (an account-wide one, or one of that model) is accepted and its
  answer carries `limit`: one short sentence with the times, from the
  newest such row. Tests: `TestLimitsAreShownAndWarned`,
  `TestLimitState`,
  `TestJoinedResponseThatEndsALimitMovesTheStatusMark`.

- limits.R11: A limit and a model response are kept under the model's
  limit key, the plugin's `LimitModel` (`harness.LimitModeler`), else the
  model value as it is. Claude: the family for the adapter's family
  aliases (`opus`, `sonnet`, `haiku`, `fable`) and each
  `claude-<family>-<n>...` id, with a context hint or not, because the
  adapter lists one model under the alias or the resolved id
  (`aliasResumedModelRow`), a joined session reports the resolved id,
  and Claude's limits are per family (`seven_day_opus`, "your Fable
  limit"); `default` and other values stay. The adapter's options never
  carry the resolved id of an alias, so the key cannot be an id. Codex
  ids have no aliases: as they are. The executor applies it when it
  imports a turn end (an older host's journal too), the delegate warning
  to the model it checks. Rows a build before the key stored under
  another name (a resolved id such as `claude-fable-5-2`) are re-keyed
  once at each daemon start (`RekeyLimits`): rows of one account with
  one key merge into one, with the latest limit and the latest response
  by limits.R2's attempt and journal order, so it is cleared exactly
  when that response is later; rows under their key do not change.
  Typed scope: the SDK's rate limit event has no model but its
  `rateLimitType`, and a model's own limit sends no event, so such a
  limit stays scope account (limits.R1). Tests:
  `TestTurnEndModelIsItsLimitKey`, `TestLimitModelIsTheFamily`,
  `TestRekeyMergesResolvedIdRowsByTheEvidenceOrder`,
  `TestJoinedTurnEndsAnAliasLimit`.
- limits.R12: A joined session's model response ends a limit of the same
  provider, home directory and model key that it was observed after. The
  home is the account's identity: the default account "" names whichever
  directory the daemon had, so it is not used. The host journals with each
  turn end the home its adapter got (`home`, the plugin's `HomeOf`,
  `harness.HomeResolver`: Claude's CLAUDE_CONFIG_DIR, else
  `$HOME/.claude`, cleaned), kept with the limit (`provider_limits.home`).
  The Claude Mod states its config dir with each item (claude.R94),
  cleaned the same way (a trailing separator names the same dir; a
  relative one is unknown), kept with the series (`usage_series.home`,
  NULL when none is stated). An item recorded now (state `recorded`, any
  origin: every Claude item comes through the spool) of a turn with its
  time, for each row whose model the adapter named and that has output
  tokens, raises the joined mark of its provider, home and key
  (`joined_responses`), whether or not a limit of that key exists yet; a
  compaction, a row of an unknown model, a refused turn (no output) and an
  item without a stated home prove nothing. A limit is cleared while the
  joined mark of its home and key is later than its `seenAt`, whichever
  was imported first; a mark that ends a limit the status shows touches
  its row in the same transaction, which moves the status mark
  (limits.R3), and one with no visible effect does not. Both are this
  machine's clock (the spool and the hosts are this daemon's), never a
  paired machine's rows. Arrival order is not used, since a spooled item
  can drain after a later limit's import. A limit without a home (an older
  Cuejack recorded it) is ended by no joined response, only by limits.R2
  or its bound (limits.R9): its directory is not known. Residual: a clock
  stepped back between the two can end a limit early; its next refusal
  records it again. Another spelling of one directory (a symlink) does not
  match: a missed lift. An executor's clearing (limits.R2) is named first
  (`clearedBy`, an attempt), else `clearedBySession`. Tests:
  `TestJoinedResponseEndsALimit`,
  `TestJoinedResponseMatchesTheLimitsHomeNotTheDefaultAccount`,
  `TestJoinedResponseEndsALimitImportedAfterIt`,
  `TestJoinedResponseThatEndsALimitMovesTheStatusMark`,
  `TestTurnEndHomeOfATrailingSeparator`,
  `TestJoinedResponseLeavesALimitWithoutAHome`,
  `TestJoinedTurnEndsAnAliasLimit`, `TestHookStatesTheHome`,
  `TestTurnEndRecordsTheLimit`, `TestClaudeHookHandler`.

## Code map

`internal/host/limit.go` keeps the turn's evidence (the compactor notes
what each update proves and gives it to the plugin's turn reader;
`turn.go` journals at the turn end, while the RPC error is still typed).
Each plugin's `limits.go` reads its adapter (`internal/harness/claude`,
`internal/harness/codex`: also its streamed failure texts). `internal/executor/journal.go` carries it into the observation,
`internal/task/limits.go` keeps the rows (schema steps 23 and 97), the
joined marks come from `internal/service/usage_tokens.go`, and
`internal/service/limits.go` derives states, the provider and status views
and the delegate warning; `limit_readings.go` lists the active usage
limits for the limit cards. The CLI prints `limit` lines in `provider list`
and on a delegate.
