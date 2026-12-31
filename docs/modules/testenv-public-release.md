# Test environment: the public release

## Purpose

Prepare what a public release needs in one folder, from one commit, and
publish that folder step by step. The owner runs or approves the second part.
The source tree itself is testenv-export.md. Part of
the testenv module; its purpose and other rules are in testenv.md.

## Rules

- testenv.R77: Cuejack's version is the date of the release and the number of that
  day's release, `YY.MMDD.N`, without a leading zero (27.103.2), and `-beta` while the
  beta goes on: one constant of `scripts/version.sh`, never typed by hand. The tag
  `v26.1227.1-beta` is the truth. `scripts/version.sh` prints the version of HEAD
  without the `v`: its tag, else the last date tag with the distance and the commit,
  else the commit. With `--tag COMMIT`, which must be HEAD, a commit without a date tag gets the next one of today;
  one that has a tag keeps it, also after the day or the beta. A tag of any other form
  is no release. The count of a day runs over both forms. Runs at once in one repository, its
  worktrees too, give one commit one tag; the script does not ask the remote. So one
  machine releases, it fetches the tags before, and the push refuses a tag that the remote has
  on another commit. The mark ends once, with no other release at that time. A shallow
  clone is refused. The release and the phone app's upload take HEAD's commit once, at
  their start: its gate record is checked, it gets the tag and it is built. They stop when
  HEAD is another commit at the tag, before the build or after it. A dry run or a refused run makes no tag. Apple gets the three integers alone; the
  phone's Settings show the whole version and the build number. The number says from
  which release a program comes: a release of the phone alone leaves the Mac's as it
  is. Nothing orders two versions or asks that they are equal between machines; whether two
  can talk is the wire version alone (federation.R110). Test: `version-test.sh`,
  `release-test.sh`, the phone app's testflight-test.sh, `TestFollow`.
- testenv.R75: The public tree's CI is its `.github/workflows/ci.yml`, kept with the
  public texts:
  `make check` and `make test` on Linux and macOS, with a read-only token, no
  secret and each action pinned by commit. It installs Claude Code only for
  `claude plugin validate` and `claude plugin test`, which start no session.
  It is not in our own `.github/`, so it does not run in the private
  repository. Validation: actionlint, and the same two commands on the exported
  tree in a Linux container.

## Code map

- `scripts/version.sh`: the version.
