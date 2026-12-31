# Remote Control: iOS action and state forms

## Purpose

Forms of actions and states, by the owner's decision "List sections and familiar UI forms". Existing authority, write identities, refusal reasons,
uppercase section labels and Aurora glows are preserved.

## Rules

- rc.R138: Pairing deletes the hypothetical outcome legend. Setup help
  folds; field/scan action and one-use expiry remain. The actual outcome
  uses a check, warning or wifi-slash with its reason. An unanswered pair
  still instructs the owner to check the Mac before making a new code.
  Unsupported camera and denied camera permission have distinct hints.
  Tests: `AppBoundary.pairSheetStart`; simulator pairing state captures.
- rc.R139: Machine detail keeps connection form, name, last good read,
  route picker and Forget. Diagnostics folds the connection record
  (rc.R408), counters, timing, fingerprint
  and full last failure. An unreachable machine keeps its failure reason
  visible. Route info describes route choice; Forget's confirmation
  explicitly distinguishes local deletion from Mac revocation.
  Tests: `AppBoundary`; simulator machine and Settings captures.
- rc.R140: Task/report reads use a header/card spinner, retain the last
  report and offer an explicit Retry icon on read failure. The reason is
  visible after the model's second failed read. A new refresh clears the
  prior error while reading; only the current read applies or clears its
  reading state. Tests: `TaskReportTests`; simulator task/report captures.
- rc.R141: The question sheet's read is keyed to connection identity,
  including attachment after a cached opener. Waiting for attachment
  shows progress. Real read failure shows wifi-slash, reason and Retry.
  Cancellation, replaced connection and dead lifetime discard answers.
  Send/Decline require the question read on the current live connection.
  Tests: simulator cached question opener (before/after) and loaded form.
- rc.R402: The question sheet shows the form's `controls` and sends what the
  owner did as `inputs` by position (acp.R19); it reads no schema and makes
  no value (`QuestionDraft`). Nothing is chosen for the owner: an untouched
  control shows its default or nothing and is left out; a second tap clears a
  choice. Labels show as the form gives them, never in our uppercase style.
  Choices have the prompt card's marks (round for one, square for
  several) and their descriptions; limits are text; a secret is only in a
  protected field; `namedSecret` warns. Send is off only while a required
  control is empty; once an entry began, "Still needed: ..." names those. The
  Mac's refusal shows at its control, and an edit takes it away. Without
  controls: "This question cannot be answered on the phone.", with the
  terminal command on the Mac; Decline stays. Tests: `QuestionDraftTests`,
  `ContractTests` (every kind against the real Go), `QuestionTests`.
- rc.R403: A question opened on the phone is one value in memory
  (`KeptQuestion`): its newest record, the entries with the controls they were
  made with, and what came of the owner's press. Every record (a read of the
  sheet, a read in the background, a write's reply) comes in by `take`. A
  record that waits never replaces one that ended; the first end removes a
  secret at once, and so does closing the sheet. The entries go only when this
  press's own reply gives the record of this device
  (`RecordedChoice.confirmed`): then the sheet shows the answer as recorded
  and closes by itself. An equal answer of another device, or a record read
  after a conflict or a lost reply, keeps them. An end read during a press
  shows when the press settles or is abandoned. A record without controls (a
  reply cut to fit the relay) cannot be answered, but the entries keep their
  words. A question that ended elsewhere leaves one gray card (how it ended,
  the recorded answer, the owner's text, Copy, Done), in the sheet, and in
  Need you once it no longer waits there; an older failure of a press goes
  with the end, and Done removes everything. Only the question's own record
  ends it, not a view without it. While an answer is on its way the controls
  are locked and the spinner is in the pressed action. Tests:
  `KeptQuestionTests` (every order of the events), `KeptQuestions` (held
  calls), `RecordedAnswerTests`.
- rc.R142: Connection consent retains identity, comparison code and two
  explicit scope controls. Scope badges remain visible, all-Macs scope
  stays explicit and risky-mode consequences stay beside the control.
  What it can do folds standing capability help. Connected-agent rows
  keep name, scope and last use, with a chevron to edit and diagnostics
  under disclosure. Read errors have Retry and reason; Revoke still asks.
  Tests: `ConnectionsModel`; simulator consent/scope/grant captures.
- rc.R143: An approval puts its spinner in the pressed action. A
  no-answer outcome shows one unconfirmed warning and Retry of the stored
  same choice; there is no automatic retry. Recorded decisions use a
  check and decision badge, separate Queued/Other device forms, and retain
  the exact saved/not-relayed/decided-elsewhere meaning in accessibility.
  Refusal reasons stay visible. A "More on Mac" chip
  opens a popover that names the choices only the Mac offers by their
  native names ("On the Mac: Always allow.").
  Tests: `AppBoundary`; simulator approval outcome captures.
- rc.R144: Updating prompts show progress with disabled choices. Queue
  question previews use a chevron rather than option-count instructions.
  Real radio/checkbox controls, descriptions and terminal-only reasons
  remain. Tests: `PromptModel`; simulator prompt captures.
- rc.R366: While a prompt's answer is on its way, the control that sent
  it keeps its label behind a spinner and the other controls are dimmed
  and disabled (`PromptOutcome.sending`, which
  names the control and keeps no answer). VoiceOver reads "Sending" and
  the label. The Mac's answer still decides the outcome. Tests:
  `PromptPendingTests.outcomeNamesThePressedControl`; simulator capture
  `prompt-sending`. The approval card of Need you and of an executor's
  conversation has the same form by the same label (`SendingLabel`,
  `Decision.sendingOption`): this replaces the bare spinner of rc.R143.
  Tests: `ApprovalPendingTests.decisionNamesTheOptionOnItsWay`;
  simulator capture `approval-sending`.
- rc.R371: An action that opens something is a row: its title, then the
  system chevron, the whole row the target, 44 pt (`OpenRow`): "Answer", "Show the task", "Report" and "Open
  question". No action is text with a typed "›". Tests: simulator
  captures (2-need-you, 20-task-page).
- rc.R145: Table rows use count badges, host crown, wifi-slash and real
  expiry, with full host identity in detail. Seated-agent state is a
  presence indicator (wifi-slash offline), with words in accessibility.
  Invite/Seat are primary; Close/Leave/Remove live in More and retain
  named confirmations and consequences. Empty/gone tables use short
  icon/title forms and Back to tables for recovery.
  Tests: `TablesModel`; simulator table list/detail/removed captures.
- rc.R146: Create/Join/Invite put progress in the pressed action. Only
  known-unsent writes offer Retry. An unanswered write disables repeat,
  shows Unconfirmed and Check tables first (also for 5xx and unreadable
  success replies, `APIError.mayHaveCommitted`), retaining the may-have-happened
  warning; no automatic write retry. Invitations lead with QR and
  Share/Copy; the selectable code folds under Show code, with actual
  expiry and one-use/reusable badges. Join retains the host fingerprint.
  Standing duration/privacy help folds; actionable empty-seat reasons
  remain. New forms use 4px spacing, consistent context icons and no
  label/button periods. Tests: `TablesModel.failures`; simulator table
  form, recovery, invitation and seat captures.

- rc.R147: Within each list, non-stopped rows keep their order. Folded rows follow them in one disclosure,
  `N stopped` and those not heard from in a day (rc.R417; a project's
  finished branches first, rc.R445), with a chevron. It starts closed. Empty groups have no
  disclosure. The section and workspace layout does not change.
  Tests: `workspace-tree.test.cjs`, `render.cjs` (menu bar);
  `Aurora.stoppedList`, temporary iOS simulator captures (iOS).
- rc.R148: Opening the stopped disclosure shows the existing dimmed
  rows, state word, readable history and Hide. A resumed row returns
  to the non-stopped list. Disclosure state belongs to the client and
  survives its status updates; no server state or ordering changes.
  A stopped parent must not hide a live executor in its fold.
  Tests: `workspace-tree.test.cjs`, `render.cjs` (menu bar);
  `Aurora.stoppedList`, temporary iOS simulator captures (iOS).
- rc.R149: An unnamed session shows its nickname, as the Mac's view gives
  it (menubar.R95).
  A real name keeps its current label. Raw handles remain available in
  session details, never as the unnamed session's list title.
  Tests: `render.cjs` (menu bar); `Aurora.unnamedSessions` (iOS).

- rc.R154: The Home list (rc.R183) has uppercase Workspaces, Lobby, Connected
  agents and Tables in that order. The machine picker filters Workspaces
  and Lobby; another machine's rows have small name tags. Shared daemon
  placement controls membership. The title is in the bar, with the search field
  under it (rc.R446). The picker's button is compact, so the title stays centered: the shown machines' connection marks (rc.R482) and a chevron,
  no name; with a filter set, that machine's mark only in a neutral
  capsule with a `border` edge. VoiceOver reads "Machines, ", the machine or All machines, then the
  shown Macs that are away ("mini not connected") or of another build ("mini on another version").
  Tests: `ListSectionsTests`, `filterLabelNamesTheMachine`; simulator captures.
- rc.R482: A mark on the picker's button is 6 pt in every state, so the button keeps its width, and grows with the
  chevron. Connected is a filled `live` dot; reading or reconnecting the same dot at half strength; not reachable or
  not paired a hollow `text3` ring; another build, which needs the owner, a filled `caution` triangle. The form tells
  them apart, not the color alone, and each is at least 3:1 on the button's glass in every theme. The open menu has a
  filled circle for a reachable machine and wifi.slash for any other; a machine's own line keeps the forms of rc.R159. Tests: `connectionMarks`.
- rc.R155: Lobby is flat and sorted by newest activity across selected
  machines. Stopped rows fold last in each workspace group and Lobby,
  without hiding live children. Uncertain observations use a small warning
  (a session's only with something waiting, rc.R417) whose disclosure opens the reason; inert loads offer no action. Tests: `ListSectionsTests`; simulator captures.
- rc.R372: A Lobby with no session draws nothing, heading included, as
  Connected agents does. The rows are those of
  the snapshots held, so a machine not read yet adds none and claims
  nothing. Tests: simulator captures (1-sessions has no Lobby,
  22-connected-agents has one); source review.
- rc.R156: Replaced by rc.R183 (2026-11-03): rows carry no plan; the task
  page shows it, collapsed (rc.R184).
- rc.R157: Replaced by rc.R183: a row's line is its owner request, wait or
  current activity; no plan hint.
- rc.R158: One warning/count/chevron footnote after Tables opens every
  not-checked reason and command, with machine attribution. List rows have
  no diagnostic prose. Test: simulator footnote captures.
- rc.R159: Machine reads use a spinner (on the picker's button: rc.R482). Unreachable uses wifi.slash and
  "Updated HH:MM", the last successful read's clock time, in the menu
  bar's words (menubar.R134). When each shows in a gap of reads is rc.R192. Cached rows are neutral, without live Aurora glows
  or moving colored planets. Fresh reads show a
  small indicator without Connected text. Test: simulator connection captures.
- rc.R160: Need you has one banner on Home: the hand,
  "Needs you · ACTOR · what it asks" (the first need), the gold count and a
  chevron, in a gold edge; and the
  tab's gold badge (rc.R386). Connected agents use task title and age or last use time. Manage
  holds the hidden count; its screen explains reappearance in a disclosure.
  Undo remains. Test: simulator list captures.
- rc.R161: Real empty lists use a symbol and short title with Add a machine.
  A pending or failed read never pretends to be empty. "No sessions" shows once,
  when a current and complete read of each Mac that Home shows has no session
  (`HomeFold.empty`; a gap, no read or a cut view says nothing): a Mac
  without one beside others has no line. Existing Aurora glows,
  Reduce Motion and view-only task navigation remain.
  Tests: `ListSectionsTests`, `noEmptySentenceWhileAReadIsPending`,
  `HomeTests.noSessionsIsSaidOnceForAllShownMacs`;
  simulator captures.

## Code map

- the phone app's SettingsView.swift, `QRScanner.swift`: pairing and machine.
- the phone app's QuestionSheet.swift: connection-triggered question read.
- the phone app's KeptQuestion.swift,
  `QuestionDraft.swift`: a kept question, its entries by position;
  `QuestionProbe.swift` (Debug): the sheet on a synthetic Mac.
- the phone app's TaskScreen.swift, `TaskReport.swift`: task read state.
- the phone app's NeedYouView.swift, `AppStore.swift`: decision forms.
- the phone app's ConnectionsView.swift, `PromptCard.swift`,
  `Tables.swift`, `TablesView.swift`: scope, prompt and table forms.
