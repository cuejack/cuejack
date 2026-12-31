#!/bin/sh
# Cuejack's version is the date of the release: YY.MMDD.N, without a leading
# zero (27.103.2 is the second release of 3 January 2027), and the mark of the
# beta. Git tags are the truth, with a "v" before the version; what is shown has
# no "v" (testenv.R77).
#
#   scripts/version.sh        the version of HEAD: its tag, else the last tag with the
#                             distance and the commit (26.1227.1-beta-3-gabc1234),
#                             or the commit alone where no date tag is known
#   scripts/version.sh --tag COMMIT
#                             the same for a release of COMMIT, which must be HEAD: without
#                             a tag it gets the next one of today, the local date
set -eu
# Empty when the beta ends. The count of a day goes on over both forms.
mark=-beta
# The one form of a version of ours.
form='[0-9][0-9]\.([1-9]|1[0-2])(0[1-9]|[12][0-9]|3[01])\.[1-9][0-9]*(-beta)?'
ours() { git tag "$@" | grep -Ex "v($form)" || :; }

case "$#:${1:-}" in
0:)
	set -- --exclude '*'
	for tag in $(ours --merged HEAD); do
		[ "$1" = --match ] || set --
		set -- --match "$tag" "$@"
	done
	version=$(git describe --tags --dirty --always "$@")
	echo "${version#v}"
	exit
	;;
2:--tag) commit=$(git rev-parse --verify "$2^{commit}") ;;
*)
	echo "usage: version.sh [--tag COMMIT]" >&2
	exit 2
	;;
esac

fail() {
	echo "version: FAILED: $*" >&2
	exit 1
}
head=$(git rev-parse --verify HEAD)
[ "$head" = "$commit" ] || fail "HEAD is $head now, not $commit"
# Without its history a clone can miss the tags of today.
[ "$(git rev-parse --is-shallow-repository)" = false ] ||
	fail "the repository is shallow: fetch its history and tags first (git fetch --unshallow --tags)"
day=$(date +%y.%m%d | sed 's/\.0/./')
n=1 failures=0
# Runs at the same time need no lock: git makes a tag only once, and a run
# passes a number only when it saw its tag. So a run that finds the number of
# another run on this commit taken sees, at its next turn, that the commit has a tag.
while :; do
	tag=$(ours --points-at "$commit" | head -n 1)
	[ -z "$tag" ] || break
	if [ -n "$(git tag --list "v$day.$n" "v$day.$n-beta")" ]; then
		n=$((n + 1))
	elif why=$(git update-ref "refs/tags/v$day.$n$mark" "$commit" "" 2>&1); then
		tag=v$day.$n$mark
		break
	else
		failures=$((failures + 1))
		[ "$failures" -lt 50 ] || fail "cannot make the tag v$day.$n$mark: $why"
		sleep 0.1
	fi
done
echo "${tag#v}"
