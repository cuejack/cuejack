# Task ledger: refusals that name their cause

## Purpose

How the ledger says why it refuses a request as invalid: as typed causes
that the service turns into text (service.R231). Part of the task module;
its purpose, other rules and code map are in task.md.

## Rules

- task.R262: A delegate (and a swarm's), a message and a send that break
  a rule of a field the agent gave are refused with `task.Invalid`, which
  matches `ErrInvalid` and carries one `Cause` per broken field, in the
  order the check found them: the field by the name the tools use
  (`members[N].name` for a swarm member), the rule (missing, too long, too
  many, bad value, not absolute, not with another field, needs another
  field, differs from the context, the context has none, repeated), the
  value as given only for an id, a name, a path or a setting (never a
  brief, a text or file content), the context's value, and the measured
  size and its bound. A continuation compares each given provider,
  profile, cwd, worktree, base and workspace with its context and names
  every one that differs. A peer task's message text that is too long or
  has control characters is a cause with its size and the 16 KiB bound,
  never the text. A swarm's members are all expanded, also after a
  repeated name, so the finalizer is judged on every name; a member says
  its first repeat. Each member's own fields are checked first; a count
  out of range makes no names, and then repeats, the total and the
  finalizer are not judged. A field only Cuejack sets (a join, a snapshot, a receipt, a
  roster repository, an adjustment's `By` alone) stays a plain
  `ErrInvalid`, checked after the agent's fields. What is valid is
  unchanged. Tests: `TestDelegateIsIdempotent`,
  `TestExpandMembersNamesCountAndFinalizer`,
  `TestSwarmCallerAndFinalizerTalk`, `TestRefusalsNameEachCause`.

## Code map

`internal/task/invalid.go` (`Invalid`, `Cause`, `Rule`, `CausesOf`); the
checks are `Delegate.check` and `continuationCauses` in `store.go`,
`MessageIn.check` in `messages.go`, `SendIn.check` in `peers.go` and
`ExpandMembers` and `SwarmIn.check` in `swarm.go`.
