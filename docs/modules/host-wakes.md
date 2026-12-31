# Host: wakes

## Purpose

Record what the harness reports about the session's own background work:
the records that the session **will be woken** (wakes) and the cycles it
starts by itself (decision "An executor waiting on its own background work
is still working"). The host journals them as one neutral record and never
interprets them; the executor driver
decides what they mean for the task. Part of the host module; its purpose,
other rules and code map are in host.md. What a harness's frames mean is
its plugin's (`harness.Waker`): Claude's in claude-code-wakes.md.

## Rules

- host.R33: A hosted plugin that is a `harness.Waker` gives the `_meta`
  of session/new and session/load (`SessionMeta`, which gets the
  session's bridge for a plugin that attaches it there) and one reader per
  adapter process (`WakeReader`), so a loaded session's new adapter is
  asked again. The host feeds it every notification of its current
  adapter, except the session updates a session/load replays. When the
  reader's state changes, the host journals one `wakes` record (an
  observation, synced at its write: journal.R9) with the whole state (`harness.Wakes`),
  never a delta:
  - `wakes`: each wake's `kind` (shell, monitor, agent, workflow, task,
    wakeup), `label`, `since` (when the host first saw it), `due` (the
    end the agent declared, absent when none) and `ended` (the work ended
    and the session is still owed its notification or the idle after it);
  - `cycle`: the last edge, `running` or `idle`, at `cycleAt`. An edge is
    the harness's own report, also for a prompted turn; which cycle a
    prompt did not start is the driver's to tell.
  A record lists at most 64 wakes, the newest, and counts the rest in
  `omitted`, with any the reader cut itself (host.R105); a label is one line of at most 200 bytes; times are
  journaled in UTC. `hello` carries the last record as `wakes` while it
  holds a wake or an edge. A provider without the capability (a generic
  ACP agent) writes none.
  Tests: `TestWakesJournaledFromTheAdapter`, `TestWakesJournalRoundTrip`,
  `TestWakesRecordIsBounded`.
- host.R34: Wakes belong to one adapter process: a CLI starts with an
  empty background set and nothing of a gone process can wake the
  session. When the adapter whose reader wrote the last record exits, and
  when a host starts on a journal whose last record holds any, the host
  journals the empty set with the `reason` ("the adapter exited", "the
  host restarted"). The exit of an adapter that did not write the last
  record (one already replaced, whose exit callback comes late) clears
  nothing. Tests: `TestWakesClearedWithTheirProcess`,
  `TestLateExitOfAReplacedAdapterKeepsWakes`,
  `TestClaudeExecutorSleepsWithoutANotice`,
  `TestClearedWakesEndTheWait`, `TestCycleInputCanCancel`,
  `TestStaleOpenCallEndsAtAdapterExit`, `TestStaleOpenToolCallClears`.
- host.R35: The Codex plugin gives cycle edges only. codex-acp forwards
  app-server `thread/status/changed` as a session_info_update with
  `_meta.codex.threadStatus`: `active` is `running` and `idle` is `idle`;
  a flag change while active, `systemError` and `notLoaded` are no edge.
  Codex has no record that a session will be woken, so
  it never gives a wake and needs no `_meta`. Tests:
  `TestThreadStatusEdges`, `TestCodexStatusIsCycleEdgesOnly`,
  `TestNoReportResumesOnRunning`.
- host.R105: One harness-neutral rule for a plugin that is no Waker and
  declares that its session comes back after its background work
  (`harness.ComesBack` yes, capability H21, harness.R111; the owner
  2026-11-24): a tool call still `pending` or `in_progress` when the
  prompt response ends a turn is background work of the session (the ACP
  v2 Background Work RFD gives an unfinished tool call after idle this
  meaning). `acp.OpenCalls` keeps the adapter process's open tool calls
  and yields the session's background items (`Background`).
  - The set is taken at the response in the peer reader's order
    (`Client.StartPrompt`'s hook, `Peer.StartAt`): every frame before
    the response is in, none after it; fenced to the current adapter
    and to the turn, which must be the last and not ended. Its record
    comes before the turn's `turn_end`, so the ledger sees it at the
    idle; later updates follow in the same order.
  - Only valid ACP v1 transitions fold: a `tool_call`
    creates a call (no status is pending); a `tool_call_update` changes
    a known open call; `completed`, `failed` and `cancelled` end it;
    pending, in_progress or no status keep it; any other status is
    unknown and changes nothing; an update of an unknown id, or of an
    ended one (the last 256 ended ids are kept), changes nothing.
  - Items are the calls open at the response, whichever turn started
    them; a call that ended before it is none. An item whose call ends
    after it stays ended (owed) until the next response.
  - One bound, the journal's (64 wakes): a call over it is cut, the
    oldest first, and leaves the items. The cut is a fact: its count is
    the record's `omitted` for the life of the adapter process, so the
    list is never read as empty (task.R81).
  The host gives each item as a wake (an `execute` call is `shell`, any
  other `task`; the title is the label; no `due`, no cycle edge) through
  the reader of host.R33. Nothing reads silence or a timer: the hold ends
  as task.R81 and R84 end it (a report, a message, cancel), or by the
  clears of host.R34 (the adapter's exit, the host's restart). A Waker
  (Claude declares yes) keeps only its own reader, its evidence, so its
  open tool calls add none. A plugin that declares no (Codex) or nothing
  (a generic ACP agent) gets no reader from this rule: codex-acp's v1
  stream can drop an unfinished item without a final status, so the Codex backstop waits for ACP v2. A v2 `background`
  list can later fill `Background` without a change to this rule. Tests:
  `TestOpenToolCallsAtTheTurnEnd`,
  `TestOpenToolCallsFoldValidTransitions`, `TestOpenToolCallsCutIsKept`,
  `TestOpenToolCallsAreWakes`,
  `TestOpenCallEndingAfterTheResponseIsOwed`,
  `TestCutOpenCallsStayOmitted`, `TestStaleOpenToolCallClears`,
  `TestWakerIgnoresOpenToolCalls`, `TestOpenCallHoldsUntilTheReport`,
  `TestOpenCallWithoutComeBackIsNoReport`,
  `TestOpenCallUndeclaredIsNoReport`,
  `TestStaleOpenCallEndsAtAdapterExit`,
  `TestStaleOpenCallTakesMessageAndCancel`,
  `TestBackAfterBackgroundDeclarations`.

- host.R36: A report is journaled first; nothing slow comes before it,
  so listing processes never changes a report against a cancel (host.R9,
  R10; task.R36). After it, when its turn is the last one, ran through the
  adapter that runs now and has a start listing, the host lists, outside
  its lock, the adapter's processes outside its group that run then and did
  not run at the turn's start (host.R21), records them as the adapter's
  descendants (journaled), so a stop kills them even after the adapter
  exits (host.R13), and appends `report_processes` with them. A failed
  listing appends none: the count is unknown (task.R85). Tests:
  `TestReportListsTheTurnsProcesses`, `TestReportBeforeSlowListing`,
  `TestReportNoticeNamesProcesses`.
- host.R37: A cancel of the last turn that ended idle without a report
  (no cancel or verdict on it) stops the session's own work: it cancels
  that turn's waiting approvals and questions, as a turn's cancel does,
  and, while the last wakes record has a running cycle, cancels that
  cycle once. The cycle is named by the adapter, its session, the turn it
  follows and its running edge. The session/cancel is written under the
  gate that admits prompts, only if that cycle still runs and no turn was
  admitted since; else nothing is written, so it never reaches another
  turn. After the cancel timeout, a write still in progress means the
  adapter does not read its input: the host stops the adapter written to,
  whether or not the cycle ended or its edge changed since, and the write
  keeps the gate until the stop ends, so the next prompt or close finds
  the adapter gone and starts or reconnects as usual. A failed stop (the
  adapter outlives it) keeps the adapter marked stopping, never reused;
  the next admission stops it again, and no adapter starts while its
  group remains (host.R1), so that prompt is refused. With no write in
  progress it stops the adapter, under the gate, only when that same
  cycle still runs. The adapter's exit clears the wakes (host.R34). It
  journals no cancel on the turn; the cycle's idle edge or the clear is
  the evidence.
  Tests: `TestCancelStopsTheCycle`, `TestCycleCancelDoesNotReachANewPrompt`,
  `TestCycleCancelReachesItsCycle`, `TestEndedCycleDoesNotLeaveCancelGateHeld`,
  `TestFailedStopDoesNotReuseAdapter`.

## Code map

`internal/harness/wakes.go`: the capability, `ComesBack` and the neutral
types. `internal/acp/background.go`: the background items of ACP v1
(`OpenCalls`, host.R105). `internal/host/wakes.go`: the reader of a
process (`wakeReader`, `openCallsReader`), the record (`SessionWakes`),
its bounds, the feed, the prompt response's record (`turnWakesLocked`,
from `turn.go`) and the clears; `host.go` calls them from the sink, the session
setup, the adapter's exit and the host's start. `internal/harness/codex/wakes.go`:
the Codex reader. `internal/acp/acptest/wakes.go`: the fake adapter's
directives (`fake:wake-task`, `fake:wakeup`, `fake:cycle`,
`fake:codex-status`, `fake:open-call`), in the probe's order.
