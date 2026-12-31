# CLI: watch output

## Purpose

The `task watch` and `session watch` commands, the `--full` transcript printer and the lines of an executor's sends (also in `task show`). Part of the cli module; its purpose, other rules and code map are in cli.md.

## Rules

- cli.R28: `task watch --task ID` and `session watch --context ID` print the snapshot, then each delta as plain
  lines, and exit on Ctrl-C, when a watched task ends, when a watched
  context closes, or after a minute of an unreachable daemon, with an error
  that says so (`--once`: after the snapshot; `--json`: each page). Every string from the daemon is made one
  terminal-safe line before printing; a status line carries the host-unreachable
  reason (service.R25), as `task show` does. A backlog drop says how many lines were
  skipped; an unreachable daemon is retried and the watch rejoins with a fresh
  snapshot. Tests: `TestWatchPrinter`, `TestWatchArguments`,
  `TestNounVerbCommands`, `TestWatchGivesUpOnAGoneDaemon`; validation: `scripts/smoke.py`.
- cli.R32: `--full` prints the transcript (service.R26): a timed header per
  entry and an indented body (`>` tool input, `|` output, plan marks), a
  streamed message continued in place across pages, cut text as `… N more
  bytes not shown`, and a permission request's approval id. A thought without words
  is not printed (service.R241). Bodies keep
  newlines and tabs and drop escape sequences whole (CSI, OSC and other
  strings, C1 forms too) and every other control or format character, so
  executor output cannot drive the terminal; headers become one line. Light
  ANSI styling is used only when stdout is a terminal, and not with
  `--no-color`, `NO_COLOR` or `TERM=dumb`. Bodies wrap at words to the
  terminal width (`COLUMNS` overrides; off a terminal, no wrapping without
  it). A page with `more` is read again before the watch exits. The transcript
  shows whatever the executor printed. `approval show` prints the executor's
  request through the same safe text. Tests: `TestTranscriptPrinter`,
  `TestSafeText`; validation: `scripts/smoke.py`.

- cli.R40: Without `--full`, a watch shows each tool call once per state
  (service.R21 gives each tool line its call): an update without a status
  keeps the call's last status, and a call's line is printed only when its
  state (title and status) differs from the last printed for the call. A
  line followed at once by another of the same call is folded into it, and
  a pending call without input is not printed (an adapter announces a call
  before its input is complete; its next update shows it). The printer
  composes `tool: TITLE (STATUS)` from the call's title and status, made
  safe, cutting the title so the status always shows within the timeline's
  160 bytes; a line without a title (an old entry) keeps the host's text.
  A fresh snapshot starts again.
  `--full` and `--json` show every line. Tests:
  `TestWatchFoldsToolCalls`, `TestWatchToolLines`; validation:
  `scripts/smoke.py`.
- cli.R41: Without `--full`, a watch prints a streamed message as one line
  drawn from its `part` preview (service.R21, journal.R4): a part with
  `cont` joins the open line of its task and kind. The line keeps its
  preview, bytes written and cut, never read from its text, and holds back
  the ellipsis's room until it ends. Other output ends it. Tests: `TestWatchJoinsMessageParts`,
  `TestWatchMessageLineState`.

- cli.R64: `task show` lists the task's sends (service.R60) after its
  messages, one row each: time, target (`originator` or `sibling` and
  the handle), attempt, delivery state and text, made one terminal-safe
  line; "sends (the last N of M)" when older ones are left out. Test:
  `TestSendsArePrinted`.
- cli.R65: A watch prints each send of a watched task (service.R61) the
  first time it sees it, as a timed line `send to TARGET (ATTEMPT,
  STATE): TEXT`, then `send ID: STATE` at each change of its delivery
  state; a status line is printed only when something other than the
  sends changed. A fresh snapshot prints them again. Test:
  `TestSendsArePrinted`.

## Code map

`internal/cli/watch.go`, `internal/cli/transcript.go`; the `task show`
sends in `internal/cli/tasks.go` (`showTask`).
