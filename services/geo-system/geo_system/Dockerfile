# ─────────────────────────────────────────────────────────────
# geo_system Docker 镜像（多阶段构建）
#
# 使用方式：
#   docker compose up -d
#   浏览器打开 http://localhost:8200/admin/ → 安装向导
#   DB 主机填 mysql，Redis 填 redis:6379，完成安装后自动重启
# ─────────────────────────────────────────────────────────────

# ==================== Stage 1: 前端构建 ====================
FROM node:22-bookworm AS frontend-builder
WORKDIR /build
ENV NODE_OPTIONS=--max-old-space-size=4096

# npm 淘宝镜像
RUN npm config set registry https://registry.npmmirror.com

COPY admin-web/package*.json admin-web/
COPY portal-web/package*.json portal-web/
COPY agent-web/package*.json agent-web/

RUN cd admin-web  && npm install \
 && cd ../portal-web && npm install \
 && cd ../agent-web  && npm install

COPY admin-web/  admin-web/
COPY portal-web/ portal-web/
COPY agent-web/  agent-web/

RUN cd admin-web  && npm run build \
 && cd ../portal-web && npm run build \
 && cd ../agent-web  && npm run build

# ==================== Stage 2: Go 构建 ====================
FROM golang:1-bookworm AS go-builder
WORKDIR /build
ENV GOPROXY=https://goproxy.cn,direct

# CGO=0 跳过 embedding/OCR 后端；如需启用改 1 并加 build-essential
ARG CGO_ENABLED=0

COPY server/go.mod server/go.sum ./
RUN go mod download

COPY server/ ./

# 复制前端产物到 go:embed 路径（相对 cmd/geo-server/）
COPY --from=frontend-builder /build/admin-web/dist/  cmd/geo-server/admin-web/dist/
COPY --from=frontend-builder /build/portal-web/dist/ cmd/geo-server/portal-web/dist/
COPY --from=frontend-builder /build/agent-web/dist/  cmd/geo-server/agent-web/dist/

RUN CGO_ENABLED=${CGO_ENABLED} go build -o geo-server ./cmd/geo-server
RUN CGO_ENABLED=${CGO_ENABLED} go build -o geoctl     ./cmd/geoctl

# ==================== Stage 3: 运行镜像 ====================
FROM debian:bookworm-slim

# 国内构建环境访问 deb.debian.org 偶发超时，改用同步的 Debian 镜像。
RUN sed -i \
      -e 's|http://deb.debian.org/debian|http://mirrors.aliyun.com/debian|g' \
      -e 's|http://deb.debian.org/debian-security|http://mirrors.aliyun.com/debian-security|g' \
      /etc/apt/sources.list.d/debian.sources

RUN set -eu; \
    ok=0; \
    for i in 1 2 3 4 5; do \
      if apt-get -o Acquire::Retries=8 -o Acquire::http::Timeout=40 update \
         && apt-get install -y --no-install-recommends \
            -o Acquire::Retries=8 -o Acquire::http::Timeout=40 \
            ca-certificates \
            chromium \
            curl \
            fonts-noto-cjk; then ok=1; break; fi; \
      echo "apt attempt $i failed, retrying..."; sleep 6; \
    done; \
    [ "$ok" = 1 ] || { echo "apt failed after retries"; exit 1; }; \
    fc-cache -fv; \
    rm -rf /var/lib/apt/lists/*

# go-rod 找 chromium
ENV ROD_BROWSER_BIN=/usr/bin/chromium

WORKDIR /app

COPY --from=go-builder /build/geo-server /build/geoctl ./
COPY docker/entrypoint.sh ./
RUN chmod +x entrypoint.sh

RUN mkdir -p configs storage/logs storage/uploads storage/tmp storage/vectors storage/releases

EXPOSE 8200
ENTRYPOINT ["./entrypoint.sh"]
