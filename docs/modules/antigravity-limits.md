# antigravity-limits: agy's limit readings

## Purpose

The limit cards' readings of the Antigravity CLI (guards learned from Orca's
agy reader). The plugin is a `harness.UsageReader` with a least age (usage.R74,
R75); the
cards are limits-view.md's. Split from antigravity.md, rule ids kept.

## Rules

- antigravity.R13: The plugin reads usage (`harness.UsageReader`) for the
  default account only: agy's `-p` has no `--gemini-dir`, so another
  account is refused, and no address names one. It finds `agy` on the
  daemon's PATH and uses agy's own sign-in from the real HOME (only agy
  can use its keyring credential; Orca reads it the same way, and the
  HTTP routes of t3code and codexbar need agy's token and a private API:
  rejected 2026-11-19). A read runs `agy --version` (3 s bound; `Plugin.VersionBound`
  replaces it only in tests with a shell-script agy), `agy login
  --status` in the same bound (R16), then
  `/usage` and `/credits` at once (11 s bound each), each through
  `procrun.RunGroup`: its own process group, ended when agy is reaped or the
  bound ends, so no helper of agy runs on after the read. It declares a least age of 15 minutes between good reads
  (usage.R74; as Orca polls), with the service's backoff after failures
  (usage.R75): at most 96 good reads a day, each
  four short processes (`--version` without network, `login --status`, two print
  commands with network). A failure names only the command and its exit
  or a fixed reason, never agy's output (a version
  refusal names the numeric version only); exit 2 of `/usage` is "no
  account quota" (an API-key sign-in has none). Tests:
  `TestUsageReadFailures`, `TestUsageReadEndsLeftoverChildren`,
  `TestUsageDeclarations`.
- antigravity.R14: The strict parse: an answer is exactly one JSON
  document (nothing before or after it), with `status` `SUCCESS`, the
  command's name and a data object. Each `/usage` bucket is a window:
  id `<group name>/<bucket id>` (`group<n>` for a group without a string
  name), group and label (R17), `Unused` only for a remaining fraction of
  exactly 1 (usage.R80), used percent rounded down from 100 × (1 − `remaining_fraction`)
  and 100 only when nothing remains, so it never overstates;
  reset `reset_time` in UTC. Each group and bucket is decoded alone: one that cannot be
  decoded (a group without a bucket list counts as one), a bucket
  without an id or with a fraction outside 0..1, or a repeated id is not
  read and is counted, and the others stay. Missing or null
  data or groups, no bucket at all, or no readable bucket are not quota
  data (a failure): a full read replaces the last one, so an answer
  that says nothing never becomes an empty reading. A bad reset time
  leaves the reset unknown. `/credits` gives the typed credits
  (`remaining_credits`, a whole number from 0, as the balance); when it
  did not answer in time or did not start the reading has no credits and
  the windows stay. The buckets left out are the reading's
  `WindowsUnread` (usage.R79). Fixtures (synthetic, agy's field names): `testdata/limits/usage.json`, `usage-partial.json`,
  `credits.json`. Tests: `TestUsageReading`,
  `TestUsageReadKeepsWhatItSaw`, `TestUsageCollections`,
  `TestUsedPercent`, `TestUsageFailsClosed`.
- antigravity.R15: Each print command is `agy -p /usage|/credits
  --output-format json --print-timeout 9s --log-file <temporary file>`,
  with `AGY_CLI_DISABLE_AUTO_UPDATE=true` (no update during the read). agy's
  own deadline lets a hung command still print before the process bound.
  `--disable-slash-commands` is never passed: agy would then send the
  command as a billed prompt (Orca's evidence). The log goes to a
  temporary directory, removed after the process group has ended, not to
  agy's `log/` (about 14.5 KB there per call). The exit is read
  from the reaped process, so a cut output never hides it; output past
  64 KiB on either stream fails the read (R23), unless the exit is 2 of
  `/usage`. Not yet observed: whether agy still touches
  `cli.log`, `implicit/` or `conversation_summaries.db` in its directory
  with the flag (a probe saw that without it). Tests: `TestUsageReadArguments`,
  `TestUsageCappedOutputFails`,
  `TestUsageReadEndsLeftoverChildren`.
- antigravity.R16: Every read failure is plain (the owner, 2026-11-27, decision "Limits: fewer defenses, simpler cards"): the last good
  reading stays with its own time and the service reads again after its
  backoff (usage.R75). This includes an answer the strict parse (R14) does not
  take. Accepted risk (billing): if an agy version runs `/usage` as a model
  turn, each read that usage.R75 allows spends one, until noticed. Guards from
  Orca: an agy older than 1.1.11 or a prerelease of it (1.1.11-rc.1 is below
  1.1.11; its print-mode `/usage` spends a model turn), or one whose version cannot be read, is
  not asked; the check runs on each read, as agy updates itself. After
  it, `agy login --status` (agy's own check, same bound: exit 0 signed
  in, 1 signed out) runs; only exit 0 runs the print commands. Signed
  out, a print command opens a sign-in page in the owner's browser: agy
  ignores `$BROWSER` and runs `open` from PATH, while `--status` opens
  nothing (agy 1.5.31; else each read opens one more tab). Exit 1 fails the
  read with "agy asks for a sign-in; sign in with agy"; any other end (no
  answer in the bound, another exit, no start) is an unknown state and fails
  it plainly without a print command. agy's sign-in prompt ("Authentication
  required. Please visit the URL") on either output of either command, at any
  exit, still fails the read the same way (a sign-out between the check and
  the read). Of `/credits`, any failure leaves the windows without
  credits. Tests: `TestUsageFailsClosed`, `TestUsageCappedOutputFails`,
  `TestUsageVersionRefusalIsFixed`, `TestUsageGuards`,
  `TestUsageSignInFromEitherCommand`, `TestUsageSignInStatusGates`,
  `TestUsageSignInStatusBound`, `TestAgyPlainFailureRecovers`,
  `TestUsageVersionBound`.

- antigravity.R21: A run with no answer fails in Cuejack's words from its
  typed fields (`printRun.outcome`: the exit, the stdout bytes, the cap,
  the bound; of stderr only the typed line of R22). With nothing printed
  (no stdout byte, no cap hit): "agy /usage exited 1 and printed nothing"
  or "did not answer in time and printed nothing" (a crash, a kill, an
  update in progress); with output, R23's facts. Exit 2 of `/usage`
  keeps its meaning (R13). What happens next is the service's
  (usage.R75). Tests: `TestUsageExitWithoutAnswer`,
  `TestUsageCreditsFailureMatrix`, `TestUsageBoundAfterOutput`,
  `TestAntigravityUsageBackoffState`, `TestAgyPlainFailureRecovers`.
- antigravity.R23: A failure of output says typed facts only, from one
  helper (`printRun.printedFacts`), never agy's text. For a late run, a
  non-zero exit and the cap alike it gives the bytes read on stdout and
  whether they were one complete JSON document (`json.Valid`: "agy /usage
  printed 29 bytes (not one complete JSON document), then did not end in
  time", "... then exited 1"); "incomplete: the output was not read to its
  end" when the read of the outputs stopped at the bound
  (`procrun.ErrOutputIncomplete`); "printed more than 64 KiB"
  past the cap. A late run is no answer, also when its stdout is a whole
  strict answer: there is no evidence that agy answers and
  then hangs. Tests: `TestLateOutputIsNoAnswer`, `TestFailureIsTypedFacts`,
  `TestUsageBoundAfterOutput`, `TestUsageErrorAnswerIsPlain`.
- antigravity.R22: agy's own error answer, a stdout of exactly one JSON
  object with `status` `ERROR` and nothing else, at any exit, when the
  run ended in time and nothing was cut, fails with "agy /usage answered
  with an error", none of agy's text. agy's typed stderr line, `AGY_ERROR: `
  and one JSON object of at most 4 KiB, is read for `status` and `error_code`
  only (strict decode, first such line): `UNAUTHENTICATED` or 401 is the
  sign-in outcome (R16); `RESOURCE_EXHAUSTED` or 429 adds "(rate limited)",
  `PERMISSION_DENIED` or 403 "(no access)", 5xx "(server error)"; other values
  add nothing. The `ERROR` form and the `AGY_ERROR:` line are those that Orca
  recorded (agy 1.2.11). Fixtures (synthetic, ours):
  `testdata/limits/error.json`, `agy-error-429.txt`, `agy-error-401.txt`.
  Tests: `TestUsageErrorAnswerIsPlain`, `TestUsageAgyErrorUnauthenticated`,
  `TestAgyPlainFailureRecovers`.
- antigravity.R17: A window's group is its typed `Group` (agy's group
  name) and its label `5h` or `week` (the bucket's window name for an
  unknown one, else its id), so the row reads `<group> · 5h` alone and
  sits under its group's heading on a card (usage.R79), never named by
  agy's bucket name: in agy 1.5.12's reading (2026-11-19) the groups
  "Gemini Models" and "Claude and GPT models" each had buckets named
  "Weekly Limit Remaining" and "Five Hour Limit Remaining", which made
  two pairs of rows alike and put "Remaining" over a used number (the owner
  2026-11-19). Every window is a row, in agy's order, none hidden;
  labels that would still repeat within a group add the bucket id. agy
  gives no subscription tier: the reading has no plan (usage.R78, the owner
  2026-11-20; the credits were the plan line before); the credits are the
  typed `Credits`, at 0 too, which no card shows for now. Fixture:
  `testdata/limits/usage-names-2026-11-19.json` (agy's names, synthetic
  numbers). Tests: `TestUsageCardLabels`, `TestUsageReading`.

## Code map

- `internal/harness/antigravity/usage.go`: the read, the strict parse and
  the failures' words.
- `internal/harness/antigravity/testdata/limits`: synthetic fixtures with agy's field names.
