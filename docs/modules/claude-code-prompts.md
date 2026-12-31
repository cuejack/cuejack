# Claude Code plugin: session prompts

## Purpose

The Claude side of answering an attached session's prompts from the phone
(harness-prompts.md, `harness.PromptHook`). Seen with Claude Code 2.1.311: a
command `PermissionRequest` hook starts beside the terminal dialog, the first
answer wins, a late answer is ignored, and "exit 0, no output" leaves the
dialog. A Mod cannot carry the wait: its handler has a 10 s budget. Part of
the claude module; its purpose, other rules and code map are in
claude-code.md.

## Rules

- claude.R33: `integrate claude` generates the plugin's `hooks/hooks.json`:
  the embedded Mod entry (`modules`) plus one `PermissionRequest` group,
  matcher `*`, with one command hook: `'<cuejack>' --state-dir '<state>'
  __prompt-hook --client claude` (shell-quoted) and `timeout` 3600 s. So
  the plugin's install, status (`current`) and removal cover it as the
  other files. Test: `TestInstallIsIdempotentAndRemoveUndoesIt`.
- claude.R34: The hook fails safe: it writes a decision only for a choice
  the daemon gave that the prompt offers; a bad input, a failed open, a
  daemon or socket error, an unknown option and its own end write
  nothing and exit 0, so the dialog stays. In an executor session
  (`CUEJACK_ROLE=executor`) it does nothing. It releases itself 30 s before
  its timeout. Test: `TestPromptHookFailsSafe`.
- claude.R35: The hook opens a prompt only when the dialog is on screen:
  the session record of `CLAUDE_PID` (claude.R29, a checked release, this
  session id) must show `waiting` within 3 s (the e2e probe saw it 0–3 ms
  after the hook started); otherwise (no terminal, an unchecked release,
  another OS, a record of another session) it releases at once. Its only
  settlement evidence is that record, per hook: the hook keeps the record
  it saw waiting as its baseline (`status`, `waitingFor`,
  `statusUpdatedAt`, which Claude Code writes on every status transition).
  Between waits (about every 1 s), and right before any output
  (claude.R39), any change of that baseline (it left `waiting`, a new
  write such as busy and back to waiting for a following dialog, another
  session for a `/clear` or a resume, no record) means the hook can no
  longer prove its dialog is the open one: it closes `settled` with no
  output. This may hide a dialog that is still open; the terminal still
  answers it. Claude Code does not stop the hook when the
  terminal answers; Escape stops it with SIGTERM. A stop, a lost
  connection or its own end close `settled` only when the record shows
  settlement within 0.3 s, else `released`, which claims nothing
  (harness.R23). The transcript is not read: it is no settlement or
  correlation source (claude.R36). Tests:
  `TestPromptHookStopsWhenTheTerminalAnswers`, `TestPromptHookStopAndLossAreReleased`,
  `TestHookAndServiceLostWaitIsUnknown`, `TestHookAndServiceFollowingPromptIsNotA`.
- claude.R36: One hook is one dialog: its stdin has the dialog's
  `tool_name` and `tool_input` (and no call id), and its prompt is built
  from them alone, with its own random `cjp_` id. Its title is the command
  itself, never the call's `description` (claude.R136). Two identical calls are
  two hooks and two prompts, both answerable. The transcript is not used:
  with the Cuejack Mod loaded, Claude Code 2.1.311 wrote no `tool_use` row
  while a Bash dialog was open (0 of 6), and none for AskUserQuestion even
  without it. Tests: `TestPromptHookIdenticalCallsAreTwoPrompts`,
  `TestPromptHookPrintsTheChoice`, `TestStepShowsTheDescriptionAPromptTheCommand`.
- claude.R37: A tool permission offers `Allow once` (`allow`) and `Deny`
  (`deny`) only. The input's `permission_suggestions` are not offered:
  their labels and scope differ from the terminal dialog's ("session" and
  acceptEdits against "this project" and auto mode, e2e probe 3), so they
  are not the native options; they come back only after a probe shows
  `updatedPermissions` applies the rule the terminal's option does.
  AskUserQuestion offers each question's labels, its `multiSelect`, and
  free text (the dialog's "Type something."). ExitPlanMode is shown with
  no choices ("Answer it in the terminal."): Claude Code ignores a hook's
  allow there. Tests: `TestPromptHookPrintsTheChoice`,
  `TestPromptHookAnswersAQuestion`, `TestPromptHookPlanIsTerminalOnly`.
- claude.R38: The decision the hook prints is
  `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":…}}`:
  `{"behavior":"allow"}`; `{"behavior":"deny","message":"The user denied
  this tool use."}`; for questions `allow` with `updatedInput` = the tool
  input plus `answers` {question text: label}, several labels joined with
  ", ", or the free text. Tests: `TestPromptHookPrintsTheChoice`,
  `TestPromptHookAnswersAQuestion`.
- claude.R39: When a wait gives the choice, the hook checks its baseline
  once more right before its output: changed means no output and a close
  `settled`; else it writes the decision and closes `emitted`
  (service.R69). Two windows stay open. Claude Code decides the race
  after the output, and Claude Code writes `busy` 0.4–0.5 s after the
  terminal decides (e2e probe 2), so a phone answer in that window is
  emitted, reported `answered` and ignored. Accepted (the owner: no layered
  defenses for a wrong label): the terminal's decision stands and no wrong
  action happens. And two dialogs of one session can follow each
  other with no record write, so the baseline cannot show that the
  terminal answered this one; the daemon then reports an emitted decision
  of a prompt that ever overlapped another as `unknown` (service.R69). Tests:
  `TestPromptHookRechecksBeforeOutput`, `TestHookAndServiceLateAnswerIsSettled`,
  `TestHookAndServiceTwoPromptsAreUnknown`, `TestHookAndServiceOverlapOutlivesARelease`.

All of this rests on undocumented behavior of one build (2.1.311); each
Claude Code bump needs the probe-like acceptance run again.

## Code map

`internal/harness/claude/prompthook.go` (the hook); the hooks.json entry in
`install.go`.
