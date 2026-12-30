#!/usr/bin/env bash
# Assemble already-built server and desktop artifacts into one internal release bundle.
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RELEASE_VERSION="0.8.1"
RELEASE_TAG="v$RELEASE_VERSION"
OUTPUT_ROOT="$ROOT_DIR/release"
SERVER_ARCHIVE=""
MAC_DMG=""
WINDOWS_EXE=""
REQUESTED_COMMIT=""
WORK_DIR=""

fail() {
  printf 'ERROR: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'USAGE'
Usage: scripts/package-release-bundle.sh \
  --server /path/to/full-server.tar.gz \
  --mac /path/to/client.dmg \
  --windows /path/to/client.exe \
  [--version <server-version>] [--commit <git-commit>] \
  [--output-dir /path/to/output]

Packages three prebuilt artifacts of the selected release version without
building or deploying them. The default version is 0.8.1.
The repository must be clean. When --commit is supplied it must resolve to the
current HEAD; it never authorizes packaging artifacts from a dirty tree. Each
desktop artifact must have a sibling <artifact>.provenance.json emitted by its
platform packaging script.
USAGE
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --server)
      [[ $# -ge 2 ]] || fail "--server requires a value"
      SERVER_ARCHIVE="$2"
      shift 2
      ;;
    --mac)
      [[ $# -ge 2 ]] || fail "--mac requires a value"
      MAC_DMG="$2"
      shift 2
      ;;
    --windows)
      [[ $# -ge 2 ]] || fail "--windows requires a value"
      WINDOWS_EXE="$2"
      shift 2
      ;;
    --version)
      [[ $# -ge 2 ]] || fail "--version requires a value"
      RELEASE_VERSION="$2"
      shift 2
      ;;
    --commit)
      [[ $# -ge 2 ]] || fail "--commit requires a value"
      REQUESTED_COMMIT="$2"
      shift 2
      ;;
    --output-dir)
      [[ $# -ge 2 ]] || fail "--output-dir requires a value"
      OUTPUT_ROOT="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      fail "unknown option: $1"
      ;;
  esac
done

[[ "$RELEASE_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "invalid release version: $RELEASE_VERSION"
RELEASE_TAG="v$RELEASE_VERSION"

[[ -n "$SERVER_ARCHIVE" ]] || fail "--server is required"
[[ -n "$MAC_DMG" ]] || fail "--mac is required"
[[ -n "$WINDOWS_EXE" ]] || fail "--windows is required"
[[ "$SERVER_ARCHIVE" == *.tar.gz ]] || fail "server artifact must be a .tar.gz file"
[[ "$MAC_DMG" == *.dmg ]] || fail "mac artifact must be a .dmg file"
[[ "$WINDOWS_EXE" == *.exe ]] || fail "windows artifact must be a .exe file"

for artifact in "$SERVER_ARCHIVE" "$MAC_DMG" "$WINDOWS_EXE"; do
  [[ -f "$artifact" && -s "$artifact" ]] || fail "artifact is missing or empty: $artifact"
done

command -v git >/dev/null || fail "git is required"
command -v python3 >/dev/null || fail "python3 is required"
command -v shasum >/dev/null || fail "shasum is required"
command -v tar >/dev/null || fail "tar is required"
command -v hdiutil >/dev/null || fail "hdiutil is required"
command -v file >/dev/null || fail "file is required"
command -v objdump >/dev/null || fail "objdump is required"
SEVENZIP="$(command -v 7zz || command -v 7z || true)"
[[ -n "$SEVENZIP" ]] || fail "7-Zip (7zz or 7z) is required"

GIT_ROOT="$(git -C "$ROOT_DIR" rev-parse --show-toplevel 2>/dev/null)" \
  || fail "repository root could not be resolved"
if ! SOURCE_STATUS="$(git -C "$GIT_ROOT" status --porcelain --untracked-files=all)"; then
  fail "repository status could not be read"
fi
[[ -z "$SOURCE_STATUS" ]] \
  || fail "repository is not clean; commit the release sources before packaging"
HEAD_COMMIT="$(git -C "$GIT_ROOT" rev-parse --verify 'HEAD^{commit}')"
if [[ -n "$REQUESTED_COMMIT" ]]; then
  RELEASE_COMMIT="$(git -C "$GIT_ROOT" rev-parse --verify "${REQUESTED_COMMIT}^{commit}" 2>/dev/null)" \
    || fail "invalid --commit: $REQUESTED_COMMIT"
  [[ "$RELEASE_COMMIT" == "$HEAD_COMMIT" ]] \
    || fail "requested commit $RELEASE_COMMIT is not current HEAD $HEAD_COMMIT"
else
  RELEASE_COMMIT="$HEAD_COMMIT"
fi
[[ "$RELEASE_COMMIT" =~ ^[0-9a-f]{40}$ ]] || fail "release commit is not a full SHA"

repo_prefix="$(git -C "$ROOT_DIR" rev-parse --show-prefix)"
client_version_source="$(git -C "$GIT_ROOT" show "$RELEASE_COMMIT:${repo_prefix}desktop-login/internal/version/version.go" 2>/dev/null)" \
  || fail "client version file is missing from commit $RELEASE_COMMIT"
CLIENT_VERSION="$(sed -nE 's/^[[:space:]]*const Client = "([^"]+)"$/\1/p' <<<"$client_version_source")"
[[ -n "$CLIENT_VERSION" ]] || fail "client version could not be read from commit $RELEASE_COMMIT"

MAC_PROVENANCE="$MAC_DMG.provenance.json"
WINDOWS_PROVENANCE="$WINDOWS_EXE.provenance.json"
for provenance in "$MAC_PROVENANCE" "$WINDOWS_PROVENANCE"; do
  [[ -f "$provenance" && -s "$provenance" ]] || fail "desktop artifact provenance is missing: $provenance"
done

server_readme="$(tar -xOf "$SERVER_ARCHIVE" ./README.txt 2>/dev/null || tar -xOf "$SERVER_ARCHIVE" README.txt 2>/dev/null)" \
  || fail "server archive is missing README.txt"
server_identity="$(sed -n '1p' <<<"$server_readme")"
SERVER_VERSION="$(sed -nE 's/^geo-system ([^ ]+) \(v[^,]+, commit [0-9a-fA-F]{40}, built [^)]+\)$/\1/p' <<<"$server_identity")"
SERVER_COMMIT="$(sed -nE 's/^geo-system [^ ]+ \(v[^,]+, commit ([0-9a-fA-F]{40}), built [^)]+\)$/\1/p' <<<"$server_identity" | tr '[:upper:]' '[:lower:]')"
BUILD_TIME="$(sed -nE 's/^geo-system [^ ]+ \(v[^,]+, commit [0-9a-fA-F]{40}, built ([^)]+)\)$/\1/p' <<<"$server_identity")"
[[ "$SERVER_VERSION" == "$RELEASE_VERSION" ]] \
  || fail "server version mismatch: expected $RELEASE_VERSION, got ${SERVER_VERSION:-unknown}"
grep -Fqx "geo-system $RELEASE_VERSION ($RELEASE_TAG, commit $SERVER_COMMIT, built $BUILD_TIME)" <<<"$server_readme" \
  || fail "server archive tag or release metadata is invalid"
[[ "$SERVER_COMMIT" == "$RELEASE_COMMIT" ]] \
  || fail "server archive commit $SERVER_COMMIT does not match release commit $RELEASE_COMMIT"
[[ "$BUILD_TIME" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]] \
  || fail "server build time is not UTC RFC3339: ${BUILD_TIME:-missing}"
grep -Fqx 'Package type: full' <<<"$server_readme" \
  || fail "server archive is not a full package"
tar -tzf "$SERVER_ARCHIVE" | grep -E '^(\./)?dist/pybrowser/geo-pybrowser-linux-amd64\.tar\.gz$' >/dev/null \
  || fail "server full package is missing geo-pybrowser"

server_name="$(basename "$SERVER_ARCHIVE")"
mac_name="$(basename "$MAC_DMG")"
windows_name="$(basename "$WINDOWS_EXE")"
[[ "$server_name" != "$mac_name" && "$server_name" != "$windows_name" && "$mac_name" != "$windows_name" ]] \
  || fail "artifact basenames must be unique"

mkdir -p "$OUTPUT_ROOT"
OUTPUT_ROOT="$(cd "$OUTPUT_ROOT" && pwd)"
BUNDLE_NAME="geo-system-$RELEASE_TAG-bundle"
BUNDLE_DIR="$OUTPUT_ROOT/$BUNDLE_NAME"
BUNDLE_TAR="$OUTPUT_ROOT/$BUNDLE_NAME.tar.gz"
[[ ! -e "$BUNDLE_DIR" ]] || fail "bundle directory already exists: $BUNDLE_DIR"
[[ ! -e "$BUNDLE_TAR" ]] || fail "bundle archive already exists: $BUNDLE_TAR"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/geo-release-bundle.XXXXXX")"
cleanup() {
  local status=$?
  trap - EXIT
  [[ -n "$WORK_DIR" && -d "$WORK_DIR" ]] && rm -rf "$WORK_DIR"
  exit "$status"
}
trap cleanup EXIT

STAGE_DIR="$WORK_DIR/$BUNDLE_NAME"
mkdir -p "$STAGE_DIR/artifacts"
SERVER_SHA="$(shasum -a 256 "$SERVER_ARCHIVE" | awk '{print $1}')"
MAC_SHA="$(shasum -a 256 "$MAC_DMG" | awk '{print $1}')"
WINDOWS_SHA="$(shasum -a 256 "$WINDOWS_EXE" | awk '{print $1}')"
MAC_PROVENANCE_SHA="$(shasum -a 256 "$MAC_PROVENANCE" | awk '{print $1}')"
WINDOWS_PROVENANCE_SHA="$(shasum -a 256 "$WINDOWS_PROVENANCE" | awk '{print $1}')"

python3 - "$MAC_DMG" "$MAC_PROVENANCE" "$WINDOWS_EXE" "$WINDOWS_PROVENANCE" \
  "$CLIENT_VERSION" "$RELEASE_COMMIT" "$MAC_SHA" "$WINDOWS_SHA" <<'PY' \
  || fail "desktop artifact format or provenance validation failed"
import json
import pathlib
import re
import struct
import sys

mac_path, mac_meta_path, win_path, win_meta_path = map(pathlib.Path, sys.argv[1:5])
version, commit, mac_sha, win_sha = sys.argv[5:]

with mac_path.open("rb") as handle:
    handle.seek(-512, 2)
    if handle.read(4) != b"koly":
        raise SystemExit("mac artifact is not a UDIF disk image")
with win_path.open("rb") as handle:
    if win_path.stat().st_size < 1024 * 1024:
        raise SystemExit("windows installer is implausibly small")
    header = handle.read(64)
    if len(header) != 64 or header[:2] != b"MZ":
        raise SystemExit("windows artifact is not a PE executable")
    pe_offset = struct.unpack_from("<I", header, 0x3C)[0]
    handle.seek(pe_offset)
    if handle.read(4) != b"PE\0\0":
        raise SystemExit("windows artifact has no PE signature")
    handle.seek(0)
    if b"NullsoftInst" not in handle.read():
        raise SystemExit("windows artifact is not an NSIS installer")

def load(path):
    with path.open(encoding="utf-8-sig") as handle:
        return json.load(handle)

def verify(meta, *, platform, artifact, sha256, signature):
    expected = {
        "schema": "geo/desktop-artifact-provenance@1",
        "platform": platform,
        "artifact": artifact.name,
        "sha256": sha256,
        "client_version": version,
        "commit": commit,
        "signature_level": signature,
        "enterprise_origin": "https://geo.shanxiqilaike.com",
    }
    for key, value in expected.items():
        if meta.get(key) != value:
            raise SystemExit(f"{platform} provenance {key} mismatch")
    if not re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z", str(meta.get("build_time", ""))):
        raise SystemExit(f"{platform} provenance build_time is invalid")

verify(load(mac_meta_path), platform="mac", artifact=mac_path, sha256=mac_sha,
       signature="mac ad-hoc internal")
verify(load(win_meta_path), platform="windows", artifact=win_path, sha256=win_sha,
       signature="windows unsigned internal")
PY
hdiutil verify "$MAC_DMG" >/dev/null || fail "mac artifact failed hdiutil verification"
file "$WINDOWS_EXE" | grep -Eq 'PE32.*(Intel 80386|x86-64).*MS Windows' \
  || fail "windows artifact failed file format verification"
objdump -f "$WINDOWS_EXE" | grep -Eq 'file format coff-(i386|x86-64)' \
  || fail "windows artifact failed COFF verification"
WINDOWS_PAYLOAD_LIST="$WORK_DIR/windows-installer-payload.txt"
"$SEVENZIP" l -slt "$WINDOWS_EXE" >"$WINDOWS_PAYLOAD_LIST" \
  || fail "windows artifact is not a readable NSIS installer"
grep -Eq '^Path = ([^/\\]+[/\\])*GeoLoginAssistant\.exe$' "$WINDOWS_PAYLOAD_LIST" \
  || fail "windows installer is missing GeoLoginAssistant.exe"
grep -Eq '^Path = ([^/\\]+[/\\])*geo-pybrowser-stdio\.exe$' "$WINDOWS_PAYLOAD_LIST" \
  || fail "windows installer is missing geo-pybrowser-stdio.exe"

cp "$SERVER_ARCHIVE" "$STAGE_DIR/artifacts/$server_name"
cp "$MAC_DMG" "$STAGE_DIR/artifacts/$mac_name"
cp "$WINDOWS_EXE" "$STAGE_DIR/artifacts/$windows_name"
cp "$MAC_PROVENANCE" "$STAGE_DIR/artifacts/$(basename "$MAC_PROVENANCE")"
cp "$WINDOWS_PROVENANCE" "$STAGE_DIR/artifacts/$(basename "$WINDOWS_PROVENANCE")"

[[ "$SERVER_SHA" == "$(shasum -a 256 "$STAGE_DIR/artifacts/$server_name" | awk '{print $1}')" ]] \
  || fail "copied server artifact checksum mismatch"
[[ "$MAC_SHA" == "$(shasum -a 256 "$STAGE_DIR/artifacts/$mac_name" | awk '{print $1}')" ]] \
  || fail "copied mac artifact checksum mismatch"
[[ "$WINDOWS_SHA" == "$(shasum -a 256 "$STAGE_DIR/artifacts/$windows_name" | awk '{print $1}')" ]] \
  || fail "copied windows artifact checksum mismatch"

python3 - "$STAGE_DIR/manifest.json" \
  "$RELEASE_VERSION" "$RELEASE_TAG" "$RELEASE_COMMIT" "$BUILD_TIME" "$SERVER_VERSION" "$CLIENT_VERSION" \
  "$server_name" "$SERVER_SHA" "$mac_name" "$MAC_SHA" "$(basename "$MAC_PROVENANCE")" "$MAC_PROVENANCE_SHA" \
  "$windows_name" "$WINDOWS_SHA" "$(basename "$WINDOWS_PROVENANCE")" "$WINDOWS_PROVENANCE_SHA" <<'PY'
import json
import sys

(manifest_path, release_version, release_tag, commit, build_time,
 server_version, client_version, server_name, server_sha, mac_name,
 mac_sha, mac_provenance, mac_provenance_sha, windows_name, windows_sha,
 windows_provenance, windows_provenance_sha) = sys.argv[1:]
manifest = {
    "schema_version": 1,
    "release_version": release_version,
    "release_tag": release_tag,
    "commit": commit,
    "build_time": build_time,
    "server_version": server_version,
    "client_version": client_version,
    "artifacts": [
        {"platform": "server", "file": f"artifacts/{server_name}",
         "sha256": server_sha, "signature_level": "server checksum"},
        {"platform": "mac", "file": f"artifacts/{mac_name}",
         "sha256": mac_sha, "signature_level": "mac ad-hoc internal",
         "provenance_file": f"artifacts/{mac_provenance}",
         "provenance_sha256": mac_provenance_sha},
        {"platform": "windows", "file": f"artifacts/{windows_name}",
         "sha256": windows_sha, "signature_level": "windows unsigned internal",
         "provenance_file": f"artifacts/{windows_provenance}",
         "provenance_sha256": windows_provenance_sha},
    ],
}
with open(manifest_path, "w", encoding="utf-8") as handle:
    json.dump(manifest, handle, ensure_ascii=False, indent=2)
    handle.write("\n")
PY

verify_manifest() {
  local bundle_root="$1"
  python3 - "$bundle_root" <<'PY'
import hashlib
import json
import pathlib
import sys

root = pathlib.Path(sys.argv[1]).resolve()
with (root / "manifest.json").open(encoding="utf-8") as handle:
    manifest = json.load(handle)
for artifact in manifest["artifacts"]:
    path = (root / artifact["file"]).resolve()
    if path.parent != root / "artifacts" or not path.is_file():
        raise SystemExit(f"invalid artifact path: {artifact['file']}")
    checksum = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            checksum.update(chunk)
    digest = checksum.hexdigest()
    if digest != artifact["sha256"]:
        raise SystemExit(f"SHA-256 mismatch: {artifact['file']}")
    provenance_file = artifact.get("provenance_file")
    if provenance_file:
        provenance_path = (root / provenance_file).resolve()
        if provenance_path.parent != root / "artifacts" or not provenance_path.is_file():
            raise SystemExit(f"invalid provenance path: {provenance_file}")
        provenance_digest = hashlib.sha256(provenance_path.read_bytes()).hexdigest()
        if provenance_digest != artifact.get("provenance_sha256"):
            raise SystemExit(f"provenance SHA-256 mismatch: {provenance_file}")
PY
}

verify_manifest "$STAGE_DIR" || fail "bundle directory checksum verification failed"
TEMP_TAR="$WORK_DIR/$BUNDLE_NAME.tar.gz"
tar -czf "$TEMP_TAR" -C "$WORK_DIR" "$BUNDLE_NAME"
mkdir -p "$WORK_DIR/verify"
tar -xzf "$TEMP_TAR" -C "$WORK_DIR/verify"
verify_manifest "$WORK_DIR/verify/$BUNDLE_NAME" || fail "bundle archive checksum verification failed"

mv "$STAGE_DIR" "$BUNDLE_DIR"
mv "$TEMP_TAR" "$BUNDLE_TAR"
printf 'Bundle directory: %s\n' "$BUNDLE_DIR"
printf 'Bundle archive: %s\n' "$BUNDLE_TAR"
printf 'Manifest: %s\n' "$BUNDLE_DIR/manifest.json"
