# Test environment: the public source tree

## Purpose

Make the source tree that a public release shows from a commit of this
repository, without the owner's private data and our working records. The
export makes a git commit of that tree and runs its checks; it publishes
nothing. A reader of what is
new guards the tree; the scan is only a net against our own accidents. Part of
the testenv module; its purpose and other rules are in testenv.md.

## Rules

- testenv.R78: One constant, `service.PhoneApp`, says whether the build offers
  the phone app. Its value comes from a line in private marks, so the public
  tree has the other value with no edit and no second file. What reads it:
  menubar.R288 and the consent page (remote.R17). Tests: `TestApproveIn`,
  `TestFirstFailedPollKnowsThePhoneApp`.
- testenv.R67: In a tree without the phone app a test that compares with one
  of its files skips (`testenv.PhoneApp`), and the capability records' test
  skips where no record directory exists; a tree with either fails as
  before. Test: `internal/cli/capability_conformance_test.go`.
- testenv.R66: `THIRD_PARTY_NOTICES.md` holds the license texts of all that
  the program links. `scripts/notices.py` makes the part below its mark from
  `go list -deps ./cmd/cuejack` for darwin and linux and the license files
  of the module cache, with Go's own; `make check` fails when a dependency
  changed and the file did not. A module without a license file, or with a
  text that is not word for word a reviewed one (`REVIEWED`, by SHA-256),
  fails: a familiar phrase is no approval. What is no Go module (icons) is
  written by hand above the mark. The app bundle carries the file. Test:
  `scripts/notices-test.py`.

## Code map

- `scripts/notices.py`: the third-party notices.
- `internal/testenv/testenv.go`: `PhoneApp`.
- `internal/service/phoneapp.go`: `PhoneApp`, the build's own.
