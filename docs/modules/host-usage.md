# Host usage

## Purpose

What a host states about the token usage of a turn's end. Part of
`internal/host`. The host reads no meaning into the adapter's answer: it
keeps the values a projection names (journal.R8) and states the envelope
itself. The daemon decodes at import (executor.R43).

## Rules

- host.R79: Every `turn_end` a host writes has a `usage` part. Before,
  the host kept only the stop reason of the prompt result.
  - `seen`: `kept` with `values`; `none` when the answer held no value at
    a projected path, when the prompt failed, or when the spec has no
    projection; `cut` when the values passed a bound. `dropped` counts
    the members that were not kept.
  - The envelope, which the host states and the adapter cannot set: the
    profile's `provider` and `account`; `adapter` and `adapterVersion`
    (the `agentInfo` of the adapter's last `initialize`); `projection`
    (the id in the spec, absent without one); `model`, the model in
    effect at the end as the adapter's options reported it, or
    `modelUnknown`; `afterStart` (`load` or `resume`) on the first turn
    end after the adapter took the session up again, absent for a new
    session and for every later end.
  - The projection comes from the provider's plugin through the spec
    (`usageProjection`), written by the daemon before the host starts. A
    spec is immutable: a projection change reaches hosts started after it.
  - Replay keeps the adapter's name and version and the pending
    `afterStart`, so a restarted host states them.
  A recovered turn has no `turn_end` and so no usage: it is unknown.
  Tests: `TestTurnEndKeepsUsage`, `TestTurnEndWithoutProjection`,
  `TestReplayKeepsAdapterAndStart`.

- host.R102: The tier is live state (2026-11-20: no order of journaled tiers survives late
  imports and clock steps). The host offers each extension notification
  of an adapter (method starting with `_`) to the session provider's
  `TierReader` (harness.R109); its notice sets the host's tier, the
  latest of its adapters, and counts it. `hello` shows `tier` with the
  profile's provider and account, the tier ("" when the last notice
  named none) and `seq`, the count of this host process's notices from
  1; none before any notice, and none for a provider whose plugin reads
  no notice. Nothing of it is journaled: no turn end has a tier, and no
  other account detail is kept. A new host process starts without one.
  Test: `TestHelloShowsTheTier`.

## Code map

`internal/host/usage.go`: the `usage` part of a turn end, its bounds and
`DecodeTurnUsage` for the import.
`internal/host/tier.go`: the tier of the adapter's account notice
(host.R102). `turn.go` adds it at the turn's end;
`state.go` replays `AgentInfo` and `AfterStart`; `spec.go` holds and
checks the projection.
