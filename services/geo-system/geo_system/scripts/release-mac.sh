#!/usr/bin/env bash
# Build GEO release tarball on macOS.
#
# Output:
#   server/release/geo-system-release-YYYYMMDD.tar.gz
#   server/release/geo-system-release-YYYYMMDD-2.tar.gz (same-day rebuild)
#
# Package type is selected automatically. Changes under pybrowser/ produce a
# full package; ordinary server/frontend changes produce a lightweight package.
#
# This script is self-contained: it does not depend on the old Dockerfile,
# docker-compose files, or docker/pack.sh.
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SERVER_DIR="$ROOT_DIR/server"
RELEASE_DIR="$SERVER_DIR/release"
RELEASE_BASENAME="geo-system-release"
RELEASE_STAGE_DIR="$RELEASE_DIR/package"
MODULE_PATH="github.com/yuanxujie/geo-system"

VERSION="${VERSION:-0.8.1}"
TAG="${TAG:-v0.8.1}"
GOLANG_IMAGE="${GOLANG_IMAGE:-golang:1.25-bookworm}"
PYBROWSER_BUILD_IMAGE="${PYBROWSER_BUILD_IMAGE:-python:3.12-slim-bullseye}"
DOCKER_PLATFORM="${DOCKER_PLATFORM:-linux/amd64}"
GOPROXY_VALUE="${GOPROXY:-https://goproxy.cn,direct}"
SKIP_FRONTEND=0
SKIP_PREFLIGHT=0
SKIP_PYBROWSER=0
SKIP_PYBROWSER_BUILD=0
PACKAGE_MODE="auto"
PACKAGE_TYPE=""
PACKAGE_REASON=""
BASE_REF=""
FIX_COLIMA_ROSETTA=0
DRY_RUN=0
NODE_BIN="${NODE_BIN:-}"
NPM_BIN="${NPM_BIN:-}"
RELEASE_COMMIT=""
RELEASE_BUILD_TIME=""

log() {
  printf '\n==> %s\n' "$*"
}

warn() {
  printf 'WARN: %s\n' "$*" >&2
}

fail() {
  printf 'ERROR: %s\n' "$*" >&2
  exit 1
}

select_release_file() {
  local release_date prefix candidate n
  release_date="$(date +%Y%m%d)"
  prefix="$RELEASE_BASENAME-$release_date"
  candidate="$prefix.tar.gz"
  n=2

  while [[ -e "$RELEASE_DIR/$candidate" ]]; do
    candidate="$prefix-$n.tar.gz"
    n=$((n + 1))
  done

  printf '%s\n' "$candidate"
}

usage() {
  cat <<'USAGE'
Usage: scripts/release-mac.sh [options]

Build GEO release tarball on macOS:
  1. Build admin-web / portal-web / agent-web with npm
  2. Sync dist into server/cmd/geo-server/*-web/dist for go:embed
  3. Detect full/lightweight package from changes since the previous release
  4. For a full package, build linux/amd64 geo-pybrowser in a reusable builder
  5. Build linux/amd64 geo-server + geoctl in Docker with CGO_ENABLED=1
  6. Bundle and verify server/release/geo-system-release-YYYYMMDD[-N].tar.gz

Options:
  --version <semver>       Version metadata. Default: 0.8.1
  --tag <tag>              Build tag metadata. Default: v0.8.1
  --skip-frontend          Reuse existing frontend dist directories
  --skip-preflight         Skip the small CGO smoke test
  --full                   Force a full package including geo-pybrowser
  --light                  Force a lightweight package without geo-pybrowser
  --base-ref <git-ref>     Comparison baseline for automatic package selection
  --skip-pybrowser         Deprecated alias for --light
  --skip-pybrowser-build   Reuse the existing verified pybrowser dist archive
  --golang-image <image>   Docker image for Go build. Default: golang:1.25-bookworm
  --pybrowser-build-image <image>
                           Python base used to seed the reusable pybrowser builder
  --goproxy <url>          Go module proxy. Default: https://goproxy.cn,direct
  --fix-colima-rosetta     Restart Colima with --vz-rosetta on Apple Silicon
  --node-bin <path>        Node binary override
  --npm-bin <path>         npm binary override
  --dry-run                Print planned steps without building
  -h, --help               Show this help

Examples:
  scripts/release-mac.sh --version 0.8.1 --tag v0.8.1
  scripts/release-mac.sh --full --version 0.8.1 --tag v0.8.1
  scripts/release-mac.sh --light --version 0.8.1 --tag v0.8.1
  scripts/release-mac.sh --skip-frontend --version 0.8.1 --tag v0.8.1
  scripts/release-mac.sh --fix-colima-rosetta --version 0.8.1 --tag v0.8.1
USAGE
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      VERSION="${2:?missing value for --version}"
      shift 2
      ;;
    --tag)
      TAG="${2:?missing value for --tag}"
      shift 2
      ;;
    --skip-frontend)
      SKIP_FRONTEND=1
      shift
      ;;
    --skip-preflight)
      SKIP_PREFLIGHT=1
      shift
      ;;
    --full)
      PACKAGE_MODE="full"
      shift
      ;;
    --light)
      PACKAGE_MODE="light"
      shift
      ;;
    --base-ref)
      BASE_REF="${2:?missing value for --base-ref}"
      shift 2
      ;;
    --skip-pybrowser)
      PACKAGE_MODE="light"
      shift
      ;;
    --skip-pybrowser-build)
      SKIP_PYBROWSER_BUILD=1
      shift
      ;;
    --golang-image)
      GOLANG_IMAGE="${2:?missing value for --golang-image}"
      shift 2
      ;;
    --pybrowser-build-image)
      PYBROWSER_BUILD_IMAGE="${2:?missing value for --pybrowser-build-image}"
      shift 2
      ;;
    --goproxy)
      GOPROXY_VALUE="${2:?missing value for --goproxy}"
      shift 2
      ;;
    --fix-colima-rosetta)
      FIX_COLIMA_ROSETTA=1
      shift
      ;;
    --node-bin)
      NODE_BIN="${2:?missing value for --node-bin}"
      shift 2
      ;;
    --npm-bin)
      NPM_BIN="${2:?missing value for --npm-bin}"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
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

release_commit_from_archive() {
  local archive="$1"
  local first_line commit

  first_line="$(tar -xOf "$archive" ./README.txt 2>/dev/null | sed -n '1p')" || return 1
  commit="$(sed -nE 's/.*commit ([0-9a-fA-F]{7,40}),.*/\1/p' <<<"$first_line")"
  [[ -n "$commit" ]] || return 1
  git -C "$ROOT_DIR" rev-parse --verify "${commit}^{commit}" 2>/dev/null
}

find_previous_release_commit() {
  local archive resolved current
  local best_archive=""
  local best_commit=""

  current="$(git -C "$ROOT_DIR" rev-parse HEAD)"
  for archive in "$RELEASE_DIR"/"$RELEASE_BASENAME"-[0-9]*.tar.gz; do
    [[ -f "$archive" ]] || continue
    resolved="$(release_commit_from_archive "$archive" || true)"
    [[ -n "$resolved" && "$resolved" != "$current" ]] || continue
    git -C "$ROOT_DIR" merge-base --is-ancestor "$resolved" "$current" 2>/dev/null || continue
    if [[ -z "$best_archive" || "$archive" -nt "$best_archive" ]]; then
      best_archive="$archive"
      best_commit="$resolved"
    fi
  done

  [[ -n "$best_commit" ]] && printf '%s\n' "$best_commit"
}

resolve_package_type() {
  local baseline=""
  local baseline_short=""
  local pybrowser_status=""

  case "$PACKAGE_MODE" in
    full)
      PACKAGE_TYPE="full"
      PACKAGE_REASON="forced by --full"
      ;;
    light)
      PACKAGE_TYPE="light"
      PACKAGE_REASON="forced by --light/--skip-pybrowser"
      ;;
    auto)
      pybrowser_status="$(git -C "$ROOT_DIR" status --porcelain --untracked-files=all -- pybrowser)"
      if [[ -n "$pybrowser_status" ]]; then
        PACKAGE_TYPE="full"
        PACKAGE_REASON="uncommitted pybrowser changes detected"
      else
        if [[ -n "$BASE_REF" ]]; then
          baseline="$(git -C "$ROOT_DIR" rev-parse --verify "${BASE_REF}^{commit}" 2>/dev/null)" \
            || fail "invalid --base-ref: $BASE_REF"
        else
          baseline="$(find_previous_release_commit || true)"
        fi

        if [[ -z "$baseline" ]]; then
          PACKAGE_TYPE="full"
          PACKAGE_REASON="no previous release baseline; full package is safer"
        elif git -C "$ROOT_DIR" diff --quiet "${baseline}..HEAD" -- pybrowser; then
          baseline_short="$(git -C "$ROOT_DIR" rev-parse --short "$baseline")"
          PACKAGE_TYPE="light"
          PACKAGE_REASON="pybrowser unchanged since $baseline_short"
        else
          baseline_short="$(git -C "$ROOT_DIR" rev-parse --short "$baseline")"
          PACKAGE_TYPE="full"
          PACKAGE_REASON="pybrowser changed since $baseline_short"
        fi
      fi
      ;;
    *)
      fail "invalid package mode: $PACKAGE_MODE"
      ;;
  esac

  if [[ "$PACKAGE_TYPE" == "light" ]]; then
    SKIP_PYBROWSER=1
    SKIP_PYBROWSER_BUILD=1
  else
    SKIP_PYBROWSER=0
  fi
}

resolve_package_type
RELEASE_FILE="$(select_release_file)"

if [[ "$DRY_RUN" -eq 1 ]]; then
  cat <<EOF
Build admin-web / portal-web / agent-web
Run offline desktop-login regression gate (19 selfmedia + 8 metric)
Sync dist into Go embed directories
Run CGO preflight in Docker
$(if [[ "$PACKAGE_TYPE" == "full" ]]; then echo "Build and bundle geo-pybrowser Linux AMD64 archive"; else echo "Exclude geo-pybrowser (lightweight package)"; fi)
Build geo-server and geoctl in Docker ($DOCKER_PLATFORM, CGO=1)
Create $RELEASE_DIR/$RELEASE_FILE
Verify tarball contents, linux/amd64 ELF, and CGO_ENABLED=1

Root: $ROOT_DIR
Version: $VERSION
Tag: $TAG
Package type: $PACKAGE_TYPE
Package reason: $PACKAGE_REASON
Release file: $RELEASE_FILE
Golang image: $GOLANG_IMAGE
PyBrowser base image: $PYBROWSER_BUILD_IMAGE
GOPROXY: $GOPROXY_VALUE
EOF
  exit 0
fi

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || fail "required command not found: $1"
}

require_clean_release_tree() {
  local repo_root dirty
  repo_root="$(git -C "$ROOT_DIR" rev-parse --show-toplevel 2>/dev/null)" \
    || fail "release source is not inside a git repository"
  dirty="$(git -C "$repo_root" status --porcelain --untracked-files=all)"
  [[ -z "$dirty" ]] || fail "formal release requires a clean committed tree; commit the reviewed hotfix before building"
  [[ "$TAG" == "v$VERSION" ]] || fail "release tag/version mismatch: tag=$TAG version=$VERSION"
  RELEASE_COMMIT="$(git -C "$repo_root" rev-parse HEAD)"
  [[ "$RELEASE_COMMIT" =~ ^[0-9a-f]{40}$ ]] || fail "unable to resolve full release commit"
  RELEASE_BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
}

resolve_node_and_npm() {
  local tmp_node_dir="${TMPDIR:-/tmp}/geo-release-node-bin"

  if [[ -n "$NODE_BIN" ]]; then
    [[ -x "$NODE_BIN" ]] || fail "NODE_BIN is not executable: $NODE_BIN"
    mkdir -p "$tmp_node_dir"
    ln -sf "$NODE_BIN" "$tmp_node_dir/node"
    export PATH="$tmp_node_dir:$PATH"
  elif ! command -v node >/dev/null 2>&1; then
    fail "node not found; install Node.js >= 18 or pass --node-bin"
  fi

  if [[ -n "$NPM_BIN" ]]; then
    [[ -x "$NPM_BIN" ]] || fail "NPM_BIN is not executable: $NPM_BIN"
  elif command -v npm >/dev/null 2>&1; then
    NPM_BIN="$(command -v npm)"
  else
    fail "npm not found; install npm or pass --npm-bin"
  fi
}

colima_rosetta_enabled() {
  local cfg="${HOME:-}/.colima/default/colima.yaml"
  [[ -f "$cfg" ]] && grep -Eq '^rosetta:[[:space:]]*true' "$cfg"
}

using_colima() {
  docker context show 2>/dev/null | grep -qx 'colima'
}

ensure_colima_rosetta() {
  [[ "$(uname -m)" == "arm64" ]] || return 0
  command -v colima >/dev/null 2>&1 || return 0
  using_colima || return 0
  colima_rosetta_enabled && return 0

  # Some Colima/QEMU installations can already execute cached amd64 images
  # even when the legacy rosetta flag is absent. Trust an actual smoke test.
  if docker run --rm --platform "$DOCKER_PLATFORM" "$GOLANG_IMAGE" /bin/true >/dev/null 2>&1; then
    return 0
  fi

  if [[ "$FIX_COLIMA_ROSETTA" -eq 1 ]]; then
    log "Restart Colima with Rosetta"
    colima stop || true
    colima start --memory 6 --vz-rosetta
    colima_rosetta_enabled || fail "Colima Rosetta is still disabled"
    return 0
  fi

  fail "Apple Silicon + linux/amd64 CGO needs Colima Rosetta. Run: scripts/release-mac.sh --fix-colima-rosetta ..."
}

check_deps() {
  [[ "$(uname -s)" == "Darwin" ]] || warn "not running on macOS: $(uname -s)"
  require_cmd docker
  require_cmd git
  require_cmd tar
  require_cmd grep
  require_cmd sed
  require_cmd find
  require_cmd shasum
  require_cmd file
  require_cmd awk
  resolve_node_and_npm

  docker info >/dev/null 2>&1 || fail "Docker is not running"

  log "Toolchain"
  echo "node:   $(node -v)"
  echo "npm:    $("${NPM_BIN}" -v)"
  echo "docker: $(docker version --format '{{.Server.Version}}' 2>/dev/null || echo unknown)"
  echo "context: $(docker context show 2>/dev/null || echo unknown)"
  echo "image:  $GOLANG_IMAGE ($DOCKER_PLATFORM, CGO=1)"
}

ensure_golang_image() {
  log "Ensure Docker image: $GOLANG_IMAGE ($DOCKER_PLATFORM)"
  if ! docker image inspect --platform "$DOCKER_PLATFORM" "$GOLANG_IMAGE" >/dev/null 2>&1; then
    docker pull --platform "$DOCKER_PLATFORM" "$GOLANG_IMAGE"
  fi
}

ensure_pybrowser_base_image() {
  log "Ensure Docker image: $PYBROWSER_BUILD_IMAGE ($DOCKER_PLATFORM)"
  if ! docker image inspect --platform "$DOCKER_PLATFORM" "$PYBROWSER_BUILD_IMAGE" >/dev/null 2>&1; then
    docker pull --platform "$DOCKER_PLATFORM" "$PYBROWSER_BUILD_IMAGE"
  fi
}

pybrowser_builder_image() {
  local requirements_hash
  requirements_hash="$(
    cd "$ROOT_DIR/pybrowser"
    shasum -a 256 requirements.txt requirements-dev.txt \
      | shasum -a 256 \
      | awk '{print substr($1,1,16)}'
  )"
  printf 'geo-pybrowser-builder:%s-amd64\n' "$requirements_hash"
}

ensure_pybrowser_builder() {
  local builder="$1"
  local seed="geo-pybrowser-builder-seed-$$"

  if docker image inspect --platform "$DOCKER_PLATFORM" "$builder" >/dev/null 2>&1; then
    log "Reuse pybrowser builder: $builder"
    return 0
  fi

  log "Create reusable pybrowser builder: $builder"
  docker rm -f "$seed" >/dev/null 2>&1 || true
  if ! docker run --name "$seed" --platform "$DOCKER_PLATFORM" \
    -e DEBIAN_FRONTEND=noninteractive \
    -e PIP_INDEX_URL=https://mirrors.aliyun.com/pypi/simple/ \
    -e PIP_TRUSTED_HOST=mirrors.aliyun.com \
    -v geo-pybrowser-pip-cache:/root/.cache/pip \
    -v "$ROOT_DIR/pybrowser:/src:ro" \
    "$PYBROWSER_BUILD_IMAGE" bash -lc '
      set -euo pipefail
      for f in /etc/apt/sources.list /etc/apt/sources.list.d/debian.sources; do
        [ -f "$f" ] && sed -i "s|deb.debian.org|mirrors.aliyun.com|g; s|security.debian.org|mirrors.aliyun.com|g" "$f" || true
      done
      # Docker Desktop/Rosetta can prevent the unprivileged _apt sandbox from
      # executing gpgv even when the downloaded InRelease signature is valid.
      # Keep signature verification enabled, but run the apt sandbox as root in
      # this disposable builder container so a valid repository is not rejected.
      apt-get -o APT::Sandbox::User=root update -y
      apt-get -o APT::Sandbox::User=root install -y --no-install-recommends -o Acquire::Retries=8 -o Acquire::http::Timeout=40 libgomp1 binutils tar
      if ! python -m pip install --retries 8 --timeout 60 -r /src/requirements-dev.txt; then
        echo "WARN: configured PyPI mirror is incomplete; retrying against pypi.org" >&2
        python -m pip install --index-url https://pypi.org/simple --retries 8 --timeout 60 -r /src/requirements-dev.txt
      fi
      rm -rf /var/lib/apt/lists/*
    '; then
    docker rm -f "$seed" >/dev/null 2>&1 || true
    fail "failed to create reusable pybrowser builder"
  fi
  docker commit "$seed" "$builder" >/dev/null
  docker rm "$seed" >/dev/null
}

build_pybrowser() {
  local archive checksum builder
  [[ "$SKIP_PYBROWSER" -eq 0 ]] || return 0
  archive="$ROOT_DIR/pybrowser/dist/geo-pybrowser-linux-amd64.tar.gz"
  checksum="$archive.sha256"

  if [[ "$SKIP_PYBROWSER_BUILD" -eq 1 ]]; then
    log "Reuse existing geo-pybrowser archive"
  else
    builder="$(pybrowser_builder_image)"
    ensure_pybrowser_builder "$builder"
    log "Build geo-pybrowser ($DOCKER_PLATFORM) with $builder"
    docker run --rm --platform "$DOCKER_PLATFORM" \
      -e PYBROWSER_USE_SYSTEM_ENV=1 \
      -v "$ROOT_DIR/pybrowser:/src" \
      -v "$ROOT_DIR/../contracts:/contracts:ro" \
      "$builder" bash -lc '
        set -euo pipefail
        rm -rf /build
        mkdir -p /build
        tar -C /src --exclude=build --exclude=dist --exclude=.venv --exclude=.git --exclude="*.log" --exclude="*.pyc" -cf - . | tar -C /build -xf -
        cd /build
        bash build-pybrowser.sh
        mkdir -p /src/dist
        cp -f dist/geo-pybrowser-linux-amd64.tar.gz /src/dist/
        cp -f dist/geo-pybrowser-linux-amd64.tar.gz.sha256 /src/dist/
      '
  fi

  [[ -s "$archive" ]] || fail "geo-pybrowser archive missing: $archive"
  [[ -s "$checksum" ]] || fail "geo-pybrowser checksum missing: $checksum"
  (cd "$(dirname "$archive")" && shasum -a 256 -c "$(basename "$checksum")") \
    || fail "geo-pybrowser checksum verification failed"
}

preflight_cgo() {
  [[ "$SKIP_PREFLIGHT" -eq 0 ]] || return 0

  log "Preflight: CGO=1 smoke test"
  docker run --rm --platform "$DOCKER_PLATFORM" \
    -e CGO_ENABLED=1 -e GOOS=linux -e GOARCH=amd64 \
    "$GOLANG_IMAGE" bash -lc '
      set -euo pipefail
      export PATH="/usr/local/go/bin:$PATH"
      command -v gcc >/dev/null 2>&1 || { echo "gcc missing from cached Go image" >&2; exit 1; }
      tmp="$(mktemp -d)"
      cd "$tmp"
      go mod init smoke >/dev/null
      cat > main.go <<EOF
package main
import "C"
import "fmt"
func main() { fmt.Println("cgo-ok") }
EOF
      go build -o smoke .
      ./smoke
    ' || fail "CGO preflight failed; on Apple Silicon, retry with --fix-colima-rosetta"
}

build_frontend() {
  if [[ "$SKIP_FRONTEND" -eq 1 ]]; then
    log "Skip frontend build"
    for app in admin-web portal-web agent-web; do
      [[ -f "$ROOT_DIR/$app/dist/index.html" ]] || fail "$app/dist/index.html missing; cannot --skip-frontend"
    done
    return
  fi

  export NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=4096}"
  for app in admin-web portal-web agent-web; do
    log "Build $app"
    (
      cd "$ROOT_DIR/$app"
      if [[ ! -d node_modules ]]; then
        "$NPM_BIN" install --registry=https://registry.npmmirror.com
      fi
      "$NPM_BIN" run build
    )
  done
}

sync_dist() {
  local app="$1"
  local dest="$2"
  local src="$ROOT_DIR/$app/dist"

  [[ -f "$src/index.html" ]] || fail "$src/index.html missing"
  rm -rf "$dest"
  mkdir -p "$dest"
  cp -a "$src/." "$dest/"
  (
    cd "$dest"
    find . -type f ! -name '.distfiles' | sed 's#^\./##' | LC_ALL=C sort > .distfiles
  )
  echo "synced $app/dist -> ${dest#$ROOT_DIR/}"
}

sync_all_dist() {
  log "Sync dist into Go embed directories"
  sync_dist admin-web "$SERVER_DIR/cmd/geo-server/admin-web/dist"
  sync_dist portal-web "$SERVER_DIR/cmd/geo-server/portal-web/dist"
  sync_dist agent-web "$SERVER_DIR/cmd/geo-server/agent-web/dist"
}

docker_pack() {
  local pack_script
  [[ -n "$RELEASE_COMMIT" && -n "$RELEASE_BUILD_TIME" ]] || fail "release identity was not initialized"
  pack_script="$SERVER_DIR/.release-pack.sh"

  cat > "$pack_script" <<'PACK'
#!/usr/bin/env bash
set -Eeuo pipefail
export PATH="/usr/local/go/bin:$PATH"

SERVER_DIR="/src"
RELEASE_DIR="$SERVER_DIR/release"
RELEASE_STAGE_DIR="$RELEASE_DIR/package"
RELEASE_FILE="${RELEASE_FILE:?missing RELEASE_FILE}"
MODULE_PATH="github.com/yuanxujie/geo-system"

cd "$SERVER_DIR"

if [ "${CGO_ENABLED:-0}" = "1" ] && ! command -v gcc >/dev/null 2>&1; then
  echo "===== Install build-essential (CGO) ====="
  apt-get -o APT::Sandbox::User=root update -qq
  apt-get -o APT::Sandbox::User=root install -y -qq build-essential >/dev/null
fi

VERSION="${VERSION:-0.8.1}"
TAG="${TAG:-v0.8.1}"
COMMIT="${COMMIT:-unknown}"
BUILD_TIME="${BUILD_TIME:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
PACKAGE_TYPE="${PACKAGE_TYPE:-full}"
GOOS="${GOOS:-linux}"
GOARCH="${GOARCH:-amd64}"
CGO_ENABLED="${CGO_ENABLED:-1}"

LDFLAGS="-s -w"
LDFLAGS="$LDFLAGS -X $MODULE_PATH/internal/pkg/version.Version=$VERSION"
LDFLAGS="$LDFLAGS -X $MODULE_PATH/internal/pkg/version.BuildTag=$TAG"
LDFLAGS="$LDFLAGS -X $MODULE_PATH/internal/pkg/version.Commit=$COMMIT"
LDFLAGS="$LDFLAGS -X $MODULE_PATH/internal/pkg/version.BuildTime=$BUILD_TIME"

export GOOS GOARCH CGO_ENABLED GOPROXY GOSUMDB

echo "===== Build geo-server ($GOOS/$GOARCH CGO=$CGO_ENABLED) ====="
go build -p="${GO_BUILD_PARALLELISM:-1}" -ldflags="$LDFLAGS" -trimpath -o geo-server ./cmd/geo-server

echo "===== Build geoctl ($GOOS/$GOARCH CGO=0) ====="
CGO_ENABLED=0 go build -p="${GO_BUILD_PARALLELISM:-1}" -ldflags="$LDFLAGS" -trimpath -o geoctl ./cmd/geoctl

echo "===== Pack release ====="
rm -rf "$RELEASE_STAGE_DIR"
mkdir -p "$RELEASE_STAGE_DIR/configs"
mkdir -p "$RELEASE_STAGE_DIR/storage"/{logs,tmp,uploads,vectors,releases}
for sub in logs tmp uploads vectors releases; do
  touch "$RELEASE_STAGE_DIR/storage/$sub/.gitkeep"
done

cp geo-server geoctl "$RELEASE_STAGE_DIR/"
cp configs/config.example.yaml "$RELEASE_STAGE_DIR/configs/"

if [ -d "$SERVER_DIR/../deploy" ]; then
  cp -r "$SERVER_DIR/../deploy" "$RELEASE_STAGE_DIR/deploy"
fi
if [ -d "$SERVER_DIR/../docs" ]; then
  mkdir -p "$RELEASE_STAGE_DIR/docs"
  find "$SERVER_DIR/../docs" -maxdepth 1 -type f -name '*.md' -exec cp {} "$RELEASE_STAGE_DIR/docs/" \;
fi

if [ "${SKIP_PYBROWSER:-0}" != "1" ]; then
  mkdir -p "$RELEASE_STAGE_DIR/dist/pybrowser"
  cp /pybrowser-dist/geo-pybrowser-linux-amd64.tar.gz "$RELEASE_STAGE_DIR/dist/pybrowser/"
  cp /pybrowser-dist/geo-pybrowser-linux-amd64.tar.gz.sha256 "$RELEASE_STAGE_DIR/dist/pybrowser/"
fi

# Bind the source commit to the exact executable and archive bytes shipped in
# this package. A light package has no Python artifact and stays source_only.
if [ "${SKIP_PYBROWSER:-0}" = "1" ]; then
  printf 'source_commit=%s\n' "$COMMIT" > "$RELEASE_STAGE_DIR/RELEASE-MANIFEST.txt"
else
  py_archive="$RELEASE_STAGE_DIR/dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz"
  go_sha="$(sha256sum "$RELEASE_STAGE_DIR/geo-server")"
  archive_sha="$(sha256sum "$py_archive")"
  py_sha="$(tar -xOzf "$py_archive" geo-pybrowser/geo-pybrowser | sha256sum)"
  cat > "$RELEASE_STAGE_DIR/RELEASE-MANIFEST.txt" <<MANIFEST
source_commit=$COMMIT
geo_server_sha256=${go_sha%% *}
pybrowser_executable_sha256=${py_sha%% *}
pybrowser_archive_sha256=${archive_sha%% *}
MANIFEST
fi

# On BT-managed hosts, the persistent helper keeps process control and logs in
# the panel even when a release refreshes these bundled shell entrypoints.
cat > "$RELEASE_STAGE_DIR/start.sh" <<'START'
#!/bin/bash
cd "$(dirname "$0")"
if [ -x ./bt-projectctl.py ] && [ -x /www/server/panel/pyenv/bin/python3 ]; then
  exec ./bt-projectctl.py start
fi
chmod +x ./geo-server ./geoctl 2>/dev/null
if [ -f geo-server.pid ] && kill -0 "$(cat geo-server.pid)" 2>/dev/null; then
  echo "geo-server already running (PID: $(cat geo-server.pid))"
  exit 1
fi
echo "Starting geo-server ..."
nohup ./geo-server --config configs/config.yaml > geo-server.log 2>&1 &
echo $! > geo-server.pid
sleep 1
if kill -0 "$(cat geo-server.pid)" 2>/dev/null; then
  echo "Started (PID: $(cat geo-server.pid)), log: geo-server.log"
else
  echo "Start failed, check geo-server.log:"
  tail -n 30 geo-server.log
  exit 1
fi
START

cat > "$RELEASE_STAGE_DIR/stop.sh" <<'STOP'
#!/bin/bash
cd "$(dirname "$0")"
if [ -x ./bt-projectctl.py ] && [ -x /www/server/panel/pyenv/bin/python3 ]; then
  exec ./bt-projectctl.py stop
fi
if [ -f geo-server.pid ]; then
  PID=$(cat geo-server.pid)
  if kill -0 "$PID" 2>/dev/null; then
    kill "$PID"
    n=0
    while kill -0 "$PID" 2>/dev/null && [ "$n" -lt 30 ]; do
      sleep 1
      n=$((n + 1))
    done
    kill -0 "$PID" 2>/dev/null && kill -9 "$PID"
    echo "Stopped (PID: $PID)"
  else
    echo "Process not running"
  fi
  rm -f geo-server.pid
else
  echo "PID file not found"
fi
STOP

cat > "$RELEASE_STAGE_DIR/restart.sh" <<'RESTART'
#!/bin/bash
cd "$(dirname "$0")"
if [ -x ./bt-projectctl.py ] && [ -x /www/server/panel/pyenv/bin/python3 ]; then
  exec ./bt-projectctl.py restart
fi
./stop.sh
sleep 1
./start.sh
RESTART

chmod +x "$RELEASE_STAGE_DIR/start.sh" "$RELEASE_STAGE_DIR/stop.sh" "$RELEASE_STAGE_DIR/restart.sh"

echo "===== Bundle source ====="
mkdir -p "$RELEASE_STAGE_DIR/source"
cp go.mod go.sum "$RELEASE_STAGE_DIR/source/"
mkdir -p "$RELEASE_STAGE_DIR/source/cmd"
# The offline node builder needs only these two commands. Other cmd/ entries
# include one-off diagnostics and must never be shipped in a customer package.
for command in geo-server geoctl; do
  cp -r "cmd/$command" "$RELEASE_STAGE_DIR/source/cmd/"
done
for dir in internal pkg; do
  [ -d "$dir" ] && cp -r "$dir" "$RELEASE_STAGE_DIR/source/"
done
mkdir -p "$RELEASE_STAGE_DIR/source/configs"
cp configs/config.example.yaml "$RELEASE_STAGE_DIR/source/configs/"
if go mod vendor -o "$RELEASE_STAGE_DIR/source/vendor" 2>/dev/null; then
  echo "vendor bundled"
else
  echo "vendor skipped"
fi

if [ "${SKIP_PYBROWSER:-0}" = "1" ]; then
  PYBROWSER_DESCRIPTION="excluded; keep the existing deployed pybrowser runtime"
else
  PYBROWSER_DESCRIPTION="included"
fi

cat > "$RELEASE_STAGE_DIR/README.txt" <<README
geo-system $VERSION ($TAG, commit $COMMIT, built $BUILD_TIME)
Package type: $PACKAGE_TYPE
PyBrowser: $PYBROWSER_DESCRIPTION

Directory:
  geo-server     Main binary (admin-web/portal-web/agent-web embedded)
  geoctl         Ops CLI
  configs/       Runtime config (config.example.yaml)
  storage/       Runtime data (logs, uploads, vectors, releases)
  dist/pybrowser Python browser executor archive + sha256
  start.sh / stop.sh / restart.sh

Deploy:
  1. tar -xzf $RELEASE_FILE -C /www/geo
  2. cd /www/geo && ./start.sh
  3. Open http://<server-ip>:8200/admin/
README

echo "===== Create tar.gz ====="
mkdir -p "$RELEASE_DIR"
TAR_FILE="$RELEASE_DIR/$RELEASE_FILE"
tar -czf "$TAR_FILE" -C "$RELEASE_STAGE_DIR" .
rm -f "$SERVER_DIR/geo-server" "$SERVER_DIR/geoctl"
du -h "$TAR_FILE"
PACK
  chmod +x "$pack_script"

  log "Docker pack ($DOCKER_PLATFORM CGO=1)"
  if ! docker run --rm --platform "$DOCKER_PLATFORM" --ulimit core=0 \
    -v "$SERVER_DIR:/src" \
    -v "$ROOT_DIR/pybrowser/dist:/pybrowser-dist:ro" \
    -v geo-system-go-mod-cache:/go/pkg/mod \
    -v geo-system-go-build-cache:/root/.cache/go-build \
    -e GOOS=linux -e GOARCH=amd64 -e CGO_ENABLED=1 \
    -e GOMAXPROCS=1 -e GO_BUILD_PARALLELISM=1 \
    -e VERSION="$VERSION" -e TAG="$TAG" -e COMMIT="$RELEASE_COMMIT" -e BUILD_TIME="$RELEASE_BUILD_TIME" \
    -e RELEASE_FILE="$RELEASE_FILE" \
    -e PACKAGE_TYPE="$PACKAGE_TYPE" \
    -e SKIP_PYBROWSER="$SKIP_PYBROWSER" \
    -e GOPROXY="$GOPROXY_VALUE" -e GOSUMDB=off \
    -w /src "$GOLANG_IMAGE" bash /src/.release-pack.sh; then
    rm -f "$pack_script"
    fail "Docker release pack failed"
  fi
  rm -f "$pack_script"
}

verify_release() {
  local tarball="$RELEASE_DIR/$RELEASE_FILE"
  local list_file

  log "Verify release artifact"
  [[ -s "$tarball" ]] || fail "release tarball missing: $tarball"

  list_file="$(mktemp)"
  tar -tzf "$tarball" > "$list_file"
  grep -Eq '^\./geo-server$' "$list_file" || fail "tarball missing geo-server"
  grep -Eq '^\./geoctl$' "$list_file" || fail "tarball missing geoctl"
  grep -Eq '^\./configs/config.example.yaml$' "$list_file" || fail "tarball missing config.example.yaml"
  grep -Eq '^\./RELEASE-MANIFEST.txt$' "$list_file" || fail "tarball missing release manifest"
  grep -Eq '^\./source/cmd/geoctl/' "$list_file" || fail "tarball source is missing geoctl"
  if grep -E '^\./source/cmd/[^/]+/$' "$list_file" | grep -Ev '^\./source/cmd/(geo-server|geoctl)/$' >/dev/null; then
    fail "tarball source contains an unexpected command"
  fi
  for app in admin-web portal-web agent-web; do
    grep -Eq "^\\./source/cmd/geo-server/$app/dist/index.html$" "$list_file" \
      || fail "tarball source is missing embedded $app dist"
  done
  if [[ "$SKIP_PYBROWSER" -eq 0 ]]; then
    grep -Eq '^\./dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz$' "$list_file" || fail "tarball missing geo-pybrowser archive"
    grep -Eq '^\./dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz.sha256$' "$list_file" || fail "tarball missing geo-pybrowser checksum"
  elif grep -Eq '^\./dist/pybrowser/' "$list_file"; then
    fail "lightweight tarball unexpectedly contains geo-pybrowser"
  fi
  rm -f "$list_file"

  tar -xOf "$tarball" ./README.txt | grep -Fqx "Package type: $PACKAGE_TYPE" \
    || fail "tarball README package type mismatch"
  tar -xOf "$tarball" ./README.txt | grep -Fqx "geo-system $VERSION ($TAG, commit $RELEASE_COMMIT, built $RELEASE_BUILD_TIME)" \
    || fail "tarball README version metadata mismatch"

  local manifest
  manifest="$(tar -xOf "$tarball" ./RELEASE-MANIFEST.txt)"
  grep -Fqx "source_commit=$RELEASE_COMMIT" <<<"$manifest" \
    || fail "release manifest source commit mismatch"
  if [[ "$SKIP_PYBROWSER" -eq 0 ]]; then
    local go_sha py_sha archive_sha py_archive
    py_archive="$RELEASE_STAGE_DIR/dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz"
    go_sha="$(shasum -a 256 "$RELEASE_STAGE_DIR/geo-server")"
    archive_sha="$(shasum -a 256 "$py_archive")"
    py_sha="$(tar -xOzf "$py_archive" geo-pybrowser/geo-pybrowser | shasum -a 256)"
    grep -Fqx "geo_server_sha256=${go_sha%% *}" <<<"$manifest" \
      || fail "release manifest Go executable mismatch"
    grep -Fqx "pybrowser_executable_sha256=${py_sha%% *}" <<<"$manifest" \
      || fail "release manifest Python executable mismatch"
    grep -Fqx "pybrowser_archive_sha256=${archive_sha%% *}" <<<"$manifest" \
      || fail "release manifest Python archive mismatch"
  fi

  if [[ "$SKIP_PYBROWSER" -eq 0 ]]; then
    (cd "$RELEASE_STAGE_DIR/dist/pybrowser" && shasum -a 256 -c geo-pybrowser-linux-amd64.tar.gz.sha256) \
      || fail "packaged geo-pybrowser checksum verification failed"
  fi

  docker run --rm --platform "$DOCKER_PLATFORM" \
    -v "$RELEASE_STAGE_DIR/geo-server:/geo-server:ro" \
    "$GOLANG_IMAGE" go version -m /geo-server | grep -q 'build[[:space:]]*CGO_ENABLED=1' \
    || fail "geo-server was not built with CGO_ENABLED=1"

  for metadata in "$VERSION" "$TAG" "$RELEASE_COMMIT" "$RELEASE_BUILD_TIME"; do
    grep -aFq "$metadata" "$RELEASE_STAGE_DIR/geo-server" \
      || fail "geo-server is missing injected release metadata: $metadata"
  done

  file "$RELEASE_STAGE_DIR/geo-server" | grep -Eq 'ELF 64-bit.*x86-64' \
    || fail "geo-server is not a linux/amd64 ELF"

  ls -lh "$tarball"
  (cd "$RELEASE_DIR" && shasum -a 256 "$(basename "$tarball")" > "$(basename "$tarball").sha256")
  (cd "$RELEASE_DIR" && shasum -a 256 -c "$(basename "$tarball").sha256") \
    || fail "release tarball checksum verification failed"
  cat "$tarball.sha256"
}

run_desktop_login_gate() {
  local builder="$1"
  log "Prepackage: offline desktop login regression gate"
  GOLANG_IMAGE="$GOLANG_IMAGE" \
    GOPROXY="$GOPROXY_VALUE" \
    DOCKER_PLATFORM="$DOCKER_PLATFORM" \
    GEO_PYBROWSER_TEST_IMAGE="$builder" \
    GEO_PYBROWSER_TEST_IMAGE_READY=1 \
    "$ROOT_DIR/scripts/test-desktop-login-local.sh"
}

main() {
  local pybrowser_builder
  cd "$ROOT_DIR"
  require_clean_release_tree
  check_deps
  ensure_golang_image
  ensure_colima_rosetta
  ensure_pybrowser_base_image
  pybrowser_builder="$(pybrowser_builder_image)"
  ensure_pybrowser_builder "$pybrowser_builder"
  run_desktop_login_gate "$pybrowser_builder"
  preflight_cgo
  build_frontend
  build_pybrowser
  sync_all_dist
  docker_pack
  verify_release
  # The tarball and checksum are the retained artifacts. The unpacked staging
  # tree duplicates their contents and is only needed during verification.
  rm -rf -- "$RELEASE_STAGE_DIR"
  log "Package type: $PACKAGE_TYPE ($PACKAGE_REASON)"
  log "Release ready: $RELEASE_DIR/$RELEASE_FILE"
}

main "$@"
