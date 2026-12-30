#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$ROOT_DIR/scripts/package-release-bundle.sh"
TEST_DIR="$(mktemp -d "${TMPDIR:-/tmp}/test-release-bundle.XXXXXX")"

cleanup() {
  local status=$?
  trap - EXIT
  rm -rf "$TEST_DIR"
  exit "$status"
}
trap cleanup EXIT

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

[[ -f "$SCRIPT" ]] || fail "missing package-release-bundle.sh"
bash -n "$SCRIPT" || fail "package-release-bundle.sh has shell syntax errors"
command -v makensis >/dev/null || fail "makensis is required for the release bundle test"
command -v 7zz >/dev/null || command -v 7z >/dev/null \
  || fail "7-Zip is required for the release bundle test"

repo="$TEST_DIR/repo"
project="$repo/geo_system"
mkdir -p "$project/scripts" "$project/desktop-login/internal/version"
cp "$SCRIPT" "$project/scripts/package-release-bundle.sh"
printf 'package version\n\nconst Client = "0.2.15"\n' > "$project/desktop-login/internal/version/version.go"
git -C "$TEST_DIR" init -q repo
git -C "$repo" config user.name 'Release Test'
git -C "$repo" config user.email 'release-test@example.invalid'
git -C "$repo" add geo_system
git -C "$repo" commit -qm 'test fixture'
commit="$(git -C "$repo" rev-parse HEAD)"

inputs="$TEST_DIR/inputs"
server_stage="$TEST_DIR/server-stage"
mkdir -p "$inputs" "$server_stage/dist/pybrowser"
cat > "$server_stage/README.txt" <<EOF
geo-system 0.8.1 (v0.8.1, commit $commit, built 2026-10-12T03:04:05Z)
Package type: full
PyBrowser: included
EOF
printf 'pybrowser fixture\n' > "$server_stage/dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz"
tar -czf "$inputs/geo-system-release.tar.gz" -C "$server_stage" .
dmg_source="$TEST_DIR/dmg-source"
mkdir -p "$dmg_source"
printf 'real dmg fixture\n' > "$dmg_source/README.txt"
hdiutil create -quiet -ov -format UDZO -srcfolder "$dmg_source" "$inputs/geo-client.dmg"
python3 - "$inputs/geo-client.dmg" "$commit" <<'PY'
import hashlib
import json
import pathlib
import sys

mac_path = pathlib.Path(sys.argv[1])
meta = {
    "schema": "geo/desktop-artifact-provenance@1",
    "platform": "mac",
    "artifact": mac_path.name,
    "sha256": hashlib.sha256(mac_path.read_bytes()).hexdigest(),
    "client_version": "0.2.15",
    "commit": sys.argv[2],
    "build_time": "2026-10-12T03:05:06Z",
    "signature_level": "mac ad-hoc internal",
    "enterprise_origin": "https://geo.shanxiqilaike.com",
}
mac_path.with_name(mac_path.name + ".provenance.json").write_text(
    json.dumps(meta, indent=2) + "\n", encoding="utf-8"
)
PY

python3 - "$inputs/main-payload.bin" "$inputs/sidecar-payload.bin" <<'PY'
import os
import pathlib
import sys

pathlib.Path(sys.argv[1]).write_bytes(os.urandom(1200 * 1024))
pathlib.Path(sys.argv[2]).write_bytes(os.urandom(1200 * 1024))
PY
cat > "$inputs/geo-client.nsi" <<EOF
Name "Geo Client"
OutFile "$inputs/geo-client.exe"
InstallDir "\$TEMP\\GeoClient"
Section
  SetOutPath "\$INSTDIR"
  File /oname=GeoLoginAssistant.exe "$inputs/main-payload.bin"
  File /oname=geo-pybrowser-stdio.exe "$inputs/sidecar-payload.bin"
SectionEnd
EOF
makensis -V2 "$inputs/geo-client.nsi" >/dev/null

write_windows_provenance() {
  local artifact="$1"
  python3 - "$artifact" "$commit" <<'PY'
import hashlib
import json
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
meta = {
    "schema": "geo/desktop-artifact-provenance@1",
    "platform": "windows",
    "artifact": path.name,
    "sha256": hashlib.sha256(path.read_bytes()).hexdigest(),
    "client_version": "0.2.15",
    "commit": sys.argv[2],
    "build_time": "2026-10-12T03:05:06Z",
    "signature_level": "windows unsigned internal",
    "enterprise_origin": "https://geo.shanxiqilaike.com",
}
path.with_name(path.name + ".provenance.json").write_text(
    json.dumps(meta, indent=2) + "\n", encoding="utf-8"
)
PY
}
write_windows_provenance "$inputs/geo-client.exe"

output_clean="$TEST_DIR/output-clean"
"$project/scripts/package-release-bundle.sh" \
  --server "$inputs/geo-system-release.tar.gz" \
  --mac "$inputs/geo-client.dmg" \
  --windows "$inputs/geo-client.exe" \
  --output-dir "$output_clean" >/dev/null

bundle="$output_clean/geo-system-v0.8.1-bundle"
archive="$output_clean/geo-system-v0.8.1-bundle.tar.gz"
[[ -d "$bundle" ]] || fail "bundle directory was not created"
[[ -s "$archive" ]] || fail "bundle archive was not created"

python3 - "$bundle" "$archive" "$commit" <<'PY' || fail "manifest verification failed"
import hashlib
import json
import pathlib
import tarfile
import tempfile
import sys

bundle = pathlib.Path(sys.argv[1])
archive = pathlib.Path(sys.argv[2])
commit = sys.argv[3]
manifest = json.loads((bundle / "manifest.json").read_text(encoding="utf-8"))
assert manifest["release_version"] == "0.8.1"
assert manifest["release_tag"] == "v0.8.1"
assert manifest["commit"] == commit and len(manifest["commit"]) == 40
assert manifest["build_time"] == "2026-10-12T03:04:05Z"
assert manifest["server_version"] == "0.8.1"
assert manifest["client_version"] == "0.2.15"
assert [item["signature_level"] for item in manifest["artifacts"]] == [
    "server checksum", "mac ad-hoc internal", "windows unsigned internal"
]
for item in manifest["artifacts"]:
    actual = hashlib.sha256((bundle / item["file"]).read_bytes()).hexdigest()
    assert item["sha256"] == actual
    if "provenance_file" in item:
        actual = hashlib.sha256((bundle / item["provenance_file"]).read_bytes()).hexdigest()
        assert item["provenance_sha256"] == actual
with tempfile.TemporaryDirectory() as temp_dir:
    with tarfile.open(archive, "r:gz") as handle:
        handle.extractall(temp_dir)
    archived = pathlib.Path(temp_dir) / bundle.name
    assert json.loads((archived / "manifest.json").read_text()) == manifest
    for item in manifest["artifacts"]:
        actual = hashlib.sha256((archived / item["file"]).read_bytes()).hexdigest()
        assert item["sha256"] == actual
        if "provenance_file" in item:
            actual = hashlib.sha256((archived / item["provenance_file"]).read_bytes()).hexdigest()
            assert item["provenance_sha256"] == actual
PY

"$project/scripts/package-release-bundle.sh" \
  --server "$inputs/geo-system-release.tar.gz" \
  --mac "$inputs/geo-client.dmg" \
  --windows "$inputs/geo-client.exe" \
  --commit "$commit" \
  --output-dir "$TEST_DIR/output-explicit" >/dev/null
[[ -s "$TEST_DIR/output-explicit/geo-system-v0.8.1-bundle/manifest.json" ]] \
  || fail "explicit current commit did not package the clean tree"

bad_stage="$TEST_DIR/bad-server-stage"
mkdir -p "$bad_stage"
cp "$server_stage/README.txt" "$bad_stage/README.txt"
sed -i.bak 's/Package type: full/Package type: light/' "$bad_stage/README.txt"
rm -f "$bad_stage/README.txt.bak"
tar -czf "$inputs/light-server.tar.gz" -C "$bad_stage" .
if "$project/scripts/package-release-bundle.sh" \
  --server "$inputs/light-server.tar.gz" \
  --mac "$inputs/geo-client.dmg" \
  --windows "$inputs/geo-client.exe" \
  --commit "$commit" \
  --output-dir "$TEST_DIR/output-light" >"$TEST_DIR/light.log" 2>&1; then
  fail "light server package was accepted"
fi
grep -Eq 'not a full package|missing geo-pybrowser' "$TEST_DIR/light.log" \
  || fail "light package failure was not explained"

cp "$inputs/geo-client.dmg" "$inputs/missing-provenance.dmg"
if "$project/scripts/package-release-bundle.sh" \
  --server "$inputs/geo-system-release.tar.gz" \
  --mac "$inputs/missing-provenance.dmg" \
  --windows "$inputs/geo-client.exe" \
  --output-dir "$TEST_DIR/output-missing" >"$TEST_DIR/missing.log" 2>&1; then
  fail "desktop artifact without provenance was accepted"
fi
grep -q 'provenance is missing' "$TEST_DIR/missing.log" \
  || fail "missing provenance failure was not explained"

python3 - "$inputs/fake-client.dmg" "$commit" <<'PY'
import hashlib
import json
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
payload = bytearray(1024)
payload[-512:-508] = b"koly"
path.write_bytes(payload)
meta = {
    "schema": "geo/desktop-artifact-provenance@1",
    "platform": "mac",
    "artifact": path.name,
    "sha256": hashlib.sha256(path.read_bytes()).hexdigest(),
    "client_version": "0.2.15",
    "commit": sys.argv[2],
    "build_time": "2026-10-12T03:05:06Z",
    "signature_level": "mac ad-hoc internal",
    "enterprise_origin": "https://geo.shanxiqilaike.com",
}
path.with_name(path.name + ".provenance.json").write_text(
    json.dumps(meta) + "\n", encoding="utf-8"
)
PY
if "$project/scripts/package-release-bundle.sh" \
  --server "$inputs/geo-system-release.tar.gz" \
  --mac "$inputs/fake-client.dmg" \
  --windows "$inputs/geo-client.exe" \
  --output-dir "$TEST_DIR/output-fake" >"$TEST_DIR/fake.log" 2>&1; then
  fail "fake DMG was accepted"
fi
grep -Eq 'format or provenance validation failed|failed hdiutil verification' "$TEST_DIR/fake.log" \
  || fail "fake DMG failure was not explained"

cp "$inputs/geo-client.dmg" "$inputs/wrong-commit.dmg"
python3 - "$inputs/wrong-commit.dmg" <<'PY'
import hashlib
import json
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
meta = {
    "schema": "geo/desktop-artifact-provenance@1",
    "platform": "mac",
    "artifact": path.name,
    "sha256": hashlib.sha256(path.read_bytes()).hexdigest(),
    "client_version": "0.2.15",
    "commit": "0" * 40,
    "build_time": "2026-10-12T03:05:06Z",
    "signature_level": "mac ad-hoc internal",
    "enterprise_origin": "https://geo.shanxiqilaike.com",
}
path.with_name(path.name + ".provenance.json").write_text(
    json.dumps(meta) + "\n", encoding="utf-8"
)
PY
if "$project/scripts/package-release-bundle.sh" \
  --server "$inputs/geo-system-release.tar.gz" \
  --mac "$inputs/wrong-commit.dmg" \
  --windows "$inputs/geo-client.exe" \
  --output-dir "$TEST_DIR/output-wrong-commit" >"$TEST_DIR/wrong-commit.log" 2>&1; then
  fail "desktop provenance with the wrong commit was accepted"
fi
grep -q 'format or provenance validation failed' "$TEST_DIR/wrong-commit.log" \
  || fail "wrong commit failure was not explained"

python3 - "$inputs/fake-nsis.exe" <<'PY'
import pathlib
import struct
import sys

path = pathlib.Path(sys.argv[1])
payload = bytearray(2 * 1024 * 1024)
payload[:2] = b"MZ"
struct.pack_into("<I", payload, 0x3C, 0x80)
payload[0x80:0x84] = b"PE\0\0"
struct.pack_into("<HHIIIHH", payload, 0x84, 0x14C, 1, 0, 0, 0, 224, 0x0102)
optional = 0x98
struct.pack_into("<H", payload, optional, 0x10B)
struct.pack_into("<I", payload, optional + 16, 0x1000)
struct.pack_into("<I", payload, optional + 20, 0x1000)
struct.pack_into("<I", payload, optional + 24, 0x2000)
struct.pack_into("<I", payload, optional + 28, 0x400000)
struct.pack_into("<I", payload, optional + 32, 0x1000)
struct.pack_into("<I", payload, optional + 36, 0x200)
struct.pack_into("<I", payload, optional + 56, 0x2000)
struct.pack_into("<I", payload, optional + 60, 0x200)
struct.pack_into("<H", payload, optional + 68, 2)
struct.pack_into("<I", payload, optional + 92, 16)
section = 0x178
payload[section:section + 8] = b".text\0\0\0"
struct.pack_into(
    "<IIIIIIHHI", payload, section + 8,
    1, 0x1000, 0x200, 0x200, 0, 0, 0, 0, 0x60000020,
)
payload[0x200] = 0xC3
payload[0x1000:0x1000 + len(b"NullsoftInst")] = b"NullsoftInst"
path.write_bytes(payload)
PY
write_windows_provenance "$inputs/fake-nsis.exe"
if "$project/scripts/package-release-bundle.sh" \
  --server "$inputs/geo-system-release.tar.gz" \
  --mac "$inputs/geo-client.dmg" \
  --windows "$inputs/fake-nsis.exe" \
  --output-dir "$TEST_DIR/output-fake-nsis" >"$TEST_DIR/fake-nsis.log" 2>&1; then
  fail "synthetic PE containing an NSIS marker was accepted"
fi
grep -Eq 'not a readable NSIS installer|missing GeoLoginAssistant|missing geo-pybrowser' \
  "$TEST_DIR/fake-nsis.log" \
  || fail "synthetic PE failure was not explained"

cat > "$inputs/missing-main.nsi" <<EOF
Name "Geo Client Missing Main"
OutFile "$inputs/missing-main.exe"
InstallDir "\$TEMP\\GeoClient"
Section
  SetOutPath "\$INSTDIR"
  File /oname=geo-pybrowser-stdio.exe "$inputs/sidecar-payload.bin"
SectionEnd
EOF
makensis -V2 "$inputs/missing-main.nsi" >/dev/null
write_windows_provenance "$inputs/missing-main.exe"
if "$project/scripts/package-release-bundle.sh" \
  --server "$inputs/geo-system-release.tar.gz" \
  --mac "$inputs/geo-client.dmg" \
  --windows "$inputs/missing-main.exe" \
  --output-dir "$TEST_DIR/output-missing-main" >"$TEST_DIR/missing-main.log" 2>&1; then
  fail "NSIS installer without the desktop application was accepted"
fi
grep -q 'missing GeoLoginAssistant.exe' "$TEST_DIR/missing-main.log" \
  || fail "missing desktop application failure was not explained"

cat > "$inputs/missing-sidecar.nsi" <<EOF
Name "Geo Client Missing Sidecar"
OutFile "$inputs/missing-sidecar.exe"
InstallDir "\$TEMP\\GeoClient"
Section
  SetOutPath "\$INSTDIR"
  File /oname=GeoLoginAssistant.exe "$inputs/main-payload.bin"
SectionEnd
EOF
makensis -V2 "$inputs/missing-sidecar.nsi" >/dev/null
write_windows_provenance "$inputs/missing-sidecar.exe"
if "$project/scripts/package-release-bundle.sh" \
  --server "$inputs/geo-system-release.tar.gz" \
  --mac "$inputs/geo-client.dmg" \
  --windows "$inputs/missing-sidecar.exe" \
  --output-dir "$TEST_DIR/output-missing-sidecar" >"$TEST_DIR/missing-sidecar.log" 2>&1; then
  fail "NSIS installer without the PyBrowser sidecar was accepted"
fi
grep -q 'missing geo-pybrowser-stdio.exe' "$TEST_DIR/missing-sidecar.log" \
  || fail "missing PyBrowser sidecar failure was not explained"

printf '// dirty on purpose\n' >> "$project/desktop-login/internal/version/version.go"
expect_dirty_failure() {
  local label="$1"
  shift
  if "$project/scripts/package-release-bundle.sh" \
    --server "$inputs/geo-system-release.tar.gz" \
    --mac "$inputs/geo-client.dmg" \
    --windows "$inputs/geo-client.exe" \
    "$@" \
    --output-dir "$TEST_DIR/output-dirty-$label" >"$TEST_DIR/dirty.log" 2>&1; then
    fail "dirty repository succeeded"
  fi
  grep -q 'repository is not clean' "$TEST_DIR/dirty.log" \
    || fail "dirty repository failure was not explained"
}
expect_dirty_failure no-commit
expect_dirty_failure explicit --commit "$commit"

echo "package-release-bundle.sh test passed"
