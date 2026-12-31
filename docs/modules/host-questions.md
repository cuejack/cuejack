# ACP host: held questions

## Purpose

How the host holds an executor's questions (ACP `elicitation/create`, form
or URL mode): the journal records, the link answer, and what ends a
question. Part of the host module; its purpose, other rules and code map
are in host.md.

## Rules

- host.R23: Each `elicitation/create` is journaled as `question_requested`
  with its params verbatim and held open by its JSON-RPC id. It belongs to
  the turn that runs when it comes, else the session's last turn; its
  `sessionId` or `requestId` stays in the request and the view. It is
  answered only by a link answer (`_cuejack/question/answer`: accept or
  decline, or `cancel` for the cancel of its task, task.R67) or by a cancel
  of its running turn (`cancel`), always after the answer is durable
  (`question_answered`, replay class Never). There is no policy answer: the
  host never accepts, declines, cancels or empties a question on its own,
  on a timer or at a turn's end; a form of an ended turn stays pending and
  answerable like a URL question. A question that comes while its turn is
  cancelling is answered `cancel` at once. `hello` lists pending questions
  as metadata (id, turn, mode, one-line message, body size; at most 1000);
  `_cuejack/question/get` returns one, with its request while pending.
  Tests: `TestQuestionRoundTrip`, `TestCancelWithPendingQuestion`,
  `TestQuestionBesideApproval`, `TestTurnEndNeverAnswersAQuestion`,
  `TestTaskCancelAnswersAnEndedTurnsQuestion`, `TestReplayClassTable`,
  `TestCompletedTaskShowsItsPendingQuestion`.
- host.R24: A question outside the ACP form rules (params that do not
  decode, a mode other than form or url, a form that is not a flat object
  of string, number, integer, boolean and string-list fields, a URL
  question without an http(s) url or elicitationId) or over 1 MiB is
  journaled as `question_refused` with the reason, its message clipped to
  1 KiB, and answered with JSON-RPC invalid params, never held. Unknown
  keywords and formats pass through (acp.R11). Test: `TestQuestionRefused`.
- host.R25: The answer to a link call is fenced by the incarnation and by
  the task and attempt of the question's turn (any, for a question from
  before the first turn); a URL question's accept, a decline and a cancel
  carry no content. A repeat (the same action by the same kind of caller,
  and the same whole answer by its salted digest, `redact.Digest`, secret
  values included) returns it; any other answer to a question that is no
  longer pending conflicts. The digest keeps the value out of the journal;
  someone who can read the journal can still test guesses against it. The form's secret fields (acp.R11) are
  named in `question_requested`; their values reach the adapter and are
  replaced by `[secret]` in `question_answered`, so the journal, the host
  log and the view never hold them. Tests: `TestQuestionRoundTrip`,
  `TestSecretNeverJournaled`, `TestChangedSecretConflicts`.
- host.R26: What ends a question without an answer is journaled:
  - the adapter's `$/cancel_request`: `question_withdrawn` by `adapter`
    with how long it waited, answered with error -32800, which the Claude
    SDK waits for (codex-acp withdraws when Codex's `autoResolutionMs`
    expires, at once when the field is missing);
  - `elicitation/complete`: `question_completed` for its URL question;
  - adapter exit, adapter loss or a host restart: `question_lost`, never
    answered.

  Tests: `TestQuestionWithdrawnByAdapter`,
  `TestTurnEndNeverAnswersAQuestion`, `TestQuestionLostOnHostRestart`,
  `TestCrashAtEachJournalStep`.

## Code map

`internal/host/question.go`: refusal, hold, answer, withdrawal, completion,
loss and the link methods. Records and state are in
`state.go`; the sink, cancel and recovery call in from `host.go`,
`link.go` and `turn.go`; timeline lines are in `timeline.go`.
