#!/bin/sh
# Use the same cache keys across worktrees. Keep caller/configured Go flags.
set -eu
go=${GO:-go}
flags=$("$go" env GOFLAGS)
GOFLAGS="${flags:+$flags }-trimpath"; export GOFLAGS
exec "$go" "$@"
