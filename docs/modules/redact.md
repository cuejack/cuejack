# Redact

## Purpose

Keep the secret values of an answer out of what Cuejack stores and shows.
A small stdlib-only package used by the host, the ledger, the service and
the daemon's relay. It owns no storage and no policy on which fields are
secret (acp.R11 says that).

## Rules

- redact.R1: `Fields` replaces the named fields' values with `[secret]`
  and returns the removed values apart; `Restore` puts them back for the
  one write that needs them (the relay to the host). Content that is not
  an object is returned as it is. Test: `TestFieldsAndRestore`.
- redact.R2: `Digest` names a whole answer, secret values included, as
  `salt:mac`: HMAC-SHA256 of its canonical JSON (sorted keys, every
  number as written, never through float64, so 2^53 and 2^53+1 differ)
  keyed by a random 16-byte salt; `Same` checks an answer against it. Two digests of
  one answer differ; an answer with another secret does not match. The
  value is never stored; someone who can read a digest can still test
  guesses against it. Tests: `TestDigest`, `TestDigestKeepsLargeIntegers`.
- redact.R3: `Cause` is an error for a log line or a stored status in
  fixed words and codes only. The first `Described` error of the chain
  describes it (its `Describe`); else a standard error's class: `timeout`,
  `canceled`, an exit status, `executable not found`, `decode error`,
  `truncated`, `closed`, `network <op>[: <errno>]`, `<op>: <errno>`;
  else the innermost error's Go type. It never copies an error's text,
  which can hold a URL, a peer's message or a process's output. So a
  `Describe` gives fixed words, codes and Cuejack's own names only, never
  a text it was given (an error with a caller's text keeps it in
  `Error`, host.R75). Test: `TestCauseKeepsNoText`.
- redact.R4: `Op(name, err)` names the stage a failure happened in: its
  text is `<name>: <Cause(err)>`, and err stays in the chain for
  errors.Is and errors.As (a rejection, a timeout). `Fixed` is an error
  whose text Cuejack fixed. Test: `TestOpNamesTheStage`.

## Code map

`internal/redact/redact.go` (R1, R2); `internal/redact/cause.go` (R3, R4).
