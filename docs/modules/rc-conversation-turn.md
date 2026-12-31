# Remote Control: the running turn

## Purpose

How the iOS conversation shows that a session's turn runs, without asking for
attention: three dots at the end of the thread (the owner, 2026-12-24). Part of
the rc module. Stop itself is in rc-conversation-controls.md, the folded steps
in rc-conversation.md.

## Rules

- rc.R436: The dots. While a session's turn runs, a small bubble with three
  `text3` dots on `well` stands at the end of the thread, on the agent's side.
  It shows only on current evidence (`TurnSign`): the turn runs (rc.R17,
  `workingTurn`), the conversation is `fresh` (a connection lost, a catch-up or
  a failed read takes the dots away; the header says the connection; a short
  gap keeps what showed), and no prompt waits for the owner, one that the Mac
  did not fit included. It is part of the
  thread's end mark: no row, no reading target, no message, no news, so it
  never moves the reading position (rc.R109). A tap opens one line in the same
  bubble at the same height, at every text size, cut at its end: what runs now
  (the newest call without a result in
  the calls that end the thread, else "Working") and for how long (from the
  Mac's time of that call, else of the last item; never negative). It names
  only items that came after the screen saw the turn change (`earlierTurn`);
  without one it says "Working" alone. A second tap
  closes it, and the next turn starts closed. The dots breathe slowly
  together; under Reduce Motion they stand still. VoiceOver says
  "Working" once per turn, and has the whole opened line as the value; the
  label never changes at a step.
  Tests: `TurnSignTests`, `TurnSignTests.anotherTurnLeavesTheLastOneBehind`,
  `ConversationFreshnessTests.aRenumberedTailKeepsTheRunningStep`,
  `ConversationRowsTests.whatRunsNow`; the phone app's checks (`TurnTests`: open,
  close, a step, a turn that ends while the line is open, the next turn before
  its first item, a lost connection, the largest text, a
  reading row in 2,000 rows).
- rc.R437: A Stop's outcome stands in the dots' place, in the same bubble:
  "Stopping…"; "Turn stopped" with "A
  running command may go on."; "Not stopped: WHY"; "No answer from the Mac" and
  "Not sent" with Try again. It stays through a lost connection, and goes at
  once when another turn is known, whatever that turn's state is; a late answer
  then changes nothing, and a press of Stop or Try again for the earlier turn
  sends nothing. An outcome is news on the jump button (rc.R109) for an
  owner who reads older messages. Tests: `TurnSignTests`,
  `PendingIdentity.aLateStopNeverShowsOnAnotherTurn`,
  `PendingIdentity.aStopOfAnEarlierTurnIsNotSent`,
  `TurnTests.testDotsNeverMoveTheReadingRow`.

## Code map

- the phone app's TurnSign.swift: what the end of the thread shows.
- the phone app's TurnBubble.swift: the bubble, the dots and a Stop's
  words.
- the phone app's ConversationModel.swift (`earlierTurn`).
- the phone app's ConversationRows.swift
  (`RunningNow`): the opened line.
- the phone app's TurnProbe.swift: synthetic turns for `TurnTests`.
