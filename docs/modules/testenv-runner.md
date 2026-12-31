# Test environment: the runner that judges a candidate

## Purpose

Which runner judges a merge candidate, and what a change to the runner
selects: the base's runner, the runner tests, the iOS runner files. Part
of the testenv module; its purpose, other rules and code map are in
testenv.md; the selection, the gate and the full runs are in
testenv-gate.md.

These are the maintainer's tools; the public tree does not have them.

## Rules

- testenv.R39: The runner that judges a candidate comes from the base, so
  a change to the selection cannot judge itself.

## Code map

