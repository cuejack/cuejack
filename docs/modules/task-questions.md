# Task ledger: executor questions

## Purpose

The ledger's executor questions: one row per host question, the wait it
makes, the answer, its relay and the notices. Part of the task module; its
purpose, other rules and code map are in task.md.

## Rules

- task.R65: Questions keep the request verbatim (host.R23), one row per
  host question (`ques_` ids; the ledger's last step, renumbered at merge).
  A question from before the session's first turn belongs to the
  session's first attempt. A refused question (host.R24) is kept with its
  refusal, state `refused`, and never waits; a mode other than form or url
  is kept only in the refusal, so a refusal never stops the import.
  Tests: `TestQuestionEndsAreNoticed`, `TestRefusedUnknownModeImports`.
- task.R66: A working task whose current attempt has an undecided approval
  is `input-required(approval)`; else one with an unanswered pending
  question is `input-required(question)`; else it is `working` again.
  Approval first: both ids stay in the task list (service.R35). Test:
  `TestWaitPrecedence`.
- task.R67: An answer is accept (with content), decline, or an escalation;
  it is immutable. A repeat is the same action, caller and reason (or none given) and the
  same whole answer by its salted digest (`redact.Digest`, secret values
  included), so a changed secret conflicts also after the value is cleared; a
  ledger reader can test guesses against the digest.
  An agent answers only its own tasks' questions, not after escalation, and
  never accepts a URL question (`ErrOwnerOnlyURL`); the owner answers any
  (from a device, only a form: rc.R8). No one answers a question of a
  closing or closed session (`ErrSessionClosed`, checked in the write
  transaction); an exact repeat of a recorded answer still returns it. A
  task's cancel answers `cancel` (by `cancel`) every waiting question of the
  task, and at once one that comes later; the daemon relays it like an
  answer. Content keeps secret values as `[secret]`; the values wait in the
  question's own `secret` column, read only by `Controls`, and cleared when
  the host holds the answer (`MarkAnswerRelayed`), when it never will (`ClearAnswerSecret`), or when
  the question leaves pending. Every ledger connection runs with
  `secure_delete` on. Clearing is logical, not erasure: a value may stay in
  the WAL until a checkpoint, and relay keeps its durable record until the
  host holds the answer. Tests: `TestQuestionRoundTrip`,
  `TestSecretScrubbedAfterRelay`, `TestURLQuestionAcceptIsOwnerOnly`,
  `TestChangedSecretAnswerConflicts`,
  `TestTaskCancelAnswersItsQuestions`,
  `TestSecureDeleteOnEveryConnection`,
  `TestNumericSecretAnswerConflicts`, `TestAnswerRepeatAfterClose`.
- task.R68: Notices of kind `question` (the question's id, its summary of
  task.R145, else its message) go to the task's route when a question is held, when it is
  refused (the detail says why and that the executor got a protocol error),
  and when it ends without an answer (withdrawn, completed or lost); the
  detail says by whom and after how long ("The executor's adapter withdrew
  this question after 0 ms…"). `relayed` is only the host's acknowledgement
  (`MarkAnswerRelayed`, or its `question_answered` record imported), never
  inferred from a recorded answer. A recorded answer whose question the host
  withdraws or loses before an answer record was not delivered: the notice
  says "Your answer was not delivered…", and a withdrawal also says after
  how long. A URL question's notice says that it asks the owner to open a
  link. Every end (answered, withdrawn, completed, lost, canceled)
  supersedes the question's notices and recomputes the task's wait. Tests:
  `TestQuestionEndsAreNoticed`, `TestCompletedPendingQuestionSettles`,
  `TestUnrelayedAnswerLossIsNoticed`, `TestRelayedOnlyFromTheHostsAnswer`,
  `TestAnswerRecordedBeforeRelayAcrossRestart`,
  `TestWithdrawalNoticeSaysHowLong`.
- task.R69: The final close of a session (`MarkClosed`, or a closed record
  imported) settles, in the same transaction, every question of the
  session still pending, answered and not relayed too: `lost` by `close`,
  its secret values cleared, its notices superseded, and a notice that
  says only what the evidence shows: "The executor's session closed before
  an answer…"; for an answer the host acknowledged (relayed), "…after its
  host acknowledged your answer; its delivery to the executor is not
  confirmed"; for one it did not (or whose acknowledgement was lost),
  "…before its host acknowledged your answer; whether the executor got it
  is not known." A pending question also keeps its session wanted
  (`SessionWanted`), so a host that died while its task was complete is
  restarted and its loss imported (the secret goes with it); only a
  pending attempt starts a turn. The state `closed` means the host
  journaled `closed`; it can come before the host's stop ended
  (accepted, host.R43): retirement (`retireHost`), workspace `cleanup`
  and the delete-only host wait for the host lock, and a close that
  journaled `closed` answers no question.
  Tests: `TestSessionCloseSettlesQuestions`,
  `TestClosedSessionQuestionEndToEnd`,
  `TestCloseNoticeSaysWhatTheEvidenceShows`,
  `TestSessionWantedWhileAQuestionWaits`,
  `TestQuestionOfACompletedTaskRecoversItsHost`,
  `TestFollowUpSkipsOwnerWaits`.
- task.R169: The waiting lists (`Questions` and `Approvals` without `all`)
  select by state, oldest first, never by recency or by history: a
  question or approval that still waits is listed however many later ones
  ended and however long the task's activity grew. Only more than a page
  (100) of waiting ones is cut, and the read says so (`more`; the status
  says it in `notCovered`). The status, the menu bar, the phone and the
  MCP reads take their cards from these lists, not from history.
  Test: `TestOldPendingRequestsOutliveLaterOnes`.

## Code map

`internal/task/questions.go`: rows, answers, waits, notices and the relay
reads. Its tables are in the baseline (`baseline.go`); import calls in
from `sessions.go`.
