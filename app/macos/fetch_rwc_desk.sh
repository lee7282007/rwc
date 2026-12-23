#!/bin/sh
# Puts RWCDesk.app (任我存远程桌面, rwc's build of RustDesk) into
# app/server_binaries, where the Mac build bundles it into rwc.app
# (Contents/Helpers) for 远程桌面: rwc then copies it into place
# itself, with nothing to download.
#
# It is built from rwc's RustDesk fork, branch rwc/$V (see
# docs/rwc-desk.md). Pass the built app, or it is taken from where the
# fork is built on the Mac mini.
set -e
V=1.5.3
SRC=${1:-/Volumes/DataDrive/rustdesk-build/rustdesk/flutter/build/macos/Build/Products/Release/RWCDesk.app}
cd "$(dirname "$0")/../server_binaries"
have=$(defaults read "$SRC/Contents/Info" CFBundleShortVersionString 2>/dev/null || true)
if [ "$have" != "$V" ]; then
  echo "$SRC is not RWCDesk $V (it is '${have:-missing}')" >&2
  exit 1
fi
rm -rf RWCDesk.app RustDesk.app
ditto "$SRC" RWCDesk.app
xattr -dr com.apple.quarantine RWCDesk.app 2>/dev/null || true
echo "RWCDesk $V is in $PWD/RWCDesk.app"
