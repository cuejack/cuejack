# Remote control: the rows of Home on the phone

## Purpose

What each row of the iOS Home says and does (decision "2026-12-24 — The phone's
Home says what was said last"): the last reply, what the owner did not see, the
needs, the closed line, the search, the
menu of a held row, and what a covered Home costs. The list's places are
rc-home.md's, the logos rc-rows.md's, the swarms rc-swarm.md's.

## Rules

- rc.R442: The view gives an agent's last reply, idle or at work, as `reply`: `id`,
  what the agent's conversation calls it, `at`, its age, and `line`, its first
  line (status.R50). Only the phone's view has this field, and it goes over the
  encrypted channel only: the status document, another machine's view, a push, a
  log and a diagnostic record have none (`json:"-"` in `service.StatusAgent`),
  and no MCP tool gives the kept line of an agent at work. Apart from it, the
  detail of one agent (`agents`) gives an idle session's last answer as its
  activity's `text`, over MCP too. A changed reply reaches an open
  subscription, but it is no change of the `revision`. A view over its size
  leaves out all lines first, before any task (status.R36); the ids and ages stay.
  Tests: `TestTheViewHasTheLastReplies`, `TestStatusReply`.
- rc.R443: "Not seen" is the phone's own (`SeenReplies`): for each Mac and agent
  the id of the reply seen last, in the app's own defaults, with no text. No Mac
  and no other phone knows it. The first read of a Mac that has replies marks
  all of them as seen. Another id is another reply; no times are compared. A
  reply is seen when its conversation, in front with no sheet over it, with its end in view
  (`ScrollFollow.showsEnd`; near it, where the page follows already, is not enough)
  and freshly read, has that reply itself (`ConversationModel.has(reply:)`: the
  executor's item, or the session's ended turn with an agent's message in it,
  whatever follows that; a message of another turn never counts), or by Mark as
  read. A status that is ahead of the page marks nothing. A turn
  that runs changes nothing: a seen reply stays seen, and a conversation marks
  only an idle agent's (`Agent.markable`).
  Accepted: a Claude
  report that is ahead of its transcript inside one turn marks the reply when
  the page has only an earlier message of that turn. A forgotten Mac's marks go. Tests:
  `HomeTests.repliesAreNewUntilTheOwnerSawThem`,
  `HomeTests.anAgentThatRepliesLaterIsNew`,
  `HomeTests.aTurnChangesNothingThatWasSeen`,
  `HomeTests.aConversationHasOnlyTheReplyThatItShows`,
  `HomeTests.aReplyIsAMessageOfItsOwnTurn`,
  `ScrollFollowTests.nearTheEndIsNotItsEnd`;
  `FreshnessTests.testCachedConversationStaysReadable`.
- rc.R444: An agent's row is its name and one line (`Placement.rowLine`), the
  same for a session, an executor and a Lobby row. The line is what it said last,
  idle or at work, until it says something newer. What it waits for, why it is
  not heard and a stopped state go first. An executor at work says what it does
  (`nowLine`), and its last message only without that. With no message: branch
  (an executor: its harness and model) and step. Idle, its age is at the right:
  of the reply, else of its last activity; while the reply was not seen, name
  and line are bold, with a `brand` dot, and VoiceOver adds "new reply". At
  work: no age, no bold, no dot; the avatar shows the work.
  It waits for the owner: the name is gold. Folded: its state word and branch.
  At an accessibility text size the age has its own line. A held row has a menu:
  Mark as read or unread (idle, with a reply), Copy name, Hide (a stopped session
  only; Undo in the toast shows it again, roster.R44), Stop turn (a session at
  work). Stop turn reads the conversation first and names the turn that runs,
  one keyed stop as the conversation's own Stop (inputs.R7), which asks nothing
  either; what came of it shows in the toast's place. Tests:
  `HomeTests.aRowSaysTheLastReplyIdleOrAtWork`,
  `HomeTests.stopTurnNamesTheTurnItRead`, `TestDeviceForgetsStoppedSession`;
  `HomeTests.testAHeldRowHasItsActions`.
- rc.R445: A project has one closed line, "3 finished · 1 stopped · 4 not heard
  from in a day": first the branches whose card is `finished`, then the folded
  sessions (rc.R417). `finished` is the Mac's (menubar.R259); the phone has no
  rule of its own and closes nothing. The branches of holders without a row
  (`unlisted`, status.R49) are counted apart: "3 finished · 2 finished by others". Open, a finished branch has its row and
  opens its newest task. A branch joins the line after its burning cards and its
  gathered swarm left Home. Tests:
  `HomeTests.theClosedLineTakesTheMacsFinishedBranches`.
- rc.R446: Home has the system's search field, always shown. Every word must be
  in an agent's name, its project or its branch, or in a task's title, its
  project, branch or agent, whatever the case, accents and width. It searches the
  views that the phone has, of every Mac whatever the filter, also what Home
  folds, and asks no Mac (`HomeSearch`). The results take Home's place: Agents
  (folded ones last), then Tasks, each with its Mac's tag (rc.R453) when there are
  several; at most 50 of each, connected agents
  among the Agents, and it says how many are left out. The list behind the
  results is out of VoiceOver's reach. No match says
  what was searched; a Mac with no read or an old one is named. Tests:
  `HomeTests.searchFindsWhatThePhoneHas`,
  `HomeTests.connectedAgentsCountInTheSearchsLimit`;
  `HomeTests.testSearchFindsWhatHomeFolds`.
- rc.R447: While another tab or a page covers Home, a status update does no work
  there: Home draws `MachineModel.home`, which stands still
  (`AppStore.homeHidden`). When Home is back it has the last view at once; what
  came meanwhile is not dealt, burned or slid in, and a swarm that ended still
  gathers once (rc.R396). Need you, the badge and the pages read `snapshot`.
  On a visible Home a project is drawn again only when its data changed
  (`HomeProject` is `Equatable`). Tests: `HomeTests.aCoveredHomeKeepsItsView`
  (the drawing itself is measured, not tested).
- rc.R453: A tag names a Mac by its short name (`AppStore.tag`): with several
  Macs on the phone, whatever the filter, without the beginning, up to
  a dash, that all their names share; the rest stays as it is and is never empty,
  so two names never get one tag. It has the tags of the project headers, the Lobby,
  the search, Connected agents and Tables, and the line under a Need you card's
  name. A sentence, Settings, the line of a Mac that is away and VoiceOver say
  the whole name. A row's words are cut before its tag. The short name of a usual
  Mac is whole at the default text size, on an iPhone SE too; where the room is
  too small it is cut in its middle, and the age keeps its room. At an
  accessibility text size the tag has its own lines, whole. Tests:
  `HomeTests.aTagLeavesOutWhatAllMacsBeginWith`;
  `HomeTests.testALongNameKeepsItsRow`; simulator captures `home-lines*`.

## Accepted limits

- The list is not lazy. A lazy one made an update cheaper, but it dropped
  frames in a scroll and gave the page a wrong height: a project is one card,
  so a whole project is built in one frame.

## Code map

- `internal/task/status.go` (`StatusReplies`), `internal/service/status.go`
  (`statusReply`), `internal/display/plain.go` (`PlainLine`), `internal/rc/rc.go`
  (`shape`, `noReplyLines`).
- the phone app's HomeModel.swift (`HomeFold`, `rowLine`, `HomeSearch`),
  `SeenReplies.swift`, `AppStore.swift` (`home`, `homeHidden`, `stopTurn`),
  `SessionsView.swift` (`AgentRow`, `AgentMenu`, `FoldedGroup`, `SearchPage`),
  `Format.swift` (`shortName`), `HomeLinesProbe.swift` (three Macs, long names).
