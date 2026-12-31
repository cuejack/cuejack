# Reference prices

## Purpose

Apply dated reference list prices to tokens at read time. This is neither a
bill nor a lower bound. Tokens remain the ledger's truth.

## Rules

- price.R1: The embedded table holds reviewed exact model/provider pairs and
  the reviewed providers; refresh also admits quoted models of those
  providers (R9). Lookup compares parsed instants and chooses the latest inclusive `from`.
  Coverage starts at each model's first supported public release date. A
  `preset` entry backfills a reviewed release price or dated change for the
  rollout; it is an assumption, not an observation. Date-only sources use
  UTC day starts, not a claimed release instant. A day-dated change starts
  at 00:00 UTC; all four dated changes are cuts, so records until the unknown
  true change time (up to about 31 hours later) get the lower rate and can
  undercount, never overcount. Before coverage, unknown and empty IDs have
  no price. Saved `observed` entries start at or after the first embedded
  observation, so they never meet a preset; an admitted model's entries
  (`admitted`, release `preset`) saved before
  a later review of its model stays valid between that review's entries. Saved observations join the
  floor; embedded entries win at the same model/instant. Later instants
  still win regardless of basis. A release correction needs git/CHANGELOG intent with
  old/new values and interval, and updated table version/read metadata. There
  is no runtime correction graph or owner override.
  Tests: `TestDatedReference`, `TestPresetCoverage`,
  `TestPresetObservationUnion`,
  `TestSavedObservationStartsAtObservation`,
  `TestAdmittedHistoryValidation`, `TestReleasePresetValidation`.
- price.R2: Entries freeze raw numeric rates, source/read metadata and a data
  recipe. Cache write normalization multiplies the selected raw field by the
  declared factor, without harness branches. The reviewed long-write policy
  uses 1.6; other entries use 1. Missing/null cache kinds stay unknown; explicit
  zero stays known. The gpt-5.6-sol promotion stops at 2026-12-01T00:00:00Z;
  refresh cannot revive it. Base bands, unsplit long writes and the UTC cutoff
  are reference assumptions, not billing facts.
  Tests: `TestDatedReference`, `TestPresetCoverage`, `TestSourceRates`.
- price.R3: Rates are nonnegative and at most 1000 USD/MTok, exactly representable
  in six decimal places. Integer micro-USD/MTok times tokens gives picoUSD.
  Checked int64 multiplication/addition never wraps. Round half up to two USD
  decimals only after summing exact units. Empty is null; known zero is zero.
  Reasoning is already inside output and has no separate rate.
  Tests: `TestExactAmounts`, `TestUsagePriceKindsAndGrain`.
- price.R4: Amounts carry `picoUSD` (a canonical nonnegative integer string),
  `usd`, `partial`, `unpricedRecords`, reasons and `overflow`. Overflow makes
  exact/display values null and stays partial through all merges. Wire reads
  validate exact units, rounded USD and nonnegative evidence counts. A nonempty
  sum without a number requires missing evidence for its selected records. One record
  can have several reasons, each counted once; unpricedRecords deduplicates
  them. Model/use groups can overlap in record counts.
  Tests: `TestExactAmounts`, `TestUsagePriceKindsAndGrain`,
  `TestUsagePriceWireValidation`, `TestUsagePriceExactMerge`,
  `TestUsagePriceMissingAmountRefused`.
- price.R5: Fetch only https://models.dev/api.json with safehttp, a generic UA,
  30 s and 16 MiB bounds, no auth, query or redirect. Require HTTP 200 and one
  JSON document. Read only reviewed providers, their models' exact matching
  `id` and selected numeric cost fields: the base band, never `tiers`,
  `context_over_200k` or other members. Ignore unrelated metadata. Reject duplicate
  selected keys. One provider's row for an id has one typed answer: `quoted`
  (both base rates, every given value usable; a missing or null cache kind
  is unknown), `gone` (no selected rate at all) or `unread` (a bad value, a
  row of another id, or rates without both base rates). An unread row is
  not published in part. Apart from its answer, a row competes for the id
  (R9) when it has the exact id and both base rates usable, also when a bad
  cache value makes it unread. Explicit zero is a known quote. A duplicate key in a reviewed provider's model list, no
  usable model or a structural failure rejects the fetch. No raw upstream error text is retained.
  Tests: `TestSourceRates`, `TestRefreshExpectedCacheFreshness`,
  `TestAdmitQuotedModels`, `TestEmptyQuoteIDIsSkipped`.
- price.R6: `<state>/prices-fetched.json` holds selected history/check metadata,
  at most 4 MiB and 4096 entries. IDs are at most 128 bytes; notes/source URLs
  512 bytes; timestamps 64 bytes. Atomic 0600 replacement precedes immutable
  publication. A read pins one snapshot. An absent file uses the floor; a
  corrupt, ambiguous, unreadable or nonregular file is kept and pricing becomes
  unavailable. Tokens stay readable. History is never silently evicted.
  Tests: `TestRefreshHistory`, `TestCorruptCacheKeepsHistoryVisible`.
- price.R7: Changed observations append at the observation instant; unchanged
  rates advance only check metadata. Each priced model, reviewed or admitted
  alike, gets one typed answer from its rows (R5), and partial, `changed`
  and checkedAt follow from it alone. `quoted`: its rates are published; a
  kind that the quote lacks is unknown and never inherits an old rate.
  `gone`: no reviewed provider says anything about the id; the last rates
  stay and the check stays full, since models retire. `unread`: the source
  says something that cannot be used; the last rates stay, the result names
  the model (R13), and the check is partial and keeps the previous
  checkedAt. Unread is an unread row of its own provider; only another
  provider has a row with rates or an unread one; an admitted id that
  several providers compete for (R9); or a provider that quotes no model at all (it
  did not retire them all). A reviewed model's own quote wins over others.
  Whether a model in use lacks a price is the usage read's to say (usage.R32).
  Non-advancing observation clocks, HTTP/shape/size/I/O/capacity failures keep
  last good and report failed. A rename committed before a directory sync
  failure retains its observation. Offline, disabled and upstream lag can leave
  arbitrarily stale prices; no successful check bounds upstream lag.
  Tests: `TestRefreshHistory`, `TestRefreshFailuresAndStop`,
  `TestRefreshExpectedCacheFreshness`,
  `TestGoneQuoteIsNotPartial`, `TestUnreadQuoteIsPartial`,
  `TestLostKindIsUnknown`.
- price.R8: One owned loop runs outside reads, asynchronously when due and then
  once a day (and at start after a new table version, R12; on an owner's
  ask, R13; early for a model without a price, R14). It reuses saved check time, without durable attempt reservations
  or an exact restart scheduling promise. Disabled never fetches. Shutdown
  cancels and joins the call. Reads/startup never wait for internet.
  Tests: `TestRefreshFailuresAndStop`, `TestPriceLoopLifecycle`,
  `TestPriceCompositionRoot`.

- price.R9: For a model without a reviewed entry, a nonempty exact `id` that
  exactly one reviewed provider (table `providers`: anthropic, openai,
  google) quotes
  with usable input and output is admitted; rows that are not such quotes
  (no rates, half a base pair, another or empty `id`) never compete for an
  id; one with a bad cache value does, though its rates are not published
  (R5). Two competing providers make the id ambiguous: a new one stays
  unpriced, a saved one is unread (R7). It is admitted:
  its observations are saved with basis `admitted`. Like the table's rollout
  presets, it is backfilled once with a saved `preset` entry: from its
  models.dev `release_date` (YYYY-MM-DD, UTC day start) at the quote of its
  first observation, also for history saved before this rule. The preset is
  an assumption, not an observation; it precedes every observation. Records
  before the release day stay unpriced: a release after a first admission
  saves the preset ahead of the clock and publishes no observation before
  it; a quote changed meanwhile is published by the first check after the
  release. A release after saved history cannot unprice it. Without a
  usable release date the first observation starts the price.
  The provider's recipe applies (anthropic cache write x1.6, the reviewed
  1h policy; openai and google raw). A reviewed entry wins for its id, also against
  another provider's quote. An unquoted, ambiguous, overlong or unusable id
  stays unpriced and does not make a check partial. A lost quote or kind of
  an admitted model is R7's. Approximate, as for reviewed
  entries: the base band applies to every request, also over the 272k
  context tier, and openai fast/priority speeds, which models.dev does not
  quote, get the standard rate; both can undercount. No dated change between
  release and first observation is known. A new provider needs a review. Admissions count
  toward R6's capacity; at capacity refresh fails, keeping last good.
  Tests: `TestAdmitQuotedModels`, `TestAdmittedHistoryValidation`,
  `TestUsageByModelPricesAdmittedQuote`, `TestEmptyQuoteIDIsSkipped`,
  `TestOnlyUsableQuotesCompete`, `TestBadCacheStillCompetes`,
  `TestBadCacheMakesSavedIDAmbiguous`,
  `TestLostKindIsUnknown`,
  `TestReleasePreset`, `TestReleasePresetValidation`,
  `TestFutureReleaseIsLowerBound`.
- price.R10: models.dev provider `google` (the public Gemini API price) is
  reviewed with the raw recipe (the owner 2026-11-19); `google-vertex` and
  other resellers stay unreviewed, so they never compete for an id (R9).
  No google model quotes `cache_write` (Gemini's implicit caching has no
  per-token write charge): the kind stays unknown, does not make a check
  partial, and a reported 0 is complete. Approximate: the base band applies
  to every request, also above a `tiers`/`context_over_200k` context tier
  (per-turn sums cannot pick a tier), which undercounts. Explicit
  context-cache storage (per hour) is no token kind and out of scope. Ids match exactly: a session model id
  that google does not quote (an orchestrator model, or a renamed id)
  stays unpriced (`no_price`), never matched by name.
  Test: `TestGoogleReviewedWithRawRecipe` (recorded models.dev shapes).
- price.R11: An antigravity turn (projection `antigravity-usage.1`) is
  priced like any row (usage.R31): the projection maps `inputTokens` as is,
  and it excludes the cache read (`totalTokens` = input + output + cache
  read in every recorded turn; acceptance turns had cache read above
  input), so
  the cache read is priced once at its own rate; thought tokens are inside
  output and priced once as output. A cache write of 0 needs no rate and
  is complete; a positive one, which agy never reported for Gemini, has no
  google rate and is unpriced (`no_kind_price`, partial), never $0.
  Tests: `TestAntigravityTurnPrice`, `TestUsageDeclaration`.

- price.R12: Each written check (checked or partial) saves the embedded
  table version it ran against as `table` in `prices-fetched.json`. At
  start, a saved version that differs from the build's, or a file without
  one, makes the first check run at once instead of a day after the saved
  check: a release that reviews a provider or entry is checked on its
  first start. A failed attempt writes nothing, waits a day in this run
  (R7), and the next start checks again. A saved check ahead of the clock
  still fails and waits a day. Test: `TestNewTableChecksAtStart`.
- price.R13: `POST /v1/prices/refresh` (owner only; the agent socket is
  refused by the service) asks the loop to check now and answers the
  attempt: `at`, `state` (checked, partial, failed), `checkedAt` (the last
  full check), the models that got their first price (`admitted`) and
  those whose rates changed (`changed`), for a partial check the models
  whose quote could not be used (`unread`: the first 20 by name;
  `unreadCount` counts all), and for a failure a fixed
  `reason` (never upstream text, R5). The loop runs one check at a time;
  an ask within 10 minutes of the last attempt (asked or scheduled)
  answers that attempt with `repeat` and fetches nothing. The 10 minutes
  are elapsed time on the monotonic clock; `at` is for display, and a wall
  clock change neither ends nor extends the floor. An asked check
  makes the next daily one a day later. A stored `--price-refresh false`
  refuses with that reason; a daemon started with it off, or an unreadable
  file, refuses too. The wait is bounded to 45 s (one 30 s fetch in
  progress, then this one's answer); a later end says the check can still
  finish. Tests: `TestAskedRefresh`, `TestRefreshFloorIsElapsedTime`,
  `TestPriceRefresh`, `TestUnreadQuoteIsPartial`.
- price.R14: An early check. A priced usage read (each machine's own part
  of a read across machines too) and the record of a session's reported
  items name their models to the loop (`Want`), which never waits. Of a
  report, only the items that this call newly stored with token rows count:
  a repeat or an unreadable item asks for nothing. A model
  without any entry asks the one loop for a check: at once, or 10 minutes
  (R13's floor) after the last attempt. A model with an entry that has no
  price at its instant (before its release, after a stop) asks for nothing:
  a check cannot change it. After a check that answered without a quote for
  the model, its next ask waits an hour after the last attempt, then twice
  as long each time, up to the daily check, so a model that models.dev never
  quotes ends at the daily check; a failed check keeps the wait (at least an
  hour). A wait is per model: a new one does not wait for a never quoted
  one. Waits are of this run, for at most 256 models; the daily check
  covers the others. Without a read or a record nothing polls. Off
  (`--price-refresh false` at the start) checks nothing. The release preset
  (R9) then prices the records from before the check too.
  Tests: `TestUnpricedModelChecksEarly`, `TestNeverQuotedModelBacksOff`,
  `TestEarlyCheckFailureRetriesHourly`, `TestEarlyCheckRespectsOff`,
  `TestRecordedModelAsksForItsPrice`, `TestNewModelIsPricedOnBothMachines`.

## Code map

`internal/price/table.go` owns the dated floor, reviewed providers, union and exact rates;
`amount.go` exact units, rounding and evidence; `refresh.go` fetch, model
admission, cache and loop. `table.json` is reviewed reference data, not historical billing.
Usage folding lives in usage-price.md.
