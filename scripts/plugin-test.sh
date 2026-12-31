#!/bin/sh
# Validates the Claude Code plugins (`claude plugin validate`: each manifest,
# hooks module and state contract) and runs their own tests (`claude plugin
# test`) in a temporary HOME and CLAUDE_CONFIG_DIR: the cuejack plugin and
# its companion cuejack-notices, or the one named (plugin or notices). Each
# is tested as it is installed: a copy with the files of shared/ in its
# hooks/, as `cuejack integrate claude` writes it. The command starts no
# session and reads no credentials. A missing claude binary fails the check:
# it is never skipped. The tests need Claude Code 2.1.294 or newer
# (mock.session).
set -eu
claude=${CLAUDE:-claude}
if ! command -v "$claude" >/dev/null 2>&1; then
	echo "plugin-test: $claude not found; the plugin tests need Claude Code" >&2
	exit 1
fi
root=$(cd "$(dirname "$0")/../integrations/claude-code" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/home" "$tmp/config"
for name in ${1:-plugin notices}; do
	plugin=$tmp/$name
	cp -R "$root/$name" "$plugin"
	cp "$root/shared/"* "$plugin/hooks/"
	HOME="$tmp/home" CLAUDE_CONFIG_DIR="$tmp/config" "$claude" plugin validate "$plugin" >"$tmp/validate" 2>&1 || {
		cat "$tmp/validate" >&2
		exit 1
	}
	HOME="$tmp/home" CLAUDE_CONFIG_DIR="$tmp/config" "$claude" plugin test "$plugin"
done
