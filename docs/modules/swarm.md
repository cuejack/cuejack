# Swarm

## Purpose

A swarm is several executors on one task (decision "2026-12-15 — Swarm: several
executors on one task"). The ledger records
a public parent task for the caller and, per member, an ordinary executor
task in its own context. It owns the parent, the membership and the
publication of the parent's result. This page covers the ledger and the
delegate request. The members' side (framing, sends, reads, hand-in by message,
requests on the parent) is on swarm-members.md; the end (the parent's state,
the finalizer's report, the group's cancel, acceptance, the caller's text path,
usage and
the public delegate) on swarm-end.md; what the owner's ends read of a swarm (its roster and waits) on swarm-views.md.

## Rules

- swarm.R1: A swarm's parent task is in a context of kind `swarm`: it
  has no profile, provider, configuration, session, executor or attempt,
  and its cwd and workspace are the swarm's. The executor driver never
  drives it: it has no session. Continuing its context is refused with
  the conflict "The task is a swarm" (task.ErrSwarm) and changes
  nothing: a swarm is always new work. Its `send`, `cancel`, `accept`
  and follow-ups are swarm-end.md's (swarm.R19-R21). Tests:
  `TestSwarmRecordsParentAndMembersTogether`,
  `TestSwarmParentContextTakesNoNewTask`, `TestDelegateSwarm`.
- swarm.R2: One ledger transaction (DelegateSwarm) records the parent
  context and task, and for each member its context, session, executor
  handle and task, the submission events and the full ordered roster
  (`swarm_members`: position, name, role, member context, the finalizer
  mark), before any member starts: wakes publish only after the commit.
  A failure of any member rolls back all of it. The membership is
  immutable (triggers refuse an update or a delete); a member context
  has one parent; one member per position and per name; one finalizer
  per parent. The caller's key and the request's digest are the
  parent's: the digest covers the shared fields as `delegate` digests
  them, the members in order as given (name, role, count, per-executor
  fields) and the finalizer. An exact repeat, also after the owner
  changed a profile, returns the same swarm before anything is
  resolved; other content under the key is a conflict; a keyless repeat
  within the window (KeylessWindow) returns it. Member tasks have keys
  `member:NAME` in the parent's namespace, apart from every caller key.
  Tests: `TestSwarmRecordsParentAndMembersTogether`,
  `TestSwarmFailureOfAnyMemberRollsBackAll`,
  `TestSwarmExactRepeatReturnsTheSameSwarm`, `TestDelegateSwarm`.
- swarm.R3: One workspace for the whole swarm, as the request names it:
  a workspace it joins, or one new worktree; otherwise there is none and
  every member works in cwd itself. The parent's context and every
  member's context use the one workspace; no member gets a workspace of
  its own. Cuejack sets no rule for files in it. Test:
  `TestSwarmSharesOneWorkspace`.
- swarm.R4: The caller holds the parent only. A member task and its
  context are held by the parent: their originator is the parent's task
  id, which Cuejack gives no session as its originator. So the caller's
  task lists, reads, references, branches, continuations and controls
  never reach a member: a member id is not found for it. A claim of a
  member context's task, alone, in a batch or by a claimer in a chain,
  is not found and moves nothing; so is a claim of the parent: there is no
  claim of a swarm. An agent's agent list and agent read leave out the members'
  executors, so their tasks, activity and counts
  stay inside. In a shared workspace's views (its other open contexts,
  the task whose turn runs, a workspace wait, the branches view's
  contexts) the parent stands for its members (publicTask,
  notMemberContext). The owner sees every member. Each member context
  keeps the caller's scope origin. This is visibility, not isolation: a
  same-account process that names the parent's id as its originator
  reaches the members, as it reaches any originator's tasks. Tests: `TestSwarmCallerSeesOnlyTheParent`,
  `TestSwarmSharesOneWorkspace`, `TestSwarmMemberIsNotClaimed`,
  `TestSwarmMembersStayOutOfAgentViews`, `TestDelegateSwarm`.
- swarm.R5: A parent's views carry its roster in order: name, role,
  finalizer mark, executor handle, provider and profile. Only the owner's
  views add each member's context, newest task and its state (`task show`
  of the parent lists them). The owner's `cuejack status` shows each
  member's row with its group: the parent's id and title and the member
  name; the parent itself has no agent (status.R44 says when it counts as
  unplaced). Tests: `TestDelegateSwarm`, `TestMemberLine`.
- swarm.R6: A parent's result is its publication (`swarm_publications`,
  one per parent, immutable but for the parent's acceptance): the member
  context it came from and that member's exact result, or a failure with
  what is known and no result. The result must govern the member's task
  when it is published: the report of the newest task of a member
  context of this parent, its current attempt's, the task ended with it,
  with the same outcome; a late result of an attempt that lost
  authority, or the report of a task that a newer task of the context
  superseded, is not found. A success needs a result. The publication, the parent's
  terminal state (completed or failed), its `swarm.published` event and
  its one outcome notice (`result`, fact `swarm:PARENT`) commit in one
  transaction. The notice is the parent's own: it names no member
  attempt and carries the published report (summary, outcome, digest
  report). The parent's report carries the parent's own acceptance
  (`accepted_at` of the publication, set once): a member's acceptance
  neither accepts the parent nor settles its notice; the parent's
  acceptance settles it. The settlement and the read-only pending count
  (PendingFor) share one condition (acceptedNotice), and the count
  writes nothing. The parent's open view counts its report until
  then. settleSwarm publishes (swarm.R17); the parent's acceptance is
  swarm.R20. Tests:
  `TestSwarmOneOutcomeNoticeAndMemberNoticesInside`,
  `TestSwarmPublicationChecksItsReport`,
  `TestSwarmPublicationCitesTheGoverningResult`,
  `TestSwarmParentHasItsOwnNoticeAndAcceptance`.
- swarm.R7: A member's task notices stay inside its swarm: a result,
  update, idle, interrupted, uncertain, resolved, canceled, dropped,
  approval, sibling or question notice of a task in a member context is
  not written (the insert's `notMember` condition). Events, attempts,
  results and the owner's views keep everything. A member's approval or
  question reaches the caller only by its projection on the parent
  (swarm.R15). Test: `TestSwarmOneOutcomeNoticeAndMemberNoticesInside`.
- swarm.R8: A swarm request names `members` (1 to 32 after count, each
  with `name`, optional `role` of at most 4096 bytes and `count`, and a
  provider or a profile with optional model, effort, mode and speed) and
  optionally `finalizer`. A name is a letter or digit, then letters,
  digits, `_` or `-`, at most 32 characters; names differ without regard
  to case, also after `count` expands one to `NAME-1` … `NAME-N`; `all`
  is reserved. `finalizer` names one expanded member; default the first.
  The request keeps, for `members`, `finalizer` and each member field,
  whether it was given (service.Given, MemberList): a request that names
  `members` or `finalizer` is a swarm request, never an ordinary
  delegation; any of them given as null or with its empty value (an
  empty list, "", a count of 0) is invalid, and a count below 1 too;
  only an omitted field takes its default (count 1, the first member as
  finalizer). Each field's value decodes with the request's own strict
  decoder (service.DecodeStrict), so a member's unknown field is
  refused as the request's is. A swarm takes no provider, profile or
  options of its own, no contextId, to, machine, keepSession,
  defaultBase, routine or start other than now. Tests:
  `TestExpandMembersNamesCountAndFinalizer`,
  `TestDelegateSwarmRefusesWhatItDoesNotTake`,
  `TestDelegateSwarmFieldsThroughTheHandler`.
- swarm.R10: A swarm request is first checked as given, by its own rules
  alone (swarm.R8, the ledger's request check), with no profile or
  workspace lookup, so a request changed by an option a swarm does not
  take is refused, never answered as a recorded swarm. Then an exact
  repeat of a recorded swarm (its key, or the keyless window) is answered
  with the parent and its roster before anything is resolved; other
  content under its key is a conflict. A new swarm is swarm.R22. Tests:
  `TestDelegateSwarm`, `TestDelegateSwarmFieldsThroughTheHandler`.

## Code map

- `internal/task/swarm.go`: ExpandMembers, DelegateSwarm and
  ExistingSwarm, the membership read (swarmOf), publishSwarm and the
  parent's report (publishedReport), MemberContexts, and the conditions
  shared with other files: `hasPublishedReport` (notices.go),
  `unacceptedPublication` (store.go, lifecycle.go), `notMember` (lifecycle.go,
  siblings.go, questions.go), `publicTask` (turns.go, workspaces.go)
  and `notMemberContext` (workspaces.go). routing.go refuses a member's
  claim; digests.go settles a parent's notice by its own acceptance.
- `internal/task/status.go`: a member's group on status rows.
- `internal/service/swarm.go`: the strict decoder (DecodeStrict, which
  internal/local's request bodies use), the request (Given, MemberList,
  MemberRequest), its checks, the new swarm (swarm-end.md) and the
  roster views (SwarmMember). agents.go leaves members out of an
  agent's views (withoutMembers); digestview.go reads a parent's report.
- `internal/cli/tasks.go`: member lines of `task show`.
