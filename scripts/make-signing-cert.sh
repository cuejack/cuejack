#!/bin/sh
# Creates the self-signed code signing identity "Cuejack Local Signing" in
# the login keychain, once. `make sign` then signs every build with it, so
# each build has the same designated requirement and macOS keeps cuejack's
# permissions across deploys. It says what it will do and asks first.
#
# macOS lets codesign use the key without a dialog only when the key's
# partition list names codesign (`-T /usr/bin/codesign` at import is not
# enough), so the script sets it; security asks for the keychain password
# in the terminal for that. With the identity already there, it only sets
# the partition list again (the same list: running it twice changes
# nothing more).
#
# Usage: scripts/make-signing-cert.sh [--keychain PATH [--password PW]]
#   --keychain PATH  use another keychain, for a test. Trust settings
#                    belong to the user, not to a keychain, so this skips
#                    the trust step.
#   --password PW    that keychain's password, for a test only: security
#                    then does not ask. Never give the login keychain's.
set -eu
name="Cuejack Local Signing"
openssl=/usr/bin/openssl # LibreSSL: its PKCS#12 file is one `security import` reads
keychain=$HOME/Library/Keychains/login.keychain-db
trust=yes
password=
usage="usage: scripts/make-signing-cert.sh [--keychain PATH [--password PW]]"
case "${1:-}" in
"") ;;
--keychain)
	keychain=${2:?--keychain needs a path}
	trust=no
	case "${3:-}" in
	"") ;;
	--password) password=${4:?--password needs the keychain password} ;;
	*)
		echo "$usage" >&2
		exit 2
		;;
	esac
	;;
*)
	echo "$usage" >&2
	exit 2
	;;
esac

# partition lets codesign (and Apple's tools) use the identity's key without
# a dialog. -l keeps it to this key: without it, every signing key in the
# keychain would get this list.
partition() {
	if [ -n "$password" ]; then
		security set-key-partition-list -S apple-tool:,apple:,codesign: -s -l "$name" -k "$password" "$keychain" >/dev/null
	else
		security set-key-partition-list -S apple-tool:,apple:,codesign: -s -l "$name" "$keychain" >/dev/null
	fi
}

confirm() {
	printf 'Continue? [y/N] '
	read -r answer || answer=
	case $answer in
	y | Y | yes) ;;
	*)
		echo "Nothing changed."
		exit 1
		;;
	esac
}
if [ "$(uname -s)" != Darwin ]; then
	echo "make-signing-cert: only macOS signs code this way; nothing to do" >&2
	exit 1
fi
if security find-identity -p codesigning "$keychain" 2>/dev/null | grep -qF "\"$name\""; then
	echo "$keychain already has the identity \"$name\":"
	security find-identity -p codesigning "$keychain" | grep -F "\"$name\"" | sed -n 1p
	cat <<EOF
This lets /usr/bin/codesign use its key without a dialog: it sets the key's
partition list to apple-tool:, apple:, codesign: (security
set-key-partition-list). security asks for the password of $keychain
in this terminal. Nothing else changes.
EOF
	confirm
	partition
	echo "Done: codesign uses the key without asking."
	exit 0
fi
if security find-certificate -c "$name" "$keychain" >/dev/null 2>&1; then
	echo "$keychain has a certificate \"$name\" without its private key; delete it in Keychain Access, then run this again." >&2
	exit 1
fi

cat <<EOF
This creates a code signing identity for Cuejack:
  1. A 2048-bit RSA key and a self-signed certificate "$name"
     (code signing only, valid 10 years), with $openssl in a private
     temporary directory that is deleted at the end.
  2. Imports the key and the certificate into $keychain.
     Only /usr/bin/codesign may use the key without asking.
  3. Sets the key's partition list to apple-tool:, apple:, codesign:
     (security set-key-partition-list), which codesign also needs to use
     the key without a dialog. security asks for the password of
     $keychain in this terminal.
EOF
if [ "$trust" = yes ]; then
	cat <<EOF
  4. Trusts the certificate for code signing, for your user only.
     macOS asks for your password.
EOF
fi
cat <<EOF
Nothing else changes. Undo: delete "$name" (certificate and key) in Keychain Access.
EOF
confirm

umask 077
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
$openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=$name" \
	-keyout "$tmp/key.pem" -out "$tmp/cert.pem" \
	-addext "basicConstraints=critical,CA:false" \
	-addext "keyUsage=critical,digitalSignature" \
	-addext "extendedKeyUsage=critical,codeSigning" 2>/dev/null
pass=$($openssl rand -hex 16)
$openssl pkcs12 -export -name "$name" -inkey "$tmp/key.pem" -in "$tmp/cert.pem" \
	-out "$tmp/identity.p12" -passout "pass:$pass"
security import "$tmp/identity.p12" -k "$keychain" -P "$pass" -T /usr/bin/codesign
partition
if [ "$trust" = yes ]; then
	# Not load-bearing: the designated requirement names the certificate,
	# not its trust, so signing works without it.
	security add-trusted-cert -r trustRoot -p codeSign -k "$keychain" "$tmp/cert.pem" ||
		echo "Trust was not set; make sign still works (the designated requirement does not depend on trust)." >&2
fi
echo "Created:"
security find-identity -p codesigning "$keychain" | grep -F "\"$name\"" | sed -n 1p
echo "make sign now signs bin/cuejack with it."
