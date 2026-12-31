# Remote Control: Cuejack's cards in a conversation

## Purpose

How the phone shows Cuejack's own items in a conversation: what the agent
delegated and said to other agents, and what Cuejack gave it back (decision
"2026-12-24 — Cuejack's cards in the phone's conversation"). Part of the rc
module; the other items are in
rc-conversation.md, the card itself in rc-cards.md and menubar-card.md.

## Rules

- rc.R70: Cuejack's calls. A tool item that the session's plugin marks as a
  Cuejack call, or an executor's line its harness's hosted plugin finds
  to call the bridge by the adapter's tool name (harness.R20), has a short line that
  the daemon builds from the tool, its input and the ledger, in place of its summary,
  so no input JSON is sent ("Delegated login-form · Claude", "Queued <name>" for start
  workspaceIdle, "Read task <name>", "Accepted 2 tasks", "Sent to <name>"); a
  provider is its key with the first letter upper-cased. A task is named as the
  roster names it, else by its short id. An agent (`to` of send and delegate,
  `agent` of agents) is named by that call's own result (harness.R20), never by a
  later call: send's `toName`, else the recipient name of its `messageId` (one read
  by id), else the agent read's `name`, plus " · <machine>" for another machine's
  session. Without a name there (no result, cut, failed), a handle of this machine
  (delegate's `assignee`, or `to`) is its roster name, as a handle is a stable
  identity; a bare name or anything else stays as written. A name is at most 48
  bytes, the line 160. A tool without its own line, or a call whose input is not read
  (an executor's lines keep none), gives the line without the input's names, or
  "Cuejack: <tool>". `conversation.item` still opens the input. `delegate`, `send`,
  and `ask` are rows of their own: the line is `event`, and
  `call` has what was given, typed, when the input was read: `do` (the tool), `name`,
  `title` and the first 600 bytes of `text`; a delegation also `taskId`, from its
  result, and `card`, its page's (`ownerview.PageOf`: a result stays the
  card while a request of the task still waits), absent when this ledger
  does not have the task. A result that names another machine has neither: its task is
  not looked up here. A send has only its agent's name; to a task, that of who works on it. A call of the tool `message` in a transcript from before 2026-12-29 is read as
  a `send` to its task, and one without a text (settings) as a step. Tests:
  `TestSessionCuejackEvents`, `TestExecutorCuejackEvents`, `TestCuejackEventLines`,
  `TestCuejackEventAgentNames`, `TestCallCard`, `TestOnlyADelegationHereHasATask`.
- rc.R71: Delivered notices. A session's user item that its plugin marks
  as a digest Cuejack delivered (harness.R20: the harness's record of who
  submitted it, never its text) carries `notices`, from the one digest read that the
  Claude Code rows use (`digestItems`, service.R232): each with its kind, the agent's
  name and machine, title, time, `text`, the findings counted by severity, commits,
  the seconds from the task to its report, how its request stands, its `card` and the
  `word` beside it. `text` is the summary as the
  digest gives it (originator.R57), or a message whole (16 KiB) with `cut`, a
  `dropped` one too, which has no title: its task is not what was not delivered. The
  findings are the notice's own, so another machine's report has them too; a report
  in parts has no count. `event` and `text` of the item are one plain sentence
  ("login-form reported · succeeded", "+N more"), and so is each notice's `line`. A
  digest has its newest notices within `DigestViewBytes`, the bound of every digest
  read, and a page is within its own (rc.R15). Both are measured with the cards: the item has its
  card from the start (`service.CardDrawer`); `omitted` counts the others and those that the ledger deleted. A digest the ledger
  cannot give back is "Cuejack delivered notices" without `notices`; a copy the user
  pasted or edited stays the user's. Tests: `TestSessionCuejackEvents`,
  `TestConversationNoticesAreBounded`, `TestSeveritiesAreCounted`,
  `TestConversationBoundsCountTheCards`, `TestTheLeastARowCarries`.
- rc.R454: A notice's card and word are of what the notice says, never of what its
  task did later (`ownerview.Cards`, by the same `cardOf` as every card): Done,
  GO, NOGO, Failed, No report, Canceled; a message has the envelope's card, a face
  that only the phone's sizes have, and a schedule's message has it too, with the schedule's name and
  `Timer`, and the agent's own message that did not get through (`undeliverable`, `dropped`) with the name of the agent it was for and
  `Not delivered` or `Not acknowledged` (messages.R9); its line then says that it may have been read. A notice about a schedule has no card, and its line is its own sentence. An open request says who decides: "Needs you" and
  gold for the owner, "Asks this agent" and `info` for the conversation's agent, else
  neutral. A settled one says its answer or end ("Allowed once by you", "Withdrawn")
  and its card is grey. An outcome, a verdict, an end or a kind that is not known has
  no card. Tests: `TestNoticeCards`, `TestCuejackEventLines`, `TestDigestReadDroppedMessage`, `whatIsAMessage`.
- rc.R455: What arrives (`NoticesRow`). One row, with no frame: the card, the name,
  the word in the state's color, the time, the title, at most two lines of the text and
  one quiet line of facts ("1 P1 · 4 P2 · 38 min"). A tap opens the task; a message
  opens its whole text in place. When the Mac cut a text (`cut`), the row and its spoken
  label say how many bytes are left out, and the hint does not promise the whole (`CutText`). Several notices of one digest are one hand: at most
  five cards and "+N", the count ("3 reports", "5 notices") and the tally, the worst
  first ("1 NOGO · 1 GO · 1 done"), where only a bad result and an owner's need have a
  color. A tap opens them in place, in the same order. Gold, and the Review, Answer or
  Resolve pill, are only for a request that the Mac's current view names as the
  owner's need (`needs`), whatever the item says; the tap then opens that request, and
  the choices follow rc.R377. A notice without a card, or with a state that this build
  does not know, is its plain sentence. Each row is one sentence to VoiceOver. At the
  accessibility sizes the first line is a column, so that no state or time is cut. The
  rows read no environment object. Tests: `ConversationCardsTests.aRequestSaysOnlyWhatTheViewSays`,
  `ConversationCardsTests.anUnknownStateIsThePlainSentence`,
  `ConversationCardsTests.theTallySaysTheWorstFirst`,
  `ConversationCardsTests.aDigestSaysWhatItHolds`, `ConversationCardsTests.factsAreOneLine`, `ConversationCardsTests.aCutTextSaysSo`;
  `ChatTests.testAnOpenedMessageSaysWhatIsCut`,
  `ChatTests.testCuejacksRowsShowWithoutARouter`,
  `ChatTests.testAHandOpensInPlaceAndADelegatedCardFollowsItsTask`.
- rc.R456: What goes out (`CallRow`) is quieter: grey names, one line of text.
  "Delegated to NAME" with its title and its task's card; a tap opens the task's
  report page, which leads to the agent's conversation with the brief (rc.R425). "Message to NAME" with the start of its text has
  the envelope's card of a message that arrives (rc.R454), by the call's typed kind (`do`: `send`) and
  never its text, when the call completed without an error; its words say the direction. It opens its input and output with a tap, as does a call that is known by its line alone. That
  one, a delegation without a task, a message whose call has not ended and a failed call have a small arrow in the card's place; a failed
  call says Failed. Delegations that follow each other are one hand ("Delegated 3
  tasks"), but one that failed or has no task yet stands alone. An open
  hand's members are rows of the thread after its head, each with its item's id; the head's
  id is its last member's, and it is open while one of them was opened (`OpenSteps`). So
  an older page that brings a member, and a newer item, move nothing that is read. A row of one line has a finger's
  44 pt and only its text's height among the rows, as have the steps' line and the
  harness's notice (`takesOneLine`). Every other call of
  Cuejack is a step (rc.R72): `tool.step.kind` is `accept`, `task`, `claim`, `cancel`,
  `respond`, `escalate` (`on` what each did), `notices`, `quiet` (rc.R481) or `cuejack`, and the folded line
  says "Accepted 2 tasks, read 1 task". What was done comes from the call's own result,
  item by item, and `failed` counts the items that failed; the line is then "Accepted 1
  of 2 tasks". An escalation is "Gave 1 request to you", never an answer; a cancel is
  "asked to cancel". A result that is missing, cut, does not decode or names no outcome makes the call
  `cuejack` ("Used Cuejack", "Cuejack: accept"). Only `task` counts by its input: a read
  that ended without an error read that task. Tests: `TestSessionCuejackEvents`,
  `TestCuejackStepsCountTheResult`, `ConversationCardsTests.anOpenHandIsRows`,
  `ReadingTests.testALongHandKeepsWhatIsRead`,
  `ConversationCardsTests.delegationsInARowAreOneHand`, `CardStandingTests.aSentMessageHasTheEnvelope`,
  `ChatTests.testAFailedDelegationOpensItsCall`,
  `ConversationCardsTests.housekeepingJoinsTheSteps`.
- rc.R457: A card's word is a pure function of two values: the item as the Mac sent
  it, and the Mac's current view (rc.R15's status view; none while it is stale). It
  has no memory, read or clock. A delegation: a card that was over in the item (a result, canceled,
  ended) stays; else the card that the view has for the task (`StatusView.value(task:)`,
  Home's own look-up); else no word and the neutral back, "Delegated to Alya". So when a
  finished task leaves the view, its word goes too: the report has its own row in the
  same conversation, the task's page is one tap away, and the next load of the page has
  the result in the item. A request that waited when it was sent: the owner's need while
  the view's `needs` names it, gold with its button in a cut view too; its waiting word while the view has the request
  otherwise; else, in grey, only what is sure: "Asked for an approval", "Asked a
  question", "Asked for a decision". The view often comes after the notice (18 of 24
  measured, up to 0.2 s), so that it does not have a request does not say that it ended. Tests: `CardStandingTests.aDelegationSaysWhatTheItemOrTheViewSays`,
  `ConversationCardsTests.aRequestSaysOnlyWhatTheViewSays`, `TestCallCard`,
  `TestSessionCuejackEvents`.

## Code map

- `internal/service/conversation_events.go`: which call is a step or a row, and the lines.
- `internal/service/conversation_cards.go`: the typed notices and calls, and their bounds.
- `internal/ownerview/conversation.go`: their cards and words.
- the phone app's ConversationCards.swift: the types, the
  tally, and what is gold.
- the phone app's Swarms.swift (AppModel): a delegation's card by the view.
- the phone app's CuejackRows.swift: the rows; `CardsProbe.swift`: synthetic ones.
