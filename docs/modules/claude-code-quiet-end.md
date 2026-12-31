# Claude Code plugin: the quiet end of a notice's turn

## Purpose

How a turn that a digest started ends with nothing for the user, and what the
terminal shows of it. Claude Code asks a model that ends its turn without text
to write some, so no wording keeps such a turn quiet: the Mod ends it.
Seen with Claude Code 2.1.358. The
tool is mcp.R132, the digest's closing line originator.R58. Part of the claude
module; its purpose, other rules and code map are in claude-code.md.

## Rules

- claude.R137: After `no_reply_needed` the Mod ends the turn (`isEnd` of its
  `tool.run` hook) only when all of this holds; in every other case the turn goes on:
  - the turn's whole text is the digest that this Mod submitted for this session. Claude
    Code puts its own text around a plugin's prompt, so the proof is the row that it writes
    for the prompt right before the turn (`session.append`, door `prompt`; `promptRow`): the
    origin is this plugin and not the user, the one text block contains the submitted digest,
    and the turn's text equals that block. A submission counts once. Extra text of any kind,
    a copy that the user pastes, or no such row is not quiet;
  - nobody waits for an answer: `unanswered` is not set when the turn begins, nor at
    any moment until the end is given;
  - the call is the main loop's, the only one of its reply, and it was not
    refused. Beside other calls it would end the turn while those can still fail, wait
    for a permission or take a phone message, so the Mod refuses it before it runs
    (`CALL_ALONE`), and the model reads their results first: "Not ended. If your other
    calls went well, call it again, alone."
    The call can run before its reply has ended, so the hook waits for that, at
    most 3 s; a reply it does not know ends nothing. So a call without an error is a quiet end, or stood in a
    turn that could not end quietly.

  `unanswered` is one flag, and no text of the user is kept or compared. Each
  prompt that can be the user's sets it, also one that is dropped later: the origins
  composer, bridge (Remote Control) and Slack, a host program, no known source, a
  turn that goes on by itself, and the owner's input from the phone, from its offer
  on. So does the row of such a prompt, or one with a picture: prompts that join begin one
  turn, whose text is the last one's, so only the rows show the others. Another plugin, a task notification and a peer session do not count. It
  clears only when a main turn that the model ended (`answer`) is over and no
  such prompt came since that turn began. A Mod that just loaded, and a session after
  `/clear`, begin with it set: they do not know who waits.
  So words typed over a running turn can cost one message with a later
  notice, which nobody needed; a person without an answer is worse.

  Before the call runs, the Mod reports `asked` with the session's state
  (`/v1/agents/observe`): true in each running turn that cannot end quietly. The
  tool's answer (service.R243) reads it. Plugin tests: `tests/quiet.test.ts`.
- claude.R138: The companion plugin draws the call as one dim line, "· no reply
  needed: NOTE", or "· no reply needed" without a note. Claude Code folds the
  call into a group ("Called cuejack"): a group with other calls, or with a refused
  one, keeps its own line and gets the dim one under it. The full view (ctrl+o) and a call that
  runs, failed or was interrupted stay Claude Code's. The note loses control and format
  characters and is cut at 200 characters. In fullscreen the whole turn gets small after its end
  (claude.R143). Plugin test: "the quiet end" of `notices.test.ts`.

## Code map

- `integrations/claude-code/plugin/hooks/register.js`: the `prompt.submit`,
  `session.append` and `tool.run` hooks and the record `main`; `hooks/logic.js`: `mainLoop`, `userWrote`, `promptRow`,
  `turnBegan`, `turnEnded`, `asked`, `stepOf`, `quietEnd` and `maybeUser`.
- `integrations/claude-code/notices/hooks/register.js`: the `ToolGroup` hook;
  `hooks/notices.jsx`: `noReplyLine` and `withLine`.
