# Provider limits: on the cards and screens

## Purpose

How a recorded limit reaches the owner's screens: the limit cards' rows,
the Home line, the push, and the end of a usage limit without a reset
time. Part of the limits module; its purpose, other rules and code map are
in limits.md. The cards' document is limits-view.md.

## Rules

- limits.R5: "Limit reached" in the limit cards' document
  (limits-view.md). Each machine lists its active usage limits (kind
  `usage`, state `active` by limits.R3) from `provider_limits`, the
  newest 16: provider, account, model, the harness's window name, the
  reset time and when it was seen. The harness's error line, the source
  and the attempt are not in it. A rate or capacity limit, a cleared one
  and one whose reset passed are not. Tests: `TestOwnReadings`,
  `TestReachedLimitsOnTheCards`.
- limits.R6: On the cards. A limit goes on the card of its own machine
  (limits.R13). One whose reset passed when the document is made is not
  shown; the same limit (model, name, reset) seen by two machines of one
  card is shown once,
  the one seen last, whole: without a reset time its `seenAt` gives its
  end (limits.R9), so an older one must not hide it, in any machine
  order. This is decided before the Home line and the
  row bound. A limit names a window of the card (`window`), where the
  screens put "Limit reached", only when the window has its name, has
  not reset, and the limit resets at the latest when it does (`ofWindow`):
  a screen hides a window's marks at its reset. Any other limit (one that
  outlives the window, one of a window that reset, one with no reset
  time) is a line of the card with its own reset. Tests: `TestReachedLimitsOnTheCards`,
  `TestDuplicateRefusalKeepsTheNewest`.
- limits.R13: A limit's card. A limit seen by a machine goes on the card
  of its provider and account key whose group holds that machine's
  reading of the key (usage.R101), whichever machine of the group the
  card's reading came from: never on a card of another account's
  readings. A machine with no reading of the
  key gets its own card of limits only, with no reading, named by that
  machine (the owner, 2026-12-02, the decision log "Limit cards merge only on
  reading evidence"). Tests: `TestRefusalOnItsOwnMacsCard`,
  `TestReachedLimitsOnTheCards`, `TestKeysHaveTheirOwnCards`.
- limits.R15: A limit after an account switch. Every usage limit, with a
  known reset or not, ends at a later model response on its key: an
  executor's by its provider, profile account key and model (limits.R2,
  as on main), a joined session's by its provider, resolved home and
  model (limits.R12). Both are in the ledger, so this survives a
  restart. Of the same account, the response shows the limit was lifted
  (an active limit refuses). After the Mac switched to another account
  under the same home (a new setup token), the old account's limit does
  not apply: on one Mac with one default home, the profile account key
  names that home, so the switch case works. The owner sees nothing: the
  limit is gone from the card and the Home line; the ledger keeps it as
  history (cleared, with its response). No stored reading, no account
  data. A response of another model key does not end it; a response seen
  before the limit does not. Residual: after a switch and before the new
  account's first response on that model, the Mac's card shows the old
  account's reading and its limit together (both old, so they agree).
  Two homes under one account key on one Mac are not told apart (Known
  costs). The push dedup (limits.R8) does not change. Tests:
  `TestKnownResetLimitEndsAtALaterResponseOnItsKey`,
  `TestProviderLimitsRecordAndClear`, `TestJoinedResponseEndsALimit`.
- limits.R7: The Home line (`soon`). A reached limit comes before a
  window that will be full: among reached limits the newest seen, with
  its reset time as `at`; else the window whose full time is within 2
  hours (`Remind`, usage.R65), the earliest. A full window's line
  shows by its card (limits.R14): a screen hides the line when that card is stale on its
  clock (usage.R84), the rule that hides the card's projection. The line
  carries the card's `observedAt` only for the age that an old card's
  line ends with (one path for the decision). No line when neither
  exists. Tests: `TestReachedLimitsOnTheCards`,
  `TestSoonIsTheNearestFullWindow`.
- limits.R14: The Home line names its card. A key can have more than one
  card (usage.R101), so `soon` carries `machine`, the id of its card's
  machine: its provider, account and machine name the card. A screen
  finds the line's card by all three and by nothing else (wire version
  5, federation.R110). Tests: `TestHomeLineNamesItsCard`,
  `LimitsModelTests.homeFollowsItsCard`.
- limits.R8: A usage limit that becomes active sends one push of the
  `active` level per provider, account and reset time (push.R31-R33).
  The 90 % and 100 % readings stay on the Mac's own notifications.
  Test: `TestLimitReachedPush`.

- limits.R9: A usage limit without a reset time (limits.R1 gave none) ends
  at the first later model response on its provider, account and model
  (limits.R2), else it may be lifted `UnknownReset` (7 days) after it
  was seen: the longest window Claude (`five_hour`, `seven_day`, the
  per-model weekly windows) and Codex (5 h, weekly) have, so its own
  window has reset by then whichever it was. A shorter bound would drop
  a real weekly limit early; a spend or credit limit that outlives it
  is then missed, which is acceptable (limits.R1). The cards' merge
  drops such a limit past the bound also when a machine of an older
  build still sends it. One rule gives the end, `UsageUntil`: the
  typed reset, else `UnknownReset` after it was seen, to the whole
  second; the state, the merge and the screens use it. Checked 2026-11-17 (claude-agent-acp 0.107.2,
  SDK 0.3.325): the adapter gives a typed reset only from Claude Code's
  `rate_limit_event`, which a model's own limit ("You've hit your Fable
  limit") did not send; the SDK's usage read has per-model weekly
  windows (`model_scoped`) only by their display name, and a usage
  reading never sets or clears a limit. Tests:
  `TestUnknownResetEndsAtTheBound`, `TestProviderLimitsRecordAndClear`,
  `TestUnknownResetLimitOnTheCards`,
  `TestDuplicateRefusalKeepsTheNewest`,
  `TestKeptLimitDocumentEndsAtUntil`,
  `LimitsModelTests.keptDocumentEndsAtUntil`.
- limits.R10: Until then a limit without a reset time is never shown
  as a fresh fact: the cards' document keeps its `seenAt`, and the Home
  line (`soon`) carries `seenAt` for a reached limit; each screen says
  "reset time unknown" and when it was seen (menubar.R189, rc.R354,
  push.R42). Each reached limit and a reached `soon` carry `until`, the
  `UsageUntil` end (`resetsAt` stays the typed reset only); a screen
  that keeps a document while reads fail hides the limit at `until` on
  its own clock. Tests:
  `TestUnknownResetLimitOnTheCards`,
  `TestDuplicateRefusalKeepsTheNewest` (the screens' tests are in
  menubar.R189 and rc.R354).

## Known costs

- Open (a separate change): an executor's model response
  ends limits by the profile's account key, not by the resolved home
  (limits.R2). Two default homes on one Mac share the key "", so a
  response of one ends the other's limit; one home under the default and
  an explicit key is two keys, so a response under one does not end the
  other's limit. A joined session's response is matched by home
  (limits.R12). The change moves response evidence in the ledger, so it
  is kept apart from the card merge.

## Code map

`internal/service/limits.go` derives the state and `UsageUntil`;
`internal/service/limit_readings.go` lists the active usage limits for the
limit cards; `internal/limitsview/view.go` puts them on the cards and the
Home line (`ofWindow`, `soonOf`); `internal/push` sends the push.
