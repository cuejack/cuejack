# Popover presentation: pairing and remote control

## Purpose

How the popover shows remote control: the direct address, Pair a
device, the paired notification and the revoke of a paired device. Part
of the menu bar module; its purpose, other rules and code map are in
menubar-presentation.md.

## Rules

- menubar.R18: Pairing gets one notification item (`paired:<id>`,
  "NAME is paired", Revoke…) under menubar.R4's quiet-baseline policy.
  Home confirmation and Settings devices follow menubar.R85; destructive
  revocation follows R48. Tests: `TestPolicyTellsPairedDeviceOnce`,
  `TestPairedDevicesSettings`.
- menubar.R46: Settings › Macs and phones shows the direct address, read
  only: the first `ownerWebHosts` entry that is not loopback while `ownerWebPort` is set
  (rc.R1, rc.R2), which a paired device's app reaches through the HTTPS
  proxy. With no port or no host the row is not there, since the
  loopback address does not reach a phone. The model carries it as
  `directAddress`; the popover opens no page and has no action for it.
  Tests: `TestDirectAddressFromTheSettings`, `TestWebRestyledRows`.
- menubar.R47: Pair a device (with the phone app only, menubar.R288) makes a
  code at once (rc.R30, rc.R46): one
  button, no name field; the action `enroll` takes no argument, since
  the device sends its own name. With the code, one quiet line names the
  relay that the code names and says that the content is end-to-end encrypted
  ("Through relay.cuejack.dev, end-to-end encrypted"; the host comes with the
  enrollment); a code without a relay has no such line. Tests:
  `TestPairingFromMenuBar`, `TestWebPairingView`.
- menubar.R266: No code. When the Mac has no route for a phone (rc.R418), the
  row shows the daemon's line with a warning icon in place of its caption,
  and its button is Retry (the same `enroll`); a new code clears it. The
  model carries it as `pairingError`. Tests: `TestPairingFromMenuBar`,
  `TestWebPairingView`.
- menubar.R48: Revoke a paired device. Its Settings row's Revoke posts
  `device-revoke` with the id. Its notification (category `paired`)
  offers "Revoke…" (UserNotifications action, foreground); choosing it
  opens the popover, under the ear or the menu bar when the icon is hidden
  (menubar.R252), and asks for the same `device-revoke`
  (`NotificationAction`). When the popover does not show all the same it is
  refused: nothing is asked or armed, and the page says so when it next opens;
  the device row's Revoke still works. A merged notification offers none, since it
  names more than one cause. Either way the controller reads the device
  list again, acts only on a device still paired, and revokes it only
  after the owner's yes to a question (menubar.R255) with its name and pairing
  time, which says that its next request is refused. Tests: `TestRevokeFromMenuBar`,
  `TestNotificationRevokeAction`, `TestNotificationActionWithoutAPopover`, `TestRevokeFromANotification`, `TestWebMachineSections`,
  `TestPolicyTellsPairedDeviceOnce`.

## Code map

- `internal/menubar/web.go`, `web/index.html`: embedded page and row details.
- `internal/menubar/controller.go`: the `enroll` and `device-revoke` actions.
- `internal/menubar/notifications.go`: `NotificationAction`.
