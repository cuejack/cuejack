# CLI: push

## Purpose

The owner's commands for push notifications to paired phones (push.md):
the import of the APNs auth key, and the push line of `service status`.
Part of the cli module; its purpose and other rules are in cli.md.

## Rules

- cli.R92: `admin push-key --file PATH.p8 --key-id ID --team-id ID
  [--topic BUNDLE]` (owner) imports the APNs auth key on this Mac. It
  opens the file without blocking, so a FIFO or another special file is
  refused at once, reads a regular file of at most 4 KiB, checks it and
  the ids, and writes the key with its ids under `<state>/push` with the
  Mac key's custody (push.R6); a second import replaces the first. Every
  refusal comes before a write and names the path or the rule, never the
  file's content. It then asks a running daemon to read the key
  (`POST /v1/push/reload`, owner socket only) and says what the daemon
  acknowledged (`loaded`, `keyId`, `state`; push.R12), never an earlier
  state: "The daemon uses it now." only when the daemon read the file
  after the import was asked (push.R12), holds this key id and is ready; "The daemon has not read the key yet. It still holds what it had. ..."
  when no read that began after the import has finished (it gives no
  reason: none is carried); the daemon's push state when
  it read the file and is not ready; "No daemon answered. It reads the
  key when it starts." It prints "APNs key ID imported (team T, topic
  B)." first and "Delete PATH now: Cuejack keeps its own copy." last,
  the key id and never the key, and does not delete or change the
  owner's file. JSON: `keyId`, `teamId`, `topic`, `daemon` (the
  acknowledgment). The topic's default is the app's bundle id. Tests:
  `TestAdminPushKey`, `TestPushReloadLine`,
  `TestPushKeySourceMustBeARegularFile`,
  `TestReloadIsNotAcknowledgedByAnOlderRead`,
  `TestReloadSaysWhetherTheKeyWasRead`.
- cli.R93: `service status` shows the push worker's health after the
  channels' lines (push.R12): `push: no key`; `push: ready (key ID), N
  devices`; `push: key refused by Apple (REASON), N devices`; `push: key
  not usable (CHECK), N devices`; then `, last sent TIME` and `; last
  error TIME: WHAT` when there is one. A daemon without a push worker
  has no push line. JSON: `runtime.push`. Test:
  `TestServiceStatusPushLine`.

## Code map

- `internal/cli/admin.go` (cli.md): `adminPushKey`, `readKeyFile`.
- `internal/cli/service.go` (cli-setup.md): `pushLine`.
