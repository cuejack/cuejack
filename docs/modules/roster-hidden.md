# Agent roster: hidden connected agents

## Purpose

Keep the owner's lists short without ending connected agents' handles. A
connected agent's handle (a joined handle of an app grant, roster.R5) can
be hidden by the owner or by itself when idle; it comes back on its next
call. Hiding is not leaving: leave (roster.R13) is final and loses unread
messages and the channel subscription. Part of the roster module; the
other rules and code map are in roster.md.

The hide reuses the forget columns of roster.R17 (`forgotten`,
`forget_reason`, `forgot_at`), with no migration, but not its state: a
forgotten session is `gone`, a hidden handle stays `active`, because the
fence (roster.R12), sends (messages.R5) and the subscription (remote.R29)
all need an active handle. The owner's hide of an attached session is the
same mark (roster.R58). Owner forget and remove are one operation and
one CLI (`agent forget`), told apart by the entry's kind.

## Rules

- roster.R40: Only the owner removes a connected agent's handle, by
  handle or name (`agent forget HANDLE`, `POST /v1/agents/forget`, rc
  `agent.remove`, rc.R112), with no reason needed ("Removed from the list
  by the owner."). The transaction sets `forgotten` and records the
  reason and `forgotAt`; the state stays `active`. A hidden or left
  handle is unchanged, so a repeat keeps the first hide. A local joined
  handle (no grant) is not a connected agent: `invalid_argument`. A
  hidden handle stays valid: the grant's calls with it bind, sends to it
  are accepted and kept, its subscription is untouched. It is left out
  of `agents` (shown with `hidden` under `--gone`), the status tree and
  so the Connected agents sections; the status counts the hidden handles
  in `connectedHidden`. The owner's detail has `hidden` with `forgotAt`
  as since when (CLI: "hidden since"); agent-socket views do not. Tests:
  `TestHiddenHandleStaysValidAndReturnsOnCall`,
  `TestRemoveConnectedAgent` (service, rc), `TestNounVerbCommands`.
- roster.R41: A hidden handle shows again under the same handle on its
  next contact, in the transaction of that contact: a bound call of its
  grant with it (each call binds, `BindJoined`), `join(handle=)`, or a
  join with the same key that is accepted. Only contact after the hide
  counts: an operation that bound before it and writes after it does not
  show it again, and neither does a fence check. A channel method's
  handle check (remote.R34) is no contact. Tests:
  `TestHiddenHandleStaysValidAndReturnsOnCall`,
  `TestHiddenHandleReturnsOnSameKeyJoin`, `TestRemoveConnectedAgent`.
- roster.R42: Each joined handle keeps its own last contact (`contact_at`):
  its bound calls write it when it is a minute old (as a grant's last
  use), and a join, a revival or the owner's unhide writes it; a channel
  check does not. The Connected agents row shows it: what this
  conversation last did, not its grant (roster.R5). The daemon's hidden
  sweep runs at its start and once an hour. It hides each shown active
  handle of an app grant that is not revoked, with no contact for 7 days
  and no channel subscription that has not expired, also while another
  handle of its grant is in use. The reason is "No request for 7 days.".
  The sweep decides in one ledger transaction: a call that binds first
  writes the handle's contact (it is then days old), so it stays shown;
  one that binds after shows it again. Tests:
  `TestSweepHidesIdleUnsubscribedHandles`, `TestContactWriteRate`,
  `TestChannelConnectedLastRequest`.
- roster.R43: The same sweep ends each handle hidden for 30 days with no
  contact as a leave does (roster.R13): the state is `left`, the messages it
  did not read become undeliverable, and its subscription ends (remote.R30). A
  later call is the "left; join again" conflict; a join without the old key makes a new
  handle. This bounds old data. Test: `TestHiddenHandleEndsAfter30Days`.
- roster.R44: The owner can show a hidden handle again at once, the
  undo of a remove, also of a stopped session's (`agent unhide HANDLE`, `POST /v1/agents/unhide`, rc
  `agent.unhide`, the menu bar's and the app's Undo). It clears the hide
  and restarts the handle's idle time (roster.R42) in one transaction; a shown handle is unchanged, so a repeat is no
  change; a handle that left is `conflict`; any other entry, an
  active session too (the Mac's own hide stays), is
  `invalid_argument`. The answer is the row as it then is. Owner only. Tests:
  `TestHiddenHandleStaysValidAndReturnsOnCall`,
  `TestHiddenHandleEndsAfter30Days`, `TestDeviceForgetsStoppedSession`,
  `TestRemoveConnectedAgent` (service, rc), `TestNounVerbCommands`.

- roster.R55: A session of a plugin that declares `harness.TurnGate`
  (Claude Code, claude.R115) is listed only after it has run a turn
  (decision "2026-11-18 — A Claude session is listed after its first
  turn"). A new entry registers untried (`agents.turned` 0): its waiter,
  notices, binding and end evidence work as for any session, but it is
  left out of `agents`, the status tree and so the menu bar and the app; a
  gone listing (`--gone`) and a direct read show it with `untried`.
  Untried sessions take no place under the roster's bound (500): the views
  and name lookups read only listed entries, and `agents` and the status
  tree observe untried sessions on their own bounded read (the 500
  newest), so each is sighted while its process lives and its end evidence
  (roster.R56) ends it after a kill. It is marked turned,
  once and for good, in the request that shows a turn: a recorded report
  of its driver that the plugin reads as a turn (`Turned`: for Claude a
  turn id, a prompt, a ring rebuilt from its history after a resume, or
  the working state, or a name that the user gave to this session), or a bound Cuejack call of the session (its MCP era
  report, mcp.R21), also one before its first report. A later registration
  (a reload, a resume of the same id) keeps the mark; a new native key
  (`/clear`, a fork, the empty session a `←` leaves) is a new untried
  entry, but a continuation registers on its role's entry (task.R137),
  which keeps its own. A report's mark commits in the report's own
  transaction; an exact repeat of the newest report (the same waiter, seq
  and body) returns the recorded result and makes a mark it carries that
  is missing; another body at that seq is stale. A plugin
  declares it with `harness.Continuations` as capability A15 Roles
  (docs/capabilities.md); with Continuations alone A15 is partial. A15's
  conformance case reads the plugin's oracle: the plugin finds the parent
  of a recorded continuation, and a turn report shows a turn while a start
  report does not. Tests:
  `TestUntriedSessionListedAfterTurn`,
  `TestUntriedSessionHiddenUntilItsFirstTurn`,
  `TestUntriedSessionIsSightedAndEnded`,
  `TestUntriedRowsCannotCutVisibleRoster`,
  `TestTurnMarkCommitsWithItsReport`, `TestCapabilityConformance`,
  `TestFederationQuarantineHidesRemoteSessions`,
  `TestForgottenWaiterReturnsOnlyOnCurrentContact`,
  `TestScheduleCommandsThroughTheDaemon`,
  `TestStatusPromptsFitEveryReader`,
  `TestStatusPromptsFitEveryReaderManySessions`,
  `TestTurnedReadsTheModsRing` (A15),
  `TestNamedSessionListedBeforeItsFirstTurn`.

- roster.R56: A session that has run no turn (roster.R55) ends when the
  plugin reports its sighted process gone (`ProcessGone`, claude.R116),
  with no transcript read: an untried session has no conversation, so
  nothing resumes it except its harness starting the same id again, whose
  registration revives the entry (still untried). The roster pass
  releases the observed registration (`ReleaseUntried`) in one write that
  releases nothing when the registration changed, any entry of the
  session was marked turned meanwhile (a report of a turn or a bound
  Cuejack call that committed first), or any entry holds another sighting
  than the one the check used (a newer pass sighted a live process). A session that ran a turn needs end
  evidence (`Ended`, claude.R29 and R78); a live process is never gone.
  Tests: `TestUntriedSessionIsSightedAndEnded`,
  `TestUntriedLiveSessionIsNotEnded`,
  `TestLiveReplacementCannotBeReleased`,
  `TestProcessGoneIsTheSightedProcessAlone`.

## Code map

`internal/task/hidden.go` owns the hide, the contact and the sweep;
`internal/task/agents.go` calls them from `ForgetAgent`, `BindJoined`
and `JoinAgent`. `internal/service/agents.go` (`ForgetAgent`) owns owner
authority and the reason rule, `internal/service/joined.go` the contact
flag and `RunHiddenSweep`, `internal/service/status.go` the count.
`internal/local/loops.go` runs the sweep; `internal/rc/connections.go`
serves `agent.remove` and `agent.unhide`; `internal/cli/agents.go` is
the CLI (`agent forget`, `agent unhide`). roster.R55: `MarkTurned`, `UntriedAgents`,
the report's mark and `Agent.Untried` are in `internal/task/agents.go`; the
service marks in `Observe` and `RecordMCP` and registers untried in
`sessionAgent` (`internal/service/agents.go`); roster.R56:
`ReleaseUntried` (`internal/task/waiters.go`) and its call in the
observation pass (`internal/service/agents.go`); `internal/service/status.go`
leaves untried sessions out of the tree.
