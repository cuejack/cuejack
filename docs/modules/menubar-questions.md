# Menu bar: a form question's card

## Purpose

The owner answers an executor's form question in the popover (decision
"2026-12-22 — The menu bar answers a form question"). The needs selection, its
count and the icon are menubar.md's, the daemon's side service-questions.md's.
A question
of a paired Mac has no card: its row says where to act (menubar.R43).

## Rules

- menubar.R237: Go holds the life of each form question, one state by its id
  (`Model.questions`): `loading` (its form is not read), `unread` (its form,
  or whether it still waits, could not be read), `open`, `sending`,
  `unconfirmed` (no reply says whether the answer was recorded; the same one
  again returns the recorded one, task.R67), `sent`, `ended` (with words:
  answered or declined on DEVICE, on this Mac or by its caller, withdrawn,
  canceled, its session closed). A question that needs the owner is there by
  itself; one its caller decides when the owner opens it, and it is no need,
  count or icon. Its form (the controls of the read, acp.R19) is read once.
  `sent` takes no other answer and stays until a fresh list no longer has the
  question, so an old list or a failed poll never opens it again. A question
  that left the list is read: one that still waits is open, one that cannot be
  read is `unread`, never ended. Every read of a question asks whether it
  waits, the first too, and wins over an older list: an answered or ended
  question leaves the list before the needs, rows and count are shaped from
  it. An answer that a closed window drops leaves the question open. The
  newest 32 ends are kept; a question that waits is never dropped. An answer
  is `sent` only when the reply's record is its own (its reason, no device);
  another's record ends the question with its words. The mode says what a
  question is, not a URL. A form over 64 KiB, one that does not fit when all
  cards as encoded take 512 KiB, or one that controls cannot show, has the
  commands that answer it (`AnswerCommands`). `question-open` opens a card and
  leaves the task page, or closes the card, as one action; `question-answer`
  (inputs by position) and `question-decline` go through service `Answer` as
  the owner with one fixed reason and no further question. No state, model or log
  carries what the owner typed; an ended card has the answer recorded elsewhere
  in words (`answered`, acp.R19), where a secret is `[secret]`. A row's button, its gold and the card name one question:
  the task's first that needs the owner, else its first. A link's Answer on a
  row goes to the link's card. Tests: `TestQuestionLifeInAnyOrder`,
  `TestQuestionFormsAreReadOnce`, `TestQuestionModeDecides`,
  `TestOpenedCallerQuestion`, `TestRowsAgreeWithTheQuestionsCards`,
  `TestEndedQuestionWords`, `TestEndedQuestionsAreBounded`,
  `TestFormAnswerOutcomes`, `TestSameAnswerFromElsewhereIsNotSent`,
  `TestClosedWindowDropsAnAnswer`, `TestDetailWinsOverAnOlderList`,
  `TestWaitingQuestionsAreNeverDropped`, `TestQuestionActionsAreChecked`,
  `TestShownAnswerCommandsWork`.
- menubar.R238: The card. It draws Go's controls and knows nothing of the
  schema. The form's labels and choices show as given, never in capitals. A
  pick never sends: Send does, and it is off until every required control and
  at least one has a value ("Still needed: NAME" once the owner began); a form
  without fields can be sent. Nothing is chosen for the owner but a default
  that shows; what the owner did not touch goes out as untouched. One choice is radio
  buttons, with Clear when it is optional, several are checkboxes, more than
  six scroll in a box that shows half a row; free text is one box that grows
  to seven lines; a number box names its limits; a date is typed as
  YYYY-MM-DD, because the system's date control does not tell a half-typed
  date from none. `*` marks a required field beside others. A refusal stands
  under its control, or above the buttons, and keeps every value. A field
  named like a secret (acp.R18) has one warning line and can be sent. One
  question is open, the last the owner opened, else the first; the others fold
  to two lines, with "Draft" when the owner wrote in them, and the first card
  keeps the view's one brand button. A card higher than the view keeps its
  buttons at the view's foot, with a soft edge above them. The pressed button
  shows the spinner on its label and keeps its width; "Sent" (or "Declined")
  shows for a second at least. A caller's card has Close. A question that
  ended leaves; it stays as a grey card with the reason, the owner's text,
  Copy and Done only when the owner wrote text, or sent an answer that did not
  land. A decline takes no reason: no harness passes one on. Tests:
  `questions-render.cjs` (make menubar-shots),
  `TestWebOfflineRefusesDaemonActions`.
- menubar.R239: What the owner did is kept by question, by the control's
  position and with the controls, in the page's memory and nowhere else: over
  a refresh, another tab and the popover's closing, until its question is
  answered, or closed by the owner; quitting the menu bar loses it. The value
  of a secret control leaves the draft and the document when the popover
  closes, when its answer is recorded and when its question ends, on every
  tab. From Send until its result the form is frozen, so it shows what was
  sent; a refused, lost or dropped send gives it back as it was. A refresh
  keeps the control in use: its focus, selection, scroll and place on the
  screen; while an input method composes, the refresh waits for the
  composition's end. The control in use, its ring and its refusal are whole
  and clear of the buttons at the foot: on Tab and Shift-Tab, when a box
  grows, when a refusal takes the focus and after a refresh, unless the owner
  scrolled since; in a list, or a field higher than the view, the choice in
  use is. What came of an answer as a whole ("Not confirmed", a refusal
  without a field) comes into view, and its button takes the focus. Return
  sends, Shift-Return and Option-Return write a line, and the Return that ends
  a composition does neither. Arrows move in the choices, Escape closes the
  popover (AppKit). Each opening puts the focus in the first empty control
  when the first card is an open question. The question, the label, what it
  takes and the refusal are tied to their control for VoiceOver, and a folded
  card's button is "Answer NAME". Tests: `questions-render.cjs`; in the real
  popover, by hand: `question_proof_darwin_test.go` (its comment says how and
  when).

## Code map

- `internal/menubar/questions.go`: the questions' states, forms and answers.
- `internal/menubar/web/index.html`: `answers`, `syncAnswers`,
  `questionCards`, `questionCard`, `questionField`, `showOutcome`.
- `internal/menubar/bridge.go`: the three actions' checks.
