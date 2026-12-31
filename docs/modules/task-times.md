# Task: ledger times

## Purpose

One layout for every time the ledger writes, so that SQL and Go can
order and compare its times as text. Part of the task module; its code is
in `internal/task/times.go`.

## Rules

- task.R101: The ledger writes every time in `TimeLayout`
  (`2006-01-02T15:04:05.000000000Z`: UTC, nine fraction digits), through
  `Stamp` or `now()`, so two values sort as text in time order. It is
  RFC 3339, so every reader (Go, JavaScriptCore, V8, Swift
  `ISO8601FormatStyle`, older peers) parses it. A host journal time
  enters the ledger reformatted (an observation's `At`, `cycle_since`);
  the trigger `link_message_state` pads SQLite's milliseconds to nine
  digits. An old `notices.created_at`, which goes out in the link stream and
  is in the importer's duplicate digest (federation.R18), and an imported
  notice's `created_at`, kept as received, can have another form. Neither is
  compared as text (notices go by sequence). Times inside JSON columns (a
  session's wakes, an observation) keep the host's form; their readers
  compare parsed times (`earlier` for a wait's `Since`). Readers outside
  the ledger that may get another machine's times compare parsed times
  or a key padded to nine digits, never milliseconds only (the menu
  bar's current activity, the Claude
  Code view's newest-first order, the iOS app's current task of an
  executor). Tests: `TestWaitSinceComparesTimes`,
  the Claude Code view test "newest
  first compares times, not text", the iOS model test
  `currentTaskComparesInstants`.

## Code map

`TimeLayout`, `Stamp`, `ledgerText` (times.go); the trigger
`link_message_state` (baseline.go); `now()` (store.go); `stamp`
(limits.go); `earlier` (background.go).
