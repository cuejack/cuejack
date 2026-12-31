# Roster: list placement

## Purpose

The owner's four-section list uses existing roster identity and observation.
It adds no ledger state or lifecycle transition.

## Rules

- roster.R46: Git sessions and explicit directory/worktree workspaces
  appear in Workspaces. Every other session appears in the flat Lobby,
  including configuration and temporary folders and absent directories.
  Test: `TestStatusListPlacement`.
- roster.R47: A plugin's no-project label identifies a Lobby chat without
  teaching the core a harness name. Its raw cwd remains in detail data.
  Current Git evidence and explicit workspace records override the hint;
  project rows keep their branch and do not get a chat caption.
  Tests: `TestStatusListPlacement`, `TestStatusGitInChatRoot`,
  `TestStatusGitInitAfterRegistration`.
- roster.R48: Placement does not change status, identity, liveness, end
  evidence or Forget authority. Stopped rows keep their group's disclosure;
  unverifiable workspace rows stay in their workspace.
  Tests: `TestListSections`, `TestStatusListPlacement`.

## Code map

- `internal/service/status.go`: workspace placement fields.
- `internal/ownerview/presentation.go`: shared Lobby projection.
