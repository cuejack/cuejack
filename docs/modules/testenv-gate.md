# Test environment: affected checks, the merge gate and the full run

## Purpose

Which checks run for a change, which for a merge and which before a
release, what counts as evidence that a check ran, and which review
checks a change triggers. Part of the
testenv module; its purpose, other rules and code map are in testenv.md;
the lanes are in testenv-lanes.md; the cache bound, the reports and the
logs are in testenv-tooling.md.

## Rules

- testenv.R25: Two uses, two defaults. The work loop and the merge gate
  run `make test` and `make race` with Go's test cache: a package whose
  code and Go-visible inputs did not change since it passed is not run
  again, so a change's cost is the packages it reaches (research note:
  one package changed, 10 of 48 ran, 176 s). The full run
  before a release is always fresh: no caller has to
  remember a variable. `GATE_FRESH=1` (`-count=1`) makes any run fresh;
  `COUNT=N` (`-count=N`) repeats the selected tests, the form for a
  flaky one (`make race PKGS=... RUN=... COUNT=50`).
  What the cache does not see, so a cached pass is not proof: what a
  child process inherits (environment variables the test did not read,
  such as git's or Node's settings), files outside the module root, the
  version of a tool the test starts, and the load (a flaky pass is
  cached as a pass; a fresh failure does not remove an older cached
  pass). Shown in six packages; the cheap part is
  closed (testenv.R21), the rest is the full run's.
- testenv.R56: `CHECK_SCRIPTS` in `scripts/affected.py` is the one list
  of the script tests of `check`: each with the files it reads (an entry
  ending in "/" a directory, any other a file), or none (always run, a
  second or two each). `affected.py --run-check-scripts` runs them in
  order for `make check`; the recipe names none itself.


## Code map

- `scripts/affected.py`: the script tests of check (testenv.R56).
