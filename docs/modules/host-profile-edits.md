# Host: profile reloads and entry edits

## Purpose

How the daemon keeps its profiles file in effect while it runs, and the
file-level edit of one profile or providers entry. Part of the host module; the
file's format, its loader and the revision-checked write (host.R42) are in
host-profiles.md. The writes
through the daemon are the service's (service.R56-R58).

## Rules

- host.R47: The daemon's profiles file is a `ProfilesFile`: the
  configuration it loaded last, with the providers' seeds. Each read
  (`Config`, once per service operation, health too) compares the file's
  digest and loads it again when it differs, so any content change is
  seen, also an in-place rewrite of the same size and modification time.
  The daemon's own write (`Update`) loads the result before it returns. A
  file that does not load leaves the last configuration in effect, and
  `Err` says why (logged once per new error) until it loads again; the
  same broken bytes are not parsed twice. The default
  `<state>/profiles.json` may be missing, at start and later (an empty
  configuration, digest `none`); a `--profiles` file must exist, so its
  removal is an error that keeps the last configuration. A session keeps
  its delegation's snapshot (task.R28), so a reload changes only new
  delegations; discovery reads the configuration now. Health shows the
  loaded digest and `profilesReload` (setup.R7). A changed providers
  entry makes its discovery catalog stale (discovery.R2).
  Tests: `TestProfilesFileReloads`,
  `TestProfileCommandsThroughTheDaemon`, `TestProfileWrites`,
  `TestChangedLaunchConfigurationRefreshes`,
  `TestSetupDoesNotRestartForABrokenFile`,
  `TestSetupNeverRestartsADaemonThatReloads`.
- host.R84: The file is one JSON document: a second document or any
  bytes after the first are refused. A failed load is a
  `ConfigError` with a stage (`decode`, `check`) and a class in fixed
  words. `check`: `invalid content`. `decode`: `unknown key`, `more than
  one document`, else `redact.Cause` of the decoder's error (`decode
  error` for bad syntax or a wrong type, `truncated` for a cut document,
  `closed` for an empty file, else the error's Go type). A read failure
  keeps its operation and errno. The
  reload's log line is `redact.Cause` of it, so it never holds the file's
  text (a key's name, a value). `Err`, the explicit operations
  (`UpdateProfiles`, the providers list) and the start failure keep the
  detailed text for their caller. Parsing stays strict and the last good
  configuration stays. Test: `TestProfilesReloadLogKeepsNoFileText`.
- host.R49: `ChangeProfile` and `ChangeProvider` apply one `EntryChange`
  to a profiles file: create, change (Set gives keys their JSON values,
  Unset removes keys) or remove one profile by name or one providers
  entry by provider. Every other key, entry and profile stays as
  written; the JSON is indented again. A create of an existing profile
  is `ErrProfileExists`, a change of a missing one `ErrNoProfile`, a
  removal of a missing providers entry `ErrNoProvider` (a change of one
  creates it). A file that is not a JSON object is refused. The loader
  matches keys in any case, but an edit matches them exactly, so it
  refuses a file with a known key (the root's `providers` and
  `profiles`, a profile's or a providers entry's fields) in another
  spelling, naming the key and saying to rename it by hand: else an
  edit would add the key a second time and the loader would keep one of
  the two, losing entries.
  The result is not loaded here: `UpdateProfiles` loads it. Tests:
  `TestChangeProfileKeepsTheRest`, `TestChangeRefusesKeysInAnotherCase`.

- host.R93: `autoAllow` names the tools whose permission requests a
  profile's sessions answer `allow_once` without asking; it matches only
  the tool name the adapter sends (host.R13 in host.md), never a title.
  Each entry is one exact name, 1 to 128 printable bytes without a space
  or `*` (there is no pattern), listed once, at most 32: a load refuses
  another list. So a list allows only the names the owner wrote; a
  provider's plugin adds only its bridge tools (`BridgeTools`). Profile
  create and edit set it on the owner socket (service.R56); an edit
  replaces the whole list, `unset autoAllow` removes it. The listing
  shows it (service `Profile.autoAllow`, cli.R112, setup.md). Tests:
  `TestProfileCommandsThroughTheDaemon`, `TestGenericProfileDoor`.
- host.R99: A profile's name may be a provider's name, its own provider's
  or another's (a generic profile named like a provider). The two never
  mix: a call names `profile` or `provider`, and
  each is looked up only among its own kind; a delegation by provider
  stores no profile name (its context's profile is empty), so a profile
  of that name never takes its sessions' settings or enablement; an open
  context keeps its snapshot (task.R28). Naming both resolves only when
  the profile is for that provider. A generic profile becomes its
  provider's in one edit that sets `provider` and unsets `adapter` (for a
  provider that is its own adapter, R95 refuses the command, and the
  file stays); the generic `agy` profile becomes provider
  `antigravity`'s so (antigravity.md). Test:
  `TestSwitchFromTheGenericProfile`.

## Code map

- `internal/host/profilesfile.go`: `ProfilesFile` (host.R47) beside
  `UpdateProfiles` (host.R42).
- `internal/host/profile.go`: `checkAutoAllow` (host.R93).
- `internal/host/profileedit.go`: `EntryChange`, `ChangeProfile`,
  `ChangeProvider` (host.R49).
- `internal/host/provider.go`: `ParseConfig`, the loader of bytes.
- The daemon: `serveProfiles` (internal/cli/admin.go) opens the file;
  `local.Options.Profiles` gives it to the service and discovery.
