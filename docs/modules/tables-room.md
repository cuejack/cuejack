# Tables: the room at the relay

## Purpose

How a table reaches its players through its room at Cuejack's relay:
the room's channel count, its secret, its life, the relay setting, and
how a player that missed the host's end keeps trying. Part of the tables
module; its purpose, other rules and code map are in tables.md.

## Rules

- table.R29: The room counts each channel from its handshake until its
  handler returned and its transport ended, so break-up's wait covers
  a link that a kick, leave or replacement ended just before (it still
  sends its own `end`) and a hello or join read before the delete (it
  gets its refusal). Test: `TestBreakUpAnswersAHelloInFlight`.
- table.R20: The room secret. A hosted table's room secret is
  HMAC-SHA256 under the owner key of the label `cuejack-table-room/v1`,
  a zero byte and the table id, base64url (43 characters); its room id
  is the SHA-256 (hex) of the secret's text, which the relay checks
  (relay.R61). The secret is derived, never stored, and sent only to the
  relay to prove the room; codes carry the room id. Only the owner key's
  holder can derive it, and the table id is random, so room ids do not
  repeat. Tests: `TestRoomSecret`, `TestTablesThroughTheDaemon`.
- table.R21: The room's life is the table's. While the daemon runs, the
  host keeps one room socket per hosted table open (opened at the start
  and at `table create`), and after a drop opens it again with the
  backoff of table.R11 (at least a refusal's `Retry-After`, up to 15
  minutes). Nothing else opens or ends a room: the break-up (table.R8)
  closes it, and once the table row is gone Cuejack never derives its
  secret again. `table create` waits up to 10 s for the first open and
  shows the room's state; `table show` on the host shows it ("room at the
  relay"). The relay stores nothing of a room (relay.R62); a kick ends
  only that player's channel. Tests: `TestRoomClosesWithTheTable`,
  `TestHostAway`, `TestTablesThroughTheDaemon`, `TestTableCommands`.
- table.R22: The relay. Hosting needs no setup: the rooms and the codes
  use the relay setting (`Settings.Relay()`, local.R54, read at each
  use), whose default is Cuejack's public relay (the open room path
  needs no route); `table list` shows it. A player needs no setting: it
  dials the relay that the code names. Tests point the default at a
  local relay, and no test reaches the public one. Tests:
  `TestDefaultRelay`, `TestTableCommands`, `TestTablesThroughTheDaemon`.
- table.R23: A player that missed the host's end keeps trying. A relay's
  refusal (`host away`) or a dropped link is never an end: the player
  keeps its copy, retries with backoff and shows the host away. It
  forgets the table (its copy, seats, messages and their notices, as
  table.R8) at the table's known end, or after 30 days without
  authenticated contact with the host, whichever comes first. The last
  contact is `contact_at` on the copy, written at each welcome and at most
  hourly while a link stays connected; a copy without it counts from its
  creation. So a player offline at a close, or whose final `end` was lost,
  learns of it only at the table's end or after 30 idle days. The idle
  forget skips a connected link and is a compare-and-delete: one
  transaction deletes the copy only while its `contact_at` is still the
  value the sweep read, and a welcome records the contact before its link
  counts as connected, so a reconnect since the sweep's read keeps the
  table. Tests: `TestOfflinePlayerAfterAClose`, `TestLostFinalEnd`,
  `TestStaleSweepAfterAReconnect`.

## Code map

- `internal/table/room.go`: the rooms (table.R20, table.R21), the
  relay setting, the shared backoff, the channel handler of the room's
  socket (`connector.ServeRoom`, relay.R67).
- `internal/table/player.go`: player links, backoff, preview, join,
  leave, the deletion of a copy.
- `internal/table/host.go`: admission, host links, roster.
