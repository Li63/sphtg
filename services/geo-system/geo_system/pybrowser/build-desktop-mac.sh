#!/usr/bin/env bash
set -Eeuo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUTPUT_REL="${1:-dist/darwin-arm64}"
OUTPUT="$HERE/$OUTPUT_REL"
WORK="$HERE/build/desktop-mac"
VENV="$WORK/venv"
PYTHON="$VENV/bin/python"
CHROME="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "build-desktop-mac.sh must run on macOS" >&2
  exit 1
fi

case "$OUTPUT" in
  "$HERE"/dist/*) ;;
  *)
    echo "output must stay under $HERE/dist" >&2
    exit 1
    ;;
esac

command -v uv >/dev/null 2>&1 || {
  echo "uv is required (brew install uv)" >&2
  exit 1
}

if [[ -x "$PYTHON" ]]; then
  current_version="$($PYTHON -c 'import sys; print(f"{sys.version_info.major}.{sys.version_info.minor}")')"
  if [[ "$current_version" != "3.12" ]]; then
    rm -rf "$VENV"
  fi
fi

if [[ ! -x "$PYTHON" ]]; then
  mkdir -p "$WORK"
  uv venv --python 3.12 "$VENV"
fi

uv pip install --python "$PYTHON" -r "$HERE/requirements-desktop.txt"

rm -rf "$OUTPUT" "$WORK/pyinstaller"
mkdir -p "$OUTPUT" "$WORK/pyinstaller"

cd "$HERE"
"$PYTHON" -m PyInstaller --noconfirm --clean \
  --distpath "$OUTPUT" \
  --workpath "$WORK/pyinstaller" \
  geo_pybrowser_stdio.spec

SIDECAR="$OUTPUT/geo-pybrowser-stdio"
if [[ ! -x "$SIDECAR" ]]; then
  echo "desktop sidecar output is incomplete: $SIDECAR" >&2
  exit 1
fi

unset GEO_PYBROWSER_CHROMIUM_PATH
"$SIDECAR" --selfcheck

if [[ "${GEO_SKIP_CHROME_SELFCHECK:-0}" != "1" ]]; then
  if [[ ! -x "$CHROME" ]]; then
    echo "Google Chrome Stable is required for the macOS integration package" >&2
    exit 1
  fi
  GEO_PYBROWSER_CHROMIUM_PATH="$CHROME" "$SIDECAR" --selfcheck-chrome
fi

(cd "$OUTPUT" && shasum -a 256 geo-pybrowser-stdio > SHA256SUMS)
echo "macOS desktop sidecar ready: $OUTPUT"
