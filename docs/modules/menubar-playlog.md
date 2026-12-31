# Menu bar play log

## Purpose

The menu bar's play log: one line for each decision about a status item
play (menubar-motion.md, menubar-island.md), so a play that was not seen
can be explained from menubar.log. Part of the menubar module; split
from menubar-island.md (2026-12-21) by responsibility.

## Rules

- menubar.R229: The play log. menubar.log has one line for each play
  dispatched, each pending play dropped and each play ended before its
  time, written by `motionTick` from `motionStep`'s own typed decision, in its order (an early end, then the drops, then the dispatch); a play
  whose time is over ends without a line, and while the setting is Off
  no drop is logged. Fields, in this order: kind,
  count, source (local, peer, both), mode, item (visible or
  parked), occluded (the item window's raw occlusion: evidence only, it
  decides no drop), popover, reduce, route (none when it has none), dest
  (unchecked: not resolved this tick; unknown; full; open), with a
  resolved display its id and its sentinel (visible, occluded,
  missing); a dispatch adds the island's shape (notch or pill), the
  window's frame and number (so does a join); then
  outcome (dispatch; join: cards join the row that shows; drop; end) and the
  reason: off, popover (the gate), route (a running play's
  route changed: an end), mode, reduce (an end), full, unknown, display (the
  destination), strip (an approval, menubar.R240), undrawn (a dispatch without
  its bond, menubar.R241), settled (a drop: an approval that waited for its
  play has nothing to tell any more, menubar.R240). Example: `menubar: play kind=deal count=3 source=peer
  mode=island item=visible occluded=false popover=true reduce=false route=none
  dest=unchecked outcome=drop reason=popover`. `MotionWatch.Holds` give a
  line when a read gives no deal by R220 (outcome hold, the deals held
  back as count): reason first, cut, after-cut (the complete read after
  a cut), gap (a paired Mac away) or return. Each source keeps its
  active hold reason: a hold is told when its reason changes, not when
  its count moves; an update that is not a good read tells none; the
  reason of a source that leaves the list goes, also one never seen
  whole. No names, no task text. The event loop never writes: it gives
  each line to `LineLog`, which never waits; one goroutine writes it
  with the time it was given. The queue holds 256 lines; a line given
  while it is full is dropped (the newest; the older queued ones stay)
  and counted, and when the writer has emptied the queue it writes
  "menubar: play log lost N lines: its writer was slow". At exit the
  menu bar waits at most 1 s for the writer. The log rotates as
  daemon.log does (supervisor.R12), at the menu bar's start and when a
  line finds it over 10 MiB, so it is bounded: at most four files; a
  rotation that fails writes "menubar: cannot rotate menubar.log:
  <operation>: <class>" (no path) once per failure. Tests:
  `TestPlayLogFromTheDecision`, `TestPlayLogLine`,
  `TestPlayLogEndBeforeTheDrops`, `TestPlayLogDoesNotStallTheLoop`,
  `TestLineLogStalledSink`, `TestLineLogFinalDropIsTold`, `TestMotionWatchHolds`,
  `TestMotionWatchHoldsReviewCases`, `TestRotateMenuBarLog`,
  `TestRotatingLogWhileItRuns`, `TestRotatingLogFailsOnceWithoutAPath`.

## Code map

- `internal/menubar/appkit/playlog.go`: the play log's notes and lines
  (pure)
- `internal/menubar/linelog.go`: the play log's writer off the event
  loop
