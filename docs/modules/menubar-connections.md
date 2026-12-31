# Menu bar: connected agents

## Purpose

The menu bar's side of connected agents: a
connection request is a need on the Workspaces page, and Settings lists
this Mac's connected agents with their scope and the connector URL. A
connected agent is an app grant to this Mac's MCP endpoint, whether its
credential came from the OAuth consent or from `cuejack remote grant`.
Writes go through the owner socket's connection and grant routes. Part
of the menubar module; the server side is remote-oauth.md.

On a Mac with local Cuejack, Codex owner sessions and executors use
the local integration; ChatGPT Cuejack apps are disabled only in that
Codex config (codex.R68-R71, codex-apps.md). Other apps stay available. Codex Cloud keeps using the app.

## Rules

- menubar.R56: Each waiting connection in the status (`connections`) is a
  card "Needs you · new connection": "CLIENT wants to use Cuejack", "Code
  CODE" (the code the browser shows), What it can do help (R89), a Use
  all my Macs checkbox ("off: only MAC"; on by default) and
  a Risky steps select (Ask me, Let its agents decide, Never ask; Let its
  agents decide chosen) with the chosen level's meaning in one line (as
  rc.R100), then Approve and Deny. The choices are drafts that survive polls. A waiting
  connection sets the needs-you icon and is told once
  ("connection:CODE"), as other needs are (menubar.R4). Tests:
  `TestConnectionNeedNotifiesOnce`, `TestWebConnections`,
  `TestConnectionDecision`.
- menubar.R57: `connection-decide` names the code and approve or deny;
  an approval also names the scope (`allMacs`, a known `risky`), a deny
  names none. The controller reads the requests again and refuses one
  that no longer waits. An approval asks first (menubar.R255) with the
  client, its host, the code, the scope and "Approve only if you started this
  and the browser shows the same code"; a deny does not ask.
  Tests: `TestConnectionDecision`, `TestWebConnections`.
- menubar.R58: Settings › Outside agents: every grant that
  is not revoked, the last used first, then the newest, each with
  scope badges and "used AGE" or "not used" (R89); its Use
  all my Macs checkbox and Risky steps select (with its meaning line)
  send `grant-scope` at once; they follow the latest persisted snapshot,
  without draft restoration or carrying a refused edit into the next
  field's write. New-connection choices remain separate unsubmitted
  drafts. Revoke… asks (menubar.R255). Edit scope folds
  these controls and Revoke. Both read the list again and refuse a
  grant that is gone. The poll reads the grants (the status has none).
  With `cloudURL` set the group shows it with Copy and "Paste this URL
  into ChatGPT or another agent as a connector"; without a URL the reach switch alone gives the state. Tests: `TestConnectedAgents`,
  `TestWebConnections`.
- menubar.R62: Outside agents has, after the grants, the switch "Open to agents
  outside this Mac" (the `cloudIngress` setting, remote.R9). Turning it on
  asks first (menubar.R255): agents outside this Mac ask to connect through the
  relay, each approved by its code, the relay can read the traffic, and it
  opens when the daemon restarts; turning it off writes at once. While it
  is on and the status has no connector URL yet, its line says "On; it
  opens when the daemon restarts"; while it is off and the connector of this
  daemon's start still runs, "Off; it closes when the daemon restarts"; else
  how agents connect. The line always
  adds that the relay's operator can technically read this traffic and that
  the owner's own relay avoids it: it is the one use of the relay that is not
  end-to-end encrypted. Tests: `TestOpenToAgentsSwitch`,
  `TestWebConnections`.

- menubar.R65: Remove from the Connected agents section. On hover,
  menu open or keyboard focus, a local row shows ⋯ ("More for NAME")
  beside its machine label, in space the row keeps for it; the label never
  hides. A paired machine's rows have no ⋯ and do not change on hover. Its menu opens below the
  button: "Remove from list" sends `agent-remove`, which the controller
  sends as the owner's forget at machine scope with no reason and no
  confirmation (roster.R40); "Open Manage…" opens Settings › Outside
  agents; Escape or a click outside closes it. The removed row becomes
  "NAME hidden" with Undo for 4 s, in its place even after the status
  leaves it out, then collapses; Undo sends `agent-unhide` (the owner's
  unhide, roster.R44). The presentation's `connectedHidden` is the
  status count; Manage carries the sum over shown machines as a compact
  badge, and the section shows for hidden handles alone. Tests: `TestRemoveConnectedAgentAndUndo`,
  `TestPresentationConnectedSection`, `TestPopoverPresentationFixture`,
  `workspace-tree.test.cjs`; `render.cjs` takes the menu and undo shots.

## Code map

- `internal/menubar/connections.go`: the grant presentation and the
  actions.
- `internal/menubar/web/index.html`: `connectionCard`, `connectedAgents`;
  `connectedSection` with its ⋯ menu, undo row and footer (menubar.R65).
- `internal/menubar/controller.go`, `bridge.go`: `agent-remove` and
  `agent-unhide`.
