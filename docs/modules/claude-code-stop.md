# Claude Code: a person's Stop holds

## Purpose

What the Mod does while Claude Code takes no prompt of a plugin: after a person stopped a turn (Esc, Ctrl+C, a
client's Stop), until somebody sends input. This is Claude Code's own rule, and Cuejack goes no way around it: no
`wait: false`, no `asUser` and no `consent` without the person's act. Part of the claude module (claude-code.md); the
Mod's own stops are in claude-code-controls.md.

Claude Code 2.1.358 with haiku, 2026-12-30, a probe plugin in real windows (not kept):

| Question | Seen |
|---|---|
| How the refusal comes | `$.prompt.submit` resolves `{ drop: "the session was stopped and nobody has sent input since" }`. It does not throw. Nobody is asked, and only the debug log has it |
| What makes it | Esc or Ctrl+C while a turn runs. The event `session.stop` (`isTurnRunning: true`) comes first, then `turn.complete` with `aborted` |
| What does not | Esc or Ctrl+C at an idle prompt; Esc on a permission question; `$.turn.abort`, so a stop from the phone; a turn that an API error ended |
| What ends it | Words sent in the window, a slash command (`/cost`), `!`, `/clear`, a resume. A draft that is not sent does not |
| `asUser: true` after an Esc | Refused the same way. After `$.turn.abort` it gets through |
| `wait: false` after an Esc | Refused the same way |

## Rules

- claude.R139: After a drop the Mod submits no notice for a minute, then tries once, whatever it believes: a wrong
  belief costs a minute, never the delivery. A person's Stop starts such a minute; the Mod learns of it from
  `session.stop` with a running turn or, in a load that did not see it, from the drop. A dropped prompt did not enter: its
  claims are taken back, so its notices stay pending as they were, are not acknowledged, and a peer's task is not reported as
  unknown (peer.R5). A sign of input ends the wait at once: a prompt that can be a person's, a command, the start of a main turn, the
  session's end; the notices then go at the next idle as in claude.R5, once. Each sign counts in `typed`: a drop whose submit is older
  than the last sign sets nothing, and this is compared before anything is awaited. Only `isStop` reads Claude Code's text.
  Tests: plugin tests "a stop holds the notices" (stop.test.ts).
- claude.R140: In that minute the Mod's polls say `refused` with the count it knows (service.R245), at most 5 s each, so its
  loop does not spin and goes on with owner stops, inputs and controls. After a Stop the status line of the terminal
  says "2 messages wait until you write" (task results count too), also through the tries, and goes at the sign of input. For another drop
  the terminal and the row say nothing. Tests: "nothing is submitted, the row and the terminal say it, and the typed words
  end it once", "a Stop is tried again after a minute".
- claude.R141: The Mod's report has `stopped` until a sign of input, and the plugin's observation of an idle session then gives the reason
  "Stopped by hand. Messages wait until someone types in its window." (roster.R59), also when only Claude Code's own record
  (claude.R29) says idle, as after a reload. A silent Mod's stop gives none. A report that did not reach the daemon goes again, as the
  present state, after the next good poll. The words fit the owner and other agents, who both read them; "in its window", since words from the phone do not end it.
  Tests: `TestObserveSaysThatAStopHoldsMessages`; "nothing is submitted, ...", "the present state goes again after lost contact".
- claude.R142: The owner's words from a device during a Stop are tried, once, as any other (claude.R24), and refused at once with "Not
  sent: this session was stopped by hand. Claude Code takes words from elsewhere only after someone types in its
  window." The phone keeps the words and can send them again. After a stop from the phone they get through. Test: "the owner's words from the phone are
  refused at once, with the reason".

## Code map

`integrations/claude-code/plugin/hooks/register.js`: `holdoff`, `stopped`, `typed`, `personStopped`, `inputCame`, `dropped`, `showLine` and their places in
`run`, `deliver` and `input`; `hooks/logic.js`: `isStop`, `waitLine`; `internal/harness/claude/plugin.go`: `stoppedByHand`.
