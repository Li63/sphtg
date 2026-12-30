#!/usr/bin/env bash
set -Eeuo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SYSTEM_ROOT="$(cd "$ROOT/.." && pwd)"
REPOSITORY_ROOT="$(cd "$SYSTEM_ROOT/.." && pwd)"
VERSION="0.2.106"
ORIGIN="https://geo.shanxiqilaike.com"
LOCAL_BUILD=0
ACCEPTANCE_BUILD=0
SKIP_GATE=0
SKIP_SIDECAR=0

usage() {
  cat <<'EOF'
Usage: scripts/package-mac.sh [options]

Build an unsigned, ad-hoc-signed Apple Silicon integration package. The
default package uses the production HTTPS enterprise origin and excludes the
desktopdev-only local controls.

Options:
  --version <x.y.z>       Package version (default: 0.2.106)
  --origin <url>          HTTPS enterprise origin
                          (default: https://geo.shanxiqilaike.com)
  --local-origin <url>    Explicit loopback HTTP origin for local development;
                          enables the desktopdev build tag
  --acceptance-dry-run    Build a separate HTTPS acceptance-only app with
                          pre-submit simulation enabled (never final-submit)
  --skip-gate             Reuse a separately completed prepackage gate
  --skip-sidecar          Reuse dist/darwin-arm64/geo-pybrowser-stdio
  -h, --help              Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      VERSION="${2:?missing version}"
      shift 2
      ;;
    --origin)
      ORIGIN="${2:?missing origin}"
      shift 2
      ;;
    --local-origin)
      ORIGIN="${2:?missing local origin}"
      LOCAL_BUILD=1
      shift 2
      ;;
    --acceptance-dry-run)
      ACCEPTANCE_BUILD=1
      shift
      ;;
    --skip-gate)
      SKIP_GATE=1
      shift
      ;;
    --skip-sidecar)
      SKIP_SIDECAR=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

[[ "$(uname -s)" == "Darwin" ]] || {
  echo "package-mac.sh must run on macOS" >&2
  exit 1
}
[[ "$(uname -m)" == "arm64" ]] || {
  echo "the current internal package supports Apple Silicon only" >&2
  exit 1
}
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || {
  echo "version must use x.y.z" >&2
  exit 1
}
if [[ "$ACCEPTANCE_BUILD" -eq 1 ]]; then
  [[ "$LOCAL_BUILD" -eq 0 && "$ORIGIN" == "https://geo.shanxiqilaike.com" ]] || {
    echo "acceptance dry-run builds require the fixed production HTTPS origin" >&2
    exit 1
  }
fi
if [[ "$LOCAL_BUILD" -eq 1 ]]; then
  [[ "$ORIGIN" =~ ^http://(127\.0\.0\.1|localhost)(:[0-9]+)?$ ]] || {
    echo "local macOS builds only accept a loopback HTTP origin" >&2
    exit 1
  }
else
  [[ "$ORIGIN" =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?/?$ ]] || {
    echo "online macOS builds require an HTTPS origin without path, credentials, query, or fragment" >&2
    exit 1
  }
fi

for command in node npm uv hdiutil codesign shasum git python3; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "required command not found: $command" >&2
    exit 1
  }
done

if ! SOURCE_STATUS="$(git -C "$REPOSITORY_ROOT" status --porcelain --untracked-files=all)"; then
  echo "desktop package source status could not be read" >&2
  exit 1
fi
[[ -z "$SOURCE_STATUS" ]] || {
  echo "desktop package source tree must be clean" >&2
  exit 1
}
[[ "$SKIP_SIDECAR" -eq 0 ]] || {
  echo "release provenance requires a freshly built sidecar; --skip-sidecar is not allowed" >&2
  exit 1
}
SOURCE_COMMIT="$(git -C "$REPOSITORY_ROOT" rev-parse --verify 'HEAD^{commit}')"
[[ "$SOURCE_COMMIT" =~ ^[0-9a-f]{40}$ ]] || {
  echo "desktop package source commit is invalid" >&2
  exit 1
}
CLIENT_VERSION="$(sed -nE 's/^[[:space:]]*const Client = "([^"]+)"$/\1/p' "$ROOT/internal/version/version.go")"
[[ "$CLIENT_VERSION" == "$VERSION" ]] || {
  echo "package version $VERSION does not match client version ${CLIENT_VERSION:-missing}" >&2
  exit 1
}
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

GO_BIN="${GEO_GO_BIN:-$(command -v go || true)}"
[[ -x "$GO_BIN" ]] || {
  echo "Go is required; optionally set GEO_GO_BIN" >&2
  exit 1
}

if [[ "$SKIP_GATE" -eq 0 ]]; then
  REPORT_DIR="/tmp/geo-desktop-login/mac-package-$(date +%Y%m%d-%H%M%S)-$$"
  python3 "$SYSTEM_ROOT/scripts/run-desktop-login-prepackage.py" --report-dir "$REPORT_DIR"
fi

SIDECAR_DIR="$SYSTEM_ROOT/pybrowser/dist/darwin-arm64"
SIDECAR="$SIDECAR_DIR/geo-pybrowser-stdio"
if [[ "$SKIP_SIDECAR" -eq 0 ]]; then
  "$SYSTEM_ROOT/pybrowser/build-desktop-mac.sh"
fi
[[ -x "$SIDECAR" ]] || {
  echo "missing macOS sidecar: $SIDECAR" >&2
  exit 1
}

cd "$ROOT"
WAILS_ARGS=(
  build
  -clean
  -platform darwin/arm64
  -ldflags "-X main.compiledEnterpriseOrigin=$ORIGIN"
)
if [[ "$LOCAL_BUILD" -eq 1 ]]; then
  WAILS_ARGS+=( -tags desktopdev )
elif [[ "$ACCEPTANCE_BUILD" -eq 1 ]]; then
  WAILS_ARGS+=( -tags desktopacceptance )
fi
"$GO_BIN" run github.com/wailsapp/wails/v2/cmd/wails@v2.10.2 "${WAILS_ARGS[@]}"

APP="$ROOT/build/bin/geo-desktop-login.app"
[[ -d "$APP/Contents/MacOS" ]] || {
  echo "Wails app bundle missing: $APP" >&2
  exit 1
}

install -m 0755 "$SIDECAR" "$APP/Contents/MacOS/geo-pybrowser-stdio"
PLIST="$APP/Contents/Info.plist"
APP_NAME="媒体矩阵-内部测试"
BUNDLE_ID="com.geo.mediamatrix.internal"
if [[ "$ACCEPTANCE_BUILD" -eq 1 ]]; then
  APP_NAME="媒体矩阵-模拟任务"
  BUNDLE_ID="com.geo.mediamatrix.acceptance"
fi
/usr/libexec/PlistBuddy -c "Set :CFBundleIdentifier $BUNDLE_ID" "$PLIST"
/usr/libexec/PlistBuddy -c "Set :CFBundleName $APP_NAME" "$PLIST"
/usr/libexec/PlistBuddy -c "Set :CFBundleDisplayName $APP_NAME" "$PLIST" 2>/dev/null \
  || /usr/libexec/PlistBuddy -c "Add :CFBundleDisplayName string $APP_NAME" "$PLIST"
/usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $VERSION" "$PLIST"
/usr/libexec/PlistBuddy -c "Set :CFBundleVersion $(date +%Y%m%d%H%M)" "$PLIST"
/usr/libexec/PlistBuddy -c "Set :GeoInternalTest true" "$PLIST" 2>/dev/null \
  || /usr/libexec/PlistBuddy -c "Add :GeoInternalTest bool true" "$PLIST"
/usr/libexec/PlistBuddy -c "Set :GeoEnterpriseOrigin $ORIGIN" "$PLIST" 2>/dev/null \
  || /usr/libexec/PlistBuddy -c "Add :GeoEnterpriseOrigin string $ORIGIN" "$PLIST"
/usr/libexec/PlistBuddy -c "Set :GeoSourceCommit $SOURCE_COMMIT" "$PLIST" 2>/dev/null \
  || /usr/libexec/PlistBuddy -c "Add :GeoSourceCommit string $SOURCE_COMMIT" "$PLIST"
/usr/libexec/PlistBuddy -c "Set :GeoBuildTime $BUILD_TIME" "$PLIST" 2>/dev/null \
  || /usr/libexec/PlistBuddy -c "Add :GeoBuildTime string $BUILD_TIME" "$PLIST"

codesign --force --sign - "$APP/Contents/MacOS/geo-pybrowser-stdio"
codesign --force --deep --sign - "$APP"
codesign --verify --deep --strict "$APP"

GEO_PYBROWSER_CHROMIUM_PATH="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  "$APP/Contents/MacOS/geo-pybrowser-stdio" --selfcheck
GEO_PYBROWSER_CHROMIUM_PATH="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  "$APP/Contents/MacOS/geo-pybrowser-stdio" --selfcheck-chrome

OUTPUT_DIR="$ROOT/build/macos"
STAGING="$ROOT/build/macos-staging"
PACKAGE_MODE="online-internal"
VOLUME_NAME="媒体矩阵 线上联调"
if [[ "$LOCAL_BUILD" -eq 1 ]]; then
  PACKAGE_MODE="local-internal"
  VOLUME_NAME="媒体矩阵 本地联调"
elif [[ "$ACCEPTANCE_BUILD" -eq 1 ]]; then
  PACKAGE_MODE="acceptance-dry-run"
  VOLUME_NAME="媒体矩阵 验收模拟"
fi
DMG="$OUTPUT_DIR/MediaMatrix-$VERSION-macos-arm64-$PACKAGE_MODE.dmg"
rm -rf "$OUTPUT_DIR" "$STAGING"
mkdir -p "$OUTPUT_DIR" "$STAGING"
ditto "$APP" "$STAGING/$APP_NAME.app"
ln -s /Applications "$STAGING/Applications"
# hdiutil's automatic source-folder estimate can leave only a few kilobytes
# free when the bundled PyInstaller sidecar contains compressed/sparse data.
# Give the temporary filesystem deterministic headroom; UDZO still emits a
# compact image containing only the used blocks.
STAGING_SIZE_MB="$(du -sm "$STAGING" | awk '{print $1}')"
DMG_SIZE_MB=$((STAGING_SIZE_MB + 256))
hdiutil create -ov -format UDZO \
  -size "${DMG_SIZE_MB}m" \
  -volname "$VOLUME_NAME" \
  -srcfolder "$STAGING" \
  "$DMG"
rm -rf "$STAGING"

shasum -a 256 "$DMG" > "$DMG.sha256"
DMG_SHA="$(shasum -a 256 "$DMG" | awk '{print $1}')"
python3 - "$DMG.provenance.json" "$(basename "$DMG")" "$DMG_SHA" "$CLIENT_VERSION" "$SOURCE_COMMIT" "$BUILD_TIME" "$ORIGIN" <<'PY'
import json
import sys

path, artifact, sha256, version, commit, build_time, origin = sys.argv[1:]
payload = {
    "schema": "geo/desktop-artifact-provenance@1",
    "platform": "mac",
    "artifact": artifact,
    "sha256": sha256,
    "client_version": version,
    "commit": commit,
    "build_time": build_time,
    "signature_level": "mac ad-hoc internal",
    "enterprise_origin": origin,
}
with open(path, "w", encoding="utf-8") as handle:
    json.dump(payload, handle, ensure_ascii=False, indent=2)
    handle.write("\n")
PY
file "$APP/Contents/MacOS/GeoLoginAssistant" "$APP/Contents/MacOS/geo-pybrowser-stdio"
ls -lh "$DMG" "$DMG.sha256" "$DMG.provenance.json"
echo "macOS internal integration package ready: $DMG"
echo "Compiled enterprise origin: $ORIGIN"
