# Agent roster: names

## Purpose

How the roster names an agent: the name sources and their order, the
one display name, shared names in views and in name resolution, and how
Cuejack names an agent in text it gives agents. Part of the roster
module; its purpose, other rules and code map are in roster.md.

## Rules

- roster.R6: The name is read from a plugin's name source (`harness.Namer`)
  while listing, with its source, best first: `user` (a Claude custom
  title), `auto` (the title Claude Code writes, claude.R16; a Codex
  thread's `name`, codex.R9) or `preview` (a Codex thread's first prompt).
  A joined conversation's name is `user`. A name that starts with
  `cuejack · ` (`harness.OpenedNamePrefix`) is the one Cuejack gave a
  session it launched in a hosted terminal (removed with the TUI; such
  sessions remain), not the agent's: it is never recorded, so never shown
  or resolved; a name the human sets later is read. Name and source are
  stored together, bounded to one line, and never an identity. A pull
  session's name read lands only while that read's registration (waiter,
  incarnation) and kept report (generation, seq) are still current. A ledger
  name write or reread failure fails the operation through service.R4;
  it never returns an older name as a successful read. Every
  view (`agents`, `agent`, the status API, `agent list|show`, `cuejack
  status`) shows the name with its `nameSource`, or the nickname when there
  is none (roster.R51); `nameSource` is set only with a name. When two agents shown
  together share a name, each shows the short id of its handle after it
  (`display.SharedNames`, `display.NameLabel`: "name · 000363"); the
  `agents` tool and the CLI apply it. The ledger supplies executor task
  names (R16), without a model call; the CLI labels every name with its
  source. A collision
  only blocks resolving a name (`to`, `agent`, `send`): a name resolves to
  one handle in the request's scope; a shared name is `conflict` naming the
  handles. Tests: `TestRosterSharedNamesShowButDoNotResolve`,
  `TestRosterIgnoresTheNameCuejackGave`, `TestRosterNameStorageErrors`,
  `TestSharedNames`, `TestObserveReadsThreads`,
  `TestObserveReadsTheModsRing`, `TestJoinedConversationsStaySeparate`,
  `TestStatusTellsSharedNamesApart`,
  `TestObservedNameIsFencedByWaiterAndReport`,
  `TestOldNameWriteAfterReloadIsDropped`,
  `TestNewReportFencesStaleName`, `TestSharedNicknameGetsTheShortID`.
- roster.R10: Wherever Cuejack names an agent in text it gives an agent
  (digests, notices, errors, later message labels), it names the handle and
  puts the display name next to it, never the name alone: Claude Code itself
  labels cross-session messages with the other session's title, which is
  not an identity (phase-c probes, "What contradicts phase-c.md" 5). Peer
  message labels follow it (messages.R9); a name conflict lists handles.
  Tests: `TestRosterSharedNamesShowButDoNotResolve`,
  `TestMessageDigestText`, `TestRefusalsUseTheShownName`.
- roster.R16: One display name per agent, in order: `owner`, `user`,
  `task`, `auto`, `preview`, then the handle. Owner, task and adapter
  titles are kept apart from the harness name. Each name is one
  safe line of at most 128 characters; a longer task title
  (task.R63: 160) is cut with an ellipsis. A lower source never replaces a human
  name; removing an owner override shows the name below it. At dispatch,
  an executor takes the task title, else the brief's first non-empty line;
  each new task replaces its task name. An adapter title is session-level,
  imported with its journal cursor, also during setup or recovery, and
  shown as `autoName` in detail below the task name. Owner names are
  ledger names only; since the TUI's removal nothing sets them, and
  those a bound terminal set stay. Cuejack starts no model
  call and sends no name to an executor or attached session. Views show
  this name with the nickname (roster.R51). Tests:
  `TestAgentNamePrecedence`, `TestTaskNameIsOneBoundedLine`,
  `TestAdapterTitleStaysBelowTaskName`,
  `TestBoundedReadersCutEveryTitleCopy`, `TestShownNameCutsTheTitle`.

## Code map

- `internal/task/agents.go`: the table's records, registration, waiter-fenced reports, reads and executor status.
- `internal/service/agents.go`: scopes, enumeration, status from observations, names, views, register and observe operations.
