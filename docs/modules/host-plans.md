# Host: checklist observations

## Purpose

Capture hosted ACP v1 checklists before generic raw compaction. No tool
names, transcript scraping or attached-session attribution.

## Rules

- host.R61: A v1 plan update is parsed before the generic 2 KiB raw branch
  and journaled in RecActivity's typed `plan` field. Drop extension
  metadata. Invalid input journals a bounded unavailable observation.
  Tests: `TestPlanBoundsBeforeRaw`, `TestPlanEmptyAndUnavailable`.
- host.R62: Keep at most 50 entries, each content at most 300 UTF-8 bytes
  cut at a rune boundary, with `textCut` counting omitted bytes. Count
  total, completed and inProgress over the entire validated snapshot.
  `omitted` counts rows not kept. Test: `TestPlanBoundsBeforeRaw`.
- host.R63: A snapshot is at most 16 KiB encoded, after JSON escaping,
  including the ledger binding. The host reserves 1 KiB for that binding
  and drops tail entries until the encoded value fits. It does not cut
  status or priority. Test: `TestPlanBoundsBeforeRaw`.
- host.R64: Old RecActivity raw plan records still read through the same
  parser and bounds. An old plan lost to raw truncation is unavailable;
  it cannot turn into a valid empty plan. Typed and raw plans use the
  same transcript and import conversion. Tests:
  `TestPlanBoundsBeforeRaw`, `TestPlanEmptyAndUnavailable`,
  `TestPlanJournalObservation`.

## Code map

`internal/host/plan.go`: typed and legacy journal interpretation;
`activity.go`, `state.go`, `transcript.go`: compaction, record, transcript.
