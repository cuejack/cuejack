# Usage reference amounts

## Purpose

Add opt-in dated reference USD to the existing token read. Capture, ledger rows,
provider quota windows and owner UI do not change. Price policy is price.md;
protocol admission is service-usage-machines.md and federation-usage.md.

## Rules

- usage.R31: Price each selected UsageRecord.Models row at UsageRecord.At inside
  localUsage's ReadUsage callback, with one immutable snapshot per read. Never
  price an aggregate across dates. Input excludes caches already; add input,
  output, cache read and cache write once, never reasoning again. A model/use
  group prices only the rows usageKeys selected for it.
  Tests: `TestUsagePriceDatedFold`, `TestUsagePriceKindsAndGrain`,
  `TestAntigravityTurnPrice`.
- usage.R32: Amount reasons are no_price (including before start/after stop),
  model_unknown, no_kind_price, tokens_unknown and pricing_unavailable. Positive tokens with no kind rate are unpriced; zero
  needs no missing kind rate. Unknown/partial billable counts, stored partial
  facts and zero_or_missing zeros mark partial while keeping known money.
  Missing reasoning alone does not. Total counts each record once; overlapping
  model/use groups count their own memberships. Coverage/notCounted remain
  separate; records absent from the read invent no money or record count.
  Tests: `TestUsagePriceKindsAndGrain`, `TestUsagePriceDatedFold`,
  `TestViewPriceMark`.
- usage.R33: Row/group/rest/peer amounts use checked exact picoUSD. Peer results
  merge as supplied, never with the holder's price table or rounded cents.
  Partial and overflow stay sticky. Per-machine prices carry only compact
  table digest, checkedAt and state, never history arrays. Missing machines
  change coverage, not known money or its record counts.
  Test: `TestUsagePriceExactMerge`.
- usage.R34: Price fields and the shown groups' lacking marks participate in
  local, federation and completed MCP size measurements. A lacking group shows
  partial money, but its known sum moves unmarked into rest. Total/rest keep
  their own evidence. Cuts preserve exact units and the existing token order
  and newest-day rule. Fixed fields too large cause an explicit refusal.
  Tests: `TestUsagePriceBounds`, `TestUsageResultFitsEachEra`,
  `TestUsageResultFitsTheRemoteEndpoint`, `TestUsageResultFitsWithEveryMember`.

## Code map

`internal/service/usage_price.go` owns row money/evidence, token compatibility,
price projection admission and shown-group serialization. Existing fold/merge
and fitting remain in usage_reads.go and usage_machines.go.
