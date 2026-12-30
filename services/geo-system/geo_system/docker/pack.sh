#!/bin/bash
# Docker 内打包脚本：Go build + 生成 geo-system-release-YYYYMMDD.tar.gz → 宿主机 server/release/
set -euo pipefail

# SERVER_DIR 由 docker-compose volume mount 决定: ./server → /src
SERVER_DIR="${SERVER_DIR:-/src}"
RELEASE_DIR="$SERVER_DIR/release"
RELEASE_NAME="geo-system-release"
MODULE_PATH="github.com/yuanxujie/geo-system"

# 与 server/deploy.ps1 保持同一发布包命名规则。同日重复打包自动追加 -2、-3；
# 默认按业务时区取日期，避免 UTC 容器在北京时间凌晨生成“昨天”的文件名；
# CI 可通过 RELEASE_DATE=YYYYMMDD 或 RELEASE_TZ 覆盖。
RELEASE_TZ="${RELEASE_TZ:-Asia/Shanghai}"
RELEASE_DATE="${RELEASE_DATE:-$(TZ="$RELEASE_TZ" date +%Y%m%d)}"
case "$RELEASE_DATE" in
    [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]) ;;
    *) echo "RELEASE_DATE must use YYYYMMDD format" >&2; exit 1 ;;
esac
ARCHIVE_PREFIX="$RELEASE_NAME-$RELEASE_DATE"
ARCHIVE_NAME="$ARCHIVE_PREFIX.tar.gz"
ARCHIVE_SEQ=2
while [ -e "$RELEASE_DIR/$ARCHIVE_NAME" ] || [ -e "$SERVER_DIR/$ARCHIVE_NAME" ]; do
    ARCHIVE_NAME="$ARCHIVE_PREFIX-$ARCHIVE_SEQ.tar.gz"
    ARCHIVE_SEQ=$((ARCHIVE_SEQ + 1))
done

cd "$SERVER_DIR"

# ── 安装 C 编译器（CGO 需要） ──────────────────────────────
if [ "${CGO_ENABLED:-0}" = "1" ] && ! command -v gcc &>/dev/null; then
    echo "===== Install build-essential (CGO) ====="
    apt-get update -qq && apt-get install -y -qq build-essential
fi

# ── 版本信息 ──────────────────────────────────────────────
VERSION="${VERSION:-0.7.0}"
TAG="${TAG:-v0.7.0}"
COMMIT="${COMMIT:-unknown}"
BUILD_TIME="${BUILD_TIME:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
GOOS="${GOOS:-linux}"
GOARCH="${GOARCH:-amd64}"
CGO_ENABLED="${CGO_ENABLED:-0}"

echo "===== Build geo-server ($GOOS/$GOARCH CGO=$CGO_ENABLED) ====="

LDFLAGS="-s -w"
LDFLAGS="$LDFLAGS -X $MODULE_PATH/internal/pkg/version.Version=$VERSION"
LDFLAGS="$LDFLAGS -X $MODULE_PATH/internal/pkg/version.BuildTag=$TAG"
LDFLAGS="$LDFLAGS -X $MODULE_PATH/internal/pkg/version.Commit=$COMMIT"
LDFLAGS="$LDFLAGS -X $MODULE_PATH/internal/pkg/version.BuildTime=$BUILD_TIME"

export GOOS GOARCH CGO_ENABLED

go build -ldflags="$LDFLAGS" -trimpath -o geo-server ./cmd/geo-server
go build -ldflags="$LDFLAGS" -trimpath -o geoctl     ./cmd/geoctl

echo "===== Pack release ====="

# release 目录会整体重建；先暂存历史发布包，成功或失败退出时再原样放回，
# 既支持同日多次打包编号，也避免把旧 tar.gz 嵌套进新 tar.gz。
ARCHIVE_STASH="$(mktemp -d "$SERVER_DIR/.release-archives.XXXXXX")"
restore_archives() {
    mkdir -p "$RELEASE_DIR"
    find "$ARCHIVE_STASH" -maxdepth 1 -type f -name '*.tar.gz' -exec mv {} "$RELEASE_DIR/" \;
    rmdir "$ARCHIVE_STASH" 2>/dev/null || true
}
trap restore_archives EXIT
if [ -d "$RELEASE_DIR" ]; then
    find "$RELEASE_DIR" -maxdepth 1 -type f -name "$RELEASE_NAME*.tar.gz" -exec mv {} "$ARCHIVE_STASH/" \;
fi
rm -rf "$RELEASE_DIR"
mkdir -p "$RELEASE_DIR/configs"
mkdir -p "$RELEASE_DIR/storage"/{logs,tmp,uploads,vectors,releases}
for sub in logs tmp uploads vectors releases; do
    touch "$RELEASE_DIR/storage/$sub/.gitkeep"
done

cp geo-server geoctl "$RELEASE_DIR/"
cp configs/config.example.yaml "$RELEASE_DIR/configs/"

# deploy 参考文件
if [ -d /deploy ]; then
    cp -r /deploy "$RELEASE_DIR/deploy"
fi

# docs
if [ -f /docs/custom-domain-tls.md ]; then
    mkdir -p "$RELEASE_DIR/docs"
    cp /docs/custom-domain-tls.md "$RELEASE_DIR/docs/"
fi

# ── 启动脚本 ──────────────────────────────────────────────
cat > "$RELEASE_DIR/start.sh" << 'STARTEOF'
#!/bin/bash
cd "$(dirname "$0")"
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
STARTEOF

cat > "$RELEASE_DIR/stop.sh" << 'STOPEOF'
#!/bin/bash
cd "$(dirname "$0")"
if [ -f geo-server.pid ]; then
    PID=$(cat geo-server.pid)
    if kill -0 "$PID" 2>/dev/null; then
        kill "$PID"
        n=0
        while kill -0 "$PID" 2>/dev/null && [ "$n" -lt 30 ]; do
            sleep 1; n=$((n + 1))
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
STOPEOF

cat > "$RELEASE_DIR/restart.sh" << 'RESTARTEOF'
#!/bin/bash
cd "$(dirname "$0")"
./stop.sh
sleep 1
./start.sh
RESTARTEOF

chmod +x "$RELEASE_DIR/start.sh" "$RELEASE_DIR/stop.sh" "$RELEASE_DIR/restart.sh"

# ── source 打包(供中心现编现打节点发布包) ─────────────────
echo "===== Bundle source ====="
mkdir -p "$RELEASE_DIR/source"
cp go.mod go.sum "$RELEASE_DIR/source/"
for dir in cmd internal pkg; do
    cp -r "$dir" "$RELEASE_DIR/source/"
done
mkdir -p "$RELEASE_DIR/source/configs"
cp configs/config.example.yaml "$RELEASE_DIR/source/configs/"

# vendor
if go mod vendor -o "$RELEASE_DIR/source/vendor" 2>/dev/null; then
    echo "vendor bundled"
else
    echo "vendor skipped"
fi

# ── README ────────────────────────────────────────────────
cat > "$RELEASE_DIR/README.txt" << READEOF
geo-system $VERSION ($TAG, built $(date '+%Y-%m-%d %H:%M:%S'))

Directory:
  geo-server     Main binary (admin-web/portal-web/agent-web embedded)
  geoctl         Ops CLI
  configs/       Runtime config (config.example.yaml)
  storage/       Runtime data (logs, uploads, vectors, releases)
  start.sh / stop.sh / restart.sh

Deploy:
  1. tar -xzf $ARCHIVE_NAME -C /www/geo
  2. cd /www/geo && ./start.sh
  3. Open http://<server-ip>:8200/admin/
READEOF

# ── tar.gz ────────────────────────────────────────────────
echo "===== Create tar.gz ====="
# 先放到上级目录再移回,避免 tar 把自己打包进去
TAR_FILE="$SERVER_DIR/$ARCHIVE_NAME"
rm -f "$TAR_FILE"
tar -czf "$TAR_FILE" -C "$RELEASE_DIR" .
mv "$TAR_FILE" "$RELEASE_DIR/"

SIZE_MB=$(du -m "$RELEASE_DIR/$ARCHIVE_NAME" | cut -f1)
echo "===== Done: $ARCHIVE_NAME ($SIZE_MB MB) ====="
echo "  → $RELEASE_DIR/$ARCHIVE_NAME"
