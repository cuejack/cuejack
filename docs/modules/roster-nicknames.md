# Agent nicknames

## Purpose

Give every agent a stable nickname next to its changing name (the owner,
2026-11-10). An executor's display name is its current task title
(roster.R16), so a fix round that returns to the same worker shows a new name;
the nickname says that it is the same worker. Part of the roster (roster.md).

## Rules

- roster.R49: An agent's nickname is the name of a star, a planet or a moon, derived from its handle:
  the FNV-1a (32-bit) hash of the handle, modulo the list's length, indexes
  the list (`task.Nickname`). Nothing stores it: no ledger step, no column
  and no wire field. Every machine computes the same nickname for the same
  handle, every time. Test: `TestNicknameIsStableAcrossCallsAndMachines`.
- roster.R50: The list is `internal/task/nicknames.txt`: 484 names of
  stars, exoplanets, moons and worlds of well-known fiction (sources and filters in the file), single
  words of at most 7 letters, without English words, common person or place
  names and names that read badly. 202 star names made two of ten open
  agents share a name one time in five; 484 make it one in ten. The list is
  not changed without need: the index depends on its length, so adding, removing or
  reordering a name renames almost every agent. A change needs the owner's
  decision and a release note, and the phone's fixtures written again (the
  tests of internal/push, internal/rc and internal/menubar name the switch). A test pins the whole file by digest and a
  few names by value. Test: `TestNicknameListIsFixed`.
- roster.R51: A recorded name and a shown name are two Go types:
  `task.RecordedName` (name and source, what the ledger stores, what a
  name resolves by and what a machine wire carries) and `task.ShownName`
  (display text). `task.Shown(recorded, handle)` is the only conversion. It
  composes the roster's display name (roster.R16) with the nickname: an
  owner or user name shows alone, without a nickname (orchestrators keep
  their names); an `auto` or `preview` name shows as it is; a `task` name
  shows after the nickname, "Tarf · Fix the flakes", one line of at most
  128 characters, cutting the title with "…", never the nickname; no
  recorded name shows the nickname alone with `nameSource` `nickname`. A
  qualified handle (`h@machine`, `h#table`) has the nickname of `h`. Every
  display edge converts: the `agents` tool and `agent list|show`, `cuejack
  status`, the menu bar presentation (the phone reads its shown name and
  addresses by handle), table seats and teammates (made by the receiving
  Cuejack from the card), table message labels, refusals, and the labels
  in digests, notices,
  messages and schedules (the ledger reads give the recorded name and
  source; `delivery.Label` converts). On another owner's table the wire
  carries a name's text without its source (table.R14), so there an
  executor shows its task title without the nickname prefix, and a real
  name equal to its own handle shows as the nickname: accepted display
  limits; routing is by handle. Tests: `TestShownNameBySource`,
  `TestShownNameCutsTheTitle`, `TestTableCardShowsTheShownName`,
  `TestSeatCardFallbackShowsTheShownName`,
  `TestRefusalsUseTheShownName`, `TestFederationSendGoneRecipient`,
  `TestMessageDigestText`, `TestTableHandleNameMessage`,
  `TestUnnamedAgentFallback`, `TestStatusTellsSharedNamesApart`,
  `Aurora.unnamedSessions`.
- roster.R52: A nickname is display only: it never resolves `agent`, `to`
  or `send` (messages.R2 is unchanged). A shown name never crosses a
  machine wire as a name: the status API (`StatusAgent.RecordedName`, a
  paired machine's view snapshot), the agent route (`LinkDetail`), a
  send's or delegation's `fromName` and a receipt's `toName` carry recorded
  names, read with the message itself (no second read that could fail
  into an empty name). A peer's names are decoded once at the wire
  (`task.WireName`: in `machineViews.observed` for a view, in
  `readLinkDetail` for the route, in `seatOf` for a card and on a table
  message's arrival): the handle as name with no source (the
  older status form) is no name; a name with a source stays, even when it
  equals the handle. Each machine makes the shown name from the handle
  itself, so a peer of an older build and this one show the same text, and
  a remote session resolves only by its handle or recorded name; a human
  name equal to a star name still resolves. A table card and a table
  message carry the recorded name's text only, the wire as before
  nicknames (table.R14, R15; the display limits are in roster.R51); the
  only shown name on any wire is the menu bar presentation that RC gives
  the owner's own phone. Whether stable nicknames should become an
  address is an open
  observation. Two agents shown together with one shown name, a shared
  nickname included, get the short id of their handle (roster.R6). Tests:
  `TestNicknameShowsButDoesNotResolve`, `TestSharedNicknameGetsTheShortID`,
  `TestRemoteNicknameDoesNotResolve`, `TestRemoteAgentsStale`,
  `TestStatusSamePathWorkspaces`, `TestLinkAgentSendsTheRecordedName`,
  `TestHandleValuedNameKeepsItsSource`,
  `TestForwardNamesComeFromTheMessageRead`, `TestCardCarriesTheRecordedName`,
  `TestTableHandleNameMessage`, `TestSeatCardFallbackShowsTheShownName`,
  `TestTableCardShowsTheShownName`, `TestTaskOutputsCarryTheExecutorNickname`.

## Code map

- `internal/task/nicknames.go`: `Nickname`, `RecordedName`, `ShownName`,
  `Shown`, `Agent.Shown`, `WireName`.
- `internal/table/a2a.go`: the card's name text (`cardName`, `cardText`,
  `seatOf`) and `shown`.
- `internal/task/nicknames.txt`: the list.
- `internal/service/sessions.go`: `wireName`, `LinkDetail`, `readLinkDetail`.
- `internal/service/status.go`: `StatusAgent.Shown` for readers of the status API.
- `internal/delivery/digest.go`: `Label`, the agent-facing label.
