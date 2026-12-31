# Menu bar: Tables

## Purpose

The Tables section of the popover's Workspaces page: this Mac's tables from the status (rc.R90), New
and Join on the section's
header, and a table that opens to its newest message with Invite, Seat
an agent and Close (host) or Leave (player). Writes go through the owner
socket's table routes (local.R49). Part of the menubar module.

## Rules

- menubar.R51: Tables follows Other while this Mac is selected
  (R43), with New and Join even when empty. Typed count/host/link/expiry
  forms follow R87. Seat offers this Mac's live sessions not seated yet.
  Tests: `TestPresentTables`, `TestWebTablesSection`.

- menubar.R52: Actions. `table-create` (a name of at most 160 bytes on
  one line, a duration: 0 durable, else 1 h, 1 d, 7 d or 30 d) and
  `table-join` (a code) use the account's name (rc.R90); without one the
  error names the CLI's `--as`. Join previews first and joins only after
  a yes to the question that shows the table, its host, the host key in
  blocks of four, who is there, its end and what the table sees. Close
  (host) and Leave (player) read the table again, refuse a changed role
  and ask (menubar.R255); a leave whose host was not told says so. Seat names
  the table and a session handle. Tests: `TestTableActionValidation`,
  `TestTableActionsReviewFirst`, `TestGroupFingerprint`, `TestWebTablesSection`.
- menubar.R53: Invite makes a one-time 24-hour invitation. QR and
  Copy lead; Show code contains the selectable text until Done or expiry.
  Tests: `TestTableActionsReviewFirst`, `TestWebTablesSection`.

## Code map

- `internal/ownerview/tables.go`: the presentation.
- `internal/menubar/tables.go`: the actions and the invitation view.
- `internal/menubar/web/index.html`: `tablesSection`.
