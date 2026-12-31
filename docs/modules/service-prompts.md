# Service: session prompts

## Purpose

The daemon's open prompts of attached sessions (harness-prompts.md): kept
in memory per session, shown in the status view and the conversation page,
answered by the owner from a paired device. No ledger table: a prompt
belongs to a live process, and when the daemon or the plugin's side goes
away the terminal dialog simply stays. Part of the service module; its
purpose, other rules and code map are in service.md.

## Rules

- service.R67: On the agent socket a hook opens a prompt
  (`POST /v1/prompts`), waits on it (`POST /v1/prompts/wait?wait=`, at
  most 25 s) and closes it with what it did (`POST /v1/prompts/close`,
  `outcome` `emitted`, `settled` or `released`, the default; `emitted`
  needs a handed choice). Only a session of a
  `PromptHook` plugin that is on the roster as an active session may open
  one; the prompt is bounded and cleaned (an id of 1 to 128 printable
  bytes, at most 16 options and 8 questions of 16 labels; labels are the
  answer the harness gets back, so text that cleaning would change is
  refused, never cut); an open id again is a conflict; at most 16 prompts
  per session and 256 in all. A hook's prompt leaves the book 15 s after
  its last wait ended with no wait in flight, so a hook that was killed
  holds nothing. A wait on a prompt that is gone is `not_found`. Tests:
  `TestOpenPromptNeedsARegisteredHookSession`, `TestSettledAndTerminalPrompts`,
  `TestPromptLeaseAndUntakenAnswer`.
- service.R68: A session with an open prompt waits on its user: its status
  node is `waiting-on-user` (the menu bar and the app's Need you), with
  the prompt's title as `why` when its observation said otherwise, and
  carries `prompts`, oldest first; `attention.prompts` counts them. The
  conversation page carries the same `prompts`, and a change in them moves
  the live cursor's digest, so the conversation stream sends an event.
  The status mark includes the book's revision. Both views carry
  `promptsRevision`, the book's revision when their prompts were read:
  within one daemon start the higher one is the newer observation, so a
  client never lets a slow read outrank a newer one. For a `Prompter` plugin
  the status build starts the watch of each session it observed waiting
  (harness.R24), in the background, bounded by 30 minutes. The build does
  not wait for it, so the read that starts a watch shows the session
  waiting with no prompt yet; the watch's prompts reach the next read
  (about 0.1 s later in the Codex end-to-end probe), and they change the
  status mark and the conversation digest, so pushed views carry them
  (accepted: a wait would need a "replay done" signal the contract does
  not have). Tests: `TestAnswerReachesTheHook`,
  `TestPrompterWatchAndAnswer`, `TestWatchKeepsNoRecordOfItsOwn`.
- service.R69: `AnswerPrompt` is owner only. An empty `promptId` is
  `invalid_argument`. The handle must be a session the user started. A
  prompt that is gone answers `settled` only when it ended on evidence in
  the last 10 minutes (the age is checked where the evidence is read) (the hook's `emitted` or `settled`, a Prompter's
  resolved report or answer); otherwise (released, its lease ended, never
  open) it is `not_found` ("The prompt is no longer open."), which claims
  nobody answered it. A prompt with no choices is
  `permission_denied`, a choice it does not offer (harness.R22)
  `invalid_argument`, a second answer while one is given or after one was
  handed `conflict`. A hook's prompt is a completion protocol: a wait
  that takes the choice only hands it (a later wait gets it again, so a
  lost wait answer is not lost), and the prompt stays until the hook's
  close. The outcome, within 10 s of the answer, is `answered` after the
  hook's `emitted`, `settled` after its `settled`, and `unknown` ("Sent;
  the terminal did not confirm") when it took the choice and released it
  or did not say (its answer lost, it ended; the prompt then leaves by
  its lease). An `emitted` of a hook prompt that was ever open together
  with another hook prompt of the session is also `unknown`: the mark is
  set on both when they meet and never cleared (a released or expired
  hook proves nothing about its dialog), as the harness's session state
  cannot show which dialog the terminal answered (claude.R39). A
  prompt released before a wait took the choice is `not_found` ("The
  prompt closed before the answer was sent."). A
  choice no wait took within 10 s is taken back: `unavailable` ("The
  session did not take the answer."), the prompt stays. A `Prompter`'s
  prompt is answered by the plugin within 15 s: `answered`, `settled` on
  `ErrSettled`, else `unavailable` with the outcome unknown. What remains
  is the harness's own race after the output: Claude Code ignores a
  decision written in the same instant the terminal answers, which
  `answered` cannot see. Tests: `TestAnswerReachesTheHook`,
  `TestSettledAndTerminalPrompts`, `TestPromptLeaseAndUntakenAnswer`,
  `TestAnswerFollowsTheHookReport`, `TestPrompterWatchAndAnswer`,
  `TestFormPromptThroughTheOwnerPath`,
  `TestHookAndServiceLostWaitIsUnknown`,
  `TestHookAndServiceLateAnswerIsSettled`,
  `TestHookAndServiceTwoPromptsAreUnknown`,
  `TestHookAndServiceOverlapOutlivesARelease`,
  `TestClosedEvidenceExpires`,
  `TestHookAndServiceFollowingPromptIsNotA`.
- service.R70: The daemon logs each answer it passed on (answered, or
  settled when the harness said another came first) as one line: `cuejack: prompt <outcome>: session <handle> prompt <id>
  choice <choice> device <id>`. The choice is the option, or a form's
  `action "<name>"` and a list of its answers: each question's labels as
  a list (`["Cheese" "Basil"]`), free text by its length only
  (`text(6 bytes)`), an omitted optional answer as `omitted`. Nothing is written into the session or its terminal
  (the owner's answer 1). Tests: `TestAnswerReachesTheHook`, `TestChoiceLine`.

- service.R158: A bounded answer carries the open prompts that fit it.
  The book admits a prompt by service.R67's entry bounds only (fields,
  16 per session, 256 in all); no byte budget. Each answer with a byte
  bound is built to fit it, measured with its wire's own encoder on the
  answer itself (`FitPrompts`): the federation view (768 KiB,
  EncodeJSON), the phone's status event and `status.read` reply (one
  relay message, 1 MiB, less the message's header) and a session's
  conversation answer (256 KiB, after its items and open inputs,
  rc.R219). When all fit, nothing changes. Else prompts are kept in
  this order while the answer fits: each session's oldest open prompt,
  oldest first; then each session's second; and so on. The oldest have
  waited longest, and every waiting session gets one before any gets a
  second. A prompt that does not fit is skipped, and a later one may
  still fit. Each session keeps its shown prompts oldest first and
  counts the others in `promptsNotShown` (on its status node, and on
  the conversation answer); never silently. The count is inside the
  answer's one budget: the conversation fits its items and open inputs
  with the count at its largest (no prompt shown), and each answer's
  encoded size is the last word. A fit that cannot hold the answer even
  with no prompt is never sent: the federation view is `unavailable`,
  the phone's message a 500 "too large", the conversation read fails
  with rc.R219's sentence. So an item within a few bytes of the bound
  by itself can read only while no prompt is open. A prompt not shown stays
  open in the book: the owner status (the CLI, the menu bar, which have
  no bound) and the terminal still have it, and it appears in a bounded
  answer as soon as room frees, with no action by the hook or the
  watch: the cut is made at each read. The status readers fit tasks in
  the same fit (`FitStatus`, status.R35). `attention.prompts` counts every
  open prompt. The book is the one record of a Prompter watch's prompts:
  the session's prompts that no hook opened, removed when the watch
  returns. Tests: `TestFitPromptsOrder`,
  `TestFederationViewFitsPrompts`, `TestFederationViewOrdinaryPrompts`,
  `TestConversationFitsPrompts`, `TestWatchPromptsFitTheView`,
  `TestWatchKeepsNoRecordOfItsOwn`, `TestStatusPromptsFitEveryReader`,
  `TestStatusPromptsFitEveryReaderManySessions`,
  `TestSessionConversationFitsOneBudget`,
  `TestConversationCountFitsAtExactBoundary`,
  `PromptModel.notShownCountsFromTheSourceShown`,
  `PromptModel.reviewCutDoesNotClosePrompt`.
- service.R159: One encoder for every reader: EncodeJSON, which does not
  escape HTML. The federation view used `json.Marshal` (up to 6 bytes for
  one `<`) and now measures and sends EncodeJSON, as the owner socket and
  the phone do. Measured with one session's 16 prompts at every field
  bound (`"` text): federation view 3 shown, 13 counted; phone status 4
  and 12; conversation 1 and 15. 256 sessions with one ordinary prompt
  each: the federation view shows all of 2 KiB (584,191 B), 234 of
  3 KiB and 176 of 4 KiB (about 780 KB). With 256 owner names of 128
  four-byte characters the phone status shows 53 (1,045,791 B) and the
  federation view 166. Tests: `TestStatusPromptsFitEveryReader`,
  `TestFederationViewFitsPrompts`.

## Code map

`internal/service/prompts.go` (the book, the agent and owner operations,
the Prompter watch); `status.go` and `conversation_sources.go` read it;
the agent-socket routes are in `internal/local/api.go`.
