# Relay: the rooms this machine hosts

## Purpose

The daemon's keeper of its rooms at the relay (decision "2026-12-23 — The
phone uses the Mac's room at the relay"): the room of its phones and the
federation room. One type, `hostedRoom`, does the job for both: it opens a
room while this machine needs it and closes it after. A room needs no entry
at the relay (relay-rooms.md), so a fresh Mac pairs a phone with no setting,
login or restart. Part of the relay module; tables keep one room per table
with their own runtime (table.R21).

## Rules

- relay.R119: The keeper. `hostedRoom` reads whether its room is needed and
  the relay setting at its start, at each `Wake` and every minute, and has the
  room open (`connector.KeepRoom`, relay.R85) at that relay, or closed. A
  changed relay setting moves the room with no restart. What it cannot read
  changes nothing: a room that nothing needs closes also when the setting
  cannot be read, and the federation path of the direct listener follows the
  need alone. An attempt that ends is first no longer the current one, then an
  open socket drains or a dial in progress ends, and the next attempt dials
  after that end. The secret is HMAC-SHA256 under the Mac key of the room's
  label, and the room id its SHA-256: derived, never stored. The federation
  room's need is federation.R38. Tests: `TestPhoneRoomOfAFreshMac`,
  `TestEnrollNeedsTheRelay`, `TestFederationDropAndReconnect`,
  `TestRoomRetiredBeforeItDrains`, `TestRoomReadFails`.
- relay.R120: The phones' room. Its label is `cuejack-phone-room/v1` and its
  handler the RC server that also serves the direct listener. It is needed
  while a device that is not revoked or a live pairing code is in the ledger
  (`Store.PhonesHosted`, one statement: a code becomes a device in one
  transaction); a code, a pairing, a revocation, a purge and a change of the
  relay setting wake it, and an expired code is seen within a minute. So it
  closes when the last device is revoked and no code lives. The revoked device
  hears it first (rc.R54): its channel ends before the room does. A phone that
  was away when the last device was revoked gets `host away`, not the refusal.
  Tests: `TestPhoneRoomOfAFreshMac`, `TestRevokedPhoneRefusedInTheRoom`,
  `TestPhonesHostedAcrossAPairing`, `TestPairingWakesTheRoom`.
- relay.R121: A room for a new code. `Open` holds the room as needed, dials
  now when the last dial failed, and waits until the host socket is up at the
  relay that the setting names then, for at most 8 s from the call (below the
  owner socket's 10 s write bound). The first failed dial ends the wait. The
  caller lets go only after it stored what needs the room. The keeper decides
  to close under the lock that the holds are counted under, and not when a
  wake came since its read, so a caller that comes first keeps the room and
  one that comes later gets the next attempt. Tests:
  `TestPhoneRoomOfAFreshMac`, `TestEnrollNeedsTheRelay`, `TestPairingText`,
  `TestRoomHeldAtTheDecision`, `TestOpenFollowsTheSetting`, `TestOpenBound`.
- relay.R122: Strangers in a room. A room id is no secret: the relay and
  every device that ever had it know it. A stranger's hello is refused by
  the Mac (reject 2) and its socket ends at once. While a pairing code lives,
  an unknown key may open a channel, but only to pair with that code
  (rc.R54). So a stranger gets no data and cannot act. A silent socket holds one of the room's 48 places until it
  closes or the host socket ends (at most 24 h, relay.R63). While strangers
  hold all 48, live phones go on, and a phone that dials gets 503 `room full`
  with `Retry-After: 5`; a socket of theirs that ends frees its place. The
  direct route is not affected. The federation room and a table's room
  answer the same way, by the same code; there is no rule only for phones.
  Test: `TestStrangersFillTheRoom`.

## Code map

- `internal/local/hosted.go`: `hostedRoom`; `internal/local/server.go` makes
  the two rooms and gives the phones' to the service (`SetPhones`).
- `internal/service/pairing.go`: `Phones`, `openPhoneRoom`, the relay's
  failure as one line (rc.R418).
- `internal/task/devices.go`: `PhonesHosted`.
