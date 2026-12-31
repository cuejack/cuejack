# Remote Control: agent rows in the app

## Purpose

How the iOS app draws an agent row: executors nested under their
originator, the orbit of planets, the Aurora glow and its rhythm, the
row's one line and the project context. Part of the rc module; its
purpose, other rules and code map are in rc.md.

## Rules

- rc.R64: An executor row carries `originator`, the `handle` of the
  session row in the same snapshot that delegated its context: the
  daemon matches the context's originator (ledger `contexts.originator`)
  to a shown session's binding. Remote originators (federation) and
  expired, forgotten or unknown sessions have no row, so the field is absent.
  A retained stopped session keeps its row and can be an originator;
  sessions never carry this field. The app nests an executor under its
  originator's row only when that row is in its list, else the executor
  stays its own row. Tests: `TestStatusExecutorOriginator`,
  `TestPresentationConnectedSection`, `FinalFence.ex`,
  `FinalFence.executorsNestUnderTheirOrchestrator`.
- rc.R87: The app's orbit. A row's logo shows at most eight of its nested
  executors as planets,
  needs you first, then working, then idle, each in list order; more than
  eight give a "+N" badge at the logo's corner for the rest. The logo's
  VoiceOver label counts all executors by state. Tests (AppModelTests):
  `executorsNestUnderTheirOrchestrator`, `eightPlanetsThenMore`. Tests:
  `FinalFence.ex`, `FinalFence.ring`.
- rc.R89: A queued executor (its status `displayState` is "queued": its
  open task has not started, menubar presentation) is its own planet
  state: a hollow gray ring, the slowest of all states, without drift;
  once it works it is a filled working planet. The order is needs you,
  working, idle, queued; VoiceOver counts it as queued. Test (AppModelTests): `queuedPlanetsComeLast`.
- rc.R102: The app's Aurora. An agent row shows its state as a glow at its
  logo's edge, inside
  the planet ring, with stopped text as the exception (R120). Only live things
  move: working the green-cyan light (`live` into `glow`) that turns (rc.R107); needs you
  (the view's `needs` name its prompt or a record of its task,
  `Agent.ownerNeed`, rc.R385; never `needsYou` or a task's reason alone)
  a still gold ring, and nothing on the logo: the Aurora and the planets
  are separate, planets are only the orbit's executors (an executor that
  needs the owner is its own gold planet, rc.R87; the owner 2026-12-17);
  idle no glow; a queued,
  background or not yet bound agent a still `sep` ring; stopped, gone, closed or dimmed (`dim`) has no glow
  and the row is dimmed; an asleep agent (`displayState` `asleep`,
  menubar.R59) has no glow and a small gray moon at the logo's lower
  right, the corner of the orbit's "+N" (rc.R87); they never meet:
  planets sit only on session rows (rc.R64) and only executors sleep.
  Any other status (`unverifiable`) has no glow and is not dimmed. The menu bar shows the same (menubar.R60, R61). Tests
  (AppModelTests): `stateToGlow`, `waitingTaskNeedsTheOwnerInTheOrbit`,
  `connectedGlowAndPlace`.
- rc.R103: What a row does or needs (`nowLine`; rc.R444 says when the
  line shows it, after its place). While it works: its
  `step`, else its `currentActivity`, muted. While it needs the owner: the
  oldest prompt's title, else `currentActivity`. An idle session: why messages
  do not wake it (roster.R59). Nothing when the text only repeats the state. Test
  (AppModelTests): `nowLine`. A stopped row shows only the R120 state word.
- rc.R417: A session that its Mac cannot verify folds and says its words as in
  the menu bar, from the same fields (`folded`, `unheard`: menubar.R258, R262);
  the app has no rule of its own. The list's closed line is "1 stopped · 4 not
  heard from in a day", and opened it has "Not heard from", then "Stopped". A
  row's line says what waits and "not heard from for 3 h" on the phone's clock;
  the warning button is there only when `unheard.sign` is, or for an agent that
  is no session. A folded row is dimmed. The phone has no Hide for these
  sessions, only for a stopped one (rc.R120). Tests (AppModelTests):
  `Aurora.silentSessions`, `Aurora.stoppedIsOneState`; simulator capture `home-quiet`.
- rc.R130: The app's project context is the repository name, then the
  workspace's branch when set, else its label. An empty second part or
  one equal to the repository name is omitted: a plain directory or
  temporary folder says its readable path once (menubar.R29). The
  Workspaces rows, task rows, Need you rows and conversation headers
  use this one rule (`Placement.context`). Other rows use the shared
  presentation's `place` and `detail` (menubar.R40), which also omit a
  workspace label equal to the repository name. Lists use `listContext`
  to omit observation reasons from their default rows (rc.R155). Tests (AppModelTests):
  `projectContext`.
- rc.R104: Only the working glow moves (its turn, rc.R107); Reduce
  Motion shows the light still, not turning. VoiceOver
  reads the state in words as the row's value. One effective state,
  resolved once (stopped first, then needs you), gives the glow, the moon, the dimming
  and the words, so an asleep row reads "Asleep". Tests (AppModelTests):
  `stateWords`, `asleepIsOneState`.
- rc.R107: One breath for every other live thing: a working task card's edge
  and a working dot breathe at the same rate (one `Breathing` modifier,
  Theme.swift); the idle and needs-you
  pulses retired. A working glow turns instead: the green-cyan light (`AngularGradient` of `live`
  into `glow` on about two thirds of the ring) turns once in 2.6 s, from
  a phase seeded by the agent's handle (`AuroraTurn`), so lights do not
  turn in lockstep and a refresh keeps each place; it runs only while the
  logo is on screen with the app in front, like the orbit. The orbit's
  planets keep their own seeded speeds (rc.R87). Tests
  (AppModelTests): `workingLightTurns`; source review of the rest
  (Aurora.swift).

## Code map

- `internal/rc/rc.go`: the handler (`rc.New`), its Host check, the view
  and the error mapping. No page or HTTP API: they retired.
- the phone app's SessionsView.swift, `AppStore.swift`: the rows,
  their nesting, now line and project context.
- the phone app's Orbit.swift: the planets; `Aurora.swift`: the
  glow.
