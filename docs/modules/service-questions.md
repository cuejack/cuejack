# Service: executor questions

## Purpose

Client operations on executor questions: list, read, answer, with the role
checks and the form check. Part of the service module; its purpose, other
rules and code map are in service.md.

## Rules

- service.R35: `questions`, `question` and `answer` follow the approvals'
  roles (service.R8): an agent sees and answers its own tasks' questions,
  not after escalation; the owner answers any, and only the owner role
  records `owner`. A task list names a waiting task's first question the
  caller can answer (`questionId`), also beside an `approvalId`. Tests:
  `TestQuestionTools`, `TestQuestionAnswerRelayedAfterDaemonRestart`.
- service.R36: An answer is exactly one of content, decline or escalate; a
  URL question's accept has none. Content is checked against the
  question's form (acp.R11) and refused with `invalid_argument` that names
  the field and what it accepts, in words and typed (`field`: its position,
  its name and its problem); the body always fits `MaxErrorBody`
  (`Error.Fitted`): the words are cut, never the position. The owner's single
  read also has the form's `controls` (acp.R19), null when it cannot be shown
  by them, and `answered`, the recorded answer in words (also in the reply to
  an answer); an answer can give `inputs` by their positions in the place of
  content; the menu bar and the phone (`question.read`, `question.answer`)
  need nothing of the schema. A reply that would pass the channel's bound has
  no controls (rc `fitQuestion`). Secret values are split off before the
  ledger (task.R67), so no view, event or error carries them. An agent's
  accept of a URL question is `permission_denied` ("only the owner can
  accept a URL question…"); any answer from an owner's device to one is
  `permission_denied` (rc.R8). An answer to a question of a closed session is
  `conflict` ("the executor's session is closed…"). A single read carries
  the form field by field with a hint, and the scope the executor
  gave it (`session <id>` or `request <id>`); lists carry no request. A
  task list names the first answerable question of every input-required
  task, a no-report task's too (a form of its ended turn waits). Tests:
  `TestQuestionTools`, `TestQuestionAnswerRelayedAfterDaemonRestart`,
  `TestClosedSessionQuestionEndToEnd`, `TestTaskCancelReachesAnEndedTurnsQuestion`,
  `TestNumericSecretThroughTheService` (the typed field too),
  `TestErrorFitsItsBody`, `TestAnswerFromPage` (by position),
  `TestQuestionReplyFits`.

- service.R131: A reply or a view shows a pending question whose answer is
  recorded and not yet acknowledged by the host as `delivering`
  (`Question.Shown`): the MCP `respond` result and the CLI's question lines.
  The stored state and the full read's `state` stay as the ledger has them
  (task.R68). Tests: `TestQuestionShownState`, `TestQuestionTools`.
- service.R146: An answer to a question that ended with no answer
  recorded is `conflict` that says how it ended: "the question ended
  without an answer (the executor withdrew it | the executor completed it
  | its executor's session or host ended | its turn was canceled); it
  cannot be answered". It is checked only after the ledger refuses the
  answer, on the question read then: the ledger first returns an exact
  repeat of a recorded answer or escalation, also after a withdrawal,
  while a new answer or a different escalation gets this conflict. Tests: `TestAnswerToAnEndedQuestionSaysHow`,
  `PendingIdentity.answerToAWithdrawnQuestionIsRefused`.

## Code map

`internal/service/questions.go`; wire types in `wire.go`.
