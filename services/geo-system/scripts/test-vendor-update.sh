#!/usr/bin/env bash
set -Eeuo pipefail

readonly SOURCE_REPO="$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)"
readonly TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/vendor-update-test.XXXXXX")"
trap 'rm -rf "$TMP_ROOT"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

bash -n "$SOURCE_REPO/scripts/vendor-update.sh"

git clone -q --no-local "$SOURCE_REPO" "$TMP_ROOT/repo"
git -C "$TMP_ROOT/repo" config user.name "Vendor Update Test"
git -C "$TMP_ROOT/repo" config user.email "vendor-update-test@example.invalid"
git -C "$TMP_ROOT/repo" branch vendor/main 4ebe7e3
cp -R "$SOURCE_REPO/scripts" "$TMP_ROOT/repo/scripts"
cp -R "$SOURCE_REPO/docs" "$TMP_ROOT/repo/docs"
git -C "$TMP_ROOT/repo" add scripts docs
git -C "$TMP_ROOT/repo" commit -qm "test: install vendor updater"

mkdir -p "$TMP_ROOT/package"
git -C "$TMP_ROOT/repo" archive 4ebe7e3 geo_system | tar -x -C "$TMP_ROOT/package"
printf 'Supplier smoke-test change.\n' > "$TMP_ROOT/package/geo_system/vendor-smoke.txt"
(cd "$TMP_ROOT/package" && zip -qr "$TMP_ROOT/vendor-2099.01.zip" geo_system)

VENDOR_WORK_ROOT="$TMP_ROOT/work" \
  "$TMP_ROOT/repo/scripts/vendor-update.sh" \
  --version 2099.01 \
  --package "$TMP_ROOT/vendor-2099.01.zip" \
  --skip-tests

git -C "$TMP_ROOT/repo" show-ref --verify --quiet refs/tags/vendor-2099.01 || fail "vendor tag missing"
git -C "$TMP_ROOT/repo" show-ref --verify --quiet refs/heads/update/vendor-2099.01 || fail "update branch missing"
grep -q 'Supplier smoke-test change' "$TMP_ROOT/work/worktrees/vendor-main/geo_system/vendor-smoke.txt" || fail "supplier change not imported"
grep -q READY_FOR_REVIEW "$TMP_ROOT/work/reports/2099.01/status.txt" || fail "ready status missing"
[[ "$(git -C "$TMP_ROOT/repo" branch --show-current)" == master ]] || fail "formal checkout branch changed"

echo "vendor-update.sh smoke test passed"
