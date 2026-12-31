# Harness plugins: session prompts

## Purpose

The neutral capability behind answering an attached session's prompts
from a paired device (decision "2026-10-28 — Answer an attached Claude
session's prompts from the phone"). An attached
session asks its user for a permission or asks a question in its
terminal; the owner may answer it from the phone while the terminal stays
able to answer, and the first answer wins. The core knows only
`harness.Prompt`, `harness.PromptChoice` and the two capabilities below;
the hook format, the harness's request types and its answer shapes stay in
the plugin. Part of the harness module; its purpose, other rules and code
map are in harness.md.

## Rules

- harness.R21: A `Prompt` is one open prompt of a session: an id unique
  among its open prompts (the opener's), kind `permission` or `question`,
  a title (the tool and its summary, or the first question), an optional
  one-line detail, and exactly the choices the native prompt offers: a
  permission's options (id, label, ACP option kind `allow_once`,
  `allow_always` or `reject_once`), or each question's listed labels,
  whether it is multi-select, whether free text may answer it (the
  native "Other"), whether it is `optional` and whether it is `secret`
  (the native prompt masks the typed text, so a device masks it too), with the form-level
  `actions` the native form lists (`submit`, `decline`, `cancel`; none
  when it lists none, as Claude's AskUserQuestion). A prompt no device may answer has no choices and a
  `note` (`InTerminal`: "Answer it in the terminal."); it is still shown.
  Tests: `TestCheckChoice`, `TestSecretQuestionOnTheWire`,
  `PromptFormTests.formDecodesAndActionEncodes`.
- harness.R22: `CheckChoice` accepts only a choice the prompt offers: one
  listed option of a permission prompt; for a question prompt with
  actions one listed `action`, where any action but `submit` has no
  answers; then (no actions, or submit) one answer per question, of
  listed labels (one unless multi-select, none twice) or free text where
  the question allows it, never both, and empty only for an optional
  question.
  A harness may accept more (Claude Code checks no label); Cuejack sends
  only what the native prompt offers. Tests: `TestCheckChoice`,
  `TestFormPromptThroughTheOwnerPath`.
- harness.R23: A `PromptHook` plugin's sessions open their prompts from
  their own hook: the hook runs `cuejack --state-dir <state> __prompt-hook
  --client <name>` (a hidden entry, not a noun), which calls the plugin's
  `RunPromptHook` with the hook's input, output and environment and a
  `PromptLink` over the agent socket (open, wait, close). A wait that
  gets a choice gets the same choice again until the close; the close
  says what the hook did: `emitted` (it wrote the decision), `settled`
  (it did not, on the harness's own evidence that the prompt was answered
  without it) or `released` (it did not, with no such evidence: a lost
  connection, a stop, a timeout). Only evidence may be called settled. The entry never
  fails the hook: any error, an unknown client and bad flags end it with
  exit 0 and no output. Tests: `TestPromptHookFailsSafe`,
  `TestOpenPromptNeedsARegisteredHookSession`.
- harness.R24: A `Prompter` plugin reads and answers prompts in the daemon
  (the Codex plugin, codex-prompts.md): the core runs `WatchPrompts` for a session its roster
  saw waiting on its user, at most one watch per session, and the watch
  reports prompts that open and close to a `PromptSink`; what it opened
  and did not close is closed when it returns. `Answer` gives a choice
  `CheckChoice` accepted: nil is answered, `ErrSettled` that another answer
  came first, any other error unknown. Test: `TestPrompterWatchAndAnswer`.
- harness.R146: A `TurnHook` plugin's harness runs a command in a turn, and not a tool of
  Cuejack's MCP server as Codex does: `cuejack --state-dir <state> __turn-hook --client <name>`,
  a hidden entry like `__prompt-hook`. The plugin reads the hook's input and writes its answer
  (`RunTurnHook`); `TakeNotices` gives it one digest of the session's waiting notices, by the
  same path as Codex's hooks. The run has 5 seconds, less than the harness's own limit, since an answer
  that nobody reads would lose its notices. It never fails the turn: without a daemon, for
  an unknown client and in an executor's session it takes nothing and ends with exit 0. Test:
  `TestTurnHookCommand`.

## Code map

- `internal/cli/turnhook.go`: the `__turn-hook` entry; the types are in `internal/harness/load.go`.

- `internal/harness/prompts.go`: the types, `CheckChoice`, `PromptHook`,
  `PromptLink`, `Prompter`, `PromptSink`.
- `internal/cli/prompthook.go`: the `__prompt-hook` entry; the agent
  socket link is `local.Client.PromptLink` (`internal/local/client.go`).
