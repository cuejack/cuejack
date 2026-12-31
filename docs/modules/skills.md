# Shared skill installation

## Purpose

The single installed Cuejack skill, shared by all harness integrations. Its
text has one embedded source in integrations/skill; harness packages supply
absolute integration-use identities and personal-link paths.

## Rules

- skills.R1: HOME selects `.agents/skills/cuejack`, independent of harness
  config roots. Only a real directory with a regular, valid version-1
  `.cuejack-managed-files.json` is managed. An unmarked directory (even
  empty), file or symlink is foreign and stays unchanged. The marker lists
  managed basenames and their SHA-256 values. It is written first, so a
  partial install remains owned; removal deletes listed files first and the
  marker last, then the directory only if empty. Extra files stay. Tests:
  `TestForeignPathsAndMarkerRecovery`.
- skills.R2: The marker's optional `uses` map records absolute Codex config
  paths and Claude personal-link paths. Installation acquires its use,
  including when text is current; removal releases only its use. Other uses
  retain the copy; the last release removes managed files. Records are
  explicit: manually deleting harness config does not release one, so run
  `integrate <client> --remove` with the same root. A stable advisory lock
  in the skills parent serializes edits; a concurrent mutation fails with a
  retry message. The lock stays after removal. Tests:
  `TestSharedUseRemovalOrder`, `TestSkillUseLockAndPinnedDirectory`.
- skills.R3: Updates and removal use a pinned directory handle, validated
  against the inspected real directory. Managed file writes stage and sync
  within that handle before rename; file links cannot redirect writes or
  deletion to another directory. Non-regular SKILL.md is outdated without
  being opened; a symlinked marker is foreign. Tests:
  `TestSkillUseLockAndPinnedDirectory`, `TestForeignPathsAndMarkerRecovery`.
- skills.R4: A Claude link is owned only when its stored symlink target is
  exactly the intended absolute shared path. Relative or differently spelled
  targets, links elsewhere, files and real directories are foreign. An owned
  dangling link or link to an outdated target is outdated. Creating a link
  never replaces an occupied location; removal unlinks only an owned link.
  Tests: `TestLinkExactTargetAndRemoval`.

- skills.R8: `Refresh` brings the skill to this build only when its text is what the
  manifest says that Cuejack wrote; another text is `ErrChanged` and stays. A link,
  or a folder without the mark, is not ours: `Absent`. It writes the
  text first, then the manifest: a stop between them leaves this build's text, and the
  next build's skill then waits for Update. It adds no use. A read takes a regular file of at most
  1 MiB. Test: `TestPartsFollowAnUpgrade`.

## Code map

`internal/harness/skills/install.go`, `internal/harness/skills/lock.go`,
`integrations/skill/embed.go`.
