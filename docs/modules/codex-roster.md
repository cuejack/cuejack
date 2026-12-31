# Codex plugin: the roster from inside the session

## Purpose

How a Codex thread's MCP child gives the roster the thread's identity,
state, end and name, without the shared app-server (decision "2026-10-19 —
The Codex roster comes from inside the session"). The child is the thread's
load (harness.R16, roster-loads.md); this page owns what the Codex binder and
plugin do with it. Part of the codex module; its purpose, other rules and code
map are in codex.md. Names, places and gaps (R39, R46, R93, R102, R103,
R106) are in codex-roster-names.md.

## Rules

- codex.R36: The binder binds its connection's load to a thread at the
  first call of a root thread, tool or hook, whichever comes first.
  A resumed thread keeps its existing handle and human name when bound;
  before that its new child is an unbound load (roster.R33), or the shared
  app-server names the thread (R108). The parent's
  resume argv does not bind a load. SessionStart is not required (a hook
  call made while the child starts is lost). A call is a root's unless
  its root id (a hook's `session_id`,
  a tool call's `_meta.sessionId`) differs from its `_meta.threadId`.
  The bind registers the thread's waiter under the load with the hook's
  `cwd`, else the child's, and the address `{codexHome}`, puts the thread
  on the roster, and records its push address under the bind's
  registration (roster.R35, task.R96), so a hook-only thread takes pushed
  notices and the doorbell (codex.R24); a delayed write of a replaced or
  ended open changes nothing. Without a load the binder joins (mcp.R6).
  A bind that fails (also in the address write) or is refused binds
  nothing; the next call or hook binds again, and the daemon repeats only
  what is missing. The unfenced join and address write serve only calls
  without a load and non-root calls, never a refused or failed root bind;
  the tool call still runs. One child
  binds one thread: a call naming another is served and binds nothing. A
  SessionStart with a null `transcript_path` (a helper) never binds, so
  it leaves no roster entry; a helper whose SessionStart was lost binds
  at its next hook (known residual). Tests:
  `TestTheFirstCallOfARootThreadBindsTheLoad`,
  `TestAHookBindRegistersThePushAddress`,
  `TestAHookOnlyThreadTakesQueuedMessages`,
  `TestARejectedCodexToolBindKeepsTheNewerAddress`,
  `TestARefusedToolBindRetriesWithoutLegacyWrites`,
  `TestTheCodexRelayIsTheThreadsLoad`,
  `TestResumedCodexLoadKeepsItsHandleAndHumanName`.
  The hook-only integration test checks the typed delivery address and
  actual queue list/add requests to a fake app-server, including the target
  thread and fixed doorbell input. Diagnostic prose is no delivery evidence.
- codex.R108: The shared app-server's list of loaded threads is what tells
  Cuejack a thread that made no call yet (`codex resume` and nothing said:
  Codex runs SessionStart only with the first turn). `Enumerate` gives it,
  the roster registers it or brings it back (roster.R2), and its name, state
  and delivery follow from its id as for any listed thread. No call is made
  into the thread. It is no guess: the process that runs the threads names
  them. That process is the peer of the control socket (`harness.PeerPID`),
  and a load is its when it is the parent of the load's child
  (`LoadProcess.Host`). Codex shares one child between the threads of that
  process, and starts none while its tool list is cached (0.180), so such a
  load says nothing about which threads there are: once the list had its
  form and no read of a thread on it failed, it has no row and puts none in
  the background (`ListsLoad`, roster.R33, R34); a thread past the read
  budget is no failure, so the row does not come and go. A thread unloaded
  since the list is read again after the rows, so an answer older than a
  return or a bind ends nothing. When that process says that it has not loaded a bound thread, the
  thread has ended, also while its child runs for another thread. A
  subagent's thread (`sessionId` is not its own id) is not listed. A load
  with another parent (`-c`, `--profile`, `--no-daemon`, the Codex app)
  stays as in R36, and its text says what helps: say one word in it. The
  list and `thread/read` neither load nor hold a thread; Cuejack never
  starts the daemon. A thread that `/new` or `/clear` left unused stays
  listed and idle while the TUI runs: the TUI keeps it loaded. Tests:
  `TestASilentResumedThreadIsItself`, `TestASilentSessionOfAnUnknownHome`,
  `TestACopiedHomeDoesNotTakeASession`, `TestAnIncompleteListKeepsTheNamelessRow`,
  `TestALateNotLoadedDoesNotEndASessionThatCameBack`,
  `TestTheNamelessRowDoesNotComeAndGo`,
  `TestEnumerateListsLoadedThreads`.
- codex.R37: The binder reports the thread's state under the load's waiter
  (harness.R16) after each of the thread's own hooks: the thread id, the
  state, its turn and since when, the event and per-load hook sequence
  (codex.R61), SessionStart's source, what
  bound the load (`hook` or `tool`), the child's process (pid and start, its
  host's) and when the load opened. Codex runs one turn of a thread at a
  time and calls its hooks in order, so each event applies as it comes:
  SessionStart is idle; UserPromptSubmit is working; Stop is idle, or
  working when it handed a digest (the turn goes on, codex.R22); Interrupt
  is idle; PermissionRequest is waiting, since an approval may be asked
  (it also fires when auto-review decides). A failed turn calls
  no hook, so its working state stays with its start time;
  idle never comes from silence. Tests:
  `TestHooksGiveTheThreadsState`, `TestTheCodexRelayIsTheThreadsLoad`.
- codex.R38: `Observe` gives a thread with a live load (its waiter is live,
  roster.R5) the report's state: idle (last activity its time), working
  ("Working since Oct 19 15:04 UTC."), waiting-on-user ("It may wait for an
  approval."); without a state it is unverifiable, "Codex runs this thread
  in its own process. Its state shows when its next turn starts or ends.",
  or, when only a tool call bound it, "No Cuejack hook has run in this
  thread yet. If this stays, give your user this command:
  cuejack integrate codex; it installs the hooks and says if Codex trusts them." A report of another thread is no report. A
  thread whose load went silent ends (`Ended`, "The Codex session closed
  this thread, or its process ended.") only when the child's process is
  gone on proof (harness.R18); else it is unverifiable, "Cuejack lost its
  link to this thread's Codex process." The shared app-server is an extra
  source: a thread it has loaded gets its exact status (codex.R9), else the
  load's state stands, unless it hosts the load itself (R108). A thread without a load and without an app-server
  that answers is unverifiable, "Cuejack has no link to this thread." Test:
  `TestObserveFromTheLoadsReport`.
- codex.R48: Asked for activity, a thread that the shared app-server has
  not loaded gets its last turn from its load's report, as its own hooks
  gave it: the turn id, running while working or waiting, else `ended`
  `completed` after Stop or `interrupted` after an interrupt, and `at` the
  report's since. It has no prompt, steps or reply: only the shared
  app-server gives those (codex.R9). Before a turn's hook (no turn id, or a
  session start) there is none. The agent view shows "last turn
  (completed) TIME" or "current turn TIME". Test:
  `TestLastTurnFromTheLoadsReport`.

## Code map

- `internal/harness/codex/load.go`: the binder's load: binding, the hook
  states and the report.
- `internal/harness/codex/roster.go` (codex.md): `Observe` and
  `SessionName` read the report; `Enumerate` leaves out a home covered by
  loads (R46).
