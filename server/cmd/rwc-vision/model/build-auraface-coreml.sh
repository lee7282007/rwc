#!/bin/bash
# Builds AuraFace-v1.mlmodelc (a Core ML ML Program with float16 weights) from
# the pinned AuraFace-v1 glintr100.onnx, and places it in <out_dir> with the
# model's licence (AuraFace-v1-LICENSE.txt) and RWC's notice
# (AuraFace-v1-NOTICE.txt). The model is never committed: it is downloaded,
# checksum-verified, converted, compiled and parity-checked here.
#
# Usage: build-auraface-coreml.sh <work_dir> <out_dir>
#   work_dir  download cache, Python venv and uv cache (~1.8 GB during a build;
#             only the 249 MB onnx and the licence stay afterwards)
#   out_dir   receives AuraFace-v1.mlmodelc (~125 MB) and the two text files
# Environment:
#   RWC_MODEL_WRITE_REF=1  write server/faces/auraface_pattern_ref.json
#                               instead of checking it (only when the pins change)
#   RWC_MODEL_KEEP_WORK=1  keep the venv, the uv cache and the intermediate
#                               models in work_dir
#   HTTPS_PROXY                 used by curl and uv when set; never set here
# Needs: macOS arm64, full Xcode (xcrun coremlcompiler), uv (brew install uv),
# and network, unless the output is already up to date.
set -euo pipefail

REV=af6d057c9b0ec4071d4c49c80e3539258798b609
BASE="https://huggingface.co/fal/AuraFace-v1/resolve/$REV"
ONNX_SHA=a7933ea5330113b01c9b60351d8f4c33003f145d8470ac5f0e52ee2effe25c60
LICENSE_SHA=609e2cb599f84aaa41d8ef29d8fdb04d164fab22e8d9292ca34a599d0f56a338
WEIGHTS_SHA=c189aaf7d6758dafb1603b4ea7f7c2161b69639434ddbce800e0cc632b26d7e0
MODEL=AuraFace-v1.mlmodelc

USAGE="usage: build-auraface-coreml.sh <work_dir> <out_dir>"
HERE="$(cd "$(dirname "$0")" && pwd)"
WORK="${1:?$USAGE}"
OUT="${2:?$USAGE}"

fail() {
  echo "build-auraface-coreml: $*" >&2
  exit 1
}
sha_of() { shasum -a 256 "$1" | cut -d' ' -f1; }

mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

# Up to date: the pinned weights, the licence and the notice are in place.
# Checked first, so a build with nothing to do needs no network and no tools.
if [ -f "$OUT/$MODEL/weights/weight.bin" ] && [ -f "$OUT/AuraFace-v1-LICENSE.txt" ] &&
  [ -f "$OUT/AuraFace-v1-NOTICE.txt" ] && [ "$(sha_of "$OUT/$MODEL/weights/weight.bin")" = "$WEIGHTS_SHA" ]; then
  echo "OK (up to date): $OUT/$MODEL"
  exit 0
fi

command -v uv >/dev/null 2>&1 || fail "uv not found; install it with: brew install uv"
xcrun --find coremlcompiler >/dev/null 2>&1 ||
  fail "xcrun coremlcompiler not found; install full Xcode and select it with xcode-select -s"

mkdir -p "$WORK"
WORK="$(cd "$WORK" && pwd)"
ONNX="$WORK/glintr100.onnx"
LICENSE="$WORK/LICENSE.md"

# fetch <url> <sha256> <file>: downloads url to file unless file already has that sha256.
fetch() {
  if [ -f "$3" ] && [ "$(sha_of "$3")" = "$2" ]; then return 0; fi
  rm -f "$3.part"
  curl -fL --retry 3 -o "$3.part" "$1" || fail "download failed: $1 (check the network or HTTPS_PROXY)"
  echo "$2  $3.part" | shasum -a 256 -c - >/dev/null || fail "checksum mismatch: $1"
  mv "$3.part" "$3"
}

echo "[1/6] download"
fetch "$BASE/glintr100.onnx" "$ONNX_SHA" "$ONNX"
fetch "$BASE/LICENSE.md" "$LICENSE_SHA" "$LICENSE"

echo "[2/6] python env"
export UV_CACHE_DIR="$WORK/uv-cache"
[ -x "$WORK/venv/bin/python" ] || uv venv --python 3.12 "$WORK/venv"
uv pip install --quiet --python "$WORK/venv/bin/python" -r "$HERE/requirements-auraface.txt"

echo "[3/6] convert"
rm -rf "$WORK/AuraFace-v1.mlpackage" "$WORK/$MODEL"
"$WORK/venv/bin/python" "$HERE/convert_auraface.py" "$ONNX" "$WORK/AuraFace-v1.mlpackage"

echo "[4/6] compile"
xcrun coremlcompiler compile "$WORK/AuraFace-v1.mlpackage" "$WORK" >/dev/null

echo "[5/6] parity"
REF_MODE=--check-ref
if [ "${RWC_MODEL_WRITE_REF:-}" = "1" ]; then REF_MODE=--write-ref; fi
"$WORK/venv/bin/python" "$HERE/check_auraface.py" "$ONNX" "$WORK/AuraFace-v1.mlmodelc" "$REF_MODE" "$HERE/../../../faces/auraface_pattern_ref.json"

echo "[6/6] place"
[ "$(sha_of "$WORK/$MODEL/weights/weight.bin")" = "$WEIGHTS_SHA" ] || fail "compiled weights differ from the pinned build"
rm -rf "$OUT/$MODEL"
ditto "$WORK/$MODEL" "$OUT/$MODEL"
cp "$LICENSE" "$OUT/AuraFace-v1-LICENSE.txt"
cp "$HERE/AuraFace-v1-NOTICE.txt" "$OUT/AuraFace-v1-NOTICE.txt"

if [ "${RWC_MODEL_KEEP_WORK:-}" != "1" ]; then
  rm -rf "$WORK/venv" "$WORK/uv-cache" "$WORK/AuraFace-v1.mlpackage" "$WORK/$MODEL"
fi
echo "OK: $OUT/$MODEL"
