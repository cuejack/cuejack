# Claude Code plugin: notice rows

## Purpose

Draw the transcript row of a digest the Mod submitted
(`$.prompt.submit({ text })`, claude-code.md) as compact notice rows for
the owner, not as the agent-facing text (decision "Digest rows in Claude
Code show notice rows"). Display only: the stored message, which the
model reads, is unchanged. The drawing is the companion plugin
`cuejack-notices`, installed with the Mod (claude.R7); the Mod itself has
no `UserMessage` hook (claude.R120). A turn that ended quiet has a small
form: claude-code-quiet-turns.md.

## Rules

- claude.R120: Claude Code skips a plugin's `ui.render` hooks for a
  prompt that plugin's own code raised ("ui.render skipped: re-entry (the
  plugin's own code raised it; origin cuejack)", on live draws, ctrl+o,
  resize and history after `--continue`), so the Mod cannot
  draw its own digest rows: the companion plugin `cuejack-notices` draws
  them and the Mod has no `UserMessage` hook. In the companion, a
  `UserMessage` row whose `origin` is the plugin `cuejack` and whose text
  names a digest (`digestOf`: the last `(digest dgt_…)`, the Mod's rule,
  kept as a copy: the two plugins load from separate folders) is drawn
  from that digest's typed data; the text is used only to find the id.
  Anything else, or a digest that cannot be read or has no item, draws
  the engine's row (`next(e)`). Plugin tests "one result…" and "falls
  back…".
- claude.R121: The digest is read with `GET
  /v1/digests/{id}?originator=claude:<session id>` on the agent socket,
  at most 2 s (`timeoutMs`): the session key, which the daemon resolves to
  the role the session serves (service.R215), so a linked session reads
  its role's digests with no role shared between the plugins. The
  drawing reads the session id before the read and again before it
  returns the tree; a changed id draws the engine's row. An answer is valid when it has the id, an
  `items` list and each item an object (an empty list and an `unreadable`
  item are valid); any other answer, a refusal, an error or a timeout is a
  failed read: not kept, the next drawing reads again. First reads, joined
  ones and rereads (R125) go one way, one at a time for each digest: a read
  in flight or waiting is joined, so answers come in the order they were
  asked in, and nothing older can follow a removal. A drawing that joined a
  failed read reads once itself (the engine ends the calls of a drawing it
  replaces while it runs). At most 16 reads run at once, and a read past them waits for one to
  settle, oldest first, at most 96 of them (a drawing past that draws the
  engine's row): a resumed session draws its whole history at once, and
  the engine draws a row once. Valid answers are kept per session and
  digest, at most 64, the oldest dropped first, so rows drawn again or
  from history after a restart read once. Each drawing of a digest row
  writes one line to Claude Code's debug log (`$.ui.log`, `to: 'debug'`,
  without waiting): what it drew (notice rows and their form, or the engine's row with
  why: not read, no item, stale) and how long the drawing took; a failed
  read writes its cause (the HTTP status, the error, or an answer of the
  wrong shape). The engine's row hides the reason, so a session run with
  `claude --debug` shows it. Validation and tests of both plugins run in
  `scripts/plugin-test.sh`. Plugin tests "one result…" (one read for
  two drawings), "falls back…", and the "notice reads" tests ("…at most
  16 run, and rows past them wait", "at most 96 reads wait", "a failed
  read is not tried again by itself", "a digest of the field shape…",
  "each drawing says in the debug log…"), `TestDigestReadResolvesTheCallersRole`,
  `TestNoticesCompanionIsInstalledAndChecked`.
- claude.R123: The row (decision "Claude Code's notice rows are cards on the
  table"). One notice: its card, then the executor (a message's `fromName`,
  else `from`) in bold with `@<machine>`,
  its conclusion in its colour (`GO`, `NOGO`, `failed`, `no report`,
  `Approval`, `Question`, `Uncertain`, `message`, another kind's own word;
  none for a good result), the task title, and its figures: the findings by
  severity (`1 P1 · 2 P2`, `+N more`), commits, the run time (task created to
  report created), a wait or settlement, `gone`. Below: two lines of the
  summary, or on a NOGO one and its gravest finding; an
  approval's has a line for each field of its input (host.R39). Several notices, or
  items the read left out (`omitted`, `itemsDeleted`): the hand of cards
  beside what they are (`2 approvals`, `3 results`; `N notices` when they
  differ or some are not shown) and what they mean (`1 needs you · 1 NOGO ·
  3 done`; settled requests by their end: `2 allowed · 1 rejected`). When all
  mean the same the number goes, and requests that ended alike say it whole
  (`allowed once by you`). `other` is only a kind this plugin does not know;
  then a line each in columns, `+M not shown`; what needs the owner stands
  first, the rest in the digest's order. A check or `live` needs an explicit
  GO or `succeeded` (and no verdict this plugin does not know); a missing or
  unknown outcome has the neutral face, `?` and its own word or `no outcome`.
  Widths are shared out in one order: conclusion, name, figures, title. What
  finds no room beside the others has its own line; a list too narrow for its
  columns stands each title below. A cut name keeps a gap to the next column. Only a closed notice's name, title,
  summary and finding are cut, never a conclusion, a settlement or a figure;
  a list under 80 columns leaves out commits and run times. The row uses
  the whole width, and the figures follow the title. On a terminal a click opens one notice, on its text or a single notice's card (`$.state`
  `open`, per digest) and closes it; ctrl+o (`isExpanded`) opens all and adds
  the text the agent read; in an open notice every text wraps whole. A kind
  with no conclusion (canceled, interrupted, resolved, ...), a settled
  request or an unreadable item is grey. A task from another agent (`assigned`, `cancelling`) has a
  message's card, that agent's name and `task` or `stop work`: the notice tells neither a brief from
  a later text nor who ended the task. What a schedule sends has the clock's card (`timer`,
  `◷`), the schedule's name (`metadata.schedule`, `scheduleName`) and `timer` for its message or
  `schedule` for a notice about it; in a group both count as `scheduled`.
  The reader's own message that did not get through (`undeliverable`, or `dropped`: its task ended first) has a message's card, the
  name of the agent it was for and its own first words, never the task's title. Its word is the daemon's `messageEnd`
  (messages.R9): `not delivered`, else `not acknowledged`, as it may have been read. A `dropped` one is
  grey, and without its `text` it shows the `detail`. A text that the read cut
  says so, and that ctrl+o shows more unless the message is the reader's own.
  Colours are the roles of menubar.R207, dark unless the session's `theme` is
  `light` or `light-*`. Plugin tests "the
  head of a group…", "an approval shows each field…", "notice
  rows", "notice layout" (40 to 300 columns, long CJK text) and "notice
  model", "a message that was not delivered…", "a task from another agent…", "what a schedule sends…".
- claude.R124: The cards. `cards.js` holds the island's card as sprites, drawn
  by its own `drawCard` with the faces the
  island does not have: `TestTerminalCardsAreTheIslandsCard` draws them again
  and fails when more than 12 pixels of a sprite differ, a face is not filled
  with the tiles' own colours (`look.jsx`), or the file is over 160 KB;
  the file's head has the command that writes it. `card.js` puts one card or
  a hand into one PNG: at most 8 cards (4 under 80 columns), each but the
  last seen by its left two and a half cells, so its mark is whole; a card
  hides what lies under it; the owner's stand higher. An approval that waits
  (`approval`, `ask`) is bound by the island's briar, always iron, its first
  small winding, drawn by the island's own code (menubar.R241) on the card at
  88 %, still (decision of 2026-12-25): in the rows, the band and the pane, in
  both sizes. Its left neighbour shows at
  its clear margin; no star is cut in two: the neighbour's is left out, and a
  bound card under the next one has a face of its own without it (`-under`).
  A card at work under the next one has neither its lower star nor its frame's right line.
  An answered one is the outline, without a briar. A known harness shows
  its logo, another its initial, an unknown one `?`; at most 64 pictures are
  kept. The desktop app, VS Code and mobile draw a mark in its colour and are
  not asked. A terminal is asked by a blit of a 1 x 1 transparent Image in the
  row's last column, which every form keeps free: an answer without `deny`,
  while the session is still the same, is the only yes, kept for the session
  (`$.state` `pictures`). Until then, and where it is denied, the row has the
  flat tile, in the same cells (a hand as many tiles as fit its picture's),
  so the text beside them stands still. On the yes, each drawn row draws once
  more, with its picture. A denial also means "not mounted yet": five blits
  within 3 s, always to the row drawn last on the screen, by that drawing's
  own calls. No terminal is known by its name. The band and the pane
  (claude.R19, R20) draw with the same modules and ask in the same way for
  themselves, by at most six of their drawings: `cards.js`, `card.js`,
  `look.jsx` (colours, tiles, marks, cells) and `ask.js` are one source in
  `integrations/claude-code/shared/`, which the installer writes into the
  `hooks/` of both plugins, as Claude Code loads each from its own folder and
  follows no link out of it. `scripts/plugin-test.sh` tests the plugins in
  that form. A card one row high is the same picture at half the size, its
  cards parted by a gap; its tile is one row of three cells. Every Image of a
  drawing has its own key. Plugin tests "notice cards", "a bound approval shows
  its neighbour…" and "pictures",
  `TestBothPluginsHaveTheSharedCardModules`.
- claude.R125: The live list (`$.state` `live`, `{ id, owner }`) is the at
  most 8 newest digests, by the ledger's time text, with an open request: a
  `request.wait` of any value (service.R232). Gold (`needs`), "needs you" and
  a wait's age need the digest on it with `owner` true, the daemon's word in
  its newest answer that only the owner can act; every other open request is
  `info`, whatever its view says, and has no age, as a row past the 8 is not
  read again. An answer with an open request puts its digest on the list; one
  with none, as an imported notice, takes it off. One loop, begun at
  `session.start`, reads the listed ones again every 10 s and writes the whole
  list anew, which draws the rows again: so a settled request turns grey
  whoever answered it, and one that becomes the owner's turns gold. A digest
  with no answer within 5 s stays on the list with `owner` false until its
  next good answer. With none to read it waits without a timer. The list is
  written by the session's own calls a moment after its cause: the engine ends
  the calls of a drawing it replaces, never those of a hook that returned, and
  refuses a write while a drawing is dispatched. What began in a session
  counts for nothing after its end, also under the same id: one life object is
  checked after the last await, right before an answer is kept or dropped, the
  list changed or the picture mode set; reads that waited for the ended
  session leave their places. 403, 404 and 410 drop what was kept (the
  engine's row). A settled request says its recorded answer, `by you` for the
  owner's, `… chosen` while its host has not said how it ended; one that ended
  otherwise says how, with the notice's own detail and no answer. Accepted: a
  digest pushed out by 8 newer open ones, the owner's too, is calm and is not followed again while its last view is kept; a recorded answer ends the
  following, so its row may keep `… chosen`; if the engine itself ends the
  loop, a gold row stays until it is drawn again in another session or load.
  Plugin tests "gold only when…", "a request the agent answers…", "a ninth
  open digest…", "a settled request…", "gold needs an answer…", "without the
  session's own loop…", "of a hundred open digests…", "a round that ends…",
  "the reads that waited…", "a digest the session lost…", "what began
  before…", "a late yes…", "missing, contrary or unknown evidence…" and "the
  recorded answer…".
- claude.R132: An owner input's row (origin the plugin `cuejack`, the text
  begins with the marker line, inputs.R6, in any of its forms) is the
  engine's own row without that line, under the device's name in one dim
  line; a message from this Mac has no such line. The files that Cuejack
  names at the end of the text (inputs.R21) are one dim line under it,
  `photo-1.png · 825 KB`, comma separated and cut to the width, without the
  paths; a message of files alone has only that line. The marker line
  says how many files Cuejack lists (inputs.R6): only then, and only with
  exactly that many lines in the exact block at the very end (`fileBlock`), is
  it drawn so. Else the text stays whole: the owner can paste the same words. A fixture that Go and the plugin test share pins its
  form. ctrl+o adds the text that the agent read, as in R123. Claude Code writes
  "Prompt from the cuejack plugin" above every such row itself (2.1.358); a plugin cannot leave it out. Plugin tests "owner
  rows"; `TestInputTextFixture`.

## Code map

- `integrations/claude-code/notices/hooks/register.js`: the companion's
  `UserMessage` render hook, `lifeOf`, `follow`, `write` and `reread`
  and `digestView` (the read, its queue and its cache).
- `integrations/claude-code/notices/hooks/notices.jsx`: the model of each
  item (`noticeOf`, `rowsOf`) and the trees.
- `integrations/claude-code/shared/card.js`: one picture of one or several
  cards; `shared/cards.js`: the generated sprites
  (`internal/menubar/appkit/terminal_cards_darwin_test.go`);
  `shared/look.jsx`: the palette, tiles, marks and texts in cells;
  `shared/ask.js`: the question for pictures.
- `integrations/claude-code/notices/types/index.d.ts`: the state contract.
- `integrations/claude-code/notices/tests/notices.test.ts`: plugin tests
  with synthetic digests.
