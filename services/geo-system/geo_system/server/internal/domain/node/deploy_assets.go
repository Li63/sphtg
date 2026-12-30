package node

// 独立节点「客户自有域名 HTTPS」随包资产:nginx 站点模板 + acme 自动签脚本 + 接入文档。
//
// 这些文件会被打进节点发布包的 deploy/ 目录,供代理在自己服务器上一次性配置,
// 让其旗下企业客户能用「客户自己的域名」做 AI 官网并自动签 HTTPS。
//
// 内容针对【节点形态】做了适配,勿与仓库根 deploy/ 的中心版混用:
//   - 后端端口 8300(中心 8200);
//   - 去掉宝塔专属 include / 路径,改用 geo-node 目录;
//   - 脚本默认从发布包根 config.yaml 读配置(中心版在 configs/config.yaml)。
// 机制本身与中心完全一致(同一份 geo-server reconciler + autocert 口径),
// 详见仓库 docs/custom-domain-tls.md。

import "github.com/yuanxujie/geo-system/internal/infra/nginx"

// 节点版「客户自有域名」默认路径(geo-node 目录)。安装向导(domain/install)在 node 形态下
// 复用这几个值,保证「发布包随带的 nginx 模板」与「安装时实际写入 config 的路径」永远一致。
const (
	NodeCustomCertsDir    = "/www/wwwroot/geo-node/certs"
	NodeCustomDomainsConf = "/www/wwwroot/geo-node/geo-customer-domains.conf"
	NodeACMEWebroot       = "/www/wwwroot/geo-node/acme"
	NodeBackendAddr       = "127.0.0.1:8300" // 节点默认后端;安装期会按实际端口覆盖渲染
)

// deployAsset 一个随包文件:目标相对路径(用 / 分隔)、内容、是否可执行。
type deployAsset struct {
	path string
	body string
	exec bool
}

// nodeDeployAssets 返回打进节点包 deploy/ 的全部文件(nginx 站点 + server_name 占位 + 脚本 + 文档)。
// nginx 站点用统一渲染器(internal/infra/nginx)按节点默认值生成,与安装向导生成口径一致。
func nodeDeployAssets() []deployAsset {
	site := nginx.RenderCustomerDomainsSite(nginx.SiteParams{
		BackendAddr: NodeBackendAddr,
		CertDir:     NodeCustomCertsDir,
		DomainsConf: NodeCustomDomainsConf,
		AcmeWebroot: NodeACMEWebroot,
		Var:         "node",
	})
	return []deployAsset{
		{path: "deploy/nginx/geo-node-customer-domains.conf", body: site},
		{path: "deploy/nginx/geo-customer-domains.conf", body: nginx.DomainsListPlaceholder()},
		{path: "deploy/scripts/geo-cert-setup.sh", body: nodeCertSetupSh, exec: true},
		{path: "deploy/scripts/geo-cert-cron.sh", body: nodeCertCronSh, exec: true},
		{path: "deploy/README-custom-domain.md", body: nodeCustomDomainGuide},
	}
}

// nodeCertSetupSh 节点版一键装置脚本(默认值适配节点:config 在包根 config.yaml)。
const nodeCertSetupSh = `#!/usr/bin/env bash
# =============================================================================
# 元序界 GEO · 独立节点 自有域名 HTTPS 一键装置脚本(全部幂等,可重复运行)。
# 与中心版同逻辑,仅默认值适配节点(config 在发布包根 config.yaml)。
#
# 干的事:装 jq/curl -> 装 acme.sh -> CA=Let's Encrypt + 注册账户
#         -> 写 crontab(每 10 分钟跑同目录 geo-cert-cron.sh)-> 体检试签。
#
# 用法:  sudo ./geo-cert-setup.sh <ACME 注册邮箱>
#   例:  sudo ./geo-cert-setup.sh ops@example.com
#
# 前置:config.yaml 的 site 段已配 tls_cron_token(随机长串)+ nginx_reconcile_enabled: true,
#       且已重启节点。脚本会自动从 config.yaml 读 token,无需手填。
# =============================================================================
set -euo pipefail

EMAIL="${1:-}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CRON_SCRIPT="$SCRIPT_DIR/geo-cert-cron.sh"
# 节点 config.yaml 在发布包根:<release>/deploy/scripts/ -> ../../config.yaml;GEO_CONFIG 可覆盖。
CONFIG="${GEO_CONFIG:-$SCRIPT_DIR/../../config.yaml}"

info() { echo "[geo-cert-setup] $*"; }
die()  { echo "[geo-cert-setup] 错误: $*" >&2; exit 1; }
# run_to <秒> <命令...>:有 timeout 则限时跑(防单个外网步骤挂死耗光总预算),否则直接跑。
run_to() { local t="$1"; shift; if command -v timeout >/dev/null 2>&1; then timeout "$t" "$@"; else "$@"; fi; }

[ -n "$EMAIL" ]        || die "用法: $0 <ACME 注册邮箱>   例: $0 ops@example.com"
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
# git 用于国内回落(gitee 镜像 clone 安装 acme.sh);拉不到也不致命。
for dep in curl jq git; do
  command -v "$dep" >/dev/null 2>&1 || { info "安装依赖 $dep ..."; install_pkg "$dep" || true; }
done

# ── 2. 安装 acme.sh(官方源限时 → 失败自动回落 gitee 镜像,解决国内拉 GitHub 超时)──────────
ACME="$HOME/.acme.sh/acme.sh"
install_acme() {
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
[ -x "$ACME" ] || die "acme.sh 安装失败(官方源与 gitee 镜像均不可达)。请检查网络后重试,或手动:git clone https://gitee.com/neilpang/acme.sh.git && cd acme.sh && ./acme.sh --install -m $EMAIL"

# ── 3. 注册 ACME 账户:Let's Encrypt 主 + ZeroSSL 兜底(国内偶发抽风时另一家顶上)──────────
info "注册 ACME 账户(Let's Encrypt 主、ZeroSSL 兜底;每家限时 90s,挂死即换下一家)..."
DEFAULT_CA=""
# 单步 timeout 是关键:LE 在国内偶尔连不上会无限挂死,不限时会耗光总预算、轮不到 ZeroSSL。
if run_to 90 "$ACME" --register-account -m "$EMAIL" --server letsencrypt >/dev/null 2>&1; then
  DEFAULT_CA="letsencrypt"
else
  info "Let's Encrypt 账户注册超时/失败,改试 ZeroSSL ..."
fi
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
# 路径/端口(节点 webroot=geo-node/acme、后端 8300 非默认时尤为关键)。cron 环境极简,故用 env 内联。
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
  info "  然后重启节点,再重跑本脚本(或直接等 cron 生效)。"
else
  info "config.yaml 已配 tls_cron_token,跑一次试签(限时 180s;无待签域名属正常,剩余由 cron 续跑)..."
  run_to 180 "$CRON_SCRIPT" || info "试运行未完成/返回非 0(无待签域名 / 后端未就绪 / 试签超时都正常,crontab 会每 10 分钟续跑,详见 $LOG)。"
fi

info "完成 ✅  之后每 10 分钟自动为已接入客户域名签发/续期证书。日志:$LOG"
`

// nodeCertCronSh 节点版自动签 cron(默认值适配节点:后端 8300、config 在包根、geo-node 目录)。
const nodeCertCronSh = `#!/usr/bin/env bash
# =============================================================================
# 元序界 GEO · 独立节点 自有域名证书自动签 reconciler(cron 运行)
# 与中心版同逻辑,仅默认值适配节点:后端 8300、config 在发布包根 config.yaml、geo-node 目录。
#
# 作用:从节点后端拉「应持有证书的自有域名」清单,对还没证书的用 acme.sh 签发,
#       安装到 nginx 变量证书读取目录。带 .manual 标记(手动上传)的域名一律跳过。
# 配套:
#   - 后端 /api/v1/public/tls-pending?token=<TOKEN>(令牌=config.yaml: site.tls_cron_token)
#   - nginx 变量证书读 CERT_DIR/<域名>/{fullchain.pem,privkey.pem}(见 geo-node-customer-domains.conf)
#   - acme.sh 用 webroot 走 HTTP-01,挑战目录 = nginx /.well-known/ 的 root(GEO_WEBROOT)
# 证书写入后【无需 reload】(变量证书下次握手即读新文件)。
#
# 部署:用同目录 geo-cert-setup.sh 一键装好(acme.sh + 账户 + 依赖 + crontab),无需手改本文件。
# =============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# 节点 config.yaml 在发布包根:<release>/deploy/scripts/ -> ../../config.yaml;GEO_CONFIG 可覆盖。
CONFIG="${GEO_CONFIG:-$SCRIPT_DIR/../../config.yaml}"

# read_yaml KEY:从 config.yaml 取全局唯一标量键的值(去行内注释/首尾空白/引号);文件或键缺失返回空。
read_yaml() {
  [ -f "$CONFIG" ] || return 0
  grep -E "^[[:space:]]*$1[[:space:]]*:" "$CONFIG" 2>/dev/null | head -n1 \
    | sed -E "s/^[[:space:]]*$1[[:space:]]*:[[:space:]]*//; s/[[:space:]]+#.*\$//; s/[[:space:]]+\$//; s/^\"//; s/\"\$//; s/^'//; s/'\$//"
}

# ───── 配置(优先级:环境变量 > config.yaml > 默认值)──────────────────────────
API_BASE="${GEO_API_BASE:-http://127.0.0.1:8300}"                   # 节点后端默认 8300(改过端口用 GEO_API_BASE 覆盖)
TOKEN="${GEO_TLS_CRON_TOKEN:-$(read_yaml tls_cron_token)}"          # = config.yaml 的 site.tls_cron_token
CERT_DIR="${GEO_CERT_DIR:-$(read_yaml custom_certs_dir)}"           # = site.custom_certs_dir;与 nginx 变量证书路径一致
CERT_DIR="${CERT_DIR:-/www/wwwroot/geo-node/certs}"
WEBROOT="${GEO_WEBROOT:-/www/wwwroot/geo-node/acme}"                # nginx /.well-known/ 的 root(须与之一致)
ACME="${ACME:-$HOME/.acme.sh/acme.sh}"                             # acme.sh 路径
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
  # 域名白名单:完整 FQDN(至少一个点、各 label 合法),与后端 isValidDomain 同口径;防目录穿越与异常值。
  if ! printf '%s' "$d" | grep -Eiq '^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'; then
    echo "[$(ts)] 跳过非法域名: $d"; continue
  fi
  dir="${CERT_DIR}/${d}"
  if [ -f "${dir}/.manual" ]; then
    echo "[$(ts)] 跳过(用户手动证书): $d"; continue
  fi
  if [ -f "${dir}/fullchain.pem" ]; then
    # 已自动签:由本脚本自身负责续期(--renew 幂等,未到期 skip)。
    "$ACME" --renew -d "$d" --ecc >/dev/null 2>&1 || true
    # acme 续期会把私钥重置回 0600;变量证书由 nginx worker(www)握手现读,须放 0644 否则握手 internal error。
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
    echo "[$(ts)] 失败: $d(两家 CA 均未签出;检查该域名 CNAME 是否已指向本节点、80 端口公网可达)"
  fi
done
`

// nodeCustomDomainGuide 节点版「客户自有域名接入」面向运维的说明文档。
// 注:markdown 代码块用 4 空格缩进而非三反引号,以便用 Go 反引号原始字符串承载。
const nodeCustomDomainGuide = `# 独立节点 · 让企业客户用「自己的域名」做 AI 官网(HTTPS 接入)

本节点旗下的企业客户,可以把自己的域名(如 www.kehu.com)绑定到它在本节点上建的 AI 官网,
并自动签发 HTTPS 证书对外访问。整套机制完全在【本节点本地】闭环,不依赖中心。

适用前提:
- 本节点有独立公网 IP,且 80 / 443 端口公网可达(自动签证书走 HTTP-01,必须能从公网访问 80)。
- 你(节点超管)能管理一个「CNAME 靶点」域名的 DNS 解析(见第 1 步)。
- 节点前面用 nginx 终止 TLS、反代到节点后端(默认 127.0.0.1:8300)。

---

## 一、一次性准备(节点超管做一次)

> ✅ 安装向导已自动完成大部分:写好 config.yaml 的 site 段(证书/清单路径、sudo 前缀、对账开关
> nginx_reconcile_enabled)、生成路径一致的 nginx 站点文件、建好证书/ACME 目录与 server_name 清单占位。
> **若向导以 root 运行且本机有标准 nginx(/etc/nginx/conf.d),还会自动把站点接入 nginx 并 nginx -t && reload
> —— 此时第 3 步可跳过、root 运行下也无需第 4 步 sudoers。** 下面是其余需你手动接的(DNS/外部证书,
> 以及非 root / 非标准 nginx 时的兜底)。

### 1. 配置 CNAME 靶点(DNS + 系统设置)
拿一个你自己的域名做「靶点」,例如 cname.daili.com,解析一条 A 记录指向本节点公网 IP:

    cname.daili.com.   A   <本节点公网IP>

登录本节点 /admin(节点超管),进入「系统设置 → 通用」,把 storefront_cname_target 填成 cname.daili.com。
(这是客户自有域名 DNS 校验时精确比对的目标,必须和你告诉客户的 CNAME 目标完全一致。)

### 2. 核对 config.yaml(向导已自动写好)
向导已据环境把 site 段写成就地可用值(下面是写入示例);如需自定义路径/端口可改后重启节点:

    site:
      url: "https://你的节点域名"
      nginx_reconcile_enabled: true
      custom_certs_dir:    "/www/wwwroot/geo-node/certs"
      custom_domains_conf: "/www/wwwroot/geo-node/geo-customer-domains.conf"
      tls_cron_token: "<向导随机生成>"
      nginx_test_cmd:   "sudo nginx -t"        # 非 root 运行时向导自动加 sudo
      nginx_reload_cmd: "sudo nginx -s reload"

### 3. 接入 nginx(root 安装时向导已自动完成,可跳过)
向导以 root 运行且检测到标准 conf.d 时,已把站点写进 /etc/nginx/conf.d/geo-customer-domains.conf 并
nginx -t && reload(安装结果里会有「客户域名 nginx 侧已就绪」字样),本步跳过即可。
否则(非 root / 宝塔等非标准 include 结构):把向导生成的 deploy/nginx/geo-node-customer-domains.conf
加入你的 nginx(作为一个【新增独立站点】,与节点主域名 vhost 并存),然后 nginx -t && reload。要点:
- 共享 IP 时该站点【不要】加 default_server。
- 若向导因权限没建成目录,手动补:
      mkdir -p /www/wwwroot/geo-node/certs /www/wwwroot/geo-node/acme
      chown -R www:www /www/wwwroot/geo-node/certs
- 准备一张兜底证书放 certs/_fallback/(可用你节点主域名证书),给无 SNI 的老客户端兜底。
- 若改过节点端口/路径,重跑向导或手改站点文件与 config.yaml 保持一致。

### 4. nginx reload 权限(以 root 运行 geo-server 则跳过)
仅当你让 geo-server 以非 root(如 www)运行才需要——给它配 sudo NOPASSWD 跑 nginx -t/reload
(向导已据此把 config 的命令写成 sudo 前缀):

    # /etc/sudoers.d/geo-node-nginx   (chmod 440)
    www ALL=(root) NOPASSWD: /usr/sbin/nginx -t, /usr/sbin/nginx -s reload

root 运行 geo-server 则无需本步(reconciler 直接以 root 跑 nginx reload)。

### 5. 装自动签证书(acme.sh + cron)
一键装好(装 acme.sh + 注册账户 + 每 10 分钟续期 cron):

    sudo deploy/scripts/geo-cert-setup.sh ops@你的邮箱.com

脚本会自动从 config.yaml 读 tls_cron_token,无需手填。

---

## 二、之后:每个企业客户怎么绑定自己的域名

客户视角(在节点 portal,体验与中心一致):
1. 客户在自己的 DNS 加一条 CNAME,把要用的域名指向你的靶点:

       www.kehu.com.   CNAME   cname.daili.com.

   (根域不能 CNAME,用子域;如要 kehu.com 裸域,需用 DNS 商的 ALIAS / CNAME-flatten。)
2. 客户在官网编辑页填「自有域名 www.kehu.com」+ ICP 备案号,点「校验域名」。
   后端做 LookupCNAME 比对靶点,通过则记录校验时间。
3. 客户「发布」官网(状态 = 已发布)。

发布后,节点自动完成(无需你介入):
- reconciler 把 www.kehu.com 写进 server_name 清单 → nginx reload(秒级生效);
- cron 在 10 分钟内用 acme.sh 给 www.kehu.com 签发证书 → 落 certs/www.kehu.com/;
- 之后访客 https://www.kehu.com 即由本节点直接提供该客户的 AI 官网。

> 「可签发 / 可服务」口径:企业官网 = 已发布且填了 ICP 备案号。证书没签好前该域名 HTTPS 会
> 暂时报错,签好即恢复(预期行为)。

---

## 三、排查

- 客户域名 HTTPS 报错:多半证书还没签好。看 cron 日志(/www/wwwlogs/geo-cert-cron.log 或
  /var/log/geo-cert-cron.log);确认客户 CNAME 已生效、本节点 80 端口公网可达。
- 域名没被 nginx 接管(访客看到节点主站):确认 nginx_reconcile_enabled=true、sudoers 配好;
  可调 GET /api/v1/admin/custom-domains 看已接管域名,或 POST /api/v1/admin/custom-domains/reconcile 强制对账。
- cron 拉不到清单:确认 config.yaml 的 site.tls_cron_token 已配、节点后端(8300)本机可达。
- 改了节点端口:同步改 nginx proxy_pass 与 cron 的 GEO_API_BASE。

更详细的机制说明见仓库 docs/custom-domain-tls.md(中心版,原理一致,差别仅在端口与路径)。
`
