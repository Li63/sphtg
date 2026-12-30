#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$ROOT_DIR/scripts/release-mac.sh"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

[[ -f "$SCRIPT" ]] || fail "missing scripts/release-mac.sh"
bash -n "$SCRIPT" || fail "release-mac.sh has shell syntax errors"

dry_output="$("$SCRIPT" --dry-run)"
grep -q "Build admin-web" <<<"$dry_output" || fail "dry-run does not include frontend build"
grep -q "desktop-login regression gate" <<<"$dry_output" || fail "dry-run does not include desktop-login gate"
grep -q "Build geo-server and geoctl" <<<"$dry_output" || fail "dry-run does not include Go build"
grep -q '\-v "\$ROOT_DIR/../contracts:/contracts:ro"' "$SCRIPT" || fail "pybrowser build does not mount shared success-evidence contract"
grep -Eq "geo-system-release-[0-9]{8}(-[0-9]+)?\\.tar\\.gz" <<<"$dry_output" || fail "dry-run does not include dated release tarball"
grep -q "linux/amd64" <<<"$dry_output" || fail "dry-run does not mention linux/amd64"
grep -q "CGO=1" <<<"$dry_output" || fail "dry-run does not mention CGO=1"
grep -q "Package type:" <<<"$dry_output" || fail "dry-run does not report the detected package type"

light_output="$("$SCRIPT" --dry-run --base-ref HEAD)"
if [[ -n "$(git -C "$ROOT_DIR" status --porcelain --untracked-files=all -- pybrowser)" ]]; then
  grep -q "Package type: full" <<<"$light_output" || fail "dirty pybrowser tree must force a full package"
  grep -q "uncommitted pybrowser changes detected" <<<"$light_output" || fail "dirty full-package reason missing"
else
  grep -q "Package type: light" <<<"$light_output" || fail "clean unchanged pybrowser should select a light package"
  grep -q "Exclude geo-pybrowser" <<<"$light_output" || fail "light package should exclude pybrowser"
fi

full_output="$("$SCRIPT" --dry-run --full)"
grep -q "Package type: full" <<<"$full_output" || fail "--full should force a full package"
grep -q "Build and bundle geo-pybrowser" <<<"$full_output" || fail "full package should include pybrowser"

legacy_light_output="$("$SCRIPT" --dry-run --skip-pybrowser)"
grep -q "Package type: light" <<<"$legacy_light_output" || fail "--skip-pybrowser should remain a light-package alias"

grep -q "go mod init smoke" "$SCRIPT" || fail "CGO preflight must initialize a Go module"
grep -q "docker run --rm --platform" "$SCRIPT" || fail "script must build in Docker with explicit platform"
grep -q "CGO_ENABLED=1" "$SCRIPT" || fail "script must build geo-server with CGO"
grep -q "find_previous_release_commit" "$SCRIPT" || fail "script must inspect the previous release baseline"
grep -q "require_clean_release_tree" "$SCRIPT" || fail "formal release must reject an uncommitted tree"
grep -q 'rev-parse HEAD' "$SCRIPT" || fail "release metadata must use the full commit SHA"
grep -q 'release tag/version mismatch' "$SCRIPT" || fail "release must bind tag to version"
grep -q 'tarball README version metadata mismatch' "$SCRIPT" || fail "release must verify version metadata"
grep -q 'geo-server is missing injected release metadata' "$SCRIPT" || fail "release must verify binary metadata"
grep -q 'packaged geo-pybrowser checksum verification failed' "$SCRIPT" || fail "release must verify packaged pybrowser checksum"
grep -q 'release tarball checksum verification failed' "$SCRIPT" || fail "release must verify final SHA256"
grep -q 'APT::Sandbox::User=root' "$SCRIPT" || fail "container apt must preserve signature checks under Docker Desktop/Rosetta"
grep -q 'VERSION="${VERSION:-0.8.1}"' "$SCRIPT" || fail "release default version is not 0.8.1"
grep -q 'python:3.12-slim-bullseye' "$SCRIPT" || fail "release lost the compatible PyBrowser base"
grep -q 'GEO_PYBROWSER_TEST_IMAGE_READY=1' "$SCRIPT" || fail "release does not use the prepared offline test image"
grep -q ':/repo:ro' "$ROOT_DIR/scripts/run-desktop-login-prepackage.py" \
  || fail "desktop-login gate must mount the repository read-only"
for security_test in \
  test_desktop_agents.py \
  test_desktop_platform_dry_runs.py \
  test_publish_checkpoint_matrix.py \
  test_publish_submit_latch.py \
  test_sensitive_account_config.py; do
  grep -q "$security_test" "$ROOT_DIR/scripts/run-desktop-login-prepackage.py" \
    || fail "desktop-login gate omits Python safety test $security_test"
done

gate_line="$(grep -n 'run_desktop_login_gate "\$pybrowser_builder"' "$SCRIPT" | tail -n1 | cut -d: -f1)"
build_line="$(grep -n '^  build_frontend$' "$SCRIPT" | tail -n1 | cut -d: -f1)"
[[ -n "$gate_line" && -n "$build_line" && "$gate_line" -lt "$build_line" ]] \
  || fail "desktop-login gate must run before frontend/package output"

python3 "$ROOT_DIR/scripts/run-desktop-login-prepackage.py" --self-test \
  || fail "desktop-login prepackage runner self-test failed"

echo "release-mac.sh test passed"
