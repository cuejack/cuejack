# Service: watch

## Purpose

The service's `watch` operation and its transcript detail. Part of the service module; its purpose, other rules and code map are in service.md.

## Rules

- service.R21: `watch` reads one task or one context, scoped like task
  reads. Without a cursor it returns a snapshot (statuses read in one
  query: every working or waiting task and a context's 50 most recently
  updated others, with `truncated` when tasks were left out; the last 20
  lines) and a cursor at the head; nothing older is replayed. With one
  it returns the lines after it and, when any changed, the statuses (the
  same bounded query), waiting up to 30 s and re-reading after commits, at
  most every 250 ms (task.R266).
  More new lines than `limit` (default 50, at most 100, below the 200
  kept per attempt) drop the backlog: the page is a fresh snapshot with
  `reset` and the count dropped. Cancellation is `unavailable`. Every
  read checks, after reading and before returning, that the caller still
  holds the task or context, so after a claim moves it (task.R44) a
  waiting or later read, overflow included, is `not_found` and returns
  nothing written after the claim. A context watch carries `closed` once
  closed, and a close wakes a waiting read. A tool call's line carries
  `tool` (call id, title, the update's status, `noInput`) from its
  entry, so a viewer can fold a call's lines (cli.R40). A message part
  with `cont` folds into the line before it of its kind, task and
  attempt (previews joined, journal.R4; the last part's sequence) in
  task views, snapshots and reads; `part` (preview, `cut`, `cont`) lets
  a viewer join a part whose line came in an earlier read (cli.R41).
  Nothing is held back; the agent view drops `tool` and `part`. Tests:
  `TestWatchSnapshotAndDeltas`,
  `TestWatchOverflow`, `TestWatchContextAndScope`, `TestWatchStopsAtClaim`,
  `TestWatchSeesContextClose`, `TestWatchCloseWakesAWaitingRead`,
  `TestWatchToolLines`, `TestWatchFoldsMessageParts`, `TestWatchPartPreview`.
- service.R26: `watch` with detail `full` attaches each line's transcript
  entry (`host.TranscriptEntry`, stored with the line, task.R50): the
  prompt without its footer or nonce; message and thinking text (later
  parts `cont`); plans; tool calls with kind, title, status, input
  (4 KiB; a command and the agent's words on it apart, `command` and `words`,
  service.R242, harness.R143) and output (8 KiB; a call's repeated output is omitted, an
  extended one is its new part, `outputCont`); permission requests with
  input, options and the ledger approval id; decisions with the decider (`decidedBy` agent or owner;
  `by` link, cancel or policy); turn start, turn end with the stop
  reason, idle, reports (lists cut to 20 items) and stop evidence; other
  lines are notes. Cut text counts the bytes left out. A page's lines
  stop at 256 KiB as the transport encodes them (`EncodeJSON`, local.R28;
  an entry is at most 64 KiB, and a page holds one line): a delta's rest
  follows at once (`more`), a snapshot keeps the newest that fit.
  Snapshot, deltas, overflow, scope, authority and the holder re-check
  after a claim are service.R21's; entries carry no binding
  (service.R13). Entry text is the executor's, control characters
  intact; a renderer makes it safe (cli.R32). Tests:
  `TestWatchFullTranscript`, `TestWatchStopsAtClaim`,
  `TestTranscriptFromJournal`, `TestWatchFullPagesMeasuredAsSent`.

- service.R61: A watch status carries the task view's `sends` and
  `sendCount` (service.R60), read for the watched tasks in one query, so
  a new send or a change of its delivery state is a status change.
  Test: `TestWatcherSendsListedUnderTheTask`.

## Code map

`internal/service/watch.go`.
