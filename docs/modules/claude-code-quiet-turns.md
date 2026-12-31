# Claude Code plugin: quiet turns in the terminal

## Purpose

A turn that began with a digest and ended with `no_reply_needed` has nothing
for the owner. In Claude Code's fullscreen terminal it takes four lines in
place of eight or nine: Claude Code's own line, two lines beside the card,
and a blank one. Display only, by the companion plugin
`cuejack-notices` (claude-code-notice-rows.md); no setting. How a turn ends
quiet: claude-code-quiet-end.md.

## Rules

- claude.R143: A turn gets small once, right after its end, when all of this holds: a
  digest was its only prompt (the row of `session.append`, door `prompt`,
  origin the plugin `cuejack`); it ended with an answer; its rows
  (`$.session.messages({ after })`) hold no text, of the agent or of a person;
  each of its calls has an id, and the last is the Mod's `no_reply_needed` with an answer that is no error; and
  its digest, read again at that moment, is whole, each notice in it was read and is of a kind known here, and none has an
  open request, whoever it waits for. A call that failed, a permission prompt that the owner answered and a
  subagent's work do not keep a turn in full: they are the agent's routine work, and it judged that the owner needs
  nothing. In doubt the turn stays in full. It changes only where the drawing says
  `viewport.isFullscreen` true: on the main screen Claude Code prints a changed
  row again; a surface that does not say, the desktop, the phone, ctrl+o and `--verbose` stay as
  ever. What a turn noted of its rows goes when it ends in any other way, at the latest with the next prompt.
  Plugin tests "a quiet turn": "once it ended…", "a turn that ends without an answer…", "a turn … stays as
  it is", "two prompts…", "nothing changes on the main screen…".
- claude.R144: All rows of a turn change together. What they need is one value,
  `$.state` `quiet`: the turn's number, the note, whether it is open, and the ids of its rows: the
  prompt's, each call's, and "Baked for". It is kept with the conversation
  (`lasts`) in one of 200 places, by the turn's number; Claude Code keeps at most 256 values of a
  plugin. A newer quiet turn in that place makes the old one whole again. A row of
  the running turn reads the place that its turn would take, so that one write draws
  just its rows again, and the work of a turn does not grow with the conversation. Claude Code
  writes "Baked for" without waiting for the hooks of the turn's end: it can come
  before or after that end is heard, or never (`showTurnDuration`). When it comes later, the value takes
  it in before the row is stored. After a restart Claude Code draws the history before it gives the values back:
  they count together, and one write of `back` draws those rows again. A compaction, `/clear` and
  `/resume` in one process keep each conversation's own. A refused write is tried again for 25 s; without it the
  turn stays in full. Plugin tests "…"Baked for" can come before the end is heard" and "it is small at
  once…". The plugin tests cannot restart a session.
- claude.R145: The small form. One notice: its card, as large as ever, beside a line with the
  name, the conclusion in its colour, the title in `t3`, and at the end how long the task took or how
  the request ended; below, the note, or without one what the notice says. Each is one line. The conclusion
  and the time are always whole: the title gives way first, then the name is cut. Accepted: in a list row of a terminal of 50 columns or less a long approval status is cut too. Findings, commits and severities are in the full form. Several notices: a line
  each with its mark, in the columns of a list (claude.R123), without the hand of cards and its head, and the note
  once under them. A digest that cannot be read any more has the outline of an unreadable
  notice beside the note. The calls and "Baked for" take no line; a line that
  says which background agents the session waits for stays. A click on the card or the text opens the turn: all its rows are as
  before it got small, and another click closes it; its notices do not open one by one then (ctrl+o shows
  all). A notice that the owner had opened before the end keeps the turn open. Plugin
  tests "without a note…", "several notices…", "a notice that the owner had opened…", "a click on the card…", "at every width…".

The place of the reader: a turn that gets small above the screen moves nothing. When the
top line of the screen is inside that turn, its hidden rows are gone and the text under them moves up.

## Code map

- `integrations/claude-code/notices/hooks/quiet.js`: which turns are quiet, and the value of each.
- `integrations/claude-code/notices/hooks/register.js`: the hooks on the
  rows, `session.append`, `turn.complete` and `state.set`.
- `integrations/claude-code/notices/hooks/notices.jsx`: `quietRow`, `quietLine`, `noRow`.
