#!/usr/bin/env bash
set -Eeuo pipefail

readonly REPO_ROOT="$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)"
readonly WORK_ROOT="${VENDOR_WORK_ROOT:-/Users/mac/work/geo_system-vendor-work}"
readonly MANAGED_PATHS="$REPO_ROOT/scripts/vendor-managed-paths.txt"
readonly EXCLUDES="$REPO_ROOT/scripts/vendor-excludes.txt"
readonly BASE_BRANCH="${VENDOR_BASE_BRANCH:-master}"
readonly VENDOR_BRANCH="vendor/main"

VERSION=""
PACKAGE=""
SKIP_TESTS=0

usage() {
  cat <<'EOF'
Usage: scripts/vendor-update.sh --version VERSION --package /absolute/path/archive.zip [--skip-tests]

Imports a complete supplier source archive into vendor/main, creates
update/vendor-VERSION from master, merges the supplier update, and validates it.
It never merges the result back into master.
EOF
}

fail() {
  printf 'ERROR: %s\n' "$*" >&2
  exit 1
}

log() {
  printf '[vendor-update] %s\n' "$*"
}

while (($#)); do
  case "$1" in
    --version) [[ $# -ge 2 ]] || fail "--version requires a value"; VERSION="$2"; shift 2 ;;
    --package) [[ $# -ge 2 ]] || fail "--package requires a value"; PACKAGE="$2"; shift 2 ;;
    --skip-tests) SKIP_TESTS=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) fail "unknown argument: $1" ;;
  esac
done

[[ -n "$VERSION" ]] || fail "--version is required"
[[ "$VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || fail "unsafe version: $VERSION"
[[ -n "$PACKAGE" ]] || fail "--package is required"
[[ "$PACKAGE" = /* ]] || fail "--package must be an absolute path"
[[ -f "$PACKAGE" ]] || fail "package not found: $PACKAGE"
[[ -f "$MANAGED_PATHS" && -f "$EXCLUDES" ]] || fail "vendor path configuration is missing"

mapfile_compat() {
  local target_name="$1" file="$2" line
  local -a values=()
  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ -z "$line" || "$line" == \#* ]] && continue
    values+=("$line")
  done < "$file"
  eval "$target_name=(\"\${values[@]}\")"
}

managed_paths=()
mapfile_compat managed_paths "$MANAGED_PATHS"
[[ ${#managed_paths[@]} -eq 1 && "${managed_paths[0]}" == "geo_system" ]] || \
  fail "vendor-managed-paths.txt must contain exactly: geo_system"

[[ -z "$(git -C "$REPO_ROOT" status --porcelain)" ]] || \
  fail "formal repository has uncommitted files; commit or stash them before importing"
git -C "$REPO_ROOT" show-ref --verify --quiet "refs/heads/$BASE_BRANCH" || fail "missing branch: $BASE_BRANCH"
git -C "$REPO_ROOT" show-ref --verify --quiet "refs/heads/$VENDOR_BRANCH" || fail "missing branch: $VENDOR_BRANCH"

readonly UPDATE_BRANCH="update/vendor-$VERSION"
readonly VENDOR_TAG="vendor-$VERSION"
git -C "$REPO_ROOT" show-ref --verify --quiet "refs/heads/$UPDATE_BRANCH" && fail "branch already exists: $UPDATE_BRANCH"
git -C "$REPO_ROOT" show-ref --verify --quiet "refs/tags/$VENDOR_TAG" && fail "tag already exists: $VENDOR_TAG"

readonly PACKAGE_DIR="$WORK_ROOT/packages/$VERSION"
readonly SOURCE_DIR="$PACKAGE_DIR/source"
readonly ORIGINAL_DIR="$PACKAGE_DIR/original"
readonly REPORT_DIR="$WORK_ROOT/reports/$VERSION"
readonly VENDOR_WT="$WORK_ROOT/worktrees/vendor-main"
readonly UPDATE_WT="$WORK_ROOT/worktrees/update-$VERSION"

[[ ! -e "$PACKAGE_DIR" && ! -e "$REPORT_DIR" && ! -e "$UPDATE_WT" ]] || \
  fail "work data already exists for version $VERSION; inspect it instead of overwriting it"
mkdir -p "$SOURCE_DIR" "$ORIGINAL_DIR" "$REPORT_DIR" "$WORK_ROOT/worktrees"

archive_name="$(basename "$PACKAGE")"
cp -p "$PACKAGE" "$ORIGINAL_DIR/$archive_name"
shasum -a 256 "$ORIGINAL_DIR/$archive_name" > "$REPORT_DIR/package.sha256"

validate_archive_paths() {
  local entry
  while IFS= read -r entry; do
    entry="${entry#./}"
    [[ -z "$entry" ]] && continue
    [[ "$entry" != /* && "$entry" != ../* && "$entry" != *'/../'* && "$entry" != *'/..' ]] || \
      fail "archive contains an unsafe path: $entry"
    [[ "$entry" != .git && "$entry" != */.git && "$entry" != */.git/* ]] || \
      fail "archive contains Git metadata: $entry"
  done
}

case "$PACKAGE" in
  *.zip)
    unzip -Z1 "$PACKAGE" | validate_archive_paths
    if zipinfo -l "$PACKAGE" | awk '$1 ~ /^l/ {found=1} END {exit !found}'; then
      fail "archive contains symbolic links"
    fi
    unzip -q "$PACKAGE" -d "$SOURCE_DIR"
    ;;
  *.tar|*.tar.gz|*.tgz)
    tar -tf "$PACKAGE" | validate_archive_paths
    if tar -tvf "$PACKAGE" | awk '$1 ~ /^[lh]/ {found=1} END {exit !found}'; then
      fail "archive contains symbolic or hard links"
    fi
    tar -xf "$PACKAGE" -C "$SOURCE_DIR"
    ;;
  *) fail "supported package types: .zip, .tar, .tar.gz, .tgz" ;;
esac

if find "$SOURCE_DIR" -type l -print -quit | grep -q .; then
  fail "extracted source contains symbolic links"
fi

project_candidates=()
while IFS= read -r server_dir; do
  project_dir="$(dirname "$server_dir")"
  [[ -d "$project_dir/admin-web" && -d "$project_dir/portal-web" && -d "$project_dir/agent-web" ]] || continue
  project_candidates+=("$project_dir")
done < <(find "$SOURCE_DIR" -type d -name server -not -path '*/node_modules/*' -print)

[[ ${#project_candidates[@]} -eq 1 ]] || \
  fail "expected exactly one project containing server/admin-web/portal-web/agent-web; found ${#project_candidates[@]}"
readonly PROJECT_SOURCE="${project_candidates[0]}"
printf '%s\n' "$PROJECT_SOURCE" > "$REPORT_DIR/source-root.txt"

if [[ -e "$VENDOR_WT" ]]; then
  [[ -d "$VENDOR_WT/.git" || -f "$VENDOR_WT/.git" ]] || fail "vendor worktree path is not a Git worktree: $VENDOR_WT"
  [[ "$(git -C "$VENDOR_WT" branch --show-current)" == "$VENDOR_BRANCH" ]] || fail "vendor worktree is on the wrong branch"
  [[ -z "$(git -C "$VENDOR_WT" status --porcelain)" ]] || fail "vendor worktree has uncommitted files"
else
  git -C "$REPO_ROOT" worktree add "$VENDOR_WT" "$VENDOR_BRANCH"
fi

readonly PREVIOUS_VENDOR="$(git -C "$VENDOR_WT" rev-parse HEAD)"
log "syncing supplier source into $VENDOR_WT/geo_system"
mkdir -p "$VENDOR_WT/geo_system"
rsync -a --delete --exclude-from="$EXCLUDES" "$PROJECT_SOURCE/" "$VENDOR_WT/geo_system/"

git -C "$VENDOR_WT" add -A -- geo_system
git -C "$VENDOR_WT" diff --cached --quiet && fail "supplier package has no source changes"
git -C "$VENDOR_WT" diff --cached --name-status > "$REPORT_DIR/changed-files.txt"
git -C "$VENDOR_WT" diff --cached --stat > "$REPORT_DIR/change-stat.txt"
git -C "$VENDOR_WT" commit -m "vendor: import $VERSION"
git -C "$VENDOR_WT" tag -a "$VENDOR_TAG" -m "Supplier source $VERSION"

git -C "$REPO_ROOT" worktree add -b "$UPDATE_BRANCH" "$UPDATE_WT" "$BASE_BRANCH"
set +e
git -C "$UPDATE_WT" merge --no-ff "$VENDOR_BRANCH" -m "merge: supplier update $VERSION"
merge_rc=$?
set -e
if ((merge_rc != 0)); then
  git -C "$UPDATE_WT" diff --name-only --diff-filter=U > "$REPORT_DIR/conflicts.txt"
  cat > "$REPORT_DIR/status.txt" <<EOF
MERGE_CONFLICT
Resolve conflicts in: $UPDATE_WT
After resolving, run the validation commands documented in docs/vendor-upgrade.md.
EOF
  fail "merge conflicts detected; details: $REPORT_DIR/conflicts.txt"
fi

: > "$REPORT_DIR/conflicts.txt"
if ((SKIP_TESTS)); then
  printf 'SKIPPED (--skip-tests)\n' > "$REPORT_DIR/test-result.txt"
else
  test_log="$REPORT_DIR/test-result.txt"
  : > "$test_log"
  {
    log "running Go tests"
    (cd "$UPDATE_WT/geo_system/server" && go test ./...)
    for app in admin-web agent-web portal-web; do
      log "building $app"
      (cd "$UPDATE_WT/geo_system/$app" && npm ci && npm run build)
    done
    log "checking embedded asset manifests"
    for app in admin-web agent-web portal-web; do
      manifest="$UPDATE_WT/geo_system/server/cmd/geo-server/$app/dist/.distfiles"
      [[ -f "$manifest" ]] || fail "missing embedded manifest: $manifest"
      while IFS= read -r asset || [[ -n "$asset" ]]; do
        [[ -z "$asset" || -f "$(dirname "$manifest")/$asset" ]] || fail "embedded asset missing: $app/$asset"
      done < "$manifest"
    done
    if [[ -f "$UPDATE_WT/geo_system/docker-compose.yml" ]]; then
      log "validating Docker Compose configuration"
      (cd "$UPDATE_WT/geo_system" && docker compose config --quiet)
    fi
  } 2>&1 | tee "$test_log"
fi

cat > "$REPORT_DIR/status.txt" <<EOF
READY_FOR_REVIEW
Supplier commit: $(git -C "$VENDOR_WT" rev-parse HEAD)
Supplier tag: $VENDOR_TAG
Integration branch: $UPDATE_BRANCH
Integration worktree: $UPDATE_WT
Base branch was not modified.
EOF

log "supplier update is ready for review"
log "branch: $UPDATE_BRANCH"
log "worktree: $UPDATE_WT"
log "reports: $REPORT_DIR"
log "$BASE_BRANCH was not modified"
