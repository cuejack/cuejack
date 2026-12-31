# Remote Control: connected agents

## Purpose

Connected agents on the owner's phone: a connection request in Need you, the
scope sheet, and Settings › Connected agents. A connected agent is an app
grant to a Mac's MCP endpoint, however its credential was made. Part of
the rc module; the server side is remote-oauth.md, the menu bar's side
menubar-connections.md.

## Rules

### The Mac's side

- rc.R98: The view (status.read) carries `connections`, the waiting
  connection requests (remote.R18), a list never null, and `cloudURL`
  while the endpoint is open beyond this Mac. Calls (rc.R56):
  `connection.decide` (`code`, `approve`, `allMacs`, `risky`),
  `grant.list`, `grant.scope` (`id`, `allMacs`, `risky`) and
  `grant.revoke` (`id`), each the owner's operation through `rc.Owner`
  (remote.R23); unknown fields are 400, a code that waits for nothing
  404, a revoked grant's scope 409. Tests: `TestConnectionCalls`,
  `ConnectionsTests.calls`, `ContractTests.nativeChannel`.
- rc.R112: The view carries `connectedHidden`, the count of this Mac's
  hidden connected agents' handles (roster.R40), never null.
  `agent.remove` (`handle`) is the owner's remove of a connected agent's
  handle (roster.R40) through `rc.Owner`, at machine scope; unknown
  fields or no handle are 400, a handle not on the roster 404, a handle
  that is not a connected agent's 400. The answer is the agent view with
  `hidden` and `forgotAt`. `agent.unhide` (`handle`) is the owner's
  unhide (roster.R44), also of a stopped session: the same answers, and 409 for a handle that
  left. The app's side is rc.R113 and rc.R114. Tests:
  `TestRemoveConnectedAgent`, `ConnectionsTests.removeCalls`.

### The app's side

- rc.R99: The view's `connections` (waiting requests, oldest first) and
  `cloudURL` decode as none and "" when absent. Each request is a
  Need you item in the queue's age order and counts in the tab's badge
  and the Workspaces banner ("N connections"). Its card: "New
  connection", "CLIENT wants to use Cuejack", "Code in the browser
  CODE", explicit scope controls and badges with consequences and capability
  help (R142), Deny and Approve. The default scope is all Macs and Let its agents decide.
  Tests: `ConnectionsTests.statusFields`, `ContractTests.nativeChannel`
  (CuejackKit), `ConnectionsModel.cardLines`.
- rc.R100: The scope sheet "What CLIENT can do" has two settings only:
  Risky steps (Ask me, Let its agents decide, Never ask; each with its
  meaning in one line: "Approvals go to you. No mode that skips them.",
  "Its executors ask; the agent answers. No mode that skips approvals.",
  "Its executors may skip approvals.") and Use all my
  Macs ("Off: only MAC, the Mac it connected to"), and Done. On a
  request it changes the scope that Approve sends; on a connected agent
  Done sends `grant.scope` only when the scope changed, and the sheet
  has Revoke…, which asks first. Test: `ConnectionsModel.grantLine`.
- rc.R101: Settings › Connected agents reads `grant.list` of each paired
  Mac (a section per Mac when there are several) and lists the grants
  that are not revoked, the last used first, then the newest: an
  initial, name, scope badges and last use ("not used"), with
  delivery diagnostics collapsed (R142). A tap
  opens the scope sheet; a swipe has Revoke…, which asks first. With
  `cloudURL` the section shows the URL with Copy, "Paste this URL into
  ChatGPT or another agent as a connector." and the footer "Relay:
  HOST"; without it "Not open to agents outside this Mac.". Every write
  (`connection.decide`, `grant.scope`, `grant.revoke`) is sent once
  (rc.R80): "Not sent: … Try again." when nothing left the phone; with
  no answer the app says the Mac may have done it and what to check.
  Tests: `ConnectionsModel.ordering`, `ConnectionsModel.relayHost`,
  `ConnectionsModel.failures`, `ConnectionsTests.calls`,
  `ConnectionsModel.grantLine` (CuejackKit),
  `ContractTests.nativeChannel`.
- rc.R113: Workspaces › Connected agents: a swipe left slides a row (one row
  open at a time; the section is no List, so a
  small custom swipe) and shows a 40 pt round glass button, a red
  gradient with a white ×, inside the row at its right ("Remove" to
  VoiceOver); a tap on it or a full swipe removes, with a light haptic.
  A long press has the system context menu "Remove from list"
  (destructive, ×) and "Open Manage" (Settings › Connected agents), and
  the row has the accessibility action "Remove from list". A remove is
  one `agent.remove`, sent once (rc.R80): the status stream then drops
  the row; a toast above the tab bar says "NAME hidden" with Undo for
  about 4 s; Undo is one `agent.unhide`. A failed remove or undo shows
  why in the toast's place ("Not sent: … Try again."; with no answer,
  the Mac may have done it). Tests: `AppBoundary.removeAndUndoConnected`,
  `ConnectionsTests.removeCalls` (CuejackKit), shots
  `17-connected-swipe` and `18-connected-undo`.
- rc.R114: The view's `connectedHidden` decodes as 0 when absent.
  The section shows when a shown Mac has a connected agent's row or
  hidden ones, so its header with Manage stays when every one is hidden;
  Manage carries the sum over the shown Macs as a compact badge. Tests:
  `ConnectionsModel.hiddenCountAndSection`,
  `ConnectionsTests.connectedHidden`, `RouteChannelTests.status`
  (CuejackKit).

## Code map

- the phone app's Connections.swift: the types
  and calls; `Models.swift`: the view's fields.
- the phone app's Connections.swift (model) and
  `ConnectionsView.swift` (the card, the scope sheet, Connected agents).
- the phone app's AppStore.swift: remove and undo
  (`removeConnected`, `undoRemove`); `SessionsView.swift`: the section's
  swipe, menu, footer and toast.
