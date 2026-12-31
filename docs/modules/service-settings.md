# Service: owner settings

## Purpose

The settings view for the native RC channel. The stored Settings API and PATCH
stay unchanged. Also the owner's
per-pairing direct addresses, a This Mac value that is not a setting.

## Rules

- service.R83: `OwnerSettings` is owner only and returns `revision` and
  `fields`, each with `class` ("Owner" or "This Mac") and `stored`, the
  effective stored value including defaults. Start fields also have
  `running`, the value read when this daemon started, and
  `appliesAfterRestart` when these values differ. The daemon fixes that
  snapshot before it serves; writes and merges do not replace it.
  Start fields are the MCP and owner web ports, owner web hosts,
  federation listen/address, cloud ingress (with it on at the start, also the
  relay URL: only the ingress reads that at the start) and priceRefresh (service.R176). A service without a daemon snapshot answers running
  null (unknown). No runtime apply path is added. Tests:
  `TestSettingsFromDevice`, `TestOwnerSettingsView`.

- service.R99: Removed (service.R139): there is no notification mode.
- service.R100: Removed (task.R152): there is no notification mode to
  write.
- service.R139: Settings and OwnerSettings have no `notificationMode`
  field; a PATCH that names it is refused as an unknown field. Tests:
  `TestNoNotificationMode`, `TestSettingsFromDevice`.

- service.R149: `MachineAddress` (owner only; the agent socket is
  refused) reads or changes the direct addresses that the owner typed for
  a pairing, named by pairing name or id (federation.R70). `Add` is
  parsed by `federation.ParseAddress` and stored normalized (task.R172);
  an invalid one is `invalid_argument` with "An address is wss://host or
  wss://host:port, ... Nothing was changed.", and a ninth is `conflict`
  with "Machine NAME has 8 typed addresses, the most. Remove one first.
  Nothing was changed." `Remove` does not depend on the parser: it names
  a typed entry by its stored text, exactly, or by the normalized form
  of an address; a text that is neither is `invalid_argument` with "This
  is not an address and not a typed entry of the machine. ...". So an
  entry that an earlier parser stored and this one refuses (an IPv6
  address without brackets) leaves by its listed text, and a full set of
  them is repaired by calls that remove one and add a valid one. The
  answer is the typed list, `unusable` (the typed entries that are not
  addresses; no race tries them; `unusableAddresses` in the machine
  list) and the learned list (memory; empty before the first health read
  since the daemon started). They are stored with the pairing, not in the
  settings, so the owner settings sync (owner.R10) does not copy them to
  another Mac. Each typed entry is `{url, dial}` on the wire (dial
  omitted when none, service.R156); `unusable` lists `url` texts. Tests:
  `TestTypedAddressEndToEnd`, `TestMachineAddressCommand`,
  `TestLegacyTypedAddressLeaves`.
- service.R156: `MachineAddressRequest.Dial` is the IP that `Add` connects
  to (federation.R77). It is parsed by `federation.ParseDial` and stored
  in its canonical form; refused with `invalid_argument` and "Nothing was
  changed.": a dial IP without `Add` ("A dial IP needs the address that
  dials it. ..."), one that is not an IP literal ("A dial IP is one IPv4
  address (100.64.0.1) or one IPv6 address without brackets (fd7a::1),
  ..."), and one for a `ws://` address ("Only a wss:// address can have a
  dial IP."). An `Add` that is listed gets this pin in place of its own,
  and without `Dial` loses it (task.R189); the answer's `pinChange` `{url,
  from, to}` says which pin was replaced or removed (`to` empty), and is
  absent when none was; it compares with the list as read before the
  write, so a concurrent owner write can make `from` stale (the write
  itself is one transaction). An add whose host is already typed under
  another URL is `conflict` with "Machine NAME has URL for this host. One
  address per host: remove it first. Nothing was changed."
  (federation.R77). Tests: `TestMachineAddressPin`,
  `TestMachineAddressOneHost`, `TestMachineAddressCommand`.
- service.R157: Dial hints in the service (federation.R78, R79).
  `Federation.Hints` is the daemon's `DialHints`, made only when it
  advertises routes; `FederationHealth` reads it without waiting.
  `link` gives each health answer's routes and hints to the pairing's
  learned set together, so a hint never outlives its route. The hints
  are not stored and not shown: `machine address` and `machine list`
  list learned URLs as before. Tests: `TestDialHintsEndToEnd`.
- service.R194: `SettingsPatch.HostedLeaveOut` replaces a provider's
  leave-out list (harness-leave-out.md). Only the owner changes it. The
  provider's plugin must implement `harness.LeavesOut` (else
  InvalidArgument, which says a generic ACP profile has no provider); the
  neutral check and the plugin's `CheckLeaveOut` decide its entries; a
  name the harness lacks is accepted. The list is stored sorted; an empty
  one removes the entry. Tests: `TestLeaveOutSetting`,
  `TestLeaveOutRefusedWithoutTheCapability`.
- service.R195: The names are the owner's setup: the owner, the executor of
  the session (harness.R81) and the originator in its own task and context
  views see them. An agent's `Settings` read has no `hostedLeaveOut`, and
  the roster (`agents`) has no field for them. Only the
  owner changes the list. Tests: `TestLeaveOutSetting`,
  `TestLeaveOutNamesStayWithTheOwner`.
- service.R196: A context's options carry `leftOut`, what the session's
  last adapter start did with the list, from the host's record
  (harness.R82) kept as typed state in the session's config: `applied`
  and `notApplied` (each entry with its reason). It shows in the task
  view and its options line ("left out by the owner: ...; not left out:
  ..."), the context view and a remote originator's task detail; none
  before the first start, so the delegate answer has none. A change of
  the owner's list shows after the next adapter start, never while the
  adapter that applied the old list runs. Tests:
  `TestLeftOutOnOptions`, `TestOwnerLeaveOutReachesTheSession`,
  `TestCodexEntriesNotAppliedAreStated`, `TestNounVerbCommands`.
- service.R197: The ledger stores each provider's list as an owner entry
  `hostedLeaveOut/PROVIDER` (owner.R10), opaque: only its shape is
  checked, a JSON object of at most 16 KiB, at a local write and at a
  sync, and it syncs, conflicts and resolves like the other owner
  settings ("Left out of hosted PROVIDER sessions"). No ledger step.
  Tests: `TestLeaveOutShape`, `TestOwnerSettingsRoundTrip`,
  `TestLeaveOutSetting`.
- service.R206: The owner's `Settings` read (and the answer of a change)
  carries `leaveOutNotApplied`: per provider, each entry that the last
  adapter start of an open session on this Mac (at most 512, the newest)
  did not apply, with its reason, each once. It is a fact of this Mac's
  sessions, not a setting: the owner settings view leaves it out, and an
  agent's read has none. Tests: `TestCodexEntriesNotAppliedAreStated`,
  `TestLeaveOutSetting`, `TestLeaveOutRows`.

## Code map

`internal/service/settings.go`: the classes, defaults and running snapshot;
`internal/local/server.go` fixes the snapshot from the startup settings;
`internal/rc/channel.go` serves settings.get and settings.update;
`internal/service/machineaddress.go`: `MachineAddress`.
`internal/service/leaveout.go`: the leave-out patch and `leftOut`;
`internal/task/owner_settings.go`: its shape; the task and context reads
(`internal/task/store.go`, `activity.go`) read the session's `leftOut`;
`internal/task/leaveout.go`: the open sessions' results.
