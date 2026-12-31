# Claude Code plugin: native session records

## Purpose

Read Claude Code's own session records beside the Mod's reports (decision
"Native Claude Code features first; the tool set stays", 2026-10-18): end
evidence and state for the roster. Part of the Claude
plugin; its purpose, other rules and code map are in claude-code.md.

## Rules

- claude.R29: Session records are a version-gated capability. The plugin
  reads `<config dir>/sessions/<pid>.json` only (never the `.key` file
  beside it, never the socket), in the config dir integrate installed
  into (claude.R18), at most 256 files of 64 KiB per roster pass, once
  per pass. It parses `pid`, `procStart`, `sessionId`, `version`,
  `pidDomain`, `status`, `waitingFor`, `statusUpdatedAt`; unknown fields
  are ignored and a missing one is unknown. A record is used only on
  macOS, with `pidDomain` `darwin`, written by Claude Code 2.1.302 up to
  but not including 2.2.0, in a file named by its own `pid`; any other
  record, OS or release gives no evidence. A record is live when its pid
  matches its `procStart` by harness.R18 (`CheckProcess`); gone and
  unknown are as there.
  - Registration: each observation captures the binding's registration,
    waiter and incarnation. The incarnation (`originators.incarnation`) goes
    up at every waiter registration, also
    a same-waiter one, and at every release; the Mod's wire is unchanged.
    Every write derived from an observation (the sighting, the native
    release, the pull name, roster.R6) requires the captured registration
    to be current and unreleased, in one statement or transaction.
  - Sighting: a live checked record whose `sessionId` is the session's is
    recorded with the roster entry as `{pid, procStart}` (`agents.sighting`,
    at most 1 KiB), only under the captured
    registration; every waiter registration clears it.
  - Every record of the scan is classified by one table (`classify`):
    | Record | Class |
    |---|---|
    | `kill(pid, 0)` says no such process (any record, gate or not) | excluded |
    | passes the gate, `sessionId` = the target, process the same live one | live holder |
    | passes the gate, another non-empty `sessionId`, process the same live one | excluded |
    | anything else (ungated with a pid not proven dead, missing or empty `sessionId`, process unknown or not the same (another start, unchecked `procStart` format), unparseable, past the bound) | unresolved |
    A live holder gives the state and the sighting, whatever else the
    scan holds. End evidence needs a complete scan (no live holder, no
    unresolved record), the session sighted under its current waiter,
    and the sighted process gone (dead, or its pid has another start), or
    alive with no record or with an excluded record naming another
    session (`/clear`, a resume). The daemon then releases the captured
    registration only (roster.R5); a later registration, the same
    waiter's too, is never released and revives the handle. A session
    never sighted (no record yet, a child or diskless session, a session
    from before the deploy), a failed read or a failed `ps` gives no
    evidence: a record not yet written is never missing.
  - State: a live checked record's `status`: `busy` working, `idle` and
    `shell` idle, `waiting` waiting-on-user with its `waitingFor` (64
    characters) in the reason; any other is unknown. It is used when
    newer (`statusUpdatedAt`) than the Mod's state, when the Mod gives
    none, or when the Mod's waiter is silent (its report then gives the
    last activity only, no state); the later of the two times
    is the last activity. No record status and no Mod state is
    unverifiable. `updatedAt` is never read as idleness.
  Tests: `TestSessionRecordsGiveStateAndEndEvidence`,
  `TestNativeEndEvidenceEndsTheSession`,
  `TestSightingIsClearedByAWaiterRegistration`, `TestFailedPSIsNoEndEvidence`, `TestTruncatedRecordScanBlocksEnd`,
  `TestUnresolvedResumeGivesNoEnd`, `TestUncheckedReplacementRecord`,
  `TestRecordUnknownStateAndGates`, `TestOldSightingNotStoredAfterReload`, `TestEndEvidenceReleasesOnlyTheObservedRegistration`,
  `TestReleaseObservedNeedsTheObservedRegistration`,
  `TestPositiveHolderSurvivesUnknowns`,
  `TestUnrelatedUnknownRecordBlocksEnd`,
  `TestPIDReuseRequiresResolvedNewRecord`, `TestRecordClassificationTable`,
  `TestRecordMissingIdentityIsUnresolved`.
- claude.R116: The plugin reports `ProcessGone` (harness.Observation)
  when the session's sighting names a process that is gone by harness.R18
  (`CheckProcess`: no process at the pid, or one with another start) on
  the scan end evidence needs (claude.R29): complete, no unresolved
  record, no live holder. No transcript is read. A partial scan, a record
  past the bound or a start the check cannot compare gives none: it may
  be a live process that holds the session now (Claude Code's daemon
  starts a spare again under its id). It is no end evidence
  (`Ended`) by itself: the daemon ends on it only a session that ran no
  turn (roster.R56). Tests: `TestProcessGoneIsTheSightedProcessAlone`,
  `TestProcessGoneSeparatesReusedPIDFromLiveHolder`,
  `TestLiveReplacementCannotBeReleased`.
- claude.R129: The reason of a session with a gone process, or one that left
  it, says what was seen: the process is gone, removed its record, or moved to
  another session, and that the transcript does not show the end. The daemon's
  "has not polled since" is the reason only when the plugin gives none, so a
  silent session's Mod report gives none. Tests: `TestStatusSaysTheProcessIsGone`,
  `TestNoProcessEvidenceIsNotGone`.

## Code map

`internal/harness/claude/records.go` reads records and checks processes;
`sessions.go` derives the sighting, end evidence and state;
`plugin.go` (`Observe`) combines them with the Mod's report. The service records the sighting and acts on
end evidence (`internal/service/agents.go`, roster.R5).
