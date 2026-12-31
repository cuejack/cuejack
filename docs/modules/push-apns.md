# Push: key, sender and health

## Purpose

How the Mac holds its APNs key, keeps every secret out of text, talks to
Apple and reports the worker's health: key custody, secret carriers, the
HTTP/2 sender and the health line. Part of the push module; its purpose,
other rules and code map are in push.md.

## Rules

- push.R6: Key custody. `cuejack admin push-key` (cli.R92) checks the
  `.p8` file (one PEM block `PRIVATE KEY`, PKCS#8, P-256; key id and team
  id 10 characters of A-Z and 0-9) and writes it with its ids as one
  file, `<state>/push/apns.json`, with the Mac key's custody (relay.R1,
  `relay.KeyDir`): directory 0700 and file 0600 owned by the user, opened
  without following a link, checked before the read, replaced by one
  rename. A directory or file that fails a check is not used and not
  repaired. The key is in no source, fixture or ledger row. Tests:
  `TestKeyImportAndCustody`, `TestKeyRefusals`.
- push.R7: The key, the provider token (JWT) and a device token are in
  no log line, error, health field, status or row but the token's own
  column. A secret is unprintable by its type: a `Key` shows its id
  alone; a provider token and a device token are a `redact.Secret`
  wherever they are held (`Sender`, `Request`, `task.PushDevice`,
  `service.PushRegistration`), which shows `[secret]` or an address for
  every verb and encoding, by value and by pointer, also as an
  unexported field; only `Reveal` gives the text, at the request, the
  ledger write and nowhere else. An answer of Apple is untrusted text: a
  reason is kept only when it is one of Apple's documented codes, an
  `apns-id` only when it is a UUID, so an answer cannot carry the
  request's token into a log, the health or a retry row. A refusal of a
  key file is fixed words; a send without an answer keeps only the
  error's class (`redact.Cause`). Tests: `TestKeyNeverFormatsItsSecret`,
  `TestSecretCarriersNeverFormatTheirSecret`,
  `TestAnswerCannotReflectTheToken`, `TestNoSecretInLogsHealthOrRows`,
  `TestSendWithoutAnAnswer`, `TestKeyRefusals`.
- push.R8: The sender (`push.Sender`): one HTTP/2 POST to
  `/3/device/<token>` on `api.push.apple.com` (`api.sandbox.push.apple.com`
  for a sandbox token) with the standard library, through the
  environment's proxy, within 10 s. The client follows no redirect: only
  the answer to the POST itself counts. The provider token is ES256 over
  the key id and the team id, used for 50 minutes; Apple's
  `ExpiredProviderToken` makes a new one for one more try only when the
  old one is 20 minutes old. Answers: 200 is sent; 410, and 400
  `BadDeviceToken` or `DeviceTokenNotForTopic`, end the device token; 403
  is the key's; 429, 5xx, a redirect and no answer can pass later; any
  other is final for the row. At most 4 KiB of an answer is read. Tests:
  `TestSendOverHTTP2`, `TestProviderTokenLife`, `TestAnswerClasses`,
  `TestRedirectIsNotSent`, `TestSendWithoutAnAnswer`.
- push.R12: Health (`RuntimeHealth.push`, cli.R93): `state` is `ready`,
  `no key`, `key refused` (with Apple's reason code) or `key unreadable`
  (with the failed check), the id of the key the worker holds, the count
  of devices that take pushes, the last send Apple took and the last
  one that did not pass, in fixed words and codes. A reload answers
  `loaded` only for a read of the key file that began after the reload
  was asked: requests are numbered, a read serves the requests made
  before it began, and a read that was under way (and may have read the
  file as it was) acknowledges nothing newer. Within 3 s without such a
  read it answers not loaded, with the key id and state the worker
  still holds, and never claims the new key (cli.R92). A device
  reads its own state with `push.state` (rc.R241). Tests:
  `TestRefusedKeyHoldsTheRows`, `TestReloadSaysWhetherTheKeyWasRead`,
  `TestReloadIsNotAcknowledgedByAnOlderRead`,
  `TestNoSecretInLogsHealthOrRows`.

## Code map

- `internal/push/key.go`: `ParseKey`, `ImportKey`, `LoadKey`, `Key`.
- `internal/push/sender.go`: `Sender`, `Request`, `Result`, `classify`.
- `internal/push/worker.go`: `Worker` (`Run`, `step`, `send`, `replied`).
- `internal/redact/secret.go`: `Secret` (R7).
- `internal/service/push.go`: `RegisterPush`, `UnregisterPush`,
  `PushState`, `ReloadPush`, `PushHealth`, `PushMachine`.
- Tests use a generated P-256 key and a fake APNs HTTP/2 server
  (`internal/push/apns_test.go`); no test calls Apple.
