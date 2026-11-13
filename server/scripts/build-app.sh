#!/bin/bash
# Builds MacTab.app (menu bar app) into server/build/. Ad-hoc signed: on first
# launch, macOS asks for Screen Recording, and Accessibility must be allowed in
# System Settings → Privacy & Security for pen and touch input.
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=${OUT:-build/MacTab.app} # OUT=/elsewhere/MacTab.app for a test copy
VERSION=${VERSION:-0.1.0}
rm -rf "$OUT"
mkdir -p "$OUT/Contents/MacOS" "$OUT/Contents/Resources"
go build -trimpath -o "$OUT/Contents/MacOS/MacTab" ./cmd/mactab
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
mkdir "$TMP/AppIcon.iconset"
clang -fobjc-arc -O2 -o "$TMP/icon" scripts/icon.m -framework AppKit
"$TMP/icon" "$TMP/AppIcon.iconset" scripts/icon.png
iconutil -c icns -o "$OUT/Contents/Resources/AppIcon.icns" "$TMP/AppIcon.iconset"
cat > "$OUT/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>MacTab</string>
  <key>CFBundleDisplayName</key><string>MacTab</string>
  <key>CFBundleIdentifier</key><string>com.androidmac.mactab</string>
  <key>CFBundleExecutable</key><string>MacTab</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>${VERSION}</string>
  <key>CFBundleVersion</key><string>${VERSION}</string>
  <key>LSMinimumSystemVersion</key><string>14.0</string>
  <key>LSUIElement</key><true/>
  <key>CFBundleIconFile</key><string>AppIcon</string>
  <key>NSLocalNetworkUsageDescription</key><string>같은 네트워크의 Galaxy Tab과 연결해 화면과 펜 입력을 주고받습니다.</string>
  <key>NSBonjourServices</key><array><string>_androidmac._tcp</string></array>
</dict>
</plist>
PLIST
if [[ "${SKIP_INPUT_SHARE:-0}" != "1" && -f "../input-share/scripts/build.py" ]]; then
  echo "building input-share module..."
  python3 ../input-share/scripts/build.py --release
  mkdir -p "$OUT/Contents/Helpers"
  ditto ../input-share/.build/"MacTab Input Share.app" "$OUT/Contents/Helpers/MacTab Input Share.app"
  LSREG="/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
  if [[ -x "$LSREG" ]]; then
    "$LSREG" -u ../input-share/.build/"MacTab Input Share.app" >/dev/null 2>&1 || true
  fi
  rm -rf ../input-share/.build/"MacTab Input Share.app"
fi
# Ad-hoc signatures pin the macOS privacy grants (Screen Recording,
# Accessibility) to this exact build, so every rebuild needs them again and the
# old list entry silently stops applying. A fixed local identity keeps them:
# create a self-signed code-signing certificate named "MacTab Local" in the
# login keychain once (docs/mactab/design.md). Without it, sign ad hoc.
IDENTITY=${MACTAB_SIGN:-MacTab Local}
if security find-certificate -c "$IDENTITY" >/dev/null 2>&1; then
  codesign --force --sign "$IDENTITY" "$OUT"
else
  echo "note: no \"$IDENTITY\" certificate, signing ad hoc (privacy grants reset on each rebuild)"
  codesign --force --sign - "$OUT"
fi
echo "built $OUT"
