# Swarm: the members' side

## Purpose

How the members of a swarm work together: what a member's prompt names, how a
member sends, reads and waits, how a member other than the finalizer hands
in by message, and how a member's approval or question reaches the caller.
The ledger, the delegate request and the parent's result are on
swarm.md; the end, the group's cancel, member failure messages, the
caller's text path and usage on swarm-end.md.

## Rules

- swarm.R11: A member's brief turn (its task's first turn) carries the
  shared brief and its swarm (Framing.Swarm, SwarmFrame), read from the
  stored roster in the attempt's transaction: its own name and role
  (fenced), every member in roster order (name, handle, provider or
  profile, role on one line, the task's state and id, its own line too;
  the finalizer and "you" marked) and the finalizer's name; then one line
  "Agree with the other members who changes what before you edit shared
  files.", how to send (a name or handle, or all), that a member's
  message comes as a message to its task, how to read a member's task
  (the task tool with its task id); for the finalizer, that its
  `task_done` ends the swarm and stops the other members, that the
  members send it their results by message, that Cuejack tells it of a
  member's failure or limit, that it reaches the caller with `ask`, and
  to put the swarm's answer in its report's summary, with the reason (the
  caller reads it in its one notice); for a member that is not the
  finalizer, that it hands in by message (swarm.R14): its results to the
  finalizer by name and to the members that need them, large output in
  files with the path, then it ends its turn and waits, and its
  `task_done` is refused; and to send a question for the caller to the
  finalizer by name (its `ask` is refused, swarm.R12). A member's turns never carry the open-sibling list
  (messages.R12) or an originator line: a member that ended stays on the
  roster with its state. Message turns carry no roster. Tests:
  `TestSwarmFramingCarriesTheRoster`, `TestSwarmMemberFraming`,
  `TestSwarmMemberMessageNamesTheMember`.
- swarm.R12: Inside a swarm, the bridge's `send` takes as `to` a member's
  name (in any case) or handle, or `all` (every other member, in roster
  order; one message each, request keys `sibling:SEND:HANDLE`). A
  single `to` resolves to exactly one member or one refusal before
  anything is written: a member's handle is minted apart from every
  member name of its swarm in any case (mintHandle), and a `to` that
  names two members of an existing roster is refused to the sender ("the
  name or handle names more than one member of your swarm"); the journal
  page always advances. Each
  delivery is the sibling path of messages.R12: a followUp steered or
  queued and held before the recipient's report, its thread and hop, its
  events; a refusal is a message from Cuejack to the sender. The
  recipient's turn, steer or followUp names the sender as a member of
  its swarm by member name and handle (Message.SenderMember, read from
  the roster with the message, never from its text). A name or
  handle of no other member is refused ("no member of your swarm has
  this name or handle"). A member's `ask` is refused: a member that is
  not the finalizer is told to send its question to the finalizer by
  name; the finalizer's own ask reaches the caller on the parent
  (swarm.R21). The finalizer is the swarm's one text channel to the
  caller. Outside a swarm `send` is
  unchanged (`all` is no handle). Tests:
  `TestSwarmSendByNameHandleAndAll`,
  `TestSwarmQuietWaitAndWakeByMessage`,
  `TestSwarmMemberMessageNamesTheMember`,
  `TestSwarmMemberAskGoesThroughTheFinalizer`,
  `TestSwarmSendTargetIsOneMember`.
- swarm.R13: A member's executor reads, with the bridge's `task` tool,
  every task its parent holds (the members' tasks) with
  their reports, whether or not the swarm has a workspace; it still reads
  no task of the caller, not the parent, nothing remote, but the
  references its brief carries (mcp.R77). Other executors'
  read scope is unchanged (service.R120). Test:
  `TestSwarmMemberReadsAndRequestsOnTheParent`.
- swarm.R14: A member other than the finalizer hands in by message: it sends its results to the finalizer or the members that
  need them, ends its turn and waits. Its host refuses its `task_done`
  (CodeRejected, nothing journaled) with that guidance (host.HandIn: send
  to the finalizer NAME by name, then end the turn; a message wakes it in
  this task), and its prompt's last line says the same in place of the
  report line. The executor driver sets the prompt's HandInTo, the
  finalizer's name, from the stored roster (Store.HandInTo) on every
  member turn; the host journals it with the prompt, so the refusal holds
  after a host restart, and a repeated prompt with another HandInTo is a
  conflict. The finalizer's `task_done` is unchanged; a
  report Cuejack itself writes for a member (a turn its session did not
  take) stays the member's own (swarm.R17). A member whose turn ends
  without a report waits quietly: no notice to anyone (swarm.R7); a
  message to it wakes it with a new turn in its own task (host-observed
  idle, task.R31). No message starts a member task: a send to a member
  whose task has ended is refused to the sender ("the member's task has
  ended"), or, once the swarm has ended or is ending, "the swarm has
  ended". Tests: `TestSwarmMemberReportIsRefused`,
  `TestSwarmHeldFollowUpReceipt`, `TestSwarmQuietWaitAndWakeByMessage`,
  `TestSwarmSendToAnEndedMemberIsRefused`.
- swarm.R15: A member's approval or question shows on the parent with
  its own id: the request's holder is the parent's (requestFrom), so the
  caller's approval and question lists, a read by id, the parent's
  waiting requests (WaitingApprovals, WaitingQuestions, the parent's view
  and its task list entry), the reason filters `tasks(reason: approval)`
  and `tasks(reason: question)` (which match the parent by its members'
  requests before pagination, while the parent stays submitted; a
  member's own wait and close checks stay member-local) and `respond` (decide or answer) take it with
  the caller's own authority, and no other agent finds it. Its notice
  (approval, question) names the parent and no attempt. An agent's view
  of the request names the parent and no attempt (publicRequest); the
  owner's names the member's task and attempt. The authority rules stay:
  one-time options only for an agent, escalation to the owner, the
  member context's scope origin (Risky steps: Ask me). A decision or an
  answer relays to the member's own session and recomputes the member's
  wait and the parent's state (swarm.R16). Tests:
  `TestSwarmMemberRequestsShowOnTheParent`,
  `TestSwarmMemberReadsAndRequestsOnTheParent`,
  `TestSwarmRequestFiltersListTheParent`.

## Code map

- `internal/task/swarm_members.go`: SwarmFrame and swarmFrame, the
  member's parent (memberParent), swarmOpen, the send targets
  (swarmTargets), the hand-in target (HandInTo), the request join
  (requestFrom) and the notice's task (publicNotice).
- `internal/task/sessions.go` (NextAttempt) frames a member;
  `internal/task/siblings.go` (siblingSend, toSibling) sends inside a
  swarm; `internal/task/approvals.go` and `questions.go` read requests
  through requestFrom; `internal/task/store.go` (List: memberQuestionWaits,
  memberApprovalWaits) filters the parent by its members' requests;
  `internal/task/agents.go` (mintHandle) keeps a member's handle apart
  from the member names.
- `internal/executor/driver.go` (swarmText) writes the framing; `send`
  sets the prompt's HandInTo. `internal/host/link.go` (report) refuses a
  member's `task_done`; `internal/host/host.go` (composePrompt, HandIn)
  writes its last line.
- `internal/service/tasks.go` (swarmMates) widens a member's read;
  `internal/service/wire.go` (publicRequest) names the parent in an
  agent's view of a request.
