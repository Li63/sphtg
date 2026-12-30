# 自有域名 / 二级域名 与 HTTPS 证书（部署与运维）

本文档说明代理白标域名、企业 AI 官网自有域名的接入，以及 HTTPS 证书的三种来源（平台通配 / 自动签 / 手动上传）在 **宝塔(BT) + stock nginx** 下的完整配置与运维。

> 配套文件:
> - `deploy/nginx/geo-nginx-stock.conf` —— stock nginx 变量证书配置(**推荐**)
> - `deploy/nginx/geo-openresty.conf` —— OpenResty 按需自动签配置(备选)
> - `deploy/scripts/geo-cert-cron.sh` —— 自动签 / 续期 reconciler(cron)

---

## 1. 架构总览

- nginx 终止 TLS,反代到后端 `127.0.0.1:8200`(`proxy_set_header Host $host` 必须保留——后端按 Host 解析品牌、做登录入口归属隔离)。
- nginx **按 SNI 动态选证书**(`ssl_certificate` 用变量,nginx ≥ 1.15.9):
  - `yxjai.cn` / `*.yxjai.cn` → 平台**通配证书**(静态)
  - 其它(客户自有域名)→ 读 `/<custom_certs_dir>/<域名>/{fullchain.pem,privkey.pem}`
- 证书文件变更**下次握手即生效,无需 reload**;文件缺失则该域名握手失败(证书备好前 TLS 报错=预期)。
- 证书三种来源:
  1. **平台通配** `*.yxjai.cn`：你自备并挂在 nginx(覆盖所有二级域名)。
  2. **自动签**：`geo-cert-cron.sh`(cron)拉取待签清单 → `acme.sh` 签发/续期 → 写入证书目录。
  3. **手动上传**：代理在后台「品牌/域名」页上传自己的证书 → 后端校验后落盘 + 写 `.manual` 标记;自动签**跳过**带标记的域名,不覆盖。

```
浏览器 ──TLS(SNI)──> nginx ──按SNI选证书──> /certs/<域名>/(自动签 or 手动上传)
                         │                   *.yxjai.cn → 通配证书(静态)
                         └──proxy(Host保留)──> 127.0.0.1:8200(geo 后端)
acme.sh(cron) ──签发/续期──> /certs/<域名>/      代理后台 ──上传──> /certs/<域名>/ + .manual
```

---

## 2. DNS 配置（你管理 yxjai.cn 解析）

| 用途 | 记录 | 说明 |
|---|---|---|
| 平台主站 | `www.yxjai.cn` A → 服务器公网IP | `site.url = https://www.yxjai.cn` |
| 二级域名白标 | `*.yxjai.cn` A → 服务器公网IP | 让 `acme.yxjai.cn` 等都打到服务器;HTTPS 由 `*.yxjai.cn` 通配证书覆盖 |
| 自有域名 CNAME 靶点 | `cname.yxjai.cn` A → 服务器公网IP | 客户把自有域名 CNAME 到这里;换服务器 IP 只改这一条 |

然后在 **超管 →「系统设置 → 通用 → `storefront_cname_target`」** 填 `cname.yxjai.cn`(自有域名 DNS 校验的精确比对靶点,必须与告诉客户的 CNAME 目标完全一致)。

> 客户侧(非你的 DNS):`geo.acme.com  CNAME  cname.yxjai.cn`;**勿用根域**(根域不能 CNAME,用子域)。

---

## 3. 后端配置（config.yaml）

```yaml
site:
  url: "https://www.yxjai.cn"
  custom_certs_dir: "/www/wwwroot/geo/certs"   # 自有域名证书根目录,必须与 nginx 变量证书路径、cron 脚本 CERT_DIR 三者一致
  tls_cron_token: "<随机长串>"                  # /api/v1/public/tls-pending 访问令牌;留空=该接口关闭(则 cron 拉不到清单)
```

> 三处路径必须一致:`site.custom_certs_dir`(后端落盘) = nginx map 里的 `/www/wwwroot/geo/certs`(读取) = `geo-cert-cron.sh` 的 `CERT_DIR`(写入)。

---

## 4. nginx 部署（stock,推荐）

> **共享 IP 混部前提**:本机同一公网 IP 还跑着别的站点(如 `sale.yxjgeo.com` 及非 geo 站点)。
> 因此 geo **绝不能用 `default_server`**(会抢别站的「漏网」流量)。geo 只精确接管:
> 自家 `yxjai.cn` 家族 + **已接入的客户自有域名**。客户域名清单由 geo-server 自动维护(见 §4.1)。

`deploy/nginx/geo-nginx-stock.conf` 拆两个 server 块,nginx 握手时按 SNI 的 server_name 先选块:

- **A 块** `server_name *.yxjai.cn www.yxjai.cn yxjai.cn`:证书**写死静态路径**(与宝塔原版一致)→ 自家 SSL 零风险。
- **B 块**:`include /www/wwwroot/geo/geo-customer-domains.conf;` 精确列出**已接入客户域名**,证书走 `map $ssl_server_name` 变量(读 `/<custom_certs_dir>/<域名>/`)。两块都**不带 default_server**。

部署步骤:

1. 备份当前 geo_server 站点配置以便回滚。
2. 用 `geo-nginx-stock.conf` 替换 geo_server 站点配置;按需改 A 块通配证书路径(默认 `/www/server/panel/vhost/cert/geo_server/`)。
3. 建证书目录 + 放客户域名清单文件(初始占位)并授权 nginx 运行用户(宝塔通常 www):
   ```bash
   mkdir -p /www/wwwroot/geo/certs && chown -R www:www /www/wwwroot/geo/certs
   install -m 644 deploy/nginx/geo-customer-domains.conf /www/wwwroot/geo/geo-customer-domains.conf
   chown www:www /www/wwwroot/geo/geo-customer-domains.conf
   ```
4. `nginx -t` 通过后 reload。
5. 确认本机其它站点中**有一个**带 `default_server`(宝塔默认站点一般有),兜非 geo 的漏网流量。

要点:
- B 块 `map` 的命名捕获已限制为 `[A-Za-z0-9.-]`(无 `/`),无目录穿越;客户端/acme.sh 的 SNI 与落盘目录均小写。
- 证书文件变更**下次握手即生效**;但 **server_name 增删需要 reload**(由 geo-server 自动做,见 §4.1)。
- `/.well-known/acme-challenge/` 走 webroot `/www/wwwroot/java_node_ssl`(HTTP-01 验证),HTTP→HTTPS 跳转已豁免该路径。

> 备选:若想要"首次访问即自动签"(无需 cron、无需维护 server_name 清单),用 `geo-openresty.conf`(需把 Web 服务器换 OpenResty + 装 `lua-resty-auto-ssl`),自动签调 `/api/v1/public/tls-allowed` 判定。

---

## 4.1 客户域名 server_name 清单(geo-server 自动维护)

stock nginx 不会「按需」接管任意 host —— 每个客户域名必须出现在 B 块的 `server_name` 里 nginx 才会用该块服务它。否则客户域名解析过来会落到隐式 default(平台自家站),Host 不匹配 → 客户看到平台站。

geo-server 内置 **reconciler** 据库内「应被服务的客户域名集合」自动维护 `geo-customer-domains.conf` 并 reload nginx,**两类域名绑定都覆盖**(单一事实来源,与 `/tls-pending` 同口径):

- **代理白标自有域名**:`branding.custom_domain` 已 DNS 校验通过(`domain_verified_at` 非空);
- **企业 AI 官网自有域名**:站点 `status=published` 且有 ICP 备案号。

行为:域名增删/校验/发布后**即时对账** + 每 2 分钟**兜底对账**;内容不变跳过 reload(幂等);`nginx -t` 失败回滚(不让本文件阻塞全局 reload);reload 失败下次对账重试。

**config.yaml(`site` 段):**

```yaml
site:
  nginx_reconcile_enabled: true                                    # 上线 stock 方案必须开;Windows 开发保持 false
  custom_domains_conf: "/www/wwwroot/geo/geo-customer-domains.conf" # 与 geo-nginx-stock.conf 的 include 路径一致
  nginx_test_cmd:   "nginx -t"
  nginx_reload_cmd: "nginx -s reload"
```

**权限(关键):** geo-server 通常以 `www` 运行,而 `nginx -t` / `nginx -s reload` 需要权限。给 `www` 配 sudo NOPASSWD,并把命令改成 `sudo …`:

```bash
# /etc/sudoers.d/geo-nginx   (chmod 440)
www ALL=(root) NOPASSWD: /usr/sbin/nginx -t, /usr/sbin/nginx -s reload
```
```yaml
  nginx_test_cmd:   "sudo nginx -t"
  nginx_reload_cmd: "sudo nginx -s reload"
```

> 若不配权限:文件仍会被正确写入,但 reload 会失败(日志告警),server_name 变更要等手动/下次 reload 才生效。
> 应急可调超管接口 `POST /api/v1/admin/custom-domains/reconcile` 强制重对账,或 `GET /api/v1/admin/custom-domains` 查看当前已接管域名。

> **安全提示**:`nginx_test_cmd` / `nginx_reload_cmd` / `custom_domains_conf` 三个 config 值等价于「以 geo-server 进程(及其 sudo 权限)执行命令 / 决定写哪个文件」的能力。务必收紧 `config.yaml` 写权限(属主为部署账户、`chmod 600`),防止低权用户篡改这三键提权。域名数据只进文件内容、永不进命令行,reconciler 已用严格 FQDN 正则过滤,不存在经域名注入命令的路径。
>
> **已知口径限制**:自有域名**不随其归属企业/代理被停用或删除而自动停服**(域名来源 SQL 与 `tls-pending`、autocert 签证口径一致,均未按 organizations.status 过滤)。如需「停用即停服」,要在上游来源 SQL 统一收口并在停用路径触发对账。

---

## 5. 自动签 / 续期（cron）

**一键安装(推荐)**:发布包自带 `deploy/scripts/geo-cert-setup.sh`,装依赖 + acme.sh + 注册账户 + 写 crontab 一步到位,幂等、跨发行版(apt/dnf/yum/zypper/apk),换环境零改动:

```bash
sudo /www/geo/deploy/scripts/geo-cert-setup.sh ops@yxjai.cn
```

前置:`config.yaml` 的 `site.tls_cron_token` 已填随机长串、`nginx_reconcile_enabled: true`,且已重启 geo-server。

> 脚本 `geo-cert-cron.sh` 的 token / 证书目录**自动从 `config.yaml` 读取**(`tls_cron_token` / `custom_certs_dir`),无需手改;也可用 `GEO_TLS_CRON_TOKEN` / `GEO_CERT_DIR` / `GEO_API_BASE`(节点模式 8300)/ `GEO_CONFIG` 等环境变量覆盖。

**手动**(等价):`crontab -e` 加 `*/10 * * * * /www/geo/deploy/scripts/geo-cert-cron.sh >> /www/wwwlogs/geo-cert-cron.log 2>&1`。

脚本逻辑:拉 `/api/v1/public/tls-pending?token=` → 逐域名:
- 带 `.manual` → 跳过(手动证书);
- 已有 `fullchain.pem` → `acme.sh --renew`(幂等,未到期自动 skip)**由本脚本兜底续期**;
- 否则 → `acme.sh --issue --webroot + --install-cert` 写入证书目录。

> **续期不依赖 acme.sh 自带 cron**:只要这条 geo-cert-cron 在跑,自动签证书就按期续期、就地更新文件(变量证书下次握手即用,无需 reload)。

---

## 6. 手动上传 / 移除（代理后台）

代理在 agent 端「品牌/域名 → HTTPS 证书」:
- **上传证书**:粘贴 `fullchain`(PEM,含完整链)+ `privkey`(PEM)。后端校验**证书私钥配对、覆盖该自有域名、在有效期内(NotBefore≤now≤NotAfter)**,落盘到 `/certs/<域名>/` 并写 `.manual`(自动签从此跳过该域名)。即放即生效,无需 reload。
- **移除手动证书(改回自动签)**:删除该域名证书目录,cron 下次重新自动签。

域名解绑/更换:`SetCustomDomain` 更换或清空域名时,后端自动 `RemoveAll` 旧域名证书目录(清理孤儿私钥,避免旧 SNI 被提供旧证书)。

---

## 7. 接口清单

| 方法 路径 | 用途 | 鉴权 |
|---|---|---|
| `GET /api/v1/public/tls-allowed?host=` | 反代按需签发前问"是否允许签"(返回 200/404) | 公开 |
| `GET /api/v1/public/tls-pending?token=` | cron 拉取待签/待续域名清单(含形态过滤) | 令牌 |
| `PUT /api/v1/agent/branding/custom-domain` | 设置/清空自有域名 | agent |
| `POST /api/v1/agent/branding/custom-domain/verify` | DNS 校验(LookupCNAME 比对平台靶点) | agent |
| `POST /api/v1/agent/branding/custom-domain/cert` | 手动上传证书 | agent |
| `DELETE /api/v1/agent/branding/custom-domain/cert` | 移除手动证书,改回自动签 | agent |
| `POST /api/v1/portal/sites/:id/verify-domain` | 企业官网自有域名 DNS 校验 | portal |
| `GET /api/v1/admin/custom-domains` | 查看当前被 nginx 接管的客户域名(两类聚合) | super_admin |
| `POST /api/v1/admin/custom-domains/reconcile` | 强制重写 server_name 清单 + nginx reload(应急) | super_admin |

"是否允许签 / 待签"的口径统一:**企业官网域名** = 站点 `published` 且有 ICP 备案号;**代理白标域名** = `custom_domain` 已 DNS 校验通过(`domain_verified_at` 非空)。

---

## 8. 故障排查

| 现象 | 排查 |
|---|---|
| 客户自有域名 HTTPS 报错/证书无效 | 该域名证书尚未签好;查 `geo-cert-cron.log`;确认客户 CNAME 已指向 `cname.yxjai.cn`、:80 公网可达(HTTP-01) |
| cron 拉不到清单 | `tls_cron_token` 与脚本 `TOKEN` 是否一致;后端 `:8200` 是否本机可达 |
| 自动签失败 | 该域名 CNAME 是否生效、`/www/wwwroot/java_node_ssl/.well-known/` 是否可写、acme.sh 是否注册账户 |
| 上传证书报"未覆盖该域名/已过期/尚未生效" | 证书 SAN/CN 不含该域名,或不在有效期 |
| 改了自有域名后旧证书还在 | 已自动清理;若手工放过文件需手工删 `/certs/<旧域名>/` |
| 二级域名 `x.yxjai.cn` HTTPS 报错 | 检查 `*.yxjai.cn` 通配证书是否挂在 nginx、`*.yxjai.cn` A 记录是否指向服务器 |

---

## 9. 安全与边界

- **手动 vs 自动**:`.manual` 标记区分,cron 永不覆盖手动证书。
- **越权/穿越**:上传时域名取库中该代理自己的 `custom_domain`(不信任入参);落盘域名经 `normalizeHost`+`isValidDomain` 兜底,无路径穿越。
- **签发滥用**:`tls-pending` 令牌保护 + 形态过滤(完整 FQDN);cron 脚本再做一道 FQDN 白名单。
- **凭据生命周期**:换/清/移除域名即删除其证书私钥目录。
- **登录入口隔离**:与本套域名配套——企业客户经解析出的"代理入口/中心入口"登录(见系统设置 `portal_entrance_isolation`)。

---

## 10. 独立节点(代理私有化部署)

代理「独立部署」的节点(`node.mode=node`)跑的是**同一个 geo-server 二进制**,自有域名这套 reconciler / autocert / `tls-pending` / `tls-allowed` 全在节点本地运行——企业客户的 AI 官网、自有域名、证书**完全本地闭环,不依赖中心**(中心只管算力/计费)。机制与本文 §1–§9 完全一致,差别只在「**端口与路径**」:

| 项 | 中心 | 独立节点 |
|---|---|---|
| 后端端口 | `127.0.0.1:8200` | `127.0.0.1:8300`(`DefaultNodeAddr`) |
| config.yaml 位置 | `configs/config.yaml` | 发布包根 `config.yaml` |
| CNAME 靶点 | `cname.yxjai.cn`(平台 DNS) | 代理自有靶点,如 `cname.daili.com`;节点超管在**本地**系统设置填 `storefront_cname_target` |
| nginx / 证书路径 | 宝塔 `/www/wwwroot/geo/...` | 节点 `/www/wwwroot/geo-node/...`(可自定义) |
| 通配证书 | `*.yxjai.cn`(平台备) | 仅当代理还发二级域名白标时才需自备;纯客户自有域名逐域名 acme 即可 |

### 10.1 安装向导自动化(中心 + 节点都生效)

为免运维手改 config / 猜路径 / 中心↔节点路径打架,**安装向导(`domain/install`)在写 `config.yaml` 时据形态与环境自动把自有域名这块写成「就地可用」值**:

- **路径**:node 形态 → `/www/wwwroot/geo-node/...`,中心 → 既有 `/www/wwwroot/geo/...`(`applyCustomDomainDefaults`);
- **nginx 命令**:进程非 root(`os.Geteuid()!=0`)自动写 `sudo nginx -t` / `sudo nginx -s reload`;
- **对账开关**:非 Windows 且本机 PATH 有 `nginx` 才自动 `nginx_reconcile_enabled: true`(否则开了也只是告警);
- **令牌**:`tls_cron_token` 安装时随机生成(原已有);
- **本地产物(best-effort,失败不影响安装)**:渲染一份与本次 config 路径/端口完全一致的 nginx 站点文件落到安装目录 `deploy/nginx/`,并尝试建好证书目录 / ACME webroot / server_name 清单占位(`provisionCustomDomain`)。
- **root 自动接管 nginx(仅 node + root + 标准 conf.d)**:node 一般以 root 部署,此时把站点文件写进 `/etc/nginx/conf.d/`,`nginx -t` 通过 **且 `nginx -T` 确认已被加载** 后才 `nginx -s reload`;任一环节失败即撤销写入并回退「手动 include」,绝不破坏现网 nginx(`autoWireNginxConfD`)。中心不自动接管(多已有既有站点,避免重复 server 块冲突)。

运维只剩向导做不了的(DNS / 外部证书):设 DNS 靶点 + 节点系统设置 `storefront_cname_target`、跑 `geo-cert-setup.sh`、放兜底证书。**非 root 或非标准 nginx(如宝塔)** 时额外需手动 `include` 站点文件并 reload(以 `www` 运行时再配 sudoers——向导已据 euid 把命令写成 `sudo` 前缀)。

### 10.2 发布包随带模板

节点发布包(`internal/domain/node/deploy_assets.go` → 打进包 `deploy/`)随带:节点版客户域名站点 `geo-node-customer-domains.conf`、`server_name` 清单占位、节点版自动签脚本 `geo-cert-setup.sh` / `geo-cert-cron.sh`(默认 8300、config 在包根)、五步接入文档 `README-custom-domain.md`;`config.example.yaml` 的 `site` 段也附带参考注释。

> **单一事实来源**:nginx 站点配置由统一渲染器 `internal/infra/nginx/site_template.go`(`RenderCustomerDomainsSite`)生成 —— 发布包打包期(节点默认值)与安装向导生成期(实际探测值)共用同一模板,**路径/端口天然一致,不会再发散**。改模板只改这一处。节点专属仍需手维护的只剩 `deploy_assets.go` 里的两个 shell 脚本(端口/config 路径不同)与节点文档。
> **身份**:节点超管 = 代理在节点**安装向导**里建的本地账号(与中心的"代理角色"是两套身份);`storefront_cname_target`、传通配证、改系统设置都要节点超管(`super_admin`)权限。

---

## 11. 一键全自动装置(控制台 → 系统状态 →「自有域名 HTTPS」)

§4~§5 的「写 nginx 站点 / 建目录权限 / 装 acme / 开对账」原本要运维手动跑。现已收成**超管控制台一键**(中心与节点同源同 UI),且**零重启热生效**。

**入口**:超管 → 系统状态 → 「自有域名 HTTPS」tab。后端 `internal/domain/customdomain`(探测+装置)+ `handlers/customdomain_setup.go`(super_admin 路由 `/api/v1/admin/sys/customdomain/*`)。

**只读体检(preflight)** 逐项检测并标注「可一键修复」:nginx 可执行(优先宝塔 `/www/server/nginx/sbin/nginx`)、自动包含目录(宝塔 `vhost/nginx` / 标准 `conf.d`)、站点是否已被 `nginx -T` 加载、证书目录/ACME webroot/清单占位是否就位且 **worker 可读**、acme.sh、crontab、对账是否在跑、令牌、ACME 邮箱、`storefront_cname_target`、靶点 DNS 是否已解析。

**一键配置(provision)** 按序(每步幂等、失败回滚、绝不破坏现网):
1. 渲染客户域名站点 → 写自动包含目录 → `nginx -t` 通过且 `nginx -T` 确认 `marker` 已加载 → reload(失败撤销;reload 未成功会**醒目告警**而非谎称已生效)。
2. 建证书目录/ACME webroot/清单占位,**放权 worker 可读**(0755),`openssl` 生成自签兜底证书。
3. 令牌:无则服务端 `crypto/rand` 生成(**从不下发前端**;随机源异常直接报错,绝不退化为可猜串)。
4. nginx 命令写**绝对路径**(宝塔常不在进程 PATH)、路径单引号包裹防注入、非 root 前缀 `sudo`,持久化到 `config.yaml`(重启仍生效)。
5. **运行时构造并启动 reconciler**(`EnableReconcile`,先停旧实例再起新、避免双跑);令牌走原子热值;`storefront_cname_target` 动态注入两个域名校验 handler——以上**全部零重启**。
6. 异步跑 `geo-cert-setup.sh <邮箱>`(装 acme + 注册账户 + 写 crontab,带进度轮询);crontab 行内联 `GEO_WEBROOT/GEO_CONFIG/GEO_API_BASE`,保证续期与 nginx 用同一 webroot/端口(节点形态尤其关键)。

**唯一仍需手动的**:在 DNS 商把 `storefront_cname_target`(如 `cname.<主域>`)的 **A 记录**指向本机公网 IP(本机无法代建);卡片实时检测该靶点是否已解析并给出要加的记录。

> **零重启的实现要点**:`a.cfg` 装配后视为只读(全局多处无锁读),故 `PersistSite` 对其浅拷贝改副本落盘、**不就地改 cfg**;令牌/邮箱走 `atomic.Pointer`;reconciler 经 `reconcilerMu` 串行热替换;service 的 reconcile hook 启动期一次性指向稳定的 `a.kickReconcile`(内部路由到当前 reconciler),运行时换 reconciler 不再碰 hook 字段——避免数据竞争与新旧双跑。

### 11.1 部署侧两条安全注意

- **`config.yaml` 所在目录权限**:`tls_cron_token` 落在 `config.yaml`(文件本身 `0600`),供本机 cron 读取。请确保 `configs/` 目录非全局可读(建议 `0700`、属主为部署账户),否则同机其它低权用户可读到令牌→枚举待签域名清单。
- **证书私钥 `0644`**:变量证书由 nginx worker(宝塔 `www`)在握手时**现读**,故私钥须 worker 可读(目录 `0755`/文件 `0644`)。注意 **acme.sh `--install-cert` 默认把私钥装成 `0600`(root 私有)**,worker 读不到会导致 **TLS 握手 `internal error`(alert 80)**——`geo-cert-cron.sh` 已在**签发与续期后都 `chmod 0644`**(续期时 acme 会重置回 0600,故两处都放权);手动上传走 `SaveCustomCert` 直接写 0644。这是**单租户自有服务器**下「stock nginx 变量证书」方案的既定取舍:同机任意本地用户可读到客户私钥。多租户/不可信本地用户场景需改用 `setcap CAP_DAC_READ_SEARCH` 或经 Go 侧取证书等更强隔离(暂未实现)。

### 11.2 国内网络鲁棒性(acme 安装 + CA 双家兜底 + 流式日志)

针对国内访问 GitHub / 某家 ACME CA 偶发抽风,装置脚本已加固:

- **acme.sh 安装**:官方 `get.acme.sh` 限时 90s(`timeout` 兜底),拉不动**自动回落 gitee 镜像**(`git clone https://gitee.com/neilpang/acme.sh.git` 安装,acme.sh 官方「Install-in-China」方式);`git` 缺失时脚本会自动装。
- **CA 双家兜底**:账户注册阶段 **Let's Encrypt 主 + ZeroSSL 兜底**(ZeroSSL 用邮箱由 acme.sh 自动生成 EAB),两家尽量都注册;签发阶段(`geo-cert-cron.sh`)对每个域名 **逐家 `--issue --server letsencrypt|zerossl`**,先成功者落地,一家挂了另一家顶上。续期沿用证书原 CA。
- **流式安装日志**:`customdomain/setup.go` 把 `geo-cert-setup.sh` 的 stdout/stderr 实时累加进进度(尾部 64KB),前端 2s 轮询即可看到「正在 clone / 注册账户 / 试签…」,不再是跑完才一次性回显的黑盒。

> 部署提示:中心形态的 `geo-cert-setup.sh` / `geo-cert-cron.sh` 是**从磁盘读、非编进二进制**,更新这两个脚本文件即时生效、无需重启 geo-server;**流式日志**改在 Go(`setup.go`)里,需重编译并重启 geo-server 才生效。节点形态两脚本打进发布包(`deploy_assets.go`),改动需重打包。
