#!/usr/bin/env bash
# Wraps the macOS binary in a minimal .app bundle with an ad-hoc signature (no developer identity; signing
# with a certificate and notarization are phase 4, pending approval).
set -euo pipefail
bin=${1:?usage: desktop-macos-bundle.sh <binary>}
out="$(dirname "$bin")/DroidFleet.app"
# Rebuild from scratch: overwriting a binary in place inside a bundle macOS has already run makes the kernel
# kill the new one (its cached signature no longer matches).
rm -rf "$out"
mkdir -p "$out/Contents/MacOS"
cp "$bin" "$out/Contents/MacOS/DroidFleet"
cat > "$out/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>DroidFleet</string>
  <key>CFBundleDisplayName</key><string>DroidFleet</string>
  <key>CFBundleIdentifier</key><string>dev.droidfleet.desktop</string>
  <key>CFBundleExecutable</key><string>DroidFleet</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>0.1.0</string>
  <key>CFBundleVersion</key><string>1</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>NSHighResolutionCapable</key><true/>
</dict></plist>
PLIST
# Ad-hoc signature over the whole bundle (Info.plist included), as Apple Silicon requires for any code.
if command -v codesign >/dev/null; then
  codesign --force --sign - "$out"
  codesign --verify --strict "$out"
fi
echo "built $out (ad-hoc signed, no developer identity)"
