package node

// 发布包内随附的模板文件(节点 config / 启动脚本 / 说明)。

// nodeConfigTemplate 节点 config.yaml 模板。节点运维填好 DB/Redis/密钥与中心 API + license 后启动。
const nodeConfigTemplate = `# 元序界 GEO · 独立节点配置
# 复制本文件为 config.yaml 并按需填写。标 *必填* 的项务必修改。

server:
  addr: ":8300"                   # 独立节点默认端口 8300(与中心 8200 区分,避免同机冲突);如需改填其它端口
  mode: "release"

database:                       # *必填* 节点自己的 MySQL(内容数据本地)
  driver: "mysql"
  # multiStatements=true 必须保留:启动期 AutoMigrate 跑迁移时,单个 .up.sql 内含多条语句
  # (含动态 SQL PREPARE/EXECUTE),缺它会让多语句迁移直接报语法错、节点起不来。
  dsn: "geo:PASSWORD@tcp(127.0.0.1:3306)/geo_node?charset=utf8mb4&collation=utf8mb4_unicode_ci&parseTime=true&loc=Local&multiStatements=true"

redis:
  addr: "127.0.0.1:6379"
  db: 0

jwt:
  secret: "CHANGE_ME_RANDOM_32+_CHARS"   # *必填* 随机长字符串
  issuer: "geo-node"

crypto:
  master_key: "CHANGE_ME_64_HEX_CHARS"   # *必填* 32 字节的 hex(64 字符)

storage:
  root: "./storage"

site:
  url: "https://你的节点域名"             # *必填* 节点对外访问地址
  # ── 客户自有域名 HTTPS ────────────────────────────────────────────────────
  # 安装向导会按环境自动写好下面这些(证书/清单路径、sudo 前缀、对账开关、随机令牌),
  # 一般无需手动配置;此处仅供参考与手动覆盖。完整接入步骤见 deploy/README-custom-domain.md:
  # nginx_reconcile_enabled: true                                          # 开启「客户域名 server_name 清单」自动维护 + nginx reload
  # custom_certs_dir:    "/www/wwwroot/geo-node/certs"                     # 自有域名证书目录(须与 nginx 变量证书读取路径一致)
  # custom_domains_conf: "/www/wwwroot/geo-node/geo-customer-domains.conf" # server_name 清单文件(被 nginx 站点 include)
  # tls_cron_token: "CHANGE_ME_RANDOM_LONG"                                # 自动签 cron 拉取待签清单的令牌(随机长串;留空=关闭)
  # nginx_test_cmd:   "sudo nginx -t"                                      # geo-server 以 www 运行时建议配 sudo NOPASSWD
  # nginx_reload_cmd: "sudo nginx -s reload"

node:
  mode: "node"                            # 独立节点模式
  license_key: "CHANGE_ME_LICENSE_KEY"    # *必填* 中心签发的授权密钥
  # 注:中心对接地址已由超管在打包时固化进程序,无需也不能在此配置。
`

// nodeStartSh Linux/macOS 启动脚本(后台运行 + PID + 日志,与中心包一致)。
const nodeStartSh = `#!/usr/bin/env bash
cd "$(dirname "$0")"
chmod +x ./geo-server ./geoctl 2>/dev/null || true

if [ ! -f config.yaml ]; then
  echo "缺少 config.yaml,请先复制 config.example.yaml 为 config.yaml 并填写。"
  exit 1
fi

if [ -f geo-server.pid ] && kill -0 "$(cat geo-server.pid)" 2>/dev/null; then
  echo "geo-server 已在运行 (PID: $(cat geo-server.pid))"
  exit 1
fi

echo "启动 geo-server (元序界 GEO · 独立节点) ..."
echo "  本地: http://127.0.0.1:8300/   (首次访问 /admin/ 走安装向导)"
nohup ./geo-server -config config.yaml > geo-server.log 2>&1 &
echo $! > geo-server.pid
sleep 1
if kill -0 "$(cat geo-server.pid)" 2>/dev/null; then
  echo "已启动 (PID: $(cat geo-server.pid)),日志: geo-server.log"
else
  echo "启动失败,查看 geo-server.log:"
  tail -n 30 geo-server.log
  exit 1
fi
`

// nodeStopSh Linux/macOS 停止脚本(优雅停机,留 30s 窗口收尾在途任务,与中心 ShutdownTimeout 对齐)。
const nodeStopSh = `#!/usr/bin/env bash
cd "$(dirname "$0")"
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
    echo "已停止 (PID: $PID)"
  else
    echo "进程未运行"
  fi
  rm -f geo-server.pid
else
  echo "未找到 PID 文件"
fi
`

// nodeRestartSh Linux/macOS 重启脚本。
const nodeRestartSh = `#!/usr/bin/env bash
cd "$(dirname "$0")"
./stop.sh
sleep 1
./start.sh
`

// nodeStartPs1 Windows 启动脚本。
const nodeStartPs1 = `Set-Location -Path $PSScriptRoot
if (-not (Test-Path config.yaml)) {
  Write-Host "缺少 config.yaml,请先复制 config.example.yaml 为 config.yaml 并填写。"
  exit 1
}
& .\geo-server.exe -config config.yaml
`

// nodeReadme 部署说明(fmt: version, target)。
const nodeReadme = `元序界 GEO · 独立节点发布包
版本: %s
目标平台: %s

目录:
  geo-server            主服务(已内嵌 超管/企业/代理 三端 SPA);节点形态已编译进二进制
  geoctl                运维 CLI(geoctl version;后续支持迁移 / 重置密码)
  config.example.yaml   配置参考;复制为 config.yaml 填好后启动
  start.sh stop.sh restart.sh   Linux 启停(后台运行 + PID + 日志)
  start.ps1             Windows 启动
  deploy/               客户自有域名 HTTPS 随包模板(nginx 站点 + acme 脚本 + README-custom-domain.md)
  storage/              运行时数据(日志 / 上传 / 向量等;按需自动创建)

部署步骤:
1. 解压本包到节点服务器目录。
2. 复制 config.example.yaml 为 config.yaml,填写数据库/Redis/密钥,以及:
   - node.license_key  中心签发给你的授权密钥(中心对接地址已编译进二进制,无需也不能在此配置)
3. 准备好 MySQL 数据库(节点内容数据本地存储,首启自动建表)。
4. 启停(Linux):  bash start.sh  /  bash stop.sh  /  bash restart.sh
   Windows:        powershell -ExecutionPolicy Bypass -File start.ps1
   日志: geo-server.log;健康检查: curl http://127.0.0.1:8300/api/v1/health
5. 首次访问节点域名进入安装/登录(向导会自动写好配置,root 运行还会尽量配好自有域名 nginx,见下)。

节点主域名 Nginx 反代(HTTPS 由 Nginx 承担,反代到本机 8300):
  location / {
      proxy_pass http://127.0.0.1:8300;
      proxy_http_version 1.1;
      proxy_set_header Host $host;
      proxy_set_header X-Real-IP $remote_addr;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
      proxy_set_header X-Forwarded-Proto $scheme;
      proxy_buffering off;        # SSE 流式 LLM 需要
      proxy_read_timeout 300s;
  }

自有域名(让企业客户用「自己的域名」做 AI 官网):
- 安装向导(尤其以 root 运行时)会自动写好 config + 生成 nginx 站点并尽量自动接管;详见 deploy/README-custom-domain.md。
- 随包已附 deploy/nginx 站点模板 + deploy/scripts 自动签脚本(纯节点本地,不依赖中心)。

运维常用:
  ./geoctl version                         查看版本
  bash stop.sh && bash start.sh            重启(或 bash restart.sh)
  tail -n 100 geo-server.log               看日志排查启动失败

说明:
- 资金/算力/媒体/分账以中心为唯一权威,节点按用量回中心计量扣费。
- 文章、知识库、官网、上传的媒体文件等内容数据存于本节点本地。
- 更新:节点后台「系统更新」可一键从中心拉取最新可分发版本并自动替换重启(保留 storage 与 config)。
- 请妥善保管 license_key 与 crypto.master_key,丢失 master_key 将无法解密已存的敏感字段。
`

// nodeUpdateApplySh Linux/macOS 一键更新的「分离式」应用脚本(由 geo-server 下载校验解压后,
// 以独立会话 setsid 拉起,脱离 geo-server 进程组,故能在停掉 geo-server 后继续完成替换+重启)。
//
// 位置参数(由 UpdateService 传入,避免在脚本里硬编码路径):
//
//	$1 DEPLOY_DIR    安装目录(geo-server 所在目录)
//	$2 STAGING       已解压的新版本目录
//	$3 BACKUP        旧版本二进制备份目录
//	$4 EXPECT_VER    期望版本号(仅用于日志与结果回显;脚本只做健康探活,不实际比对 geoctl version)
//	$5 HEALTH_URL    健康检查 URL(如 http://127.0.0.1:8300/api/v1/health)
//	$6 BIN           主二进制文件名(geo-server)
//	$7 CTL           运维 CLI 文件名(geoctl)
//	$8 RESULT_FILE   更新结果 json 落盘路径(新进程启动后读取以回显结果)
//
// 安全策略:替换前已备份;启动后健康检查失败则回滚旧二进制并重启,绝不让节点停在坏版本。
const nodeUpdateApplySh = `#!/usr/bin/env bash
set -uo pipefail
DEPLOY_DIR="$1"; STAGING="$2"; BACKUP="$3"; EXPECT_VER="$4"; HEALTH_URL="$5"; BIN="$6"; CTL="$7"; RESULT="$8"
ESCAPED="${9:-}"   # 第9位参数:cgroup 逃逸后再入本脚本时由 systemd-run 置为 "escaped"(见步骤0)
LOG="$DEPLOY_DIR/update.log"
log(){ echo "[$(date '+%F %T')] $*" >> "$LOG" 2>&1; }
result(){ printf '{"phase":"%s","target_version":"%s","message":"%s","finished_at":"%s"}\n' "$1" "$EXPECT_VER" "$2" "$(date '+%F %T')" > "$RESULT"; }

cd "$DEPLOY_DIR" 2>/dev/null || { log "cd $DEPLOY_DIR 失败"; result failed "切换安装目录失败"; exit 1; }

# ── 步骤 0:systemd cgroup 逃逸(仅运维自建 systemd unit 托管时触发;宝塔默认不是 systemd)──────────
# 若 geo-server 跑在自建 systemd 服务里,稍后 systemctl restart 时 KillMode=control-group 默认会把同
# cgroup 的【本 updater】一并 SIGTERM/SIGKILL(setsid 只换会话不换 cgroup,逃不掉)→ 替换/健康检查半途夭折,
# 服务停了起不来。故先把 updater 重新拉进一个独立 transient scope(sibling cgroup),不受目标服务重启波及。
# 逃逸后 /proc/self/cgroup 会变成该 scope,所以把服务 unit 名经 env 传给再入副本。
ESC_MARK="$DEPLOY_DIR/.update/.escaped-running"
if [ -z "$ESCAPED" ] && [ -d /run/systemd/system ] && command -v systemd-run >/dev/null 2>&1; then
  SVC_UNIT=$(grep -oE '[^/]+[.]service' /proc/self/cgroup 2>/dev/null | tail -n1)
  if [ -n "$SVC_UNIT" ]; then
    log "检测到 systemd cgroup(unit=$SVC_UNIT),逃逸到独立 scope 以免 systemctl restart 误杀本 updater"
    export GEO_SVC_UNIT="$SVC_UNIT"
    rm -f "$ESC_MARK" 2>/dev/null || true
    systemd-run --quiet --collect --scope --unit="geo-update-$$" -- \
      bash "$0" "$DEPLOY_DIR" "$STAGING" "$BACKUP" "$EXPECT_VER" "$HEALTH_URL" "$BIN" "$CTL" "$RESULT" escaped >> "$LOG" 2>&1
    rc=$?
    # 逃逸副本一启动就落标记;rc==0(--scope 同步执行,返回的是内层退出码)或标记存在,都证明内层确已在 scope 内
    # 跑完整个更新 → 以其退出码收场,绝不在本进程重复跑一遍(双跑会把 backup 覆盖成新二进制)。
    # 仅当 rc!=0 且无标记(= scope 压根没起来,如非 root)时才落到下面的非托管直启路径。
    if [ -f "$ESC_MARK" ] || [ "$rc" -eq 0 ]; then rm -f "$ESC_MARK" 2>/dev/null || true; exit $rc; fi
    log "逃逸 scope 未能启动(rc=$rc,多半非 root / systemd-run 不可用),退化为非托管直启路径"
  fi
fi
[ "$ESCAPED" = "escaped" ] && { mkdir -p "$DEPLOY_DIR/.update" 2>/dev/null || true; : > "$ESC_MARK" 2>/dev/null || true; }

sleep 2  # 让触发更新的 HTTP 响应先回灌前端

# stale_pids 列出仍在运行【旧二进制】的进程:二进制被 mv 原子替换后,旧进程持有的是已 unlink 的
# inode,/proc/<pid>/exe 显示为 "<路径> (deleted)" —— 据此能精确识别旧实例,且天然不会误伤
# 守护进程已拉起的新实例(新实例 exe 指向干净路径)。
# 为什么需要它:stop.sh 只认 start.sh 写的 geo-server.pid;宝塔「Go项目管理」/supervisord 等
# 面板拉起的进程没有这个 PID 文件,stop.sh 对其无效 → 旧进程一直活着,健康检查打在旧进程上
# 误报更新成功,实际仍是旧版本(须人工重启才生效)。
stale_pids(){
  [ -d /proc ] || return 0   # 无 /proc(macOS)时退化为仅靠 stop.sh
  local p exe
  for p in /proc/[0-9]*; do
    exe=$(readlink "$p/exe" 2>/dev/null) || continue
    [ "$exe" = "$DEPLOY_DIR/$BIN (deleted)" ] && echo "${p#/proc/}"
  done
  return 0
}

# restart_service 优先委托既有守护(supervisord / systemd)干净停旧+起新二进制;
# 无守护或无权限时返回 1,交由调用方 selfStart(stop.sh + start.sh)自启 —— 绝不在守护与 start.sh 间双启抢端口。
# 命门:宝塔默认【没有】进程守护(keep-alive 是单独 Supervisor 插件且默认关),且 geo-server 收到 SIGTERM
# 走优雅退出(exit 0),systemd Restart=on-failure / supervisord autorestart=unexpected 都【不会】自动拉起 →
# 旧版「停掉等守护拉起」的假设在宝塔默认形态不成立,这里改成显式 supervisorctl/systemctl restart。
restart_service(){
  # (a) supervisord —— 宝塔「进程守护 / Supervisor」插件等。supervisord 给被托管子进程注入
  #     SUPERVISOR_ENABLED / SUPERVISOR_GROUP_NAME / SUPERVISOR_PROCESS_NAME,经 geo-server→updater 继承可达;
  #     用 supervisorctl 走 supervisord socket 显式重启(不依赖 autorestart 模式,也不会双启)。
  if [ "${SUPERVISOR_ENABLED:-0}" = "1" ] && command -v supervisorctl >/dev/null 2>&1; then
    local target="${SUPERVISOR_GROUP_NAME:-}:${SUPERVISOR_PROCESS_NAME:-}"
    [ "$target" = ":" ] && target=""
    if [ -n "$target" ] && supervisorctl restart "$target" >> "$LOG" 2>&1; then
      log "已经 supervisord 重启:$target"; return 0
    fi
    # 命门:绝不回落「supervisorctl restart all」——那会把整机被 supervisord 托管的所有 app 一起重启(炸范围,
    # 可能误重启同机其它业务甚至 supervisord 自身)。取不到具体目标(env 未继承)或定向重启失败,一律 return 1,
    # 交给 selfStart(stop.sh + start.sh,只动 geo-server 自己)兜底降级。
    log "supervisorctl 定向重启不可用/失败(target=${target:-空}),退化为 selfStart"
  fi
  # (b) systemd —— 仅当已成功逃逸到独立 scope(ESCAPED=escaped)且该 .service 的 ExecStart 确指向本二进制时才重启,
  #     既避免 systemctl restart 自杀,也避免把 geo-server 寄居的父面板单元(如 bt.service)误当自己重启。
  if [ "$ESCAPED" = "escaped" ] && [ -n "${GEO_SVC_UNIT:-}" ] && command -v systemctl >/dev/null 2>&1; then
    local execstart
    execstart=$(systemctl show "$GEO_SVC_UNIT" -p ExecStart --value 2>/dev/null)
    case "$execstart" in
      *"$DEPLOY_DIR/$BIN"*)
        if systemctl restart "$GEO_SVC_UNIT" >> "$LOG" 2>&1; then
          log "已经 systemd 重启:$GEO_SVC_UNIT"; return 0
        fi
        log "systemctl restart $GEO_SVC_UNIT 失败(多半非 root),退化" ;;
      *)
        log "systemd 单元 $GEO_SVC_UNIT 的 ExecStart 非本二进制(geo-server 寄居于父单元),不重启该单元" ;;
    esac
  fi
  return 1
}

# selfStart 无守护场景:停掉旧实例(PID 文件 + stale 兜底)后用 start.sh 自启。
selfStart(){
  bash stop.sh >> "$LOG" 2>&1 || true
  # stop.sh 自带 30s 优雅窗口;这里再兜底等 PID 退出
  local _ pids
  for _ in $(seq 1 30); do
    if [ -f geo-server.pid ] && kill -0 "$(cat geo-server.pid 2>/dev/null)" 2>/dev/null; then sleep 1; else break; fi
  done
  # 兜底:停掉没有 PID 文件、stop.sh 管不到的旧实例(宝塔/面板拉起的进程)。
  # 优雅 kill → 等 30s → 仍存活才 -9。
  pids=$(stale_pids)
  if [ -n "$pids" ]; then
    log "发现 PID 文件未覆盖的旧实例(宝塔/面板拉起): $pids,按二进制路径停止"
    kill $pids 2>/dev/null || true
    for _ in $(seq 1 30); do [ -z "$(stale_pids)" ] && break; sleep 1; done
    pids=$(stale_pids)
    if [ -n "$pids" ]; then log "优雅停止超时,强制结束旧实例: $pids"; kill -9 $pids 2>/dev/null || true; sleep 1; fi
  fi
  bash start.sh >> "$LOG" 2>&1 || true
}

log "==== 开始应用更新到 $EXPECT_VER ===="
# 关键:先「原子替换」二进制再停机重启。
#   - Linux 上替换正在运行的二进制必须用 rename(mv),进程仍持有旧 inode 不受影响;绝不能 cp 覆盖(会 ETXTBSY/损坏)。
#   - 先替换再停:守护(supervisord/systemd)停旧→起新拿到的就是新二进制;无守护则下方 start.sh 拉起。
log "替换二进制与随包脚本(保留 config.yaml 与 storage)..."
if ! cp -f "$STAGING/$BIN" "$DEPLOY_DIR/$BIN.new" || ! mv -f "$DEPLOY_DIR/$BIN.new" "$DEPLOY_DIR/$BIN"; then
  log "替换 $BIN 失败,放弃更新(旧版本仍在运行,未受影响)"
  rm -f "$DEPLOY_DIR/$BIN.new" 2>/dev/null || true
  result failed "替换二进制失败,旧版本未受影响"
  exit 1
fi
if [ -f "$STAGING/$CTL" ]; then
  cp -f "$STAGING/$CTL" "$DEPLOY_DIR/$CTL.new" 2>/dev/null && mv -f "$DEPLOY_DIR/$CTL.new" "$DEPLOY_DIR/$CTL" 2>/dev/null || true
fi
chmod +x "$DEPLOY_DIR/$BIN" "$DEPLOY_DIR/$CTL" 2>/dev/null || true
# 替换后核验新二进制可执行(防半成品/权限异常停了服却起不来):不可执行立即回滚,绝不停旧服务。
if [ ! -x "$DEPLOY_DIR/$BIN" ]; then
  log "新二进制不可执行,放弃更新并回滚(旧版本未受影响)"
  cp -f "$BACKUP/$BIN" "$DEPLOY_DIR/$BIN.new" 2>/dev/null && mv -f "$DEPLOY_DIR/$BIN.new" "$DEPLOY_DIR/$BIN" 2>/dev/null || true
  chmod +x "$DEPLOY_DIR/$BIN" 2>/dev/null || true
  result failed "新二进制不可执行,已保留旧版本"
  exit 1
fi
# 随包脚本/部署模板一并刷新(绝不动 config.yaml 与 storage)
for f in start.sh stop.sh restart.sh start.ps1 VERSION README.txt; do
  if [ -f "$STAGING/$f" ]; then cp -f "$STAGING/$f" "$DEPLOY_DIR/$f" 2>/dev/null || true; fi
done
if [ -d "$STAGING/deploy" ]; then cp -rf "$STAGING/deploy" "$DEPLOY_DIR/" 2>/dev/null || true; fi
chmod +x "$DEPLOY_DIR"/*.sh 2>/dev/null || true

log "重启服务以加载新二进制(优先委托守护进程,无守护则 start.sh 自启)..."
if restart_service; then
  log "已委托守护进程(supervisord/systemd)停旧+起新,等待新版本起来"
else
  log "未发现可用守护(宝塔默认无 keep-alive / 非 systemd 托管 / 无权限),自行停机并 start.sh 启动"
  selfStart
fi

# 完成判定不只看「服务活着」,还核验【运行中版本 == 目标版本】:
# 旧进程没停干净时健康检查照样通过,旧逻辑会把"没更新成功"误报为成功(线上已踩过)。
VERSION_URL="${HEALTH_URL%/health}/version"
log "健康检查 + 版本核验(最多 90s,期望 $EXPECT_VER)..."
OK=0; RUNNING_VER=""
for _ in $(seq 1 90); do
  body=$(curl -fsS -m 3 "$VERSION_URL" 2>/dev/null) || { sleep 1; continue; }
  RUNNING_VER=$(printf '%s' "$body" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')
  if [ "$RUNNING_VER" = "$EXPECT_VER" ]; then OK=1; break; fi
  sleep 1
done
if [ "$OK" != "1" ] && [ -n "$RUNNING_VER" ]; then
  # 服务健康但跑的仍是旧版本(旧实例没停掉,如权限不足杀不动面板进程):
  # 新二进制已就位,只差一次重启 —— 不回滚,落 manual 结果提示人工重启完成更新。
  log "服务仍在运行旧版本 $RUNNING_VER,新二进制已替换就位;请在宝塔/守护面板手动重启一次以完成更新"
  result manual "服务仍在运行旧版本 $RUNNING_VER,新版本 $EXPECT_VER 已就位,请手动重启服务完成更新"
  exit 0
fi
if [ "$OK" != "1" ]; then
  log "健康检查未通过,回滚到旧版本"
  # 同样先「原子替换」回旧二进制,再委托守护(失败则 start.sh)重启
  cp -f "$BACKUP/$BIN" "$DEPLOY_DIR/$BIN.new" 2>/dev/null && mv -f "$DEPLOY_DIR/$BIN.new" "$DEPLOY_DIR/$BIN" 2>/dev/null || true
  if [ -f "$BACKUP/$CTL" ]; then cp -f "$BACKUP/$CTL" "$DEPLOY_DIR/$CTL.new" 2>/dev/null && mv -f "$DEPLOY_DIR/$CTL.new" "$DEPLOY_DIR/$CTL" 2>/dev/null || true; fi
  chmod +x "$DEPLOY_DIR/$BIN" 2>/dev/null || true
  if ! restart_service; then selfStart; fi
  # 回滚后再核验旧版本是否真的恢复服务(回滚重启也可能失败),避免「已回滚」误导运维以为旧版在跑实际却 DOWN。
  RB_OK=0
  for _ in $(seq 1 20); do
    if curl -fsS -m 3 "$HEALTH_URL" >/dev/null 2>&1; then RB_OK=1; break; fi
    sleep 1
  done
  if [ "$RB_OK" = "1" ]; then
    result failed "新版本健康检查未通过,已回滚到旧版本(旧版本已恢复运行)"
  else
    log "回滚后旧版本仍未起来,需人工到宝塔/守护面板手动启动服务"
    result failed "新版本健康检查未通过,且回滚后服务未自动恢复,请到宝塔/守护面板手动重启服务"
  fi
  exit 1
fi

log "==== 更新成功: $EXPECT_VER ===="
result succeeded "更新成功"
# 清理:保留最近 3 个备份,删除 staging 与下载包
find "$DEPLOY_DIR/.update" -maxdepth 1 -type d -name 'backup-*' -printf '%T@ %p\n' 2>/dev/null | sort -rn | tail -n +4 | cut -d' ' -f2- | xargs -r rm -rf
rm -rf "$STAGING" "$DEPLOY_DIR/.update/download.zip" 2>/dev/null || true
exit 0
`

// nodeUpdateApplyPs1 Windows 一键更新的应用脚本(尽力而为)。
//
// Windows 下 geo-server.exe 多为前台运行,运行中无法被覆盖;故节点后台只完成「下载+校验+解压+备份」,
// 把本脚本写好放在 .update\ 下,提示管理员在停掉服务后手动执行(或由进程守护重启)。
// 位置参数同 Linux 版($1..$8)。
const nodeUpdateApplyPs1 = `param(
  [string]$DeployDir, [string]$Staging, [string]$Backup, [string]$ExpectVer,
  [string]$HealthUrl, [string]$Bin, [string]$Ctl, [string]$ResultFile
)
$ErrorActionPreference = "Continue"
$log = Join-Path $DeployDir "update.log"
$BinPath = Join-Path $DeployDir $Bin
function Log($m){ "[{0}] {1}" -f (Get-Date -Format "yyyy-MM-dd HH:mm:ss"), $m | Out-File -FilePath $log -Append -Encoding utf8 }
function Result($phase,$msg){ '{"phase":"' + $phase + '","target_version":"' + $ExpectVer + '","message":"' + $msg + '","finished_at":"' + (Get-Date -Format "yyyy-MM-dd HH:mm:ss") + '"}' | Out-File -FilePath $ResultFile -Encoding utf8 }
# 仅停【本目录】的实例:按完整可执行路径过滤,避免误杀同主机其它同名 geo-server 实例(评审 #4)。
function Stop-OurProcess { Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $BinPath } | Stop-Process -Force -ErrorAction SilentlyContinue }
Set-Location $DeployDir
Log "==== 应用更新到 $ExpectVer (Windows) ===="
Stop-OurProcess
Start-Sleep -Seconds 2
try {
  Copy-Item -Force (Join-Path $Staging $Bin) (Join-Path $DeployDir $Bin)
  if (Test-Path (Join-Path $Staging $Ctl)) { Copy-Item -Force (Join-Path $Staging $Ctl) (Join-Path $DeployDir $Ctl) }
} catch {
  Log "替换失败,回滚: $_"
  Copy-Item -Force (Join-Path $Backup $Bin) (Join-Path $DeployDir $Bin) -ErrorAction SilentlyContinue
  Result "failed" "替换二进制失败,已回滚"
  exit 1
}
Log "启动新版本..."
Start-Process -FilePath (Join-Path $DeployDir $Bin) -ArgumentList "-config","config.yaml" -WorkingDirectory $DeployDir -WindowStyle Hidden
$ok = $false
for ($i=0; $i -lt 90; $i++) {
  try { Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 $HealthUrl | Out-Null; $ok = $true; break } catch { Start-Sleep -Seconds 1 }
}
if (-not $ok) {
  Log "健康检查未通过,回滚"
  Stop-OurProcess
  Copy-Item -Force (Join-Path $Backup $Bin) (Join-Path $DeployDir $Bin) -ErrorAction SilentlyContinue
  Start-Process -FilePath (Join-Path $DeployDir $Bin) -ArgumentList "-config","config.yaml" -WorkingDirectory $DeployDir -WindowStyle Hidden
  Result "failed" "新版本健康检查未通过,已回滚"
  exit 1
}
Log "==== 更新成功: $ExpectVer ===="
Result "succeeded" "更新成功"
exit 0
`
