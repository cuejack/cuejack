# Claude Code plugin: roster and usage reports

## Purpose

What the Mod tells the daemon about its session: for the roster, where it
runs, its turn ring and state, and its name; for the usage table, its
account's rate-limit windows. Part of the Claude plugin; its purpose,
other rules and code map are in claude-code.md.

## Rules

- claude.R13: For the roster (roster.md), the Mod's waiter registration
  carries `$.session.cwd()` (left out when unreadable), the surface
  (`terminal` or none is `cli`) and the transcript as its address
  (claude.R27). The Mod keeps a ring in memory: `turn.start` (prompt),
  the main loop's last 10 `tool.call`s with results (200 characters), a
  tool sequence that changes even when that ring repeats (claude.R45), and
  `turn.complete` (reason, answer); after a load it rebuilds it once from
  `$.session.messages()`, with no time and no state. Notice previews make
  no delivery reports (claude.R5) and cover only the poll's first digest
  page, which the full digest's byte limit can shorten; notices behind
  it may not preview during the turn but still deliver at idle, and `and
  more` counts only that page beyond the 20-notice preview limit, not
  all pending notices. The custom title comes from `session_title` on
  `classic.SessionStart` and `classic.UserPromptSubmit` (null until
  `/rename`) and from `command.run` `rename`. State is `idle` after
  `classic.SessionStart` (not a compaction) or a main-loop turn's end,
  `working` from a turn's start, unknown after a load until it sees one.
  The Mod reports state, ring and title (claude.R16) to `POST
  /v1/agents/observe` under the load's waiter at each turn's start and
  end, on a title change and when a poll carries `report`;
  `session.end` clears them. A report is at most 12 KiB of UTF-8 JSON
  (text, prompt and results shortened in steps, then the status fields
  alone, including the tool sequence; a refused one is logged and sent again with the status only),
  is bound to the session id it was taken from, has its own `seq` (a
  retry keeps it), and is dropped (logged), never sent to another
  session, when its session ended or a newer report was taken. The
  daemon's `stale` answer (roster.R5) is final. The Go plugin reads
  working or idle as the Mod saw it, `unverifiable` without a state or a
  report, with the ring's time as the last activity; its `SessionName`
  is the reported name with its source (claude.R16). Tests:
  `TestObserveReadsTheModsRing`; plugin tests "roster" and "roster
  reports" (`claude plugin test`, in a temporary HOME and
  CLAUDE_CONFIG_DIR).

- claude.R115: The plugin is a `harness.TurnGate` (roster.R55): a Mod
  report shows a turn when it has a turn id or a prompt, a ring rebuilt
  from the session's history after a load (`rebuilt`, kept when the
  report is cut to its status fields), or the state `working`. A name
  with the source `user` counts as a turn, so beside no turn the Mod
  reports a custom title only when the user gave it to this session: a
  title at a SessionStart with the source `startup` (`claude --name`), or a
  `/rename` it saw (`command.run`). Any other title is no sign: Claude Code
  gives the session that `/clear` starts the last one's name (its docs,
  "Manage sessions"), again at a resume, and in the transcript. The
  report the Mod sends at SessionStart (state `idle`, no ring) is no
  turn, so a session nobody prompted, as the empty session each `←`
  leaves, is not listed. Tests: `TestTurnedReadsTheModsRing`,
  `TestNamedSessionListedBeforeItsFirstTurn`,
  `TestNamedSessionIsNotEndedWithoutItsTranscript`; plugin tests "the name of a session
  nobody typed into".

- claude.R16: The Mod reports the session's `name` with its `nameSource`:
  the custom title (`user`), else the last title Claude Code wrote into
  the transcript (`auto`, an `{"type":"ai-title","aiTitle":…}` row), else
  none. After each main-loop turn, at each prompt and at session start,
  when the transcript (`transcript_path`) grew, it reads it (the whole
  file up to 256 KiB, else its last 256 KiB with `tail -c`, bounded to
  5 s) and takes this session id's last `custom-title` (which wins) and
  `ai-title` rows, skipping a cut first line and an unfinished last one.
  A failed read is logged to the debug log and changes nothing; a found
  title is kept until a newer one; `session.end` clears both. A changed
  name is reported at once. The Go plugin takes a name without a source
  (from an older Mod) as the user's. Tests: `TestObserveReadsTheModsRing`;
  plugin test "the transcript tail gives the last titles of this
  session" (the pure parts also run under node; the hook wiring is
  checked only statically).

- claude.R18: Usage (usage.R6). The Mod hooks `session.measure` and,
  synchronously, keeps the newest measurement that has valid windows (`kind` a
  plain kind, `percentUsed` a finite number, `resetsAt`; at most 8) in one
  pending slot. One serialized sender per load posts them and `configDir`
  (`config.js`) to `POST /v1/agents/usage` under its waiter, for the
  registered session only (its id is read each round, since /clear changes
  it). It decides from the newest pending windows: at once the first time or
  when a window appeared, left, or reached or left 100 %, else a minute after
  the last report's dispatch; or it waits until a newer measurement wakes it.
  Never an older measurement after a newer one; one superseded before its send
  is dropped. The dispatch time is the post's time: only a report that went
  out moves the minute. A failed post is logged to the debug log and stays
  pending (unless a newer one replaced it) until a minute after its dispatch
  time; a newer load's HTTP 409 conflict, read by the waiter request helper
  from the status rather than any message (claude.R51), yields the load, drops
  all pending windows and stops usage sends for this load, including later
  measurements, until the load registers its waiter again. Only a conflict of
  a report sent under the registration that is still current does this: one
  sent under an earlier registration (before a reclaim succeeded, also while
  it was pending) is a failed post, kept pending and retried; the sender stops
  when nothing is pending, never with an unhandled rejection; an executor
  session sends nothing. `SessionRateLimit` has no status, so a status change
  is seen only through the windows. The Go plugin is the
  `harness.UsagePusher`. The account is the config dir: "" for the daemon's
  CLAUDE_CONFIG_DIR, else `$HOME/.claude` (also when `config.js` names none);
  a relative one is refused. Windows: `five_hour` 5h (300 min), `seven_day`
  week, `seven_day_opus` and `seven_day_sonnet` "opus (week)" and "sonnet
  (week)", any other kind (`spend_limit`) by its id without a length; the
  percent rounded, past 100 kept; `resetsAt` RFC 3339 UTC, unreadable left
  out; no percent, no window. Executor `rate_limit_info` gives a window only
  with a type and `utilization` (a fraction, times 100; `resetsAt` epoch
  seconds); an `allowed` event carries neither and gives none. Sources `mod`
  and `executor`. No credential, keychain or OAuth read. Tests:
  `TestSessionUsage`, `TestExecutorUsage`, `TestConfigDirIsWrittenAndRead`;
  plugin tests "usage reports" (`claude plugin test`), including first-report
  and confirmation conflicts with `{code: 'conflict'}` responses; plugin test
  "a load that yielded registers again once the newer load released the
  session, and reports usage again", "a usage conflict sent before a reclaim
  stops nothing: usage reports go on under the new registration", "a usage
  conflict sent while a reclaim was pending stops nothing: it belongs to the
  previous registration" (`registration recovery`).

- claude.R58: A measurement with valid windows confirms them even when
  `changed` does not name `rateLimits`. At dispatch the sender compares
  the windows, including reset times, with the last accepted report. The
  first reading and changed windows qualify at once, within R18's minute
  and retry floors; unchanged windows qualify only at least five minutes
  after the last accepted report's dispatch. The installed Claude Code
  2.1.316 measures at main-thread turn end if context, cost or limits
  changed, and on rate-limit changes (a whole percentage point, window
  kinds or limit status). Each event carries the current windows, even
  when only context or cost changed. This is not one event per model
  response; a long turn can have no new event. Tests: plugin tests "unchanged
  windows confirm every five minutes only with a new measurement" and
  "a failed confirmation retries after a minute and only acceptance moves
  its interval".
- claude.R59: Unchanged windows seen before the confirm interval are
  discarded, never held for a later heartbeat. With no new measurement
  there is no confirmation send. A failed qualifying report stays pending
  under R18's retry rules; it does not advance the last accepted report's
  time. A newer measurement replaces it before the next dispatch. An
  account without confirmations still becomes stale (usage.R3): other
  sessions or devices can use the same account. Session activity alone
  never confirms usage. Tests: plugin tests "unchanged windows confirm
  every five minutes only with a new measurement" and "a failed
  confirmation retries after a minute and only acceptance moves its
  interval".

- claude.R31: Current step (roster.R20). While the Mod reports `working`
  and its ring's turn runs (not rebuilt, not silent), the session's step
  comes from the ring's latest step line, the same line its activity
  steps show (`Tool`, ` (error)`, `: result`): the text up to ` (error)` or
  `: `, the tool's name (the Mod records no title), from the report
  Cuejack already holds, with or without activity. Test:
  `TestObserveStepIsTheRingsLatestTool`.
- claude.R131: The last reply (A22, status.R50): with no turn at work, the
  answer text of the ring's turn, which the Mod's report already carries, with
  that turn's id (none after a rebuild). The daemon keeps it when the report
  comes (`Turned`), for the turns after it
  (status.R50). No transcript is read. Test:
  `TestObserveReplyIsTheRingsAnswer`.

## Code map

`integrations/claude-code/plugin/hooks/register.js` (the reports) and
`hooks/logic.js` (the ring, the report bound, the transcript titles);
`internal/harness/claude/plugin.go` reads the reports;
`internal/harness/claude/usage.go` reads the usage reports.
