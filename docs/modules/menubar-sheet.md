# Menu bar: the question sheet

## Purpose

A question to the owner is a sheet inside the popover (decision "2026-12-23 —
Quiet lists, Hide with Undo, and questions inside the popover"). There is no
native alert. What an action checks before its question, and does after yes, is
in the
action's own rule. Part of the menu bar module (menubar.md).

## Rules

- menubar.R253: One way to a question. The controller asks with a `Sheet`
  through `ask`, and nothing else asks: title (the question), sentence (the
  consequence), the button's word (the act), a class and details. The words
  come from what the controller read for this question, never from the page.
  Names in them are quoted, on one line and cut to 80 characters; title,
  sentence and button have bounds (200, 480 and 32 characters), a cut ends
  in "…", and control and format characters are shown escaped everywhere. The
  page draws them with textContent. Tests: `TestOneWayToAQuestion` (an old
  alert or a second path fails it), `TestEveryQuestion`,
  `TestQuestionHidesNothing`.
- menubar.R254: One answer. `UIQueue.Ask` gives the question a random id for
  one use, shows it on the event thread while the popover is open, and waits
  on the worker; the event thread never waits. The page answers with
  `sheet-answer` (that id, yes or no), which goes past the busy worker, from
  the main frame only. Another id, an old id and a second answer do nothing.
  Cancel is the answer when the popover is not open or closes, when the
  program ends, and when the question's page does: a new page (`ready`, which
  the event thread answers with the current model, and which takes the sheet
  away), a page whose process
  ended (it loads again), and a page that did not show the question. The
  controller refuses `sheet-answer` and `ready`. A yes does not freeze the
  facts: the write names what the question was about, a task by its attempt
  and generation, settings by their revision, every other thing by its id,
  and the daemon refuses it by its own rule. What an id names can change
  under the question, and a daemon that restarted takes the yes for the same
  id. Tests: `TestQuestionTakesOneAnswer`,
  `TestOldIDDoesNotAnswerTheNextQuestion`, `TestSheetAnswerIsNotAnAction`,
  `TestFactsThatChangeUnderTheQuestion`, `TestQuestionInThePopover`,
  `TestQuestionThePageDoesNotShow`.
- menubar.R255: What asks, and how. At once, without a question: nested delegation (a line under each switch says what it does), Hide
  (menubar.R263),
  service start and restart, Reject once, Decline a link. Short, with the
  brand button: Accept a swarm's report, Open to agents outside this
  Mac. Short, with the danger button, for what does not come back: stop a task
  or a swarm, revoke a device or an agent (with the minute it came, and the
  end of its id when another one's name reads the same), close or leave a
  table, remove a worktree (all uncommitted files that are there then, not
  only the ones counted), delete activity, close finished workspaces (with
  their names, menubar.R261). With details, for what must be
  read first: approve, open a link, resolve, confirm a relay key, connect an
  agent, join a table, install the service. An approval's act is Cuejack's
  word for the option's ACP kind ("Allow once", "Always allow", "Never
  allow", else "Choose"), never the name that the agent's app gave it. That name,
  which alone says how long the choice counts, is the first row of what the
  app says, with its id when two names look alike, and never stands in a
  sentence of Cuejack's. An option
  that is not "once", a lasting refusal too, has no brand button. Tests: `TestEveryQuestion` (each one's class and words),
  `TestRevokeTellsEqualNamesApart`.
- menubar.R256: An approval is shown, not judged (`callFacts`). First what the
  app says of the call, marked as its words: ACP's title, kind, tool name and
  texts. Then the input as it was sent: every member in its order under its
  own name, a repeated one too, a text as a text and any other value as JSON,
  named so. Then the changes of its diffs (file, removed, added) and its
  places, also when the input says the same. No name is translated and no part
  is left out for another. A name or a value of one line that begins or ends
  with white space is in its JSON spelling. Two things look alike by decision:
  tabs and spaces, and a final line break inside a longer text; the full record
  has the exact text. When the call has anything else (an unknown member,
  another shape, a part cut short, a character that is shown escaped), the
  full record is open and named "More in the full record"; else it is folded.
  An edit with neither input nor diff says that the app did not send the
  changes, when all of the call was read. Nothing is cut: a record over 64 KiB is refused with the CLI's
  command instead. Details scroll in their own box, and while a part is below
  it a line says "Scroll to read the rest". The buttons stay in view at every
  size. Tests: `TestDifferentCallsGiveDifferentSheets`,
  `TestRecordOpensForWhatIsNotShown`, `TestCallPartsAreReadByThemselves`,
  `TestMembersOfAnyBytes`, `TestOptionsThatLookAlike`, `TestEveryQuestion`,
  `TestQuestionHidesNothing`, `sheet-render.cjs` (make menubar-shots).
- menubar.R257: A yes counts only after the owner could see the question. The
  act's button works 500 ms after the last of three: the end of the sheet's
  entrance, the paint in a page that shows (hidden and back begins again), and
  the start of a press that came too early, by pointer, key or accessibility.
  It is dim until then, and a press counts only when it began after; hiding the
  page drops one in progress. The entrance runs
  once and ends after a second at the latest. 500 ms is Firefox's time for
  permission prompts and the usual time of a double click. Cancel and Escape
  never wait. The page behind is inert. The sheet takes the focus: the details
  when there are any, else Cancel on a danger sheet, else the act; a click
  beside it leaves it there. Return presses the focused button, Escape leaves
  the popover open, Tab stays inside. After Cancel the control for the same act
  on the same object has the focus again, else the tab. Tests:
  `sheet-render.cjs` (499 and 500 ms on its own clock); in the real popover, by
  hand: `question_proof_darwin_test.go` (its comment says how and when).

## Code map

- `internal/menubar/sheet.go`: `Sheet`, `ask` and the words of each question.
- `internal/menubar/approval.go`: an approval's parts and its words.
- `internal/menubar/worker.go`: `UIQueue.Ask`, `Answer`, `Closed`.
- `internal/menubar/bridge.go`: `sheet-answer`, `AskScript`.
- `internal/menubar/web/index.html`: `cuejackAsk` and the sheet's style.
- `internal/menubar/appkit/run_darwin.go`: `Show`, `newPage`, the answer's way
  in, and Cancel at a close.
