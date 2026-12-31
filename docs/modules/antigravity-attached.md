# antigravity: the session the owner starts

## Purpose

The attached side of the Antigravity CLI (`antigravity/cli`): a person who runs `agy` in a
terminal has a row with its place, state, name and last reply; its conversation can be read
on a device; other agents send it messages; it delegates; results and messages wake it. It is
the simple level: the owner writes, stops and answers in the
terminal only. Decision: "2026-12-30 — agy sessions join Cuejack, at the simple level".
Seen with agy 1.6.4. The hosted side is antigravity.md.

How agy works, as the runs showed: each window is one process with a small server on loopback.
The process writes `<home>/antigravity-cli/daemon/cli_<port>.json` (its pid, port and token)
and holds a lock on `presence/<conversation>.lock`. `/clear` moves the lock to a new
conversation; a resume takes it.

## Rules

- antigravity.R24: The window that has a conversation is the process that holds its presence
  lock. It is found again for each read and each send, right before it. No holder and a free
  lock is proof that no window has the conversation: the session ended, and nothing is sent.
  Anything else (no daemon file, two holders, files that cannot be read) is unknown: the row is
  unverifiable and nothing is sent. One daemon file that cannot be read makes the list incomplete: a
  holder that was found is used, a missing one proves nothing. The port and the token are read from agy's file, live in
  memory for one read or send, and are in no record, log or error; the read follows no redirect. Tests:
  `TestTheStateReadFollowsNoRedirect`,
  `TestTheHolderOfTheLockIsTheWindow`, `TestSendGoesToTheHolderOnce`.
- antigravity.R25: The state is the answer of agy's own server (`GetConversation`, documented in
  agy's shipped `conversations` skill): idle, else working. A hook never ends a turn: after Esc no
  hook runs. A state or an answer that Cuejack does not know is unverifiable, never idle, and
  the row names agy's version. A turn that waits for an approval or an answer reads as working,
  since agy gives both the same state; nothing is guessed from silence. Test:
  `TestObserveReadsAgysOwnState`.
- antigravity.R26: The windows' locks are the list: a session stands there after its first word,
  also when it never called Cuejack, and ends when its window closes or `/clear` leaves it. The
  same row comes back at a resume. A `cuejack mcp` child belongs to a window and not to a
  conversation, so it binds none and has no row of its own; subagents and hosted sessions
  (`agy acp`) hold no lock and are not listed. An end that was read before the session registered
  again ends nothing (task.R53). Tests: `TestObserveReadsAgysOwnState`,
  `TestAListedSessionEndsOnProofAndComesBack`, `TestALateEndLeavesANewRegistration`.
- antigravity.R36: A home without Cuejack's plugin folder gives no session and takes no wake: each
  read of the windows looks for the folder first. The row of a window that is still open says so, and
  ends when the window closes. Results that wait stay for a later install. Test:
  `TestAHomeWithoutThePluginIsLeftAlone`.
- antigravity.R27: A call is the conversation's that agy names in `_meta`
  (`antigravity.google/root_conversation_id`, else `conversation_id`): a subagent's call is its
  root conversation's. The first call records the session with its address, `{"geminiDir"}`.
  Test: `TestBindNamesTheRootConversation`.
- antigravity.R28: A message goes in by agy's own command, `agy agentapi send-message`, with the
  window's address in the command's environment. Right before it, the holder and the state are read
  again: a turn that started, or a window that has another conversation, is a rejection and the
  notice waits. Between that read and agy's own command the owner can still start a turn or type `/clear`;
  agy gives no way to close that gap. The command is run once: without a clear answer the
  outcome is unknown and it is not repeated. agy says "sent" also for a conversation that does not
  exist, so only the digest's id in the conversation's transcript, in a message that agy recorded,
  is the receipt; the owner's own copy of the text is none. Tests:
  `TestSendGoesToTheHolderOnce`, `TestSendLooksAgain`, `TestSentToNoConversationIsNoReceipt`,
  `TestALostSendAnswerIsUnknown`.
- antigravity.R29: agy does not show such a message to the owner, nor the note of
  `no_reply_needed`, and it refuses a turn that ends without words. So a line before the digest asks
  for one last line that says who sent what, also after `no_reply_needed`. When the
  turn before has no closing words (Esc: agy does not tell the model), another line says that its
  request is void, so that the wake does not take up stopped work. The transcript is read for it before
  the last read of the state, so a live request is not called void. Tests:
  `TestTurnWithoutAnEnd`, `TestSendLooksAgain`.
- antigravity.R30: The hook `PreInvocation` gives the waiting notices at a turn's first model
  call, by `cuejack __turn-hook` (harness.R146). It is the one other way in, for when the wake cannot
  work. A subagent, an executor's session, a later call of the same turn and a call without its number
  get `{}`. Tests:
  `TestTurnHookGivesTheNoticesAtATurnsStart`, `TestTurnHookCommand`.
- antigravity.R31: With pre-approval on, the hook `PreToolUse` answers `auto_approve` for a call of
  the plugin's own server, `cuejack_cuejack`, and `{}` for every other. Off, the plugin has no such hook.
  Only that entry of ours is "on": an empty list or another's entry is not, and stays as it is; hooks that
  cannot be read change nothing (harness.R134).
  agy asks its own rules first: an owner's `deny` or `ask` rule wins (seen in agy). The word `auto_approve` is in agy's changelog and not on its hooks page; `allow`, which is on
  the page, does not skip the question. When agy drops the word it asks the owner, and nothing else
  changes. Tests: `TestConsentHookIsForCuejacksToolsOnly`, `TestPluginFolder`,
  `TestOnlyOurEntryIsConsent`.
- antigravity.R32: The conversation is read from
  `brain/<id>/.system_generated/logs/transcript_full.jsonl`, with the bounds of harness.R147. A call
  is joined to its result by the step's number: results follow in the calls' order. A
  command that agy moved to the background is a call that came back; agy's own message brings
  its end. Pictures are not shown; a line too long to show leaves a note. Tests: `TestALineTooLongLeavesANote`,
  `TestConversationItems`, `TestConversationPages`,
  `TestConversationLive`.
- antigravity.R33: The name is the title that agy has, given by agy or by `/rename` (agy does not
  say which), else its first words. The last reply is the newest words of the agent after the
  newest input. Test: `TestObserveReadsAgysOwnState`.

## Integrate

- antigravity.R34: `cuejack integrate antigravity` makes one plugin folder (the MCP server, the hooks,
  the skill) and lets agy install it: `agy plugin install`, `uninstall` and `enable`; agy's exit is
  not the proof, the installed files are. An open window loads it at once. The home is `--gemini-dir`, else
  `~/.gemini`. A plugin `cuejack` that Cuejack did not write is named and not changed. `settings.json` is
  never edited. Pre-approval follows harness.R134. Status, setup, dry run and removal are
  the integrator's (harness.R71-R76). Tests: `TestIntegrateAntigravity`, `TestInstallTellsAFailedAgy`,
  `TestPluginFolder`, `TestSetupIntegrations`.
- antigravity.R35: At a daemon's upgrade the installed folder in the default home gets the new build's
  files in place (`OwnFiles`), with the pre-approval and the other hooks that it has. Its command stays
  when it is the same program as the daemon's, else it becomes the daemon's (harness.R140), also one
  given by `--command`. Each file is replaced as a whole, the four not together. agy is not started. A folder
  that is absent, turned off or not Cuejack's stays as it is. Test: `TestRefreshAntigravityFiles`.

## Code map

- `internal/harness/antigravity/windows.go`: the windows, the holder, the state read and the send;
  `windows_darwin.go` (`lsof`) and `windows_linux.go` (`/proc`): a process's open files and whether
  a lock is free.
- `internal/harness/antigravity/attached.go`: the declarations, the binder, the list, the observation, the
  push session and the hooks' answers.
- `internal/harness/antigravity/transcript.go`: the conversation, the last reply and the receipt.
- `internal/harness/antigravity/integrate.go`: install, removal, status and refresh.
