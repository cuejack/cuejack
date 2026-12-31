#!/bin/sh
# Signs a cuejack binary with the stable identifier dev.cuejack.mac, so
# macOS keeps the binary's permissions (Files and Folders, Login Items)
# across rebuilds: it keys them to the designated requirement, which a
# certificate keeps stable and an ad-hoc signature (a hash of each build)
# does not.
#
# The identity is $CUEJACK_SIGN_IDENTITY (a name or SHA-1 hash, such as a
# Developer ID), else "Cuejack Local Signing" from the login keychain
# (scripts/make-signing-cert.sh creates it), else ad-hoc with a warning.
# $CUEJACK_SIGN_KEYCHAIN searches another keychain (for a test).
# CUEJACK_SIGN_TIMESTAMP=1 adds a secure timestamp (Developer ID, for
# notarization; it asks Apple's timestamp server). CUEJACK_SIGN_DRY_RUN=1
# prints the codesign command instead of running it.
#
# Usage: scripts/sign.sh BINARY [IDENTIFIER]  (default dev.cuejack.mac)
set -eu
bin=${1:?usage: scripts/sign.sh BINARY [IDENTIFIER]}
id=${2:-dev.cuejack.mac}
name="Cuejack Local Signing"
if [ "$(uname -s)" != Darwin ]; then
	echo "sign: not macOS, $bin is not signed"
	exit 0
fi
keychain=${CUEJACK_SIGN_KEYCHAIN:-$HOME/Library/Keychains/login.keychain-db}
identity=${CUEJACK_SIGN_IDENTITY:-}
if [ -z "$identity" ]; then
	# The hash, not the name: two certificates with one name are ambiguous.
	identity=$(security find-identity -p codesigning "$keychain" 2>/dev/null |
		awk -v n="\"$name\"" 'index($0, n) { print $2; exit }')
fi
set -- --force --identifier "$id" --options runtime
if [ -n "${CUEJACK_SIGN_KEYCHAIN:-}" ]; then
	set -- "$@" --keychain "$CUEJACK_SIGN_KEYCHAIN"
fi
if [ "${CUEJACK_SIGN_TIMESTAMP:-0}" = 1 ]; then
	set -- "$@" --timestamp
fi
if [ "${CUEJACK_SIGN_DRY_RUN:-0}" = 1 ]; then
	echo "sign: codesign $* --sign ${identity:--} $bin"
	exit 0
fi
if [ -n "$identity" ]; then
	codesign "$@" --sign "$identity" "$bin"
else
	echo "sign: WARNING: no signing identity (set CUEJACK_SIGN_IDENTITY, or run scripts/make-signing-cert.sh once)." >&2
	echo "sign: WARNING: signed ad-hoc: macOS treats every build as a new program and asks for the protected folders again after each deploy." >&2
	codesign "$@" --sign - "$bin"
fi
codesign -d -r- "$bin" 2>&1 | sed -n 's/^#* *designated => /sign: designated requirement: /p'
