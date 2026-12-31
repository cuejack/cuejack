# Agent roster: status and delivery

## Purpose

An agent's status, its reason and its delivery class on the roster
(roster.md), from trusted observations only: what makes an agent idle,
working, waiting, unverifiable, connected, stopped or gone. Part of the
roster module; identities, names and views are in roster.md.

## Rules

- roster.R5: Status is `idle`, `working`, `waiting-on-user`, `unverifiable`,
  `connected`, `stopped` or `gone`, from trusted observations only, with a reason when
  not idle or working:
  - a connected agent's handle (a joined handle of an app grant) is
    `connected`: it works only through its own calls, so it has no turn to
    observe; its `lastActive` is the handle's own last contact (roster.R42,
    recorded at most once a minute), what this conversation last did, not
    its grant's last request; on the status node `lastSeen` carries it
    (status.R14);
  - an executor's from its journal in the ledger: closed context `gone`, a
    host condition (executor.R10) or an uncertain turn `unverifiable`, a
    waiting permission request `waiting-on-user`, a turn in flight
    `working`;
  - a Claude session's from its newest waiter: not live (silent past 90 s,
    task.R53) `unverifiable`; else its Mod's report under that waiter:
    `working` from `turn.start` to `turn.complete`, `idle` after a session
    start or a turn's end. A waiter that has not reported, or whose Mod saw
    neither since it loaded, is `unverifiable`, never idle (claude.R13).
    Beside both, Claude Code's own session record (claude.R29);
  - a Codex thread's from its load's report (codex.R38); `thread/read` on
    the shared app-server wins for a thread it loaded: active is `working`
    or `waiting-on-user`, a loaded `idle` is `idle` at once. Codex idle
    means reachable for notice push, not an open window; it includes the
    unload-delay grace after the last client left and threads the daemon
    restored without a client (codex.R9; accepted by the owner 2026-10-12).
  An unverifiable `why` ends "It may still run." (`MayStillRun`): not seen
  now is not ended. Only a session whose process is gone has no such end
  (claude.R129). It shows `lastActive` and its age ("3m ago"): the last
  turn start or end its plugin reports (a Codex thread's last turn, a Claude
  ring's time), else the last time the daemon saw it in a turn, which it
  records. The daemon's own observation of a session without a waiter is written only when it changed, so
  a poll of an idle session commits nothing (`TestAPollOfAnIdleSessionCommitsNothing`). Reports are fenced by the waiter: `POST /v1/agents/observe` from
  a replaced waiter is `conflict` and records nothing, and a replaced
  waiter's release changes nothing. Within one waiter each report carries a
  `seq` (1 or more); one not above the highest accepted is `stale`
  (`recorded: false`), changes nothing and is final for the Mod. A stored
  report also notifies the plugin's open conversation readers (service.R90);
  a refused or stale report does not. A session
  is recorded `gone` on end evidence (the current waiter's release, `session.end`
  with no later registration, a closed context, or a plugin's `Ended`, which
  releases only the registration it observed; claude.R29) or the owner's
  decision (R17). Silence, a missing app-server or an unloaded thread is
  `unverifiable`, never gone. A successful not-loaded observation or
  codex.R9's no-record rejection also carries `dormant`, which changes no
  status, ledger state or CLI visibility and is live evidence only, never
  restored. Tests: `TestOldWaiterNeverOverridesNewConnection`,
  `TestRosterStatusFromTrustedObservations`, `TestExecutorOnTheRoster`,
  `TestUnverifiableShowsLastActive`, `TestStaleReportIsRejected`,
  `TestObserveLoadedIdleThread`, `TestObserveUnverifiableThreads`,
  `TestDormantRosterAndOpenTasks`,
  `TestNativeEndEvidenceEndsTheSession`,
  `TestConnectedAgentOnTheRoster`,
  `TestEndEvidenceReleasesOnlyTheObservedRegistration`.
- roster.R59: A plugin's reason beside `idle` (`Observation.Why`) says why
  messages do not wake the session now, as Claude Code's after a person's Stop
  (claude.R141). It is no state. The daemon's status shows it in
  `agent show`, the menu bar (menubar.R289) and the phone (rc.R103; whole in Session details), also for a paired computer's session; the table of
  `agent list` shows no reasons. It is written for the owner and for agents. Test: `TestSendSaysThatAStoppedSessionWaits`.
- roster.R15: A session's `delivery` is setup's classification (setup.R3,
  `classifyDelivery`), never its plugin's kind alone: `push` while the
  daemon pushes into it (Codex) or its own waiter is live (Claude Code's
  Mod); `pull` while the harness's push setting holds it,
  while a pull session has no live waiter (never registered, released, or
  silent past the waiter timeout), and for a joined session.
  `deliveryDetail` says why, and `agent show` prints it. An executor has
  none. Test: `TestRosterDeliveryMatchesSetup`.
- roster.R37: An executor whose adapter sleeps (executor-sleep.md) keeps
  the status its ledger facts give (roster.R5), idle: asleep is not a
  status. The roster views and the MCP `agents` tool do not show it, so an
  agent sees a sleeping executor as an idle one, and a message to it is
  the same. Only the owner's status shows it, as `asleep` on an idle
  executor's row (status.R19), from the driver's last observation
  (executor.R27). Why an idle executor stays awake past its window
  (executor.R47) is shown to agents too, since an originator may close
  the context: the `agents` tool's line carries `awake` in words ("1
  background process"; none for `harness`, host.R91), the roster view
  the typed reason. Tests:
  `TestIdleExecutorSleepsAndAMessageWakesIt`,
  `TestBackgroundProcessShowsWhyAwake`, `TestAgentLineSaysWhyAwake`.
- roster.R45: A session with trusted end evidence shows `stopped`.
  `originators.released_at` is its end time; the ledger stays `gone`.
  The default roster keeps its name and conversation source for 24 hours
  in registration order, then hides it. `gone` and handle reads still find
  it. Its reason is
  "Its session ended. It comes back when its app resumes it."
  This does not identify its cause, infer idle or resume it. New
  registration restores the same handle at once (R5). Owner-forgotten and
  left entries stay hidden. Tests: `TestStoppedSessionWindow`,
  `TestNativeEndEvidenceEndsTheSession`, `TestStoppedSessionHistoryAndSend`.

## Code map

- `internal/task/agents.go`: waiter-fenced reports and executor status.
- `internal/service/agents.go`: status from observations and the views'
  status, reason and delivery.
