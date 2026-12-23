#!/bin/bash
set -e

echo "===================================="
echo "  RWC macOS Build Script"
echo "===================================="
echo

echo "[1/5] Building Go server..."
cd server
GOOS=darwin GOARCH=arm64 go build -o ../app/server_binaries/rwc-server .
echo "OK: rwc-server (arm64)"
./cmd/rwc-vision/build.sh
if [ "${RWC_SKIP_FACE_MODEL:-}" = "1" ]; then
  echo "WARNING: RWC_SKIP_FACE_MODEL=1 — the app ships without the face model (人物识别 will wait for it)"
else
  ./cmd/rwc-vision/model/build-auraface-coreml.sh "${RWC_MODEL_WORK:-$HOME/Library/Caches/RWC-build/auraface}" ../app/server_binaries
fi
cd ..

echo
echo "[2/5] Getting Flutter dependencies..."
cd app
flutter pub get

echo
echo "[3/5] Building Flutter macOS app..."
flutter build macos --release

echo
echo "[4/5] Copying Go server to bundle..."
APP_ROOT="build/macos/Build/Products/Release/rwc_app.app"
APP_BIN="$APP_ROOT/Contents/MacOS"
cp server_binaries/rwc-server server_binaries/rwc-vision "$APP_BIN/"
chmod +x "$APP_BIN/rwc-server" "$APP_BIN/rwc-vision"
APP_RES="$APP_ROOT/Contents/Resources"
if [ -d server_binaries/AuraFace-v1.mlmodelc ]; then
  rm -rf "$APP_RES/AuraFace-v1.mlmodelc"
  ditto server_binaries/AuraFace-v1.mlmodelc "$APP_RES/AuraFace-v1.mlmodelc"
  cp server_binaries/AuraFace-v1-LICENSE.txt server_binaries/AuraFace-v1-NOTICE.txt "$APP_RES/"
fi

echo
echo "[5/5] Signing..."
if [ -z "$DEVELOPER_ID" ]; then
  echo "ERROR: set DEVELOPER_ID to your signing identity, e.g.:"
  echo "  security find-identity -v -p codesigning"
  echo '  export DEVELOPER_ID="Developer ID Application: Your Name (TEAMID)"'
  exit 1
fi

# Sign inside-out: nested frameworks first, then the embedded helper binary,
# then re-seal the whole bundle. Re-signing the .app with a real identity
# invalidates Flutter's original framework signatures, so they MUST be
# re-signed too or the app crashes at launch ("code signature not valid").
for fw in "$APP_ROOT"/Contents/Frameworks/*.framework; do
  [ -e "$fw" ] || continue
  codesign --force --options runtime --timestamp \
    --sign "$DEVELOPER_ID" "$fw"
done
for helper in rwc-server rwc-vision; do
  codesign --force --options runtime --timestamp \
    --sign "$DEVELOPER_ID" "$APP_BIN/$helper"
done
codesign --force --options runtime --timestamp \
  --sign "$DEVELOPER_ID" "$APP_ROOT"

echo
echo "Verifying signature..."
codesign --verify --deep --strict --verbose=2 "$APP_ROOT"
spctl -a -vvv -t exec "$APP_ROOT" || echo "NOTE: spctl may warn until the app is notarized (not required for local self-use)."

echo
echo "===================================="
echo "  BUILD COMPLETE!"
echo "===================================="
echo "Output: app/$APP_ROOT"
ls -lh "$APP_BIN/"
cd ..
