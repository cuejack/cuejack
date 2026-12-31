#!/bin/sh
# Package the same pure-Go binary used by the CLI. APP_SIGN=0 is for
# automated packaging checks: never inspect a keychain in those checks.
set -eu
for asset in assets/brand/AppIcon.icns assets/brand/menubar-idle.pdf assets/brand/menubar-working.pdf assets/brand/menubar-needs-you.pdf assets/brand/menubar-needs-you-dark.pdf; do
 if [ ! -f "$asset" ]; then
  echo "app: required brand resource is missing: $asset" >&2
  exit 1
 fi
done
app=bin/Cuejack.app
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/assets/brand"
CGO_ENABLED=0 scripts/go-check.sh build -ldflags "-X main.version=${VERSION:-dev}" -o "$app/Contents/MacOS/cuejack" ./cmd/cuejack
# Apple takes integers only; cuejack version has the mark and the commit.
number=$(printf '%s\n' "${VERSION:-dev}" | sed -nE 's/^([0-9]+\.[0-9]+\.[0-9]+)(-.*)?$/\1/p')
number=${number:-0.0.0}
cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>dev.cuejack.mac</string>
<key>CFBundleName</key><string>Cuejack</string>
<key>CFBundleDisplayName</key><string>Cuejack</string>
<key>CFBundleExecutable</key><string>cuejack</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>$number</string>
<key>CFBundleVersion</key><string>$number</string>
<key>CFBundleIconFile</key><string>AppIcon.icns</string>
<key>LSUIElement</key><true/>
<key>LSMinimumSystemVersion</key><string>14.0</string>
<key>NSHighResolutionCapable</key><true/>
</dict></plist>
PLIST
# Replace resources with the checked-in masters, without regenerating artwork.
rm -f "$app/Contents/Resources/AppIcon.icns" "$app/Contents/Resources/assets/brand/"*.pdf
# The license texts of what the binary holds go with it.
cp THIRD_PARTY_NOTICES.md "$app/Contents/Resources/THIRD_PARTY_NOTICES.md"
cp assets/brand/AppIcon.icns "$app/Contents/Resources/AppIcon.icns"
for state in idle working needs-you needs-you-dark; do
 asset="assets/brand/menubar-$state.pdf"
 cp "$asset" "$app/Contents/Resources/$asset"
done
if [ "${APP_SIGN:-1}" = 1 ]; then
 # The identity: $APP_SIGN_IDENTITY (a name or SHA-1 hash), else the
 # Developer ID Application identity of $APPLE_TEAM_ID, when that is
 # set, in the login keychain, else "Cuejack Local Signing" (scripts/sign.sh picks it).
 # A Developer ID signature also gets a secure timestamp, which
 # notarization requires. Hardened runtime needs no entitlement here: the
 # binary has no JIT or writable code (purego's callbacks are static
 # trampolines) and loads only Apple-signed system frameworks.
 identities=$(security find-identity -v -p codesigning 2>/dev/null || true)
 identity=${APP_SIGN_IDENTITY:-}
 if [ -n "$identity" ]; then
  line=$(printf '%s\n' "$identities" | awk -v id="$identity" 'index($0, " " id " ") || index($0, "\"" id "\"") { print; exit }')
 elif [ -n "${APPLE_TEAM_ID:-}" ]; then
  line=$(printf '%s\n' "$identities" | awk -v t="($APPLE_TEAM_ID)\"" 'index($0, "\"Developer ID Application: ") && index($0, t) { print; exit }')
  identity=$(printf '%s\n' "$line" | awk '{ print $2 }')
 else
  line= APPLE_TEAM_ID="(APPLE_TEAM_ID is not set)"
 fi
 name=$(printf '%s\n' "$line" | sed -n 's/^[^"]*"\(.*\)"$/\1/p')
 case "$name" in
 "Developer ID Application: "*) export CUEJACK_SIGN_TIMESTAMP=1 ;;
 esac
 if [ -n "$identity" ]; then
  export CUEJACK_SIGN_IDENTITY="$identity"
  echo "app: signing with ${name:-$identity}"
 else
  unset CUEJACK_SIGN_IDENTITY
  echo "app: no Developer ID Application identity of team $APPLE_TEAM_ID; signing with the local identity"
 fi
 # Inner code first, then the bundle (no --deep).
 scripts/sign.sh "$app/Contents/MacOS/cuejack" dev.cuejack.mac
 scripts/sign.sh "$app" dev.cuejack.mac
fi
echo "app: built $app"
