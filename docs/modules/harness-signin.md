# Harness: the sign-in state and the oldest version

## Purpose

Repeat what a harness's CLI says, that it is not signed in, and name the
command that signs it in: in the setup read, and when a task meets it. Part of
the harness module (harness.md). It also says when an installed CLI is too old
for executors. Before, a signed-out agy's first task failed
with "Authentication required".

## Rules

- harness.R137: The only statement is the CLI's own: "NAME says that it is not
  signed in". A `SignsIn` plugin gives the status command, its exact answer
  that says so, the variables that sign the harness in and that the command
  does not count, and the sign-in command, with a second one when the first needs a browser on
  the same computer (`NoBrowser`: Codex's `codex login --device-auth`; `claude auth
  login` takes a code from a browser elsewhere). `SignIn.How` is the one sentence that
  names them, in `setup`, in harness.R139 and in Codex's usage error. `SaysSignedOut` is true only for
  that answer, on its stream, with a failed exit, within 3 s and 16 KiB for
  each output, and with none of the variables set. All else is no statement:
  it never means signed in, and Cuejack reads no configuration to find out
  more. The command runs in the environment that a session gets
  (`Profile.SaysSignedOut`), and its process group is killed at the bound; a
  process that left the group cannot hold the read. No credential is read,
  and no output is kept. Tests: `TestSaysSignedOut`,
  `TestSaysSignedOutIsBounded` (both ask again while macOS holds a new script's first
  start: an answer counts only when the script ran), `TestSignInHow`.
- harness.R138: The answers, from the real CLIs (2026-12-25). Claude Code
  2.1.358, `claude auth status`: `loggedIn` false on stdout; it counts tokens,
  keys and cloud providers in the environment itself. Codex 0.180.0, `codex
  login status`: `Not logged in` alone on stderr; not asked with
  `OPENAI_API_KEY`, `CODEX_API_KEY` or `CODEX_ACCESS_TOKEN`. agy 1.6.4, `agy
  login --status`: `Error: not signed in; run 'antigravity login' to sign in`
  alone on stderr; not asked with `GEMINI_API_KEY` or `AGY_ADC_AUTH`. A CLI
  that changes its words makes no statement. Test: `TestSaysSignedOut`.
- harness.R139: ACP's typed auth error (-32000; the code decides, never the
  text) reads "NAME asks for a sign-in. Run `COMMAND`." (no known command:
  "Sign in with its own command."), the cause and the command alone: what to do
  with the task is said by its state. The host puts these words in the answer
  where it takes every frame of the adapter (`Host.sink`), for each method,
  before a caller has it, so no record, ledger or task gets the adapter's
  message or data. A refused start fails the task (task.R38); in a turn it is
  the harness error of the idle notice; a refused steer or setting quotes it.
  Tests: `TestAuthErrorAtTheStart`, `TestAuthErrorInATurn`,
  `TestAuthErrorOfASteer`, `TestAuthErrorOfAResume`,
  `TestSignedOutTaskSaysWhatToRun`.

- harness.R144: An older CLI than the executors need is named once, in a
  sentence: "Claude Code 2.1.300 is too old for executors: run `claude update`
  to get 2.1.327 or later." The minimum is a member of the installed adapter's
  package.json (`Info.Minimum`); no other place has it, and one that is no plain
  version, or a CLI version that is not known, gives no sentence. No program
  runs for it: `cuejack integrate` uses the version that its install read of the
  binary it uses, and prints the sentence at its end (with `--json` on stderr);
  a setup uses the CLI versions of the setup read, in what stays for the owner.
  Neither refuses the plugin, whose own minimum is lower. A refused start keeps
  the adapter's words: the host does not know the CLI's version. Test:
  `TestIntegrateSaysTooOldForExecutors`.

## Code map

`internal/harness/signin.go` (the interface, the bounded status command), each
plugin's `SignIn`, `internal/host/signin.go` (the read of a profile, the words);
`internal/cli/integrate.go`: `tooOld`.
