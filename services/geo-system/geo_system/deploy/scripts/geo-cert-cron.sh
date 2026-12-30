#!/usr/bin/env bash
# =============================================================================
# geo 自有域名证书自动签 reconciler(cron 运行)
#
# 作用:从后端拉取"应持有证书的自有域名"清单,对还没证书的域名用 acme.sh 签发,
#       并安装到 nginx 变量证书读取的目录。已上传手动证书(带 .manual 标记)的域名一律跳过。
# 配套:
#   - 后端 /api/v1/public/tls-pending?token=<TOKEN> 返回 {"domains":[...]}(令牌在 config.yaml: site.tls_cron_token)
#   - nginx 变量证书读取 CERT_DIR/<域名>/{fullchain.pem,privkey.pem}(见 geo-nginx-stock.conf)
#   - acme.sh 用 webroot 走 HTTP-01,挑战目录 = nginx /.well-known/ 指向的 WEBROOT
# 特性:证书写入后【无需 reload】(nginx 变量证书下次握手即读新文件)。
#
# 部署:用同目录的 geo-cert-setup.sh 一键装好(acme.sh + 账户 + 依赖 + crontab),无需手改本文件。
#   下面的值【自动从 config.yaml 读取】(也可用环境变量覆盖),换环境/换机器零改动。
#   依赖:acme.sh(已注册账户)、jq、curl —— 缺啥跑 geo-cert-setup.sh 即可。
# =============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# config.yaml 默认在发布包 configs/ 下:<release>/deploy/scripts/ → ../../configs/config.yaml;GEO_CONFIG 可覆盖。
CONFIG="${GEO_CONFIG:-$SCRIPT_DIR/../../configs/config.yaml}"

# read_yaml KEY:从 config.yaml 取全局唯一标量键的值(去行内注释/首尾空白/引号);文件或键缺失返回空。
read_yaml() {
  [ -f "$CONFIG" ] || return 0
  grep -E "^[[:space:]]*$1[[:space:]]*:" "$CONFIG" 2>/dev/null | head -n1 \
    | sed -E "s/^[[:space:]]*$1[[:space:]]*:[[:space:]]*//; s/[[:space:]]+#.*\$//; s/[[:space:]]+\$//; s/^\"//; s/\"\$//; s/^'//; s/'\$//"
}

# ───── 配置(优先级:环境变量 > config.yaml > 默认值)──────────────────────────
API_BASE="${GEO_API_BASE:-http://127.0.0.1:8200}"                    # geo 后端本机地址(节点模式 8300,用 GEO_API_BASE 覆盖)
TOKEN="${GEO_TLS_CRON_TOKEN:-$(read_yaml tls_cron_token)}"           # = config.yaml 的 site.tls_cron_token
CERT_DIR="${GEO_CERT_DIR:-$(read_yaml custom_certs_dir)}"            # = site.custom_certs_dir;与 nginx 变量证书路径一致
CERT_DIR="${CERT_DIR:-/www/wwwroot/geo/certs}"
WEBROOT="${GEO_WEBROOT:-/www/wwwroot/java_node_ssl}"                 # nginx /.well-known/ 的 root(HTTP-01 挑战目录)
ACME="${ACME:-$HOME/.acme.sh/acme.sh}"                               # acme.sh 路径
# ─────────────────────────────────────────────────────────────────────────────

command -v jq >/dev/null 2>&1   || { echo "[geo-cert-cron] 缺少 jq(跑 geo-cert-setup.sh 安装)"; exit 1; }
command -v curl >/dev/null 2>&1 || { echo "[geo-cert-cron] 缺少 curl"; exit 1; }
[ -x "$ACME" ] || { echo "[geo-cert-cron] 未找到 acme.sh: $ACME(跑 geo-cert-setup.sh 安装)"; exit 1; }
[ -n "$TOKEN" ] || { echo "[geo-cert-cron] 未取到 token(检查 $CONFIG 的 site.tls_cron_token,或设 GEO_TLS_CRON_TOKEN)"; exit 1; }

ts() { date '+%Y-%m-%d %H:%M:%S'; }

# 拉取待签域名清单
resp="$(curl -fsS "${API_BASE}/api/v1/public/tls-pending?token=${TOKEN}" || true)"
if [ -z "$resp" ]; then
  echo "[$(ts)] 拉取 tls-pending 失败(检查后端可达与 token)"; exit 1
fi
mapfile -t domains < <(printf '%s' "$resp" | jq -r '.domains[]?' 2>/dev/null || true)

for d in "${domains[@]}"; do
  # 域名白名单:完整 FQDN(至少一个点、各 label 合法、不含 .. / 前导点),与后端 isValidDomain 同口径。
  # 既防目录穿越,也挡 ../.foo/无点串等异常值触发无谓 acme.sh 调用。
  if ! printf '%s' "$d" | grep -Eiq '^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'; then
    echo "[$(ts)] 跳过非法域名: $d"; continue
  fi
  dir="${CERT_DIR}/${d}"
  if [ -f "${dir}/.manual" ]; then
    echo "[$(ts)] 跳过(用户手动证书): $d"; continue
  fi
  if [ -f "${dir}/fullchain.pem" ]; then
    # 已自动签:由本脚本自身负责续期,不依赖 acme.sh 自带 cron(避免其缺失导致 60 天后静默过期)。
    # --renew 幂等:未到续期阈值会 skip(返回非 0,用 || true 吞掉);到期则续签并按已记录的安装路径
    # 自动重装到本目录(变量证书下次握手即用,无需 reload)。
    "$ACME" --renew -d "$d" --ecc >/dev/null 2>&1 || true
    # acme 续期会把私钥重置回 0600;变量证书由 nginx worker(宝塔 www)握手现读,须放 0644 否则握手 internal error。
    chmod 0644 "${dir}/privkey.pem" "${dir}/fullchain.pem" 2>/dev/null || true
    continue
  fi
  echo "[$(ts)] 为 $d 签发证书…"
  mkdir -p "$dir"
  # CA 兜底:Let's Encrypt 主、ZeroSSL 备(国内偶发抽风时另一家顶上)。逐家试,先成功者落地。
  issued=0
  for ca in letsencrypt zerossl; do
    if "$ACME" --issue -d "$d" --webroot "$WEBROOT" --keylength ec-256 --server "$ca"; then
      issued=1; break
    fi
    echo "[$(ts)] $d 用 CA=$ca 签发失败,换下一家…"
  done
  if [ "$issued" = 1 ]; then
    "$ACME" --install-cert -d "$d" --ecc \
      --fullchain-file "${dir}/fullchain.pem" \
      --key-file       "${dir}/privkey.pem" \
      --reloadcmd "true"        # 变量证书无需 reload;下次握手即读新文件
    # acme 装私钥默认 0600(root 私有),变量证书由 nginx worker(www)现读,读不到会握手 internal error → 放 0644。
    chmod 0755 "$dir" 2>/dev/null || true
    chmod 0644 "${dir}/privkey.pem" "${dir}/fullchain.pem" 2>/dev/null || true
    echo "[$(ts)] 完成: $d"
  else
    echo "[$(ts)] 失败: $d(两家 CA 均未签出;检查该域名 CNAME 是否已指向平台、80 端口可达)"
  fi
done
