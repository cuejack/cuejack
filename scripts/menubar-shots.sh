#!/bin/sh
# The browser checks of the menu bar's page, with its screenshots (make
# menubar-shots, testenv.R70): the real
# embedded page (internal/menubar/web/index.html) in headless Chromium with
# synthetic models that the Go presentation code shapes. No GUI, daemon,
# harness, network or native bridge effects. The checks run beside each
# other; one that fails fails the target. SHOTS_DIR names the output (default:
# a new temporary directory).
#
# PLAYWRIGHT_CORE names a playwright-core package directory and
# CHROME_HEADLESS a chrome-headless-shell binary. Without them the script
# takes those of $tools, which its own message tells how to install, once for
# each machine. With neither it says "not run" and fails; the gate reads that line.
slot_lane=light
slot_max_hold=10m
. "$(dirname "$0")/heavy-lane.sh"
set -eu
tools=${XDG_CACHE_HOME:-$HOME/.cache}/cuejack-page-checks
version=1.66.1
if [ -z "${PLAYWRIGHT_CORE:-}${CHROME_HEADLESS:-}" ]; then
	PLAYWRIGHT_CORE=$tools/node_modules/playwright-core
	CHROME_HEADLESS=$(find "$tools/browsers" -name chrome-headless-shell -type f 2>/dev/null | sort | tail -n 1)
	if [ ! -d "$PLAYWRIGHT_CORE" ] || [ -z "$CHROME_HEADLESS" ]; then
		echo "menubar-shots: not run: no browser for the page checks here; install it once: npm install --prefix '$tools' playwright-core@$version && PLAYWRIGHT_BROWSERS_PATH='$tools/browsers' node '$PLAYWRIGHT_CORE/cli.js' install chromium-headless-shell"
		exit 1
	fi
fi
: "${PLAYWRIGHT_CORE:?set PLAYWRIGHT_CORE to a playwright-core package directory}"
: "${CHROME_HEADLESS:?set CHROME_HEADLESS to a chrome-headless-shell binary}"
GO=${GO:-go}
out=${SHOTS_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/cuejack-menubar-shots.XXXXXX")}
models=$(mktemp -d "${TMPDIR:-/tmp}/cuejack-menubar-models.XXXXXX")
trap 'rm -rf "$models"' EXIT
mkdir -p "$out"
# Each fixture's test must have run and passed: go test is content with fewer.
fixtures="TestPopoverPresentationFixture TestHomeFixture TestSwarmFixture TestTokensFixture TestLimitsFixture TestEveryQuestion TestFinishedLine TestQuietLobby"
CUEJACK_POPOVER_FIXTURE="$models/popover.json" CUEJACK_HOME_FIXTURE="$models" CUEJACK_TOKENS_FIXTURE="$models/tokens.json" \
	CUEJACK_LIMITS_FIXTURE="$models/limits.json" \
	"$GO" test ./internal/menubar -v -run "^($(echo "$fixtures" | tr ' ' '|'))\$" -count=1 >"$models/fixtures.log" 2>&1 || {
	tail -n 40 "$models/fixtures.log"
	exit 1
}
for test in $fixtures; do
	grep -q "^--- PASS: $test " "$models/fixtures.log" || {
		echo "menubar-shots: failed: the fixture $test did not run"
		exit 1
	}
done
# check NAME ARGS: one page check, whose pass is a file of its own.
check() {
	name=$1
	shift
	start=$(date +%s)
	if node "internal/menubar/web/$name.cjs" "$PLAYWRIGHT_CORE" "$CHROME_HEADLESS" "$@" >"$models/$name.log" 2>&1; then
		: >"$models/$name.passed"
		echo "menubar-shots: $name $(($(date +%s) - start))s"
	else
		tail -n 40 "$models/$name.log"
	fi
}
others="home-render questions-render sheet-render finished-render quiet-render themes-render settings-render first-start-render"
check render "$models/popover.json" "$out" &
for name in $others; do check "$name" "$models" & done
wait
mv "$models"/menubar-*.png "$out"/
echo "menu bar shots in $out"
# Every page check of the directory must have passed, so one that is not in the
# list fails.
failed=
for file in internal/menubar/web/*render.cjs; do
	name=$(basename "$file" .cjs)
	[ -e "$models/$name.passed" ] || failed="$failed $name"
done
for name in $others; do [ -e "internal/menubar/web/$name.cjs" ] || failed="$failed $name"; done
if [ -n "$failed" ]; then
	echo "menubar-shots: failed:$failed"
	exit 1
fi
echo "menubar-shots: passed"
