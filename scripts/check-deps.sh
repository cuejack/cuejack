#!/bin/sh
# The cuejack binary stays pure Go: it must build without cgo.
set -eu
CGO_ENABLED=0 scripts/go-check.sh build -o /dev/null ./cmd/cuejack
