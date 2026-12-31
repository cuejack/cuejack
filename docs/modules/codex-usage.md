# Codex plugin: usage

## Purpose

How the Codex plugin reads a CODEX_HOME's account rate limits for the usage
reader (usage.md): from the shared app-server, else from ChatGPT with the home's sign-in. Part of the codex module; its purpose, other rules and
code map are in codex.md.

## Rules

- codex.R14: The usage reader (usage.md) reads a CODEX_HOME's account rate
  limits from its shared app-server when the home's control socket exists, else from ChatGPT (codex.R15); it starts no process. Only a
  confirmed absence of the socket (no such file) selects ChatGPT: a socket that
  cannot be checked ("cannot check the shared Codex app-server of <home>:
  permission denied") or a path that is not a socket is a read failure
  before auth.json is read, the last reading kept, never a silent fallback. A reading's observedAt is the time `harness.RequestSent`
  returns just before the read is sent: for the app-server after connect and
  initialize, just before `account/rateLimits/read`; for ChatGPT just before the
  HTTP request. That moment also opens the read's overlay (usage.R1). The
  account "" is the daemon's CODEX_HOME, else its `$HOME/.codex`; an
  address's home equal to it is that account. The app-server read calls
  `account/rateLimits/read` with `excludeResetCreditDetails` on a new
  connection, with no credential. A refusal gives Codex's own message (a
  home signed in with an API key has no ChatGPT limits). Windows come from
  every bucket of `rateLimitsByLimitId` (else `rateLimits` as `codex`),
  main bucket first: id `<limitId>.<primary|secondary>`, label from the
  length (300 min `5h`, 10080 `week`, else days or minutes), prefixed by
  the bucket's name when not the main one; `resetsAt` epoch seconds as RFC
  3339. Plan, credits and `rateLimitReachedType` are the main bucket's. A
  connection the plugin holds (a delivery session, a roster reader) passes
  each `account/rateLimits/updated` it reads while a call waits to
  `WatchUsage`'s merge as a sparse reading; it never waits for one. An
  error reply's message keeps its text and codex.R1 is unchanged. Tests:
  `TestReadUsageFromTheSharedAppServer`,
  `TestReadUsageSaysWhyThereIsNone`,
  `TestRateLimitUpdatesOnHeldConnections`,
  `TestOnlyAnAbsentSocketSelectsOAuth`,
  `TestCodexPreparationIsNotInTheOverlay`.
- codex.R15: The ChatGPT read (decision "Provider usage sources") reads the home's
  `auth.json` at read time only, opened non-blocking, only as a regular file
  (a symlink to one is followed) of at most 1 MiB, so a FIFO or a large
  file is a reason at once: the access token, and the account id from
  `tokens.account_id`, else the id token's `chatgpt_account_id` claim. It
  sends `GET <chatGPTBase>/wham/usage` with the bearer token,
  `chatgpt-account-id` and User-Agent `cuejack-usage/1`, over the default
  TLS settings, bounded by the read's context; its observedAt is taken just
  before the request (codex.R14). The address must be https (plain HTTP
  only to a loopback test server, through a test seam). It follows no
  redirect at all, not even to the same host, so a 3xx is a failure. The
  answer is cut at 1 MiB; one without a window that has its used percent
  (`{}`, `null`) is no reading. It maps `plan_type`,
  `rate_limit.primary_window` and `secondary_window` (`used_percent`
  rounded, `limit_window_seconds`, `reset_at`), `credits` and
  `rate_limit_reached_type.type` into the app-server's shape, ids `codex.primary` and
  `codex.secondary`, source `chatgpt`. The token is never stored, logged,
  forwarded, shown or put in an error; Cuejack never refreshes it and never
  writes `auth.json`. An access token whose `exp` has passed is not sent;
  it and a 401 give "Codex sign-in expired; Codex renews it on its next
  use"; no file or no token gives "Codex is signed out." and the sentence of
  `SignIn.How` (harness.R137);
  another status, a cut or malformed answer, or no answer says so in fixed
  words. Tests: `TestOAuthReadsWhamUsage`, `TestOAuthFailuresSayWhy`,
  `TestOAuthFollowsNoRedirect`, `TestOAuthNeedsHTTPS`,
  `TestAuthFileIsBounded`, `TestOAuthAnswerWithoutAWindow`,
  `TestOAuthTransportFailuresAreSafe`.

## Code map

- `internal/harness/codex/usage.go`: the usage reader and the shared app-server read (codex.R14).
- `internal/harness/codex/oauth.go`: the ChatGPT usage read with the home's sign-in (codex.R15).
