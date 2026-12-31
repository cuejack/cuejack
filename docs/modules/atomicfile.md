# Atomicfile

## Purpose

The one way Cuejack replaces a whole small file: a reader sees the old
content or the new, never part of one, and a crash after the call
returns keeps the new content. A stdlib-only package with one fsync
policy; callers choose the mode. It owns no paths and no format.

## Rules

- atomicfile.R1: `Write(path, data, mode)` writes a temporary file
  (`.<name>.<random>`) in path's directory, sets mode, syncs it, renames
  it over path and syncs the directory. The directory must exist. The
  mode is set also over an existing file of another mode. Callers: the
  host spec, profiles (R3), `admin profile`, the Claude plugin files
  (0644), the Codex hosted wrapper (0700), the start file, machine
  pairing files, service units, worktree setup files. `SyncDir` is the
  one directory sync. Test: `TestWriteReplacesWithMode`.
- atomicfile.R2: The rename is the commit. The directory is opened
  before it, so every failure before the rename (the directory, the
  temporary file, R3's check, the rename itself) leaves path as it was.
  After the rename only the directory sync can fail: the error is
  `ErrNotDurable` (it wraps the cause), path holds the new content, and
  a crash may still bring the old back. A caller that reports whether
  it wrote says it wrote: `host.UpdateProfiles` (wrote with the error;
  the service logs it and returns the new digest, `setup` prints a
  warning) and the service unit writes (`Install` applies the unit and
  returns the error, supervisor.R4). The other callers return the error,
  whose text says the file is in place; a retry of each writes the same
  content again. The temporary file is removed in every case. Tests:
  `TestWriteFailureKeepsOld`, `TestWriteDirectoryFailures`,
  `TestUpdateProfilesNotDurableIsWritten`,
  `TestInstallAppliesANotDurableUnit`.
- atomicfile.R3: `WriteChecked` calls a check after the temporary file
  is synced and just before the rename; an error from it leaves path as
  it was and is returned. `host.UpdateProfiles` uses it so its last
  read of the file stays one system call before the rename (host.R42).
  Test: `TestWriteCheckedRefusal`.

Kept apart, with their reasons: Codex `integrate` stages a config and
a backup and links them (a link never replaces a file that appeared
since, codex-config); the relay key is linked for the same reason;
the shared skill writes through an `os.Root` that confines it to the
skill directory; the adapter store replaces symlinks, not files.
- atomicfile.R4: `ReadRegular` reads one of Cuejack's own small files (the plugin
  files, a set's manifests): a pipe, a device or more than 4 MiB is an error at once.
  Test: `TestPartsFollowAnUpgrade`.

## Code map

`internal/atomicfile/atomicfile.go` (R1-R3).
