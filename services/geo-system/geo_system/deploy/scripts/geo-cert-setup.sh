#!/usr/bin/env bash
# =============================================================================
# geo-cert-setup.sh — 一键装好「客户自有域名 HTTPS 自动签」环境。
#
# 干的事(全部幂等,可在任意新环境/新机器重复运行):
#   1) 装依赖 jq / curl(自动识别 apt/dnf/yum/zypper/apk)
#   2) 装 acme.sh(已装跳过)
#   3) CA 设为 Let's Encrypt + 注册账户
#   4) 写 crontab:每 10 分钟跑同目录 geo-cert-cron.sh(去重,不重复写)
#   5) 体检:读 config.yaml 的 token,跑一次试签
#
# 用法:  sudo ./geo-cert-setup.sh <ACME 注册邮箱>
#   例:  sudo ./geo-cert-setup.sh ops@yxjai.cn
#
# 前置:config.yaml 里已配 site.tls_cron_token(随机长串)且 site.nginx_reconcile_enabled: true,
#       并已重启 geo-server。脚本会自动从 config.yaml 读 token,无需手填。
# =============================================================================
set -euo pipefail

EMAIL="${1:-}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CRON_SCRIPT="$SCRIPT_DIR/geo-cert-cron.sh"
# config.yaml 默认在发布包 configs/ 下:<release>/deploy/scripts/ → ../../configs/config.yaml;GEO_CONFIG 可覆盖。
CONFIG="${GEO_CONFIG:-$SCRIPT_DIR/../../configs/config.yaml}"

info() { echo "[geo-cert-setup] $*"; }
die()  { echo "[geo-cert-setup] 错误: $*" >&2; exit 1; }
# run_to <秒> <命令...>:有 timeout 则限时跑(防单个外网步骤挂死耗光总预算),否则直接跑。
run_to() { local t="$1"; shift; if command -v timeout >/dev/null 2>&1; then timeout "$t" "$@"; else "$@"; fi; }

[ -n "$EMAIL" ]        || die "用法: $0 <ACME 注册邮箱>   例: $0 ops@yxjai.cn"
[ -f "$CRON_SCRIPT" ]  || die "同目录未找到 geo-cert-cron.sh: $CRON_SCRIPT"
[ "$(id -u)" = "0" ]   || info "提示:非 root 运行,装包/写 crontab/读证书目录可能失败,建议改用 sudo。"

# ── 1. 依赖 jq / curl ────────────────────────────────────────────────────────
install_pkg() {
  if   command -v apt-get >/dev/null 2>&1; then apt-get update -y && apt-get install -y "$@"
  elif command -v dnf     >/dev/null 2>&1; then dnf install -y "$@"
  elif command -v yum     >/dev/null 2>&1; then yum install -y "$@"
  elif command -v zypper  >/dev/null 2>&1; then zypper -n install "$@"
  elif command -v apk     >/dev/null 2>&1; then apk add --no-cache "$@"
  else die "未识别包管理器,请手动安装: $*"
  fi
}
# git 用于国内回落(gitee 镜像 clone 安装 acme.sh);拉不到也不致命,后面有 tarball 兜底判断。
for dep in curl jq git; do
  command -v "$dep" >/dev/null 2>&1 || { info "安装依赖 $dep ..."; install_pkg "$dep" || true; }
done

# ── 2. 安装 acme.sh(官方源限时 → 失败自动回落 gitee 镜像,解决国内拉 GitHub 超时)──────────
ACME="$HOME/.acme.sh/acme.sh"
install_acme() {
  # 官方一键(脚本内部从 GitHub 拉 tar.gz);timeout 兜底,国内卡住 60s 内放弃转镜像。
  # EMAIL 经 $1 传入内层 sh,避免拼进命令字符串。
  if command -v timeout >/dev/null 2>&1; then
    timeout 60 sh -c 'curl -fsSL https://get.acme.sh | sh -s "email=$1"' _ "$EMAIL" >/dev/null 2>&1 || true
  else
    curl -fsSL --connect-timeout 10 --max-time 60 https://get.acme.sh | sh -s "email=$EMAIL" >/dev/null 2>&1 || true
  fi
  [ -x "$ACME" ] && return 0

  info "官方源不可达,改用 gitee 镜像安装 acme.sh ..."
  local tmp; tmp="$(mktemp -d 2>/dev/null || echo "/tmp/acmesh.$$")"; mkdir -p "$tmp"
  if command -v git >/dev/null 2>&1 && run_to 120 git clone --depth 1 https://gitee.com/neilpang/acme.sh.git "$tmp/acme.sh" >/dev/null 2>&1; then
    ( cd "$tmp/acme.sh" && ./acme.sh --install -m "$EMAIL" >/dev/null 2>&1 ) || true
  fi
  rm -rf "$tmp"
  [ -x "$ACME" ] && return 0
  return 1
}
if [ ! -x "$ACME" ]; then
  info "安装 acme.sh 到 $HOME/.acme.sh(官方源失败将自动回落 gitee 镜像)..."
  install_acme || true
fi
[ -x "$ACME" ] || die "acme.sh 安装失败(官方源与 gitee 镜像均不可达)。请检查网络/代理后重试,或手动安装:git clone https://gitee.com/neilpang/acme.sh.git && cd acme.sh && ./acme.sh --install -m $EMAIL"

# ── 3. 注册 ACME 账户:Let's Encrypt 主 + ZeroSSL 兜底(国内偶发抽风时另一家顶上)──────────
info "注册 ACME 账户(Let's Encrypt 主、ZeroSSL 兜底;每家限时 90s,挂死即换下一家)..."
DEFAULT_CA=""
# 单步 timeout 是关键:LE 在国内偶尔连不上会无限挂死,不限时会耗光总预算(进程被外层 kill)、轮不到 ZeroSSL。
if run_to 90 "$ACME" --register-account -m "$EMAIL" --server letsencrypt >/dev/null 2>&1; then
  DEFAULT_CA="letsencrypt"
else
  info "Let's Encrypt 账户注册超时/失败,改试 ZeroSSL ..."
fi
# ZeroSSL 用邮箱由 acme.sh 自动生成 EAB;尽量也注册上,供签发阶段兜底切换。
if run_to 90 "$ACME" --register-account -m "$EMAIL" --server zerossl >/dev/null 2>&1; then
  [ -z "$DEFAULT_CA" ] && DEFAULT_CA="zerossl"
fi
if [ -n "$DEFAULT_CA" ]; then
  "$ACME" --set-default-ca --server "$DEFAULT_CA" >/dev/null 2>&1 || true
  info "默认 CA=$DEFAULT_CA(签发时该家失败,cron 会自动换另一家重试)"
else
  info "⚠ 两家 CA 账户都没注册成功(网络?);签发阶段 cron 仍会逐家兜底重试"
fi

# ── 4. 写 crontab(每 10 分钟,去重)────────────────────────────────────────
chmod +x "$CRON_SCRIPT"
LOG_DIR="/www/wwwlogs"; [ -d "$LOG_DIR" ] || LOG_DIR="/var/log"
mkdir -p "$LOG_DIR" 2>/dev/null || true
LOG="${GEO_CRON_LOG:-$LOG_DIR/geo-cert-cron.log}"
# 把本次环境(配置路径 / ACME webroot / 后端地址)固化进 crontab 行,使定时续期与 nginx 站点用同一套
# 路径/端口——尤其节点形态(webroot 非默认、后端 8300)时,否则 cron 用默认值会签到错目录/连错端口。
# cron 运行环境极简,故用 env 内联传递(这些路径不含空格)。
CRON_ENV=""
[ -n "${GEO_CONFIG:-}" ]   && CRON_ENV="$CRON_ENV GEO_CONFIG=$GEO_CONFIG"
[ -n "${GEO_WEBROOT:-}" ]  && CRON_ENV="$CRON_ENV GEO_WEBROOT=$GEO_WEBROOT"
[ -n "${GEO_API_BASE:-}" ] && CRON_ENV="$CRON_ENV GEO_API_BASE=$GEO_API_BASE"
CRON_LINE="*/10 * * * *${CRON_ENV:+ env$CRON_ENV} $CRON_SCRIPT >> $LOG 2>&1"
( crontab -l 2>/dev/null | grep -vF "$CRON_SCRIPT" || true; echo "$CRON_LINE" ) | crontab -
info "已写入 crontab(每 10 分钟):"
crontab -l 2>/dev/null | grep -F "$CRON_SCRIPT" || true

# ── 5. 体检 ──────────────────────────────────────────────────────────────────
read_token() {
  [ -f "$CONFIG" ] || return 0
  grep -E '^[[:space:]]*tls_cron_token[[:space:]]*:' "$CONFIG" 2>/dev/null | head -n1 \
    | sed -E 's/^[^:]*:[[:space:]]*//; s/[[:space:]]+#.*$//; s/[[:space:]]+$//; s/^"//; s/"$//'
}
TOKEN="$(read_token || true)"
if [ -z "$TOKEN" ]; then
  GEN="$(openssl rand -hex 24 2>/dev/null || echo '<一段随机长串>')"
  info "⚠ 未在 $CONFIG 找到 site.tls_cron_token。请在 config.yaml 的 site 段补:"
  info "      tls_cron_token: \"$GEN\""
  info "      nginx_reconcile_enabled: true"
  info "  然后重启 geo-server,再重跑本脚本(或直接等 cron 生效)。"
else
  info "config.yaml 已配 tls_cron_token,跑一次试签(限时 180s;无待签域名属正常,剩余由 cron 续跑)..."
  run_to 180 "$CRON_SCRIPT" || info "试运行未完成/返回非 0(无待签域名 / 后端未就绪 / 试签超时都正常,crontab 会每 10 分钟续跑,详见 $LOG)。"
fi

info "完成 ✅  之后每 10 分钟自动为已接入客户域名签发/续期证书。日志:$LOG"
