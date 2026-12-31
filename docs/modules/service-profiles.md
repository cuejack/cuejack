# Service: profile writes

## Purpose

Creating, changing and removing profiles and providers entries through
the daemon (decision "Packaging scope", amended by the owner 2026-10-22: one
CLI for people and agents). Part of the service
module; the listing is service.R12, the file and its reloads are
host.R42, host.R47 and host.R49.

## Rules

- service.R56: `CreateProfile`, `EditProfile` and `RemoveProfile` write
  the daemon's profiles file through `ProfilesFile.Update` (host.R42,
  host.R47), so each write is in effect when it answers, with the digest
  the daemon runs with. One set of fields serves everyone: `purpose`,
  `provider`, `model`, `effort`, `mode`, `speed`, `keepSession`,
  `adapter` (command, env), `path`, `config` and `autoAllow` (given, it
  replaces the list; host.R93). An empty field is not
  changed; `unset` removes a key (not `purpose`, which is required).
  Other keys (`permissions`, `worktreeRoot`) stay hand edits
  and a write keeps them as written (host.R49). They run on the owner
  socket only; the agent socket answers `permission_denied`.
  There is no check per field or per author. A create of an existing name
  is `conflict`, a change or removal of a missing profile `not_found`, an
  unknown provider `invalid_argument`, a file changed by hand during the
  write `conflict` (`ErrProfilesChanged`, never overwritten). A daemon
  given its configuration in memory answers `unavailable`.
  Tests: `TestProfileWrites`, `TestProfileCommandsThroughTheDaemon`.
- service.R57: A created or changed profile is checked as delegate
  checks a call that names it and nothing else (host.R19): the file must
  load, so the profile's values lie in its provider entry's lists, and
  `Resolve` must pass, so the mode it runs in (its own, else the default
  mode) lies in the owner's modes, the way delegate checks a
  high-permission mode. A profile without an adapter takes its provider
  entry's. A failure is `invalid_argument` naming it, and the file stays
  as it was. The checks run on the file as written, under its lock.
  Tests: `TestProfileWrites`, `TestProviderWrites`.
- service.R58: `SetProvider` and `RemoveProvider` write a providers
  entry on the owner socket, as service.R56: its `adapter`, `path`,
  default `model`, `effort`, `speed` and the limits `models`, `efforts`,
  `modes`; `unset` removes keys; a change of a missing entry creates it.
  The provider must be a hosted plugin's. The file must load afterwards,
  so a limit that would leave a profile outside it is refused and the
  file stays. `Providers` shows the profiles as before, and
  `profilesError` when the file as it is now does not load. Tests:
  `TestProviderWrites`, `TestProfileWrites`.

## Code map

`internal/service/profilewrites.go`: the write operations, the key sets,
`checkProfile` and the error mapping. The routes are `POST
/v1/profiles`, `PATCH /v1/profiles/{name}`, `POST
/v1/profiles/{name}/remove`, `PATCH /v1/providers/{name}` and `POST
/v1/providers/{name}/remove` (internal/local/api.go); the owner socket
alone accepts them.
